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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gravitational/roundtrip"
	"github.com/gravitational/trace"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/client/proto"
	"github.com/gravitational/teleport/api/constants"
	"github.com/gravitational/teleport/api/defaults"
	mfav1 "github.com/gravitational/teleport/api/gen/proto/go/teleport/mfa/v1"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/api/utils/sshutils"
	"github.com/gravitational/teleport/lib/auth/authtest"
	wantypes "github.com/gravitational/teleport/lib/auth/webauthntypes"
	"github.com/gravitational/teleport/lib/client"
	"github.com/gravitational/teleport/lib/modules"
	"github.com/gravitational/teleport/lib/modules/modulestest"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/sshca"
	"github.com/gravitational/teleport/lib/tlsca"
)

func TestReadRentARootCreateRequest(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		body string
		want rentARootCreateRequest
		err  bool
	}{
		{name: "exact body", body: `{"nodeId":"node-id","reason":"incident"}`, want: rentARootCreateRequest{NodeID: "node-id", Reason: "incident"}},
		{name: "missing reason", body: `{"nodeId":"node-id"}`, want: rentARootCreateRequest{NodeID: "node-id"}},
		{name: "unknown field", body: `{"nodeId":"node-id","reason":"incident","roles":["admin"]}`, err: true},
		{name: "multiple values", body: `{"nodeId":"node-id","reason":"incident"}{}`, err: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", bytes.NewBufferString(tt.body))
			r.Header.Set("Content-Type", "application/json")
			got, err := readRentARootCreateRequest(r)
			if tt.err {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestRentARootRequestFiltering(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	request := newRentARootRequest(t, "cluster", "node-id")
	request.SetExpiry(now.Add(time.Hour))
	request.SetAccessExpiry(now.Add(time.Hour))

	resource, ok := rentARootNodeResource(request, "cluster")
	require.True(t, ok)
	require.Equal(t, "node-id", resource.Name)
	require.True(t, isPendingRentARootRequest(request, "cluster", now))
	require.True(t, isDeniableRentARootRequest(request, "cluster", now))
	require.False(t, isDeniableRentARootRequest(request, "other-cluster", now))

	require.NoError(t, request.SetState(types.RequestState_DENIED))
	require.False(t, isPendingRentARootRequest(request, "cluster", now))
	require.False(t, isDeniableRentARootRequest(request, "cluster", now))

	request.SetSystemAnnotations(map[string][]string{"other": {"value"}})
	_, ok = rentARootNodeResource(request, "cluster")
	require.False(t, ok)
}

func TestCurrentRentARootReviewerRequests(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	makeRequest := func(state types.RequestState, expiry, accessExpiry time.Time) types.AccessRequest {
		request := newRentARootRequest(t, "cluster", "node-id")
		require.NoError(t, request.SetState(state))
		request.SetExpiry(expiry)
		request.SetAccessExpiry(accessExpiry)
		return request
	}

	for _, tt := range []struct {
		name    string
		request types.AccessRequest
		want    bool
	}{
		{
			name:    "pending before metadata expiry",
			request: makeRequest(types.RequestState_PENDING, now.Add(time.Minute), now.Add(time.Minute)),
			want:    true,
		},
		{
			name:    "approved before access expiry",
			request: makeRequest(types.RequestState_APPROVED, now.Add(-time.Minute), now.Add(time.Minute)),
			want:    true,
		},
		{
			name:    "denied while retained",
			request: makeRequest(types.RequestState_DENIED, now.Add(time.Minute), now.Add(time.Minute)),
			want:    true,
		},
		{
			name:    "expired pending",
			request: makeRequest(types.RequestState_PENDING, now.Add(-time.Minute), now.Add(time.Minute)),
			want:    false,
		},
		{
			name:    "expired approved",
			request: makeRequest(types.RequestState_APPROVED, now.Add(time.Minute), now.Add(-time.Minute)),
			want:    false,
		},
		{
			name:    "expired denied",
			request: makeRequest(types.RequestState_DENIED, now.Add(-time.Minute), now.Add(time.Minute)),
			want:    false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resource, exactWorkflow := rentARootNodeResource(tt.request, "cluster")
			require.Equal(t, "node-id", resource.Name)
			require.Equal(t, tt.want, exactWorkflow && isCurrentRentARootRequest(tt.request, now))
		})
	}

	unrelated := newRentARootRequest(t, "cluster", "node-id")
	unrelated.SetSystemAnnotations(map[string][]string{"unrelated": {"workflow"}})
	_, exactWorkflow := rentARootNodeResource(unrelated, "cluster")
	require.False(t, exactWorkflow)
}

func TestDeniableRentARootRequestUsesCurrentStateExpiry(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	makeRequest := func(state types.RequestState, metadataExpiry, accessExpiry time.Time) types.AccessRequest {
		request := newRentARootRequest(t, "cluster", "node-id")
		require.NoError(t, request.SetState(state))
		request.SetExpiry(metadataExpiry)
		request.SetAccessExpiry(accessExpiry)
		return request
	}

	for _, tt := range []struct {
		name    string
		request types.AccessRequest
		want    bool
	}{
		{
			name:    "pending uses metadata expiry",
			request: makeRequest(types.RequestState_PENDING, now.Add(time.Minute), now.Add(-time.Minute)),
			want:    true,
		},
		{
			name:    "approved shown by access expiry remains deniable after metadata expiry",
			request: makeRequest(types.RequestState_APPROVED, now.Add(-time.Minute), now.Add(time.Minute)),
			want:    true,
		},
		{
			name:    "approved with expired access is not deniable despite metadata expiry",
			request: makeRequest(types.RequestState_APPROVED, now.Add(time.Minute), now.Add(-time.Minute)),
			want:    false,
		},
		{
			name:    "denied is not actionable",
			request: makeRequest(types.RequestState_DENIED, now.Add(time.Minute), now.Add(time.Minute)),
			want:    false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isDeniableRentARootRequest(tt.request, "cluster", now))
		})
	}
}

func TestRentARootResponseDoesNotSerializeWorkflowInternals(t *testing.T) {
	t.Parallel()

	request := newRentARootRequest(t, "cluster", "node-id")
	request.SetRequestReason("incident")
	response := makeRentARootRequestForResource(request, types.ResourceID{
		ClusterName: "cluster",
		Kind:        types.KindNode,
		Name:        "node-id",
	}, false)
	encoded, err := json.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "roles")
	require.NotContains(t, string(encoded), "annotations")
	require.NotContains(t, string(encoded), teleport.RentARootAccessRequestRole)
	require.NotContains(t, string(encoded), "alice")
}

func TestWithoutRentARootRole(t *testing.T) {
	t.Parallel()

	require.Equal(t, []string{"viewer", "reviewer"}, withoutRentARootRole([]string{
		"viewer", teleport.RentARootAccessRequestRole, "reviewer",
	}))
}

func TestRentARootCreateHandlerUsesAuthServerTimestamp(t *testing.T) {
	ctx := context.Background()
	env := newWebPack(t, 1)
	proxy := env.proxies[0]

	rootRole, err := types.NewRole(teleport.RentARootAccessRequestRole, types.RoleSpecV6{
		Allow: types.RoleConditions{
			Logins:     []string{"root"},
			NodeLabels: types.Labels{types.Wildcard: {types.Wildcard}},
		},
		Options: types.RoleOptions{MaxSessionTTL: types.Duration(teleport.RentARootAccessDuration)},
	})
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertRole(ctx, rootRole)
	require.NoError(t, err)

	requesterRole, err := types.NewRole("root-requester", types.RoleSpecV6{
		Allow: types.RoleConditions{
			Logins:     []string{"test"},
			NodeLabels: types.Labels{types.Wildcard: {types.Wildcard}},
			Request: &types.AccessRequestConditions{
				SearchAsRoles: []string{teleport.RentARootAccessRequestRole},
				MaxDuration:   types.Duration(teleport.RentARootAccessDuration),
				Reason:        &types.AccessRequestConditionsReason{Mode: types.RequestReasonModeRequired},
				Annotations: map[string][]string{
					teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
				},
			},
		},
	})
	require.NoError(t, err)
	pack := proxy.authPack(t, "root-requester@example.com", []types.Role{requesterRole})
	nodes, err := env.server.Auth().GetNodes(ctx, "default")
	require.NoError(t, err)
	require.NotEmpty(t, nodes)
	endpoint := pack.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests")
	response, err := pack.clt.PostJSON(ctx, endpoint, rentARootCreateRequest{NodeID: nodes[0].GetName(), Reason: "incident"})
	require.NoError(t, err)

	var created rentARootRequest
	require.NoError(t, json.Unmarshal(response.Bytes(), &created))
	require.Equal(t, types.RequestState_PENDING.String(), created.State)
	require.Empty(t, created.User)
	require.Equal(t, created.Created.Add(teleport.RentARootPendingDuration), created.MetadataExpiry)
	require.Equal(t, created.MetadataExpiry, created.AccessExpiry)

	stored, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: created.ID})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, teleport.IsRentARootAccessRequest(stored[0].GetRoles(), stored[0].GetSystemAnnotations()))
	require.Equal(t, stored[0].GetCreationTime().Add(teleport.RentARootPendingDuration), stored[0].Expiry())
	require.Equal(t, stored[0].Expiry(), stored[0].GetAccessExpiry())

	mine, err := pack.clt.Get(ctx, pack.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests", "mine"), url.Values{})
	require.NoError(t, err)
	var myRequests []rentARootRequest
	require.NoError(t, json.Unmarshal(mine.Bytes(), &myRequests))
	require.Len(t, myRequests, 1)
	require.Equal(t, created.ID, myRequests[0].ID)

	_, err = pack.clt.PostJSON(ctx, pack.clt.Endpoint("webapi", "sites", "remote-cluster", "rent-a-root", "requests"), rentARootCreateRequest{NodeID: nodes[0].GetName(), Reason: "incident"})
	require.Error(t, err)
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{User: pack.user})
	require.NoError(t, err)
	require.Len(t, stored, 1)
}

// The role/watcher tests cover eligibility and root exclusion, the dynamic
// access tests cover expiry and duplicate-state races, and the auth tests cover
// raw certificate issuance. This exercise proves the remaining web-session
// handoff and its trait-scoped enforcement point without an SSH fixture.
func TestRentARootActivationRenewsScopedSession(t *testing.T) {
	modulestest.SetTestModules(t, modulestest.Modules{TestBuildType: modules.BuildOSS})
	ctx := context.Background()
	env := newWebPack(t, 1)
	env.clock.Advance(time.Second - time.Duration(env.clock.Now().Nanosecond()))
	proxy := env.proxies[0]

	rootRole, err := types.NewRole(teleport.RentARootAccessRequestRole, types.RoleSpecV6{
		Allow: types.RoleConditions{
			Logins:     []string{"root"},
			NodeLabels: types.Labels{types.Wildcard: {types.Wildcard}},
		},
		Options: types.RoleOptions{
			MaxSessionTTL: types.Duration(teleport.RentARootAccessDuration),
			SSHFileCopy:   types.NewBoolOption(true),
			ForwardAgent:  false,
		},
	})
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertRole(ctx, rootRole)
	require.NoError(t, err)

	requesterRole, err := types.NewRole("root-requester", types.RoleSpecV6{
		Allow: types.RoleConditions{
			Logins:               []string{"test"},
			NodeLabels:           types.Labels{types.Wildcard: {types.Wildcard}},
			AppLabels:            types.Labels{types.Wildcard: {types.Wildcard}},
			WindowsDesktopLabels: types.Labels{types.Wildcard: {types.Wildcard}},
			Request: &types.AccessRequestConditions{
				SearchAsRoles: []string{teleport.RentARootAccessRequestRole},
				MaxDuration:   types.Duration(teleport.RentARootAccessDuration),
				Reason:        &types.AccessRequestConditionsReason{Mode: types.RequestReasonModeRequired},
				Annotations: map[string][]string{
					teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
				},
			},
		},
		Options: types.RoleOptions{SSHFileCopy: types.NewBoolOption(true), ForwardAgent: false},
	})
	require.NoError(t, err)
	pack := proxy.authPack(t, "root-requester@example.com", []types.Role{requesterRole})
	oldPack := proxy.authPackFromPack(t, pack)
	nodes, err := env.server.Auth().GetNodes(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	response, err := pack.clt.PostJSON(ctx, pack.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests"), rentARootCreateRequest{
		NodeID: nodes[0].GetName(),
		Reason: "incident",
	})
	require.NoError(t, err)
	var created rentARootRequest
	require.NoError(t, json.Unmarshal(response.Bytes(), &created))

	env.clock.Advance(time.Second)
	approvalTime := env.clock.Now().UTC()
	require.NoError(t, env.server.Auth().SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID: created.ID,
		State:     types.RequestState_APPROVED,
	}))
	approved, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: created.ID})
	require.NoError(t, err)
	require.Len(t, approved, 1)
	require.Equal(t, approvalTime.Add(teleport.RentARootAccessDuration), approved[0].GetAccessExpiry())

	response, err = pack.clt.PostJSON(ctx, pack.clt.Endpoint("webapi", "sessions", "web", "renew"), renewSessionRequest{AccessRequestID: created.ID})
	require.NoError(t, err)
	rootPack := proxy.authPackFromResponse(t, response)
	require.Len(t, rootPack.cookies, 1)
	rootSessionID := decodeSessionCookie(t, rootPack.cookies[0].Value)
	rootSession, err := proxy.client.GetWebSession(ctx, types.GetWebSessionRequest{User: pack.user, SessionID: rootSessionID})
	require.NoError(t, err)
	require.Equal(t, created.ID, rootSession.GetConsumedAccessRequestID())
	require.Equal(t, approved[0].GetAccessExpiry(), rootSession.GetExpiryTime())

	sshCert, err := sshutils.ParseCertificate(rootSession.GetPub())
	require.NoError(t, err)
	sshIdentity, err := sshca.DecodeIdentity(sshCert)
	require.NoError(t, err)
	require.Equal(t, approved[0].GetAccessExpiry(), time.Unix(int64(sshCert.ValidBefore), 0).UTC())
	require.ElementsMatch(t, []string{"root-requester", teleport.RentARootAccessRequestRole}, sshIdentity.Roles)
	require.Contains(t, sshIdentity.Principals, "test")
	require.Contains(t, sshIdentity.Principals, "root")
	require.Equal(t, []types.ResourceAccessID{{Id: types.ResourceID{
		ClusterName: env.server.ClusterName(),
		Kind:        types.KindNode,
		Name:        nodes[0].GetName(),
	}}}, sshIdentity.AllowedResourceAccessIDs)

	tlsCert, err := tlsca.ParseCertificatePEM(rootSession.GetTLSCert())
	require.NoError(t, err)
	require.Equal(t, approved[0].GetAccessExpiry(), tlsCert.NotAfter)
	tlsIdentity, err := tlsca.FromSubject(tlsCert.Subject, tlsCert.NotAfter)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{created.ID}, tlsIdentity.ActiveRequests)
	require.Empty(t, tlsIdentity.AllowedResourceAccessIDs)
	sshAccessInfo := services.AccessInfoFromLocalSSHIdentity(sshIdentity)
	sshChecker, err := services.NewAccessChecker(sshAccessInfo, env.server.ClusterName(), env.server.Auth())
	require.NoError(t, err)
	sshState, err := services.AccessStateFromSSHIdentity(ctx, sshIdentity, sshChecker, env.server.Auth())
	require.NoError(t, err)
	require.NoError(t, sshChecker.CheckAccess(nodes[0], sshState, services.NewLoginMatcher("root")))
	secondNode, err := types.NewServerWithLabels("node-b", types.KindNode, types.ServerSpecV2{}, nil)
	require.NoError(t, err)
	// The SSH certificate's node resource scope applies to every SSH login,
	// including the ordinary base login on a different node.
	require.Error(t, sshChecker.CheckAccess(secondNode, sshState, services.NewLoginMatcher("test")))
	require.Error(t, sshChecker.CheckAccess(secondNode, sshState, services.NewLoginMatcher("root")))

	// The TLS/web identity is intentionally unscoped, so normal web visibility
	// of other nodes, apps, and desktops is unaffected by the root SSH grant.
	tlsAccessInfo, err := services.AccessInfoFromLocalTLSIdentity(*tlsIdentity)
	require.NoError(t, err)
	tlsChecker, err := services.NewAccessChecker(tlsAccessInfo, env.server.ClusterName(), env.server.Auth())
	require.NoError(t, err)
	tlsState, err := services.AccessStateFromTLSIdentity(ctx, tlsIdentity, tlsChecker, env.server.Auth())
	require.NoError(t, err)
	require.NoError(t, tlsChecker.CheckAccess(secondNode, tlsState, services.NewLoginMatcher("test")))
	app, err := types.NewAppV3(types.Metadata{Name: "http-app"}, types.AppSpecV3{URI: "http://localhost"})
	require.NoError(t, err)
	require.NoError(t, tlsChecker.CheckAccess(app, tlsState))
	desktop, err := types.NewWindowsDesktopV3("desktop", nil, types.WindowsDesktopSpecV3{Addr: "localhost:3389"})
	require.NoError(t, err)
	require.NoError(t, tlsChecker.CheckAccess(desktop, tlsState))
	require.True(t, sshChecker.CanCopyFiles())
	require.False(t, sshChecker.CanForwardAgents())

	// Renewal replaces the browser cookie but does not log the prior session out.
	oldPack.validateAPI(ctx, t)
	response, err = rootPack.clt.PostJSON(ctx, rootPack.clt.Endpoint("webapi", "sessions", "web", "renew"), renewSessionRequest{Switchback: true})
	require.NoError(t, err)
	basePack := proxy.authPackFromResponse(t, response)
	baseSessionID := decodeSessionCookie(t, basePack.cookies[0].Value)
	baseSession, err := proxy.client.GetWebSession(ctx, types.GetWebSessionRequest{User: pack.user, SessionID: baseSessionID})
	require.NoError(t, err)
	require.Empty(t, baseSession.GetConsumedAccessRequestID())
	baseCert, err := sshutils.ParseCertificate(baseSession.GetPub())
	require.NoError(t, err)
	baseIdentity, err := sshca.DecodeIdentity(baseCert)
	require.NoError(t, err)
	require.Equal(t, []string{"root-requester"}, baseIdentity.Roles)
	require.NotContains(t, baseIdentity.Principals, "root")
	require.Empty(t, baseIdentity.AllowedResourceAccessIDs)
}

func TestRentARootReviewerHandlersAuthorizeAndRequireMFA(t *testing.T) {
	ctx := context.Background()
	env := newWebPack(t, 1)
	proxy := env.proxies[0]

	reviewer := proxy.authPack(t, "reviewer@example.com", []types.Role{rentARootReviewerRole(t, "root-reviewer", types.VerbList, types.VerbRead, types.VerbUpdate)})
	noList := proxy.authPack(t, "no-list@example.com", []types.Role{rentARootReviewerRole(t, "no-list", types.VerbRead, types.VerbUpdate)})
	noRead := proxy.authPack(t, "no-read@example.com", []types.Role{rentARootReviewerRole(t, "no-read", types.VerbList, types.VerbUpdate)})
	noUpdate := proxy.authPack(t, "no-update@example.com", []types.Role{rentARootReviewerRole(t, "no-update", types.VerbList, types.VerbRead)})
	normal := proxy.authPack(t, "normal@example.com", nil)

	nodes, err := env.server.Auth().GetNodes(ctx, defaults.Namespace)
	require.NoError(t, err)
	require.NotEmpty(t, nodes)

	now := time.Now().UTC()
	crossUserRequest := newRentARootRequestForUser(t, "requester@example.com", env.server.ClusterName(), nodes[0].GetName())
	crossUserRequest.SetRequestReason("production incident")
	crossUserRequest.SetExpiry(now.Add(time.Hour))
	crossUserRequest.SetAccessExpiry(now.Add(time.Hour))
	require.NoError(t, env.server.Auth().UpsertAccessRequest(ctx, crossUserRequest))

	unrelatedRequest, err := services.NewAccessRequest("someone@example.com", "unrelated-role")
	require.NoError(t, err)
	unrelatedRequest.SetExpiry(now.Add(time.Hour))
	require.NoError(t, env.server.Auth().UpsertAccessRequest(ctx, unrelatedRequest))

	requestsEndpoint := reviewer.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests")
	for _, pack := range []*authPack{noList, noRead, noUpdate, normal} {
		response, err := pack.clt.Get(ctx, requestsEndpoint, url.Values{})
		require.Error(t, err)
		require.NotNil(t, response)
		require.Equal(t, http.StatusForbidden, response.Code())
	}

	response, err := reviewer.clt.Get(ctx, requestsEndpoint, url.Values{})
	require.NoError(t, err)
	var requests []rentARootRequest
	require.NoError(t, json.Unmarshal(response.Bytes(), &requests))
	require.Len(t, requests, 1)
	require.Equal(t, crossUserRequest.GetName(), requests[0].ID)
	require.Equal(t, crossUserRequest.GetUser(), requests[0].User)
	require.Equal(t, nodes[0].GetName(), requests[0].NodeID)
	require.NotContains(t, string(response.Bytes()), "unrelated-role")
	require.NotContains(t, string(response.Bytes()), teleport.RentARootAccessRequestRole)

	// The action endpoint makes the backend's update permission and MFA checks;
	// do not rely on the browser route to enforce either one.
	approveEndpoint := reviewer.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests", crossUserRequest.GetName(), "approve")
	response, err = noUpdate.clt.PostJSON(ctx, approveEndpoint, nil)
	require.Error(t, err)
	require.NotNil(t, response)
	require.Equal(t, http.StatusForbidden, response.Code())

	response, err = normal.clt.PostJSON(ctx, approveEndpoint, nil)
	require.Error(t, err)
	require.NotNil(t, response)
	require.Equal(t, http.StatusForbidden, response.Code())

	setWebAuthnForRentARootReview(t, ctx, env)
	// Missing list or read is denied at the action boundary before a request is
	// looked up or an otherwise-valid admin-action assertion is consumed.
	for _, pack := range []*authPack{noList, noRead} {
		device := registerRentARootReviewDevice(t, ctx, env, pack.user)
		response, err = postRentARootReview(ctx, pack, approveEndpoint, rentARootAdminActionHeader(t, ctx, pack, device))
		require.NoError(t, err)
		require.NotNil(t, response)
		require.Equal(t, http.StatusForbidden, response.Code())

		stored, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: crossUserRequest.GetName()})
		require.NoError(t, err)
		require.Len(t, stored, 1)
		require.True(t, stored[0].GetState().IsPending())
	}

	device := registerRentARootReviewDevice(t, ctx, env, reviewer.user)

	response, err = reviewer.clt.PostJSON(ctx, approveEndpoint, nil)
	require.Error(t, err)
	require.NotNil(t, response)
	require.Equal(t, http.StatusForbidden, response.Code())

	response, err = postRentARootReview(ctx, reviewer, approveEndpoint, rentARootAdminActionHeader(t, ctx, reviewer, device))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code())
	stored, err := env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: crossUserRequest.GetName()})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, stored[0].GetState().IsApproved())
	locks, err := env.server.Auth().GetLocks(ctx, false, types.LockTarget{AccessRequest: crossUserRequest.GetName()})
	require.NoError(t, err)
	require.Empty(t, locks)

	// A fresh header can deny a still-current approved request; this is the
	// backend denial-wins transition the reviewer UI exposes. The matching
	// access-request lock terminates SSH connections using its certificate.
	denyEndpoint := reviewer.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests", crossUserRequest.GetName(), "deny")
	response, err = postRentARootReview(ctx, reviewer, denyEndpoint, rentARootAdminActionHeader(t, ctx, reviewer, device))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.Code())
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: crossUserRequest.GetName()})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.True(t, stored[0].GetState().IsDenied())
	locks, err = env.server.Auth().GetLocks(ctx, true, types.LockTarget{AccessRequest: crossUserRequest.GetName()})
	require.NoError(t, err)
	require.Len(t, locks, 1)
	require.Equal(t, types.LockTarget{AccessRequest: crossUserRequest.GetName()}, locks[0].Target())
	require.Equal(t, stored[0].GetAccessExpiry(), *locks[0].LockExpiry())
	require.Equal(t, stored[0].GetAccessExpiry(), locks[0].Expiry())

	selfRequest := newRentARootRequestForUser(t, reviewer.user, env.server.ClusterName(), nodes[0].GetName())
	selfRequest.SetExpiry(now.Add(time.Hour))
	selfRequest.SetAccessExpiry(now.Add(time.Hour))
	require.NotEqual(t, crossUserRequest.GetName(), selfRequest.GetName())
	require.NoError(t, env.server.Auth().UpsertAccessRequest(ctx, selfRequest))
	stored, err = env.server.Auth().GetAccessRequests(ctx, types.AccessRequestFilter{ID: selfRequest.GetName()})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, reviewer.user, stored[0].GetUser())
	selfApproveEndpoint := reviewer.clt.Endpoint("webapi", "sites", env.server.ClusterName(), "rent-a-root", "requests", selfRequest.GetName(), "approve")
	response, err = postRentARootReview(ctx, reviewer, selfApproveEndpoint, rentARootAdminActionHeader(t, ctx, reviewer, device))
	require.NoError(t, err)
	require.NotNil(t, response)
	require.Equal(t, http.StatusForbidden, response.Code())
}

func rentARootReviewerRole(t *testing.T, name string, verbs ...string) types.Role {
	t.Helper()
	role, err := types.NewRole(name, types.RoleSpecV6{
		Allow: types.RoleConditions{
			Rules: []types.Rule{types.NewRule(types.KindAccessRequest, verbs)},
		},
	})
	require.NoError(t, err)
	return role
}

func setWebAuthnForRentARootReview(t *testing.T, ctx context.Context, env *webPack) {
	t.Helper()
	authPreference, err := types.NewAuthPreference(types.AuthPreferenceSpecV2{
		Type:         constants.Local,
		SecondFactor: constants.SecondFactorWebauthn,
		Webauthn:     &types.Webauthn{RPID: "localhost"},
	})
	require.NoError(t, err)
	_, err = env.server.Auth().UpsertAuthPreference(ctx, authPreference)
	require.NoError(t, err)
}

func registerRentARootReviewDevice(t *testing.T, ctx context.Context, env *webPack, user string) *authtest.Device {
	t.Helper()
	userClient, err := env.server.NewClient(authtest.TestUser(user))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, userClient.Close()) })
	device, err := authtest.RegisterTestDevice(ctx, userClient, "webauthn", proto.DeviceType_DEVICE_TYPE_WEBAUTHN, nil)
	require.NoError(t, err)
	return device
}

func rentARootAdminActionHeader(t *testing.T, ctx context.Context, pack *authPack, device *authtest.Device) string {
	t.Helper()
	challengeResponse, err := pack.clt.PostJSON(ctx, pack.clt.Endpoint("webapi", "mfa", "authenticatechallenge"), CreateAuthenticateChallengeRequest{
		IsMFARequiredRequest: &IsMFARequiredRequest{
			AdminAction: &isMFARequiredAdminAction{},
		},
		ChallengeScope: int(mfav1.ChallengeScope_CHALLENGE_SCOPE_ADMIN_ACTION),
	})
	require.NoError(t, err)
	var challenge client.MFAAuthenticateChallenge
	require.NoError(t, json.Unmarshal(challengeResponse.Bytes(), &challenge))
	require.NotNil(t, challenge.WebauthnChallenge)
	response, err := device.SolveAuthn(&proto.MFAAuthenticateChallenge{
		WebauthnChallenge: wantypes.CredentialAssertionToProto(challenge.WebauthnChallenge),
	})
	require.NoError(t, err)
	header, err := json.Marshal(&client.MFAChallengeResponse{
		WebauthnResponse: wantypes.CredentialAssertionResponseFromProto(response.GetWebauthn()),
	})
	require.NoError(t, err)
	return string(header)
}

func postRentARootReview(ctx context.Context, pack *authPack, endpoint, mfaHeader string) (*roundtrip.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString("{}"))
	if err != nil {
		return nil, trace.Wrap(err)
	}
	request.Header.Set("Content-Type", "application/json")
	pack.clt.SetAuthHeader(request.Header)
	request.Header.Set("Teleport-MFA-Response", mfaHeader)
	return pack.clt.RoundTrip(func() (*http.Response, error) {
		return pack.clt.HTTPClient().Do(request)
	})
}

func TestRentARootAPIErrorDoesNotExposeInternalRole(t *testing.T) {
	t.Parallel()

	err := rentARootAPIError(trace.BadParameter("user cannot request role %q", teleport.RentARootAccessRequestRole))
	require.Error(t, err)
	require.NotContains(t, err.Error(), teleport.RentARootAccessRequestRole)
}

func newRentARootRequest(t *testing.T, clusterName, nodeID string) types.AccessRequest {
	t.Helper()
	return newRentARootRequestForUser(t, "alice", clusterName, nodeID)
}

func newRentARootRequestForUser(t *testing.T, user, clusterName, nodeID string) types.AccessRequest {
	t.Helper()
	request, err := services.NewAccessRequestWithResources(user, []string{teleport.RentARootAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: clusterName, Kind: types.KindNode, Name: nodeID},
	}})
	require.NoError(t, err)
	request.SetSystemAnnotations(map[string][]string{
		teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
	})
	return request
}
