package harness

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCredentialDetectorCatchesPlainAndSplitFragments(t *testing.T) {
	cases := []struct {
		name  string
		input string
		kind  CredentialKind
	}{
		{"plain api key", "api_key=abcd efgh", CredentialKindAPIKey},
		{"json api key", `{"api_key":"abcd efgh"}`, CredentialKindAPIKey},
		{"plain secret", "secret: my-secret-value", CredentialKindSecret},
		{"plain passphrase", "passphrase: correct horse battery", CredentialKindPassphrase},
		{"split label and value", "api\nkey:\nabcd\nefgh", CredentialKindAPIKey},
		{"split secret fragments", "secret = part1 part2", CredentialKindSecret},
		{"bare model key", "use sk-abcdefghijklmnopqrstuvwx now", CredentialKindAPIKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scan := ScanCredentials(tc.input)
			require.True(t, scan.Detected)
			assert.Contains(t, scan.Kinds, tc.kind)
			assert.NotContains(t, scan.Redacted, "abcd efgh")
			assert.NotContains(t, scan.Redacted, "my-secret-value")
			assert.NotContains(t, scan.Redacted, "correct horse battery")
			assert.NotContains(t, scan.Redacted, "part1 part2")
			assert.NotContains(t, scan.Redacted, "sk-abcdefghijklmnopqrstuvwx")
		})
	}

	for _, safe := range []string{"the secret is out", "BTCUSDT", "api key", "secret: short"} {
		scan := ScanCredentials(safe)
		assert.False(t, scan.Detected, "normal text %q must not be flagged", safe)
		assert.Equal(t, safe, scan.Redacted)
	}
}

func TestAcceptRejectsCredentialBearingInputWithoutPersistingIt(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	defer st.Close()
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)

	req := acceptRequest("task-1", "digest-a")
	req.Input = json.RawMessage(`{"prompt":"api_key=abcd efgh"}`)
	_, err = svc.Accept(context.Background(), req)
	var detected *CredentialDetectedError
	require.ErrorAs(t, err, &detected)
	assert.Contains(t, detected.Kinds, CredentialKindAPIKey)

	_, err = st.GetTask(context.Background(), "task-1")
	require.ErrorIs(t, err, ErrTaskNotFound)
	events, err := svc.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	assert.Empty(t, events)
	assertNoCredentialOnDisk(t, path, "abcd efgh")
	assertNoCredentialOnDisk(t, path, "abcdefgh")
}
