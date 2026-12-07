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
	"encoding/base64"
	"errors"
	"time"

	"github.com/gravitational/trace"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/backend"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/utils"
)

const (
	vaeAccessHistoryPrefix          = "vae_access_history"
	vaeAccessHistorySchemaVersion   = 1
	defaultVAEAccessHistoryPageSize = 25
	maxVAEAccessHistoryPageSize     = 100
	vaeAccessHistoryScanMultiplier  = 4
)

type vaeAccessHistoryCursor struct {
	Version    int    `json:"v"`
	ClusterKey string `json:"c"`
	GrantedAt  string `json:"g"`
	RequestID  string `json:"r"`
}

// CreateVAEAccessGrantWithHistory atomically writes a VAE request, its one-grant
// claim, and the durable history snapshot. The caller supplies only a snapshot
// already derived by Auth; request identity and expiry are checked here again.
func (s *DynamicAccessService) CreateVAEAccessGrantWithHistory(ctx context.Context, req types.AccessRequest, record types.VAEAccessHistoryRecord) (types.AccessRequest, error) {
	requestItem, err := prepareAccessRequestForCreate(req)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	claimKey, claimExpiry, ok := vaeAppClaim(req)
	if !ok {
		return nil, trace.BadParameter("VAE access history requires a valid VAE application access request")
	}
	if err := validateVAEAccessHistoryRecord(req, &record); err != nil {
		return nil, trace.Wrap(err)
	}
	historyItem, err := vaeAccessHistoryItem(record)
	if err != nil {
		return nil, trace.Wrap(err)
	}
	if err := s.createClaimedAccessRequest(ctx, req, requestItem, claimKey, claimExpiry, s.vaeAppClaimIsActive, "VAE application", "too many concurrent VAE application access requests", backend.ConditionalAction{
		Key:       historyItem.Key,
		Condition: backend.NotExists(),
		Action:    backend.Put(historyItem),
	}); err != nil {
		return nil, trace.Wrap(err)
	}
	return req, nil
}

// RevokeVAEAccessGrantWithHistory makes a VAE revocation durable before the
// caller performs the existing request denial and session cleanup. Legacy
// grants intentionally have no snapshot, but still receive the same lock.
func (s *DynamicAccessService) RevokeVAEAccessGrantWithHistory(ctx context.Context, requestID, revokedBy string) error {
	if requestID == "" || revokedBy == "" {
		return trace.BadParameter("VAE access history revocation requires request ID and actor")
	}
	for range maxCmpAttempts {
		requestItem, err := s.Get(ctx, accessRequestKey(requestID))
		if err != nil {
			return trace.Wrap(err)
		}
		req, err := itemToAccessRequest(*requestItem)
		if err != nil {
			return trace.Wrap(err)
		}
		if !teleport.IsVAEAppAccessRequest(req.GetRoles(), req.GetSystemAnnotations()) {
			return trace.BadParameter("access request %q is not a VAE application grant", requestID)
		}
		if _, _, ok := vaeAppClaim(req); !ok {
			return trace.BadParameter("VAE application access grant %q is malformed", requestID)
		}
		now := s.Clock().Now().UTC()
		if !now.Before(req.GetAccessExpiry()) {
			return trace.BadParameter("VAE application access grant %q has expired", requestID)
		}

		lockItem, err := vaeAccessRevocationLockItem(req)
		if err != nil {
			return trace.Wrap(err)
		}
		lockCondition := backend.NotExists()
		if existingLock, err := s.Get(ctx, lockItem.Key); err == nil {
			lockCondition = backend.Revision(existingLock.Revision)
		} else if !trace.IsNotFound(err) {
			return trace.Wrap(err)
		}

		// Keep the request revision in this transaction. If it is concurrently
		// resolved after the preflight check, no revocation outcome
		// may be recorded against the stale grant.
		actions := []backend.ConditionalAction{
			{Key: requestItem.Key, Condition: backend.Revision(requestItem.Revision), Action: backend.Nop()},
			{Key: lockItem.Key, Condition: lockCondition, Action: backend.Put(lockItem)},
		}
		claimKey, _, _ := vaeAppClaim(req)
		if claim, err := s.Get(ctx, claimKey); err == nil {
			// The claim has the access-expiry TTL. Its revision condition closes
			// the gap between the clock check above and the atomic write.
			actions = append(actions, backend.ConditionalAction{Key: claimKey, Condition: backend.Revision(claim.Revision), Action: backend.Nop()})
		} else if !trace.IsNotFound(err) {
			return trace.Wrap(err)
		}
		resource := req.GetAllRequestedResourceIDs()[0].GetResourceID()
		historyKey := vaeAccessHistoryKey(vaeAccessHistoryClusterKey(resource.ClusterName), vaeAccessHistoryTimestamp(req.GetCreationTime()), req.GetName())
		historyItem, err := s.Get(ctx, historyKey)
		if err == nil {
			var record types.VAEAccessHistoryRecord
			if err := utils.FastUnmarshal(historyItem.Value, &record); err != nil {
				return trace.Wrap(err)
			}
			if record.RevokedAt != nil {
				return nil
			}
			record.RevokedAt = &now
			record.RevokedBy = revokedBy
			record.RetentionExpiresAt = now.AddDate(1, 0, 0)
			value, err := utils.FastMarshal(record)
			if err != nil {
				return trace.Wrap(err)
			}
			updated := *historyItem
			updated.Value = value
			updated.Expires = record.RetentionExpiresAt
			actions = append(actions, backend.ConditionalAction{Key: historyKey, Condition: backend.Revision(historyItem.Revision), Action: backend.Put(updated)})
		} else if !trace.IsNotFound(err) {
			return trace.Wrap(err)
		}

		if _, err := s.AtomicWrite(ctx, actions); err == nil {
			return nil
		} else if !errors.Is(err, backend.ErrConditionFailed) {
			return trace.Wrap(err)
		}
	}
	return trace.CompareFailed("too many concurrent VAE access history revocations for %s", requestID)
}

func vaeAccessRevocationLockItem(req types.AccessRequest) (backend.Item, error) {
	expires := req.GetAccessExpiry().UTC()
	latestCertificateExpiry := req.GetCreationTime().UTC().Add(teleport.VAEAccessMaxDuration)
	if latestCertificateExpiry.After(expires) {
		expires = latestCertificateExpiry
	}
	lock, err := types.NewLock("vae-app-access-"+req.GetName(), types.LockSpecV2{
		Target:  types.LockTarget{AccessRequest: req.GetName()},
		Message: "Temporary application access was revoked.",
		Expires: &expires,
	})
	if err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	lock.SetExpiry(expires)
	value, err := services.MarshalLock(lock)
	if err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	return backend.Item{Key: backend.NewKey(locksPrefix, lock.GetName()), Value: value, Expires: lock.Expiry()}, nil
}

// ListVAEAccessHistory returns completed records newest grant first. A page may
// be empty with a cursor when a bounded scan encounters only active records.
func (s *DynamicAccessService) ListVAEAccessHistory(ctx context.Context, query types.VAEAccessHistoryQuery) (*types.VAEAccessHistoryPage, error) {
	if query.ClusterName == "" {
		return nil, trace.BadParameter("missing cluster name")
	}
	pageSize := int(query.PageSize)
	if pageSize == 0 {
		pageSize = defaultVAEAccessHistoryPageSize
	}
	if pageSize < 0 || pageSize > maxVAEAccessHistoryPageSize {
		return nil, trace.BadParameter("page size must be between 1 and %d", maxVAEAccessHistoryPageSize)
	}

	clusterKey := vaeAccessHistoryClusterKey(query.ClusterName)
	prefix := backend.ExactKey(vaeAccessHistoryPrefix, clusterKey)
	endKey := backend.RangeEnd(prefix)
	var after *vaeAccessHistoryCursor
	if query.PageToken != "" {
		cursor, err := decodeVAEAccessHistoryCursor(query.PageToken)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		if cursor.ClusterKey != clusterKey {
			return nil, trace.BadParameter("VAE access history page token is for another cluster")
		}
		item, err := s.Get(ctx, vaeAccessHistoryKey(cursor.ClusterKey, cursor.GrantedAt, cursor.RequestID))
		if err != nil {
			if trace.IsNotFound(err) {
				return nil, trace.BadParameter("invalid VAE access history page token")
			}
			return nil, trace.Wrap(err)
		}
		var record types.VAEAccessHistoryRecord
		if err := utils.FastUnmarshal(item.Value, &record); err != nil ||
			record.SchemaVersion != vaeAccessHistorySchemaVersion ||
			vaeAccessHistoryClusterKey(record.ClusterName) != cursor.ClusterKey ||
			vaeAccessHistoryTimestamp(record.GrantedAt) != cursor.GrantedAt ||
			record.RequestID != cursor.RequestID {
			return nil, trace.BadParameter("invalid VAE access history page token")
		}
		after = &cursor
		endKey = vaeAccessHistoryKey(cursor.ClusterKey, cursor.GrantedAt, cursor.RequestID)
	}

	page := &types.VAEAccessHistoryPage{}
	now := s.Clock().Now().UTC()
	scanned := 0
	scanLimit := pageSize * vaeAccessHistoryScanMultiplier
	var last *vaeAccessHistoryCursor
	for item, err := range s.Items(ctx, backend.ItemsParams{StartKey: prefix, EndKey: endKey, Descending: true, Limit: scanLimit + 1}) {
		if err != nil {
			return nil, trace.Wrap(err)
		}
		cursor, err := vaeAccessHistoryCursorFromKey(item.Key)
		if err != nil {
			return nil, trace.Wrap(err)
		}
		if after != nil && cursor.GrantedAt == after.GrantedAt && cursor.RequestID == after.RequestID {
			continue
		}
		if scanned == scanLimit {
			break
		}
		scanned++
		last = &cursor

		var record types.VAEAccessHistoryRecord
		if err := utils.FastUnmarshal(item.Value, &record); err != nil {
			return nil, trace.Wrap(err)
		}
		if now.Before(record.RetentionExpiresAt) && (record.RevokedAt != nil || !now.Before(record.ExpiresAt)) {
			page.Items = append(page.Items, record)
			if len(page.Items) == pageSize {
				page.NextPageToken, err = encodeVAEAccessHistoryCursor(*last)
				return page, trace.Wrap(err)
			}
		}
	}
	if scanned == scanLimit && last != nil {
		var err error
		page.NextPageToken, err = encodeVAEAccessHistoryCursor(*last)
		if err != nil {
			return nil, trace.Wrap(err)
		}
	}
	return page, nil
}

func validateVAEAccessHistoryRecord(req types.AccessRequest, record *types.VAEAccessHistoryRecord) error {
	resources := req.GetAllRequestedResourceIDs()
	resource := resources[0].GetResourceID()
	if record.RequestID != req.GetName() || record.Username != req.GetUser() || record.ClusterName != resource.ClusterName || record.ApplicationName != resource.Name {
		return trace.BadParameter("VAE access history snapshot does not match access request")
	}
	if record.GrantedBy == "" || record.Reason == "" || record.GrantedAt.IsZero() || record.ExpiresAt.IsZero() {
		return trace.BadParameter("incomplete VAE access history snapshot")
	}
	if record.Reason != req.GetRequestReason() || record.RevokedAt != nil || record.RevokedBy != "" {
		return trace.BadParameter("invalid initial VAE access history snapshot")
	}
	if !record.GrantedAt.Equal(req.GetCreationTime()) || !record.ExpiresAt.Equal(req.GetAccessExpiry()) || !record.ExpiresAt.Equal(req.Expiry()) {
		return trace.BadParameter("VAE access history timestamps do not match access request")
	}
	if !record.GrantedAt.Before(record.ExpiresAt) {
		return trace.BadParameter("VAE access history expiry must be after grant time")
	}
	record.SchemaVersion = vaeAccessHistorySchemaVersion
	record.GrantedAt = record.GrantedAt.UTC()
	record.ExpiresAt = record.ExpiresAt.UTC()
	record.RetentionExpiresAt = record.ExpiresAt.AddDate(1, 0, 0)
	return nil
}

func vaeAccessHistoryItem(record types.VAEAccessHistoryRecord) (backend.Item, error) {
	value, err := utils.FastMarshal(record)
	if err != nil {
		return backend.Item{}, trace.Wrap(err)
	}
	return backend.Item{
		Key:     vaeAccessHistoryKey(vaeAccessHistoryClusterKey(record.ClusterName), vaeAccessHistoryTimestamp(record.GrantedAt), record.RequestID),
		Value:   value,
		Expires: record.RetentionExpiresAt,
	}, nil
}

func vaeAccessHistoryClusterKey(clusterName string) string {
	return hashedClaimKey(vaeAccessHistoryPrefix, clusterName).Components()[1]
}

func vaeAccessHistoryKey(clusterKey, grantedAt, requestID string) backend.Key {
	return backend.NewKey(vaeAccessHistoryPrefix, clusterKey, grantedAt, base64.RawURLEncoding.EncodeToString([]byte(requestID)))
}

func vaeAccessHistoryTimestamp(t time.Time) string {
	return t.UTC().Format("20060102T150405.000000000Z")
}

func vaeAccessHistoryCursorFromKey(key backend.Key) (vaeAccessHistoryCursor, error) {
	components := key.Components()
	if len(components) != 4 || components[0] != vaeAccessHistoryPrefix {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history key")
	}
	requestID, err := base64.RawURLEncoding.DecodeString(components[3])
	if err != nil || len(requestID) == 0 || base64.RawURLEncoding.EncodeToString(requestID) != components[3] {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history key")
	}
	if _, err := time.Parse("20060102T150405.000000000Z", components[2]); err != nil {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history key")
	}
	return vaeAccessHistoryCursor{Version: vaeAccessHistorySchemaVersion, ClusterKey: components[1], GrantedAt: components[2], RequestID: string(requestID)}, nil
}

func encodeVAEAccessHistoryCursor(cursor vaeAccessHistoryCursor) (string, error) {
	cursor.Version = vaeAccessHistorySchemaVersion
	data, err := utils.FastMarshal(cursor)
	if err != nil {
		return "", trace.Wrap(err)
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func decodeVAEAccessHistoryCursor(token string) (vaeAccessHistoryCursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history page token")
	}
	var cursor vaeAccessHistoryCursor
	if err := utils.FastUnmarshal(data, &cursor); err != nil || cursor.Version != vaeAccessHistorySchemaVersion || cursor.ClusterKey == "" || cursor.GrantedAt == "" || cursor.RequestID == "" {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history page token")
	}
	if _, err := time.Parse("20060102T150405.000000000Z", cursor.GrantedAt); err != nil {
		return vaeAccessHistoryCursor{}, trace.BadParameter("invalid VAE access history page token")
	}
	return cursor, nil
}
