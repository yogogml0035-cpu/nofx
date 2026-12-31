package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type t08rwBackend struct {
	result ToolResult
	err    error
}

func (b *t08rwBackend) ExecuteTool(ctx context.Context, role TaskRole, req ToolRequest) (ToolResult, error) {
	return b.result, b.err
}

func (b *t08rwBackend) IssueCredential(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error) {
	return Credential{}, errors.New("not used")
}

func (b *t08rwBackend) ReturnEvent(ctx context.Context, role TaskRole, event Event) error {
	return nil
}

type t08rwCaller struct {
	resp *mcp.LLMResponse
}

func (c *t08rwCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	return c.resp, nil
}

func TestT08ReworkHarnessCorrelationIDExemptionBoundary(t *testing.T) {
	hexID := strings.Repeat("a1b2c3d4", 8)
	hexSecret := strings.Repeat("9f8e7d6c", 8)
	ctx := context.Background()

	t.Run("AppendEvent_keeps_64hex_call_id_but_redacts_content_and_sk_keys", func(t *testing.T) {
		st, err := OpenStore(t.TempDir() + "/ev.db")
		require.NoError(t, err)
		defer st.Close()

		ev, err := st.AppendEvent(ctx, Event{
			TaskID: "t-ev-1", Attempt: 1, Type: EventToolGranted,
			Payload: json.RawMessage(`{"call_id":"` + hexID + `","name":"get_positions"}`),
		})
		require.NoError(t, err)
		m := map[string]any{}
		require.NoError(t, json.Unmarshal(ev.Payload, &m))
		assert.Equal(t, hexID, m["call_id"], "64-hex correlation call_id inside event envelope must survive ScanCredentials")
		assert.NotContains(t, string(ev.Payload), "credential_detected")

		ev2, err := st.AppendEvent(ctx, Event{
			TaskID: "t-ev-1", Attempt: 1, Type: EventToolResult,
			Payload: json.RawMessage(`{"call_id":"` + hexID + `","name":"get_positions","args":"{\"k\":\"` + hexSecret + `\"}"}`),
		})
		require.NoError(t, err)
		assert.Contains(t, string(ev2.Payload), "credential_detected", "bare 64-hex in args content must still be detected")
		assert.NotContains(t, string(ev2.Payload), hexSecret)

		ev3, err := st.AppendEvent(ctx, Event{
			TaskID: "t-ev-1", Attempt: 1, Type: EventToolGranted,
			Payload: json.RawMessage(`{"call_id":"sk-abcdefghijklmnop1234","name":"get_positions"}`),
		})
		require.NoError(t, err)
		assert.Contains(t, string(ev3.Payload), "credential_detected", "sk- API key pattern must never be exempted by call_id key")
	})

	t.Run("ExecuteTool_64hex_call_id_persists_completed_and_replays_without_unknown", func(t *testing.T) {
		path := t.TempDir() + "/tool.db"
		st, err := OpenStore(path)
		require.NoError(t, err)
		defer st.Close()
		backend := &t08rwBackend{result: ToolResult{
			CallID: hexID, OK: true,
			Payload: json.RawMessage(`{"positions":[],"account_key":"` + strings.Repeat("e", 64) + `"}`),
		}}
		svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
		require.NoError(t, err)
		_, err = svc.Accept(ctx, acceptRequest("task-hex-id", "digest-hex-id"))
		require.NoError(t, err)

		res1, _, err := svc.ExecuteTool(ctx, ToolRequest{
			TaskID: "task-hex-id", Attempt: 1, CallID: hexID, Name: "get_positions", Params: json.RawMessage(`{}`),
		})
		require.NoError(t, err)
		assert.True(t, res1.OK)

		call, err := st.GetToolCall(ctx, "task-hex-id", 1, hexID)
		require.NoError(t, err)
		assert.Equal(t, ToolCallCompleted, call.State, "persisted tool_call row must stay completed for 64-hex call_id")
		require.NotNil(t, call.Result, "persisted ToolResult must not be wiped to nil by call_id scan")
		assert.Equal(t, hexID, call.Result.CallID)
		assert.Empty(t, call.Error)

		res2, cached, err := svc.ExecuteTool(ctx, ToolRequest{
			TaskID: "task-hex-id", Attempt: 1, CallID: hexID, Name: "get_positions", Params: json.RawMessage(`{}`),
		})
		require.NoError(t, err, "replaying proven 64-hex call_id tool result must not fail with acceptance_unknown")
		assert.True(t, cached)
		assert.True(t, res2.OK)
	})

	t.Run("RealSecretsInResultErrorParamsAndModelTextStillBlocked", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			res  ToolResult
		}{
			{"payload_bare_64hex", ToolResult{CallID: hexID, OK: true, Payload: json.RawMessage(`{"note":"` + hexSecret + `"}`)}},
			{"error_bare_64hex", ToolResult{CallID: hexID, OK: false, Payload: json.RawMessage(`{}`), Error: "private key `" + hexSecret}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st, err := OpenStore(t.TempDir() + "/sec.db")
				require.NoError(t, err)
				defer st.Close()
				svc, err := NewService(ServiceConfig{Store: st, Backend: &t08rwBackend{result: tc.res}})
				require.NoError(t, err)
				_, err = svc.Accept(ctx, acceptRequest("task-sec", "digest-sec"))
				require.NoError(t, err)
				_, _, err = svc.ExecuteTool(ctx, ToolRequest{
					TaskID: "task-sec", Attempt: 1, CallID: hexID, Name: "get_positions", Params: json.RawMessage(`{}`),
				})
				var det *CredentialDetectedError
				require.ErrorAs(t, err, &det, "real 64-hex secret in tool result content must still trigger CredentialDetectedError")
				call, err := st.GetToolCall(ctx, "task-sec", 1, hexID)
				require.NoError(t, err)
				assert.Nil(t, call.Result)
				assert.Equal(t, ToolCallUnknown, call.State)
			})
		}

		stP, err := OpenStore(t.TempDir() + "/params.db")
		require.NoError(t, err)
		defer stP.Close()
		svcP, err := NewService(ServiceConfig{Store: stP, Backend: &t08rwBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{}`)}}})
		require.NoError(t, err)
		_, err = svcP.Accept(ctx, acceptRequest("task-p", "digest-p"))
		require.NoError(t, err)
		_, _, err = svcP.ExecuteTool(ctx, ToolRequest{
			TaskID: "task-p", Attempt: 1, CallID: hexID, Name: "get_positions", Params: json.RawMessage(`{"v":"` + hexSecret + `"}`),
		})
		var detP *CredentialDetectedError
		require.ErrorAs(t, err, &detP, "64-hex in tool params must still be rejected")

		stA, err := OpenStore(t.TempDir() + "/args.db")
		require.NoError(t, err)
		defer stA.Close()
		svcA, err := NewService(ServiceConfig{Store: stA, Caller: &t08rwCaller{resp: &mcp.LLMResponse{
			FinishReason: "tool_calls", StreamTerminal: true,
			ToolCalls: []mcp.ToolCall{{
				ID: hexID, Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"v":"` + hexSecret + `"}`},
			}},
		}}})
		require.NoError(t, err)
		_, err = svcA.Accept(ctx, acceptRequest("task-a", "digest-a"))
		require.NoError(t, err)
		_, err = svcA.RunStep(ctx, StepRequest{
			TaskID: "task-a", Attempt: 1, StepNo: 1, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("go")}},
		})
		var detA *CredentialDetectedError
		require.ErrorAs(t, err, &detA, "64-hex in model tool arguments must still be rejected")

		assert.True(t, ScanCredentials(hexSecret).Detected, "ScanCredentials on raw 64-hex must remain strict")
		assert.True(t, ScanCredentials(`{"call_id":"`+hexSecret+`"}`).Detected, "ScanCredentials must not inherit Harness envelope exemption")
	})
}
