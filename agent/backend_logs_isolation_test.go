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

func TestToolGetBackendLogsStripsUpstreamBodiesAndPreservesLocalReasons(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	type logCase struct {
		name    string
		line    string
		forbid  []string
		present []string
	}
	cases := []logCase{
		{
			name:    "code key before error json in gateway error",
			line:    `01-02 10:00:01 [ERRO] [trader_id=trader-a1] gateway error: {"code":400,"error":{"message":"SENT_F01_FIRST_KEY"}} failed after model call`,
			forbid:  []string{"SENT_F01_FIRST_KEY"},
			present: []string{"gateway error", "failed after model call"},
		},
		{
			name:    "space after opening brace json",
			line:    `01-02 10:00:02 [ERRO] [trader_id=trader-a1] spaced upstream: { "error": {"message":"SENT_F01_SPACE_BRACE"}} trailing local context`,
			forbid:  []string{"SENT_F01_SPACE_BRACE"},
			present: []string{"trailing local context"},
		},
		{
			name:    "legacy Anthropic API error type em-dash message",
			line:    `01-02 10:00:03 [ERRO] [trader_id=trader-a1] AI decision failed: Anthropic API error: invalid_request_error — SENT_F01_OLD_CLAUDE`,
			forbid:  []string{"SENT_F01_OLD_CLAUDE"},
			present: []string{"AI decision failed:", "Anthropic API error"},
		},
		{
			name:    "legacy Responses API error raw message",
			line:    `01-02 10:00:04 [ERRO] [trader_id=trader-a1] model call failed: Responses API error: SENT_F01_OLD_RESPONSES`,
			forbid:  []string{"SENT_F01_OLD_RESPONSES"},
			present: []string{"model call failed:", "Responses API error"},
		},
		{
			name:    "outermost nested json removes inner error residue",
			line:    `01-02 10:00:05 [ERRO] [trader_id=trader-a1] upstream rejected: {"code":400,"error":{"message":"SENT_F01_OUTER","nested":{"deep":"SENT_F01_INNER"}}} local budget note`,
			forbid:  []string{"SENT_F01_OUTER", "SENT_F01_INNER"},
			present: []string{"local budget note"},
		},
		{
			name:    "spaces around keys and colons with suffix text",
			line:    `01-02 10:00:06 [ERRO] [trader_id=trader-a1] provider failed: {  "message" : "SENT_F01_SPACED_KEYS" , "type" : "invalid_request_error" }  suffix business context`,
			forbid:  []string{"SENT_F01_SPACED_KEYS"},
			present: []string{"provider failed:", "suffix business context"},
		},
		{
			name:    "status prefix before spaced json still maps safe code",
			line:    `01-02 10:00:07 [ERRO] [trader_id=trader-a1] AI API call failed: API returned error (status 400): { "code" : 400, "error" : { "param" : "max_tokens", "message" : "SENT_F01_STATUS_JSON" } } cycle-9 context`,
			forbid:  []string{"SENT_F01_STATUS_JSON"},
			present: []string{"MODEL_REQUEST_REJECTED", "cycle-9 context"},
		},
		{
			name:    "OpenAI protocol API error textual message",
			line:    `01-02 10:00:08 [ERRO] [trader_id=trader-a1] call failed: OpenAI Chat Completions API error: unsupported_value — SENT_F01_OPENAI_TEXT`,
			forbid:  []string{"SENT_F01_OPENAI_TEXT"},
			present: []string{"call failed:"},
		},
		{
			name:    "gateway error non-json raw message",
			line:    `01-02 10:00:09 [ERRO] [trader_id=trader-a1] upstream call failed: gateway error: Bad Gateway from proxy SENT_F01_GATEWAY_TEXT`,
			forbid:  []string{"SENT_F01_GATEWAY_TEXT"},
			present: []string{"upstream call failed:", "gateway error"},
		},
		{
			name:    "legacy Anthropic stream error type colon message",
			line:    `01-02 10:00:10 [ERRO] [trader_id=trader-a1] stream failed: Anthropic stream error: invalid_request_error: SENT_F01_ANTH_STREAM`,
			forbid:  []string{"SENT_F01_ANTH_STREAM"},
			present: []string{"Anthropic stream error"},
		},
		{
			name:    "legacy Responses API request failed",
			line:    `01-02 10:00:11 [ERRO] [trader_id=trader-a1] request failed: Responses API request failed: SENT_F01_RESP_REQ_FAIL`,
			forbid:  []string{"SENT_F01_RESP_REQ_FAIL"},
			present: []string{"Responses API request failed"},
		},
		{
			name:    "legacy Responses API stream error",
			line:    `01-02 10:00:12 [ERRO] [trader_id=trader-a1] stream failed: Responses API stream error: server_error: SENT_F01_RESP_STREAM`,
			forbid:  []string{"SENT_F01_RESP_STREAM"},
			present: []string{"Responses API stream error"},
		},
		{
			name:    "API error status non-returned format",
			line:    `01-02 10:00:13 [ERRO] [trader_id=trader-a1] call failed: API error (status 429): {"error":{"message":"SENT_F01_API_ERR_STATUS"}}`,
			forbid:  []string{"SENT_F01_API_ERR_STATUS"},
			present: []string{"MODEL_RATE_LIMITED"},
		},
		{
			name:    "legacy failed to parse Anthropic response raw html body tail",
			line:    `01-02 10:00:14 [ERRO] [trader_id=trader-a1] parse failed: failed to parse Anthropic response: invalid character '<' — body: <html>SENT_F01_PARSE_BODY_HTML</html>`,
			forbid:  []string{"SENT_F01_PARSE_BODY_HTML"},
			present: []string{"parse failed:"},
		},
	}

	lines := make([]string, 0, len(cases))
	for _, tc := range cases {
		lines = append(lines, tc.line)
	}
	positiveLines := []string{
		`01-02 10:01:01 [ERRO] [trader_id=trader-a1] order placement failed: insufficient margin balance for BTCUSDT`,
		`01-02 10:01:02 [ERRO] [trader_id=trader-a1] trader start aborted: user stop requested by owner`,
		`01-02 10:01:03 [ERRO] [trader_id=trader-a1] exchange rejected: Bybit API error: insufficient margin balance (code 110007)`,
	}
	lines = append(lines, positiveLines...)
	logPath := filepath.Join(dataDir, "nofx_20261230.log")
	require.NoError(t, os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600))

	a := New(nil, st, DefaultConfig(), slog.Default())
	raw := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("log-f01-residual", "get_backend_logs", `{"trader_id":"trader-a1","limit":50}`))
	require.True(t, json.Valid([]byte(raw)), raw)
	var resp struct {
		OwnershipVerified *bool    `json:"ownership_verified"`
		Unverifiable      *bool    `json:"unverifiable"`
		Entries           []string `json:"entries"`
		Count             int      `json:"count"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &resp), raw)
	require.NotNil(t, resp.OwnershipVerified)
	require.NotNil(t, resp.Unverifiable)
	assert.True(t, *resp.OwnershipVerified, raw)
	assert.False(t, *resp.Unverifiable, raw)
	require.Equal(t, len(lines), resp.Count, raw)

	entriesText := strings.Join(resp.Entries, "\n")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, bad := range tc.forbid {
				assert.NotContains(t, entriesText, bad, "upstream raw body leaked into entries for %s", tc.name)
				assert.NotContains(t, raw, bad, "upstream raw body leaked into tool JSON for %s", tc.name)
			}
			for _, want := range tc.present {
				assert.Contains(t, entriesText, want, "safe label or local context lost for %s", tc.name)
			}
		})
	}
	for _, want := range []string{
		"order placement failed: insufficient margin balance for BTCUSDT",
		"trader start aborted: user stop requested by owner",
		"Bybit API error: insufficient margin balance (code 110007)",
	} {
		assert.Contains(t, entriesText, want, "ordinary non-upstream business failure text must be preserved")
	}
}

func TestToolGetBackendLogsTargetResolutionOrder(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	createTrader := func(id, userID, name string) {
		t.Helper()
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: id, UserID: userID, Name: name,
			AIModelID: "model-a1", ExchangeID: "ex-a1", StrategyID: "strat-a1",
			InitialBalance: 500, ScanIntervalMinutes: 5,
		}))
	}
	// seedWorkspaceUsersAndResources creates trader-a1 (user-a) and trader-b1 (user-b).
	createTrader("trader-a2", "user-a", "Second Alpha Bot")
	createTrader("trader-solo", "user-solo", "Solo Trader")

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	logLines := []string{
		"2026-12-30 10:00:01 [ERRO] [user_id=user-a trader_id=trader-a1] ALPHA1_OWNED_ERROR gate request failed",
		"2026-12-30 10:00:02 [ERRO] [user_id=user-a trader_id=trader-a2] ALPHA2_OWNED_ERROR second trader failed",
		"2026-12-30 10:00:03 [ERRO] [user_id=user-solo trader_id=trader-solo] SOLO_OWNED_ERROR solo request failed",
		"2026-12-30 10:00:04 [ERRO] [user_id=user-b trader_id=trader-b1] USER_B_FOREIGN_ERROR secret cross-user error",
	}
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "nofx_20261230.log"), []byte(strings.Join(logLines, "\n")+"\n"), 0o600))

	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	a := New(nil, st, DefaultConfig(), slog.Default())
	type logResp struct {
		TraderID          string   `json:"trader_id"`
		Error             string   `json:"error"`
		OwnershipVerified *bool    `json:"ownership_verified"`
		Unverifiable      *bool    `json:"unverifiable"`
		Entries           []string `json:"entries"`
		Count             int      `json:"count"`
	}
	call := func(ctx context.Context, uid, args string) (string, logResp) {
		t.Helper()
		raw := a.handleToolCall(ctx, uid, 1, "zh", toolCall("log-order", "get_backend_logs", args))
		require.True(t, json.Valid([]byte(raw)), raw)
		var resp logResp
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), raw)
		return raw, resp
	}
	assertRefused := func(t *testing.T, raw string, resp logResp, forbidden ...string) {
		t.Helper()
		require.NotNil(t, resp.Unverifiable, raw)
		assert.True(t, *resp.Unverifiable, raw)
		assert.NotEmpty(t, resp.Error, raw)
		assert.Equal(t, 0, resp.Count, raw)
		assert.Empty(t, resp.Entries, raw)
		assert.NotContains(t, raw, "log_file")
		for _, bad := range append([]string{
			"ALPHA1_OWNED_ERROR", "ALPHA2_OWNED_ERROR", "SOLO_OWNED_ERROR", "USER_B_FOREIGN_ERROR",
		}, forbidden...) {
			assert.NotContains(t, raw, bad, "refusal must not leak other targets or echo untrusted input: %s", raw)
		}
	}
	assertOwned := func(t *testing.T, raw string, resp logResp, wantTraderID, wantSummary string, forbidden ...string) {
		t.Helper()
		require.NotNil(t, resp.Unverifiable, raw)
		assert.False(t, *resp.Unverifiable, raw)
		require.NotNil(t, resp.OwnershipVerified, raw)
		assert.True(t, *resp.OwnershipVerified, raw)
		assert.Equal(t, wantTraderID, resp.TraderID, raw)
		assert.Contains(t, strings.Join(resp.Entries, "\n"), wantSummary, raw)
		assert.NotContains(t, raw, "log_file")
		for _, bad := range forbidden {
			assert.NotContains(t, raw, bad)
		}
	}

	t.Run("single owned trader auto-falls back on empty args and no focus", func(t *testing.T) {
		raw, resp := call(context.Background(), "user-solo", `{}`)
		assertOwned(t, raw, resp, "trader-solo", "SOLO_OWNED_ERROR solo request failed",
			"ALPHA1_OWNED_ERROR", "ALPHA2_OWNED_ERROR", "USER_B_FOREIGN_ERROR")
	})

	t.Run("trader_name only never matches by name or falls back", func(t *testing.T) {
		t.Run("another user trader name returns unverifiable without echo", func(t *testing.T) {
			raw, resp := call(context.Background(), "user-solo", `{"trader_name":"User B Secret Trader"}`)
			assertRefused(t, raw, resp, "User B Secret Trader", "trader-b1", "trader-solo")
		})
		t.Run("own trader name on single-trader user without focus returns unverifiable", func(t *testing.T) {
			raw, resp := call(context.Background(), "user-solo", `{"trader_name":"Solo Trader"}`)
			assertRefused(t, raw, resp, "Solo Trader", "trader-solo")
		})
		t.Run("non-matching trader name never falls back to verified workspace focus", func(t *testing.T) {
			focusCtx := ensureSanitizedWorkspaceContext(
				WithWorkspaceContext(context.Background(), &WorkspaceContext{ViewMode: "trader", TraderID: "trader-a1"}),
				st, "user-a",
			)
			raw, resp := call(focusCtx, "user-a", `{"trader_name":"No Such Trader Name"}`)
			assertRefused(t, raw, resp, "No Such Trader Name")
		})
		t.Run("substring of own trader name does not match", func(t *testing.T) {
			raw, resp := call(context.Background(), "user-solo", `{"trader_name":"Solo"}`)
			assertRefused(t, raw, resp, "Solo")
		})
	})

	t.Run("explicit trader_id takes precedence over mismatched trader_name", func(t *testing.T) {
		raw, resp := call(context.Background(), "user-a", `{"trader_id":"trader-a1","trader_name":"Second Alpha Bot"}`)
		assertOwned(t, raw, resp, "trader-a1", "ALPHA1_OWNED_ERROR gate request failed",
			"ALPHA2_OWNED_ERROR", "Second Alpha Bot", "USER_B_FOREIGN_ERROR")
	})

	t.Run("foreign explicit trader_id never falls back to matching trader_name", func(t *testing.T) {
		raw, resp := call(context.Background(), "user-a", `{"trader_id":"trader-b1","trader_name":"Alpha Runner"}`)
		assertRefused(t, raw, resp, "trader-b1", "trader-a1")
	})

	t.Run("foreign or unknown context trader_id fails closed without single-trader fallback", func(t *testing.T) {
		t.Run("foreign context trader_id on single-trader user", func(t *testing.T) {
			foreignCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{ViewMode: "trader", TraderID: "trader-b1"})
			raw, resp := call(foreignCtx, "user-solo", `{}`)
			assertRefused(t, raw, resp, "trader-b1", "trader-solo")
		})
		t.Run("nonexistent context trader_id on single-trader user", func(t *testing.T) {
			missingCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{ViewMode: "trader", TraderID: "trader-does-not-exist"})
			raw, resp := call(missingCtx, "user-solo", `{}`)
			assertRefused(t, raw, resp, "trader-does-not-exist", "trader-solo")
		})
	})

	t.Run("multi-trader user without focus or explicit id reports multiple traders exist", func(t *testing.T) {
		raw, resp := call(context.Background(), "user-a", `{}`)
		assertRefused(t, raw, resp)
		assert.Contains(t, raw, "multiple traders exist")
		assert.Contains(t, resp.Error, "multiple traders exist")
	})

	t.Run("user with zero traders reports unverifiable with zero entries", func(t *testing.T) {
		raw, resp := call(context.Background(), "user-without-traders", `{}`)
		assertRefused(t, raw, resp)
	})

	t.Run("whitespace caller user id refuses without querying logs", func(t *testing.T) {
		raw, resp := call(context.Background(), "   ", `{"trader_id":"trader-solo"}`)
		assertRefused(t, raw, resp, "trader-solo")
	})
}
