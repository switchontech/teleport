package roles_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
