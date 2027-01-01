package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/manager"
	"nofx/store"
)

type g04DeadlineSample struct {
	hasDeadline bool
	remaining   time.Duration
}

type g04TradeExec struct {
	t06FakeTradeExec
	onDispatch func()
}

func (f *g04TradeExec) DispatchTradeProposal(ctx context.Context, uid string, row *store.ActionProposal) (store.ProposalResult, error) {
	if f.onDispatch != nil {
		f.onDispatch()
	}
	return f.t06FakeTradeExec.DispatchTradeProposal(ctx, uid, row)
}

func newG04IsolatedStoreAndAgent(t *testing.T) (*store.Store, *Agent) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "g04.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-a", Email: "user-a@g04.local", PasswordHash: "x",
	}).Error)
	tm := manager.NewTraderManager()
	t.Cleanup(tm.StopAll)
	ag := New(tm, st, DefaultConfig(), slog.Default())
	t.Cleanup(ag.Stop)
	return st, ag
}

func TestStaticFixG04PostTX2ReadContextHasBoundedDeadline(t *testing.T) {
	st, ag := newG04IsolatedStoreAndAgent(t)
	env := struct {
		store *store.Store
		agent *Agent
	}{st, ag}
	var afterFinalize atomic.Bool
	var mu sync.Mutex
	samples := []g04DeadlineSample{}

	db := env.store.GormDB()
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:g04_after_tx2", func(tx *gorm.DB) {
		if tx.Statement.Table != "action_proposals" {
			return
		}
		if m, ok := tx.Statement.Dest.(map[string]any); ok {
			if st, ok := m["status"].(string); ok && (st == store.ProposalStatusConfirmed || st == store.ProposalStatusFailed) {
				afterFinalize.Store(true)
			}
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove("test:g04_after_tx2") })
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:g04_qctx", func(tx *gorm.DB) {
		if tx.Statement.Table == "action_proposals" && afterFinalize.Load() {
			ctx := tx.Statement.Context
			d, ok := ctx.Deadline()
			mu.Lock()
			samples = append(samples, g04DeadlineSample{hasDeadline: ok, remaining: time.Until(d)})
			mu.Unlock()
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove("test:g04_qctx") })

	fake := &g04TradeExec{}
	env.agent.SetTradeProposalExecutor(fake)
	gen, err := env.store.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	card, err := env.agent.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
		TaskID: "", SessionGeneration: generationPtr(gen), ObjectType: "trade", ArgsJSON: `{"action":"open_long"}`,
	}, ActionProposal{
		ActionKind: ProposalActionTradeExecute, TargetName: "open", Options: defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)

	callerCtx, cancelCaller := context.WithCancel(uhta24TradeCtx())
	defer cancelCaller()
	res, err := env.agent.ConfirmProposal(callerCtx, "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, ProposalStatusConfirmed, res.Status)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, samples, "expected post-TX2 read queries on action_proposals")
	for i, s := range samples {
		assert.Truef(t, s.hasDeadline, "post-TX2 read query #%d must have a bounded deadline (got none)", i)
		if s.hasDeadline {
			assert.LessOrEqual(t, s.remaining, 6*time.Second, "deadline must stay within the 5s finCtx budget")
			assert.Greater(t, s.remaining, time.Duration(0), "deadline must not already be expired")
		}
	}
	_ = db.Callback().Query().Remove("test:g04_qctx")
	_ = db.Callback().Update().Remove("test:g04_after_tx2")
}

func TestStaticFixG04BuildStartCardMutexWarningsRespectsCallerCancel(t *testing.T) {
	st, _ := newG04IsolatedStoreAndAgent(t)
	env := struct{ store *store.Store }{st}
	require.NoError(t, env.store.GormDB().Create(&store.Exchange{
		ID: "ex-g04-mx", UserID: "user-a", Name: "Gate G04", ExchangeType: "gate",
		Type: "cex", Enabled: true, AccountKey: "acct-g04-mx", APIKey: "k", SecretKey: "s",
	}).Error)
	tr := &store.Trader{
		ID: "tr-g04-mx", UserID: "user-a", Name: "tr-g04-mx", AIModelID: "m1",
		ExchangeID: "ex-g04-mx", StrategyID: "st-g04", InitialBalance: 100, ScanIntervalMinutes: 3,
	}
	require.NoError(t, env.store.GormDB().Create(tr).Error)

	var mu sync.Mutex
	ctxErrs := []error{}
	require.NoError(t, env.store.GormDB().Callback().Query().Before("gorm:query").Register("test:g04_mxctx", func(tx *gorm.DB) {
		if tx.Statement.Table == "action_proposals" {
			mu.Lock()
			ctxErrs = append(ctxErrs, tx.Statement.Context.Err())
			mu.Unlock()
		}
	}))
	t.Cleanup(func() { _ = env.store.GormDB().Callback().Query().Remove("test:g04_mxctx") })

	callerCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = BuildStartCardMutexWarnings(callerCtx, env.store, "user-a", store.AgentTaskChannelWeb, 0, tr, nil)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, ctxErrs, "expected action_proposals queries inside BuildStartCardMutexWarnings")
	for i, err := range ctxErrs {
		assert.ErrorIs(t, err, context.Canceled, "query #%d context must inherit caller cancellation", i)
	}
	_ = env.store.GormDB().Callback().Query().Remove("test:g04_mxctx")
}
