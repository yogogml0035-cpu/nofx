package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"log/slog"
	"nofx/crypto"
	"nofx/manager"
	"nofx/market"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type t06OrderAdapter struct {
	*uhta24ManualAdapter
	closeCalls atomic.Int32
	onClose    func()
}

func (t *t06OrderAdapter) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	t.closeCalls.Add(1)
	if t.onClose != nil {
		t.onClose()
	}
	return t.uhta24ManualAdapter.CloseLong(symbol, quantity)
}
func openT06TradeDualDB(t *testing.T, tag string, fn func(t *testing.T, primary, peer *store.Store)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "t06-trade.db")
		st1, err := store.New(dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		gdb2, err := store.InitGorm(dbPath)
		require.NoError(t, err)
		st2, err := store.NewFromGorm(gdb2)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		fn(t, st1, st2)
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
		suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		isoDB := baseCfg.DBName + "_t06t_" + suffix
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
		st1, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		st2, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		fn(t, st1, st2)
	})
}
func setupT06TradeAgents(t *testing.T, primary, peer *store.Store) (a1, a2 *Agent, adapter *t06OrderAdapter, exID, accountKey string) {
	t.Helper()
	t.Setenv("NOFX_EXECUTION_VOLUME", "")
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	prevProbe := buildTraderExchangeProbe
	prevDetail := assistantGetContractDetail
	t.Cleanup(func() {
		buildTraderExchangeProbe = prevProbe
		assistantGetContractDetail = prevDetail
	})
	assistantGetContractDetail = func(context.Context, string) (*market.GateContractDetail, error) {
		return nil, errors.New("offline contract preview disabled")
	}
	exID = "ex-t06-trade"
	accountKey = "acct-t06-trade"
	require.NoError(t, primary.GormDB().Create(&store.Exchange{
		ID: exID, UserID: "user-a", Name: "T06 Trade", AccountName: "T06 Trade",
		ExchangeType: "gate", Type: "cex", Enabled: true, AccountKey: accountKey,
		APIKey: crypto.EncryptedString("key-t06"), SecretKey: crypto.EncryptedString("secret-t06"),
	}).Error)
	baseAdapter := &uhta24ManualAdapter{
		venue: "gate", environment: "testnet", accountID: accountKey,
		balance: 1000, balanceReadable: true, price: 101,
		partialStatus: types.PartialCloseStatus{Supported: true, Contracts: "2", SizeStep: "0.01"},
		positions: []map[string]interface{}{
			{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
		},
		positionsAfterClose: []map[string]interface{}{},
	}
	adapter = &t06OrderAdapter{uhta24ManualAdapter: baseAdapter}
	buildTraderExchangeProbe = func(_ *store.Exchange, _ string) (trader.Trader, error) {
		return adapter, nil
	}
	a1 = New(manager.NewTraderManager(), primary, DefaultConfig(), slog.Default())
	a2 = New(manager.NewTraderManager(), peer, DefaultConfig(), slog.Default())
	return a1, a2, adapter, exID, accountKey
}
func t06CreateCloseProposal(t *testing.T, a *Agent, exID string) ActionProposal {
	t.Helper()
	args := fmt.Sprintf(`{"action":"close_long","position_side":"long","exchange_id":%q,"symbol":"ETHUSDT","quantity":0}`, exID)
	raw := a.handleToolCall(uhta24TradeCtx(), "user-a", SessionUserIDFromKey("user-a"), "zh",
		toolCall("call_t06_close", "execute_trade", args))
	var parsed struct {
		Status   string         `json:"status"`
		Proposal ActionProposal `json:"proposal"`
		Error    string         `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed), raw)
	require.Equal(t, "pending_confirmation", parsed.Status, "tool result: %s", raw)
	require.NotEmpty(t, parsed.Proposal.ProposalID)
	return parsed.Proposal
}
func TestT06TradeTwoPhaseOrderAndNoReentryDualDB(t *testing.T) {
	openT06TradeDualDB(t, "twophase", func(t *testing.T, primary, peer *store.Store) {
		a1, _, adapter, exID, accountKey := setupT06TradeAgents(t, primary, peer)
		card := t06CreateCloseProposal(t, a1, exID)
		statusAtPreSend := ""
		intentStageAtPreSend := ""
		manualTradeBeforeSendCheckHook = func() {
			row, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
			if err == nil {
				statusAtPreSend = row.Status
				intent, ierr := peer.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
				if ierr == nil && intent != nil {
					intentStageAtPreSend = intent.Stage
				}
			}
		}
		defer func() { manualTradeBeforeSendCheckHook = nil }()
		res, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err, "trade confirm must succeed")
		require.NotNil(t, res)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		assert.Equal(t, store.IntentStageSent, res.Stage)
		assert.Equal(t, store.ProposalStatusExecuting, statusAtPreSend,
			"proposal must already be in executing (TX1 committed) before exchange send; got %s", statusAtPreSend)
		assert.Contains(t, []string{store.IntentStagePrepared, store.IntentStageDispatching}, intentStageAtPreSend,
			"unique ExecutionIntent must already exist in DB before exchange send")
		finalRow, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, finalRow.Status)
		dec, err := finalRow.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, dec.Stage)
		assert.Equal(t, manualOperationID(card.ProposalID), dec.OperationID)
		intent, err := peer.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, intent)
		assert.Equal(t, store.IntentStageSent, intent.Stage)
		again, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.True(t, again.AlreadyProcessed)
		assert.Equal(t, int32(1), adapter.closeCalls.Load(), "repeat confirm must never send a second exchange order")
	})
}
func TestT06TradeCrashAfterTX1BeforeSendDualDB(t *testing.T) {
	openT06TradeDualDB(t, "crashaftertx1", func(t *testing.T, primary, peer *store.Store) {
		a1, a2, adapter, exID, accountKey := setupT06TradeAgents(t, primary, peer)
		card := t06CreateCloseProposal(t, a1, exID)
		proposalAfterClaimBeforeCoordinatorHook = func(_ string, _ string) {
			panic("simulated crash after TX1 commit")
		}
		defer func() { proposalAfterClaimBeforeCoordinatorHook = nil }()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_, _ = a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		}()
		proposalAfterClaimBeforeCoordinatorHook = nil
		require.NotNil(t, recovered, "fault must trigger after TX1 commit (proves trade used TX1 ClaimExecuting)")
		assert.Equal(t, int32(0), adapter.closeCalls.Load(), "crash before coordinator must send zero orders")
		rawRow, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusExecuting, rawRow.Status, "TX1 committed executing state must be durable across crash")
		intent, err := peer.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, intent, "TX1 must have prepared a unique ExecutionIntent atomically")
		assert.Equal(t, store.IntentStagePrepared, intent.Stage)
		gotCard, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusFailed, gotCard.Status, "orphaned executing+prepared card must reconcile to failed, never confirmed")
		stored, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusFailed, stored.Status)
		dec, err := stored.DecodeResult()
		require.NoError(t, err)
		assert.Contains(t, []string{store.IntentStageNotSent, store.IntentStageFailed}, dec.Stage, "reconciled stage must be not_sent/failed, got %s", dec.Stage)
		reconciledIntent, err := peer.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, reconciledIntent)
		assert.Contains(t, []string{store.IntentStageNotSent, store.IntentStageFailed}, reconciledIntent.Stage)
		retryRes, retryErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		if retryRes != nil {
			assert.NotEqual(t, ProposalStatusConfirmed, retryRes.Status)
			assert.Contains(t, []string{store.IntentStageNotSent, store.IntentStageFailed}, retryRes.Stage)
		} else {
			require.Error(t, retryErr)
		}
		assert.Equal(t, int32(0), adapter.closeCalls.Load(), "crash + readback + retry must result in ZERO exchange orders")
	})
}
func TestT06TradeHTTPCancelDuringExchangeRoundTripDualDB(t *testing.T) {
	openT06TradeDualDB(t, "ctxcancel", func(t *testing.T, primary, peer *store.Store) {
		a1, a2, adapter, exID, accountKey := setupT06TradeAgents(t, primary, peer)
		card := t06CreateCloseProposal(t, a1, exID)
		inFlight := make(chan struct{})
		release := make(chan struct{})
		adapter.onClose = func() {
			close(inFlight)
			select {
			case <-release:
			case <-time.After(8 * time.Second):
			}
		}
		ctx, cancel := context.WithCancel(uhta24TradeCtx())
		defer cancel()
		type outcome struct {
			res *ProposalExecutionResult
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			res, err := a1.ConfirmProposal(ctx, "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			done <- outcome{res: res, err: err}
		}()
		select {
		case <-inFlight:
		case <-time.After(10 * time.Second):
			t.Fatal("exchange round-trip did not start within timeout")
		}
		cancel()
		close(release)
		var out outcome
		select {
		case out = <-done:
		case <-time.After(12 * time.Second):
			t.Fatal("ConfirmProposal did not finish after exchange response")
		}
		require.NoError(t, out.err, "TX2 FinalizeExecuting must persist real outcome despite cancelled client ctx")
		require.NotNil(t, out.res)
		assert.Equal(t, ProposalStatusConfirmed, out.res.Status)
		assert.Equal(t, store.IntentStageSent, out.res.Stage, "exchange accepted after release must report sent, never stuck prepared")
		row2, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, row2.Status)
		dec2, err := row2.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, dec2.Stage, "persisted action_proposals.result must not stay stuck at prepared")
		intent2, err := peer.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, intent2)
		assert.Equal(t, store.IntentStageSent, intent2.Stage)
		assert.Equal(t, intent2.ID, dec2.OperationID)
		again, err := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.True(t, again.AlreadyProcessed)
		assert.Equal(t, store.IntentStageSent, again.Stage)
		assert.Equal(t, int32(1), adapter.closeCalls.Load(), "exchange order write count must be exactly 1, never 2")
	})
}
func TestT06TradePendingVerificationReadbackJoinsLiveIntentDualDB(t *testing.T) {
	openT06TradeDualDB(t, "pendingjoin", func(t *testing.T, primary, peer *store.Store) {
		a1, a2, adapter, exID, accountKey := setupT06TradeAgents(t, primary, peer)
		adapter.mu.Lock()
		adapter.closeErr = errors.New("request timed out")
		adapter.mu.Unlock()
		card := t06CreateCloseProposal(t, a1, exID)
		res, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, "pending_verification", res.Stage)
		assert.NotContains(t, FormatProposalResultText(*res, "zh"), "已成交", "pending_verification must never claim filled")
		intent, err := primary.ExecutionIntent().GetByAccountAction(accountKey, manualOperationID(card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, intent)
		require.NoError(t, primary.ExecutionIntent().MarkSent(intent.ID, "ex-order-later"))
		again, err := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.True(t, again.AlreadyProcessed)
		assert.Equal(t, store.IntentStageSent, again.Stage, "read-back must join live execution_intents and override stale pending_verification snapshot")
		assert.Equal(t, int32(1), adapter.closeCalls.Load())
	})
}

type t06FakeTradeExec struct {
	prepareCalls  atomic.Int32
	dispatchCalls atomic.Int32
}

func (f *t06FakeTradeExec) ExecuteTradeProposal(ctx context.Context, tx *gorm.DB, p *store.ActionProposal, _ string) (store.ProposalResult, error) {
	f.prepareCalls.Add(1)
	opID := manualOperationID(p.ID)
	_, _, err := store.NewExecutionIntentStore(tx).PrepareTx(tx, &store.ExecutionIntent{
		ID: opID, ActionID: opID, AccountKey: "acct-fake-t06", UserID: p.UserID,
		Action: "open_long", Symbol: "BTCUSDT", Side: "LONG", AuthorizationMode: store.IntentAuthUserConfirmed,
	})
	return store.ProposalResult{OperationID: opID, Stage: store.IntentStagePrepared, RefreshScopes: tradeRefreshScopes()}, err
}
func (f *t06FakeTradeExec) DispatchTradeProposal(_ context.Context, _ string, row *store.ActionProposal) (store.ProposalResult, error) {
	f.dispatchCalls.Add(1)
	opID := manualOperationID(row.ID)
	return store.ProposalResult{
		OperationID: opID, Stage: store.IntentStageSent, RefreshScopes: tradeRefreshScopes(),
		Payload: map[string]any{"stage": store.IntentStageSent, "order_id": "fake-ord-1"},
	}, nil
}
func TestT06TradeConfirmedNeverRedispatches(t *testing.T) {
	env := newProposalTestEnv(t)
	fake := &t06FakeTradeExec{}
	env.agent.SetTradeProposalExecutor(fake)
	gen, err := env.store.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	card, err := env.agent.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
		TaskID: "", SessionGeneration: generationPtr(gen), ObjectType: "trade", ArgsJSON: `{"action":"open_long"}`,
	}, ActionProposal{
		ActionKind: ProposalActionTradeExecute, TargetName: "open", Options: defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)
	ctx := uhta24TradeCtx()
	res, err := env.agent.ConfirmProposal(ctx, "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusConfirmed, res.Status)
	again, err := env.agent.ConfirmProposal(ctx, "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.True(t, again.AlreadyProcessed)
	assert.Equal(t, res.OperationID, again.OperationID)
	assert.Equal(t, int32(1), fake.dispatchCalls.Load(), "confirmed card repeat confirm must NEVER re-enter DispatchTradeProposal")
	assert.Equal(t, int32(1), fake.prepareCalls.Load(), "TX1 prepare must run once")
}
