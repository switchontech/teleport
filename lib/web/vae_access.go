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
	"io"
	"log/slog"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gravitational/trace"
	"github.com/julienschmidt/httprouter"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/mfa"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/auth/authclient"
	"github.com/gravitational/teleport/lib/reversetunnelclient"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/utils"
)

const vaeAccessUnavailableMessage = "VAE application access is not available"

// vaeAccessCreateRequest is deliberately limited to the four choices a manager
// may make. Roles, annotations, resource IDs, clusters, and expiry timestamps
// are always derived by the server.
type vaeAccessCreateRequest struct {
	Username        string `json:"username"`
	ApplicationName string `json:"applicationName"`
	TTLMinutes      int    `json:"ttlMinutes"`
	Reason          string `json:"reason"`
}

type vaeAccessUser struct {
	Username string `json:"username"`
}

type vaeAccessApplication struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type vaeAccessCatalog struct {
	Users        []vaeAccessUser        `json:"users"`
	Applications []vaeAccessApplication `json:"applications"`
}

// vaeAccessGrant does not expose roles, annotations, app URIs, labels, or
// access-request resource details.
type vaeAccessGrant struct {
	ID                     string    `json:"id"`
	Username               string    `json:"username,omitempty"`
	ApplicationName        string    `json:"applicationName"`
	ApplicationDisplayName string    `json:"applicationDisplayName"`
	Reason                 string    `json:"reason"`
	State                  string    `json:"state"`
	Expires                time.Time `json:"expires"`
}

type vaeAccessHistoryEntry struct {
	Username               string    `json:"username"`
	ApplicationName        string    `json:"applicationName"`
	ApplicationDisplayName string    `json:"applicationDisplayName"`
	GrantedBy              string    `json:"grantedBy"`
	Reason                 string    `json:"reason"`
	GrantedAt              time.Time `json:"grantedAt"`
	ExpiresAt              time.Time `json:"expiresAt"`
	Status                 string    `json:"status"`
	EndedAt                time.Time `json:"endedAt"`
	RevokedBy              string    `json:"revokedBy,omitempty"`
}

type vaeAccessHistoryPage struct {
	Items   []vaeAccessHistoryEntry `json:"items"`
	NextKey string                  `json:"nextKey,omitempty"`
}

func (h *Handler) getVAEAccessCatalog(_ http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	if _, err := h.vaeAccessManagerClient(r, sctx, cluster); err != nil {
		return nil, trace.Wrap(err)
	}

	users, err := h.GetProxyClient().GetUsers(r.Context(), false)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	apps, err := h.vaeAccessApplications(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}

	response := vaeAccessCatalog{
		Users:        make([]vaeAccessUser, 0),
		Applications: make([]vaeAccessApplication, 0, len(apps)),
	}
	for _, user := range users {
		if hasExactVAEBaseRole(user.GetRoles()) {
			response.Users = append(response.Users, vaeAccessUser{Username: user.GetName()})
		}
	}
	for _, app := range apps {
		response.Applications = append(response.Applications, app)
	}
	sort.Slice(response.Users, func(i, j int) bool { return response.Users[i].Username < response.Users[j].Username })
	sort.Slice(response.Applications, func(i, j int) bool { return response.Applications[i].Name < response.Applications[j].Name })
	return response, nil
}

func (h *Handler) listVAEAccessGrants(_ http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	clt, err := h.vaeAccessManagerClient(r, sctx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	// ServerWithRoles returns only exact VAE workflow records for a PM. This
	// avoids giving the PM marker role generic access-request read/list rights.
	requests, err := clt.GetAccessRequests(r.Context(), types.AccessRequestFilter{})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	apps, err := h.vaeAccessApplications(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return makeVAEAccessGrants(requests, cluster.GetName(), apps, true, h.clock.Now().UTC()), nil
}

func (h *Handler) listVAEAccessHistory(_ http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	clt, err := h.vaeAccessManagerClient(r, sctx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	limit := int32(25)
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 1 || parsed > 100 {
			return nil, trace.BadParameter("invalid history limit")
		}
		limit = int32(parsed)
	}
	page, err := clt.ListVAEAccessHistory(r.Context(), types.VAEAccessHistoryQuery{
		ClusterName: cluster.GetName(),
		PageSize:    limit,
		PageToken:   r.URL.Query().Get("startKey"),
	})
	if err != nil {
		return nil, vaeAccessAPIError(err)
	}
	response := vaeAccessHistoryPage{Items: make([]vaeAccessHistoryEntry, 0, len(page.Items)), NextKey: page.NextPageToken}
	for _, item := range page.Items {
		entry := vaeAccessHistoryEntry{
			Username:               item.Username,
			ApplicationName:        item.ApplicationName,
			ApplicationDisplayName: item.ApplicationDisplayName,
			GrantedBy:              item.GrantedBy,
			Reason:                 item.Reason,
			GrantedAt:              item.GrantedAt,
			ExpiresAt:              item.ExpiresAt,
			Status:                 "EXPIRED",
			EndedAt:                item.ExpiresAt,
		}
		if item.RevokedAt != nil {
			entry.Status = "REVOKED"
			entry.EndedAt = *item.RevokedAt
			entry.RevokedBy = item.RevokedBy
		}
		response.Items = append(response.Items, entry)
	}
	return response, nil
}

func (h *Handler) createVAEAccessGrant(_ http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	clt, err := h.vaeAccessManagerClient(r, sctx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	input, err := readVAEAccessCreateRequest(r)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	input.Username = strings.TrimSpace(input.Username)
	input.ApplicationName = strings.TrimSpace(input.ApplicationName)
	input.Reason = strings.TrimSpace(input.Reason)
	if input.Username == "" || input.ApplicationName == "" || input.Reason == "" ||
		input.TTLMinutes < int(teleport.VAEAccessMinDuration.Minutes()) ||
		input.TTLMinutes > int(teleport.VAEAccessMaxDuration.Minutes()) {
		return nil, trace.BadParameter("invalid VAE application access request")
	}

	apps, err := h.vaeAccessApplications(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	app, ok := apps[input.ApplicationName]
	if !ok {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	// Fetch the target through the privileged proxy only after the static-role
	// capability gate. Auth independently repeats this validation on creation.
	target, err := h.GetProxyClient().GetUser(r.Context(), input.Username, false)
	if err != nil || !hasExactVAEBaseRole(target.GetRoles()) {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}

	request, err := services.NewAccessRequestWithResources(input.Username, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{ClusterName: cluster.GetName(), Kind: types.KindApp, Name: app.Name},
	}})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if err := request.SetState(types.RequestState_APPROVED); err != nil {
		return nil, trace.Wrap(err)
	}
	request.SetRequestReason(input.Reason)
	request.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {strconv.Itoa(input.TTLMinutes)},
	})

	created, err := clt.CreateAccessRequestV2(r.Context(), request)
	if err != nil {
		return nil, vaeAccessAPIError(err)
	}
	grant, ok := makeVAEAccessGrant(created, cluster.GetName(), apps, true, h.clock.Now().UTC())
	if !ok {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	return grant, nil
}

func (h *Handler) revokeVAEAccessGrant(_ http.ResponseWriter, r *http.Request, p httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	clt, err := h.vaeAccessManagerClient(r, sctx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	requestID := p.ByName("id")
	if requestID == "" {
		return nil, trace.BadParameter("request ID is required")
	}

	// PM has no generic access-request read permission. Its scoped Auth client
	// returns only exact VAE workflow records; that same client performs the
	// MFA-bound state transition.
	lookupCtx := mfa.ContextWithMFAResponse(r.Context(), nil)
	requests, err := clt.GetAccessRequests(lookupCtx, types.AccessRequestFilter{ID: requestID})
	if err != nil || len(requests) != 1 ||
		!isDeniableVAEAccessRequest(requests[0], cluster.GetName(), h.clock.Now().UTC()) {
		return nil, trace.NotFound("VAE application access grant not found")
	}
	if err := clt.SetAccessRequestState(r.Context(), types.AccessRequestUpdate{RequestID: requestID, State: types.RequestState_DENIED}); err != nil {
		return nil, vaeAccessAPIError(err)
	}
	// SetAccessRequestState creates the request-target lock before it persists
	// denial. Delete browser app sessions only after that durable revocation.
	if err := services.DeleteAppSessionsForAccessRequests(r.Context(), h.GetProxyClient(), requests[0].GetUser(), map[string]struct{}{requestID: {}}); err != nil {
		slog.WarnContext(r.Context(), "VAE access revoked; Auth will retry application session cleanup", "request_id", requestID, "error", err)
	}
	return OK(), nil
}

func (h *Handler) getMyVAEAccessGrant(_ http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	clt, err := h.vaeAccessUserClient(r, sctx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	requests, err := clt.GetAccessRequests(r.Context(), types.AccessRequestFilter{User: sctx.GetUser()})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	apps, err := h.vaeAccessApplications(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	grants := makeVAEAccessGrants(requests, cluster.GetName(), apps, false, h.clock.Now().UTC())
	if len(grants) == 0 {
		// A typed nil produces JSON null instead of an empty HTTP response.
		return (*vaeAccessGrant)(nil), nil
	}
	return grants[0], nil
}

func (h *Handler) vaeAccessManagerClient(r *http.Request, sctx *SessionContext, cluster reversetunnelclient.Cluster) (authclient.ClientI, error) {
	if err := h.checkVAEAccessCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	// Reserve the single-use admin MFA response for the mutation, not lookups.
	lookupCtx := mfa.ContextWithMFAResponse(r.Context(), nil)
	clt, err := sctx.GetUserClient(lookupCtx, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	user, err := clt.GetUser(lookupCtx, sctx.GetUser(), false)
	if err != nil || !isVAEAccessManager(user.GetRoles()) {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	identity, err := sctx.GetIdentity()
	if err != nil || len(identity.ActiveRequests) != 0 {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	return clt, nil
}

func (h *Handler) vaeAccessUserClient(r *http.Request, sctx *SessionContext, cluster reversetunnelclient.Cluster) (authclient.ClientI, error) {
	if err := h.checkVAEAccessCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	clt, err := sctx.GetUserClient(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	user, err := clt.GetUser(r.Context(), sctx.GetUser(), false)
	if err != nil || !hasExactVAEBaseRole(user.GetRoles()) {
		return nil, trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	return clt, nil
}

func (h *Handler) checkVAEAccessCluster(r *http.Request, cluster reversetunnelclient.Cluster) error {
	clusterName, err := h.cfg.AccessPoint.GetClusterName(r.Context())
	if err != nil {
		return trace.Wrap(err)
	}
	if cluster.GetName() != clusterName.GetClusterName() {
		return trace.NotFound("not found")
	}
	return nil
}

func (h *Handler) vaeAccessApplications(ctx context.Context, cluster reversetunnelclient.Cluster) (map[string]vaeAccessApplication, error) {
	servers, err := h.GetProxyClient().GetApplicationServers(ctx, defaults.Namespace)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	apps := make(map[string]vaeAccessApplication)
	for _, server := range servers {
		app := server.GetApp()
		if app == nil || !isEligibleVAEApplication(app) {
			continue
		}
		if _, ok := apps[app.GetName()]; ok {
			continue
		}
		displayName := app.GetDescription()
		if displayName == "" {
			displayName = app.GetName()
		}
		apps[app.GetName()] = vaeAccessApplication{Name: app.GetName(), DisplayName: displayName}
	}
	return apps, nil
}

func isEligibleVAEApplication(app types.Application) bool {
	labels := app.GetAllLabels()
	return labels["env"] == "plant" && labels["vs-id"] != ""
}

func hasExactVAEBaseRole(roles []string) bool {
	return len(roles) == 1 && roles[0] == teleport.VAEBaseRole
}

func isVAEAccessManager(roles []string) bool {
	for _, role := range roles {
		if role == teleport.VAEManagerRole || role == teleport.RentARootPermanentRootRole {
			return true
		}
	}
	return false
}

func makeVAEAccessGrants(requests []types.AccessRequest, clusterName string, apps map[string]vaeAccessApplication, includeUser bool, now time.Time) []vaeAccessGrant {
	grants := make([]vaeAccessGrant, 0, len(requests))
	for _, request := range requests {
		grant, ok := makeVAEAccessGrant(request, clusterName, apps, includeUser, now)
		if ok {
			grants = append(grants, grant)
		}
	}
	sort.Slice(grants, func(i, j int) bool { return grants[i].ID < grants[j].ID })
	return grants
}

func makeVAEAccessGrant(request types.AccessRequest, clusterName string, apps map[string]vaeAccessApplication, includeUser bool, now time.Time) (vaeAccessGrant, bool) {
	resource, ok := vaeAccessRequestResource(request, clusterName)
	if !ok || !teleport.IsActiveVAEAppAccessGrant(request, now) {
		return vaeAccessGrant{}, false
	}
	app, ok := apps[resource.Name]
	if !ok {
		app = vaeAccessApplication{Name: resource.Name, DisplayName: resource.Name}
	}
	grant := vaeAccessGrant{
		ID:                     request.GetName(),
		ApplicationName:        app.Name,
		ApplicationDisplayName: app.DisplayName,
		Reason:                 request.GetRequestReason(),
		State:                  request.GetState().String(),
		Expires:                request.GetAccessExpiry(),
	}
	if includeUser {
		grant.Username = request.GetUser()
	}
	return grant, true
}

func isDeniableVAEAccessRequest(request types.AccessRequest, clusterName string, now time.Time) bool {
	_, ok := vaeAccessRequestResource(request, clusterName)
	return ok && teleport.IsActiveVAEAppAccessGrant(request, now)
}

func vaeAccessRequestResource(request types.AccessRequest, clusterName string) (types.ResourceID, bool) {
	if !teleport.IsVAEAppAccessRequest(request.GetRoles(), request.GetSystemAnnotations()) {
		return types.ResourceID{}, false
	}
	resources := request.GetAllRequestedResourceIDs()
	if len(resources) != 1 || resources[0].GetConstraints() != nil {
		return types.ResourceID{}, false
	}
	resource := resources[0].GetResourceID()
	if resource.ClusterName != clusterName || resource.Kind != types.KindApp || resource.Name == "" || resource.SubResourceName != "" {
		return types.ResourceID{}, false
	}
	return resource, true
}

func readVAEAccessCreateRequest(r *http.Request) (vaeAccessCreateRequest, error) {
	var request vaeAccessCreateRequest
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		return request, trace.BadParameter("invalid request")
	}
	body, err := utils.ReadAtMost(r.Body, teleport.MaxHTTPRequestSize)
	if err != nil {
		return request, trace.Wrap(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return request, trace.BadParameter("invalid request")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return request, trace.BadParameter("invalid request")
	}
	return request, nil
}

func vaeAccessAPIError(err error) error {
	if trace.IsAlreadyExists(err) {
		return trace.AlreadyExists("a VAE application access grant is already active")
	}
	if trace.IsAccessDenied(err) || trace.IsBadParameter(err) || trace.IsNotFound(err) {
		return trace.AccessDenied(vaeAccessUnavailableMessage)
	}
	return trace.Wrap(err)
}
