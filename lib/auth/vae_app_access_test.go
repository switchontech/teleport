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
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program. If not, see <http://www.gnu.org/licenses/>.
 */

package auth_test

import (
	"context"
	"crypto/tls"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gravitational/trace"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/client/proto"
	"github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/types"
	apievents "github.com/gravitational/teleport/api/types/events"
	"github.com/gravitational/teleport/api/utils/sshutils"
	"github.com/gravitational/teleport/lib/auth"
	"github.com/gravitational/teleport/lib/auth/authclient"
	"github.com/gravitational/teleport/lib/auth/authtest"
	"github.com/gravitational/teleport/lib/authz"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/services/local"
	"github.com/gravitational/teleport/lib/sshca"
	"github.com/gravitational/teleport/lib/tlsca"
)

func TestVAEAppAccessRequestCreateAuditAttributesPMAndVAE(t *testing.T) {
	p := newAuthSuite(t)
	ctx := context.Background()
	var err error
	p.a.Notifications, err = local.NewNotificationsService(p.bk, p.a.GetClock())
	require.NoError(t, err)
	const (
		pmUser  = "pm-user"
		vaeUser = "vae-user"
		appName = "plant-app"
		reason  = "operator requested application access"
	)

	for _, roleName := range []string{teleport.VAEManagerRole, teleport.VAEBaseRole} {
		role, err := types.NewRole(roleName, types.RoleSpecV6{})
		require.NoError(t, err)
		_, err = p.a.UpsertRole(ctx, role)
		require.NoError(t, err)
	}
	for userName, roleName := range map[string]string{pmUser: teleport.VAEManagerRole, vaeUser: teleport.VAEBaseRole} {
		user, err := types.NewUser(userName)
		require.NoError(t, err)
		user.SetRoles([]string{roleName})
		_, err = p.a.UpsertUser(ctx, user)
		require.NoError(t, err)
	}
	createTestAppServerV3(t, p.a, appName, map[string]string{"env": "plant", "vs-id": "vs-1"})

	resource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: p.clusterName.GetClusterName(),
		Kind:        types.KindApp,
		Name:        appName,
	}}
	req, err := services.NewAccessRequestWithResources(vaeUser, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{resource})
	require.NoError(t, err)
	req.SetState(types.RequestState_APPROVED)
	req.SetRequestReason(reason)
	req.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"60"},
	})
	now := p.a.GetClock().Now()

	pmIdentity := authtest.TestUserWithRoles(pmUser, []string{teleport.VAEManagerRole}).I.GetIdentity()
	pmIdentity.Expires = now.Add(2 * time.Hour)
	pmCtx := authz.ContextWithUser(ctx, authtest.TestUserWithRoles(pmUser, []string{teleport.VAEManagerRole}).I)
	created, err := p.a.CreateAccessRequestV2(pmCtx, req, pmIdentity)
	require.NoError(t, err)
	// Creation records the authenticated identity, not any client-controlled
	// request field. Finalize through the storage lifecycle only to inspect the
	// otherwise active snapshot.
	require.NoError(t, p.a.Services.RevokeVAEAccessGrantWithHistory(pmCtx, created.GetName(), "other-manager"))
	history, err := local.NewDynamicAccessService(p.bk).ListVAEAccessHistory(ctx, types.VAEAccessHistoryQuery{ClusterName: p.clusterName.GetClusterName()})
	require.NoError(t, err)
	require.Len(t, history.Items, 1)
	require.Equal(t, pmUser, history.Items[0].GrantedBy)
	require.Equal(t, "other-manager", history.Items[0].RevokedBy)

	event, ok := p.mockEmitter.LastEvent().(*apievents.AccessRequestCreate)
	require.True(t, ok)
	require.Equal(t, vaeUser, event.User)
	require.Equal(t, pmUser, event.UpdatedBy)
	require.Equal(t, types.RequestState_APPROVED.String(), event.RequestState)
	require.Equal(t, reason, event.Reason)
	require.Equal(t, created.GetAccessExpiry(), event.Expires)
	require.Equal(t, created.GetMaxDuration(), event.MaxDuration)
	require.Equal(t, []apievents.ResourceID{{ClusterName: p.clusterName.GetClusterName(), Kind: types.KindApp, Name: appName}}, event.RequestedResourceIDs)
}

func TestVAEAppAccessRequestCreationValidation(t *testing.T) {
	p := newAuthSuite(t)
	ctx := context.Background()
	var err error
	p.a.Notifications, err = local.NewNotificationsService(p.bk, p.a.GetClock())
	require.NoError(t, err)

	const (
		pmUser        = "pm-user"
		vaeUser       = "vae-user"
		unrelatedUser = "unrelated-user"
		eligibleApp   = "plant-app"
		ineligibleApp = "office-app"
	)
	for _, roleName := range []string{teleport.VAEManagerRole, teleport.VAEBaseRole, "unrelated"} {
		role, err := types.NewRole(roleName, types.RoleSpecV6{})
		require.NoError(t, err)
		_, err = p.a.UpsertRole(ctx, role)
		require.NoError(t, err)
	}
	for userName, roleName := range map[string]string{pmUser: teleport.VAEManagerRole, vaeUser: teleport.VAEBaseRole, unrelatedUser: "unrelated"} {
		user, err := types.NewUser(userName)
		require.NoError(t, err)
		user.SetRoles([]string{roleName})
		_, err = p.a.UpsertUser(ctx, user)
		require.NoError(t, err)
	}
	createTestAppServerV3(t, p.a, eligibleApp, map[string]string{"env": "plant", "vs-id": "vs-1"})
	createTestAppServerV3(t, p.a, ineligibleApp, map[string]string{"env": "office", "vs-id": "vs-2"})

	now := p.a.GetClock().Now()
	identity := func(user string, roles []string, expires time.Time) (context.Context, tlsca.Identity) {
		testIdentity := authtest.TestUserWithRoles(user, roles).I.GetIdentity()
		testIdentity.Expires = expires
		return authz.ContextWithUser(ctx, authz.LocalUser{Username: user, Identity: testIdentity}), testIdentity
	}
	request := func(name string, expires time.Time) types.AccessRequest {
		resource := types.ResourceAccessID{Id: types.ResourceID{
			ClusterName: p.clusterName.GetClusterName(),
			Kind:        types.KindApp,
			Name:        name,
		}}
		req, err := services.NewAccessRequestWithResources(vaeUser, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{resource})
		require.NoError(t, err)
		req.SetState(types.RequestState_APPROVED)
		req.SetRequestReason("operator requested application access")
		req.SetSystemAnnotations(map[string][]string{
			teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
			teleport.VAEAccessTTLAnnotationKey:      {strconv.Itoa(int(expires.Sub(now).Minutes()))},
		})
		return req
	}

	t.Run("rejects a self grant", func(t *testing.T) {
		callerCtx, caller := identity(vaeUser, []string{teleport.VAEBaseRole}, now.Add(2*time.Hour))
		_, err := p.a.CreateAccessRequestV2(callerCtx, request(eligibleApp, now.Add(time.Hour)), caller)
		require.Error(t, err)
	})
	t.Run("rejects an unrelated caller", func(t *testing.T) {
		callerCtx, caller := identity(unrelatedUser, []string{"unrelated"}, now.Add(2*time.Hour))
		_, err := p.a.CreateAccessRequestV2(callerCtx, request(eligibleApp, now.Add(time.Hour)), caller)
		require.Error(t, err)
	})
	t.Run("enforces the configured duration window", func(t *testing.T) {
		callerCtx, caller := identity(pmUser, []string{teleport.VAEManagerRole}, now.Add(4*time.Hour))
		for _, expiry := range []time.Time{now.Add(4 * time.Minute), now.Add(teleport.VAEAccessMaxDuration + time.Minute)} {
			_, err := p.a.CreateAccessRequestV2(callerCtx, request(eligibleApp, expiry), caller)
			require.Error(t, err)
		}
	})
	t.Run("rejects a client supplied absolute expiry", func(t *testing.T) {
		callerCtx, caller := identity(pmUser, []string{teleport.VAEManagerRole}, now.Add(4*time.Hour))
		req := request(eligibleApp, now.Add(time.Hour))
		req.SetMaxDuration(now.Add(time.Hour))
		_, err := p.a.CreateAccessRequestV2(callerCtx, req, caller)
		require.Error(t, err)
	})
	t.Run("starts the selected duration at grant creation independently of caller expiry", func(t *testing.T) {
		callerExpiry := now.Add(time.Minute)
		callerCtx, caller := identity(pmUser, []string{teleport.VAEManagerRole}, callerExpiry)
		_, err := p.a.CreateAccessRequestV2(callerCtx, request(ineligibleApp, now.Add(time.Hour)), caller)
		require.Error(t, err)

		created, err := p.a.CreateAccessRequestV2(callerCtx, request(eligibleApp, now.Add(time.Hour)), caller)
		require.NoError(t, err)
		require.True(t, created.GetState().IsApproved())
		require.Equal(t, created.GetCreationTime().Add(time.Hour), created.GetAccessExpiry())
		require.Len(t, created.GetAllRequestedResourceIDs(), 1)
		require.Equal(t, eligibleApp, created.GetAllRequestedResourceIDs()[0].GetResourceID().Name)
	})
}

type vaeAppAccessTestFixture struct {
	pack       *accessRequestTestPack
	vaeClient  *authclient.Client
	resource   types.ResourceAccessID
	pmIdentity authz.LocalUser
}

func newVAEAppAccessTestFixture(t *testing.T, ctx context.Context) *vaeAppAccessTestFixture {
	t.Helper()
	pack := newAccessRequestTestPackWithClock(ctx, t, clockwork.NewFakeClockAt(time.Now().UTC()))
	roleSpecs := map[string]types.RoleSpecV6{
		teleport.VAEBaseRole:    {},
		teleport.VAEManagerRole: {},
		teleport.VAEAppAccessRequestRole: {
			Allow: types.RoleConditions{
				AppLabels: types.Labels{"env": {"plant"}},
			},
			Options: types.RoleOptions{MaxSessionTTL: types.Duration(teleport.VAEAccessMaxDuration)},
		},
	}
	for name, spec := range roleSpecs {
		role, err := types.NewRole(name, spec)
		require.NoError(t, err)
		_, err = pack.tlsServer.Auth().UpsertRole(ctx, role)
		require.NoError(t, err)
	}
	for name, roles := range map[string][]string{
		"pm-user":        {teleport.VAEManagerRole},
		"vae-user":       {teleport.VAEBaseRole},
		"other-vae-user": {teleport.VAEBaseRole},
	} {
		user, err := types.NewUser(name)
		require.NoError(t, err)
		user.SetRoles(roles)
		_, err = pack.tlsServer.Auth().UpsertUser(ctx, user)
		require.NoError(t, err)
	}
	createTestAppServerV3(t, pack.tlsServer.Auth(), "plant-app", map[string]string{"env": "plant", "vs-id": "vs-1"})
	vaeClient, err := pack.tlsServer.NewClient(authtest.TestUser("vae-user"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, vaeClient.Close()) })

	return &vaeAppAccessTestFixture{
		pack:      pack,
		vaeClient: vaeClient,
		resource: types.ResourceAccessID{Id: types.ResourceID{
			ClusterName: pack.clusterName,
			Kind:        types.KindApp,
			Name:        "plant-app",
		}},
		pmIdentity: authz.LocalUser{Username: "pm-user", Identity: tlsca.Identity{
			Username: "pm-user",
			Groups:   []string{teleport.VAEManagerRole},
			Expires:  pack.tlsServer.Clock().Now().Add(4 * time.Hour),
		}},
	}
}

func (f *vaeAppAccessTestFixture) request(t *testing.T, user string, resource types.ResourceAccessID) types.AccessRequest {
	return f.requestWithTTL(t, user, resource, 60)
}

func (f *vaeAppAccessTestFixture) requestWithTTL(t *testing.T, user string, resource types.ResourceAccessID, ttlMinutes int) types.AccessRequest {
	t.Helper()
	req, err := services.NewAccessRequestWithResources(user, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{resource})
	require.NoError(t, err)
	require.NoError(t, req.SetState(types.RequestState_APPROVED))
	req.SetRequestReason("operator requested application access")
	req.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {strconv.Itoa(ttlMinutes)},
	})
	return req
}

func (f *vaeAppAccessTestFixture) serverWithRoles(t *testing.T, identity authz.LocalUser, state authz.AdminActionAuthState) *auth.ServerWithRoles {
	t.Helper()
	ctx := t.Context()
	authContext, err := authz.ContextForLocalUser(ctx, identity, f.pack.tlsServer.AuthServer.AuthServer.Services, f.pack.tlsServer.ClusterName(), true)
	require.NoError(t, err)
	authContext.AdminActionAuthState = state
	return auth.NewServerWithRoles(f.pack.tlsServer.Auth(), f.pack.tlsServer.AuthServer.AuditLog, *authContext)
}

func (f *vaeAppAccessTestFixture) issueCert(ctx context.Context, client *authclient.Client, expires time.Time, withSSH bool, requestIDs ...string) (*proto.Certs, error) {
	req := proto.UserCertsRequest{
		TLSPublicKey:   f.pack.tlsPubKey,
		Username:       "vae-user",
		Expires:        expires,
		AccessRequests: requestIDs,
	}
	if withSSH {
		req.SSHPublicKey = f.pack.sshPubKey
	}
	return client.GenerateUserCerts(ctx, req)
}

func TestVAEAppAccessRequestServerWithRolesRequiresMFA(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)

	t.Run("PM requires MFA", func(t *testing.T) {
		server := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthUnauthorized)
		_, err := server.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
		require.Error(t, err)
	})
	t.Run("PM with MFA creates the grant", func(t *testing.T) {
		server := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
		created, err := server.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
		require.NoError(t, err)
		require.True(t, created.GetState().IsApproved())
	})
	t.Run("VAE caller cannot create a grant for another VAE", func(t *testing.T) {
		identity := authz.LocalUser{Username: "vae-user", Identity: tlsca.Identity{
			Username: "vae-user",
			Groups:   []string{teleport.VAEBaseRole},
			Expires:  f.pack.tlsServer.Clock().Now().Add(4 * time.Hour),
		}}
		server := f.serverWithRoles(t, identity, authz.AdminActionAuthMFAVerified)
		_, err := server.CreateAccessRequestV2(ctx, f.request(t, "other-vae-user", f.resource))
		require.Error(t, err)
	})
	t.Run("PM cannot create a node or SSH grant", func(t *testing.T) {
		server := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
		node := types.ResourceAccessID{Id: types.ResourceID{ClusterName: f.pack.clusterName, Kind: types.KindNode, Name: "prod"}}
		_, err := server.CreateAccessRequestV2(ctx, f.request(t, "vae-user", node))
		require.Error(t, err)
	})
}

func TestVAEAppAccessRequestManagerCanReadOnlyExactVAEGrants(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)
	pm := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)

	grant, err := pm.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
	require.NoError(t, err)

	// Bypass the normal creation API to model malformed historical data. The PM
	// read exception must not disclose it merely because it carries the VAE
	// annotation and temporary role.
	nonVAEUser, err := types.NewUser("non-vae-user")
	require.NoError(t, err)
	nonVAEUser.SetRoles(nil)
	_, err = f.pack.tlsServer.Auth().UpsertUser(ctx, nonVAEUser)
	require.NoError(t, err)
	invalidTarget := f.request(t, nonVAEUser.GetName(), f.resource)
	require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, invalidTarget))
	unrelated, err := services.NewAccessRequest("vae-user", "editor")
	require.NoError(t, err)
	require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, unrelated))
	stored, err := f.pack.tlsServer.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{})
	require.NoError(t, err)
	require.Len(t, stored, 3)
	var persistedGrant types.AccessRequest
	for _, request := range stored {
		if request.GetName() == grant.GetName() {
			persistedGrant = request
			break
		}
	}
	require.NotNil(t, persistedGrant)
	require.True(t, teleport.IsVAEAppAccessRequest(persistedGrant.GetRoles(), persistedGrant.GetSystemAnnotations()))

	waitForAccessRequests(t, ctx, f.pack.tlsServer.Auth(), func(accessRequests []*types.AccessRequestV3) bool {
		for _, request := range accessRequests {
			if request.GetName() == grant.GetName() {
				return true
			}
		}
		return false
	})
	requests, err := pm.GetAccessRequests(ctx, types.AccessRequestFilter{})
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.Equal(t, grant.GetName(), requests[0].GetName())
	invalidTTL := f.request(t, "vae-user", f.resource)
	invalidTTL.GetSystemAnnotations()[teleport.VAEAccessTTLAnnotationKey] = []string{"9999"}
	require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, invalidTTL))

	for _, id := range []string{invalidTarget.GetName(), invalidTTL.GetName(), unrelated.GetName()} {
		requests, err = pm.GetAccessRequests(ctx, types.AccessRequestFilter{ID: id})
		require.NoError(t, err)
		require.Empty(t, requests)
	}
	require.Error(t, pm.SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID: invalidTarget.GetName(),
		State:     types.RequestState_DENIED,
	}))
	require.Error(t, pm.SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID: invalidTTL.GetName(),
		State:     types.RequestState_DENIED,
	}))

	viewerRole, err := types.NewRole("viewer", types.RoleSpecV6{})
	require.NoError(t, err)
	_, err = f.pack.tlsServer.Auth().UpsertRole(ctx, viewerRole)
	require.NoError(t, err)
	viewer, err := types.NewUser("viewer-user")
	require.NoError(t, err)
	viewer.SetRoles([]string{viewerRole.GetName()})
	_, err = f.pack.tlsServer.Auth().UpsertUser(ctx, viewer)
	require.NoError(t, err)
	viewerIdentity := authz.LocalUser{Username: viewer.GetName(), Identity: tlsca.Identity{
		Username: viewer.GetName(),
		Groups:   []string{viewerRole.GetName()},
		Expires:  f.pack.tlsServer.Clock().Now().Add(time.Hour),
	}}
	requests, err = f.serverWithRoles(t, viewerIdentity, authz.AdminActionAuthMFAVerified).GetAccessRequests(ctx, types.AccessRequestFilter{})
	require.NoError(t, err)
	require.Empty(t, requests)

	activePM := f.pmIdentity
	activePM.Identity.ActiveRequests = []string{"other-request"}
	requests, err = f.serverWithRoles(t, activePM, authz.AdminActionAuthMFAVerified).GetAccessRequests(ctx, types.AccessRequestFilter{})
	require.NoError(t, err)
	require.Empty(t, requests)
}

func TestVAEAppAccessGrantRemainsRevocableWhenApplicationIsOffline(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)
	pm := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
	grant, err := pm.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
	require.NoError(t, err)

	servers, err := f.pack.tlsServer.Auth().GetApplicationServers(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Len(t, servers, 1)
	require.NoError(t, f.pack.tlsServer.Auth().DeleteApplicationServer(
		ctx, servers[0].GetNamespace(), servers[0].GetHostID(), servers[0].GetName(),
	))

	requests, err := pm.GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.GetName()})
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.NoError(t, pm.SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID: grant.GetName(),
		State:     types.RequestState_DENIED,
	}))
}

func TestVAEAppCertificateBindsExactApprovedGrant(t *testing.T) {
	ctx := t.Context()

	t.Run("issues a web session certificate bound to the exact grant", func(t *testing.T) {
		f := newVAEAppAccessTestFixture(t, ctx)
		server := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
		grant, err := server.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
		require.NoError(t, err)

		certs, err := f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(3*time.Hour), true, grant.GetName())
		require.NoError(t, err)
		tlsCert, err := tlsca.ParseCertificatePEM(certs.TLS)
		require.NoError(t, err)
		identity, err := tlsca.FromSubject(tlsCert.Subject, tlsCert.NotAfter)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{teleport.VAEBaseRole, teleport.VAEAppAccessRequestRole}, identity.Groups)
		require.Equal(t, []string{grant.GetName()}, identity.ActiveRequests)
		require.Equal(t, []types.ResourceAccessID{f.resource}, identity.AllowedResourceAccessIDs)
		require.False(t, tlsCert.NotAfter.After(grant.GetAccessExpiry()))

		sshCert, err := sshutils.ParseCertificate(certs.SSH)
		require.NoError(t, err)
		sshIdentity, err := sshca.DecodeIdentity(sshCert)
		require.NoError(t, err)
		require.Empty(t, sshIdentity.AllowedResourceAccessIDs)
		require.NotContains(t, sshIdentity.Principals, "root")
	})

	t.Run("rejects denied, expired, multiple, mismatched, and static grants", func(t *testing.T) {
		t.Run("denied", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			require.NoError(t, f.pack.tlsServer.Auth().SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: grant.GetName(), State: types.RequestState_DENIED}))
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.Error(t, err)
		})
		t.Run("expired", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			grant.SetAccessExpiry(f.pack.tlsServer.Clock().Now().Add(-time.Minute))
			grant.SetExpiry(grant.GetAccessExpiry())
			require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, grant))
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.Error(t, err)
		})
		t.Run("malformed ttl", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			grant.GetSystemAnnotations()[teleport.VAEAccessTTLAnnotationKey] = []string{"9999"}
			require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, grant))
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.Error(t, err)
		})
		t.Run("multiple request IDs", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			second := grant.Copy()
			second.SetName(uuid.NewString())
			require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, second))
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName(), second.GetName())
			require.Error(t, err)
		})
		t.Run("mismatched stored resource", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			createTestAppServerV3(t, f.pack.tlsServer.Auth(), "other-plant-app", map[string]string{"env": "plant", "vs-id": "vs-2"})
			grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			certs, err := f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.NoError(t, err)
			elevatedCert, err := tls.X509KeyPair(certs.TLS, f.pack.tlsPrivKey)
			require.NoError(t, err)
			elevatedClient, err := f.pack.tlsServer.NewClientWithCert(elevatedCert)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, elevatedClient.Close()) })
			renewed, err := f.issueCert(ctx, elevatedClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false)
			require.NoError(t, err)
			renewedTLSCert, err := tlsca.ParseCertificatePEM(renewed.TLS)
			require.NoError(t, err)
			renewedIdentity, err := tlsca.FromSubject(renewedTLSCert.Subject, renewedTLSCert.NotAfter)
			require.NoError(t, err)
			require.Equal(t, []string{grant.GetName()}, renewedIdentity.ActiveRequests)
			require.Equal(t, []types.ResourceAccessID{f.resource}, renewedIdentity.AllowedResourceAccessIDs)
			grant.SetRequestedResourceAccessIDs([]types.ResourceAccessID{{Id: types.ResourceID{ClusterName: f.pack.clusterName, Kind: types.KindApp, Name: "other-plant-app"}}})
			require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, grant))
			_, err = f.issueCert(ctx, elevatedClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false)
			require.Error(t, err)
		})
		t.Run("static temporary role", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			user, err := f.pack.tlsServer.Auth().GetUser(ctx, "vae-user", false)
			require.NoError(t, err)
			user.SetRoles([]string{teleport.VAEBaseRole, teleport.VAEAppAccessRequestRole})
			_, err = f.pack.tlsServer.Auth().UpsertUser(ctx, user)
			require.NoError(t, err)
			_, err = f.pack.tlsServer.NewClient(authtest.TestUser("vae-user"))
			require.Error(t, err)
		})
	})
}

func TestVAEAppPersistedGrantInvariantsFailClosed(t *testing.T) {
	ctx := t.Context()

	for _, ttlMinutes := range []int{5, 180} {
		t.Run(strconv.Itoa(ttlMinutes)+" minute grant is listed and issues a certificate", func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			pm := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
			grant, err := pm.CreateAccessRequestV2(ctx, f.requestWithTTL(t, "vae-user", f.resource, ttlMinutes))
			require.NoError(t, err)
			requests, err := pm.GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.GetName()})
			require.NoError(t, err)
			require.Len(t, requests, 1)
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.NoError(t, err)
		})
	}

	for _, tt := range []struct {
		name   string
		mutate func(types.AccessRequest)
	}{
		{
			name: "five minute annotation with three hour expiry",
			mutate: func(grant types.AccessRequest) {
				expires := grant.GetCreationTime().Add(teleport.VAEAccessMaxDuration)
				grant.GetSystemAnnotations()[teleport.VAEAccessTTLAnnotationKey] = []string{"5"}
				grant.SetAccessExpiry(expires)
				grant.SetExpiry(expires)
				grant.SetMaxDuration(expires)
				grant.SetSessionTLL(expires)
			},
		},
		{
			name: "empty reason",
			mutate: func(grant types.AccessRequest) {
				grant.SetRequestReason(" \t")
			},
		},
		{
			name: "future assume start",
			mutate: func(grant types.AccessRequest) {
				start := grant.GetCreationTime().Add(time.Minute)
				expires := start.Add(time.Hour)
				grant.SetCreationTime(start)
				grant.SetAssumeStartTime(start)
				grant.SetAccessExpiry(expires)
				grant.SetExpiry(expires)
				grant.SetMaxDuration(expires)
				grant.SetSessionTLL(expires)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newVAEAppAccessTestFixture(t, ctx)
			pm := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
			grant, err := pm.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
			require.NoError(t, err)
			tt.mutate(grant)
			require.NoError(t, f.pack.tlsServer.Auth().UpsertAccessRequest(ctx, grant))
			waitForAccessRequests(t, ctx, f.pack.tlsServer.Auth(), func(requests []*types.AccessRequestV3) bool {
				return len(requests) == 1 && requests[0].GetName() == grant.GetName() &&
					!teleport.IsActiveVAEAppAccessGrant(requests[0], f.pack.tlsServer.Clock().Now())
			})
			requests, err := pm.GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.GetName()})
			require.NoError(t, err)
			require.Empty(t, requests)
			require.Error(t, pm.SetAccessRequestState(ctx, types.AccessRequestUpdate{
				RequestID: grant.GetName(),
				State:     types.RequestState_DENIED,
			}))
			_, err = f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
			require.Error(t, err)
		})
	}
}

// TestVAEAppAccessExposesOnlyGrantedApplication exercises the authorization
// path used for application listing and direct application routing. A VAE
// certificate is scoped to the exact App A resource, so App B cannot become
// visible or reachable just because it has the same eligible labels.
func TestVAEAppAccessExposesOnlyGrantedApplication(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)
	otherAppServer := createTestAppServerV3(t, f.pack.tlsServer.Auth(), "other-plant-app", map[string]string{"env": "plant", "vs-id": "vs-2"})

	grant, err := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified).CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
	require.NoError(t, err)
	// An approved request alone does not expose resources. The VAE must first
	// renew the web session with the exact request ID.
	beforeActivation := f.serverWithRoles(t, authz.LocalUser{Username: "vae-user", Identity: tlsca.Identity{
		Username: "vae-user",
		Groups:   []string{teleport.VAEBaseRole},
		Expires:  f.pack.tlsServer.Clock().Now().Add(time.Hour),
	}}, authz.AdminActionAuthUnauthorized)
	apps, err := beforeActivation.GetApplicationServers(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Empty(t, apps)
	nodes, err := beforeActivation.GetNodes(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Empty(t, nodes)

	certs, err := f.issueCert(ctx, f.vaeClient, f.pack.tlsServer.Clock().Now().Add(time.Hour), false, grant.GetName())
	require.NoError(t, err)
	tlsCert, err := tlsca.ParseCertificatePEM(certs.TLS)
	require.NoError(t, err)
	identity, err := tlsca.FromSubject(tlsCert.Subject, tlsCert.NotAfter)
	require.NoError(t, err)

	vae := f.serverWithRoles(t, authz.LocalUser{Username: identity.Username, Identity: *identity}, authz.AdminActionAuthUnauthorized)
	apps, err = vae.GetApplicationServers(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, f.resource.GetResourceID().Name, apps[0].GetApp().GetName())

	// A direct App B lookup uses the same resource checker as application
	// routing and must be denied, not merely hidden in the application list.
	authContext, err := authz.ContextForLocalUser(ctx, authz.LocalUser{Username: identity.Username, Identity: *identity}, f.pack.tlsServer.AuthServer.AuthServer.Services, f.pack.tlsServer.ClusterName(), true)
	require.NoError(t, err)
	require.NoError(t, authContext.Checker.CheckAccess(apps[0].GetApp(), services.AccessState{MFAVerified: true}))
	err = authContext.Checker.CheckAccess(otherAppServer.GetApp(), services.AccessState{MFAVerified: true})
	require.True(t, trace.IsAccessDenied(err), "direct access to App B must be denied: %v", err)

	// The temporary application role exposes no nodes, and certificate issuance
	// above already rejects an SSH key for this exact grant.
	nodes, err = vae.GetNodes(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Empty(t, nodes)
}

func TestVAEAppCreationRejectsCraftedRequests(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)
	for name, roles := range map[string][]string{
		"mixed-user":   {teleport.VAEBaseRole, teleport.VAEManagerRole},
		"non-vae-user": {teleport.VAEManagerRole},
	} {
		user, err := types.NewUser(name)
		require.NoError(t, err)
		user.SetRoles(roles)
		_, err = f.pack.tlsServer.Auth().UpsertUser(ctx, user)
		require.NoError(t, err)
	}
	createTestAppServerV3(t, f.pack.tlsServer.Auth(), "missing-vs-id", map[string]string{"env": "plant"})
	createTestAppServerV3(t, f.pack.tlsServer.Auth(), "non-plant", map[string]string{"env": "office", "vs-id": "vs-2"})
	pm := f.serverWithRoles(t, f.pmIdentity, authz.AdminActionAuthMFAVerified)
	for _, tt := range []struct {
		name   string
		mutate func(types.AccessRequest)
	}{
		{"mixed permanent roles", func(r types.AccessRequest) { r.(*types.AccessRequestV3).Spec.User = "mixed-user" }},
		{"non VAE target", func(r types.AccessRequest) { r.(*types.AccessRequestV3).Spec.User = "non-vae-user" }},
		{"self grant", func(r types.AccessRequest) { r.(*types.AccessRequestV3).Spec.User = "pm-user" }},
		{"missing target", func(r types.AccessRequest) { r.(*types.AccessRequestV3).Spec.User = "missing-user" }},
		{"wrong role", func(r types.AccessRequest) { r.SetRoles([]string{teleport.VAEManagerRole}) }},
		{"extra role", func(r types.AccessRequest) {
			r.SetRoles([]string{teleport.VAEAppAccessRequestRole, teleport.VAEBaseRole})
		}},
		{"wrong annotation", func(r types.AccessRequest) {
			r.GetSystemAnnotations()[teleport.VAEAccessWorkflowAnnotationKey] = []string{"other"}
		}},
		{"extra annotation", func(r types.AccessRequest) { r.GetSystemAnnotations()["other"] = []string{"value"} }},
		{"missing annotation", func(r types.AccessRequest) { r.SetSystemAnnotations(nil) }},
		{"empty reason", func(r types.AccessRequest) { r.SetRequestReason(" \t") }},
		{"below minimum TTL", func(r types.AccessRequest) {
			r.GetSystemAnnotations()[teleport.VAEAccessTTLAnnotationKey] = []string{"4"}
		}},
		{"above maximum TTL", func(r types.AccessRequest) {
			r.GetSystemAnnotations()[teleport.VAEAccessTTLAnnotationKey] = []string{"181"}
		}},
		{"no resources", func(r types.AccessRequest) { r.SetRequestedResourceIDs(nil) }},
		{"two resources", func(r types.AccessRequest) {
			r.SetRequestedResourceIDs([]types.ResourceID{f.resource.Id, {ClusterName: f.pack.clusterName, Kind: types.KindApp, Name: "other-app"}})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := f.request(t, "vae-user", f.resource)
			tt.mutate(req)
			_, err := pm.CreateAccessRequestV2(ctx, req)
			require.Error(t, err)
		})
	}
	for _, tt := range []struct {
		name   string
		mutate func(*types.ResourceAccessID)
	}{
		{"remote cluster", func(r *types.ResourceAccessID) { r.Id.ClusterName = "leaf" }},
		{"wildcard cluster", func(r *types.ResourceAccessID) { r.Id.ClusterName = "*" }},
		{"empty cluster", func(r *types.ResourceAccessID) { r.Id.ClusterName = "" }},
		{"wildcard app", func(r *types.ResourceAccessID) { r.Id.Name = "*" }},
		{"missing app", func(r *types.ResourceAccessID) { r.Id.Name = "missing" }},
		{"missing vs-id", func(r *types.ResourceAccessID) { r.Id.Name = "missing-vs-id" }},
		{"non plant app", func(r *types.ResourceAccessID) { r.Id.Name = "non-plant" }},
		{"node", func(r *types.ResourceAccessID) { r.Id.Kind = types.KindNode }},
		{"subresource", func(r *types.ResourceAccessID) { r.Id.SubResourceName = "subresource" }},
		{"constraints", func(r *types.ResourceAccessID) {
			r.Constraints = &types.ResourceConstraints{Details: &types.ResourceConstraints_Ssh{Ssh: &types.SSHResourceConstraints{Logins: []string{"root"}}}}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := f.request(t, "vae-user", f.resource)
			resource := f.resource
			tt.mutate(&resource)
			req.SetRequestedResourceIDs(nil)
			req.SetRequestedResourceAccessIDs([]types.ResourceAccessID{resource})
			_, err := pm.CreateAccessRequestV2(ctx, req)
			require.Error(t, err)
		})
	}
	requests, err := f.pack.tlsServer.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{})
	require.NoError(t, err)
	require.Empty(t, requests, "rejected requests must not persist or consume a claim")
	_, err = pm.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
	require.NoError(t, err)
}

func TestVAEAppPMCannotPerformGenericMutations(t *testing.T) {
	ctx := t.Context()
	f := newVAEAppAccessTestFixture(t, ctx)
	pm, err := f.pack.tlsServer.NewClient(authtest.TestUser("pm-user"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pm.Close()) })
	user, err := types.NewUser("unauthorized-user")
	require.NoError(t, err)
	user.SetRoles([]string{teleport.VAEManagerRole})
	_, err = pm.CreateUser(ctx, user)
	require.True(t, trace.IsAccessDenied(err), "create user: %v", err)
	_, err = pm.UpsertUser(ctx, user)
	require.True(t, trace.IsAccessDenied(err), "update user: %v", err)
	role, err := types.NewRole("unauthorized-role", types.RoleSpecV6{})
	require.NoError(t, err)
	_, err = pm.UpsertRole(ctx, role)
	require.True(t, trace.IsAccessDenied(err), "update role: %v", err)
	lock, err := types.NewLock("unauthorized-lock", types.LockSpecV2{Target: types.LockTarget{User: "vae-user"}})
	require.NoError(t, err)
	require.True(t, trace.IsAccessDenied(pm.UpsertLock(ctx, lock)))
	require.True(t, trace.IsAccessDenied(pm.DeleteUserAppSessions(ctx, &proto.DeleteUserAppSessionsRequest{Username: "vae-user"})))
	_, err = pm.CreateAppSession(ctx, &proto.CreateAppSessionRequest{Username: "vae-user", PublicAddr: "plant.example.com", ClusterName: f.pack.clusterName})
	require.True(t, trace.IsAccessDenied(err), "create someone else's app session: %v", err)
	request, err := services.NewAccessRequest("vae-user", teleport.VAEManagerRole)
	require.NoError(t, err)
	_, err = pm.CreateAccessRequestV2(ctx, request)
	require.True(t, trace.IsAccessDenied(err), "create arbitrary request: %v", err)
	_, err = f.vaeClient.CreateAccessRequestV2(ctx, f.request(t, "vae-user", f.resource))
	require.True(t, trace.IsAccessDenied(err), "VAE self grant: %v", err)
}
