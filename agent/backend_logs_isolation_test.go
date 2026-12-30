package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestBackendLogsToolSchemaDoesNotOfferTraderNameLookup(t *testing.T) {
	found := false
	for _, tool := range agentTools() {
		if tool.Function.Name != "get_backend_logs" {
			continue
		}
		found = true
		props, ok := tool.Function.Parameters["properties"].(map[string]any)
		require.True(t, ok)
		assert.Contains(t, props, "trader_id")
		assert.NotContains(t, props, "trader_name", "get_backend_logs must not advertise name-based log lookup")
	}
	require.True(t, found, "get_backend_logs tool must be registered")
}

func TestToolGetBackendLogsStructuredOwnershipAndSanitizedSummaries(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-gate", UserID: "user-a", Name: "Gate",
		AIModelID: "model-a1", ExchangeID: "ex-a1", StrategyID: "strat-a1",
		InitialBalance: 500, ScanIntervalMinutes: 5,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-b-gate", UserID: "user-b", Name: "Gate",
		AIModelID: "model-b1", ExchangeID: "ex-b1", StrategyID: "strat-b1",
		InitialBalance: 500, ScanIntervalMinutes: 5,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-b-gate-sub", UserID: "user-b", Name: "Gatekeeper",
		AIModelID: "model-b1", ExchangeID: "ex-b1", StrategyID: "strat-b1",
		InitialBalance: 500, ScanIntervalMinutes: 5,
	}))

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	logPath := filepath.Join(dataDir, "nofx_20261224.log")
	writeLogs := func(lines []string) {
		t.Helper()
		require.NoError(t, os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	}

	baseLines := []string{
		"01-02 10:00:01 [ERRO] trader/a.go:10 [user_id=user-a trader_id=trader-a-gate] order placement failed: margin check",
		`01-02 10:00:02 [ERRO] [trader_id=trader-a-gate trader_name=Gate] AI API call failed: API returned error (status 400): {"error":{"type":"invalid_request_error","param":"max_tokens","message":"max_tokens invalid http://10.66.6.6:8080/v1 sk-proj-abcdef1234567890ABCDEF"}}`,
		`01-02 10:00:03 [ERRO] [trader_id=trader-a-gate] response body: {"id":"chatcmpl-secret","choices":[{"message":{"content":"RAW_MODEL_REPLY_TEXT sk-ant-api03-1234567890abcdef"}}]} desired_state=stopped runtime_status=restricted`,
		"01-02 10:00:04 [ERRO] [trader_id=trader-b-gate trader_name=Gate] USER_B_GATE_SECRET cross-user order failed",
		"01-02 10:00:05 [ERRO] [trader_id=trader-b-gate-sub trader_name=Gatekeeper] USER_B_GATEKEEPER_SECRET failed",
		"01-02 10:00:06 [ERRO] [trader_id=trader-b-gate] Gate failed for user-b SECRET_CROSS_USER_BODY",
		"01-02 10:00:07 [ERRO] trader [Gate] untagged error without structured tags UNTAGGED_SECRET",
		"01-02 10:00:08 [ERRO] [user_id=user-b trader_id=trader-a-gate] CONFLICTED_USER_TAG_SECRET failed",
		"01-02 10:00:09 [ERRO] [trader_id=trader-a-gate-extended] PREFIX_COLLISION_SECRET failed",
	}
	for i := 0; i < 40; i++ {
		baseLines = append(baseLines, fmt.Sprintf("01-02 10:01:%02d [ERRO] [trader_id=trader-b-gate] OTHER_TRADER_TAIL_NOISE_%d", i%60, i))
	}
	writeLogs(baseLines)

	a := New(nil, st, DefaultConfig(), slog.Default())
	globalForbidden := []string{
		"log_file", tmpDir, "data/nofx_",
		"USER_B_GATE_SECRET", "USER_B_GATEKEEPER_SECRET", "SECRET_CROSS_USER_BODY",
		"UNTAGGED_SECRET", "CONFLICTED_USER_TAG_SECRET", "PREFIX_COLLISION_SECRET",
		"OTHER_TRADER_TAIL_NOISE",
		"max_tokens invalid", "http://10.66", "sk-proj-",
		"RAW_MODEL_REPLY_TEXT", "chatcmpl-secret", "sk-ant-",
		"desired_state", "runtime_status", "restricted",
	}

	t.Run("positive owned path returns sanitized summaries only for verified user+trader", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-pos", "get_backend_logs", `{"trader_id":"trader-a-gate","limit":30}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		var resp struct {
			LogFile           any      `json:"log_file"`
			OwnershipVerified *bool    `json:"ownership_verified"`
			Unverifiable      *bool    `json:"unverifiable"`
			TraderID          string   `json:"trader_id"`
			Entries           []string `json:"entries"`
			Count             int      `json:"count"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), raw)
		assert.Nil(t, resp.LogFile, "log_file must be absent from tool output")
		require.NotNil(t, resp.OwnershipVerified)
		assert.True(t, *resp.OwnershipVerified)
		require.NotNil(t, resp.Unverifiable)
		assert.False(t, *resp.Unverifiable)
		assert.Equal(t, "trader-a-gate", resp.TraderID)
		require.Equal(t, 3, resp.Count, "exactly 3 owned tagged lines must match; got entries=%v", resp.Entries)
		assert.Len(t, resp.Entries, 3)
		assert.Contains(t, strings.Join(resp.Entries, "\n"), "order placement failed: margin check")
		assert.Contains(t, strings.Join(resp.Entries, "\n"), "MODEL_REQUEST_REJECTED")
		for _, bad := range globalForbidden {
			assert.NotContains(t, raw, bad)
		}
	})

	t.Run("cross-user trader_id returns unverifiable without foreign identifiers or lines", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-x", "get_backend_logs", `{"trader_id":"trader-b-gate"}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		assert.Equal(t, true, resp["unverifiable"], "cross-user ownership cannot be verified: %s", raw)
		assert.NotEmpty(t, resp["error"])
		for _, bad := range append(append([]string{}, globalForbidden...), "trader-b-gate") {
			assert.NotContains(t, raw, bad)
		}
	})

	t.Run("trader_name argument is never used to fetch or guess logs", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-name", "get_backend_logs", `{"trader_name":"Gate"}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		assert.Equal(t, true, resp["unverifiable"])
		assert.NotEmpty(t, resp["error"])
		for _, bad := range globalForbidden {
			assert.NotContains(t, raw, bad)
		}
		assert.NotContains(t, raw, "order placement failed: margin check")
	})

	t.Run("missing user_id or focus with multiple traders reports unverifiable", func(t *testing.T) {
		rawNoFocus := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-nofocus", "get_backend_logs", `{}`))
		var r1 map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawNoFocus), &r1))
		assert.Equal(t, true, r1["unverifiable"])
		assert.NotEmpty(t, r1["error"])

		rawNoUser := a.handleToolCall(context.Background(), "", 1, "zh", toolCall("log-nouser", "get_backend_logs", `{"trader_id":"trader-a-gate"}`))
		var r2 map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawNoUser), &r2))
		assert.Equal(t, true, r2["unverifiable"])
		for _, bad := range globalForbidden {
			assert.NotContains(t, rawNoUser, bad)
		}
		assert.NotContains(t, rawNoFocus, "margin check")
	})

	t.Run("verified trader with only untagged or partial-id log lines reports unverifiable with zero entries", func(t *testing.T) {
		writeLogs([]string{
			"01-02 10:00:07 [ERRO] trader [Gate] UNTAGGED_ONLY_LOG failed",
			"01-02 10:00:09 [ERRO] [trader_id=trader-a-gate-extended] PREFIX_ONLY_LOG failed",
			"01-02 10:00:10 [ERRO] trader_name=Gate ONLY_NAME_TAG_SECRET failed",
		})
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-unver", "get_backend_logs", `{"trader_id":"trader-a-gate"}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		var resp struct {
			Unverifiable *bool    `json:"unverifiable"`
			Count        int      `json:"count"`
			Entries      []string `json:"entries"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), raw)
		require.NotNil(t, resp.Unverifiable)
		assert.True(t, *resp.Unverifiable, "must explicitly report unverifiable when ownership tags absent: %s", raw)
		assert.Equal(t, 0, resp.Count)
		assert.Empty(t, resp.Entries)
		for _, bad := range []string{"UNTAGGED_ONLY_LOG", "PREFIX_ONLY_LOG", "ONLY_NAME_TAG_SECRET", "log_file"} {
			assert.NotContains(t, raw, bad)
		}
		writeLogs(baseLines)
	})

	t.Run("workspace focus trader_id works when owned and fails closed when foreign", func(t *testing.T) {
		ownedCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{ViewMode: "trader", TraderID: "trader-a-gate"})
		rawOwned := a.handleToolCall(ownedCtx, "user-a", 1, "zh", toolCall("log-f1", "get_backend_logs", `{}`))
		var okResp struct {
			TraderID string   `json:"trader_id"`
			Count    int      `json:"count"`
			Entries  []string `json:"entries"`
		}
		require.NoError(t, json.Unmarshal([]byte(rawOwned), &okResp))
		assert.Equal(t, "trader-a-gate", okResp.TraderID)
		assert.Equal(t, 3, okResp.Count)
		for _, bad := range globalForbidden {
			assert.NotContains(t, rawOwned, bad)
		}

		foreignCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{ViewMode: "trader", TraderID: "trader-b-gate"})
		rawForeign := a.handleToolCall(foreignCtx, "user-a", 1, "zh", toolCall("log-f2", "get_backend_logs", `{}`))
		var fResp map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawForeign), &fResp))
		assert.Equal(t, true, fResp["unverifiable"])
		assert.NotContains(t, rawForeign, "trader-b-gate")
		for _, bad := range globalForbidden {
			assert.NotContains(t, rawForeign, bad)
		}
	})
}
