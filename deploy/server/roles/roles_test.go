package roles_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/services"
	"sigs.k8s.io/yaml"
)

func TestRoleYAMLValidatesOnWrite(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".yaml" {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			_ = loadRole(t, entry.Name())
		})
	}
}

func TestOrdinaryRolesDoNotGrantRootFromTraits(t *testing.T) {
	traits := map[string][]string{"logins": {"root"}}
	read := applyTraits(t, loadRole(t, "cloud-read-access.yaml"), traits)
	admin := applyTraits(t, loadRole(t, "cloud-admin-full-access.yaml"), traits)
	sshAccess := applyTraits(t, loadRole(t, "ssh-access.yaml"), traits)
	rentARoot := applyTraits(t, loadRole(t, "rent-a-root.yaml"), traits)

	for _, role := range []types.Role{read, admin, sshAccess} {
		if slices.Contains(role.GetLogins(types.Allow), "root") {
			t.Fatalf("ordinary role %q grants root after trait expansion", role.GetName())
		}
	}
	if !slices.Contains(rentARoot.GetLogins(types.Allow), "root") {
		t.Fatal("rent-a-root must grant root")
	}

	ordinaryLogins := services.NewRoleSet(read, admin, sshAccess).GetAllLogins()
	if slices.Contains(ordinaryLogins, "root") {
		t.Fatalf("ordinary role set grants root: %v", ordinaryLogins)
	}
	if !slices.Contains(ordinaryLogins, "customer") || !slices.Contains(ordinaryLogins, "debendu") {
		t.Fatalf("shared ssh-access logins are not additive: %v", ordinaryLogins)
	}
}

func TestSSHAccessWatcherCanUpdateOnlySSHAccessRole(t *testing.T) {
	watcher := loadRole(t, "ssh-access-watcher.yaml")
	found := false
	for _, rule := range watcher.GetRules(types.Allow) {
		if slices.Contains(rule.Resources, types.KindRole) {
			found = true
			if rule.Where != `equals(resource.metadata.name, "ssh-access")` {
				t.Fatalf("watcher role update is not restricted to ssh-access: %q", rule.Where)
			}
		}
	}
	if !found {
		t.Fatal("watcher has no ssh-access role update rule")
	}
}

func TestCloudReadCanViewOnlyOwnSessionsAndNoAuditEvents(t *testing.T) {
	role := loadRole(t, "cloud-read-access.yaml")
	foundOwnSessions := false
	for _, rule := range role.GetRules(types.Allow) {
		if slices.Contains(rule.Resources, types.KindEvent) {
			t.Fatal("cloud-read-access can list cluster-wide audit events")
		}
		if slices.Contains(rule.Resources, types.KindSession) {
			foundOwnSessions = true
			if rule.Where != `contains(session.participants, user.metadata.name)` {
				t.Fatalf("cloud-read-access session rule is not limited to the current user: %q", rule.Where)
			}
		}
	}
	if !foundOwnSessions {
		t.Fatal("cloud-read-access cannot view its own session recordings")
	}
}

func TestVAERolesGrantOnlyGuardedApplicationAccess(t *testing.T) {
	vae := loadRole(t, "vae.yaml")
	pm := loadRole(t, "pm.yaml")
	vaeAppAccess := loadRole(t, "vae-app-access.yaml")

	for _, role := range []types.Role{vae, pm} {
		if len(role.GetLogins(types.Allow)) != 0 || len(role.GetNodeLabels(types.Allow)) != 0 || len(role.GetAppLabels(types.Allow)) != 0 || len(role.GetRules(types.Allow)) != 0 {
			t.Fatalf("%q grants resource access or mutation permissions", role.GetName())
		}
	}

	if len(vaeAppAccess.GetLogins(types.Allow)) != 0 || len(vaeAppAccess.GetNodeLabels(types.Allow)) != 0 {
		t.Fatal("vae-app-access must not grant SSH or node access")
	}
	if got := vaeAppAccess.GetAppLabels(types.Allow); len(got) != 1 || !slices.Equal(got["env"], []string{"plant"}) {
		t.Fatalf("vae-app-access app labels = %v, want env: plant only", got)
	}
	rules := vaeAppAccess.GetRules(types.Allow)
	if len(rules) != 1 || !slices.Equal(rules[0].Resources, []string{types.KindAppServer}) || !slices.Equal(rules[0].Verbs, []string{types.VerbList, types.VerbRead}) {
		t.Fatalf("vae-app-access rules = %#v, want app-server list/read only", rules)
	}
	if got := vaeAppAccess.GetOptions().MaxSessionTTL.Value(); got != 3*time.Hour {
		t.Fatalf("vae-app-access max_session_ttl = %v, want 3h", got)
	}
	if !vaeAppAccess.GetOptions().DisconnectExpiredCert.Value() {
		t.Fatal("vae-app-access must disconnect expired certificates")
	}
}

func TestVAEAccessWorkflowContract(t *testing.T) {
	if teleport.VAEBaseRole != "vae" || teleport.VAEManagerRole != "pm" || teleport.VAEAppAccessRequestRole != "vae-app-access" {
		t.Fatal("VAE role constants do not match the role contracts")
	}
	if teleport.VAEAccessWorkflowAnnotationKey != "switchon.io/access-workflow" || teleport.VAEAccessWorkflowAnnotationValue != "vae-app-access" {
		t.Fatal("VAE workflow annotation constants do not match the workflow contract")
	}
	if teleport.VAEAccessMinDuration != 5*time.Minute || teleport.VAEAccessMaxDuration != 3*time.Hour {
		t.Fatalf("VAE access duration range = %v-%v, want 5m-3h", teleport.VAEAccessMinDuration, teleport.VAEAccessMaxDuration)
	}
	exactAnnotations := map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"5"},
	}
	if !teleport.IsVAEAppAccessRequest([]string{teleport.VAEAppAccessRequestRole}, exactAnnotations) {
		t.Fatal("exact VAE app request shape was rejected")
	}
	if teleport.IsVAEAppAccessRequest([]string{teleport.VAEAppAccessRequestRole, "other"}, exactAnnotations) {
		t.Fatal("VAE request with an additional role was accepted")
	}
	if teleport.IsVAEAppAccessRequest([]string{teleport.VAEAppAccessRequestRole}, map[string][]string{teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue}, teleport.VAEAccessTTLAnnotationKey: {"5"}, "other": {"value"}}) {
		t.Fatal("VAE request with an additional annotation was accepted")
	}
}

func loadRole(t *testing.T, name string) types.Role {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	jsonData, err := yaml.YAMLToJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	role, err := services.UnmarshalRole(jsonData, services.DisallowUnknown())
	if err != nil {
		t.Fatal(err)
	}
	// This is the validation used by the role create/update write path.
	if err := services.ValidateRole(role); err != nil {
		t.Fatal(err)
	}
	written, err := services.MarshalRole(role)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := services.UnmarshalRole(written, services.DisallowUnknown()); err != nil {
		t.Fatal(err)
	}
	return role
}

func applyTraits(t *testing.T, role types.Role, traits map[string][]string) types.Role {
	t.Helper()
	role, err := services.ApplyTraits(role, traits)
	if err != nil {
		t.Fatal(err)
	}
	return role
}
