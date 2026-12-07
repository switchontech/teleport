/*
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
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

package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gravitational/trace"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/api/utils/sshutils"
	"github.com/gravitational/teleport/lib/auth/authclient"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/sshca"
	"github.com/gravitational/teleport/lib/tlsca"
)

func TestReadVAEAccessCreateRequest(t *testing.T) {
	t.Parallel()

	valid := `{"username":"vae","applicationName":"app-a","ttlMinutes":30,"reason":"scheduled work"}`
	for _, tt := range []struct {
		name        string
		contentType string
		body        string
		wantErr     bool
	}{
		{name: "valid", contentType: "application/json", body: valid},
		{name: "wrong content type", contentType: "text/plain", body: valid, wantErr: true},
		{name: "unknown authority field", contentType: "application/json", body: valid[:len(valid)-1] + `,"roles":["admin"]}`, wantErr: true},
		{name: "browser supplied cluster", contentType: "application/json", body: valid[:len(valid)-1] + `,"clusterName":"leaf"}`, wantErr: true},
		{name: "browser supplied expiry", contentType: "application/json", body: valid[:len(valid)-1] + `,"expires":"2099-01-01T00:00:00Z"}`, wantErr: true},
		{name: "browser supplied labels", contentType: "application/json", body: valid[:len(valid)-1] + `,"labels":{"env":"plant"}}`, wantErr: true},
		{name: "fractional ttl", contentType: "application/json", body: `{"username":"vae","applicationName":"app-a","ttlMinutes":5.5,"reason":"scheduled work"}`, wantErr: true},
		{name: "multiple values", contentType: "application/json", body: valid + valid, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(tt.body))
			r.Header.Set("Content-Type", tt.contentType)
			got, err := readVAEAccessCreateRequest(r)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "vae", got.Username)
			require.Equal(t, "app-a", got.ApplicationName)
			require.Equal(t, 30, got.TTLMinutes)
		})
	}
}

func TestVAEAccessGrantFilteringAndDTO(t *testing.T) {
	t.Parallel()

	request, err := services.NewAccessRequestWithResources("vae-user", []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: "root", Kind: types.KindApp, Name: "plant-app"},
	}})
	require.NoError(t, err)
	require.NoError(t, request.SetState(types.RequestState_APPROVED))
	request.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"60"},
	})
	request.SetRequestReason("planned maintenance")
	created := time.Now().UTC()
	expires := created.Add(time.Hour)
	request.SetCreationTime(created)
	request.SetAssumeStartTime(created)
	request.SetAccessExpiry(expires)
	request.SetExpiry(expires)
	request.SetMaxDuration(expires)
	request.SetSessionTLL(expires)

	apps := map[string]vaeAccessApplication{
		"plant-app": {Name: "plant-app", DisplayName: "Plant desktop"},
	}
	grant, ok := makeVAEAccessGrant(request, "root", apps, true, created)
	require.True(t, ok)
	require.Equal(t, "vae-user", grant.Username)
	require.Equal(t, "plant-app", grant.ApplicationName)

	encoded, err := json.Marshal(grant)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), teleport.VAEAppAccessRequestRole)
	require.NotContains(t, string(encoded), teleport.VAEAccessWorkflowAnnotationKey)
	require.NotContains(t, string(encoded), teleport.VAEAccessTTLAnnotationKey)
	require.NotContains(t, string(encoded), "resource")
	require.NotContains(t, string(encoded), "uri")

	offlineGrant, ok := makeVAEAccessGrant(request, "root", nil, true, created)
	require.True(t, ok)
	require.Equal(t, "plant-app", offlineGrant.ApplicationDisplayName)

	request.SetSystemAnnotations(nil)
	_, ok = makeVAEAccessGrant(request, "root", apps, true, created)
	require.False(t, ok)

	request.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"5"},
	})
	longExpiry := created.Add(teleport.VAEAccessMaxDuration)
	request.SetAccessExpiry(longExpiry)
	request.SetExpiry(longExpiry)
	request.SetMaxDuration(longExpiry)
	request.SetSessionTLL(longExpiry)
	_, ok = makeVAEAccessGrant(request, "root", apps, true, created)
	require.False(t, ok)
	require.False(t, isDeniableVAEAccessRequest(request, "root", created))

	request.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"60"},
	})
	request.SetAccessExpiry(expires)
	request.SetExpiry(expires)
	request.SetMaxDuration(expires)
	request.SetSessionTLL(expires)
	request.SetRequestReason(" \t")
	_, ok = makeVAEAccessGrant(request, "root", apps, true, created)
	require.False(t, ok)

	request.SetRequestReason("planned maintenance")
	request.SetCreationTime(created.Add(time.Minute))
	request.SetAssumeStartTime(created.Add(time.Minute))
	request.SetAccessExpiry(created.Add(61 * time.Minute))
	request.SetExpiry(created.Add(61 * time.Minute))
	request.SetMaxDuration(created.Add(61 * time.Minute))
	request.SetSessionTLL(created.Add(61 * time.Minute))
	_, ok = makeVAEAccessGrant(request, "root", apps, true, created)
	require.False(t, ok)
	require.False(t, isDeniableVAEAccessRequest(request, "root", created))
}

func TestVAEAccessEligibilityAndRoleHelpers(t *testing.T) {
	t.Parallel()

	app, err := types.NewAppV3(types.Metadata{Name: "plant-app", Labels: map[string]string{"env": "plant", "vs-id": "vs-1"}}, types.AppSpecV3{URI: "http://private.example"})
	require.NoError(t, err)
	require.True(t, isEligibleVAEApplication(app))
	app.Metadata.Labels["vs-id"] = ""
	require.False(t, isEligibleVAEApplication(app))

	require.True(t, hasExactVAEBaseRole([]string{teleport.VAEBaseRole}))
	require.False(t, hasExactVAEBaseRole([]string{teleport.VAEBaseRole, "viewer"}))
	require.True(t, isVAEAccessManager([]string{teleport.VAEManagerRole}))
	require.True(t, isVAEAccessManager([]string{teleport.RentARootPermanentRootRole}))
	require.False(t, isVAEAccessManager([]string{teleport.VAEAppAccessRequestRole}))
}

func TestVAEAccessAPIErrorHidesWorkflowRole(t *testing.T) {
	t.Parallel()

	err := vaeAccessAPIError(trace.BadParameter("invalid role %q", teleport.VAEAppAccessRequestRole))
	require.Error(t, err)
	require.NotContains(t, err.Error(), teleport.VAEAppAccessRequestRole)
}

func TestVAEAccessHandlersCapabilityAndGrantFlow(t *testing.T) {
	ctx := context.Background()
	env := newWebPack(t, 1)
	proxy := env.proxies[0]

	vaeRole, err := types.NewRole(teleport.VAEBaseRole, types.RoleSpecV6{})
	require.NoError(t, err)
	pmRole, err := types.NewRole(teleport.VAEManagerRole, types.RoleSpecV6{})
	require.NoError(t, err)
	superAdminRole, err := types.NewRole(teleport.RentARootPermanentRootRole, types.RoleSpecV6{})
	require.NoError(t, err)
	temporaryRole, err := types.NewRole(teleport.VAEAppAccessRequestRole, types.RoleSpecV6{
		Allow:   types.RoleConditions{AppLabels: types.Labels{"env": {"plant"}}},
		Options: types.RoleOptions{MaxSessionTTL: types.Duration(teleport.VAEAccessMaxDuration), DisconnectExpiredCert: types.NewBool(true)},
	})
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertRole(ctx, temporaryRole)
	require.NoError(t, err)

	pm := proxy.authPack(t, "pm@example.com", []types.Role{pmRole})
	superAdmin := proxy.authPack(t, "super-admin@example.com", []types.Role{superAdminRole})
	vae := proxy.authPack(t, "vae@example.com", []types.Role{vaeRole})
	vaeFiveMinutes := proxy.authPack(t, "boundary-five@example.com", []types.Role{vaeRole})
	vaeThreeHours := proxy.authPack(t, "boundary-three-hours@example.com", []types.Role{vaeRole})
	unrelated := proxy.authPack(t, "viewer@example.com", nil)
	app, err := types.NewAppV3(types.Metadata{Name: "plant-app", Labels: map[string]string{"env": "plant", "vs-id": "vs-1"}}, types.AppSpecV3{URI: "http://private.example"})
	require.NoError(t, err)
	appServer, err := types.NewAppServerV3FromApp(app, "localhost", "plant-host")
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertApplicationServer(ctx, appServer)
	require.NoError(t, err)
	ineligibleApp, err := types.NewAppV3(types.Metadata{Name: "office-app", Labels: map[string]string{"env": "office", "vs-id": "vs-2"}}, types.AppSpecV3{URI: "http://also-private.example"})
	require.NoError(t, err)
	ineligibleServer, err := types.NewAppServerV3FromApp(ineligibleApp, "localhost", "office-host")
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertApplicationServer(ctx, ineligibleServer)
	require.NoError(t, err)

	base := pm.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access")
	t.Run("no grant returns JSON null", func(t *testing.T) {
		response, err := vae.clt.Get(ctx, base+"/mine", url.Values{})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.Code())
		require.JSONEq(t, "null", string(response.Bytes()))
	})
	catalogEndpoint := base + "/catalog"
	for _, pack := range []*authPack{vae, unrelated} {
		response, err := pack.clt.Get(ctx, catalogEndpoint, url.Values{})
		require.Error(t, err)
		require.Equal(t, http.StatusForbidden, response.Code())
	}
	response, err := pm.clt.Get(ctx, catalogEndpoint, url.Values{})
	require.NoError(t, err)
	var catalog vaeAccessCatalog
	require.NoError(t, json.Unmarshal(response.Bytes(), &catalog))
	require.Equal(t, []vaeAccessUser{
		{Username: vaeFiveMinutes.user},
		{Username: vaeThreeHours.user},
		{Username: vae.user},
	}, catalog.Users)
	require.Equal(t, []vaeAccessApplication{{Name: "plant-app", DisplayName: "plant-app"}}, catalog.Applications)
	require.NotContains(t, string(response.Bytes()), "private.example")
	require.NotContains(t, string(response.Bytes()), "vs-id")
	require.NotContains(t, string(response.Bytes()), "office-app")
	require.NotContains(t, string(response.Bytes()), "also-private.example")
	response, err = superAdmin.clt.Get(ctx, catalogEndpoint, url.Values{})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code())

	grantEndpoint := base + "/grants"
	input := vaeAccessCreateRequest{Username: vae.user, ApplicationName: "plant-app", TTLMinutes: 30, Reason: "scheduled work"}
	for _, pack := range []*authPack{vae, unrelated} {
		response, err = pack.clt.PostJSON(ctx, grantEndpoint, input)
		require.Error(t, err)
		require.Equal(t, http.StatusForbidden, response.Code())
	}
	response, err = pm.clt.PostJSON(ctx, grantEndpoint, vaeAccessCreateRequest{Username: vae.user, ApplicationName: "plant-app", TTLMinutes: 4, Reason: "scheduled work"})
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, response.Code())

	response, err = pm.clt.PostJSON(ctx, grantEndpoint, input)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code(), string(response.Bytes()))
	var grant vaeAccessGrant
	require.NoError(t, json.Unmarshal(response.Bytes(), &grant))
	require.Equal(t, vae.user, grant.Username)
	require.Equal(t, "plant-app", grant.ApplicationName)
	response, err = pm.clt.PostJSON(ctx, grantEndpoint, input)
	require.Error(t, err)
	require.Equal(t, http.StatusConflict, response.Code())

	stored, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.ID})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, stored[0].GetState().IsApproved())
	require.True(t, teleport.IsVAEAppAccessRequest(stored[0].GetRoles(), stored[0].GetSystemAnnotations()))

	for _, tt := range []struct {
		name string
		user string
		ttl  int
	}{
		{name: "minimum five minutes", user: vaeFiveMinutes.user, ttl: 5},
		{name: "maximum three hours", user: vaeThreeHours.user, ttl: 180},
	} {
		t.Run(tt.name, func(t *testing.T) {
			grantor := pm
			if tt.ttl == 180 {
				// Super-admin uses the same narrow server-side workflow rather
				// than a separate, broader grant path.
				grantor = superAdmin
			}
			response, err := grantor.clt.PostJSON(ctx, grantEndpoint, vaeAccessCreateRequest{
				Username:        tt.user,
				ApplicationName: "plant-app",
				TTLMinutes:      tt.ttl,
				Reason:          "boundary validation",
			})
			require.NoError(t, err)
			var boundaryGrant vaeAccessGrant
			require.NoError(t, json.Unmarshal(response.Bytes(), &boundaryGrant))
			boundaryRequests, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: boundaryGrant.ID})
			require.NoError(t, err)
			require.Len(t, boundaryRequests, 1)
			require.True(t, teleport.IsVAEAppAccessRequest(boundaryRequests[0].GetRoles(), boundaryRequests[0].GetSystemAnnotations()))
			require.Equal(t, tt.user, boundaryRequests[0].GetUser())
			require.Equal(t, []types.ResourceAccessID{{Id: types.ResourceID{
				ClusterName: env.server.ClusterName(), Kind: types.KindApp, Name: "plant-app",
			}}}, boundaryRequests[0].GetAllRequestedResourceIDs())
			require.Equal(t, time.Duration(tt.ttl)*time.Minute, boundaryRequests[0].GetAccessExpiry().Sub(boundaryRequests[0].GetCreationTime()))
			require.Equal(t, boundaryRequests[0].GetAccessExpiry(), boundaryRequests[0].GetMaxDuration())
		})
	}

	// A malformed record must remain invisible even to the Web API invoked by a
	// super-admin, whose broad Auth client can list ordinary access requests.
	malformed, err := services.NewAccessRequestWithResources(pm.user, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: env.server.ClusterName(), Kind: types.KindApp, Name: "plant-app"},
	}})
	require.NoError(t, err)
	require.NoError(t, malformed.SetState(types.RequestState_APPROVED))
	malformed.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"60"},
	})
	malformed.SetAccessExpiry(time.Now().UTC().Add(time.Hour))
	malformed.SetExpiry(time.Now().UTC().Add(time.Hour))
	_, err = env.server.Auth().Services.CreateAccessRequestV2(ctx, malformed)
	require.Error(t, err)
	malformedTTL, err := services.NewAccessRequestWithResources(vae.user, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: env.server.ClusterName(), Kind: types.KindApp, Name: "plant-app"},
	}})
	require.NoError(t, err)
	require.NoError(t, malformedTTL.SetState(types.RequestState_APPROVED))
	malformedTTL.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"9999"},
	})
	malformedTTL.SetAccessExpiry(time.Now().UTC().Add(time.Hour))
	malformedTTL.SetExpiry(time.Now().UTC().Add(time.Hour))
	_, err = env.server.Auth().Services.CreateAccessRequestV2(ctx, malformedTTL)
	require.NoError(t, err)
	futureStart, err := services.NewAccessRequestWithResources(vae.user, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: env.server.ClusterName(), Kind: types.KindApp, Name: "plant-app"},
	}})
	require.NoError(t, err)
	require.NoError(t, futureStart.SetState(types.RequestState_APPROVED))
	futureStart.SetRequestReason("scheduled work")
	futureStart.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"60"},
	})
	futureCreated := env.clock.Now().UTC().Add(time.Minute)
	futureExpires := futureCreated.Add(time.Hour)
	futureStart.SetCreationTime(futureCreated)
	futureStart.SetAssumeStartTime(futureCreated)
	futureStart.SetAccessExpiry(futureExpires)
	futureStart.SetExpiry(futureExpires)
	futureStart.SetMaxDuration(futureExpires)
	futureStart.SetSessionTLL(futureExpires)
	require.NoError(t, env.server.Auth().Services.UpsertAccessRequest(ctx, futureStart))

	grants, err := pm.clt.Get(ctx, grantEndpoint, url.Values{})
	require.NoError(t, err)
	var managedGrants []vaeAccessGrant
	require.NoError(t, json.Unmarshal(grants.Bytes(), &managedGrants))
	require.Len(t, managedGrants, 3)
	require.Contains(t, managedGrants, grant)
	grants, err = superAdmin.clt.Get(ctx, grantEndpoint, url.Values{})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(grants.Bytes(), &managedGrants))
	require.Len(t, managedGrants, 3)
	require.Contains(t, managedGrants, grant)

	mine, err := vae.clt.Get(ctx, vae.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access", "mine"), url.Values{})
	require.NoError(t, err)
	var myGrant vaeAccessGrant
	require.NoError(t, json.Unmarshal(mine.Bytes(), &myGrant))
	require.Equal(t, grant.ID, myGrant.ID)
	require.Empty(t, myGrant.Username)

	response, err = vae.clt.PostJSON(ctx, vae.clt.Endpoint("webapi", "sessions", "web", "renew"), renewSessionRequest{AccessRequestID: grant.ID})
	require.NoError(t, err)
	elevated := proxy.authPackFromResponse(t, response)
	require.Len(t, elevated.cookies, 1)
	elevatedSessionID := decodeSessionCookie(t, elevated.cookies[0].Value)
	elevatedSession, err := proxy.client.GetWebSession(ctx, types.GetWebSessionRequest{User: vae.user, SessionID: elevatedSessionID})
	require.NoError(t, err)
	require.Equal(t, grant.ID, elevatedSession.GetConsumedAccessRequestID())
	tlsCert, err := tlsca.ParseCertificatePEM(elevatedSession.GetTLSCert())
	require.NoError(t, err)
	tlsIdentity, err := tlsca.FromSubject(tlsCert.Subject, tlsCert.NotAfter)
	require.NoError(t, err)
	require.Equal(t, []types.ResourceAccessID{{Id: types.ResourceID{
		ClusterName: env.server.ClusterName(), Kind: types.KindApp, Name: "plant-app",
	}}}, tlsIdentity.AllowedResourceAccessIDs)
	sshCert, err := sshutils.ParseCertificate(elevatedSession.GetPub())
	require.NoError(t, err)
	sshIdentity, err := sshca.DecodeIdentity(sshCert)
	require.NoError(t, err)
	require.Empty(t, sshIdentity.AllowedResourceAccessIDs)

	revokeEndpoint := grantEndpoint + "/" + grant.ID + "/revoke"
	response, err = unrelated.clt.PostJSON(ctx, revokeEndpoint, struct{}{})
	require.Error(t, err)
	require.Equal(t, http.StatusForbidden, response.Code())
	response, err = pm.clt.PostJSON(ctx, grantEndpoint+"/"+malformedTTL.GetName()+"/revoke", struct{}{})
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, response.Code())
	response, err = superAdmin.clt.PostJSON(ctx, grantEndpoint+"/"+futureStart.GetName()+"/revoke", struct{}{})
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, response.Code())
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: futureStart.GetName()})
	require.NoError(t, err)
	require.True(t, stored[0].GetState().IsApproved())
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.ID})
	require.NoError(t, err)
	require.True(t, stored[0].GetState().IsApproved())
	response, err = pm.clt.PostJSON(ctx, revokeEndpoint, struct{}{})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code())
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.ID})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, stored[0].GetState().IsDenied())
	for range 3 {
		response, err = pm.clt.PostJSON(ctx, grantEndpoint, input)
		require.NoError(t, err)
		var replacement vaeAccessGrant
		require.NoError(t, json.Unmarshal(response.Bytes(), &replacement))
		response, err = pm.clt.PostJSON(ctx, grantEndpoint+"/"+replacement.ID+"/revoke", struct{}{})
		require.NoError(t, err)
	}
	lock, err := env.server.Auth().GetLock(ctx, "vae-app-access-"+grant.ID)
	require.NoError(t, err)
	require.Equal(t, types.LockTarget{AccessRequest: grant.ID}, lock.Target())
	// History is a snapshot: removing the source application must not affect it.
	require.NoError(t, env.server.Auth().DeleteApplicationServer(ctx, appServer.GetNamespace(), appServer.GetHostID(), appServer.GetName()))

	historyEndpoint := base + "/history"
	for _, pack := range []*authPack{vae, unrelated, elevated} {
		response, err = pack.clt.Get(ctx, historyEndpoint, url.Values{})
		require.Error(t, err)
		require.Equal(t, http.StatusForbidden, response.Code())
	}
	for _, pack := range []*authPack{pm, superAdmin} {
		response, err = pack.clt.Get(ctx, historyEndpoint, url.Values{"limit": {"1"}})
		require.NoError(t, err)
		var history vaeAccessHistoryPage
		require.NoError(t, json.Unmarshal(response.Bytes(), &history))
		require.Len(t, history.Items, 1)
		entry := history.Items[0]
		require.Equal(t, vae.user, entry.Username)
		require.Equal(t, "plant-app", entry.ApplicationName)
		require.Equal(t, "plant-app", entry.ApplicationDisplayName)
		require.Equal(t, pm.user, entry.GrantedBy)
		require.Equal(t, "scheduled work", entry.Reason)
		require.Equal(t, "REVOKED", entry.Status)
		require.Equal(t, pm.user, entry.RevokedBy)
		require.NotEmpty(t, entry.EndedAt)
		require.NotContains(t, string(response.Bytes()), "private.example")
		require.NotContains(t, string(response.Bytes()), grant.ID)
		require.NotContains(t, string(response.Bytes()), "retention")
	}
	response, err = pm.clt.Get(ctx, historyEndpoint, url.Values{"limit": {"1"}})
	require.NoError(t, err)
	var firstHistoryPage vaeAccessHistoryPage
	require.NoError(t, json.Unmarshal(response.Bytes(), &firstHistoryPage))
	require.Len(t, firstHistoryPage.Items, 1)
	require.NotEmpty(t, firstHistoryPage.NextKey)
	var cursor map[string]any
	cursorBytes, err := base64.RawURLEncoding.DecodeString(firstHistoryPage.NextKey)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(cursorBytes, &cursor))
	cursor["r"] = "forged-request-id"
	cursorBytes, err = json.Marshal(cursor)
	require.NoError(t, err)
	response, err = pm.clt.Get(ctx, historyEndpoint, url.Values{"startKey": {base64.RawURLEncoding.EncodeToString(cursorBytes)}})
	require.Error(t, err)
	require.Equal(t, http.StatusForbidden, response.Code())

	response, err = pm.clt.Get(ctx, historyEndpoint, url.Values{"limit": {"1"}, "startKey": {firstHistoryPage.NextKey}})
	require.NoError(t, err)
	var secondHistoryPage vaeAccessHistoryPage
	require.NoError(t, json.Unmarshal(response.Bytes(), &secondHistoryPage))
	require.Len(t, secondHistoryPage.Items, 1)
	response, err = pm.clt.Get(ctx, historyEndpoint, url.Values{"startKey": {"not-a-token"}})
	require.Error(t, err)
	require.Equal(t, http.StatusForbidden, response.Code())
	response, err = pm.clt.Get(ctx, historyEndpoint, url.Values{"limit": {"101"}})
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, response.Code())
	response, err = pm.clt.Get(ctx, pm.clt.Endpoint("webapi", "sites", "leaf", "vae-access", "history"), url.Values{})
	require.Error(t, err)
}

func TestVAEAccessEmptyCatalog(t *testing.T) {
	env := newWebPack(t, 1)
	role, err := types.NewRole(teleport.VAEManagerRole, types.RoleSpecV6{})
	require.NoError(t, err)
	pm := env.proxies[0].authPack(t, "pm@example.com", []types.Role{role})
	response, err := pm.clt.Get(t.Context(), pm.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access", "catalog"), url.Values{})
	require.NoError(t, err)
	require.JSONEq(t, `{"users":[],"applications":[]}`, string(response.Bytes()))
}

type vaeAccessDeletionClient struct {
	authclient.ClientI
	listSessions  func(context.Context, int, string, string) ([]types.WebSession, string, error)
	deleteSession func(context.Context, types.DeleteAppSessionRequest) error
}

func (c *vaeAccessDeletionClient) ListAppSessions(ctx context.Context, size int, token, user string) ([]types.WebSession, string, error) {
	return c.listSessions(ctx, size, token, user)
}

func (c *vaeAccessDeletionClient) DeleteAppSession(ctx context.Context, req types.DeleteAppSessionRequest) error {
	return c.deleteSession(ctx, req)
}

func TestVAEAccessRevocationMFAAndSessionCleanup(t *testing.T) {
	for _, failDeletion := range []bool{false, true} {
		name := "successful cleanup"
		if failDeletion {
			name = "cleanup failure retains lock"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			env := newWebPack(t, 1)
			proxy := env.proxies[0]
			pmRole, err := types.NewRole(teleport.VAEManagerRole, types.RoleSpecV6{})
			require.NoError(t, err)
			vaeRole, err := types.NewRole(teleport.VAEBaseRole, types.RoleSpecV6{})
			require.NoError(t, err)
			temporaryRole, err := types.NewRole(teleport.VAEAppAccessRequestRole, types.RoleSpecV6{
				Allow:   types.RoleConditions{AppLabels: types.Labels{"env": {"plant"}}},
				Options: types.RoleOptions{MaxSessionTTL: types.Duration(teleport.VAEAccessMaxDuration), DisconnectExpiredCert: types.NewBool(true)},
			})
			require.NoError(t, err)
			_, err = env.server.Auth().UpsertRole(ctx, temporaryRole)
			require.NoError(t, err)
			pm := proxy.authPack(t, "pm@example.com", []types.Role{pmRole})
			vae := proxy.authPack(t, "vae@example.com", []types.Role{vaeRole})
			application, err := types.NewAppV3(types.Metadata{Name: "desktop", Labels: map[string]string{"env": "plant", "vs-id": "vs-1"}}, types.AppSpecV3{URI: "http://localhost:8080"})
			require.NoError(t, err)
			server, err := types.NewAppServerV3FromApp(application, "host", "host-id")
			require.NoError(t, err)
			_, err = env.server.Auth().UpsertApplicationServer(ctx, server)
			require.NoError(t, err)
			setWebAuthnForRentARootReview(t, ctx, env)
			device := registerRentARootReviewDevice(t, ctx, env, pm.user)
			endpoint := pm.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access", "grants")
			input := vaeAccessCreateRequest{Username: vae.user, ApplicationName: application.GetName(), TTLMinutes: 30, Reason: "support"}
			response, err := pm.clt.PostJSON(ctx, endpoint, input)
			require.Error(t, err)
			require.Equal(t, http.StatusForbidden, response.Code())
			requests, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{User: vae.user})
			require.NoError(t, err)
			require.Empty(t, requests)

			createGrant := func() vaeAccessGrant {
				body, err := json.Marshal(input)
				require.NoError(t, err)
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
				require.NoError(t, err)
				request.Header.Set("Content-Type", "application/json")
				pm.clt.SetAuthHeader(request.Header)
				request.Header.Set("Teleport-MFA-Response", rentARootAdminActionHeader(t, ctx, pm, device))
				httpResponse, err := pm.clt.HTTPClient().Do(request)
				require.NoError(t, err)
				defer httpResponse.Body.Close()
				responseBody, err := io.ReadAll(httpResponse.Body)
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, httpResponse.StatusCode, string(responseBody))
				var grant vaeAccessGrant
				require.NoError(t, json.Unmarshal(responseBody, &grant))
				return grant
			}
			grant := createGrant()
			activatedSessions := make(chan *authPack, 2)
			activate := func(requestID string) []byte {
				vae.clt.HTTPClient().Jar.SetCookies(&proxy.webURL, vae.cookies)
				response, err := vae.clt.PostJSON(ctx, vae.clt.Endpoint("webapi", "sessions", "web", "renew"), renewSessionRequest{AccessRequestID: requestID})
				require.NoError(t, err)
				active := proxy.authPackFromResponse(t, response)
				activatedSessions <- active
				session, err := env.server.Auth().GetWebSession(ctx, types.GetWebSessionRequest{User: vae.user, SessionID: decodeSessionCookie(t, active.cookies[0].Value)})
				require.NoError(t, err)
				return session.GetTLSCert()
			}
			session, err := types.NewWebSession("vae-session", types.KindAppSession, types.WebSessionSpecV2{User: vae.user, TLSCert: activate(grant.ID), Expires: env.clock.Now().Add(time.Hour)})
			require.NoError(t, err)
			require.NoError(t, env.server.Auth().UpsertAppSession(ctx, session))
			oldActive := <-activatedSessions
			otherSession, err := types.NewWebSession("other-session", types.KindAppSession, types.WebSessionSpecV2{User: pm.user, Expires: env.clock.Now().Add(time.Hour)})
			require.NoError(t, err)
			require.NoError(t, env.server.Auth().UpsertAppSession(ctx, otherSession))

			var deletionCalls atomic.Int32
			original := proxy.handler.handler.cfg.ProxyClient
			proxy.handler.handler.cfg.ProxyClient = &vaeAccessDeletionClient{ClientI: original, listSessions: func(ctx context.Context, size int, token, user string) ([]types.WebSession, string, error) {
				deletionCalls.Add(1)
				lock, err := env.server.Auth().GetLock(ctx, "vae-app-access-"+grant.ID)
				if err != nil {
					return nil, "", trace.Wrap(err)
				}
				requests, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.ID})
				if err != nil {
					return nil, "", trace.Wrap(err)
				}
				if user != vae.user || lock.Target().AccessRequest != grant.ID || len(requests) != 1 || !requests[0].GetState().IsDenied() {
					return nil, "", trace.BadParameter("session cleanup happened before authorized lock and denial")
				}
				// Interleave G2 creation/activation after G1 denial but before cleanup.
				replacement := createGrant()
				replacementSession, err := types.NewWebSession("replacement-session", types.KindAppSession, types.WebSessionSpecV2{User: vae.user, TLSCert: activate(replacement.ID), Expires: env.clock.Now().Add(time.Hour)})
				require.NoError(t, err)
				require.NoError(t, env.server.Auth().UpsertAppSession(ctx, replacementSession))
				return original.ListAppSessions(ctx, size, token, user)
			}, deleteSession: func(ctx context.Context, req types.DeleteAppSessionRequest) error {
				if failDeletion {
					return trace.ConnectionProblem(nil, "injected cleanup failure")
				}
				return original.DeleteAppSession(ctx, req)
			}}
			revokeEndpoint := endpoint + "/" + grant.ID + "/revoke"
			for _, caller := range []*authPack{vae, pm} {
				response, err = caller.clt.PostJSON(ctx, revokeEndpoint, struct{}{})
				require.Error(t, err)
				require.Equal(t, http.StatusForbidden, response.Code())
			}
			require.Zero(t, deletionCalls.Load(), "unauthorized or MFA-less calls must not delete sessions")
			_, err = env.server.Auth().GetLock(ctx, "vae-app-access-"+grant.ID)
			require.True(t, trace.IsNotFound(err))
			response, err = postRentARootReview(ctx, pm, revokeEndpoint, rentARootAdminActionHeader(t, ctx, pm, device))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.Code(), "durable revocation must not require a PM cleanup retry")
			require.EqualValues(t, 1, deletionCalls.Load())
			var replacementActive *authPack
			select {
			case replacementActive = <-activatedSessions:
			default:
				t.Fatal("cleanup did not interleave replacement-grant activation")
			}
			lock, err := env.server.Auth().GetLock(ctx, "vae-app-access-"+grant.ID)
			require.NoError(t, err)
			require.Equal(t, grant.ID, lock.Target().AccessRequest)
			requests, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: grant.ID})
			require.NoError(t, err)
			require.Len(t, requests, 1)
			require.True(t, requests[0].GetState().IsDenied())
			_, err = env.server.Auth().GetAppSession(ctx, types.GetAppSessionRequest{SessionID: session.GetName()})
			if failDeletion {
				require.NoError(t, err)
			} else {
				require.True(t, trace.IsNotFound(err))
			}
			for range 2 {
				require.NoError(t, services.DeleteAppSessionsForAccessRequests(ctx, original, vae.user, map[string]struct{}{grant.ID: {}}))
				_, err = env.server.Auth().GetAppSession(ctx, types.GetAppSessionRequest{SessionID: "replacement-session"})
				require.NoError(t, err, "G1 cleanup and retries must preserve G2's session")
				response, err := replacementActive.clt.Get(ctx, replacementActive.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access", "mine"), nil)
				require.NoError(t, err, "G2's activated identity must remain authorized")
				var replacementGrant vaeAccessGrant
				require.NoError(t, json.Unmarshal(response.Bytes(), &replacementGrant))
				require.NotEmpty(t, replacementGrant.ID)
				require.NotEqual(t, grant.ID, replacementGrant.ID)
			}
			_, err = oldActive.clt.Get(ctx, oldActive.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "vae-access", "mine"), nil)
			require.True(t, trace.IsAccessDenied(err), "G1's activated identity must remain blocked")
			_, err = env.server.Auth().GetAppSession(ctx, types.GetAppSessionRequest{SessionID: session.GetName()})
			require.True(t, trace.IsNotFound(err), "retry must finish deleting G1")
			_, err = env.server.Auth().GetAppSession(ctx, types.GetAppSessionRequest{SessionID: otherSession.GetName()})
			require.NoError(t, err, "another user's session must survive")
		})
	}
}
