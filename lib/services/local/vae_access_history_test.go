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

package local

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gravitational/trace"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/backend"
	"github.com/gravitational/teleport/lib/utils"
)

func TestVAEHistoryAtomicCreate(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	service := setupDynamicAccessServiceWithClock(t, clockwork.NewFakeClockAt(created))
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	record := newVAEAccessHistoryRecord(req, "Remote desktop")
	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)
	_, err = service.GetAccessRequest(t.Context(), req.GetName())
	require.NoError(t, err)
	_, err = service.Get(t.Context(), vaeAppClaimKey(req))
	require.NoError(t, err)
	require.NoError(t, validateVAEAccessHistoryRecord(req, &record))
	item, err := vaeAccessHistoryItem(record)
	require.NoError(t, err)
	_, err = service.Get(t.Context(), item.Key)
	require.NoError(t, err)

	req = newVAEAppAccessRequest(t, "bob", "root", "app-b", created)
	record = newVAEAccessHistoryRecord(req, "Remote desktop")
	require.NoError(t, validateVAEAccessHistoryRecord(req, &record))
	item, err = vaeAccessHistoryItem(record)
	require.NoError(t, err)
	_, err = service.Create(t.Context(), item)
	require.NoError(t, err)

	_, err = service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.Error(t, err)
	_, err = service.GetAccessRequest(t.Context(), req.GetName())
	require.True(t, trace.IsNotFound(err))
	_, err = service.Get(t.Context(), vaeAppClaimKey(req))
	require.True(t, trace.IsNotFound(err))
}

func TestVAEHistoryRejectsGenericVAECreate(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	service := setupDynamicAccessServiceWithClock(t, clockwork.NewFakeClockAt(created))
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	_, err := service.CreateAccessRequestV2(t.Context(), req)
	require.Error(t, err)
	_, err = service.GetAccessRequest(t.Context(), req.GetName())
	require.True(t, trace.IsNotFound(err))
}

func TestVAEHistoryAtomicCreateBackendFailure(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	_, mem := setupDynamicAccessServiceWithBackend(t, clockwork.NewFakeClockAt(created))
	service := NewDynamicAccessService(failingAtomicWriteBackend{Backend: mem})
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	record := newVAEAccessHistoryRecord(req, "Remote desktop")

	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.Error(t, err)
	_, err = mem.Get(t.Context(), accessRequestKey(req.GetName()))
	require.True(t, trace.IsNotFound(err))
	_, err = mem.Get(t.Context(), vaeAppClaimKey(req))
	require.True(t, trace.IsNotFound(err))
	require.NoError(t, validateVAEAccessHistoryRecord(req, &record))
	item, err := vaeAccessHistoryItem(record)
	require.NoError(t, err)
	_, err = mem.Get(t.Context(), item.Key)
	require.True(t, trace.IsNotFound(err))
}

func TestVAEHistoryExpiry(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	req.SetAccessExpiry(created.Add(time.Minute))
	req.SetExpiry(created.Add(time.Minute))
	record := newVAEAccessHistoryRecord(req, "Remote desktop")
	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)

	page, err := service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Empty(t, page.Items)

	clock.Advance(time.Minute)
	require.NoError(t, service.DeleteAccessRequest(t.Context(), req.GetName()))
	_, err = service.GetAccessRequest(t.Context(), req.GetName())
	require.True(t, trace.IsNotFound(err), "the history must not depend on the removed source request")
	page, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Equal(t, []string{req.GetName()}, historyRequestIDs(page.Items))
}

func TestVAEHistoryRevocationIsImmutable(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	record := newVAEAccessHistoryRecord(req, "Remote desktop")
	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)

	clock.Advance(time.Minute)
	require.NoError(t, service.RevokeVAEAccessGrantWithHistory(t.Context(), req.GetName(), "pm-one"))
	clock.Advance(time.Minute)
	require.NoError(t, service.RevokeVAEAccessGrantWithHistory(t.Context(), req.GetName(), "pm-two"))

	page, err := service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	got := page.Items[0]
	require.Equal(t, "pm-one", got.RevokedBy)
	require.Equal(t, created.Add(time.Minute), *got.RevokedAt)
	require.Equal(t, created.Add(time.Minute).AddDate(1, 0, 0), got.RetentionExpiresAt)
	require.Equal(t, created, got.GrantedAt)
	require.Equal(t, req.GetAccessExpiry(), got.ExpiresAt)

	_, err = service.SetAccessRequestState(t.Context(), types.AccessRequestUpdate{RequestID: req.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)
	replacement := newVAEAppAccessRequest(t, "alice", "root", "app-b", created)
	require.NoError(t, replacement.SetState(types.RequestState_APPROVED))
	_, err = service.CreateVAEAccessGrantWithHistory(t.Context(), replacement, newVAEAccessHistoryRecord(replacement, "Other desktop"))
	require.NoError(t, err)
	require.NoError(t, service.RevokeVAEAccessGrantWithHistory(t.Context(), req.GetName(), "pm-three"))
	storedReplacement, err := service.GetAccessRequest(t.Context(), replacement.GetName())
	require.NoError(t, err)
	require.True(t, storedReplacement.GetState().IsApproved())
}

func TestVAEHistoryRevocationAtomicFailure(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	base, mem := setupDynamicAccessServiceWithBackend(t, clockwork.NewFakeClockAt(created))
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	record := newVAEAccessHistoryRecord(req, "Remote desktop")
	_, err := base.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)

	failing := NewDynamicAccessService(failingAtomicWriteBackend{Backend: mem})
	require.Error(t, failing.RevokeVAEAccessGrantWithHistory(t.Context(), req.GetName(), "pm"))
	_, err = mem.Get(t.Context(), backend.NewKey(locksPrefix, "vae-app-access-"+req.GetName()))
	require.True(t, trace.IsNotFound(err))
	require.NoError(t, validateVAEAccessHistoryRecord(req, &record))
	item, err := vaeAccessHistoryItem(record)
	require.NoError(t, err)
	stored, err := mem.Get(t.Context(), item.Key)
	require.NoError(t, err)
	var got types.VAEAccessHistoryRecord
	require.NoError(t, utils.FastUnmarshal(stored.Value, &got))
	require.Nil(t, got.RevokedAt)
	require.Empty(t, got.RevokedBy)
}

func TestVAEHistoryRevocationDoesNotCrossExpiry(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	base, mem := setupDynamicAccessServiceWithBackend(t, clock)
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	req.SetAccessExpiry(created.Add(time.Minute))
	req.SetExpiry(created.Add(time.Minute))
	record := newVAEAccessHistoryRecord(req, "Remote desktop")
	_, err := base.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)

	// Advance just before the backend evaluates the transaction. The request's
	// TTL expiry invalidates the Nop revision condition, so this cannot turn an
	// expired grant into a revoked one.
	tracing := NewDynamicAccessService(advanceClockOnAtomicWriteBackend{Backend: mem, clock: clock, advance: time.Minute})
	require.Error(t, tracing.RevokeVAEAccessGrantWithHistory(t.Context(), req.GetName(), "pm"))
	page, err := base.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Nil(t, page.Items[0].RevokedAt)
	require.Empty(t, page.Items[0].RevokedBy)
}

func TestVAEHistoryRetention(t *testing.T) {
	created := time.Date(2024, time.February, 29, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service := setupDynamicAccessServiceWithClock(t, clock)
	req := newVAEAppAccessRequest(t, "alice", "root", "app-a", created)
	req.SetAccessExpiry(created.Add(time.Minute))
	req.SetExpiry(created.Add(time.Minute))
	record := newVAEAccessHistoryRecord(req, "")
	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, record)
	require.NoError(t, err)
	retentionExpiresAt := time.Date(2025, time.March, 1, 12, 1, 0, 0, time.UTC)
	require.Equal(t, retentionExpiresAt, req.GetAccessExpiry().AddDate(1, 0, 0))

	clock.Advance(retentionExpiresAt.Add(-time.Nanosecond).Sub(clock.Now()))
	page, err := service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)

	clock.Advance(time.Nanosecond)
	page, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

func TestVAEHistoryLifecycleSurvivesServiceRestart(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created)
	service, backend := setupDynamicAccessServiceWithBackend(t, clock)

	first := newVAEAppAccessRequest(t, "alice", "root", "desktop-a", created)
	_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), first, newVAEAccessHistoryRecord(first, "Desktop A"))
	require.NoError(t, err)
	clock.Advance(time.Minute)
	require.NoError(t, service.RevokeVAEAccessGrantWithHistory(t.Context(), first.GetName(), "pm-one"))
	_, err = service.SetAccessRequestState(t.Context(), types.AccessRequestUpdate{RequestID: first.GetName(), State: types.RequestState_DENIED})
	require.NoError(t, err)

	second := newVAEAppAccessRequest(t, "alice", "root", "desktop-b", clock.Now().UTC())
	second.SetAccessExpiry(clock.Now().UTC().Add(time.Minute))
	second.SetExpiry(second.GetAccessExpiry())
	_, err = service.CreateVAEAccessGrantWithHistory(t.Context(), second, newVAEAccessHistoryRecord(second, "Desktop B"))
	require.NoError(t, err)

	// A new service instance over the persisted backend represents an Auth restart.
	restarted := NewDynamicAccessService(backend)
	clock.Advance(time.Minute)
	page, err := restarted.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	byID := make(map[string]types.VAEAccessHistoryRecord, len(page.Items))
	for _, record := range page.Items {
		byID[record.RequestID] = record
	}
	require.Equal(t, "pm-one", byID[first.GetName()].RevokedBy)
	require.Nil(t, byID[second.GetName()].RevokedAt)

	clock.Advance(byID[first.GetName()].RetentionExpiresAt.Sub(clock.Now()))
	page, err = restarted.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, second.GetName(), page.Items[0].RequestID)
}

func TestVAEHistoryPagination(t *testing.T) {
	created := time.Date(2026, time.December, 4, 12, 0, 0, 0, time.UTC)
	clock := clockwork.NewFakeClockAt(created.Add(2 * time.Hour))
	service := setupDynamicAccessServiceWithClock(t, clock)

	var expected []string
	for i := range 3 {
		req := newVAEAppAccessRequest(t, fmt.Sprintf("user-%d", i), "root", fmt.Sprintf("app-%d", i), created)
		req.SetName(uuid.NewString())
		req.SetAccessExpiry(created.Add(time.Minute))
		req.SetExpiry(created.Add(time.Minute))
		_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, newVAEAccessHistoryRecord(req, ""))
		require.NoError(t, err)
		expected = append(expected, req.GetName())
	}
	// These active records fill the first bounded scan, so the first page is
	// intentionally empty but must point at later completed records.
	for i := range 4 {
		grantTime := created.Add(time.Duration(i+1) * time.Minute)
		req := newVAEAppAccessRequest(t, fmt.Sprintf("active-%d", i), "root", fmt.Sprintf("active-app-%d", i), grantTime)
		_, err := service.CreateVAEAccessGrantWithHistory(t.Context(), req, newVAEAccessHistoryRecord(req, ""))
		require.NoError(t, err)
	}

	page, err := service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root", PageSize: 1})
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.NotEmpty(t, page.NextPageToken)

	var got []string
	for page.NextPageToken != "" {
		page, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root", PageSize: 1, PageToken: page.NextPageToken})
		require.NoError(t, err)
		got = append(got, historyRequestIDs(page.Items)...)
	}
	sort.Slice(expected, func(i, j int) bool {
		return vaeAccessHistoryKey(vaeAccessHistoryClusterKey("root"), vaeAccessHistoryTimestamp(created), expected[i]).Compare(vaeAccessHistoryKey(vaeAccessHistoryClusterKey("root"), vaeAccessHistoryTimestamp(created), expected[j])) > 0
	})
	require.Equal(t, expected, got)

	_, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "leaf", PageToken: encodeHistoryCursor(t, vaeAccessHistoryCursor{ClusterKey: vaeAccessHistoryClusterKey("root"), GrantedAt: vaeAccessHistoryTimestamp(created), RequestID: expected[0]})})
	require.True(t, trace.IsBadParameter(err))
	_, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root", PageToken: "not-a-token"})
	require.True(t, trace.IsBadParameter(err))
	_, err = service.ListVAEAccessHistory(t.Context(), types.VAEAccessHistoryQuery{ClusterName: "root", PageToken: encodeHistoryCursor(t, vaeAccessHistoryCursor{
		ClusterKey: vaeAccessHistoryClusterKey("root"),
		GrantedAt:  vaeAccessHistoryTimestamp(created),
		RequestID:  "forged-request-id",
	})})
	require.True(t, trace.IsBadParameter(err))
}

func newVAEAccessHistoryRecord(req types.AccessRequest, displayName string) types.VAEAccessHistoryRecord {
	resource := req.GetAllRequestedResourceIDs()[0].GetResourceID()
	req.SetRequestReason("maintenance")
	return types.VAEAccessHistoryRecord{
		RequestID:              req.GetName(),
		ClusterName:            resource.ClusterName,
		Username:               req.GetUser(),
		ApplicationName:        resource.Name,
		ApplicationDisplayName: displayName,
		GrantedBy:              "pm",
		Reason:                 req.GetRequestReason(),
		GrantedAt:              req.GetCreationTime(),
		ExpiresAt:              req.GetAccessExpiry(),
	}
}

func historyRequestIDs(records []types.VAEAccessHistoryRecord) []string {
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.RequestID)
	}
	return ids
}

func encodeHistoryCursor(t *testing.T, cursor vaeAccessHistoryCursor) string {
	t.Helper()
	token, err := encodeVAEAccessHistoryCursor(cursor)
	require.NoError(t, err)
	return token
}

type failingAtomicWriteBackend struct{ backend.Backend }

func (failingAtomicWriteBackend) AtomicWrite(context.Context, []backend.ConditionalAction) (string, error) {
	return "", trace.ConnectionProblem(nil, "injected atomic write failure")
}

type advanceClockOnAtomicWriteBackend struct {
	backend.Backend
	clock   *clockwork.FakeClock
	advance time.Duration
}

func (b advanceClockOnAtomicWriteBackend) AtomicWrite(ctx context.Context, actions []backend.ConditionalAction) (string, error) {
	b.clock.Advance(b.advance)
	// Memory backend removes TTL-expired items while reading; force that normal
	// expiry path before the wrapped transaction checks its revisions.
	for _, action := range actions {
		_, _ = b.Backend.Get(ctx, action.Key)
	}
	return b.Backend.AtomicWrite(ctx, actions)
}
