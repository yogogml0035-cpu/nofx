package agent

import (
	"context"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func openT06TelegramDualStore(t *testing.T, tag string, fn func(t *testing.T, st *store.Store)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		st, err := store.New(t.TempDir() + "/tg-t06.db")
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		host := os.Getenv("NOFX_TEST_PG_HOST")
		if host == "" {
			t.Skip("NOFX_TEST_PG_HOST not set")
		}
		port := 5432
		if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
			port = p
		}
		baseCfg := store.DBConfig{
			Type: store.DBTypePostgres, Host: host, Port: port,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
		}
		isoDB := baseCfg.DBName + "_t06tg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		adminGDB, err := store.InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := store.NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		cfg := baseCfg
		cfg.DBName = isoDB
		st, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
}
func newT06TelegramManager(t *testing.T, st *store.Store, llm *mockLLM, opts ...ManagerOption) *Manager {
	t.Helper()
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
	allOpts := append([]ManagerOption{
		WithStore(st),
		WithBotSelfID(testBotSelfID),
		WithLangFunc(func() string { return "zh" }),
		WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
			return 1000, 1000, 100000, nil
		}),
	}, opts...)
	mgr := NewManager(0, "tok", "alice@example.com", "user-a", mockGetLLM(llm), allOpts...)
	SetTaskSubmitterFactory(func(a *Agent) TaskSubmitter {
		return newTestHarnessSubmitter(t, a)
	})
	t.Cleanup(func() { SetTaskSubmitterFactory(nil) })
	return mgr
}
func t06DraftTradeCard(t *testing.T, mgr *Manager, llm *mockLLM) nofxiagent.ActionProposal {
	t.Helper()
	llm.responses = []*mcp.LLMResponse{
		fnCall("t1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		textReply("确认卡已生成。"),
	}
	llm.calls = 0
	out := mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 100U", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	return out.DraftedProposals[0]
}
func TestT06TelegramTradeSentStageAndSingleDispatchDualDB(t *testing.T) {
	openT06TelegramDualStore(t, "tgsent", func(t *testing.T, st *store.Store) {
		func() {
			var tradeCalls atomic.Int32
			llm := &mockLLM{}
			mgr := newT06TelegramManager(t, st, llm,
				WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
					tradeCalls.Add(1)
					return map[string]any{"stage": "sent", "order_id": "ord-tg-1"}, nil
				})))
			card := t06DraftTradeCard(t, mgr, llm)
			msg, outcome, err := mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.NoError(t, err, "confirm failed: msg=%s", msg)
			require.NotNil(t, outcome)
			stored, getErr := st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
			require.NoError(t, getErr)
			assert.Equal(t, store.ProposalStatusConfirmed, stored.Status)
			dec, decErr := stored.DecodeResult()
			require.NoError(t, decErr)
			assert.Equal(t, store.IntentStageSent, dec.Stage, "TX2 must persist real coordinator stage, not hardcoded 'submitted'")
			require.NotEmpty(t, dec.OperationID, "TX2 result must carry operation_id linked to intent")
			intent, iErr := st.ExecutionIntent().GetByAccountAction("acct-gate-1", dec.OperationID)
			require.NoError(t, iErr)
			require.NotNil(t, intent, "TX1 must create the unique ExecutionIntent atomically with ClaimExecuting")
			assert.Equal(t, manualOperationIDForTest(card.ProposalID), dec.OperationID)
			againMsg, againOutcome, againErr := mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.NoError(t, againErr)
			require.NotNil(t, againOutcome)
			_ = againMsg
			assert.True(t, againOutcome.Result.AlreadyProcessed)
			assert.Equal(t, nofxiagent.ProposalStatusConfirmed, againOutcome.Result.Status)
			assert.Equal(t, int32(1), tradeCalls.Load(), "repeat confirm on Telegram must not dispatch twice")
		}()
	})
}
func TestT06TelegramTradeNotSentAndFailedIdempotencyDualDB(t *testing.T) {
	openT06TelegramDualStore(t, "tgnotsent", func(t *testing.T, st *store.Store) {
		func() {
			var tradeCalls atomic.Int32
			llm := &mockLLM{}
			mgr := newT06TelegramManager(t, st, llm,
				WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
					tradeCalls.Add(1)
					return map[string]any{"stage": "not_sent", "error": "detail-not_sent"}, nil
				})))
			card := t06DraftTradeCard(t, mgr, llm)
			_, outcome, err := mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.Error(t, err)
			assert.Nil(t, outcome)
			stored, getErr := st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
			require.NoError(t, getErr)
			assert.Equal(t, store.ProposalStatusFailed, stored.Status)
			dec, _ := stored.DecodeResult()
			assert.Equal(t, "not_sent", dec.Stage, "stored failed result must preserve real intent stage not_sent")
			intent, iErr := st.ExecutionIntent().GetByAccountAction("acct-gate-1", dec.OperationID)
			require.NoError(t, iErr)
			require.NotNil(t, intent, "TX1 Prepare must have persisted ExecutionIntent even when trade executor mock does not write intents")

			_, repeatOutcome, repeatErr := mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.NoError(t, repeatErr, "Telegram repeat confirm on failed card must be idempotent, not ErrProposalAlreadyResolved")
			require.NotNil(t, repeatOutcome)
			assert.Equal(t, nofxiagent.ProposalStatusFailed, repeatOutcome.Result.Status)
			assert.True(t, repeatOutcome.Result.AlreadyProcessed)
			assert.Equal(t, tradeCalls.Load(), int32(1), "repeat confirm must cause zero new trade executor calls")

			a, _ := mgr.getOrCreate(1001)
			directOutcome, directErr := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.NoError(t, directErr)
			require.NotNil(t, directOutcome)
			assert.Equal(t, nofxiagent.ProposalStatusFailed, directOutcome.Result.Status)
			assert.True(t, directOutcome.Result.AlreadyProcessed)
			assert.Equal(t, tradeCalls.Load(), int32(1))
		}()
	})
}
func manualOperationIDForTest(proposalID string) string {
	return "op_" + strings.TrimPrefix(proposalID, "prop_")
}
func TestT06TelegramExecutingConcurrentConfirmAndCancelRejectedPromptly(t *testing.T) {
	openT06TelegramDualStore(t, "tgexec", func(t *testing.T, st *store.Store) {
		started := make(chan struct{})
		release := make(chan struct{})
		llm := &mockLLM{}
		mgr := newT06TelegramManager(t, st, llm,
			WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
				close(started)
				select {
				case <-release:
				case <-time.After(5 * time.Second):
				}
				return map[string]any{"stage": "sent"}, nil
			})))
		card := t06DraftTradeCard(t, mgr, llm)
		a, _ := mgr.getOrCreate(1001)
		type firstOut struct {
			err error
		}
		firstDone := make(chan firstOut, 1)
		go func() {
			_, err := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			firstDone <- firstOut{err: err}
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("coordinator did not start")
		}
		type concRes struct {
			err error
		}
		confCh := make(chan concRes, 1)
		cancCh := make(chan concRes, 1)
		go func() {
			_, err := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			confCh <- concRes{err: err}
		}()
		go func() {
			_, err := a.CancelProposal(context.Background(), "user-a", 1001, card.ProposalID, "zh", tgTestAuth(st, 1001, card.ProposalID))
			cancCh <- concRes{err: err}
		}()
		for _, ch := range []<-chan concRes{confCh, cancCh} {
			select {
			case r := <-ch:
				require.ErrorIs(t, r.err, store.ErrProposalAlreadyResolved, "concurrent action during executing must return ErrProposalAlreadyResolved promptly")
			case <-time.After(3 * time.Second):
				t.Fatal("concurrent confirm/cancel blocked on executing card instead of returning promptly")
			}
		}
		close(release)
		select {
		case r := <-firstDone:
			require.NoError(t, r.err)
		case <-time.After(5 * time.Second):
			t.Fatal("first confirm did not finish")
		}
		stored, err := st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, stored.Status)
	})
}
