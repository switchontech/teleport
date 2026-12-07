package services

import (
	"context"

	"github.com/gravitational/trace"

	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/tlsca"
)

// DeleteAppSessionsForAccessRequests removes only sessions tied to the given
// grants. A replacement grant for the same user must survive cleanup and retries.
func DeleteAppSessionsForAccessRequests(ctx context.Context, client interface {
	ListAppSessions(context.Context, int, string, string) ([]types.WebSession, string, error)
	DeleteAppSession(context.Context, types.DeleteAppSessionRequest) error
}, user string, requestIDs map[string]struct{}) error {
	if len(requestIDs) == 0 {
		return nil
	}
	var errs []error
	for token := ""; ; {
		sessions, next, err := client.ListAppSessions(ctx, 100, token, user)
		if err != nil {
			return trace.NewAggregate(append(errs, err)...)
		}
		for _, session := range sessions {
			cert, err := tlsca.ParseCertificatePEM(session.GetTLSCert())
			if err != nil {
				errs = append(errs, trace.Wrap(err, "parsing application session certificate"))
				continue
			}
			identity, err := tlsca.FromSubject(cert.Subject, cert.NotAfter)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			for _, id := range identity.ActiveRequests {
				if _, ok := requestIDs[id]; !ok {
					continue
				}
				if err := client.DeleteAppSession(ctx, types.DeleteAppSessionRequest{SessionID: session.GetName()}); err != nil && !trace.IsNotFound(err) {
					errs = append(errs, err)
				}
				break
			}
		}
		if next == "" {
			return trace.NewAggregate(errs...)
		}
		token = next
	}
}
