package trader

import (
	"context"
	"encoding/json"
	"os"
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

type fakeHarnessSubmitter struct {
	accepted        harness.AcceptRequest
	events          []harness.Event
	acked           [][]int64
	status          harness.Task
	submitDuplicate bool
	taskExists      bool
	submitCalls     int
	statusErr       error
}

// AC-13: the normal trader keeps no embedded model loop. The only model
// boundary is the kernel.DecisionLoop that submits a Harness task.
func TestNormalTraderHasNoEmbeddedModelLoop(t *testing.T) {
	for _, file := range []string{"auto_trader.go", "auto_trader_loop.go", "auto_trader_decision.go", "auto_trader_harness.go"} {
		src, err := os.ReadFile(file)
		require.NoError(t, err)
		text := string(src)
		assert.NotContains(t, text, "harness.RunLoop", file)
		assert.NotContains(t, text, "GetFullDecisionWithStrategy", file)
		assert.NotContains(t, text, "kernel.RunDecisionHarness(", file)
		assert.NotContains(t, text, "kernel.InProcessDecisionLoop(", file)
		assert.NotContains(t, text, "localHarnessClient", file)
		assert.NotContains(t, text, "traderModelCaller", file)
		if file == "auto_trader_loop.go" {
			assert.Contains(t, text, "RunDecisionHarnessWithLoop", file)
		}
	}
}

// AC-14: a slow model call must not block a stop or the protection invariant.
func TestSlowModelDoesNotBlockStopOrProtection(t *testing.T) {
	stub := &ownershipStub{
		positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
	}
	at := newOwnershipTrader(stub)
	grantOpenExecution(t, at)
	at.markSelfOpened("DOGE_USDT", "long")
	block := make(chan struct{})
	modelStarted := make(chan struct{})
	at.harnessLoop = kernel.DecisionLoop{Run: func(context.Context, harness.LoopConfig) (harness.LoopResult, error) {
		close(modelStarted)
		<-block
		return harness.LoopResult{}, context.Canceled
	}}
	done := make(chan error, 1)
	go func() { done <- at.runCycle() }()
	select {
	case <-modelStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("the model call did not start")
	}
	stub.protection = &types.PositionProtection{Known: false, Reason: "no open stop-loss order for this side"}

	// The model call is now blocked. A stop request and the protection close
	// still run without waiting for the model.
	stopped := make(chan struct{})
	go func() {
		at.RequestStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop blocked behind the slow model call")
	}
	_, closed, _ := at.enforceProtectionInvariant([]kernel.PositionInfo{{
		Symbol: "DOGE_USDT", Side: "long", ProtectionStatus: string(types.ProtectionStatusMissing),
	}})
	assert.Equal(t, 1, closed)
	assert.Equal(t, []string{"DOGE_USDT"}, stub.closeLongs)

	close(block)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the cycle did not unwind after the model call was released")
	}
}

// AC-08: two traders with the same tool name never share a task binding,
// identity or tool result.
func TestHarnessTaskBindingsAreIsolatedPerTrader(t *testing.T) {
	at1 := newOwnershipTrader(&ownershipStub{})
	at1.id, at1.userID = "trader-1", "user-1"
	at2 := newOwnershipTrader(&ownershipStub{})
	at2.id, at2.userID = "trader-2", "user-2"
	task1 := harness.TraderTaskID("trader-1", 1, 1)
	task2 := harness.TraderTaskID("trader-2", 1, 1)
	var calls []string
	registerHarnessBinding(task1, &harnessTaskBinding{trader: at1, deadline: time.Now().Add(time.Hour), config: harness.LoopConfig{
		ExecuteTool: func(context.Context, int, mcp.ToolCall) (string, harness.ToolTrace) {
			calls = append(calls, "at1:"+"get_market_price")
			return `{"trader":"at1"}`, harness.ToolTrace{}
		},
	}})
	registerHarnessBinding(task2, &harnessTaskBinding{trader: at2, deadline: time.Now().Add(time.Hour), config: harness.LoopConfig{
		ExecuteTool: func(context.Context, int, mcp.ToolCall) (string, harness.ToolTrace) {
			calls = append(calls, "at2:"+"get_market_price")
			return `{"trader":"at2"}`, harness.ToolTrace{}
		},
	}})
	t.Cleanup(func() {
		removeHarnessBinding(task1)
		removeHarnessBinding(task2)
	})

	id1, err := GetHarnessTask(task1)
	require.NoError(t, err)
	id2, err := GetHarnessTask(task2)
	require.NoError(t, err)
	assert.Equal(t, "user-1", id1.UserID)
	assert.Equal(t, "user-2", id2.UserID)

	result, err := ExecuteHarnessTool(context.Background(), harness.ToolRequest{
		TaskID: task1, Attempt: 1, CallID: "call-1", Name: "get_market_price",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"trader":"at1"}`, string(result.Payload))
	result2, err := ExecuteHarnessTool(context.Background(), harness.ToolRequest{
		TaskID: task2, Attempt: 1, CallID: "call-1", Name: "get_market_price",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"trader":"at2"}`, string(result2.Payload))
	assert.Equal(t, []string{"at1:get_market_price", "at2:get_market_price"}, calls)
}

func (f *fakeHarnessSubmitter) SubmitTask(_ context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	f.accepted = req
	f.submitCalls++
	f.taskExists = true
	return harness.Acceptance{Task: harness.Task{ID: req.TaskID, Attempt: req.Attempt}, Duplicate: f.submitDuplicate}, nil
}

func (f *fakeHarnessSubmitter) TaskStatus(context.Context, string) (harness.Task, error) {
	if !f.taskExists {
		return harness.Task{}, harness.ErrTaskNotFound
	}
	if f.statusErr != nil {
		return harness.Task{}, f.statusErr
	}
	return f.status, nil
}

func (f *fakeHarnessSubmitter) FetchEvents(_ context.Context, _ string, _ int, after int64) ([]harness.Event, error) {
	var out []harness.Event
	for _, event := range f.events {
		if event.Seq > after {
			out = append(out, event)
		}
	}
	return out, nil
}

func (f *fakeHarnessSubmitter) AckEvents(_ context.Context, _ string, _ int, seqs []int64) (int64, error) {
	f.acked = append(f.acked, seqs)
	return int64(len(seqs)), nil
}

// AC-01/AC-12: the trader loop submits one trader task keyed by the cycle,
// reads the durable terminal result and maps the usage/trace onto the loop
// outcome the shared kernel finalizer expects.
func TestTraderHarnessLoopSubmitsOneTaskAndReadsTheResult(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-1"
	at.cycleNumber = 2
	at.runID.Store(7)
	fake := &fakeHarnessSubmitter{events: []harness.Event{
		{Seq: 1, Type: "usage", Payload: json.RawMessage(`{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"request_id":"req_1","finish_reason":"stop"}`)},
		{Seq: 2, Type: harness.EventTerminal, Payload: json.RawMessage(`{"state":"completed","content":"<decision>[]</decision>"}`)},
	}, status: harness.Task{ID: harness.TraderTaskID("trader-1", 7, 3), ConnectionID: "conn-1", UpstreamAccepts: 1}}
	loop := &traderDecisionLoop{at: at, client: fake}
	var observed harness.RoundRecord
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages:   []mcp.Message{mcp.NewUserMessage("analyze")},
		Tools:      []mcp.Tool{{Type: "function", Function: mcp.FunctionDef{Name: "get_market_price"}}},
		ToolChoice: "auto", Budget: harness.RoleTraderBudget(),
		OnRound: func(record harness.RoundRecord) { observed = record },
	})
	require.NoError(t, err)
	assert.Equal(t, "<decision>[]</decision>", res.FinalContent)
	assert.Equal(t, 110, res.Tokens)
	assert.Equal(t, 0, res.ToolCalls)
	assert.Equal(t, 110, observed.Resp.Usage.TotalTokens)
	assert.Equal(t, "req_1", observed.Resp.RequestID)

	assert.Equal(t, harness.TraderTaskID("trader-1", 7, 3), fake.accepted.TaskID)
	assert.Equal(t, harness.RoleTrader, fake.accepted.Role)
	assert.Equal(t, harness.RoleTraderBudget(), fake.accepted.Budget)
	assert.Equal(t, harness.ProtocolVersion, fake.accepted.ProtocolVersion)
	assert.Equal(t, "conn-1", res.ConnectionID)
	assert.Equal(t, 1, res.UpstreamAccepts)
	assert.Equal(t, int64(2), res.OfflineSeq)
	assert.Empty(t, fake.acked, "events stay durable until the backend saves the decision")

	// AC-12: the actual input audit carries the strategy version, model
	// revision, task, connection and run batch.
	at.strategyRef = store.RunStrategyRef{ID: "strategy-1", Version: 3}
	at.modelRevision = "model-1@7"
	record := &store.DecisionRecord{}
	at.stampMarketReferenceAudit(record, nil, &kernel.FullDecision{
		MarketReference: &store.MarketReferenceAudit{},
		HarnessSummary: &store.HarnessRunSummary{
			TaskID: res.TaskID, ConnectionID: res.ConnectionID, CycleKey: res.CycleKey,
		},
	}, nil, nil)
	require.NotNil(t, record.MarketReference)
	assert.Equal(t, int64(3), record.MarketReference.StrategyVersion)
	assert.Equal(t, "model-1@7", record.MarketReference.ModelRevision)
	assert.Equal(t, harness.TraderTaskID("trader-1", 7, 3), record.MarketReference.TaskID)
	assert.Equal(t, "conn-1", record.MarketReference.ConnectionID)
	assert.Equal(t, int64(7), record.MarketReference.RunID)
}

// AC-05: a duplicate whose result was already consumed returns a wait without
// another model call.
func TestTraderHarnessLoopDuplicateConsumedResultDoesNotPayAgain(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-1"
	at.runID.Store(7)
	fake := &fakeHarnessSubmitter{
		taskExists: true,
		status:     harness.Task{ID: harness.TraderTaskID("trader-1", 7, 1), TerminalState: harness.TaskCompleted},
	}
	loop := &traderDecisionLoop{at: at, client: fake}
	fake.submitDuplicate = true
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")}, Budget: harness.RoleTraderBudget(),
	})
	require.NoError(t, err)
	assert.Equal(t, "cycle_already_processed", res.BudgetStopReason)
	assert.Empty(t, res.FinalContent)
	assert.Zero(t, fake.submitCalls, "an already accepted task is queried before any submission")
}

// AC-05: a result completed before the deadline remains deliverable after the
// deadline and after the backend reconnects. The existing task is read by its
// original task/run/cycle identity; it is never submitted again.
func TestTraderHarnessLoopResumesExistingTaskAfterDeadlineWithoutSubmit(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-1"
	at.runID.Store(7)
	at.cycleNumber = 2
	taskID := harness.TraderTaskID("trader-1", 7, 3)
	deadline := time.Now().Add(20 * time.Millisecond)
	fake := &fakeHarnessSubmitter{
		taskExists: true,
		status: harness.Task{
			ID: taskID, Attempt: 1, Deadline: deadline,
			TerminalState: harness.TaskCompleted, TerminalCommitted: deadline.Add(-5 * time.Millisecond),
			ConnectionID: "conn-original", UpstreamAccepts: 1, RoundsUsed: 1, TokensUsed: 110,
		},
		events: []harness.Event{
			{Seq: 1, Type: "usage", Payload: json.RawMessage(`{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}`)},
			{Seq: 2, Type: harness.EventTerminal, Payload: json.RawMessage(`{"state":"completed","content":"<decision>[]</decision>"}`)},
		},
	}
	time.Sleep(40 * time.Millisecond)
	loop := &traderDecisionLoop{at: at, client: fake}
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")}, Budget: harness.RoleTraderBudget(),
	})
	require.NoError(t, err)
	assert.Zero(t, fake.submitCalls, "recovery must not submit a second paid task")
	assert.Equal(t, "<decision>[]</decision>", res.FinalContent)
	assert.Equal(t, "conn-original", res.ConnectionID)
	assert.Equal(t, 1, res.UpstreamAccepts)
	assert.Equal(t, int64(2), res.OfflineSeq)
	assert.Empty(t, fake.acked, "the terminal event stays pending until durable backend save")
}

// AC-07: a preparation deadline already elapsed before submission refuses the
// paid call instead of granting a fresh 180-second window.
func TestTraderHarnessLoopRefusesExpiredPreparationDeadline(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-deadline"
	at.runID.Store(9)
	fake := &fakeHarnessSubmitter{
		events: []harness.Event{{Seq: 1, Type: harness.EventTerminal, Payload: json.RawMessage(`{"state":"completed","content":"<decision>[]</decision>"}`)}},
	}
	loop := &traderDecisionLoop{at: at, client: fake}
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")},
		Budget:   harness.RoleTraderBudget(),
		Deadline: time.Now().Add(-time.Second),
	})
	require.NoError(t, err)
	assert.True(t, res.WallTimedOut)
	assert.Equal(t, "wall_timeout", res.BudgetStopReason)
	assert.Zero(t, fake.submitCalls, "an expired preparation must not reach the Harness")
}

// AC-07: the marketplace collection starts the budget clock before the first
// account/market read, so buildTradingContext carries that older timestamp.
func TestBuildTradingContextKeepsCyclePreparationStart(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	started := time.Now().UTC().Add(-time.Second)
	at.cycleEvidenceMu.Lock()
	at.cycleStartedAt = started
	at.cycleEvidenceMu.Unlock()
	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	assert.Equal(t, started, ctx.DecisionStartedAt)
}

type repairFakeHarnessSubmitter struct {
	accepted []harness.AcceptRequest
	statuses map[string]harness.Task
	events   map[string][]harness.Event
	acked    [][]int64
}

func (f *repairFakeHarnessSubmitter) SubmitTask(_ context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	f.accepted = append(f.accepted, req)
	if f.statuses == nil {
		f.statuses = map[string]harness.Task{}
	}
	if f.events == nil {
		f.events = map[string][]harness.Event{}
	}
	task := harness.Task{
		ID: req.TaskID, Attempt: req.Attempt, Deadline: req.Deadline, Budget: req.Budget,
		TerminalState: harness.TaskCompleted, TerminalCommitted: req.Deadline.Add(-time.Second),
		ConnectionID: "conn-" + req.TaskID, UpstreamAccepts: 1, RoundsUsed: 1, TokensUsed: 100,
	}
	f.statuses[req.TaskID] = task
	f.events[req.TaskID] = []harness.Event{
		{Seq: 1, Type: "usage", Payload: json.RawMessage(`{"prompt_tokens":90,"completion_tokens":10,"total_tokens":100}`)},
		{Seq: 2, Type: harness.EventTerminal, Payload: json.RawMessage(`{"state":"completed","content":"<decision>[]</decision>"}`)},
	}
	return harness.Acceptance{Task: task}, nil
}

func (f *repairFakeHarnessSubmitter) TaskStatus(_ context.Context, taskID string) (harness.Task, error) {
	task, ok := f.statuses[taskID]
	if !ok {
		return harness.Task{}, harness.ErrTaskNotFound
	}
	return task, nil
}

func (f *repairFakeHarnessSubmitter) FetchEvents(_ context.Context, taskID string, _ int, after int64) ([]harness.Event, error) {
	var out []harness.Event
	for _, event := range f.events[taskID] {
		if event.Seq > after {
			out = append(out, event)
		}
	}
	return out, nil
}

func (f *repairFakeHarnessSubmitter) AckEvents(_ context.Context, _ string, _ int, seqs []int64) (int64, error) {
	f.acked = append(f.acked, seqs)
	return int64(len(seqs)), nil
}

func TestTraderHarnessRepairContinuesOriginalCycleIdentity(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-repair"
	at.SetRunBatch(8)
	fake := &repairFakeHarnessSubmitter{}
	loop := &traderDecisionLoop{at: at, client: fake}
	deadline := time.Now().Add(time.Minute)
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")}, Budget: harness.RoleTraderBudget(),
		Deadline: deadline,
	})
	require.NoError(t, err)
	mainTask := res.TaskID

	repairBudget := harness.RoleTraderBudget()
	repairBudget.MaxRounds = 1
	repairBudget.MaxToolCalls = 1
	repairBudget.MaxTotalTokens = 90000
	repaired, err := loop.Repair(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("repair JSON")}, Tools: nil, ToolChoice: "none",
		Budget: repairBudget, Deadline: deadline,
	})
	require.NoError(t, err)
	require.Len(t, fake.accepted, 2)
	mainAccept, repairAccept := fake.accepted[0], fake.accepted[1]
	assert.Equal(t, mainTask, mainAccept.TaskID)
	assert.Equal(t, harness.TraderRepairTaskID(mainTask, 1), repairAccept.TaskID)
	assert.Equal(t, repairBudget, repairAccept.Budget)
	assert.Equal(t, deadline, repairAccept.Deadline)
	var repairInput harness.TraderTaskInput
	require.NoError(t, json.Unmarshal(repairAccept.Input, &repairInput))
	assert.Equal(t, mainTask, repairInput.CycleKey)
	assert.Equal(t, int64(8), repairInput.RunID)
	assert.Equal(t, "none", repairInput.ToolChoice)
	assert.Equal(t, mainTask, repaired.CycleKey)
	assert.Equal(t, harness.TraderRepairTaskID(mainTask, 1), repaired.TaskID)
}
