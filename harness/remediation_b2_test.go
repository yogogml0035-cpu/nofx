package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanCredentialsCoversPromotedTelegramDetections(t *testing.T) {
	bareHex := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	cases := []struct {
		name  string
		input string
		kind  CredentialKind
		leak  string
	}{
		{"sk-proj hyphenated key", "token sk-proj-abc123def456ghi789_xyz99", CredentialKindAPIKey, "sk-proj-abc123def456ghi789_xyz99"},
		{"sk-ant hyphenated key", "key sk-ant-api03-abc123def456ghi789-xyz", CredentialKindAPIKey, "sk-ant-api03-abc123def456ghi789-xyz"},
		{"secret_key label", "secret_key: supersecretvalue123456", CredentialKindSecret, "supersecretvalue123456"},
		{"access_key label", "access_key=myaccesskeyvalue1234", CredentialKindAPIKey, "myaccesskeyvalue1234"},
		{"api_secret_key label", "api_secret_key=myapisecretvalue1234", CredentialKindSecret, "myapisecretvalue1234"},
		{"bare 64-hex secret", "paste " + bareHex + " here", CredentialKindSecret, bareHex},
		{"json escaped secret", `{"note":"secret_key:\u0020supersecretvalue123456"}`, CredentialKindSecret, "supersecretvalue123456"},
		{"json escaped multiline api key", `{"text":"api\nkey:\nabcd\nefgh"}`, CredentialKindAPIKey, "abcd"},
		{"json nested tool args with bare hex", `{"arguments":"{\"val\":\"` + bareHex + `\"}"}`, CredentialKindSecret, bareHex},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scan := ScanCredentials(tc.input)
			require.True(t, scan.Detected, "expected detection for %q", tc.input)
			assert.Contains(t, scan.Kinds, tc.kind)
			assert.NotContains(t, scan.Redacted, tc.leak)
		})
	}

	safe := []string{
		"tx 0x" + bareHex,
		"确认 prop_0123456789abcdef01234567",
		"api_something_very_long_identifier_name",
	}
	for _, input := range safe {
		scan := ScanCredentials(input)
		assert.False(t, scan.Detected, "benign input %q must not be flagged", input)
		assert.Equal(t, input, scan.Redacted)
	}

	// N4: user-facing ScanCredentials must NOT exempt JSON digest keys.
	for _, userDigestJSON := range []string{
		`{"digest":"` + bareHex + `"}`,
		`{"object_digest":"` + bareHex + `","message":"hello"}`,
		`{"parameter_digest":"` + bareHex + `","title":"confirm"}`,
		`{"model_revision":"` + bareHex + `","message":"hello"}`,
	} {
		scan := ScanCredentials(userDigestJSON)
		assert.True(t, scan.Detected, "user-facing ScanCredentials must flag %s", userDigestJSON)
		assert.NotContains(t, scan.Redacted, bareHex)
	}

	// N4: trusted backend tool results still pass structured ActionProposal digest fields,
	// while generic "digest" stays flagged even in tool results.
	toolRes := ToolResult{
		OK: true,
		Payload: json.RawMessage(`{"parameter_digest":"` + bareHex + `","object_digest":"` + bareHex + `","model_revision":"` + bareHex + `"}`),
	}
	assert.False(t, scanToolResult(toolRes).Detected, "scanToolResult must allow trusted digest metadata fields")
	assert.True(t, scanToolResult(ToolResult{
		OK:      true,
		Payload: json.RawMessage(`{"digest":"` + bareHex + `"}`),
	}).Detected, "scanToolResult must still reject generic digest field")

	// N4: credential-bearing JSON object keys must be redacted in Redacted output.
	keyScan := ScanCredentials(`{"sk-proj-abc123def456ghi789_xyz99":"val","api_key=abcd1234efgh5678":"x"}`)
	require.True(t, keyScan.Detected)
	assert.NotContains(t, keyScan.Redacted, "sk-proj-abc123def456ghi789_xyz99")
	assert.NotContains(t, keyScan.Redacted, "abcd1234efgh5678")
	assert.Contains(t, keyScan.Redacted, "[REDACTED:")
}

func TestModelClientOptionsPropagatesReasoningEffort(t *testing.T) {
	cred := Credential{
		Provider:        "openai",
		Model:           "gpt-5.4",
		BaseURL:         "https://api.openai.com/v1",
		APIKey:          "sk-test-1234",
		Protocol:        "openai_responses",
		ReasoningEffort: "high",
		ExpiresAt:       time.Now().Add(time.Minute),
	}
	caller, err := NewMCPModelCaller(cred)
	require.NoError(t, err)
	assert.Equal(t, "high", caller.Client.Cfg.ReasoningEffort)
}

func TestStoreEnforcesEventRetentionAgeAndBytes(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return base }

	_, _, err = st.AcceptTask(context.Background(), Task{
		ID: "ret-1", Attempt: 1, Digest: "d1", Role: RoleAssistant,
		Input: json.RawMessage(`{"messages":[{"role":"user","content":"hi"}]}`),
		Budget: RoleAssistantBudget(), Deadline: base.Add(10 * time.Minute), Status: TaskAccepted,
	})
	require.NoError(t, err)

	// 1) 24h retention sweeper removes expired events while preserving fresh ones.
	_, err = st.AppendEvent(context.Background(), Event{
		TaskID: "ret-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(`{"text":"old"}`),
	})
	require.NoError(t, err)
	st.now = func() time.Time { return base.Add(24*time.Hour + time.Minute) }
	_, err = st.AppendEvent(context.Background(), Event{
		TaskID: "ret-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(`{"text":"fresh"}`),
	})
	require.NoError(t, err)

	pruned, err := st.SweepEventRetention(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1), pruned)
	events, err := st.PendingEvents(context.Background(), "ret-1", 1, 0)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Contains(t, string(events[0].Payload), "fresh")

	// 2) 16 MiB per-task cap rejects non-terminal overflow once exceeded.
	chunk := `{"text":"` + strings.Repeat("a", 4<<20) + `"}`
	for i := 0; i < 3; i++ {
		_, err = st.AppendEvent(context.Background(), Event{
			TaskID: "ret-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(chunk),
		})
		require.NoError(t, err)
	}
	_, err = st.AppendEvent(context.Background(), Event{
		TaskID: "ret-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(chunk),
	})
	require.ErrorIs(t, err, ErrEventRetentionExceeded)

	// Terminal event still commits even at the byte cap.
	committed, err := st.CommitTerminalEvents(context.Background(), "ret-1", 1, TaskFailed, []Event{{
		TaskID: "ret-1", Attempt: 1, Type: EventTerminal,
		Payload: json.RawMessage(`{"state":"failed","reason":"event_retention_bytes"}`),
	}})
	require.NoError(t, err)
	assert.True(t, committed)
}

func TestStoreEventSeqRemainsMonotonicAfterPruneAckedEvents(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	_, _, err = st.AcceptTask(ctx, Task{
		ID: "seq-1", Attempt: 1, Digest: "d-seq", Role: RoleAssistant,
		Input: json.RawMessage(`{"messages":[{"role":"user","content":"hi"}]}`),
		Budget: RoleAssistantBudget(), Deadline: time.Now().Add(10 * time.Minute), Status: TaskAccepted,
	})
	require.NoError(t, err)

	first, err := st.AppendEvent(ctx, Event{TaskID: "seq-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(`{"text":"a"}`)})
	require.NoError(t, err)
	require.Equal(t, int64(1), first.Seq)
	_, err = st.AckEvents(ctx, "seq-1", 1, []int64{first.Seq})
	require.NoError(t, err)
	pruned, err := st.PruneAckedEvents(ctx, "seq-1", 1, first.Seq)
	require.NoError(t, err)
	require.Equal(t, int64(1), pruned)

	second, err := st.AppendEvent(ctx, Event{TaskID: "seq-1", Attempt: 1, Type: "delta", Payload: json.RawMessage(`{"text":"b"}`)})
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Seq, "seq must not reset to 1 after pruning all acked events")

	pending, err := st.PendingEvents(ctx, "seq-1", 1, first.Seq)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, int64(2), pending[0].Seq)
}

func TestSweepEventRetentionDoesNotDropUndeliveredBurst(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return base }

	_, _, err = st.AcceptTask(ctx, Task{
		ID: "ret-undelivered", Attempt: 1, Digest: "d-ret-u", Role: RoleAssistant,
		Input: json.RawMessage(`{"messages":[{"role":"user","content":"hi"}]}`),
		Budget: RoleAssistantBudget(), Deadline: base.Add(10 * time.Minute), Status: TaskAccepted,
	})
	require.NoError(t, err)

	// Force undelivered rows slightly over the 16 MiB cap to simulate a burst
	// arriving between sweeps.
	chunk := `{"text":"` + strings.Repeat("b", 4<<20) + `"}`
	for i := 0; i < 4; i++ {
		_, err = st.db.ExecContext(ctx, `
			INSERT INTO events (task_id, attempt, seq, type, payload, delivered, created_at)
			VALUES (?, 1, ?, 'delta', ?, 0, ?)`,
			"ret-undelivered", i+1, chunk, base.Format(time.RFC3339Nano))
		require.NoError(t, err)
	}

	_, err = st.SweepEventRetention(ctx)
	require.NoError(t, err)

	pending, err := st.PendingEvents(ctx, "ret-undelivered", 1, 0)
	require.NoError(t, err)
	assert.Len(t, pending, 4, "SweepEventRetention must not silently drop undelivered events")

	// Next append must fail with ErrEventRetentionExceeded instead of dropping undelivered data.
	_, err = st.AppendEvent(ctx, Event{
		TaskID: "ret-undelivered", Attempt: 1, Type: "delta", Payload: json.RawMessage(chunk),
	})
	require.ErrorIs(t, err, ErrEventRetentionExceeded)
}
