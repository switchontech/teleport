// Copyright 2026 Gravitational, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.package local

package local

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/gravitational/trace"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/client/proto"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/api/utils/clientutils"
	"github.com/gravitational/teleport/lib/backend"
	"github.com/gravitational/teleport/lib/backend/memory"
	"github.com/gravitational/teleport/lib/itertools/stream"
	"github.com/gravitational/teleport/lib/modules"
	"github.com/gravitational/teleport/lib/modules/modulestest"
	"github.com/gravitational/teleport/lib/services"
)

func Test_DynamicAccessService_ListExpiredAccessRequests(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		service, _ := setupDynamicAccessService(t)

		// create 2 non-expired, 100 expired, 2 non-expired, 100 expired, 2 non-expired
		// 206 in total
		for range 2 {
			createAccessRequestWithExpiry(t, service, time.Now().Add(1*time.Hour))
		}
		for range 100 {
			createAccessRequestWithExpiry(t, service, time.Now().Add(-1*time.Hour))
		}
		for range 2 {
			createAccessRequestWithExpiry(t, service, time.Now().Add(1*time.Hour))
		}
		for range 100 {
			createAccessRequestWithExpiry(t, service, time.Now().Add(-1*time.Hour))
		}
		for range 2 {
			createAccessRequestWithExpiry(t, service, time.Now().Add(1*time.Hour))
		}

		// List all.
		requests, err := stream.Collect(clientutils.Resources(ctx, service.ListExpiredAccessRequests))
		require.NoError(t, err)
		require.Len(t, requests, 200)

		// List all with an arbitrary page size.
		requests, err = stream.Collect(clientutils.ResourcesWithPageSize(ctx, service.ListExpiredAccessRequests, 27))
		require.NoError(t, err)
		require.Len(t, requests, 200)

		// List all with with a page size of 1.
		requests, err = stream.Collect(clientutils.ResourcesWithPageSize(ctx, service.ListExpiredAccessRequests, 1))
		require.NoError(t, err)
		require.Len(t, requests, 200)

		// List single page.
		requests, nextToken, err := service.ListExpiredAccessRequests(ctx, 83, "")
		require.NoError(t, err)
		require.NotEmpty(t, nextToken)
		require.Len(t, requests, 83)

		// Expire all.
		time.Sleep(1*time.Hour + 1*time.Second)
		synctest.Wait()

		// List all expecting to have all listed as expired.
		requests, err = stream.Collect(clientutils.Resources(ctx, service.ListExpiredAccessRequests))
		require.NoError(t, err)
		require.Len(t, requests, 206)
	})
}

func Test_DynamicAccessService_range_boundary(t *testing.T) {
	t.Parallel()
	synctest.Test(t, syncTest_DynamicAccessService_range_boundary)
}

func TestRentARootPendingExpiry(t *testing.T) {
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.FixedZone("IST", 5*60*60+30*60))
	require.Equal(t, created.UTC().Add(time.Hour), teleport.RentARootPendingExpiry(created))
}

func Test_DynamicAccessService_RentARootApprovalStartsAccessTimer(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())

	clock.Advance(40 * time.Minute)
	approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID: req.GetName(),
		State:     types.RequestState_APPROVED,
	})
	require.NoError(t, err)
	require.Equal(t, clock.Now(), *approved.GetAssumeStartTime())
	require.Equal(t, clock.Now().Add(teleport.RentARootAccessDuration), approved.GetAccessExpiry())
	require.Equal(t, approved.GetAccessExpiry(), approved.Expiry())
}

func Test_DynamicAccessService_RentARootApprovalDoesNotExtendAccess(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())

	clock.Advance(40 * time.Minute)
	first, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)

	clock.Advance(10 * time.Minute)
	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_PENDING})
	require.Error(t, err)

	clock.Advance(40 * time.Minute)
	second, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)
	require.Equal(t, first.GetAccessExpiry(), second.GetAccessExpiry())
	require.Equal(t, first.Expiry(), second.Expiry())
	require.Equal(t, first.GetAssumeStartTime(), second.GetAssumeStartTime())
}

func Test_DynamicAccessService_RentARootDenialDoesNotExtendExpiry(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())

	clock.Advance(40 * time.Minute)
	approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)

	clock.Advance(10 * time.Minute)
	denied, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	require.Equal(t, approved.GetAccessExpiry(), denied.GetAccessExpiry())
	require.Equal(t, approved.Expiry(), denied.Expiry())
	require.Equal(t, types.RequestState_DENIED, denied.GetState())

	clock.Advance(10 * time.Minute)
	deniedAgain, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	require.Equal(t, denied.GetAccessExpiry(), deniedAgain.GetAccessExpiry())
	require.Equal(t, denied.Expiry(), deniedAgain.Expiry())
}

func Test_DynamicAccessService_RentARootClaimIsAtomic(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)

	requests := []types.AccessRequest{
		newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created),
		newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created),
	}
	start := make(chan struct{})
	errs := make(chan error, len(requests))
	var wg sync.WaitGroup
	for _, request := range requests {
		request := request
		wg.Go(func() {
			<-start
			_, err := service.CreateAccessRequestV2(ctx, request)
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)

	var success, duplicate int
	for err := range errs {
		if err == nil {
			success++
		} else {
			require.True(t, trace.IsAlreadyExists(err), "unexpected error: %v", err)
			duplicate++
		}
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, duplicate)

	stored, err := service.GetAccessRequests(ctx, types.AccessRequestFilter{User: "alice"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, created.Add(teleport.RentARootPendingDuration), stored[0].Expiry())
	require.Equal(t, stored[0].Expiry(), stored[0].GetAccessExpiry())
}

func Test_DynamicAccessService_RentARootSpecialCasesAreOSSGated(t *testing.T) {
	for _, buildType := range []string{modules.BuildOSS, modules.BuildCommunity, modules.BuildEnterprise, "unknown"} {
		t.Run(buildType, func(t *testing.T) {
			modulestest.SetTestModules(t, modulestest.Modules{TestBuildType: buildType})
			ctx := t.Context()
			created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
			clock := clockwork.NewFakeClockAt(created)
			service := setupDynamicAccessServiceWithClock(t, clock)

			first := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created)
			_, _, claimed := rentARootClaim(first)
			require.Equal(t, buildType == modules.BuildOSS, claimed)
			_, err := service.CreateAccessRequestV2(ctx, first)
			require.NoError(t, err)

			second := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created)
			_, err = service.CreateAccessRequestV2(ctx, second)
			if buildType == modules.BuildOSS {
				require.ErrorIs(t, err, trace.AlreadyExists("active root access request already exists"))
			} else {
				require.NoError(t, err)
			}

			clock.Advance(40 * time.Minute)
			approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{
				RequestID: first.GetName(),
				State:     types.RequestState_APPROVED,
			})
			require.NoError(t, err)
			if buildType == modules.BuildOSS {
				require.Equal(t, clock.Now().Add(teleport.RentARootAccessDuration), approved.GetAccessExpiry())
				require.Equal(t, clock.Now(), *approved.GetAssumeStartTime())
			} else {
				require.Equal(t, created.Add(teleport.RentARootPendingDuration), approved.GetAccessExpiry())
				require.Nil(t, approved.GetAssumeStartTime())
			}
		})
	}
}

func Test_DynamicAccessService_RentARootClaimLifecycle(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)

	first := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created)
	_, err := service.CreateAccessRequestV2(ctx, first)
	require.NoError(t, err)

	differentNode := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-2", created)
	_, err = service.CreateAccessRequestV2(ctx, differentNode)
	require.NoError(t, err)

	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: first.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	freshAfterDenial := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created)
	_, err = service.CreateAccessRequestV2(ctx, freshAfterDenial)
	require.NoError(t, err)
	require.NotEqual(t, first.GetName(), freshAfterDenial.GetName())
	// Retrying an old denial must not release a newer request's reservation.
	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: first.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	_, err = service.CreateAccessRequestV2(ctx, newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created))
	require.True(t, trace.IsAlreadyExists(err), "the newer root request must retain its reservation: %v", err)

	clock.Advance(teleport.RentARootPendingDuration)
	freshAfterExpiry := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-2", clock.Now())
	_, err = service.CreateAccessRequestV2(ctx, freshAfterExpiry)
	require.NoError(t, err)
	require.NotEqual(t, differentNode.GetName(), freshAfterExpiry.GetName())
}

func Test_DynamicAccessService_VAEAppClaimIsAtomic(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	service := setupDynamicAccessServiceWithClock(t, clockwork.NewFakeClockAt(created))
	// Separate Auth service instances must coordinate through the backend.
	services := []*DynamicAccessService{service, NewDynamicAccessService(service.Backend)}

	requests := []types.AccessRequest{
		newVAEAppAccessRequest(t, "alice", "cluster", "app-a", created),
		newVAEAppAccessRequest(t, "alice", "cluster", "app-b", created),
	}
	start := make(chan struct{})
	errs := make(chan error, len(requests))
	var wg sync.WaitGroup
	for i, request := range requests {
		request := request
		wg.Go(func() {
			<-start
			_, err := services[i].CreateVAEAccessGrantWithHistory(ctx, request, newVAEAccessHistoryRecordForRequest(request))
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)

	var success, duplicate int
	for err := range errs {
		if err == nil {
			success++
		} else {
			require.True(t, trace.IsAlreadyExists(err), "unexpected error: %v", err)
			duplicate++
		}
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, duplicate)

	stored, err := service.GetAccessRequests(ctx, types.AccessRequestFilter{User: "alice"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
}

func Test_DynamicAccessService_VAEAppClaimLifecycle(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)

	first := newVAEAppAccessRequest(t, "alice", "cluster", "app-a", created)
	_, err := service.CreateVAEAccessGrantWithHistory(ctx, first, newVAEAccessHistoryRecordForRequest(first))
	require.NoError(t, err)

	secondUser := newVAEAppAccessRequest(t, "bob", "cluster", "app-a", created)
	_, err = service.CreateVAEAccessGrantWithHistory(ctx, secondUser, newVAEAccessHistoryRecordForRequest(secondUser))
	require.NoError(t, err, "different VAE users must be able to hold grants")

	sameUser := newVAEAppAccessRequest(t, "alice", "cluster", "app-b", created)
	_, err = service.CreateVAEAccessGrantWithHistory(ctx, sameUser, newVAEAccessHistoryRecordForRequest(sameUser))
	require.ErrorIs(t, err, trace.AlreadyExists("active VAE application access request already exists"))

	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: first.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)
	sameUser = newVAEAppAccessRequest(t, "alice", "cluster", "app-b", created)
	_, err = service.CreateVAEAccessGrantWithHistory(ctx, sameUser, newVAEAccessHistoryRecordForRequest(sameUser))
	require.ErrorIs(t, err, trace.AlreadyExists("active VAE application access request already exists"))

	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: first.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	freshAfterDenial := newVAEAppAccessRequest(t, "alice", "cluster", "app-b", created)
	_, err = service.CreateVAEAccessGrantWithHistory(ctx, freshAfterDenial, newVAEAccessHistoryRecordForRequest(freshAfterDenial))
	require.NoError(t, err)

	clock.Advance(teleport.VAEAccessMaxDuration)
	replacement := newVAEAppAccessRequest(t, "alice", "cluster", "app-a", clock.Now())
	_, err = service.CreateVAEAccessGrantWithHistory(ctx, replacement, newVAEAccessHistoryRecordForRequest(replacement))
	require.NoError(t, err, "claim must be replaceable after its access expiry")
}

func Test_DynamicAccessService_MalformedVAEAppRequestsDoNotClaim(t *testing.T) {
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		mutate func(types.AccessRequest)
	}{
		{
			name: "wildcard cluster",
			mutate: func(req types.AccessRequest) {
				req.SetRequestedResourceAccessIDs([]types.ResourceAccessID{{Id: types.ResourceID{ClusterName: "*", Kind: types.KindApp, Name: "app-a"}}})
			},
		},
		{
			name: "wildcard application",
			mutate: func(req types.AccessRequest) {
				req.SetRequestedResourceAccessIDs([]types.ResourceAccessID{{Id: types.ResourceID{ClusterName: "cluster", Kind: types.KindApp, Name: "*"}}})
			},
		},
		{
			name: "wrong workflow annotation",
			mutate: func(req types.AccessRequest) {
				req.SetSystemAnnotations(map[string][]string{teleport.VAEAccessWorkflowAnnotationKey: {"other"}})
			},
		},
		{
			name: "wrong resource kind",
			mutate: func(req types.AccessRequest) {
				req.SetRequestedResourceAccessIDs([]types.ResourceAccessID{{Id: types.ResourceID{ClusterName: "cluster", Kind: types.KindNode, Name: "node"}}})
			},
		},
		{
			name: "multiple resources",
			mutate: func(req types.AccessRequest) {
				req.SetRequestedResourceAccessIDs([]types.ResourceAccessID{
					{Id: types.ResourceID{ClusterName: "cluster", Kind: types.KindApp, Name: "app-a"}},
					{Id: types.ResourceID{ClusterName: "cluster", Kind: types.KindApp, Name: "app-b"}},
				})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := setupDynamicAccessServiceWithClock(t, clockwork.NewFakeClockAt(created))
			malformed := newVAEAppAccessRequest(t, "alice", "cluster", "app-a", created)
			tt.mutate(malformed)
			_, _, claimed := vaeAppClaim(malformed)
			require.False(t, claimed)
			_, err := service.CreateAccessRequestV2(t.Context(), malformed)
			require.NoError(t, err)

			_, err = service.CreateAccessRequestV2(t.Context(), newVAEAppAccessRequest(t, "alice", "cluster", "app-b", created))
			require.NoError(t, err, "malformed VAE request must not reserve an app claim")
		})
	}
}

func Test_DynamicAccessService_RentARootApprovalThenDenialWins(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)

	request := newScopedRentARootAccessRequest(t, "alice", "cluster", "node-1", created)
	_, err := service.CreateAccessRequestV2(ctx, request)
	require.NoError(t, err)
	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: request.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)
	denied, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: request.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	require.True(t, denied.GetState().IsDenied())

	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: request.GetName(), State: types.RequestState_APPROVED})
	require.Error(t, err)
}

func Test_DynamicAccessService_RentARootRejectsAssumeStartTimeChange(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())

	clock.Advance(40 * time.Minute)
	approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)
	changedStart := approved.GetAssumeStartTime().Add(time.Minute)
	_, err = service.SetAccessRequestState(ctx, types.AccessRequestUpdate{
		RequestID:       req.GetName(),
		State:           types.RequestState_APPROVED,
		AssumeStartTime: &changedStart,
	})
	require.Error(t, err)
	require.Equal(t, approved.GetAssumeStartTime(), mustGetAccessRequest(t, service, req.GetName()).GetAssumeStartTime())
}

func Test_DynamicAccessService_RentARootConcurrentApprovalDoesNotExtendAccess(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())
	clock.Advance(40 * time.Minute)

	results := make(chan types.AccessRequest, 2)
	errs := make(chan error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			<-start
			approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
			if err != nil {
				errs <- err
				return
			}
			results <- approved
		})
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	require.Empty(t, errs)
	require.Len(t, results, 2)
	for approved := range results {
		require.Equal(t, clock.Now().Add(teleport.RentARootAccessDuration), approved.GetAccessExpiry())
		require.Equal(t, approved.GetAccessExpiry(), approved.Expiry())
	}
}

func Test_DynamicAccessService_RentARootRejectsExpiredResolution(t *testing.T) {
	for _, state := range []types.RequestState{types.RequestState_APPROVED, types.RequestState_DENIED} {
		t.Run(state.String(), func(t *testing.T) {
			ctx := t.Context()
			created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
			clock := clockwork.NewFakeClockAt(created)
			service := setupDynamicAccessServiceWithClock(t, clock)
			req := createRentARootAccessRequest(t, service, created, []string{teleport.RentARootAccessRequestRole}, rentARootAnnotations())

			clock.Advance(teleport.RentARootPendingDuration)
			_, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: state})
			require.Error(t, err)
			require.Equal(t, types.RequestState_PENDING, mustGetAccessRequest(t, service, req.GetName()).GetState())
		})
	}
}

func Test_DynamicAccessService_NonRentARootRequestsKeepExistingApprovalExpiry(t *testing.T) {
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		roles       []string
		annotations map[string][]string
	}{
		{name: "generic", roles: []string{"test_role_1"}},
		{name: "wrong marker", roles: []string{teleport.RentARootAccessRequestRole}, annotations: map[string][]string{teleport.RentARootAccessWorkflowAnnotationKey: {"other"}}},
		{name: "wrong role", roles: []string{"other"}, annotations: rentARootAnnotations()},
		{name: "multiple roles", roles: []string{teleport.RentARootAccessRequestRole, "other"}, annotations: rentARootAnnotations()},
		{name: "extra annotation", roles: []string{teleport.RentARootAccessRequestRole}, annotations: map[string][]string{teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue}, "other": {"value"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			clock := clockwork.NewFakeClockAt(created)
			service := setupDynamicAccessServiceWithClock(t, clock)
			req := createRentARootAccessRequest(t, service, created, tt.roles, tt.annotations)

			clock.Advance(40 * time.Minute)
			approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
			require.NoError(t, err)
			require.Equal(t, teleport.RentARootPendingExpiry(created), approved.GetAccessExpiry())
			require.Equal(t, teleport.RentARootPendingExpiry(created), approved.Expiry())
			require.Nil(t, approved.GetAssumeStartTime())
		})
	}
}

func Test_DynamicAccessService_GenericRequestCanReturnToPending(t *testing.T) {
	ctx := t.Context()
	created := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := createRentARootAccessRequest(t, service, created, []string{"test_role_1"}, nil)

	approved, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_APPROVED})
	require.NoError(t, err)
	pending, err := service.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_PENDING})
	require.NoError(t, err)
	require.Equal(t, types.RequestState_PENDING, pending.GetState())
	require.Equal(t, approved.GetAccessExpiry(), pending.GetAccessExpiry())
}

func syncTest_DynamicAccessService_range_boundary(t *testing.T) {
	ctx := t.Context()
	service, _ := setupDynamicAccessService(t)

	ongoingRequest := createAccessRequestWithExpiry(t, service, time.Now().Add(1))
	expiredRequest := createAccessRequestWithExpiry(t, service, time.Now().Add(-1))
	// Create some access requests outside the expected key range to validate they are
	// not listed.
	mustUpsertAccessRequestCustomKey(t, service, backend.NewKey("aaa", paramsPrefix), newAccessRequestWithExpiry(t, time.Now().Add(1)))
	mustUpsertAccessRequestCustomKey(t, service, backend.NewKey("aaa", paramsPrefix), newAccessRequestWithExpiry(t, time.Now().Add(-1)))
	mustUpsertAccessRequestCustomKey(t, service, backend.NewKey("zzz", paramsPrefix), newAccessRequestWithExpiry(t, time.Now().Add(1)))
	mustUpsertAccessRequestCustomKey(t, service, backend.NewKey("zzz", paramsPrefix), newAccessRequestWithExpiry(t, time.Now().Add(-1)))

	listAccessRequestsFn := func(ctx context.Context, limit int, pageToken string) ([]*types.AccessRequestV3, string, error) {
		resp, err := service.ListAccessRequests(ctx, &proto.ListAccessRequestsRequest{Limit: int32(limit), StartKey: pageToken})
		return resp.GetAccessRequests(), resp.GetNextKey(), err
	}
	allRequests, err := stream.Collect(clientutils.ResourcesWithPageSize(ctx, listAccessRequestsFn, 1))
	require.NoError(t, err)
	require.Len(t, allRequests, 2)
	require.ElementsMatch(t, resourceNames(ongoingRequest, expiredRequest), resourceNames(allRequests...))

	expiredRequests, err := stream.Collect(clientutils.ResourcesWithPageSize(ctx, service.ListExpiredAccessRequests, 1))
	require.NoError(t, err)
	require.Len(t, expiredRequests, 1)
	require.Equal(t, expiredRequest.GetName(), expiredRequests[0].GetName())
}

func setupDynamicAccessService(t *testing.T) (*DynamicAccessService, *memory.Memory) {
	return setupDynamicAccessServiceWithBackend(t, nil)
}

func setupDynamicAccessServiceWithClock(t *testing.T, clock clockwork.Clock) *DynamicAccessService {
	service, _ := setupDynamicAccessServiceWithBackend(t, clock)
	return service
}

func setupDynamicAccessServiceWithBackend(t *testing.T, clock clockwork.Clock) (*DynamicAccessService, *memory.Memory) {
	t.Helper()
	ctx := t.Context()

	mem, err := memory.New(memory.Config{
		Context: ctx,
		Clock:   clock,
	})
	require.NoError(t, err)

	return NewDynamicAccessService(backend.NewSanitizer(mem)), mem
}

func createRentARootAccessRequest(t *testing.T, service *DynamicAccessService, created time.Time, roles []string, annotations map[string][]string) types.AccessRequest {
	t.Helper()
	req, err := types.NewAccessRequest(uuid.NewString(), "alice", roles...)
	require.NoError(t, err)
	req.SetCreationTime(created)
	req.SetSystemAnnotations(annotations)
	req.SetAccessExpiry(teleport.RentARootPendingExpiry(created))
	req.SetExpiry(teleport.RentARootPendingExpiry(created))
	createdRequest, err := service.CreateAccessRequestV2(t.Context(), req)
	require.NoError(t, err)
	return createdRequest
}

func newScopedRentARootAccessRequest(t *testing.T, user, clusterName, nodeName string, created time.Time) types.AccessRequest {
	t.Helper()
	req, err := services.NewAccessRequestWithResources(user, []string{teleport.RentARootAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{
			ClusterName: clusterName,
			Kind:        types.KindNode,
			Name:        nodeName,
		},
	}})
	require.NoError(t, err)
	req.SetCreationTime(created)
	req.SetSystemAnnotations(rentARootAnnotations())
	req.SetAccessExpiry(created.Add(teleport.RentARootPendingDuration))
	req.SetExpiry(created.Add(teleport.RentARootPendingDuration))
	return req
}

func newVAEAppAccessRequest(t *testing.T, user, clusterName, appName string, created time.Time) types.AccessRequest {
	t.Helper()
	req, err := services.NewAccessRequestWithResources(user, []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{
		Id: types.ResourceID{
			ClusterName: clusterName,
			Kind:        types.KindApp,
			Name:        appName,
		},
	}})
	require.NoError(t, err)
	req.SetCreationTime(created)
	req.SetSystemAnnotations(map[string][]string{
		teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue},
		teleport.VAEAccessTTLAnnotationKey:      {"180"},
	})
	req.SetAccessExpiry(created.Add(teleport.VAEAccessMaxDuration))
	req.SetExpiry(created.Add(teleport.VAEAccessMaxDuration))
	return req
}

func newVAEAccessHistoryRecordForRequest(req types.AccessRequest) types.VAEAccessHistoryRecord {
	resource := req.GetAllRequestedResourceIDs()[0].GetResourceID()
	if req.GetRequestReason() == "" {
		req.SetRequestReason("test VAE access")
	}
	return types.VAEAccessHistoryRecord{
		RequestID:       req.GetName(),
		ClusterName:     resource.ClusterName,
		Username:        req.GetUser(),
		ApplicationName: resource.Name,
		GrantedBy:       "pm",
		Reason:          req.GetRequestReason(),
		GrantedAt:       req.GetCreationTime(),
		ExpiresAt:       req.GetAccessExpiry(),
	}
}

func rentARootAnnotations() map[string][]string {
	return map[string][]string{
		teleport.RentARootAccessWorkflowAnnotationKey: {teleport.RentARootAccessWorkflowAnnotationValue},
	}
}

func mustGetAccessRequest(t *testing.T, service *DynamicAccessService, name string) types.AccessRequest {
	t.Helper()
	req, err := service.GetAccessRequest(t.Context(), name)
	require.NoError(t, err)
	return req
}

func newAccessRequestWithExpiry(t *testing.T, expiry time.Time) types.AccessRequest {
	t.Helper()

	req, err := types.NewAccessRequest(uuid.NewString(), "alice", "test_role_1")
	require.NoError(t, err)
	req.SetExpiry(expiry)

	return req
}

func createAccessRequestWithExpiry(t *testing.T, service *DynamicAccessService, expiry time.Time) types.AccessRequest {
	t.Helper()
	ctx := t.Context()

	req, err := service.CreateAccessRequestV2(ctx, newAccessRequestWithExpiry(t, expiry))
	require.NoError(t, err)

	return req
}

func mustUpsertAccessRequestCustomKey(t *testing.T, service *DynamicAccessService, key backend.Key, req types.AccessRequest) types.AccessRequest {
	t.Helper()
	ctx := t.Context()

	err := services.ValidateAccessRequest(req)
	require.NoError(t, err)

	item, err := itemFromAccessRequest(req)
	require.NoError(t, err)
	item.Key = key

	lease, err := service.Put(ctx, item)
	require.NoError(t, err)

	req.SetRevision(lease.Revision)
	return req
}

func resourceNames[T types.Resource](resources ...T) []string {
	var names []string
	for _, r := range resources {
		names = append(names, r.GetName())
	}
	return names
}
