package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

// AC-15: a durable step carries its task, step and attempt to the upstream so
// the isolated rig can correlate the one accepted request with the task.
func TestRunStepSendsTaskTraceHeaders(t *testing.T) {
	headers := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"req-1","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	caller, err := NewMCPModelCaller(Credential{
		Provider: mcp.ProviderDeepSeek, Model: "test-model", BaseURL: srv.URL,
		APIKey: "test-key", Protocol: mcp.APIProtocolOpenAIChatCompletions,
	}, mcp.WithMaxTokens(4096), mcp.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	input := traderInput(4)
	digest, err := TraderTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	budget := RoleTraderBudget()
	budget.OutputBudget = 4096
	task, err := svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion, TaskID: "task-headers", Attempt: 2,
		Digest: digest, Role: RoleTrader, Input: raw, Budget: budget,
		Deadline: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	_, err = svc.RunStep(context.Background(), StepRequest{
		TaskID: task.Task.ID, Attempt: task.Task.Attempt, StepNo: 3, Kind: StepNormal,
		Request: &mcp.Request{Messages: input.Messages},
	})
	require.NoError(t, err)
	got := <-headers
	assert.Equal(t, "task-headers", got.Get("X-NOFX-Task-ID"))
	assert.Equal(t, "3", got.Get("X-NOFX-Step-No"))
	assert.Equal(t, "2", got.Get("X-NOFX-Attempt"))
}

func TestBudgetUsedVerbatimMismatchRejectedAndNotResetOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)

	policy := ExactBudgetPolicy{ByRole: map[TaskRole]Budget{
		RoleTrader: {MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 100, WallTimeout: time.Hour},
	}}
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 60},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, BudgetPolicy: policy})
	require.NoError(t, err)
	ctx := context.Background()

	bad := acceptRequest("task-bad", "digest-bad")
	bad.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 200, WallTimeout: time.Hour}
	_, err = svc.Accept(ctx, bad)
	require.ErrorIs(t, err, ErrBudgetMismatch)
	_, err = st.GetTask(ctx, "task-bad")
	require.ErrorIs(t, err, ErrTaskNotFound, "a rejected budget must not create a task")

	good := acceptRequest("task-1", "digest-a")
	good.Budget = policy.ByRole[RoleTrader]
	_, err = svc.Accept(ctx, good)
	require.NoError(t, err)

	step := func(stepNo int) StepRequest {
		return StepRequest{
			TaskID: "task-1", Attempt: 1, StepNo: stepNo, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
		}
	}
	_, err = svc.RunStep(ctx, step(1))
	require.NoError(t, err)
	caller.resp = &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 50},
	}
	_, err = svc.RunStep(ctx, step(2))
	require.NoError(t, err)

	_, err = svc.RunStep(ctx, step(3))
	require.ErrorIs(t, err, ErrBudgetExhausted)
	var budgetErr *BudgetError
	require.ErrorAs(t, err, &budgetErr)
	assert.Equal(t, "max_total_tokens", budgetErr.Reason)
	assert.Equal(t, 2, caller.calls, "the rejected step must not reach upstream")

	// Restart: persisted usage is charged again, not reset.
	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller2 := &countingCaller{resp: &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 50},
	}}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller2, BudgetPolicy: policy})
	require.NoError(t, err)
	_, err = svc2.RunStep(ctx, step(3))
	require.ErrorIs(t, err, ErrBudgetExhausted)
	require.ErrorAs(t, err, &budgetErr)
	assert.Equal(t, "max_total_tokens", budgetErr.Reason)
	assert.Zero(t, caller2.calls, "restart must not reset the consumed budget")

	task, err := st2.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, 2, task.RoundsUsed)
	assert.Equal(t, 110, task.TokensUsed)
	assert.Equal(t, policy.ByRole[RoleTrader], task.Budget, "the accepted budget is used verbatim")
}

func TestBudgetValidationRejectsIncompleteBudget(t *testing.T) {
	err := Budget{}.ValidateForTask()
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrBudgetExhausted))
}

type modelBackend struct {
	cred Credential
}

func (b *modelBackend) ExecuteTool(context.Context, TaskRole, ToolRequest) (ToolResult, error) {
	return ToolResult{}, errors.New("not used")
}

func (b *modelBackend) IssueCredential(context.Context, TaskRole, CredentialRequest) (Credential, error) {
	return b.cred, nil
}

func (b *modelBackend) ReturnEvent(context.Context, TaskRole, Event) error { return nil }

func TestStepBindsApprovedOutputBudgetOnEveryProtocol(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	const approved = 4096
	cases := []struct {
		name     string
		provider string
		protocol mcp.APIProtocol
		tokenKey string
		response string
	}{
		{
			name:     "openai_chat_completions",
			provider: mcp.ProviderDeepSeek,
			protocol: mcp.APIProtocolOpenAIChatCompletions,
			tokenKey: "max_tokens",
			response: `{"id":"chat","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`,
		},
		{
			name:     "openai_responses",
			provider: mcp.ProviderOpenAI,
			protocol: mcp.APIProtocolOpenAIResponses,
			tokenKey: "max_output_tokens",
			response: `{"id":"resp","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`,
		},
		{
			name:     "anthropic_messages",
			provider: mcp.ProviderClaude,
			protocol: mcp.APIProtocolAnthropicMessages,
			tokenKey: "max_tokens",
			response: `{"id":"msg","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bodyCh := make(chan map[string]any, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				var body map[string]any
				require.NoError(t, json.Unmarshal(data, &body))
				bodyCh <- body
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()

			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			defer st.Close()
			cred := Credential{
				Provider: tc.provider, Model: "test-model", BaseURL: srv.URL,
				APIKey: "test-key", Protocol: tc.protocol,
			}
			// A caller-local cap above the approved value must not leak to the wire.
			caller, err := NewMCPModelCaller(cred, mcp.WithMaxTokens(8000), mcp.WithHTTPClient(srv.Client()))
			require.NoError(t, err)
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
			require.NoError(t, err)
			req := acceptRequest("task-1", "digest-a")
			req.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: approved, WallTimeout: time.Hour}
			_, err = svc.Accept(context.Background(), req)
			require.NoError(t, err)

			_, err = svc.RunStep(context.Background(), StepRequest{
				TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
				Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}},
			})
			require.NoError(t, err)
			body := <-bodyCh
			assert.Equal(t, float64(approved), body[tc.tokenKey], "wire body: %#v", body)
		})
	}
}

func TestStepRejectsMismatchedLocalOutputBudgetBeforeUpstream(t *testing.T) {
	const approved = 4096
	t.Run("process env differs", func(t *testing.T) {
		t.Setenv("AI_MAX_TOKENS", "9999")
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte(`{"id":"chat","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
		}))
		defer srv.Close()
		st, err := OpenStore(tempDBPath(t))
		require.NoError(t, err)
		defer st.Close()
		cred := Credential{
			Provider: mcp.ProviderDeepSeek, Model: "test-model", BaseURL: srv.URL,
			APIKey: "test-key", Protocol: mcp.APIProtocolOpenAIChatCompletions,
		}
		svc, err := NewService(ServiceConfig{
			Store:   st,
			Backend: &modelBackend{cred: cred},
			NewCaller: func(c Credential, b Budget) (ModelCaller, error) {
				return NewMCPModelCaller(c, mcp.WithMaxTokens(b.MaxTotalTokens), mcp.WithHTTPClient(srv.Client()))
			},
		})
		require.NoError(t, err)
		req := acceptRequest("task-1", "digest-a")
		req.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: approved, WallTimeout: time.Hour}
		_, err = svc.Accept(context.Background(), req)
		require.NoError(t, err)

		_, err = svc.RunStep(context.Background(), StepRequest{
			TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}},
		})
		require.ErrorIs(t, err, ErrBudgetMismatch)
		assert.Zero(t, requests.Load(), "a mismatched local default must not reach upstream")
	})

	t.Run("caller cap below approved", func(t *testing.T) {
		t.Setenv("AI_MAX_TOKENS", "")
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte(`{"id":"chat","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
		}))
		defer srv.Close()
		st, err := OpenStore(tempDBPath(t))
		require.NoError(t, err)
		defer st.Close()
		cred := Credential{
			Provider: mcp.ProviderDeepSeek, Model: "test-model", BaseURL: srv.URL,
			APIKey: "test-key", Protocol: mcp.APIProtocolOpenAIChatCompletions,
		}
		caller, err := NewMCPModelCaller(cred, mcp.WithMaxTokens(1000), mcp.WithHTTPClient(srv.Client()))
		require.NoError(t, err)
		svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
		require.NoError(t, err)
		req := acceptRequest("task-1", "digest-a")
		req.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: approved, WallTimeout: time.Hour}
		_, err = svc.Accept(context.Background(), req)
		require.NoError(t, err)

		_, err = svc.RunStep(context.Background(), StepRequest{
			TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}},
		})
		require.ErrorIs(t, err, ErrBudgetMismatch)
		assert.Zero(t, requests.Load(), "a caller cap below the approved value must not reach upstream")
	})
}

type outputBudgetRecordingCaller struct {
	cap     int
	request *mcp.Request
}

func (c *outputBudgetRecordingCaller) WireOutputBudget() int { return c.cap }
func (c *outputBudgetRecordingCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	clone := *req
	c.request = &clone
	return &mcp.LLMResponse{Content: "ok", FinishReason: "stop"}, nil
}

// AC-07: a model with a smaller approved output cap keeps that cap on the
// request even though the cycle's total token ceiling is 96000.
func TestTraderTaskUsesApprovedSmallerOutputBudget(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &outputBudgetRecordingCaller{cap: 4096}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	budget := RoleTraderBudget()
	budget.OutputBudget = 4096
	input := traderInput(1)
	digest, err := TraderTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	_, err = svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion, TaskID: "task-output-cap", Attempt: 1,
		Digest: digest, Role: RoleTrader, Input: raw, Budget: budget,
		Deadline: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)

	_, err = svc.RunStep(context.Background(), StepRequest{
		TaskID: "task-output-cap", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: input.Messages},
	})
	require.NoError(t, err)
	require.NotNil(t, caller.request)
	require.NotNil(t, caller.request.MaxTokens)
	assert.Equal(t, 4096, *caller.request.MaxTokens,
		"the per-request output budget must not widen to the cycle total")
}

// AC-06: the Harness model caller itself pins one HTTP attempt. A response
// lost after the upstream accepted it reaches the service step marker as an
// unknown result and is never retried by the transport.
func TestHarnessModelCallerDoesNotRetryLostAcceptedResponse(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, _, err := hijacker.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()
	caller, err := NewMCPModelCaller(Credential{
		Provider: mcp.ProviderDeepSeek, Model: "test-model", BaseURL: srv.URL,
		APIKey: "test-key", Protocol: mcp.APIProtocolOpenAIChatCompletions,
	}, mcp.WithRetryWaitBase(time.Millisecond), mcp.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	_, err = caller.CallWithRequestFull(&mcp.Request{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")},
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), hits.Load(), "the Harness transport must not retry an accepted/lost step")
}
