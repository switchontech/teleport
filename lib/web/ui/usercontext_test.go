/*
 * Teleport
 * Copyright (C) 2023  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <http://www.gnu.org/licenses/>.
 */

package ui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/client/proto"
	apidefaults "github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/services"
)

func TestNewUserContext(t *testing.T) {
	t.Parallel()

	user := &types.UserV2{
		Metadata: types.Metadata{
			Name: "root",
		},
		Status: types.UserStatusV2{
			PasswordState: types.PasswordState_PASSWORD_STATE_SET,
		},
	}

	// set some rules
	role1 := &types.RoleV6{}
	role1.SetNamespaces(types.Allow, []string{apidefaults.Namespace})

	role2 := &types.RoleV6{}
	role2.SetNamespaces(types.Allow, []string{apidefaults.Namespace})

	roleSet := []types.Role{role1, role2}
	userContext, err := NewUserContext(user, roleSet, proto.Features{}, true, false)
	require.NoError(t, err)

	// test user name
	require.Equal(t, "root", userContext.Name)
	require.Empty(t, cmp.Diff(userContext.AccessStrategy, accessStrategy{
		Type:   types.RequestStrategyOptional,
		Prompt: "",
	}))
	require.Equal(t, types.PasswordState_PASSWORD_STATE_SET, userContext.PasswordSate)

	// test local auth type
	require.Equal(t, authLocal, userContext.AuthType)

	// test sso auth type
	user.Spec.GithubIdentities = []types.ExternalIdentity{{ConnectorID: "foo", Username: "bar"}}
	userContext, err = NewUserContext(user, roleSet, proto.Features{}, true, false)
	require.NoError(t, err)
	require.Equal(t, authSSO, userContext.AuthType)

	// test sso auth type for users with the CreatedBy.Connector field set.
	// Eg users import from okta do not have any <IdP>Identities, so the CreatedBy.Connector must be checked.
	userCreatedExternally := &types.UserV2{
		Metadata: types.Metadata{
			Name: "root",
		},
		Status: types.UserStatusV2{
			PasswordState: types.PasswordState_PASSWORD_STATE_SET,
		},
		Spec: types.UserSpecV2{
			CreatedBy: types.CreatedBy{
				Connector: &types.ConnectorRef{},
			},
		},
	}
	userContext, err = NewUserContext(userCreatedExternally, roleSet, proto.Features{}, true, false)
	require.NoError(t, err)
	require.Equal(t, authSSO, userContext.AuthType)
}

func TestCanRequestRootAccess(t *testing.T) {
	t.Parallel()

	configuredRole := func() types.Role {
		role := &types.RoleV6{}
		role.SetAccessRequestConditions(types.Allow, types.AccessRequestConditions{
			SearchAsRoles: []string{teleport.RentARootAccessRequestRole},
			MaxDuration:   types.Duration(time.Hour),
			Reason:        &types.AccessRequestConditionsReason{Mode: types.RequestReasonModeRequired},
			Annotations: map[string][]string{
				teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
			},
		})
		return role
	}

	for _, tt := range []struct {
		name  string
		roles services.RoleSet
		want  bool
	}{
		{name: "exact configuration", roles: services.NewRoleSet(configuredRole()), want: true},
		{name: "no request configuration", roles: services.NewRoleSet(&types.RoleV6{}), want: false},
		{name: "permanent root alone", roles: services.NewRoleSet(&types.RoleV6{Metadata: types.Metadata{Name: teleport.RentARootAccessRequestRole}}), want: false},
		{
			name: "malformed marker",
			roles: services.NewRoleSet(func() types.Role {
				role := configuredRole().(*types.RoleV6)
				conditions := role.GetAccessRequestConditions(types.Allow)
				conditions.Annotations[teleport.RentARootAccessWorkflowAnnotationKey] = []string{"wrong"}
				role.SetAccessRequestConditions(types.Allow, conditions)
				return role
			}()),
			want: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, CanRequestRootAccess(tt.roles))
		})
	}
}

func TestCanUseRootWithoutRequest(t *testing.T) {
	t.Parallel()

	permanentRoot := &types.RoleV6{Metadata: types.Metadata{Name: "super-admin"}}
	permanentRoot.SetLogins(types.Allow, []string{"root"})
	temporaryRoot := &types.RoleV6{Metadata: types.Metadata{Name: teleport.RentARootAccessRequestRole}}
	temporaryRoot.SetLogins(types.Allow, []string{"root"})

	require.True(t, CanUseRootWithoutRequest(services.NewRoleSet(permanentRoot)))
	require.False(t, CanUseRootWithoutRequest(services.NewRoleSet(temporaryRoot)))
	require.False(t, CanUseRootWithoutRequest(services.NewRoleSet(&types.RoleV6{})))
}

func TestVAEAccessCapabilitiesUseStaticRoles(t *testing.T) {
	t.Parallel()

	pm := &types.RoleV6{Metadata: types.Metadata{Name: teleport.VAEManagerRole}}
	superAdmin := &types.RoleV6{Metadata: types.Metadata{Name: teleport.RentARootPermanentRootRole}}
	vae := &types.RoleV6{Metadata: types.Metadata{Name: teleport.VAEBaseRole}}
	temporary := &types.RoleV6{Metadata: types.Metadata{Name: teleport.VAEAppAccessRequestRole}}
	viewer := &types.RoleV6{Metadata: types.Metadata{Name: "viewer"}}

	require.True(t, CanManageVAEAccess(services.NewRoleSet(pm)))
	require.True(t, CanManageVAEAccess(services.NewRoleSet(superAdmin)))
	require.False(t, CanManageVAEAccess(services.NewRoleSet(temporary)))
	require.False(t, CanManageVAEAccess(services.NewRoleSet(viewer)))

	require.True(t, CanActivateVAEAccess(services.NewRoleSet(vae)))
	require.False(t, CanActivateVAEAccess(services.NewRoleSet(vae, temporary)))
	require.False(t, CanActivateVAEAccess(services.NewRoleSet(temporary)))
	require.False(t, CanActivateVAEAccess(services.NewRoleSet(viewer)))
}

func TestUserContextRootAccessCapabilityIsOptionalOutsideOSS(t *testing.T) {
	t.Parallel()

	encoded, err := json.Marshal(UserContext{})
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "canRequestRootAccess")

	canRequest := false
	canUseRoot := true
	encoded, err = json.Marshal(UserContext{
		CanRequestRootAccess:     &canRequest,
		CanUseRootWithoutRequest: &canUseRoot,
	})
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"canRequestRootAccess":false`)
	require.Contains(t, string(encoded), `"canUseRootWithoutRequest":true`)
}

func TestNewUserContextCloud(t *testing.T) {
	t.Parallel()

	user := &types.UserV2{
		Metadata: types.Metadata{
			Name: "root",
		},
	}

	role := &types.RoleV6{}
	role.SetNamespaces(types.Allow, []string{"*"})

	roleSet := []types.Role{role}

	userContext, err := NewUserContext(user, roleSet, proto.Features{Cloud: true}, true, false)
	require.NoError(t, err)

	require.Equal(t, "root", userContext.Name)
	require.Empty(t, cmp.Diff(userContext.AccessStrategy, accessStrategy{
		Type:   types.RequestStrategyOptional,
		Prompt: "",
	}))
}
