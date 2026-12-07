package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/gravitational/trace"
	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/backend/memory"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/services/local"
	"github.com/gravitational/teleport/lib/tlsca"
)

type failingVAEAppSessionDeletion struct{ services.IdentityInternal }

func (f failingVAEAppSessionDeletion) DeleteAppSession(context.Context, types.DeleteAppSessionRequest) error {
	return trace.ConnectionProblem(nil, "injected storage failure")
}

func TestVAEAppRevocationCleanupRecoversAfterRestart(t *testing.T) {
	ctx := t.Context()
	bk, err := memory.New(memory.Config{Context: ctx})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, bk.Close()) })
	identity, err := local.NewIdentityService(bk)
	require.NoError(t, err)
	access := local.NewAccessService(bk)
	dynamic := local.NewDynamicAccessService(bk)
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	request, err := services.NewAccessRequestWithResources("vae", []string{teleport.VAEAppAccessRequestRole}, []types.ResourceAccessID{{Id: types.ResourceID{ClusterName: "cluster", Kind: types.KindApp, Name: "desktop"}}})
	require.NoError(t, err)
	request.SetCreationTime(now)
	request.SetExpiry(expires)
	request.SetAccessExpiry(expires)
	request.SetRequestReason("maintenance")
	request.SetSystemAnnotations(map[string][]string{teleport.VAEAccessWorkflowAnnotationKey: {teleport.VAEAccessWorkflowAnnotationValue}, teleport.VAEAccessTTLAnnotationKey: {"60"}})
	require.NoError(t, request.SetState(types.RequestState_APPROVED))
	resource := request.GetAllRequestedResourceIDs()[0].GetResourceID()
	record := types.VAEAccessHistoryRecord{
		RequestID:       request.GetName(),
		ClusterName:     resource.ClusterName,
		Username:        request.GetUser(),
		ApplicationName: resource.Name,
		GrantedBy:       "pm",
		Reason:          request.GetRequestReason(),
		GrantedAt:       request.GetCreationTime(),
		ExpiresAt:       request.GetAccessExpiry(),
	}
	_, err = dynamic.CreateVAEAccessGrantWithHistory(ctx, request, record)
	require.NoError(t, err)
	// Simulate a crash after the durable lock/history commit and before denial.
	require.NoError(t, dynamic.RevokeVAEAccessGrantWithHistory(ctx, request.GetName(), "pm-revoker"))
	history, err := dynamic.ListVAEAccessHistory(ctx, types.VAEAccessHistoryQuery{ClusterName: "cluster"})
	require.NoError(t, err)
	require.Len(t, history.Items, 1)
	revokedAt := *history.Items[0].RevokedAt
	require.Equal(t, "pm-revoker", history.Items[0].RevokedBy)

	certificate := func(requestID string) []byte {
		id := tlsca.Identity{Username: "vae", Groups: []string{teleport.VAEAppAccessRequestRole}, ActiveRequests: []string{requestID}}
		subject, err := id.Subject()
		require.NoError(t, err)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: subject, NotBefore: now, NotAfter: expires}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		require.NoError(t, err)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	addSession := func(name string, cert []byte) {
		session, err := types.NewWebSession(name, types.KindAppSession, types.WebSessionSpecV2{User: "vae", TLSCert: cert, Expires: expires})
		require.NoError(t, err)
		require.NoError(t, identity.UpsertAppSession(ctx, session))
	}
	oldCertificate := certificate(request.GetName())
	for i := range 101 {
		addSession(fmt.Sprintf("old-%03d", i), oldCertificate)
	}
	addSession("replacement", certificate("new-grant"))
	addSession("root-session", certificate("root-request"))

	first := &Server{Services: &Services{AccessInternal: access, DynamicAccessExt: dynamic, IdentityInternal: failingVAEAppSessionDeletion{identity}}}
	require.Error(t, first.cleanupRevokedVAEAppSessions(ctx))
	requests, err := dynamic.GetAccessRequests(ctx, types.AccessRequestFilter{ID: request.GetName()})
	require.NoError(t, err)
	require.True(t, requests[0].GetState().IsDenied(), "recover denial if the process stopped after creating the lock")
	_, err = access.GetLock(ctx, "vae-app-access-"+request.GetName())
	require.NoError(t, err, "cleanup failure must retain the lock")
	_, err = identity.GetAppSession(ctx, types.GetAppSessionRequest{SessionID: "old-000"})
	require.NoError(t, err)

	// A fresh Auth object only needs persisted backend state to resume cleanup.
	restartedIdentity, err := local.NewIdentityService(bk)
	require.NoError(t, err)
	restarted := &Server{Services: &Services{AccessInternal: local.NewAccessService(bk), DynamicAccessExt: local.NewDynamicAccessService(bk), IdentityInternal: restartedIdentity}}
	require.NoError(t, restarted.cleanupRevokedVAEAppSessions(ctx))
	require.NoError(t, restarted.cleanupRevokedVAEAppSessions(ctx), "repeated cleanup must be safe")
	sessions, next, err := identity.ListAppSessions(ctx, 100, "", "")
	require.NoError(t, err)
	require.Empty(t, next)
	require.Len(t, sessions, 2, "only the revoked grant's sessions should be deleted, across all pages")
	for _, name := range []string{"replacement", "root-session"} {
		_, err := identity.GetAppSession(ctx, types.GetAppSessionRequest{SessionID: name})
		require.NoError(t, err)
	}
	history, err = local.NewDynamicAccessService(bk).ListVAEAccessHistory(ctx, types.VAEAccessHistoryQuery{ClusterName: "cluster"})
	require.NoError(t, err)
	require.Len(t, history.Items, 1)
	require.Equal(t, revokedAt, *history.Items[0].RevokedAt)
	require.Equal(t, "pm-revoker", history.Items[0].RevokedBy)
	_, err = access.GetLock(ctx, "vae-app-access-"+request.GetName())
	require.NoError(t, err, "successful cleanup must retain the lock")
}
