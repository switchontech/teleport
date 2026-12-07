/*
 * Teleport
 * Copyright (C) 2026 Gravitational, Inc.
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

package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/modules"
	"github.com/gravitational/teleport/lib/modules/modulestest"
)

func TestOSSRoleFeatureSupportAllowsOnlyExactRentARootConfiguration(t *testing.T) {
	modulestest.SetTestModules(t, modulestest.Modules{TestBuildType: modules.BuildOSS})

	role := &types.RoleV6{}
	role.SetAccessRequestConditions(types.Allow, types.AccessRequestConditions{
		SearchAsRoles: []string{teleport.RentARootAccessRequestRole},
		MaxDuration:   types.Duration(time.Hour),
		Reason:        &types.AccessRequestConditionsReason{Mode: types.RequestReasonModeRequired},
		Annotations: map[string][]string{
			teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
		},
	})
	require.NoError(t, checkRoleFeatureSupport(role))

	conditions := role.GetAccessRequestConditions(types.Allow)
	conditions.SearchAsRoles = []string{"other"}
	role.SetAccessRequestConditions(types.Allow, conditions)
	require.ErrorContains(t, checkRoleFeatureSupport(role), "only available in enterprise subscriptions")
}

func TestRentARootCertificateResourceMustMatchPersistedRequest(t *testing.T) {
	persistedRequestResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindNode,
		Name:        "node-a",
	}}
	differentCertificateResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindNode,
		Name:        "node-b",
	}}
	wildcardResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindNode,
		Name:        "*",
	}}
	constrainedResource := persistedRequestResource
	constrainedResource.Constraints = &types.ResourceConstraints{}

	require.True(t, isExactRentARootNodeResource(persistedRequestResource))
	require.True(t, isExactRentARootNodeResource(differentCertificateResource))
	require.False(t, isExactRentARootNodeResource(wildcardResource))
	require.False(t, isExactRentARootNodeResource(constrainedResource))
	require.False(t, sameRentARootNodeResource(persistedRequestResource, differentCertificateResource))
}

func TestOSSRoleFeatureSupportAllowsOnlyExactVAEAppConfiguration(t *testing.T) {
	modulestest.SetTestModules(t, modulestest.Modules{TestBuildType: modules.BuildOSS})

	role := &types.RoleV6{}
	role.SetAccessRequestConditions(types.Allow, types.AccessRequestConditions{
		SearchAsRoles: []string{teleport.VAEAppAccessRequestRole},
		MaxDuration:   types.Duration(teleport.VAEAccessMaxDuration),
		Reason:        &types.AccessRequestConditionsReason{Mode: types.RequestReasonModeRequired},
		Annotations: map[string][]string{
			teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		},
	})
	require.NoError(t, checkRoleFeatureSupport(role))

	conditions := role.GetAccessRequestConditions(types.Allow)
	conditions.MaxDuration = types.Duration(time.Hour)
	role.SetAccessRequestConditions(types.Allow, conditions)
	require.ErrorContains(t, checkRoleFeatureSupport(role), "only available in enterprise subscriptions")
}

func TestVAEAppCertificateResourceMustBeExact(t *testing.T) {
	persistedRequestResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindApp,
		Name:        "app-a",
	}}
	differentCertificateResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindApp,
		Name:        "app-b",
	}}
	wildcardResource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: "example.com",
		Kind:        types.KindApp,
		Name:        "*",
	}}
	constrainedResource := persistedRequestResource
	constrainedResource.Constraints = &types.ResourceConstraints{}

	require.True(t, isExactVAEAppResource(persistedRequestResource))
	require.True(t, isExactVAEAppResource(differentCertificateResource))
	require.False(t, isExactVAEAppResource(wildcardResource))
	require.False(t, isExactVAEAppResource(constrainedResource))
	require.False(t, sameVAEAppResource(persistedRequestResource, differentCertificateResource))
}
