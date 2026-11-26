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
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gravitational/trace"
	"github.com/julienschmidt/httprouter"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/mfa"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/auth/authclient"
	"github.com/gravitational/teleport/lib/modules"
	"github.com/gravitational/teleport/lib/reversetunnelclient"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/utils"
	"github.com/gravitational/teleport/lib/web/ui"
)

const rentARootUnavailableMessage = "root access requests are not available"

type rentARootCreateRequest struct {
	NodeID string `json:"nodeId"`
	Reason string `json:"reason"`
}

// rentARootRequest is deliberately narrower than types.AccessRequest. In
// particular, it never returns roles or annotations to the browser.
type rentARootRequest struct {
	ID              string    `json:"id"`
	User            string    `json:"user,omitempty"`
	NodeID          string    `json:"nodeId"`
	NodeName        string    `json:"nodeName"`
	NodeDisplayName string    `json:"nodeDisplayName"`
	Reason          string    `json:"reason"`
	State           string    `json:"state"`
	Created         time.Time `json:"created"`
	AccessExpiry    time.Time `json:"accessExpiry"`
	MetadataExpiry  time.Time `json:"metadataExpiry"`
}

func rentARootEnabled() bool {
	return modules.GetModules().BuildType() == modules.BuildOSS
}

func withoutRentARootRole(roles []string) []string {
	if !slices.Contains(roles, teleport.RentARootAccessRequestRole) {
		return roles
	}

	filtered := make([]string, 0, len(roles))
	for _, role := range roles {
		if role != teleport.RentARootAccessRequestRole {
			filtered = append(filtered, role)
		}
	}
	return filtered
}

func (h *Handler) createRentARootRequest(w http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	if !rentARootEnabled() {
		return nil, trace.NotFound("not found")
	}
	if err := h.checkRentARootCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}

	request, err := readRentARootCreateRequest(r)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	request.NodeID = strings.TrimSpace(request.NodeID)
	request.Reason = strings.TrimSpace(request.Reason)
	if request.NodeID == "" || request.Reason == "" {
		return nil, trace.BadParameter("node ID and reason are required")
	}

	identity, err := sctx.GetIdentity()
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if len(identity.ActiveRequests) != 0 {
		return nil, trace.AccessDenied(rentARootUnavailableMessage)
	}

	clt, err := sctx.GetUserClient(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	user, checker, state, err := rentARootBaseAccess(r, sctx, clt, cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if !ui.CanRequestRootAccess(checker.Roles()) {
		return nil, trace.AccessDenied(rentARootUnavailableMessage)
	}

	node, err := clt.GetNode(r.Context(), defaults.Namespace, request.NodeID)
	if err != nil || node.GetName() != request.NodeID {
		return nil, trace.AccessDenied("node is not available")
	}
	if err := checker.CheckAccess(node, state); err != nil {
		return nil, trace.AccessDenied("node is not available")
	}

	resource := types.ResourceAccessID{Id: types.ResourceID{
		ClusterName: cluster.GetName(),
		Kind:        types.KindNode,
		Name:        node.GetName(),
	}}
	accessRequest, err := services.NewAccessRequestWithResources(user.GetName(), []string{teleport.RentARootAccessRequestRole}, []types.ResourceAccessID{resource})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	accessRequest.SetRequestReason(request.Reason)

	// Validate a clone through the Auth Server before persistence. This runs the
	// same validator that owns role-derived annotations without allowing its
	// server timestamp to leak into the request that will be persisted.
	validatedRequest := accessRequest.(*types.AccessRequestV3).Copy()
	validatedRequest.SetDryRun(true)
	validatedRequest, err = clt.CreateAccessRequestV2(r.Context(), validatedRequest)
	if err != nil || !teleport.IsRentARootAccessRequest(validatedRequest.GetRoles(), validatedRequest.GetSystemAnnotations()) {
		return nil, trace.AccessDenied(rentARootUnavailableMessage)
	}

	created, err := clt.CreateAccessRequestV2(r.Context(), accessRequest)
	if err != nil {
		return nil, rentARootAPIError(err)
	}
	if !teleport.IsRentARootAccessRequest(created.GetRoles(), created.GetSystemAnnotations()) || !isRentARootPendingExpiry(created) {
		return nil, trace.BadParameter("root access request configuration is invalid")
	}

	return makeRentARootRequest(created, node, false), nil
}

func rentARootAPIError(err error) error {
	if trace.IsAlreadyExists(err) {
		return trace.AlreadyExists("a root access request is already active for this node")
	}
	if strings.Contains(err.Error(), teleport.RentARootAccessRequestRole) {
		return trace.AccessDenied(rentARootUnavailableMessage)
	}
	return trace.Wrap(err)
}

func (h *Handler) listMyRentARootRequests(w http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	if !rentARootEnabled() {
		return nil, trace.NotFound("not found")
	}
	if err := h.checkRentARootCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	clt, err := sctx.GetUserClient(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	requests, err := clt.GetAccessRequests(r.Context(), types.AccessRequestFilter{User: sctx.cfg.User})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return h.makeRentARootRequests(r, clt, cluster, requests, false), nil
}

func (h *Handler) listRentARootRequests(w http.ResponseWriter, r *http.Request, _ httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	if !rentARootEnabled() {
		return nil, trace.NotFound("not found")
	}
	if err := h.checkRentARootCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	clt, err := sctx.GetUserClient(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if err := rentARootReviewerAccess(r, sctx, clt, cluster); err != nil {
		return nil, trace.Wrap(err)
	}

	requests, err := clt.GetAccessRequests(r.Context(), types.AccessRequestFilter{})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return h.makeRentARootRequests(r, clt, cluster, requests, true), nil
}

func (h *Handler) approveRentARootRequest(w http.ResponseWriter, r *http.Request, p httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	return h.setRentARootRequestState(w, r, p, sctx, cluster, types.RequestState_APPROVED)
}

func (h *Handler) denyRentARootRequest(w http.ResponseWriter, r *http.Request, p httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster) (any, error) {
	return h.setRentARootRequestState(w, r, p, sctx, cluster, types.RequestState_DENIED)
}

func (h *Handler) setRentARootRequestState(_ http.ResponseWriter, r *http.Request, p httprouter.Params, sctx *SessionContext, cluster reversetunnelclient.Cluster, state types.RequestState) (any, error) {
	if !rentARootEnabled() {
		return nil, trace.NotFound("not found")
	}
	if err := h.checkRentARootCluster(r, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	requestID := p.ByName("id")
	if requestID == "" {
		return nil, trace.BadParameter("request ID is required")
	}
	clt, err := sctx.GetUserClient(r.Context(), cluster)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	// Review requires the same complete access-request permission set as the
	// reviewer list. Check it before looking up a request or processing MFA so a
	// direct URL cannot bypass the reviewer boundary.
	if err := rentARootReviewerAccess(r, sctx, clt, cluster); err != nil {
		return nil, trace.Wrap(err)
	}
	// Access-request review assertions are single-use. Do not consume the MFA
	// response while checking that this narrow workflow record is actionable;
	// reserve it for the state transition below.
	lookupCtx := mfa.ContextWithMFAResponse(r.Context(), nil)
	requests, err := clt.GetAccessRequests(lookupCtx, types.AccessRequestFilter{ID: requestID})
	if err != nil || len(requests) != 1 ||
		(state.IsApproved() && !isPendingRentARootRequest(requests[0], cluster.GetName(), time.Now().UTC())) ||
		(state.IsDenied() && !isDeniableRentARootRequest(requests[0], cluster.GetName(), time.Now().UTC())) {
		return nil, trace.NotFound("root access request not found")
	}
	if requests[0].GetUser() == sctx.cfg.User {
		return nil, trace.AccessDenied("cannot review your own root access request")
	}

	// The authenticated client delegates ACLs, MFA, audit events, and
	// compare-and-swap state changes to ServerWithRoles.
	if err := clt.SetAccessRequestState(r.Context(), types.AccessRequestUpdate{RequestID: requestID, State: state}); err != nil {
		return nil, trace.Wrap(err)
	}
	return OK(), nil
}

func (h *Handler) checkRentARootCluster(r *http.Request, cluster reversetunnelclient.Cluster) error {
	clusterName, err := h.cfg.AccessPoint.GetClusterName(r.Context())
	if err != nil {
		return trace.Wrap(err)
	}
	if cluster.GetName() != clusterName.GetClusterName() {
		return trace.NotFound("not found")
	}
	return nil
}

func rentARootBaseAccess(r *http.Request, sctx *SessionContext, clt authclient.ClientI, cluster reversetunnelclient.Cluster) (types.User, services.AccessChecker, services.AccessState, error) {
	user, err := clt.GetUser(r.Context(), sctx.cfg.User, false)
	if err != nil {
		return nil, nil, services.AccessState{}, trace.Wrap(err)
	}
	checker, err := services.NewAccessChecker(services.AccessInfoFromUserState(user), cluster.GetName(), clt)
	if err != nil {
		return nil, nil, services.AccessState{}, trace.Wrap(err)
	}
	identity, err := sctx.GetIdentity()
	if err != nil {
		return nil, nil, services.AccessState{}, trace.Wrap(err)
	}
	state, err := services.AccessStateFromTLSIdentity(r.Context(), identity, checker, clt)
	if err != nil {
		return nil, nil, services.AccessState{}, trace.Wrap(err)
	}
	return user, checker, state, nil
}

// rentARootReviewerAccess is the shared reviewer gate for the list and action
// endpoints. MFA assertions are intentionally cleared for its read-only
// identity lookups so a single-use admin assertion reaches the mutation.
func rentARootReviewerAccess(r *http.Request, sctx *SessionContext, clt authclient.ClientI, cluster reversetunnelclient.Cluster) error {
	lookupRequest := r.Clone(mfa.ContextWithMFAResponse(r.Context(), nil))
	user, checker, _, err := rentARootBaseAccess(lookupRequest, sctx, clt, cluster)
	if err != nil {
		return trace.Wrap(err)
	}
	ruleContext := &services.Context{User: user}
	for _, verb := range []string{types.VerbList, types.VerbRead, types.VerbUpdate} {
		if err := checker.CheckAccessToRule(ruleContext, defaults.Namespace, types.KindAccessRequest, verb); err != nil {
			return trace.AccessDenied("access denied")
		}
	}
	return nil
}

func (h *Handler) makeRentARootRequests(r *http.Request, clt authclient.ClientI, cluster reversetunnelclient.Cluster, requests []types.AccessRequest, includeUser bool) []rentARootRequest {
	now := time.Now().UTC()
	result := make([]rentARootRequest, 0, len(requests))
	for _, request := range requests {
		resource, ok := rentARootNodeResource(request, cluster.GetName())
		if !ok || !isCurrentRentARootRequest(request, now) {
			continue
		}

		response := makeRentARootRequestForResource(request, resource, includeUser)
		node, err := clt.GetNode(r.Context(), defaults.Namespace, resource.Name)
		if err == nil && node.GetName() == resource.Name {
			response.NodeDisplayName = node.GetHostname()
		}

		// Access request review permissions do not inherently grant node-read
		// permissions. The immutable resource ID remains available even if the
		// node cannot be loaded, but no additional metadata is then returned.
		result = append(result, response)
	}
	return result
}

// isCurrentRentARootRequest determines which short-lived workflow records are
// actionable or useful to reviewers; longer-term history is kept in audit events.
func isCurrentRentARootRequest(request types.AccessRequest, now time.Time) bool {
	switch {
	case request.GetState().IsPending(), request.GetState().IsDenied():
		return now.Before(request.Expiry())
	case request.GetState().IsApproved():
		return now.Before(request.GetAccessExpiry())
	default:
		return false
	}
}

func makeRentARootRequest(request types.AccessRequest, node types.Server, includeUser bool) rentARootRequest {
	response := makeRentARootRequestForResource(request, types.ResourceID{
		Kind: types.KindNode,
		Name: node.GetName(),
	}, includeUser)
	response.NodeName = node.GetName()
	response.NodeDisplayName = node.GetHostname()
	return response
}

func makeRentARootRequestForResource(request types.AccessRequest, resource types.ResourceID, includeUser bool) rentARootRequest {
	response := rentARootRequest{
		ID:             request.GetName(),
		NodeID:         resource.Name,
		NodeName:       resource.Name,
		Reason:         request.GetRequestReason(),
		State:          request.GetState().String(),
		Created:        request.GetCreationTime(),
		AccessExpiry:   request.GetAccessExpiry(),
		MetadataExpiry: request.Expiry(),
	}
	if includeUser {
		response.User = request.GetUser()
	}
	return response
}

func isPendingRentARootRequest(request types.AccessRequest, clusterName string, now time.Time) bool {
	_, ok := rentARootNodeResource(request, clusterName)
	return ok && request.GetState().IsPending() && now.Before(request.Expiry())
}

func isDeniableRentARootRequest(request types.AccessRequest, clusterName string, now time.Time) bool {
	_, ok := rentARootNodeResource(request, clusterName)
	if !ok {
		return false
	}
	switch {
	case request.GetState().IsPending():
		return now.Before(request.Expiry())
	case request.GetState().IsApproved():
		return now.Before(request.GetAccessExpiry())
	default:
		return false
	}
}

func rentARootNodeResource(request types.AccessRequest, clusterName string) (types.ResourceID, bool) {
	if !teleport.IsRentARootAccessRequest(request.GetRoles(), request.GetSystemAnnotations()) {
		return types.ResourceID{}, false
	}
	resources := request.GetAllRequestedResourceIDs()
	if len(resources) != 1 || resources[0].GetConstraints() != nil {
		return types.ResourceID{}, false
	}
	resource := resources[0].GetResourceID()
	if resource.ClusterName != clusterName || resource.Kind != types.KindNode || resource.Name == "" || resource.SubResourceName != "" {
		return types.ResourceID{}, false
	}
	return resource, true
}

func isRentARootPendingExpiry(request types.AccessRequest) bool {
	return request.GetState().IsPending() &&
		request.Expiry().Equal(teleport.RentARootPendingExpiry(request.GetCreationTime())) &&
		request.GetAccessExpiry().Equal(request.Expiry())
}

func readRentARootCreateRequest(r *http.Request) (rentARootCreateRequest, error) {
	var request rentARootCreateRequest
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
