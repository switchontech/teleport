package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/gravitational/teleport/api/types"
)

func TestIsAllowedVSLogin(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		login string
		want  bool
	}{
		{name: "existing shared login", login: "debendu", want: true},
		{name: "customer", login: "customer", want: true},
		{name: "hyphen", login: "vs-user", want: true},
		{name: "underscore", login: "vs_user", want: true},
		{name: "uppercase", login: "VS-user", want: true},
		{name: "long existing login", login: "an-arbitrarily-long-existing-linux-account-name", want: true},
		{name: "numeric prefix", login: "123user", want: true},
		{name: "empty", login: "", want: false},
		{name: "root", login: "root", want: false},
		{name: "daemon", login: "daemon", want: false},
		{name: "nobody", login: "nobody", want: false},
		{name: "gdm", login: "gdm", want: false},
		{name: "sshd", login: "sshd", want: false},
		{name: "systemd network", login: "systemd-network", want: false},
		{name: "systemd resolve", login: "systemd-resolve", want: false},
		{name: "message bus", login: "messagebus", want: false},
		{name: "apt service account", login: "_apt", want: false},
		{name: "watcher service account", login: "ssh-access-watcher", want: false},
		{name: "whitespace", login: "vs user", want: false},
		{name: "control character", login: "vs-user\nrole=admin", want: false},
		{name: "path", login: "../../root", want: false},
		{name: "colon", login: "vs-user:root", want: false},
		{name: "shell metacharacter", login: "vs-user;id", want: false},
		{name: "shell substitution", login: "$(id)", want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isAllowedVSLogin(tt.login); got != tt.want {
				t.Errorf("isAllowedVSLogin(%q) = %v, want %v", tt.login, got, tt.want)
			}
		})
	}
}

func TestRejectedEventDoesNotFetchOrUpdateRole(t *testing.T) {
	t.Parallel()

	clt := &fakeRoleClient{}
	handleEvent(t.Context(), discardLogger(), clt, nodeEvent(t, "root\nrole=admin"), "")

	if clt.getCalls != 0 || clt.upsertCalls != 0 {
		t.Fatalf("rejected event fetched %d and updated %d roles", clt.getCalls, clt.upsertCalls)
	}
}

func TestValidEventAddsLogin(t *testing.T) {
	t.Parallel()

	role, err := types.NewRoleWithVersion(roleName, types.V7, types.RoleSpecV6{
		Allow: types.RoleConditions{Logins: []string{"customer"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	clt := &fakeRoleClient{role: role}
	handleEvent(t.Context(), discardLogger(), clt, nodeEvent(t, "vs-user"), "")

	if clt.getCalls != 1 || clt.upsertCalls != 1 {
		t.Fatalf("valid event fetched %d and updated %d roles, want one each", clt.getCalls, clt.upsertCalls)
	}
	if got := clt.role.GetLogins(types.Allow); len(got) != 2 || got[1] != "vs-user" {
		t.Fatalf("updated logins = %v, want customer and vs-user", got)
	}
}

func nodeEvent(t *testing.T, login string) types.Event {
	t.Helper()
	node, err := types.NewServerWithLabels("vs-01", types.KindNode, types.ServerSpecV2{}, map[string]string{
		vsUserLabel: login,
	})
	if err != nil {
		t.Fatal(err)
	}
	return types.Event{Type: types.OpPut, Resource: node}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type fakeRoleClient struct {
	role        types.Role
	getCalls    int
	upsertCalls int
}

func (c *fakeRoleClient) GetRole(context.Context, string) (types.Role, error) {
	c.getCalls++
	return c.role, nil
}

func (c *fakeRoleClient) UpsertRole(_ context.Context, role types.Role) (types.Role, error) {
	c.upsertCalls++
	c.role = role
	return role, nil
}
