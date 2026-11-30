package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
)

func TestRentARootRevocationExpiryCoversLatestCertificate(t *testing.T) {
	created := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	request, err := types.NewAccessRequest("request-id", "requester", teleport.RentARootAccessRequestRole)
	require.NoError(t, err)
	request.SetCreationTime(created)
	request.SetAccessExpiry(created.Add(teleport.RentARootPendingDuration))

	require.Equal(t,
		created.Add(teleport.RentARootPendingDuration+teleport.RentARootAccessDuration),
		rentARootRevocationExpiry(request),
	)
}
