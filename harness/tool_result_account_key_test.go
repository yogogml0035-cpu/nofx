package harness

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanToolResultJSONAccountKeyDigest(t *testing.T) {
	const accountKey = "6033e1f3f62887e4eb16bc63bfb7f277196aab12e2a6741610bb7c60e8ebc3d0"

	nested := `{"account_coverage":{"account_key":"` + accountKey + `"},"traders":[{"name":"长线","account_key":"` + accountKey + `"}]}`
	assert.False(t, ScanToolResultJSON(nested).Detected, "account_key SHA-256 digest is an account identifier, not a credential")

	stillBlocked := map[string]string{
		"api_key_with_hex64":    `{"api_key":"` + accountKey + `"}`,
		"generic_digest_hex64":  `{"digest":"` + accountKey + `"}`,
		"account_key_with_sk":   `{"account_key":"sk-proj-abc123def456ghi789_xyz99"}`,
		"nested_non_safe_hex64": `{"rows":[{"note":"` + accountKey + `"}]}`,
	}
	for name, payload := range stillBlocked {
		assert.True(t, ScanToolResultJSON(payload).Detected, "%s must still be blocked", name)
	}
	assert.True(t, ScanCredentials(accountKey).Detected, "user/model-facing ScanCredentials must not exempt account_key hex")
}

func TestExecuteToolAccountKeySummaryNotBlockedAsCredential(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	defer st.Close()

	const accountKey = "6033e1f3f62887e4eb16bc63bfb7f277196aab12e2a6741610bb7c60e8ebc3d0"
	payload := `{"traders":[{"name":"短线交易员","account_key":"` + accountKey + `","running":false}],"positions":[]}`
	backend := &fakeBackend{result: ToolResult{
		CallID: "call-ak-1", OK: true, Payload: json.RawMessage(payload),
	}}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-ak-1", "digest-ak-1"))
	require.NoError(t, err)

	res, _, err := svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-ak-1", Attempt: 1, CallID: "call-ak-1", Name: "get_workspace_summary",
		Params: json.RawMessage(`{}`),
	})
	require.NoError(t, err, "account_key digest in tool result must not fail tool execution")
	assert.True(t, res.OK)
	assert.Contains(t, string(res.Payload), accountKey)

	call, err := st.GetToolCall(ctx, "task-ak-1", 1, "call-ak-1")
	require.NoError(t, err)
	require.NotNil(t, call.Result, "tool result must be persisted when not carrying credentials")
	task, err := st.GetTask(ctx, "task-ak-1")
	require.NoError(t, err)
	assert.NotEqual(t, TaskInterrupted, task.Status)
}
