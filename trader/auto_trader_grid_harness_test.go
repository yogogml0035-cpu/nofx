package trader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/types"
)

func TestGridSuggestionRejectsUnsafeActionAndPreservesRiskPause(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.RiskPaused = true
	at.gridState.RiskPauseReason = "daily loss limit exceeded"
	at.gridState.IsPaused = true

	raw := `[{"symbol":"DOGEUSDT","action":"resume_grid","reasoning":"resume after risk pause"}]`
	suggestions, rejected, err := kernel.ParseGridSuggestions(raw, at.config.StrategyConfig.GridConfig)
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	assert.Empty(t, rejected)

	err = at.applyGridSuggestion(suggestions[0])
	require.Error(t, err)
	assert.Contains(t, err.Error(), "risk pause")
	assert.True(t, at.gridState.RiskPaused, "a model suggestion cannot clear a program risk pause")
	assert.True(t, at.gridState.IsPaused, "risk pause remains visibly paused")
	assert.Empty(t, stub.placeRequests, "a rejected resume cannot create a substitute order")

	raw = `[{"symbol":"DOGEUSDT","action":"place_buy_limit","price":1,"quantity":999,"level_index":0}]`
	suggestions, rejected, err = kernel.ParseGridSuggestions(raw, at.config.StrategyConfig.GridConfig)
	require.NoError(t, err)
	assert.Empty(t, suggestions, "direct order actions are not valid grid suggestions")
	require.NotEmpty(t, rejected)
	assert.Contains(t, rejected[0].Reason, "cannot place")
	assert.Empty(t, stub.placeRequests)
}

func TestGridSuggestionRejectsOutOfScopeAndExecutionFields(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "configured symbol",
			raw:  `[{"symbol":"BTCUSDT","action":"adjust_grid"}]`,
			want: "outside configured symbol",
		},
		{
			name: "precision and quantity fields",
			raw:  `[{"symbol":"DOGEUSDT","action":"adjust_grid","price":100.123456,"quantity":999}]`,
			want: "execution fields",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			suggestions, rejected, err := kernel.ParseGridSuggestions(tc.raw, at.config.StrategyConfig.GridConfig)
			require.NoError(t, err)
			assert.Empty(t, suggestions)
			require.Len(t, rejected, 1)
			assert.Contains(t, rejected[0].Reason, tc.want)
			assert.Empty(t, stub.placeRequests)
		})
	}
}

func TestProgramGridPlanComputesCellOrderInsteadOfTrustingModel(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.IsPaused = true
	at.gridState.IsInitialized = true
	at.gridState.Levels[0].Price = 99.94
	at.gridState.Levels[0].Side = "buy"
	at.gridState.Levels[0].State = "empty"
	at.gridState.Levels[0].AllocatedUSD = 100

	err := at.applyGridSuggestion(kernel.GridSuggestion{
		Symbol: "DOGEUSDT", Action: kernel.GridActionResume,
		Reasoning: "resume the configured grid",
	})
	require.NoError(t, err)
	require.Len(t, stub.placeRequests, 1, "program derives one cell order for the empty cell")
	req := stub.placeRequests[0]
	assert.InDelta(t, 99.9, req.Price, 1e-12, "contract precision alignment chooses the price")
	assert.InDelta(t, 10, req.Quantity, 1e-12, "allocation and contract size choose the quantity")
	assert.Equal(t, "DOGEUSDT", req.Symbol)
	assert.Zero(t, stub.cancelRequests)
	require.NotNil(t, at.lastGridRoundSnapshot())
	assert.Equal(t, store.GridRoundSucceeded, at.lastGridRoundSnapshot().Status)
}

func TestProgramGridPlanRejectsCellOutsideConfiguredRiskLimit(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.IsPaused = true
	at.gridState.Levels[0].Price = 100
	at.gridState.Levels[0].Side = "buy"
	at.gridState.Levels[0].State = "empty"
	at.gridState.Levels[0].AllocatedUSD = 10_000

	err := at.applyGridSuggestion(kernel.GridSuggestion{
		Symbol: "DOGEUSDT", Action: kernel.GridActionResume,
	})
	require.Error(t, err)
	assert.Empty(t, stub.placeRequests, "program validation rejects the over-limit cell")
	round := at.lastGridRoundSnapshot()
	require.NotNil(t, round)
	assert.Equal(t, store.GridRoundFailed, round.Status)
	assert.Equal(t, 1, round.RejectedCount)
}

type fakeGridHarnessSubmitter struct {
	mu          sync.Mutex
	submits     []harness.AcceptRequest
	tasks       map[string]harness.Task
	events      map[string][]harness.Event
	delay       time.Duration
	active      int32
	maxInFlight int32
	wait        <-chan struct{}
	finalState  harness.TaskStatus
	finalReason string
	finalText   string
	missingErr  error
}

func newFakeGridHarnessSubmitter() *fakeGridHarnessSubmitter {
	return &fakeGridHarnessSubmitter{
		tasks: map[string]harness.Task{}, events: map[string][]harness.Event{},
	}
}

func (f *fakeGridHarnessSubmitter) SubmitTask(_ context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	active := atomic.AddInt32(&f.active, 1)
	for {
		prev := atomic.LoadInt32(&f.maxInFlight)
		if active <= prev || atomic.CompareAndSwapInt32(&f.maxInFlight, prev, active) {
			break
		}
	}
	defer atomic.AddInt32(&f.active, -1)
	if f.wait != nil {
		<-f.wait
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	f.submits = append(f.submits, req)
	now := time.Now().UTC()
	finalState := f.finalState
	if finalState == "" {
		finalState = harness.TaskCompleted
	}
	content := f.finalText
	if content == "" && finalState == harness.TaskCompleted {
		content = `[{"symbol":"DOGEUSDT","action":"wait"}]`
	}
	task := harness.Task{
		ID: req.TaskID, Attempt: req.Attempt, Digest: req.Digest, Role: req.Role,
		Input: req.Input, Budget: req.Budget, Deadline: req.Deadline,
		Status: finalState, TerminalState: finalState,
		TerminalCommitted: now, RoundsUsed: 1, TokensUsed: 10,
		ConnectionID: "conn-grid-1", UpstreamAccepts: 1, CreatedAt: now, UpdatedAt: now,
	}
	f.tasks[req.TaskID] = task
	terminal, _ := json.Marshal(map[string]any{
		"state": string(finalState), "reason": f.finalReason, "content": content,
	})
	f.events[req.TaskID] = []harness.Event{
		{Seq: 1, Type: "usage", Payload: json.RawMessage(`{"total_tokens":10}`)},
		{Seq: 2, Type: harness.EventTerminal, Payload: terminal},
	}
	f.mu.Unlock()
	return harness.Acceptance{Task: task}, nil
}

func (f *fakeGridHarnessSubmitter) TaskStatus(_ context.Context, taskID string) (harness.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	task, ok := f.tasks[taskID]
	if !ok {
		if f.missingErr != nil {
			return harness.Task{}, f.missingErr
		}
		return harness.Task{}, harness.ErrTaskNotFound
	}
	return task, nil
}

func (f *fakeGridHarnessSubmitter) FetchEvents(_ context.Context, taskID string, _ int, after int64) ([]harness.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []harness.Event
	for _, event := range f.events[taskID] {
		if event.Seq > after {
			out = append(out, event)
		}
	}
	return out, nil
}

func (f *fakeGridHarnessSubmitter) AckEvents(_ context.Context, _ string, _ int, seqs []int64) (int64, error) {
	return int64(len(seqs)), nil
}

func isolateGridCycle(t *testing.T) {
	t.Helper()
	prevContext := gridContextBuilder
	prevBox := gridBoxBreakoutCheck
	prevRecovery := gridFalseBreakoutRecoveryCheck
	prevBudget := gridRoundBudget
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		return &kernel.GridContext{
			Symbol:       at.config.StrategyConfig.GridConfig.Symbol,
			CurrentTime:  time.Now().UTC().Format(time.RFC3339),
			CurrentPrice: 100,
			Levels:       append([]kernel.GridLevelInfo(nil), at.gridState.Levels...),
			UpperPrice:   at.gridState.UpperPrice, LowerPrice: at.gridState.LowerPrice,
			GridSpacing: at.gridState.GridSpacing, IsPaused: at.gridState.IsPaused,
			TotalEquity: 1000, AvailableBalance: 1000,
		}, nil
	}
	gridBoxBreakoutCheck = func(*AutoTrader) error { return nil }
	gridFalseBreakoutRecoveryCheck = func(*AutoTrader) error { return nil }
	t.Cleanup(func() {
		gridContextBuilder = prevContext
		gridBoxBreakoutCheck = prevBox
		gridFalseBreakoutRecoveryCheck = prevRecovery
		gridRoundBudget = prevBudget
	})
}

func TestRunGridCycleSubmitsOneGridTaskPerRunCycle(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	require.Len(t, fake.submits, 1)
	request := fake.submits[0]
	assert.Equal(t, harness.GridTaskID("grid-1", 7, 1), request.TaskID)
	assert.Equal(t, harness.RoleGrid, request.Role)
	wantBudget := harness.RoleGridBudget()
	assert.Equal(t, wantBudget.MaxRounds, request.Budget.MaxRounds)
	assert.Equal(t, wantBudget.MaxToolCalls, request.Budget.MaxToolCalls)
	assert.Equal(t, wantBudget.MaxTotalTokens, request.Budget.MaxTotalTokens)
	assert.Equal(t, wantBudget.WallTimeout, request.Budget.WallTimeout)
	assert.Positive(t, request.Budget.OutputBudget)
	var input harness.GridTaskInput
	require.NoError(t, json.Unmarshal(request.Input, &input))
	assert.Equal(t, "grid-1", input.TraderID)
	assert.Equal(t, int64(7), input.RunID)
	assert.Equal(t, 1, input.CycleNumber)
	assert.NotEmpty(t, input.ObjectDigest)
	assert.NotEmpty(t, input.Evidence)
}

func TestRunGridCycleRecognizesLegacyTaskNotFoundEnvelope(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	fake.missingErr = &harness.ProtocolError{Code: "INTERNAL", Message: "harness: task not found"}
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	assert.Len(t, fake.submits, 1, "a not-found envelope must be treated as a new task, not a transport failure")
}

func TestGridHarnessTaskBindingRoutesReadOnlyToolsAndCredential(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.mcpClient = mcp.NewClient(
		mcp.WithProvider(mcp.ProviderOpenAI), mcp.WithModel("grid-model"),
		mcp.WithAPIKey("sk-grid-test"), mcp.WithBaseURL("https://model.invalid/v1"),
	)
	taskID := harness.GridTaskID("grid-1", 7, 1)
	registerGridHarnessBinding(taskID, &gridHarnessBinding{
		at: at, objectDigest: mustGridObjectDigest(t, at), objectRunID: 7,
		deadline: time.Now().Add(time.Minute), budget: harness.RoleGridBudget(),
		executeTool: func(_ context.Context, _ int, call mcp.ToolCall) (string, harness.ToolTrace) {
			return `{"key":"gainers","status":"ok"}`, harness.ToolTrace{ToolCallID: call.ID, ToolName: call.Function.Name}
		},
	})
	t.Cleanup(func() { removeGridHarnessBinding(taskID) })

	identity, err := GetGridHarnessTask(taskID)
	require.NoError(t, err)
	assert.Equal(t, harness.RoleGrid, identity.Role)
	assert.Equal(t, gridHarnessChannel, identity.Channel)
	assert.Equal(t, "user-grid", identity.UserID)
	assert.False(t, identity.CancelRequested)

	result, err := ExecuteGridHarnessTool(context.Background(), harness.ToolRequest{
		TaskID: taskID, Attempt: 1, CallID: "call-1", Name: "get_market_reference",
		Params: json.RawMessage(`{"key":"gainers"}`),
	})
	require.NoError(t, err)
	assert.True(t, result.OK)
	assert.JSONEq(t, `{"key":"gainers","status":"ok"}`, string(result.Payload))

	cred, err := IssueGridHarnessCredential(context.Background(), harness.CredentialRequest{
		TaskID: taskID, Attempt: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, "sk-grid-test", cred.APIKey)

	at.gridState.Levels[0].Price = 101
	identity, err = GetGridHarnessTask(taskID)
	require.NoError(t, err)
	assert.True(t, identity.CancelRequested, "changed grid state invalidates the binding")
	_, err = ExecuteGridHarnessTool(context.Background(), harness.ToolRequest{
		TaskID: taskID, Attempt: 1, CallID: "call-2", Name: "get_market_reference",
		Params: json.RawMessage(`{"key":"gainers"}`),
	})
	require.Error(t, err)
}

func mustGridObjectDigest(t *testing.T, at *AutoTrader) string {
	t.Helper()
	digest, err := at.gridObjectDigest()
	require.NoError(t, err)
	return digest
}

func TestRunGridCycleSerializesConcurrentSameTraderCycles(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	fake.delay = 25 * time.Millisecond
	at.harnessClient = fake

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)
	go func() { defer wg.Done(); errs <- at.RunGridCycle() }()
	go func() { defer wg.Done(); errs <- at.RunGridCycle() }()
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), atomic.LoadInt32(&fake.maxInFlight), "same-trader grid cycles never overlap")
	require.Len(t, fake.submits, 2)
	assert.Equal(t, harness.GridTaskID("grid-1", 7, 1), fake.submits[0].TaskID)
	assert.Equal(t, harness.GridTaskID("grid-1", 7, 2), fake.submits[1].TaskID)
}

func TestRunGridCycleRecoversExistingTaskWithoutSubmittingAgain(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	objectDigest, err := at.gridObjectDigest()
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(nil, nil))
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: objectDigest, Evidence: evidence,
	}
	digest, err := harness.GridTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	deadline := now.Add(time.Minute)
	task := harness.Task{
		ID: input.CycleKey, Attempt: 1, Digest: digest, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: deadline,
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: now, RoundsUsed: 1, TokensUsed: 10,
		ConnectionID: "conn-original", UpstreamAccepts: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = task
	fake.events[input.CycleKey] = []harness.Event{
		{Seq: 1, Type: "usage", Payload: json.RawMessage(`{"total_tokens":10}`)},
		{Seq: 2, Type: harness.EventTerminal, Payload: json.RawMessage(
			`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"resume_grid\"}]"}`,
		)},
	}
	fake.mu.Unlock()

	require.NoError(t, at.RunGridCycle())
	assert.Empty(t, fake.submits, "recovery reads the original task and never submits a second paid cycle")
	require.Len(t, stub.placeRequests, 1, "only the proven safe next program step runs once")
	records, err := at.store.Decision().GetLatestRecords(at.id, 5)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NotNil(t, records[0].HarnessSummary)
	assert.Equal(t, "conn-original", records[0].HarnessSummary.ConnectionID)
	assert.Equal(t, 1, records[0].HarnessSummary.UpstreamAccepts)
}

func TestRunGridCycleResumesPreviousRunBatchTaskAfterApiRestart(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake
	oldDigest, err := at.gridObjectDigestForRun(7)
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(nil, nil))
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: oldDigest, Evidence: evidence,
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = harness.Task{
		ID: input.CycleKey, Attempt: 1, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: now.Add(time.Minute),
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: now, ConnectionID: "conn-previous-batch", UpstreamAccepts: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	fake.events[input.CycleKey] = []harness.Event{{
		Seq: 1, Type: harness.EventTerminal,
		Payload: json.RawMessage(`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"wait\"}]"}`),
	}}
	fake.mu.Unlock()
	at.SetRunBatch(8)
	at.gridState.GridID = ""
	_ = at.currentGridID()
	collectionCalls := 0
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		collectionCalls++
		return &kernel.GridContext{Symbol: at.config.StrategyConfig.GridConfig.Symbol}, nil
	}

	require.NoError(t, at.RunGridCycle())
	assert.Zero(t, collectionCalls, "auto-restore resumes the prior run batch's task instead of starting a new cycle")
	assert.Empty(t, fake.submits)
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, input.CycleKey, records[0].HarnessSummary.TaskID)
	assert.Equal(t, "conn-previous-batch", records[0].HarnessSummary.ConnectionID)
}

func TestRunGridCycleRecoveryReusesExistingTaskWithoutRecollecting(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake
	collectionCalls := 0
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		collectionCalls++
		return &kernel.GridContext{Symbol: at.config.StrategyConfig.GridConfig.Symbol}, nil
	}

	objectDigest, err := at.gridObjectDigest()
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(nil, nil))
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: objectDigest, Evidence: evidence,
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = harness.Task{
		ID: input.CycleKey, Attempt: 1, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: now.Add(time.Minute),
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: now, ConnectionID: "conn-original", UpstreamAccepts: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	fake.events[input.CycleKey] = []harness.Event{{
		Seq: 1, Type: harness.EventTerminal,
		Payload: json.RawMessage(`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"wait\"}]"}`),
	}}
	fake.mu.Unlock()

	require.NoError(t, at.RunGridCycle())
	assert.Zero(t, collectionCalls, "recovery must reuse the original task evidence instead of collecting a new round")
	assert.Empty(t, fake.submits)
}

func TestRunGridCycleRejectsExpiredSuggestionBeforeAnyWrite(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	objectDigest, err := at.gridObjectDigest()
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(nil, nil))
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: objectDigest, Evidence: evidence,
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	deadline := now.Add(-time.Second)
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = harness.Task{
		ID: input.CycleKey, Attempt: 1, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: deadline,
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: deadline.Add(-100 * time.Millisecond),
		ConnectionID:      "conn-expired", UpstreamAccepts: 1,
		CreatedAt: deadline.Add(-time.Minute), UpdatedAt: deadline.Add(-100 * time.Millisecond),
	}
	fake.events[input.CycleKey] = []harness.Event{{
		Seq: 1, Type: harness.EventTerminal,
		Payload: json.RawMessage(`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"resume_grid\"}]"}`),
	}}
	fake.mu.Unlock()

	require.NoError(t, at.RunGridCycle())
	assert.Empty(t, fake.submits)
	assert.Empty(t, stub.placeRequests, "an expired suggestion cannot write an order")
	records, err := at.store.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success)
	assert.Contains(t, records[0].ErrorMessage, "expired")
}

func TestRunGridCycleRejectsObjectChangedSuggestionBeforeAnyWrite(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	objectDigest, err := at.gridObjectDigest()
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(nil, nil))
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: objectDigest, Evidence: evidence,
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = harness.Task{
		ID: input.CycleKey, Attempt: 1, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: now.Add(time.Minute),
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: now, ConnectionID: "conn-changed", UpstreamAccepts: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	fake.events[input.CycleKey] = []harness.Event{{
		Seq: 1, Type: harness.EventTerminal,
		Payload: json.RawMessage(`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"resume_grid\"}]"}`),
	}}
	fake.mu.Unlock()
	at.gridState.Levels[0].Price = 101

	require.NoError(t, at.RunGridCycle())
	assert.Empty(t, stub.placeRequests, "changed grid object invalidates the old suggestion")
	records, err := at.store.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success)
	assert.Contains(t, records[0].ErrorMessage, "changed")
}

func TestRunGridCycleRecordsActualInputAudit(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.config.StrategyConfig.MarketReference = traderBoards
	at.strategyEngine = kernel.NewStrategyEngine(at.config.StrategyConfig)
	at.strategyRef = store.RunStrategyRef{ID: "strategy-grid", Version: 3}
	at.modelRevision = "model-a@4"
	src := &traderFrozenSource{calls: map[string]int{}}
	withFrozenReference(t, src)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NotNil(t, records[0].MarketReference)
	audit := records[0].MarketReference
	assert.Equal(t, traderBoards, audit.Selection, "selected references keep ticket 11's fixed order")
	assert.Equal(t, int64(3), audit.StrategyVersion)
	assert.Equal(t, "model-a@4", audit.ModelRevision)
	assert.Equal(t, int64(7), audit.RunID)
	taskID := harness.GridTaskID("grid-1", 7, 1)
	assert.Equal(t, taskID, audit.TaskID)
	assert.Equal(t, "conn-grid-1", audit.ConnectionID)
	assert.Equal(t, taskID, audit.CycleKey)
	assert.Equal(t, traderFrozenAt, audit.CollectedAt)
	assert.Contains(t, audit.SummaryText, "#1 SOLUSDT +12.30%")
	assert.Contains(t, records[0].InputPrompt, audit.SummaryText)
	sum := sha256.Sum256([]byte(audit.SummaryText))
	assert.Equal(t, hex.EncodeToString(sum[:]), audit.SummaryHash)
	assert.Len(t, audit.Items, len(traderBoards))
	assert.Equal(t, store.MarketRequestSent, audit.RequestStatus)
	assert.Equal(t, "ok", audit.Receipt)
	require.NotNil(t, records[0].HarnessSummary)
	assert.Equal(t, 1, records[0].HarnessSummary.UpstreamAccepts)
	assert.Equal(t, int64(2), records[0].HarnessSummary.OfflineSeq)
	assert.Equal(t, 5, src.called("Symbols"), "only selected boards are collected once by the grid round")
}

func TestGridRecoveryKeepsOriginalInputAuditRevisionAfterModelReload(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.modelRevision = "model-old@1"
	at.strategyRef = store.RunStrategyRef{ID: "strategy-grid", Version: 3}
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	objectDigest, err := at.gridObjectDigest()
	require.NoError(t, err)
	summary := &kernel.MarketReferenceSummary{Selection: []string{}}
	evidence := kernel.NewGridMarketEvidence(nil, summary)
	evidence.Audit.StrategyVersion = 3
	evidence.Audit.ModelRevision = "model-old@1"
	evidence.Audit.RunID = 7
	evidenceJSON, err := json.Marshal(evidence)
	require.NoError(t, err)
	input := harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: "grid-1",
		CycleKey: "grid:grid-1:run:7:cycle:1",
		RunID:    7, CycleNumber: 1, ModelRevision: "model-old@1",
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: objectDigest, Evidence: evidenceJSON,
	}
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	now := time.Now().UTC()
	fake.mu.Lock()
	fake.tasks[input.CycleKey] = harness.Task{
		ID: input.CycleKey, Attempt: 1, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: now.Add(time.Minute),
		Status: harness.TaskCompleted, TerminalState: harness.TaskCompleted,
		TerminalCommitted: now, ConnectionID: "conn-old-model", UpstreamAccepts: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	fake.events[input.CycleKey] = []harness.Event{{
		Seq: 1, Type: harness.EventTerminal,
		Payload: json.RawMessage(`{"state":"completed","content":"[{\"symbol\":\"DOGEUSDT\",\"action\":\"wait\"}]"}`),
	}}
	fake.mu.Unlock()
	at.modelRevision = "model-new@2"

	require.NoError(t, at.RunGridCycle())
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "model-old@1", records[0].ModelRevision)
	require.NotNil(t, records[0].MarketReference)
	assert.Equal(t, "model-old@1", records[0].MarketReference.ModelRevision)
	assert.Equal(t, int64(3), records[0].MarketReference.StrategyVersion)
	assert.Equal(t, store.MarketRequestSent, records[0].MarketReference.RequestStatus)
}

func TestGridSingleShotEntryHasNoHits(t *testing.T) {
	var hits []string
	needle := "GetGrid" + "Decisions"
	root := filepath.Clean("..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "scratch", ".audit", "node_modules", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), needle) {
			rel, _ := filepath.Rel(root, path)
			hits = append(hits, rel)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, hits, "the single-shot grid entry must have zero Go-source hits")
}

func TestRunGridCycleUsesSameFrozenSummaryOrderAsNormalTrading(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.config.StrategyConfig.GridConfig.Symbol = "BTCUSDT"
	at.config.StrategyConfig.MarketReference = traderBoards
	at.strategyEngine = kernel.NewStrategyEngine(at.config.StrategyConfig)
	src := &traderFrozenSource{calls: map[string]int{}}
	withFrozenReference(t, src)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	source := &traderFrozenSource{calls: map[string]int{}}
	snapshot := kernel.CollectMarketReferenceSnapshot(
		context.Background(), traderBoards, source, traderFrozenAt,
	)
	normal := kernel.BuildMarketReferenceSummary(
		snapshot, traderBoards,
		kernel.RelevanceFromContext(&kernel.Context{CandidateCoins: []kernel.CandidateCoin{{Symbol: "BTCUSDT"}}}),
		kernel.MarketReferenceSummaryTokenBudget, kernel.LangEnglish,
	)
	grid := kernel.BuildMarketReferenceSummary(
		snapshot, traderBoards, kernel.GridRelevance("BTCUSDT"),
		kernel.MarketReferenceSummaryTokenBudget, kernel.LangEnglish,
	)
	assert.Equal(t, normal.Text, grid.Text, "normal and grid use the same frozen source and fixed order")

	require.Len(t, fake.submits, 1)
	var input harness.GridTaskInput
	require.NoError(t, json.Unmarshal(fake.submits[0].Input, &input))
	require.GreaterOrEqual(t, len(input.Messages), 2)
	assert.Contains(t, input.Messages[1].Content, grid.Text)
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NotNil(t, records[0].MarketReference)
	assert.Equal(t, grid.Text, records[0].MarketReference.SummaryText)
	assert.Equal(t, grid.Selection, records[0].MarketReference.Selection)
	assert.Equal(t, 5, src.called("Symbols"), "the grid cycle collects the selected boards exactly once")
}

func TestRunGridCycleSlowCollectionDoesNotBlockStopOrProtection(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	stub.stopLoss, stub.takeProfit, stub.protected = 80, 120, true
	at, _ := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake
	started := make(chan struct{})
	release := make(chan struct{})
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		close(started)
		<-release
		return &kernel.GridContext{
			Symbol:       at.config.StrategyConfig.GridConfig.Symbol,
			CurrentPrice: 100, Levels: append([]kernel.GridLevelInfo(nil), at.gridState.Levels...),
		}, nil
	}

	done := make(chan error, 1)
	go func() { done <- at.RunGridCycle() }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("grid collection did not start")
	}

	stopped := make(chan struct{})
	go func() {
		at.RequestStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("stop was blocked by slow grid collection")
	}

	protectionDone := make(chan struct{})
	go func() {
		remaining, closed, failures := at.enforceProtectionInvariant([]kernel.PositionInfo{{
			Symbol: "DOGEUSDT", Side: "long",
			ProtectionStatus: string(types.ProtectionStatusMissing),
		}})
		assert.Len(t, remaining, 1)
		assert.Zero(t, closed)
		assert.Empty(t, failures)
		close(protectionDone)
	}()
	select {
	case <-protectionDone:
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("protection was blocked by slow grid collection")
	}
	reconcileDone := make(chan error, 1)
	go func() { reconcileDone <- at.reconcilePersistedGridActionsBeforeResume() }()
	select {
	case err := <-reconcileDone:
		require.NoError(t, err)
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("reconciliation was blocked by slow grid collection")
	}

	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("grid cycle did not finish after the slow collection returned")
	}
	assert.Empty(t, fake.submits, "a stopped grid collection must not submit a model task")
	assert.Empty(t, stub.placeRequests)
}

func TestRunGridCycleBudgetIncludesCollectionWait(t *testing.T) {
	isolateGridCycle(t)
	gridRoundBudget = func() harness.Budget {
		budget := harness.RoleGridBudget()
		budget.WallTimeout = 60 * time.Millisecond
		return budget
	}
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	at.harnessClient = fake
	release := make(chan struct{})
	var builderReturned atomic.Bool
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		<-release
		builderReturned.Store(true)
		return &kernel.GridContext{Symbol: at.config.StrategyConfig.GridConfig.Symbol}, nil
	}
	require.NoError(t, at.RunGridCycle())
	assert.False(t, builderReturned.Load(), "collection must time out at the round deadline instead of blocking until collection finishes")
	close(release)
	assert.Empty(t, fake.submits, "an expired collection must not reach the Harness")
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success)
	assert.Contains(t, records[0].ErrorMessage, "wall_timeout")
	require.NotNil(t, records[0].MarketReference)
	assert.Equal(t, store.MarketRequestNotSent, records[0].MarketReference.RequestStatus)
}

func TestGridEmergencyExitRespectsLifecycleAndDispatchesIntent(t *testing.T) {
	t.Run("skips_manual_only_position", func(t *testing.T) {
		stub := newGridExecutionStub(t)
		stub.positionSide = "long"
		stub.positionQuantity = 10
		stub.positionEntry = 100
		at, st := newGridExecutionTestTrader(t, stub)
		now := time.Now().UTC().UnixMilli()
		lc, err := st.PositionManagement().ObservePosition(at.AccountKey(), "DOGEUSDT", "LONG", 10, 100, 100, now, store.LifecycleOriginManual, now, now)
		require.NoError(t, err)
		_, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), lc.ID, store.LifecycleRestrictionManualOnly, 0, lc.Revision)
		require.NoError(t, err)

		require.NoError(t, at.emergencyExit("max drawdown exceeded: 15.00%"))
		assert.True(t, at.loadGridState().RiskPaused)
		assert.Empty(t, stub.closeCalls, "manual_only position must never be closed by grid emergencyExit")
	})

	t.Run("skips_unmanaged_position", func(t *testing.T) {
		stub := newGridExecutionStub(t)
		stub.positionSide = "long"
		stub.positionQuantity = 10
		stub.positionEntry = 100
		at, _ := newGridExecutionTestTrader(t, stub)

		require.NoError(t, at.emergencyExit("max drawdown exceeded: 15.00%"))
		assert.True(t, at.loadGridState().RiskPaused)
		assert.Empty(t, stub.closeCalls, "unmanaged position must never be blindly closed by symbol match")
	})

	t.Run("dispatches_owned_unrestricted_position_via_execution_intent", func(t *testing.T) {
		stub := newGridExecutionStub(t)
		stub.positionSide = "long"
		stub.positionQuantity = 10
		stub.positionEntry = 100
		at, st := newGridExecutionTestTrader(t, stub)
		now := time.Now().UTC().UnixMilli()
		lc, err := st.PositionManagement().ObservePosition(at.AccountKey(), "DOGEUSDT", "LONG", 10, 100, 100, now, store.LifecycleOriginSelf, now, now)
		require.NoError(t, err)
		require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
			LifecycleID: lc.ID, AccountKey: at.AccountKey(), TraderID: at.id, UserID: at.userID,
			StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
			MarkPrice: 100, MarkTime: now, MarkQuantity: 10, MarkSource: store.ContributionMarkSourceExchangePositions,
		}))

		require.NoError(t, at.emergencyExit("max drawdown exceeded: 15.00%"))
		assert.True(t, at.loadGridState().RiskPaused)
		assert.Len(t, stub.closeCalls, 1)
		var intents []store.ExecutionIntent
		require.NoError(t, st.GormDB().Where("account_key = ? AND action = ?", at.AccountKey(), "drawdown_close_long").Find(&intents).Error)
		require.Len(t, intents, 1, "grid emergencyExit must route through ExecutionDispatcher")
		assert.Equal(t, lc.ID, intents[0].LifecycleID)
		assert.Greater(t, intents[0].Epoch, int64(0))
	})

	t.Run("refuses_close_when_execution_grant_missing", func(t *testing.T) {
		stub := newGridExecutionStub(t)
		stub.positionSide = "long"
		stub.positionQuantity = 10
		stub.positionEntry = 100
		at, st := newGridExecutionTestTrader(t, stub)
		now := time.Now().UTC().UnixMilli()
		lc, err := st.PositionManagement().ObservePosition(at.AccountKey(), "DOGEUSDT", "LONG", 10, 100, 100, now, store.LifecycleOriginSelf, now, now)
		require.NoError(t, err)
		require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
			LifecycleID: lc.ID, AccountKey: at.AccountKey(), TraderID: at.id, UserID: at.userID,
			StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
			MarkPrice: 100, MarkTime: now, MarkQuantity: 10, MarkSource: store.ContributionMarkSourceExchangePositions,
		}))
		grant, err := st.AccountExecution().Get(at.AccountKey())
		require.NoError(t, err)
		require.NotNil(t, grant)
		require.NoError(t, st.AccountExecution().Revoke(at.AccountKey(), at.id, grant.Epoch, "revoked"))

		err = at.emergencyExit("max drawdown exceeded: 15.00%")
		require.Error(t, err)
		assert.ErrorIs(t, err, store.ErrIntentStaleAuthority)
		assert.True(t, at.loadGridState().RiskPaused)
		assert.Empty(t, stub.closeCalls, "revoked grant must block grid emergencyExit close")
	})
}

func TestRunGridCycleBudgetExhaustionStopsBeforeOrders(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	fake.finalState = harness.TaskFailed
	fake.finalReason = "budget_exhausted:max_rounds"
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	assert.Len(t, fake.submits, 1, "budget exhaustion performs no additional model call")
	assert.Empty(t, stub.placeRequests)
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success)
	assert.Contains(t, records[0].ErrorMessage, "max_rounds")
	require.NotNil(t, records[0].HarnessSummary)
	assert.Equal(t, "max_rounds", records[0].HarnessSummary.BudgetStopReason)
}

func TestRunGridCycleLoadsPersistedVerifiedAccountKeyForGridAuthorization(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	exchangeID, err := st.Exchange().Create(
		at.userID, "gate", "iso-grid", true,
		"key", "secret", "", false, "", "", "", "", "", "", 0,
	)
	require.NoError(t, err)
	require.NoError(t, st.Exchange().SetAccountKey(at.userID, exchangeID, "persisted-acct-key", time.Now().UTC()))
	_, err = st.AccountExecution().Grant("persisted-acct-key", at.userID, at.id, false, time.Now().UTC(), 0)
	require.NoError(t, err)
	at.exchangeID = exchangeID
	at.accountKeyMu.Lock()
	at.accountKey = ""
	at.accountKeyMu.Unlock()
	fake := newFakeGridHarnessSubmitter()
	fake.finalText = `[{"symbol":"DOGEUSDT","action":"resume_grid"}]`
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	assert.Equal(t, "persisted-acct-key", at.AccountKey(), "the verified persisted account key is restored before grid authorization")
}

func TestRunGridCycleRejectsModelOrderSuggestionWithoutProgramWrite(t *testing.T) {
	isolateGridCycle(t)
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	fake := newFakeGridHarnessSubmitter()
	fake.finalText = `[{"symbol":"DOGEUSDT","action":"place_buy_limit"}]`
	at.harnessClient = fake

	require.NoError(t, at.RunGridCycle())
	assert.Empty(t, stub.placeRequests, "a model suggestion cannot directly create a limit order")
	records, err := st.Decision().GetLatestRecords(at.id, 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success)
	assert.Contains(t, records[0].ErrorMessage, "cannot place")
}
