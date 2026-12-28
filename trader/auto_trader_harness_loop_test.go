package trader

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
)

type fakeHarnessSubmitter struct {
	accepted       harness.AcceptRequest
	events         []harness.Event
	acked          [][]int64
	status         harness.Task
	submitDuplicate bool
}

func (f *fakeHarnessSubmitter) SubmitTask(_ context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	f.accepted = req
	return harness.Acceptance{Task: harness.Task{ID: req.TaskID, Attempt: req.Attempt}, Duplicate: f.submitDuplicate}, nil
}

func (f *fakeHarnessSubmitter) TaskStatus(context.Context, string) (harness.Task, error) {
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
	}}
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
	require.Len(t, fake.acked, 1)
	assert.Equal(t, []int64{1, 2}, fake.acked[0])
}

// AC-05: a duplicate whose result was already consumed returns a wait without
// another model call.
func TestTraderHarnessLoopDuplicateConsumedResultDoesNotPayAgain(t *testing.T) {
	at := newOwnershipTrader(&ownershipStub{})
	at.id = "trader-1"
	at.runID.Store(7)
	fake := &fakeHarnessSubmitter{
		status: harness.Task{ID: harness.TraderTaskID("trader-1", 7, 1), TerminalState: harness.TaskCompleted},
	}
	loop := &traderDecisionLoop{at: at, client: fake}
	fake.submitDuplicate = true
	res, err := loop.Run(context.Background(), harness.LoopConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("analyze")}, Budget: harness.RoleTraderBudget(),
	})
	require.NoError(t, err)
	assert.Equal(t, "cycle_already_processed", res.BudgetStopReason)
	assert.Empty(t, res.FinalContent)
}
