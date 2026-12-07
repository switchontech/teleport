package auth

import (
	"context"
	"time"

	"github.com/gravitational/trace"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/services"
)

// The existing request-target locks are durable recovery records. Never remove
// them after cleanup: issued certificates must remain blocked until expiry.
func (a *Server) runVAEAppRevocationCleanup() {
	for {
		ctx, cancel := context.WithTimeout(a.closeCtx, 30*time.Second)
		if err := a.cleanupRevokedVAEAppSessions(ctx); err != nil {
			a.logger.WarnContext(ctx, "Failed to finish VAE revocation; will retry", "error", err)
		}
		cancel()
		select {
		case <-a.closeCtx.Done():
			return
		case <-a.GetClock().After(30 * time.Second):
		}
	}
}

func (a *Server) cleanupRevokedVAEAppSessions(ctx context.Context) error {
	locks, err := a.Services.GetLocks(ctx, true)
	if err != nil {
		return trace.Wrap(err)
	}
	revoked := make(map[string]struct{})
	var errs []error
	for _, lock := range locks {
		id := lock.Target().AccessRequest
		if id == "" || lock.GetName() != "vae-app-access-"+id {
			continue
		}
		revoked[id] = struct{}{}
		// Recover a crash between persisting the lock and persisting denial.
		requests, err := a.Services.GetAccessRequests(ctx, types.AccessRequestFilter{ID: id})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(requests) == 1 && requests[0].GetState().IsApproved() &&
			teleport.IsVAEAppAccessRequest(requests[0].GetRoles(), requests[0].GetSystemAnnotations()) {
			if _, err := a.Services.SetAccessRequestState(ctx, types.AccessRequestUpdate{RequestID: id, State: types.RequestState_DENIED}); err != nil {
				errs = append(errs, err)
			}
		}
	}
	errs = append(errs, services.DeleteAppSessionsForAccessRequests(ctx, a.Services, "", revoked))
	return trace.NewAggregate(errs...)
}
