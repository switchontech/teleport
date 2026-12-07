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

package local

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/gravitational/trace"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/client/proto"
	apidefaults "github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/api/utils/retryutils"
	"github.com/gravitational/teleport/lib/backend"
	"github.com/gravitational/teleport/lib/modules"
	"github.com/gravitational/teleport/lib/services"
)

// DynamicAccessService manages dynamic RBAC
type DynamicAccessService struct {
	backend.Backend
	logger *slog.Logger
}

// NewDynamicAccessService returns new dynamic access service instance
func NewDynamicAccessService(backend backend.Backend) *DynamicAccessService {
	return &DynamicAccessService{
		Backend: backend,
		logger:  slog.With(teleport.ComponentKey, "DynamicAccess"),
	}
}

// CreateAccessRequest stores a new access request.
func (s *DynamicAccessService) CreateAccessRequest(ctx context.Context, req types.AccessRequest) error {
	_, err := s.CreateAccessRequestV2(ctx, req)
	return trace.Wrap(err)
}

// CreateAccessRequestV2 stores a new access request.
func (s *DynamicAccessService) CreateAccessRequestV2(ctx context.Context, req types.AccessRequest) (types.AccessRequest, error) {
	item, err := prepareAccessRequestForCreate(req)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if claimKey, claimExpiry, ok := rentARootClaim(req); ok {
		if err := s.createRentARootAccessRequest(ctx, req, item, claimKey, claimExpiry); err != nil {
			return nil, trace.Wrap(err)
		}
		return req, nil
	}
	if _, _, ok := vaeAppClaim(req); ok {
		return nil, trace.BadParameter("VAE application access requests require a history snapshot")
	}
	if _, err := s.Create(ctx, item); err != nil {
		return nil, trace.Wrap(err)
	}

	return req, nil
}

func prepareAccessRequestForCreate(req types.AccessRequest) (backend.Item, error) {
	if req.GetCreationTime().IsZero() {
		req.SetCreationTime(time.Now().UTC())
	}
	if err := services.ValidateAccessRequest(req); err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	if req.GetDryRun() {
		return backend.Item{}, trace.BadParameter("dry run access request made it to DynamicAccessService, this is a bug")
	}
	if req.GetLongTermResourceGrouping() != nil {
		return backend.Item{}, trace.BadParameter("long term resource grouping should not be persisted, this is a bug")
	}
	return itemFromAccessRequest(req)
}

// SetAccessRequestState updates the state of an existing access request.
func (s *DynamicAccessService) SetAccessRequestState(ctx context.Context, params types.AccessRequestUpdate) (types.AccessRequest, error) {
	if err := params.Check(); err != nil {
		return nil, trace.Wrap(err)
	}
	retry, err := retryutils.NewLinear(retryutils.LinearConfig{
		Step: retryPeriod / 7,
		Max:  retryPeriod,
	})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	// Setting state is attempted multiple times in the event of concurrent writes.
	// The reason we bother to re-attempt is because state updates aren't meant
	// to be "first come first serve".  Denials should overwrite approvals, but
	// approvals should not overwrite denials.
	for i := 0; i < maxCmpAttempts; i++ {
		item, err := s.Get(ctx, accessRequestKey(params.RequestID))
		if err != nil {
			if trace.IsNotFound(err) {
				return nil, trace.NotFound("cannot set state of access request %q (not found)", params.RequestID)
			}
			return nil, trace.Wrap(err)
		}
		req, err := itemToAccessRequest(*item)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		isRentARoot := isRentARootAccessRequest(req)
		isInitialRentARootApproval := isRentARoot && req.GetState().IsPending() && params.State.IsApproved()
		isAnchoredRentARoot := isRentARoot && req.GetState().IsApproved()
		var rentARootApprovalTime time.Time
		if isAnchoredRentARoot {
			if !params.State.IsApproved() && !params.State.IsDenied() {
				return nil, trace.BadParameter("cannot change approved root access request %q to state %q", params.RequestID, params.State)
			}
			if params.State.IsApproved() && params.AssumeStartTime != nil &&
				(req.GetAssumeStartTime() == nil || !params.AssumeStartTime.Equal(*req.GetAssumeStartTime())) {
				return nil, trace.BadParameter("cannot change approved root access request %q assume start time", params.RequestID)
			}
		}
		if isRentARoot && req.GetState().IsPending() && (params.State.IsApproved() || params.State.IsDenied()) {
			now := s.Clock().Now().UTC()
			if !now.Before(req.Expiry()) {
				return nil, trace.BadParameter("cannot resolve expired root access request %q", params.RequestID)
			}
			if isInitialRentARootApproval {
				rentARootApprovalTime = now
			}
		}
		if err := req.SetState(params.State); err != nil {
			return nil, trace.Wrap(err)
		}
		req.SetResolveReason(params.Reason)
		req.SetResolveAnnotations(params.Annotations)
		if len(params.Roles) > 0 {
			for _, role := range params.Roles {
				if !slices.Contains(req.GetRoles(), role) {
					return nil, trace.BadParameter("role %q not in original request, overrides must be a subset of original role list", role)
				}
			}
			req.SetRoles(params.Roles)
		}

		if params.AssumeStartTime != nil && !isInitialRentARootApproval && !isAnchoredRentARoot {
			if err := types.ValidateAssumeStartTime(*params.AssumeStartTime, req.GetAccessExpiry(), req.GetCreationTime()); err != nil {
				return nil, trace.Wrap(err)
			}
			req.SetAssumeStartTime(*params.AssumeStartTime)
		}

		if isInitialRentARootApproval {
			expiry := rentARootApprovalTime.Add(teleport.RentARootAccessDuration)
			req.SetAssumeStartTime(rentARootApprovalTime)
			req.SetAccessExpiry(expiry)
			req.SetExpiry(expiry)
		} else if params.State.IsApproved() {
			// approved requests should have a resource expiry which matches
			// the underlying access expiry.
			req.SetExpiry(req.GetAccessExpiry())
		}
		newItem, err := itemFromAccessRequest(req)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		if err := s.updateAccessRequestClaimDenial(ctx, req, *item, newItem, params.State.IsDenied()); err != nil {
			if trace.IsCompareFailed(err) {
				select {
				case <-retry.After():
					retry.Inc()
					continue
				case <-ctx.Done():
					return nil, trace.Wrap(ctx.Err())
				}
			}
			return nil, trace.Wrap(err)
		}
		return req, nil
	}
	return nil, trace.CompareFailed("too many concurrent writes to access request %s, try again later", params.RequestID)
}

func (s *DynamicAccessService) createRentARootAccessRequest(ctx context.Context, req types.AccessRequest, requestItem backend.Item, claimKey backend.Key, claimExpiry time.Time) error {
	return s.createClaimedAccessRequest(ctx, req, requestItem, claimKey, claimExpiry, s.rentARootClaimIsActive, "root", "too many concurrent root access requests for the same node")
}

func (s *DynamicAccessService) createVAEAppAccessRequest(ctx context.Context, req types.AccessRequest, requestItem backend.Item, claimKey backend.Key, claimExpiry time.Time) error {
	return s.createClaimedAccessRequest(ctx, req, requestItem, claimKey, claimExpiry, s.vaeAppClaimIsActive, "VAE application", "too many concurrent VAE application access requests")
}

// createClaimedAccessRequest atomically creates the request and its private
// claim. The claim is an internal backend item rather than a resource so it
// cannot be observed or modified through the public API.
func (s *DynamicAccessService) createClaimedAccessRequest(ctx context.Context, req types.AccessRequest, requestItem backend.Item, claimKey backend.Key, claimExpiry time.Time, claimIsActive func(context.Context, backend.Item, types.AccessRequest) (bool, error), workflow, retryError string, extraActions ...backend.ConditionalAction) error {
	claimItem := backend.Item{
		Key:     claimKey,
		Value:   []byte(req.GetName()),
		Expires: claimExpiry,
	}

	for range maxCmpAttempts {
		existingClaim, err := s.Get(ctx, claimKey)
		var claimCondition backend.Condition
		switch {
		case trace.IsNotFound(err):
			claimCondition = backend.NotExists()
		case err != nil:
			return trace.Wrap(err)
		default:
			active, err := claimIsActive(ctx, *existingClaim, req)
			if err != nil {
				return trace.Wrap(err)
			}
			if active {
				return trace.AlreadyExists("active %s access request already exists", workflow)
			}
			claimCondition = backend.Revision(existingClaim.Revision)
		}

		actions := []backend.ConditionalAction{
			{
				Key:       requestItem.Key,
				Condition: backend.NotExists(),
				Action:    backend.Put(requestItem),
			},
			{
				Key:       claimKey,
				Condition: claimCondition,
				Action:    backend.Put(claimItem),
			},
		}
		actions = append(actions, extraActions...)
		_, err = s.AtomicWrite(ctx, actions)
		if err == nil {
			return nil
		}
		if !errors.Is(err, backend.ErrConditionFailed) {
			return trace.Wrap(err)
		}
	}
	return trace.CompareFailed("%s", retryError)
}

func (s *DynamicAccessService) rentARootClaimIsActive(ctx context.Context, claim backend.Item, candidate types.AccessRequest) (bool, error) {
	req, err := s.getAccessRequest(ctx, string(claim.Value))
	if trace.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, trace.Wrap(err)
	}
	claimKey, _, ok := rentARootClaim(req)
	if !ok || claimKey.String() != rentARootClaimKey(candidate).String() {
		return false, nil
	}
	now := s.Clock().Now().UTC()
	return now.Before(req.Expiry()) && (req.GetState().IsPending() || req.GetState().IsApproved()), nil
}

func (s *DynamicAccessService) vaeAppClaimIsActive(ctx context.Context, claim backend.Item, candidate types.AccessRequest) (bool, error) {
	req, err := s.getAccessRequest(ctx, string(claim.Value))
	if trace.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, trace.Wrap(err)
	}
	claimKey, _, ok := vaeAppClaim(req)
	if !ok || claimKey.String() != vaeAppClaimKey(candidate).String() {
		return false, nil
	}
	now := s.Clock().Now().UTC()
	return now.Before(req.Expiry()) && (req.GetState().IsPending() || req.GetState().IsApproved()), nil
}

// updateAccessRequestClaimDenial preserves denial-wins behavior while atomically
// releasing a matching private claim for a request that is now denied.
func (s *DynamicAccessService) updateAccessRequestClaimDenial(ctx context.Context, req types.AccessRequest, oldItem, newItem backend.Item, denied bool) error {
	if !denied {
		_, err := s.ConditionalUpdate(ctx, newItem)
		return trace.Wrap(err)
	}

	claimKey, _, ok := accessRequestClaim(req)
	if !ok {
		_, err := s.ConditionalUpdate(ctx, newItem)
		return trace.Wrap(err)
	}
	claim, err := s.Get(ctx, claimKey)
	if trace.IsNotFound(err) || (err == nil && string(claim.Value) != req.GetName()) {
		_, err := s.ConditionalUpdate(ctx, newItem)
		return trace.Wrap(err)
	}
	if err != nil {
		return trace.Wrap(err)
	}

	_, err = s.AtomicWrite(ctx, []backend.ConditionalAction{
		{
			Key:       oldItem.Key,
			Condition: backend.Revision(oldItem.Revision),
			Action:    backend.Put(newItem),
		},
		{
			Key:       claimKey,
			Condition: backend.Revision(claim.Revision),
			Action:    backend.Delete(),
		},
	})
	return trace.Wrap(err)
}

// ApplyAccessReview applies a review to a request and returns the post-application state.
func (s *DynamicAccessService) ApplyAccessReview(ctx context.Context, params types.AccessReviewSubmission, checker services.ReviewPermissionChecker) (types.AccessRequest, error) {
	if err := params.Check(); err != nil {
		return nil, trace.Wrap(err)
	}
	retry, err := retryutils.NewLinear(retryutils.LinearConfig{
		Step: retryPeriod / 7,
		Max:  retryPeriod,
	})
	if err != nil {
		return nil, trace.Wrap(err)
	}
	// Review application is attempted multiple times in the event of concurrent writes.
	for i := 0; i < maxCmpAttempts; i++ {
		item, err := s.Get(ctx, accessRequestKey(params.RequestID))
		if err != nil {
			if trace.IsNotFound(err) {
				return nil, trace.NotFound("cannot apply review to access request %q (not found)", params.RequestID)
			}
			return nil, trace.Wrap(err)
		}
		req, err := itemToAccessRequest(*item)
		if err != nil {
			return nil, trace.Wrap(err)
		}

		// verify review permissions against request details
		if ok, err := checker.CanReviewRequest(req); err != nil || !ok {
			if err == nil {
				err = trace.AccessDenied("user %q cannot review request %q", params.Review.Author, params.RequestID)
			}
			return nil, trace.Wrap(err)
		}

		// run the application logic
		if err := services.ApplyAccessReview(req, params.Review, checker.UserState); err != nil {
			return nil, trace.Wrap(err)
		}

		newItem, err := itemFromAccessRequest(req)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		if _, err := s.ConditionalUpdate(ctx, newItem); err != nil {
			if trace.IsCompareFailed(err) {
				select {
				case <-retry.After():
					retry.Inc()
					continue
				case <-ctx.Done():
					return nil, trace.Wrap(ctx.Err())
				}
			}
			return nil, trace.Wrap(err)
		}
		return req, nil
	}
	return nil, trace.CompareFailed("too many concurrent writes to access request %s, try again later", params.RequestID)
}

func (s *DynamicAccessService) GetAccessRequest(ctx context.Context, name string) (types.AccessRequest, error) {
	return s.getAccessRequest(ctx, name)
}

func (s *DynamicAccessService) getAccessRequest(ctx context.Context, name string) (*types.AccessRequestV3, error) {
	item, err := s.Get(ctx, accessRequestKey(name))
	if err != nil {
		if trace.IsNotFound(err) {
			return nil, trace.NotFound("access request %q not found", name)
		}
		return nil, trace.Wrap(err)
	}
	req, err := itemToAccessRequest(*item)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return req, nil
}

// GetAccessRequests gets all currently active access requests.
func (s *DynamicAccessService) GetAccessRequests(ctx context.Context, filter types.AccessRequestFilter) ([]types.AccessRequest, error) {
	// Filters which specify ID are a special case since they will match exactly zero or one
	// possible requests.
	if filter.ID != "" {
		req, err := s.GetAccessRequest(ctx, filter.ID)
		if err != nil {
			// A filter with zero matches is still a success, it just
			// happens to return an empty slice.
			if trace.IsNotFound(err) {
				return nil, nil
			}
			return nil, trace.Wrap(err)
		}
		if !filter.Match(req) {
			// A filter with zero matches is still a success, it just
			// happens to return an empty slice.
			return nil, nil
		}
		return []types.AccessRequest{req}, nil
	}
	startKey := backend.ExactKey(accessRequestsPrefix)
	endKey := backend.RangeEnd(startKey)
	result, err := s.GetRange(ctx, startKey, endKey, backend.NoLimit)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	var requests []types.AccessRequest
	for _, item := range result.Items {
		if !item.Key.HasSuffix(backend.NewKey(paramsPrefix)) {
			// Item represents a different resource type in the
			// same namespace.
			continue
		}
		req, err := itemToAccessRequest(item)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		if !filter.Match(req) {
			continue
		}
		requests = append(requests, req)
	}
	return requests, nil
}

// ListAccessRequests is an access request getter with pagination and sorting options.
func (s *DynamicAccessService) ListAccessRequests(ctx context.Context, req *proto.ListAccessRequestsRequest) (*proto.ListAccessRequestsResponse, error) {
	if req.Filter == nil {
		req.Filter = &types.AccessRequestFilter{}
	}

	var rsp proto.ListAccessRequestsResponse

	// filters that specify an ID are a special case since they match exactly zero or one requests and we serve them via direct lookup.
	// note that we perform this fallback *before* checking parameters like page size and sort order. those values don't matter for this case,
	// and enforcing them may cause confusing behavior since single-request lookups are often forwarded here from the access request cache, which
	// supports some options that aren't supported in the context of direct backend lookup.
	if req.Filter.ID != "" {
		accessRequest, err := s.getAccessRequest(ctx, req.Filter.ID)
		if err != nil {
			// A filter with zero matches is still a success, it just
			// happens to return an empty page.
			if trace.IsNotFound(err) {
				return &rsp, nil
			}
			return nil, trace.Wrap(err)
		}
		if !req.Filter.Match(accessRequest) {
			// A filter with zero matches is still a success, it just
			// happens to return an empty page.
			return &rsp, nil
		}
		rsp.AccessRequests = append(rsp.AccessRequests, accessRequest)
		return &rsp, nil
	}

	if req.Sort != proto.AccessRequestSort_DEFAULT {
		return nil, trace.BadParameter("access request sort indexes other than DEFAULT cannot be used to load directly from the backend (expected %v, got %v)", proto.AccessRequestSort_DEFAULT, req.Sort)
	}

	if req.Descending {
		return nil, trace.BadParameter("access requests cannot be loaded directly from the backend with descending sort order")
	}

	// req.Filter.Match takes the AccessRequest interface type so convert to use the
	// AccessRequestV3 concrete type.
	filter := func(r *types.AccessRequestV3) bool {
		return req.Filter.Match(r)
	}

	var err error
	rsp.AccessRequests, rsp.NextKey, err = s.collectPage(ctx, int(req.Limit), req.StartKey, filter)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return &rsp, nil
}

// ListExpiredAccessRequests lists all access requests that are expired. This is used by
// the expiry service. Access requests expiration handling is done outside the backend
// because we need to emit audit events on the access requests expiry.
func (s *DynamicAccessService) ListExpiredAccessRequests(ctx context.Context, limit int, pageToken string) ([]*types.AccessRequestV3, string, error) {
	now := time.Now()
	return s.collectPage(ctx, limit, pageToken, func(r *types.AccessRequestV3) bool {
		return now.After(r.Expiry())
	})
}

func (s *DynamicAccessService) collectPage(ctx context.Context, limit int, start string, filter func(*types.AccessRequestV3) bool) ([]*types.AccessRequestV3, string, error) {
	if limit < 1 {
		limit = apidefaults.DefaultChunkSize
	}
	if limit > 16_000 {
		return nil, "", trace.BadParameter("page size of %d is too large", limit)
	}

	startKey := backend.ExactKey(accessRequestsPrefix)
	if start != "" {
		startKey = backend.NewKey(accessRequestsPrefix, start)
	}
	endKey := backend.RangeEnd(backend.ExactKey(accessRequestsPrefix))

	var res []*types.AccessRequestV3
	for item, err := range s.Backend.Items(ctx, backend.ItemsParams{
		StartKey: startKey,
		EndKey:   endKey,
	}) {
		if err != nil {
			return nil, "", trace.Wrap(err)
		}

		if !item.Key.HasSuffix(backend.NewKey(paramsPrefix)) {
			// Item represents a different resource type in the
			// same namespace.
			continue
		}

		accessRequest, err := itemToAccessRequest(item)
		if err != nil {
			s.logger.WarnContext(ctx, "Failed to unmarshal access request",
				"key", item.Key,
				"error", err,
			)
			continue
		}

		if !filter(accessRequest) {
			continue
		}

		if len(res) >= limit {
			return res, accessRequest.GetName(), nil
		}
		res = append(res, accessRequest)
	}
	return res, "", nil
}

// DeleteAccessRequest deletes an access request.
func (s *DynamicAccessService) DeleteAccessRequest(ctx context.Context, name string) error {
	err := s.Delete(ctx, accessRequestKey(name))
	if err != nil {
		if trace.IsNotFound(err) {
			return trace.NotFound("cannot delete access request %q (not found)", name)
		}
		return trace.Wrap(err)
	}
	return nil
}

func (s *DynamicAccessService) DeleteAllAccessRequests(ctx context.Context) error {
	startKey := backend.ExactKey(accessRequestsPrefix)
	endKey := backend.RangeEnd(startKey)
	return trace.Wrap(s.DeleteRange(ctx, startKey, endKey))
}

func (s *DynamicAccessService) UpsertAccessRequest(ctx context.Context, req types.AccessRequest) error {
	if err := services.ValidateAccessRequest(req); err != nil {
		return trace.Wrap(err)
	}
	item, err := itemFromAccessRequest(req)
	if err != nil {
		return trace.Wrap(err)
	}
	if _, err := s.Put(ctx, item); err != nil {
		return trace.Wrap(err)
	}
	return nil
}

// CreateAccessRequestAllowedPromotions creates AccessRequestAllowedPromotions object.
func (s *DynamicAccessService) CreateAccessRequestAllowedPromotions(ctx context.Context, req types.AccessRequest, accessLists *types.AccessRequestAllowedPromotions) error {
	// create the new access request promotion object
	item, err := itemFromAccessListPromotions(req, accessLists)
	if err != nil {
		return trace.Wrap(err)
	}

	if _, err := s.Create(ctx, item); err != nil {
		return trace.Wrap(err)
	}
	return nil
}

// GetAccessRequestAllowedPromotions returns AccessRequestAllowedPromotions object.
func (s *DynamicAccessService) GetAccessRequestAllowedPromotions(ctx context.Context, req types.AccessRequest) (*types.AccessRequestAllowedPromotions, error) {
	// get the access request promotions from the backend
	item, err := s.Get(ctx, AccessRequestAllowedPromotionKey(req.GetName()))
	if err != nil {
		if trace.IsNotFound(err) {
			// do not return nil as the caller will assume that nil error
			// means that there are some promotions
			return types.NewAccessRequestAllowedPromotions(nil), nil
		}
		return nil, trace.Wrap(err)
	}
	// unmarshal the access request promotions
	promotions, err := services.UnmarshalAccessRequestAllowedPromotion(item.Value)
	if err != nil {
		return nil, trace.Wrap(err)
	}

	return promotions, nil
}

func itemFromAccessRequest(req types.AccessRequest) (backend.Item, error) {
	value, err := services.MarshalAccessRequest(req)
	if err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	return backend.Item{
		Key:      accessRequestKey(req.GetName()),
		Value:    value,
		Revision: req.GetRevision(),
	}, nil
}

func itemFromAccessListPromotions(req types.AccessRequest, suggestedItems *types.AccessRequestAllowedPromotions) (backend.Item, error) {
	value, err := services.MarshalAccessRequestAllowedPromotion(suggestedItems)
	if err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	return backend.Item{
		Key:      AccessRequestAllowedPromotionKey(req.GetName()),
		Value:    value,
		Expires:  req.Expiry(), // expire the promotion at the same time as the access request
		Revision: req.GetRevision(),
	}, nil
}

func itemToAccessRequest(item backend.Item, opts ...services.MarshalOption) (*types.AccessRequestV3, error) {
	opts = append(
		opts,
		services.WithRevision(item.Revision),
	)
	req, err := services.UnmarshalAccessRequest(
		item.Value,
		opts...,
	)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	return req, nil
}

func accessRequestKey(name string) backend.Key {
	return backend.NewKey(accessRequestsPrefix, name, paramsPrefix)
}

func AccessRequestAllowedPromotionKey(name string) backend.Key {
	return backend.NewKey(accessRequestPromotionPrefix, name, paramsPrefix)
}

const (
	accessRequestsPrefix         = "access_requests"
	accessRequestPromotionPrefix = "access_request_promotions"
	rentARootClaimPrefix         = "rent_a_root_claims"
	vaeAppClaimPrefix            = "vae_app_claims"
	maxCmpAttempts               = 7
	retryPeriod                  = 2048 * time.Millisecond
)

// rentARootClaim returns the private backend key and the longest possible
// active window for an exact root-access request. Key components are hashed so
// user and node names cannot alter the backend key layout.
func rentARootClaim(req types.AccessRequest) (backend.Key, time.Time, bool) {
	if !isRentARootAccessRequest(req) {
		return backend.Key{}, time.Time{}, false
	}
	resources := req.GetAllRequestedResourceIDs()
	if len(resources) != 1 || resources[0].GetConstraints() != nil {
		return backend.Key{}, time.Time{}, false
	}
	resource := resources[0].GetResourceID()
	if resource.ClusterName == "" || resource.Kind != types.KindNode || resource.Name == "" || resource.SubResourceName != "" {
		return backend.Key{}, time.Time{}, false
	}
	return rentARootClaimKeyFor(req.GetUser(), resource.ClusterName, resource.Name),
		req.GetCreationTime().UTC().Add(teleport.RentARootPendingDuration + teleport.RentARootAccessDuration), true
}

func isRentARootAccessRequest(req types.AccessRequest) bool {
	return modules.GetModules().BuildType() == modules.BuildOSS &&
		teleport.IsRentARootAccessRequest(req.GetRoles(), req.GetSystemAnnotations())
}

func rentARootClaimKey(req types.AccessRequest) backend.Key {
	resource := req.GetAllRequestedResourceIDs()[0].GetResourceID()
	return rentARootClaimKeyFor(req.GetUser(), resource.ClusterName, resource.Name)
}

func rentARootClaimKeyFor(user, clusterName, nodeName string) backend.Key {
	return hashedClaimKey(rentARootClaimPrefix, user, clusterName, nodeName)
}

// vaeAppClaim returns the private backend key and the longest possible active
// window for an exact VAE application access request. The key intentionally
// excludes the app name so a VAE user can hold at most one grant per cluster.
func vaeAppClaim(req types.AccessRequest) (backend.Key, time.Time, bool) {
	if !teleport.IsVAEAppAccessRequest(req.GetRoles(), req.GetSystemAnnotations()) {
		return backend.Key{}, time.Time{}, false
	}
	resources := req.GetAllRequestedResourceIDs()
	if len(resources) != 1 || resources[0].GetConstraints() != nil {
		return backend.Key{}, time.Time{}, false
	}
	resource := resources[0].GetResourceID()
	if req.GetUser() == "" || resource.ClusterName == "" || resource.ClusterName == "*" || resource.Kind != types.KindApp || resource.Name == "" || resource.Name == "*" || resource.SubResourceName != "" {
		return backend.Key{}, time.Time{}, false
	}
	expires := req.Expiry()
	if accessExpiry := req.GetAccessExpiry(); expires.Before(accessExpiry) {
		expires = accessExpiry
	}
	if expires.IsZero() {
		return backend.Key{}, time.Time{}, false
	}
	return vaeAppClaimKeyFor(req.GetUser(), resource.ClusterName), expires.UTC(), true
}

func vaeAppClaimKey(req types.AccessRequest) backend.Key {
	resource := req.GetAllRequestedResourceIDs()[0].GetResourceID()
	return vaeAppClaimKeyFor(req.GetUser(), resource.ClusterName)
}

func vaeAppClaimKeyFor(user, clusterName string) backend.Key {
	return hashedClaimKey(vaeAppClaimPrefix, clusterName, user)
}

func accessRequestClaim(req types.AccessRequest) (backend.Key, time.Time, bool) {
	if claimKey, expiry, ok := rentARootClaim(req); ok {
		return claimKey, expiry, true
	}
	return vaeAppClaim(req)
}

func hashedClaimKey(prefix string, values ...string) backend.Key {
	hash := sha256.New()
	for _, value := range values {
		var length [4]byte
		binary.BigEndian.PutUint32(length[:], uint32(len(value)))
		_, _ = hash.Write(length[:])
		_, _ = hash.Write([]byte(value))
	}
	return backend.NewKey(prefix, hex.EncodeToString(hash.Sum(nil)), paramsPrefix)
}
