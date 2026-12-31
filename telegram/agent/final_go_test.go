package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/harness"
	"nofx/store"
)

type stubPollSubmitter struct {
	mu           sync.Mutex
	submitCalls  int
	status       harness.Task
	events       []harness.Event
	ackedSeqs    []int64
	fetchCounter atomic.Int64
}

func (s *stubPollSubmitter) SubmitTask(context.Context, harness.AcceptRequest) (harness.Acceptance, error) {
	s.mu.Lock()
	s.submitCalls++
	s.mu.Unlock()
	return harness.Acceptance{}, nil
}
func (s *stubPollSubmitter) CancelTask(context.Context, harness.CancelRequest) (harness.CancelResult, error) {
	return harness.CancelResult{}, nil
}
func (s *stubPollSubmitter) TaskStatus(context.Context, string) (harness.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, nil
}
func (s *stubPollSubmitter) FetchEvents(context.Context, string, int, int64) ([]harness.Event, error) {
	s.fetchCounter.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out, nil
}
func (s *stubPollSubmitter) AckEvents(_ context.Context, _ string, _ int, seqs []int64) (int64, error) {
	s.mu.Lock()
	s.ackedSeqs = append(s.ackedSeqs, seqs...)
	s.mu.Unlock()
	return int64(len(seqs)), nil
}

func TestPollHarnessTaskCapsR1cGraceRetriesAndAvoidsBusySpin(t *testing.T) {
	a := New(8080, "tok", "user-a", nil, testPrompt)
	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	deadline := now.Add(-time.Second) // already past deadline
	a.nowFn = func() time.Time { return now }

	sub := &stubPollSubmitter{
		status: harness.Task{
			ID:                "tg-r1c-1",
			TerminalState:     harness.TaskCompleted,
			TerminalCommitted: deadline.Add(-time.Second),
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	state, _, _ := a.pollHarnessTask(ctx, sub, "tg-r1c-1", deadline, RunHooks{})
	elapsed := time.Since(start)

	assert.Equal(t, string(harness.TaskCompleted), state, "capped R1c grace retries must settle from ht.TerminalState")
	assert.Less(t, elapsed, time.Second, "pollHarnessTask must return after bounded retries without stalling until ctx timeout")
	assert.LessOrEqual(t, sub.fetchCounter.Load(), int64(20), "pollHarnessTask must back off instead of busy-spinning")
}

func TestPollHarnessTaskAcksStaleGenerationEvent(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "tg-stale-ack.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	now := time.Now().UTC()
	_, _, err = st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: "tg-stale-1", UserID: "user-a", Channel: ChannelTelegram, SessionGeneration: 0,
		RequestID: "req-stale", RequestDigest: "d-stale", Role: store.AgentTaskRoleAssistant,
		InputJSON: `{"message":"hi"}`, Deadline: now.Add(5 * time.Minute),
	})
	require.NoError(t, err)
	_, err = st.AgentTask().MarkRunning(ctx, "tg-stale-1")
	require.NoError(t, err)
	// Advance generation so AppendTaskEvent returns ErrAgentTaskStaleGeneration.
	_, err = st.AgentTask().ClearSession(ctx, "user-a", ChannelTelegram, 0)
	require.NoError(t, err)
	// Re-create a fresh task row at generation 0 bypassing ClearSession's cancel mark
	// so AppendTaskEvent specifically hits the stale-generation fence.
	require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("id = ?", "tg-stale-1").
		Updates(map[string]any{"cleared": false, "cancel_requested": false, "terminal_committed_at": nil, "status": store.AgentTaskRunning}).Error)

	a := New(8080, "tok", "user-a", nil, testPrompt)
	a.st = st
	a.chatID = 1001
	sub := &stubPollSubmitter{
		events: []harness.Event{
			{TaskID: "tg-stale-1", Attempt: 1, Seq: 7, Type: "delta", Payload: json.RawMessage(`{"text":"old"}`)},
			{TaskID: "tg-stale-1", Attempt: 1, Seq: 8, Type: harness.EventTerminal, Payload: json.RawMessage(`{"state":"completed"}`)},
		},
	}

	state, _, _ := a.pollHarnessTask(ctx, sub, "tg-stale-1", now.Add(5*time.Minute), RunHooks{})
	assert.Equal(t, string(harness.TaskCompleted), state)
	sub.mu.Lock()
	acked := append([]int64(nil), sub.ackedSeqs...)
	sub.mu.Unlock()
	assert.Equal(t, []int64{7, 8}, acked, "stale-generation events must be acked so Harness does not redeliver them forever")
}

func TestTelegramRunWithHooksFailsFastOnEmptyTaskID(t *testing.T) {
	a := New(8080, "tok", "user-a", nil, testPrompt)
	a.langFn = func() string { return "en" }
	// a.st is nil so createTelegramTask returns "".
	sub := &stubPollSubmitter{}
	a.SetTaskSubmitter(sub)

	out := a.RunWithHooks(context.Background(), "hello", RunHooks{})
	assert.Empty(t, out.TaskID, "must never invent an unpersisted task ID")
	assert.Contains(t, out.Reply, "unavailable")
	sub.mu.Lock()
	submits := sub.submitCalls
	sub.mu.Unlock()
	assert.Zero(t, submits, "must never submit to Harness when task persistence failed")
}

func TestManagerSetTaskSubmitterConcurrentSafe(t *testing.T) {
	m := NewManager(8080, "tok", "alice@example.com", "user-a", nil)
	sub := &stubPollSubmitter{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(id int64) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				m.mu.Lock()
				m.agents[id] = New(8080, "tok", "user-a", nil, testPrompt)
				m.mu.Unlock()
			}
		}(int64(i))
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				m.SetTaskSubmitter(sub)
			}
		}()
	}
	wg.Wait()
}

func TestBuildAccountContextReportsDesiredAndRuntimeState(t *testing.T) {
	var fetchedAccount []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			_, _ = w.Write([]byte(`[]`))
		case "/api/exchanges":
			_, _ = w.Write([]byte(`[]`))
		case "/api/strategies":
			_, _ = w.Write([]byte(`[]`))
		case "/api/my-traders":
			_, _ = w.Write([]byte(`[
				{"trader_id":"t-rec","trader_name":"RecoveringBot","is_running":false,"desired_state":"running","runtime_status":"recovering"},
				{"trader_id":"t-res","trader_name":"RestrictedBot","is_running":false,"desired_state":"running","runtime_status":"restricted"},
				{"trader_id":"t-stop","trader_name":"StoppedBot","is_running":false,"desired_state":"stopped","runtime_status":"stopped"}
			]`))
		case "/api/account":
			mu.Lock()
			fetchedAccount = append(fetchedAccount, r.URL.Query().Get("trader_id"))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"equity":100}`))
		case "/api/statistics":
			_, _ = w.Write([]byte(`{"win_rate":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	var port int
	_, err := fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	require.NoError(t, err)

	a := New(port, "tok", "user-a", nil, testPrompt)
	ctxStr := a.buildAccountContext()

	assert.Contains(t, ctxStr, "RecoveringBot")
	assert.Contains(t, ctxStr, "RECOVERING")
	assert.Contains(t, ctxStr, "RestrictedBot")
	assert.Contains(t, ctxStr, "RESTRICTED")
	assert.Contains(t, ctxStr, "StoppedBot  [stopped]")
	mu.Lock()
	gotAccounts := append([]string(nil), fetchedAccount...)
	mu.Unlock()
	assert.ElementsMatch(t, []string{"t-rec", "t-res"}, gotAccounts)
}

func TestTelegramFinalizeExecutingSucceedsWithCancelledContext(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "tg-n5.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-a", Email: "alice@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("bot-token-test", ""))
	require.NoError(t, st.TelegramConfig().BindUser(1001, "@alice"))
	require.NoError(t, st.TelegramConfig().SetLanguage("zh"))
	require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-1", UserID: "user-a", Name: "Gate Main", AccountName: "Gate Main",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-1",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "tr-n5", UserID: "user-a", Name: "N5", AIModelID: "model-1", ExchangeID: "ex-1",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning, IsRunning: true, RunID: 3,
	}))

	requestArrived := make(chan struct{})
	cancelSent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/traders/tr-n5/stop" {
			close(requestArrived)
			<-cancelSent
			_, _ = w.Write([]byte(`{"operation_id":"op-n5","status":"succeeded","intent_written":true,"authority_revoked":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	var port int
	_, err = fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	require.NoError(t, err)

	a := New(port, "bot-token-test", "user-a", nil, testPrompt)
	a.st = st
	a.chatID = 1001
	a.SetBotSelfID(testBotSelfID)
	a.permCheck = func(string, int64, string) (bool, string) { return true, "" }

	trRow, err := st.Trader().GetByID("tr-n5")
	require.NoError(t, err)
	binding, err := a.captureBinding()
	require.NoError(t, err)
	_, _, err = st.AgentTask().CreateTask(context.Background(), store.CreateAgentTaskRequest{
		ID: "task_n5", UserID: "user-a", Channel: ChannelTelegram, SessionGeneration: 0,
		RequestID: "req-task-n5", RequestDigest: "d-task-n5", Role: store.AgentTaskRoleAssistant,
		InputJSON: `{"message":"stop"}`, Deadline: time.Now().Add(store.AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)
	_, err = st.AgentTask().MarkRunning(context.Background(), "task_n5")
	require.NoError(t, err)
	card, err := a.persistProposal(context.Background(), "task_n5", binding, proposalDraftInput{
		ObjectType:    "trader",
		ObjectID:      "tr-n5",
		ObjectVersion: traderVersion(trRow),
		ActionKind:    nofxiagent.ProposalActionTraderStop,
		ToolName:      "draft_trader_action",
		Title:         "Stop N5",
		Summary:       "Stop N5",
		Options:       []nofxiagent.ProposalOption{{Key: nofxiagent.ProposalOptionConfirm, Label: "Confirm", Style: "primary"}},
		Risk:          "high",
		Lang:          "en",
		Payload:       map[string]any{"action": "stop", "trader_id": "tr-n5"},
		ExpiresAt:     time.Now().UTC().Add(5 * time.Minute),
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-requestArrived
		// Deterministically cancel while the backend round-trip is parked, before response bytes are sent.
		cancel()
		close(cancelSent)
	}()
	_, confirmErr := a.ConfirmProposal(ctx, "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "en", tgTestAuth(st, 1001, card.ProposalID))
	require.Error(t, confirmErr)

	row, getErr := st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
	require.NoError(t, getErr)
	assert.NotEqual(t, store.ProposalStatusExecuting, row.Status, "cancelled request context must not leave proposal stuck in executing")
	assert.Equal(t, store.ProposalStatusFailed, row.Status, "FinalizeExecuting must complete even if caller ctx was cancelled after ClaimExecuting")
}
