package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/canonical"
	"nofx/crypto"
	"nofx/manager"
	"nofx/market"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

// uhta24ManualAdapter is a controlled exchange adapter used only by the
// manual-trade acceptance tests. It implements the real Trader and optional
// capability interfaces so tests can assert public outcomes and outbound
// calls without any network access.
type uhta24ManualAdapter struct {
	mu sync.Mutex

	venue       string
	environment string
	accountID   string
	identityErr error

	balance         float64
	balanceReadable bool
	balanceErr      error
	balanceCalls    int
	positions       []map[string]interface{}
	positionsCalls  int
	openOrdersCalls int
	openOrders      []types.OpenOrder
	price           float64

	openCalls          int
	openLongCalls      int
	openShortCalls     int
	openErr            error
	positionsAfterOpen []map[string]interface{}
	openRequests       []types.ProtectedOpenRequest
	verifyErr          error
	verifyCalls        int
	verifyIDs          []string

	closedLongCalls     int
	closedShortCalls    int
	closeQuantities     []float64
	closeErr            error
	closeResult         map[string]interface{}
	positionsAfterClose []map[string]interface{}
	partialCalls        int
	partialErr          error
	partialStatus       types.PartialCloseStatus
	partialResult       types.PartialCloseResult
	updateCalls         int
	updateErr           error
	protection          types.PositionProtection
	sizeCheckCalls      int
	sizeCheckErr        error
	openOrderID         string
	closeOrderID        string
	partialOrderID      string
	protectionAfterOp   *types.PositionProtection
}

func (s *uhta24ManualAdapter) VerifyAccountIdentity(context.Context) (types.AccountIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.identityErr != nil {
		return types.AccountIdentity{}, s.identityErr
	}
	return types.AccountIdentity{Venue: s.venue, Environment: s.environment, AccountID: s.accountID}, nil
}

func (s *uhta24ManualAdapter) GetBalance() (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.balanceCalls++
	if s.balanceErr != nil {
		return nil, s.balanceErr
	}
	if !s.balanceReadable {
		return map[string]interface{}{}, nil
	}
	return map[string]interface{}{
		"totalWalletBalance":    s.balance,
		"totalUnrealizedProfit": 0.0,
		"availableBalance":      s.balance,
		"totalEquity":           s.balance,
	}, nil
}

func (s *uhta24ManualAdapter) GetPositions() ([]map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.positionsCalls++
	out := make([]map[string]interface{}, 0, len(s.positions))
	for _, p := range s.positions {
		cp := make(map[string]interface{}, len(p))
		for k, v := range p {
			cp[k] = v
		}
		out = append(out, cp)
	}
	return out, nil
}

func (s *uhta24ManualAdapter) ClearPositionsCache() {}

func (s *uhta24ManualAdapter) OpenLong(string, float64, int) (map[string]interface{}, error) {
	return map[string]interface{}{"orderId": "plain-long"}, nil
}

func (s *uhta24ManualAdapter) OpenShort(string, float64, int) (map[string]interface{}, error) {
	return map[string]interface{}{"orderId": "plain-short"}, nil
}

func (s *uhta24ManualAdapter) CloseLong(_ string, quantity float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closedLongCalls++
	s.closeQuantities = append(s.closeQuantities, quantity)
	if s.positionsAfterClose != nil {
		s.positions = cloneManualPositions(s.positionsAfterClose)
	}
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	if s.closeResult != nil {
		return s.closeResult, nil
	}
	id := s.closeOrderID
	if id == "" {
		id = "close-long-1"
	}
	return map[string]interface{}{"orderId": id, "status": "FILLED"}, nil
}

func (s *uhta24ManualAdapter) CloseShort(_ string, quantity float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closedShortCalls++
	s.closeQuantities = append(s.closeQuantities, quantity)
	if s.positionsAfterClose != nil {
		s.positions = cloneManualPositions(s.positionsAfterClose)
	}
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	if s.closeResult != nil {
		return s.closeResult, nil
	}
	id := s.closeOrderID
	if id == "" {
		id = "close-short-1"
	}
	return map[string]interface{}{"orderId": id, "status": "FILLED"}, nil
}

func (s *uhta24ManualAdapter) SetLeverage(string, int) error    { return nil }
func (s *uhta24ManualAdapter) SetMarginMode(string, bool) error { return nil }
func (s *uhta24ManualAdapter) GetMarketPrice(string) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.price <= 0 {
		return 1, nil
	}
	return s.price, nil
}
func (s *uhta24ManualAdapter) SetStopLoss(string, string, float64, float64) error   { return nil }
func (s *uhta24ManualAdapter) SetTakeProfit(string, string, float64, float64) error { return nil }
func (s *uhta24ManualAdapter) CancelStopLossOrders(string) error                    { return nil }
func (s *uhta24ManualAdapter) CancelTakeProfitOrders(string) error                  { return nil }
func (s *uhta24ManualAdapter) CancelAllOrders(string) error                         { return nil }
func (s *uhta24ManualAdapter) CancelStopOrders(string) error                        { return nil }
func (s *uhta24ManualAdapter) FormatQuantity(string, float64) (string, error) {
	return "1", nil
}
func (s *uhta24ManualAdapter) GetOrderStatus(string, string) (map[string]interface{}, error) {
	return map[string]interface{}{"status": "FILLED"}, nil
}
func (s *uhta24ManualAdapter) GetClosedPnL(time.Time, int) ([]types.ClosedPnLRecord, error) {
	return nil, nil
}
func (s *uhta24ManualAdapter) GetOpenOrders(string) ([]types.OpenOrder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openOrdersCalls++
	return append([]types.OpenOrder(nil), s.openOrders...), nil
}

func (s *uhta24ManualAdapter) CheckOrderSize(string, float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sizeCheckCalls++
	return s.sizeCheckErr
}

func (s *uhta24ManualAdapter) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	return s.openProtected(req, true)
}

func (s *uhta24ManualAdapter) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	return s.openProtected(req, false)
}

func (s *uhta24ManualAdapter) openProtected(req types.ProtectedOpenRequest, long bool) (types.ProtectedOpenResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openCalls++
	if long {
		s.openLongCalls++
	} else {
		s.openShortCalls++
	}
	s.openRequests = append(s.openRequests, req)
	if s.openErr != nil {
		if s.positionsAfterOpen != nil {
			s.positions = cloneManualPositions(s.positionsAfterOpen)
		}
		return types.ProtectedOpenResult{}, s.openErr
	}
	if s.positionsAfterOpen != nil {
		s.positions = cloneManualPositions(s.positionsAfterOpen)
	}
	id := s.openOrderID
	if id == "" {
		if long {
			id = "open-long-1"
		} else {
			id = "open-short-1"
		}
	}
	qty := req.NotionalUSD / s.marketPriceLocked()
	if s.protectionAfterOp != nil {
		s.protection = *s.protectionAfterOp
	}
	return types.ProtectedOpenResult{
		OrderID: id, Contracts: "1", FillPrice: s.marketPriceLocked(),
		Quantity: qty, Notional: req.NotionalUSD,
		StopLoss: req.StopLoss, TakeProfit: req.TakeProfit,
	}, nil
}

func (s *uhta24ManualAdapter) marketPriceLocked() float64 {
	if s.price <= 0 {
		return 1
	}
	return s.price
}

func (s *uhta24ManualAdapter) VerifyOrderProtection(_ string, orderID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifyCalls++
	s.verifyIDs = append(s.verifyIDs, orderID)
	return s.verifyErr
}

func (s *uhta24ManualAdapter) PositionProtection(string, string) (types.PositionProtection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protection, nil
}

func (s *uhta24ManualAdapter) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updateCalls++
	if s.updateErr != nil {
		return types.ProtectionUpdateResult{}, s.updateErr
	}
	return types.ProtectionUpdateResult{OrderID: "prot-1", NewPrice: req.Price, Kind: req.Kind, Status: "applied"}, nil
}

func (s *uhta24ManualAdapter) PartialCloseStatus(string, string) (types.PartialCloseStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.partialStatus, nil
}

func (s *uhta24ManualAdapter) ClosePartial(req types.PartialCloseRequest) (types.PartialCloseResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partialCalls++
	if s.partialErr != nil {
		return types.PartialCloseResult{}, s.partialErr
	}
	if s.partialResult != (types.PartialCloseResult{}) {
		return s.partialResult, nil
	}
	id := s.partialOrderID
	if id == "" {
		id = "partial-1"
	}
	return types.PartialCloseResult{OrderID: id, Contracts: "1", Remaining: "1", Quantity: 0.001, FillPrice: s.marketPriceLocked()}, nil
}

func cloneManualPositions(in []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(in))
	for _, p := range in {
		cp := make(map[string]interface{}, len(p))
		for k, v := range p {
			cp[k] = v
		}
		out = append(out, cp)
	}
	return out
}

func (s *uhta24ManualAdapter) setBalance(v float64) {
	s.mu.Lock()
	s.balance = v
	s.mu.Unlock()
}

func (s *uhta24ManualAdapter) setPositions(p []map[string]interface{}) {
	s.mu.Lock()
	s.positions = cloneManualPositions(p)
	s.mu.Unlock()
}

func (s *uhta24ManualAdapter) counts() (open, closeLong, closeShort, readOrders, readPositions, balanceReads int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openCalls, s.closedLongCalls, s.closedShortCalls, s.openOrdersCalls, s.positionsCalls, s.balanceCalls
}

type uhta24TestEnv struct {
	agent    *Agent
	store    *store.Store
	manager  *manager.TraderManager
	adapters map[string]*uhta24ManualAdapter
}

func newUHTA24TestEnv(t *testing.T) *uhta24TestEnv {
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

	st, err := store.New(filepath.Join(t.TempDir(), "manual-trade.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tm := manager.NewTraderManager()
	env := &uhta24TestEnv{
		store: st, manager: tm, adapters: map[string]*uhta24ManualAdapter{},
	}
	env.agent = New(tm, st, DefaultConfig(), slog.Default())
	buildTraderExchangeProbe = func(ex *store.Exchange, _ string) (trader.Trader, error) {
		adapter := env.adapters[ex.ID]
		if adapter == nil {
			return nil, errors.New("no controlled adapter for " + ex.ID)
		}
		return adapter, nil
	}
	return env
}

func (e *uhta24TestEnv) addExchange(userID, id, accountID string, equity float64) *uhta24ManualAdapter {
	adapter := &uhta24ManualAdapter{
		venue: "gate", environment: "testnet", accountID: accountID,
		balance: equity, balanceReadable: true, price: 1,
		partialStatus: types.PartialCloseStatus{Supported: true, Contracts: "2", SizeStep: "1"},
	}
	e.adapters[id] = adapter
	return adapter
}

func (e *uhta24TestEnv) createExchange(t *testing.T, userID, id, accountID string, equity float64) *uhta24ManualAdapter {
	t.Helper()
	adapter := e.addExchange(userID, id, accountID, equity)
	require.NoError(t, e.store.GormDB().Create(&store.Exchange{
		ID: id, UserID: userID, Name: "Account " + id, AccountName: accountID,
		ExchangeType: "gate", Type: "cex", Enabled: true,
		APIKey: crypto.EncryptedString("key-" + id), SecretKey: crypto.EncryptedString("secret-" + id),
	}).Error)
	return adapter
}

func uhta24TradeCtx() context.Context {
	return WithSessionPolicy(context.Background(), SessionPolicy{
		Authenticated: true, CanExecuteTrade: true,
	})
}

func uhta24CallExecuteTrade(t *testing.T, a *Agent, ctx context.Context, userID, args string) string {
	t.Helper()
	return a.handleToolCall(ctx, userID, SessionUserIDFromKey(userID), "zh",
		toolCall("call_uhta24_trade", "execute_trade", args))
}

func uhta24CreateProposal(t *testing.T, env *uhta24TestEnv, userID, args string) ActionProposal {
	t.Helper()
	raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), userID, args)
	var pending struct {
		Status   string         `json:"status"`
		Proposal ActionProposal `json:"proposal"`
		Error    string         `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &pending), raw)
	require.Equal(t, "pending_confirmation", pending.Status, "tool result was: %s", raw)
	require.NotEmpty(t, pending.Proposal.ProposalID)
	return pending.Proposal
}

func (e *uhta24TestEnv) createRunningTrader(t *testing.T, userID, traderID, exchangeID string, maxLeverage int, cross bool) {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.RiskControl.BTCETHMaxLeverage = maxLeverage
	cfg.RiskControl.AltcoinMaxLeverage = maxLeverage
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	strategyID := "strategy-" + traderID
	require.NoError(t, e.store.Strategy().Create(&store.Strategy{
		ID: strategyID, UserID: userID, Name: "Strategy " + traderID, Config: string(raw),
	}))
	require.NoError(t, e.store.Trader().Create(&store.Trader{
		ID: traderID, UserID: userID, Name: "Trader " + traderID,
		AIModelID: "model-" + userID, ExchangeID: exchangeID, StrategyID: strategyID,
		InitialBalance: 1000, ScanIntervalMinutes: 5,
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning,
		IsCrossMargin: cross, ShowInCompetition: true,
	}))
}

// AC-01: an ambiguous account selection returns a clarification payload with
// every usable account and creates zero proposals/orders. An explicit
// exchange_id selects that account without consulting any running trader.
func TestUHTA24AC01AccountClarificationAndExplicitSelection(t *testing.T) {
	env := newUHTA24TestEnv(t)
	exA := env.createExchange(t, "user-a", "ex-account-a", "111", 1000)
	exB := env.createExchange(t, "user-a", "ex-account-b", "222", 1000)

	args := `{"action":"open_long","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`
	raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a", args)

	var clarification struct {
		Status       string `json:"status"`
		RequiresPick bool   `json:"requires_account_selection"`
		Message      string `json:"message"`
		Accounts     []struct {
			ExchangeID string `json:"exchange_id"`
		} `json:"accounts"`
	}
	require.NoError(t, jsonUnmarshalString(raw, &clarification), raw)
	assert.Equal(t, "account_clarification_required", clarification.Status)
	assert.True(t, clarification.RequiresPick)
	assert.NotEmpty(t, clarification.Message)
	require.Len(t, clarification.Accounts, 2)
	assert.ElementsMatch(t, []string{"ex-account-a", "ex-account-b"}, []string{
		clarification.Accounts[0].ExchangeID, clarification.Accounts[1].ExchangeID,
	})
	aOpen, _, _, _, _, _ := exA.counts()
	bOpen, _, _, _, _, _ := exB.counts()
	assert.Zero(t, aOpen+bOpen, "account clarification must not create an order")
	_, err := env.store.ActionProposal().LatestPending(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
	require.Error(t, err, "account clarification must not create a trade confirmation card")

	explicit := `{"action":"open_long","exchange_id":"ex-account-b","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`
	raw = uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a", explicit)
	var pending struct {
		Status   string         `json:"status"`
		Proposal ActionProposal `json:"proposal"`
	}
	require.NoError(t, jsonUnmarshalString(raw, &pending), raw)
	require.Equal(t, "pending_confirmation", pending.Status, raw)
	require.Equal(t, ProposalActionTradeExecute, pending.Proposal.ActionKind)
	assert.Equal(t, "BTCUSDT", pending.Proposal.TargetName)
	assert.Equal(t, "ex-account-b", pending.Proposal.ObjectID, "binding targets account B via ObjectID without putting exchange ID into title text")
	aOpen, _, _, _, _, _ = exA.counts()
	bOpen, _, _, _, _, _ = exB.counts()
	assert.Zero(t, aOpen)
	assert.Zero(t, bOpen, "creating the confirmation card must not submit an order")
}

// AC-02: with an autonomous trader running on the same real account, the
// manual trade still requires the persisted trade.execute card, executes once
// through the intent boundary, uses the running trader's risk limits, and
// leaves the trader's qualification untouched.
func TestUHTA24AC02ManualTradeWithRunningTraderUsesIntentOnce(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-running", "333", 1000)
	env.createRunningTrader(t, "user-a", "trader-running", "ex-running", 8, true)

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-running","symbol":"BTCUSDT","quantity":0.01,"leverage":6,"stop_loss":0.9,"take_profit":1.2}`)
	assert.Equal(t, ProposalActionTradeExecute, proposal.ActionKind)
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var spec manualTradeSpec
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))
	assert.Equal(t, "running_trader", spec.RiskSource)
	assert.Equal(t, "trader-running", spec.RiskTraderID)

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err, "deterministic confirm must execute the manual trade")
	assert.NotEmpty(t, res.OperationID)
	assert.Equal(t, store.IntentStageSent, res.Stage)

	open, closeLong, closeShort, _, _, _ := adapter.counts()
	assert.Equal(t, 1, open, "the exchange open must be sent exactly once")
	assert.Zero(t, closeLong+closeShort)
	adapter.mu.Lock()
	require.Len(t, adapter.openRequests, 1)
	req := adapter.openRequests[0]
	adapter.mu.Unlock()
	assert.Equal(t, types.OrderTextManual, req.OrderText)
	assert.Equal(t, 6, req.Leverage)
	assert.Equal(t, 1, adapter.verifyCalls)

	exRow, err := env.store.Exchange().GetByID("user-a", "ex-running")
	require.NoError(t, err)
	intent, err := env.store.ExecutionIntent().GetByAccountAction(exRow.AccountKey, res.OperationID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.Equal(t, res.OperationID, intent.ID)
	assert.Equal(t, res.OperationID, intent.ActionID)
	assert.Equal(t, store.IntentCauseAssistantTrade, intent.Cause)
	assert.Equal(t, store.IntentAuthUserConfirmed, intent.AuthorizationMode)
	assert.Equal(t, store.IntentStageSent, intent.Stage)
	assert.Equal(t, "open-long-1", intent.ExchangeOrderID)

	again, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.True(t, again.AlreadyProcessed)
	assert.Equal(t, res.OperationID, again.OperationID)
	open, _, _, _, _, _ = adapter.counts()
	assert.Equal(t, 1, open, "a repeated confirm must not resend")

	tr, err := env.store.Trader().GetByID("trader-running")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, tr.DesiredState)
	assert.Equal(t, store.TraderRuntimeRunning, tr.RuntimeStatus)
	assert.True(t, tr.IsRunning)
	traders, err := env.store.Trader().List("user-a")
	require.NoError(t, err)
	assert.Len(t, traders, 1, "manual trading must not create another trader")
}

// AC-03 / AC-10: with no trader configured or running, manual open and close
// read live equity/positions, use default risk limits, execute through the
// intent boundary, and never create a trader or scheduler.
func TestUHTA24AC03NoRunnerReadsLiveAccountAndUsesDefaultRisk(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-no-runner", "444", 1000)

	raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a",
		`{"action":"open_long","exchange_id":"ex-no-runner","symbol":"BTCUSDT","quantity":0.01,"leverage":6,"stop_loss":0.9,"take_profit":1.2}`)
	assert.Contains(t, raw, "leverage exceeds configured limit", "no-runner execution must apply default risk limits")
	open, _, _, _, _, _ := adapter.counts()
	assert.Zero(t, open)

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-no-runner","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var spec manualTradeSpec
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))
	assert.Equal(t, "default", spec.RiskSource)
	assert.Equal(t, 1000.0, spec.EquityAtProposal)

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, store.IntentStageSent, res.Stage)
	open, _, _, _, posReads, balReads := adapter.counts()
	assert.Equal(t, 1, open)
	assert.Greater(t, posReads, 0, "no-runner precheck must read real positions")
	assert.Greater(t, balReads, 0, "no-runner precheck must read real-time equity")

	rawBalance := env.agent.toolGetBalance("user-a")
	var balanceView struct {
		Balances []map[string]interface{} `json:"balances"`
	}
	require.NoError(t, json.Unmarshal([]byte(rawBalance), &balanceView), rawBalance)
	foundBalance := false
	for _, item := range balanceView.Balances {
		if item["exchange_id"] == "ex-no-runner" {
			foundBalance = true
			assert.Equal(t, 1000.0, item["total_equity"])
		}
	}
	assert.True(t, foundBalance, "get_balance must show the live no-runner account: %s", rawBalance)

	adapter.setPositions([]map[string]interface{}{
		{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
	})
	rawPositions := env.agent.toolGetPositions("user-a")
	var positionView struct {
		Positions []map[string]interface{} `json:"positions"`
	}
	require.NoError(t, json.Unmarshal([]byte(rawPositions), &positionView), rawPositions)
	foundPosition := false
	for _, item := range positionView.Positions {
		if item["exchange_id"] == "ex-no-runner" && canonical.Symbol(fmt.Sprint(item["symbol"])) == "ETHUSDT" {
			foundPosition = true
		}
	}
	assert.True(t, foundPosition, "get_positions must show the live no-runner position: %s", rawPositions)

	adapter.mu.Lock()
	adapter.positionsAfterClose = []map[string]interface{}{}
	adapter.mu.Unlock()
	closeProposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"close_long","position_side":"long","exchange_id":"ex-no-runner","symbol":"ETHUSDT","quantity":0}`)
	closeRes, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", closeProposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageSent, closeRes.Stage)
	_, closeLong, _, _, _, _ := adapter.counts()
	assert.Equal(t, 1, closeLong)
	adapter.mu.Lock()
	require.Equal(t, []float64{0.25}, adapter.closeQuantities)
	adapter.mu.Unlock()

	traders, err := env.store.Trader().List("user-a")
	require.NoError(t, err)
	assert.Empty(t, traders, "a no-runner manual trade must not create a trader")
	assert.Empty(t, env.manager.GetAllTraders(), "a no-runner manual trade must not create a runtime")
}

// AC-04 / AC-06: at equity 1000, 249 is a normal confirmation, 250 requires
// the explicit large-confirmation option, and 1001 is rejected before a card
// exists with the actual limit in the message. At confirm time, a drop to 200
// or an unreadable balance blocks the order.
func TestUHTA24AC04EquityTiersAndConfirmTimeEquityRecheck(t *testing.T) {
	t.Run("249 normal confirmation", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-tier", "450", 1000)
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"open_long","exchange_id":"ex-tier","symbol":"BTCUSDT","quantity":249,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		require.NotEmpty(t, proposal.Options)
		assert.Equal(t, ProposalOptionConfirm, proposal.Options[0].Key)
		res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, res.Stage)
		open, _, _, _, _, _ := adapter.counts()
		assert.Equal(t, 1, open)
	})

	t.Run("250 requires explicit large confirmation", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-large", "451", 1000)
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"open_long","exchange_id":"ex-large","symbol":"BTCUSDT","quantity":250,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		keys := make([]string, 0, len(proposal.Options))
		for _, option := range proposal.Options {
			keys = append(keys, option.Key)
		}
		assert.Contains(t, keys, "confirm_large")
		assert.NotContains(t, keys, ProposalOptionConfirm)
		row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
		require.NoError(t, err)
		var spec manualTradeSpec
		require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))
		assert.True(t, spec.RequiresLarge)

		_, err = env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalInvalidOption)
		open, _, _, _, _, _ := adapter.counts()
		assert.Zero(t, open, "plain confirm must not execute a large order")

		res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, "confirm_large", "", "zh")
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, res.Stage)
		open, _, _, _, _, _ = adapter.counts()
		assert.Equal(t, 1, open)
	})

	t.Run("1001 rejected before confirmation with the limit", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-over", "452", 1000)
		raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a",
			`{"action":"open_long","exchange_id":"ex-over","symbol":"BTCUSDT","quantity":1001,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		assert.Contains(t, raw, "exceeds hard safety cap")
		assert.Contains(t, raw, "1000")
		open, _, _, _, _, _ := adapter.counts()
		assert.Zero(t, open)
		_, err := env.store.ActionProposal().LatestPending(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
		require.Error(t, err)
	})

	t.Run("equity drop to 200 at confirm blocks the order", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-drop", "453", 1000)
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"open_long","exchange_id":"ex-drop","symbol":"BTCUSDT","quantity":249,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		adapter.setBalance(200)
		_, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalStale)
		open, _, _, _, _, _ := adapter.counts()
		assert.Zero(t, open, "a lower equity at confirm must not reach the exchange")
	})

	t.Run("unreadable equity at confirm blocks the order", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-unreadable", "454", 1000)
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"open_long","exchange_id":"ex-unreadable","symbol":"BTCUSDT","quantity":249,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		adapter.mu.Lock()
		adapter.balanceReadable = false
		adapter.mu.Unlock()
		_, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalStale)
		open, _, _, _, _, _ := adapter.counts()
		assert.Zero(t, open)
	})
}

// AC-05: a manual close made after the confirm-time check but before the send
// edge must terminate the old authorization with zero new close orders. The
// intent is recorded as not_sent and a retry can never resend it.
func TestUHTA24AC05SecondCheckTerminatesChangedPositionWithoutClose(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-second-check", "455", 1000)
	adapter.setPositions([]map[string]interface{}{
		{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
	})
	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"close_long","position_side":"long","exchange_id":"ex-second-check","symbol":"ETHUSDT","quantity":0}`)
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var spec manualTradeSpec
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))

	originalHook := manualTradeBeforeSendCheckHook
	t.Cleanup(func() { manualTradeBeforeSendCheckHook = originalHook })
	var fired bool
	manualTradeBeforeSendCheckHook = func() {
		if fired {
			return
		}
		fired = true
		adapter.setPositions(nil)
	}

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err, "the deterministic confirm should report a business stop honestly")
	assert.True(t, fired)
	assert.Equal(t, store.IntentStageNotSent, res.Stage, "the pre-send check must leave intent not_sent")
	_, closeLong, closeShort, _, _, _ := adapter.counts()
	assert.Zero(t, closeLong+closeShort, "a changed position must not receive a new close order")
	assert.Contains(t, FormatProposalResultText(*res, "zh"), "未发送")

	intent, err := env.store.ExecutionIntent().GetByAccountAction(spec.AccountKey, res.OperationID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.Equal(t, store.IntentStageNotSent, intent.Stage)

	lifecycle, err := env.store.PositionManagement().GetLifecycle(spec.LifecycleID)
	require.NoError(t, err)
	require.NotNil(t, lifecycle)
	assert.NotZero(t, lifecycle.EndAt, "the invalidated lifecycle must be closed honestly")

	again, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, res.OperationID, again.OperationID)
	assert.Equal(t, store.IntentStageNotSent, again.Stage)
	_, closeLong, closeShort, _, _, _ = adapter.counts()
	assert.Zero(t, closeLong+closeShort, "retry after a stopped send must not create a close order")
}

// Ticket 15 handoff: an accepted partial close must not surface as a default
// 500. The deterministic result reports close_incomplete with requested,
// filled, and remaining quantities, and records the observed remainder.
func TestUHTA24CloseIncompleteReturnsStructuredHonestResult(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-incomplete", "464", 1000)
	adapter.setPositions([]map[string]interface{}{
		{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
	})
	adapter.mu.Lock()
	adapter.closeErr = fmt.Errorf("%w: finish_as=ioc left=1", types.ErrCloseIncomplete)
	adapter.positionsAfterClose = []map[string]interface{}{
		{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.1, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
	}
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"close_long","position_side":"long","exchange_id":"ex-incomplete","symbol":"ETHUSDT","quantity":0}`)
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var spec manualTradeSpec
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err, "close_incomplete must be a structured result, not a 500")
	assert.Equal(t, "close_incomplete", res.Stage)
	assert.Contains(t, FormatProposalResultText(*res, "zh"), "未完全平仓")
	assert.Equal(t, 0.25, res.Result["requested_quantity"])
	remaining, ok := res.Result["remaining"].(map[string]any)
	require.True(t, ok, "close_incomplete must carry quantity details: %+v", res.Result)
	assert.Equal(t, 0.1, remaining["remaining_quantity"])
	assert.Equal(t, 0.15, remaining["filled_quantity"])

	_, closeLong, _, _, _, _ := adapter.counts()
	assert.Equal(t, 1, closeLong)
	lc, err := env.store.PositionManagement().GetLifecycle(spec.LifecycleID)
	require.NoError(t, err)
	require.NotNil(t, lc)
	assert.Equal(t, 0.1, lc.Quantity, "the durable lifecycle must reflect the observed remainder")
	assert.Greater(t, lc.Revision, spec.LifecycleRevision)

	again, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, "close_incomplete", again.Stage)
	assert.Equal(t, res.OperationID, again.OperationID)
	_, closeLong, _, _, _, _ = adapter.counts()
	assert.Equal(t, 1, closeLong, "close_incomplete retry must not resend")
}

// Protection invariant: when an accepted protected open cannot verify its
// attached protection, the engine closes the proven same-size position through
// an independent execution intent. This is not the timeout path.
func TestUHTA24ProtectionVerificationFailureClosesThroughIndependentIntent(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-verify", "465", 1000)
	adapter.mu.Lock()
	adapter.verifyErr = errors.New("protection missing")
	adapter.openOrderID = "open-unprotected-1"
	adapter.positionsAfterOpen = []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.01, "entryPrice": 1.0, "markPrice": 1.0, "leverage": 5, "unRealizedProfit": 0.0},
	}
	adapter.positionsAfterClose = []map[string]interface{}{}
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-verify","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, "protection_failed_closed", res.Stage)
	open, closeLong, _, _, _, _ := adapter.counts()
	assert.Equal(t, 1, open)
	assert.Equal(t, 1, closeLong)
	closeView, ok := res.Result["emergency_close"].(map[string]any)
	require.True(t, ok, "emergency close must be reported: %+v", res.Result)
	assert.Equal(t, store.IntentStageSent, closeView["stage"])
	exRow, err := env.store.Exchange().GetByID("user-a", "ex-verify")
	require.NoError(t, err)
	closeIntent, err := env.store.ExecutionIntent().GetByAccountAction(exRow.AccountKey, res.OperationID+":emergency-close")
	require.NoError(t, err)
	require.NotNil(t, closeIntent)
	assert.Equal(t, store.IntentStageSent, closeIntent.Stage)
}

// AC-07: manual intervention invalidates the old lifecycle authorization before
// confirmation. This includes the transaction window after external
// prevalidation, so an old card cannot become a confirmed trade intent.
func TestUHTA24AC07ManualInterventionInvalidatesOldAuthorization(t *testing.T) {
	t.Run("position lifecycle replaced after card creation", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-old-auth", "456", 1000)
		adapter.setPositions([]map[string]interface{}{
			{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
		})
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"close_long","position_side":"long","exchange_id":"ex-old-auth","symbol":"ETHUSDT","quantity":0}`)
		row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
		require.NoError(t, err)
		var spec manualTradeSpec
		require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))
		nowMs := time.Now().UTC().UnixMilli() + 1
		require.NoError(t, env.store.PositionManagement().CloseLifecycle(spec.LifecycleID, nowMs, "manual_close"))
		_, err = env.store.PositionManagement().ObservePosition(
			spec.AccountKey, "ETHUSDT", "long", 0.25, 100, 101, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
		)
		require.NoError(t, err)

		_, err = env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalStale)
		_, closeLong, closeShort, _, _, _ := adapter.counts()
		assert.Zero(t, closeLong+closeShort)
		stored, getErr := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
		require.NoError(t, getErr)
		assert.Equal(t, store.ProposalStatusSuperseded, stored.Status)
	})

	t.Run("manual change in the confirm transaction window", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-tx-window", "457", 1000)
		adapter.setPositions([]map[string]interface{}{
			{"symbol": "ETH_USDT", "side": "long", "positionAmt": 0.25, "entryPrice": 100.0, "markPrice": 101.0, "leverage": 3, "unRealizedProfit": 0.0},
		})
		proposal := uhta24CreateProposal(t, env, "user-a",
			`{"action":"close_long","position_side":"long","exchange_id":"ex-tx-window","symbol":"ETHUSDT","quantity":0}`)
		row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
		require.NoError(t, err)
		var spec manualTradeSpec
		require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))

		originalHook := proposalBeforeConfirmTxHook
		t.Cleanup(func() { proposalBeforeConfirmTxHook = originalHook })
		var fired bool
		proposalBeforeConfirmTxHook = func() {
			if fired {
				return
			}
			fired = true
			nowMs := time.Now().UTC().UnixMilli() + 1
			_, _ = env.store.PositionManagement().ObservePosition(
				spec.AccountKey, "ETHUSDT", "long", 0.3, 100, 101, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
			)
		}

		_, err = env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalStale)
		assert.True(t, fired)
		_, closeLong, closeShort, _, _, _ := adapter.counts()
		assert.Zero(t, closeLong+closeShort)
		stored, getErr := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
		require.NoError(t, getErr)
		assert.Equal(t, store.ProposalStatusSuperseded, stored.Status)
		intent, getErr := env.store.ExecutionIntent().GetByAccountAction(spec.AccountKey, "op_"+proposal.ProposalID[len("prop_"):])
		require.NoError(t, getErr)
		assert.Nil(t, intent, "a stale proposal must not create an execution intent")
	})
}

// AC-08: one stable operation id links the proposal result to the durable
// execution intent, submitted order, and attached protection identifiers.
// Retrying the confirm returns the same id without another exchange write.
func TestUHTA24AC08OperationIDLinksIntentOrderAndProtection(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-link", "458", 1000)
	adapter.mu.Lock()
	adapter.openOrderID = "open-link-77"
	adapter.protectionAfterOp = &types.PositionProtection{
		Status: types.ProtectionStatusBothActive, Known: true, CoverageValid: true,
		StopLoss: 0.9, TakeProfit: 1.2,
		StopLossOrderID: "sl-901", TakeProfitOrderID: "tp-902",
	}
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-link","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.NotEmpty(t, res.OperationID)
	assert.Equal(t, res.OperationID, res.Result["operation_id"])
	assert.Equal(t, "open-link-77", res.Result["order_id"])
	protection, ok := res.Result["protection"].(map[string]any)
	require.True(t, ok, "result must carry a structured protection link: %+v", res.Result)
	assert.Equal(t, "sl-901", protection["stop_loss_order_id"])
	assert.Equal(t, "tp-902", protection["take_profit_order_id"])

	exRow, err := env.store.Exchange().GetByID("user-a", "ex-link")
	require.NoError(t, err)
	intent, err := env.store.ExecutionIntent().GetByAccountAction(exRow.AccountKey, res.OperationID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.Equal(t, res.OperationID, intent.ID)
	assert.Equal(t, res.OperationID, intent.ActionID)
	assert.Equal(t, "open-link-77", intent.ExchangeOrderID)

	again, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.True(t, again.AlreadyProcessed)
	assert.Equal(t, res.OperationID, again.OperationID)
	assert.Equal(t, res.Result["order_id"], again.Result["order_id"])
	open, _, _, _, _, _ := adapter.counts()
	assert.Equal(t, 1, open, "operation id retry must not submit a second order")
}

// AC-08: a manual open records its requested base-asset quantity while risk
// reservation stays in USD, so one full fill reaches confirmed.
func TestUHTA24AC08ManualOpenIntentUsesBaseQuantityForFillReconciliation(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-intent-qty", "466", 1000)
	adapter.mu.Lock()
	adapter.price = 100
	adapter.openOrderID = "open-intent-qty-1"
	adapter.positionsAfterOpen = []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.5, "entryPrice": 100.0, "markPrice": 100.0, "leverage": 5, "unRealizedProfit": 0.0},
	}
	adapter.protectionAfterOp = &types.PositionProtection{
		Status: types.ProtectionStatusBothActive, Known: true, CoverageValid: true,
		StopLoss: 90, TakeProfit: 120,
		StopLossOrderID: "sl-intent-qty-1", TakeProfitOrderID: "tp-intent-qty-1",
	}
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-intent-qty","symbol":"BTCUSDT","quantity":0.5,"leverage":5,"stop_loss":90,"take_profit":120}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, store.IntentStageSent, res.Stage)
	assert.InDelta(t, 0.5, res.Result["quantity"], 1e-12)
	assert.InDelta(t, 50.0, res.Result["estimated_notional"], 1e-12)

	exRow, err := env.store.Exchange().GetByID("user-a", "ex-intent-qty")
	require.NoError(t, err)
	intent, err := env.store.ExecutionIntent().GetByAccountAction(exRow.AccountKey, res.OperationID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.InDelta(t, 0.5, intent.RequestedQuantity, 1e-12,
		"manual open intent must request base-asset quantity, not USD notional")
	assert.InDelta(t, 50.0, intent.RiskReserved, 1e-12,
		"risk reservation must remain in USD notional")

	applied, err := env.store.ExecutionIntent().ReconcileFillAccumulate(
		res.OperationID, "open-intent-qty-1", "trade-intent-qty-1", 0.5, 100, 0.025, "USDT", true,
	)
	require.NoError(t, err)
	assert.True(t, applied)
	confirmed, err := env.store.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	require.NotNil(t, confirmed)
	assert.InDelta(t, 0.5, confirmed.FilledQuantity, 1e-12)
	assert.Equal(t, store.IntentStageConfirmed, confirmed.Stage,
		"one full fill of the requested base quantity must confirm the intent")

	replayed, err := env.store.ExecutionIntent().ReconcileFillAccumulate(
		res.OperationID, "open-intent-qty-1", "trade-intent-qty-1", 0.5, 100, 0.025, "USDT", true,
	)
	require.NoError(t, err)
	assert.False(t, replayed)
	afterReplay, err := env.store.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	require.NotNil(t, afterReplay)
	assert.Equal(t, confirmed, afterReplay, "replaying the same fill must change nothing")
}

// AC-09: after an exchange timeout the system verifies real open orders and
// positions first, records the intent as pending verification, never resends,
// and never issues a blind close.
func TestUHTA24AC09TimeoutVerifiesOrdersAndPositionsWithoutBlindResend(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-timeout", "459", 1000)
	adapter.mu.Lock()
	adapter.openErr = errors.New("request timed out")
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-timeout","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, "pending_verification", res.Stage, "timeout must not be reported as a definite failure")
	open, closeLong, closeShort, readOrders, readPositions, _ := adapter.counts()
	assert.Equal(t, 1, open)
	assert.Greater(t, readOrders, 0, "timeout verification must query real orders")
	assert.Greater(t, readPositions, 0, "timeout verification must query real positions")
	assert.Zero(t, closeLong+closeShort, "timeout verification must not close anything")
	verification, ok := res.Result["verification"].(map[string]any)
	require.True(t, ok, "result must include verification evidence: %+v", res.Result)
	assert.Equal(t, true, verification["orders_readable"])
	assert.Equal(t, true, verification["positions_readable"])
	assert.Equal(t, "unproven", verification["position_attribution"])
	assert.Equal(t, false, verification["resent"])

	again, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, res.OperationID, again.OperationID)
	assert.Equal(t, "pending_verification", again.Stage)
	open, _, _, _, _, _ = adapter.counts()
	assert.Equal(t, 1, open, "a timeout retry must never blind-resend")
}

// AC-11: a protected open timeout that finds a same-side, equal-size
// independent position performs zero emergency closes and zero protective
// modifications.
func TestUHTA24AC11ProtectedOpenTimeoutNeverClosesIndependentSameSidePosition(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-independent", "460", 1000)
	adapter.mu.Lock()
	adapter.openErr = errors.New("request timed out")
	adapter.positionsAfterOpen = []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.01, "entryPrice": 1.0, "markPrice": 1.0, "leverage": 5, "unRealizedProfit": 0.0},
	}
	adapter.mu.Unlock()

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-independent","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, "pending_verification", res.Stage)
	open, closeLong, closeShort, _, readPositions, _ := adapter.counts()
	assert.Equal(t, 1, open, "the timed-out open must not be resent")
	assert.Zero(t, closeLong+closeShort, "the independent same-side position must never be closed")
	assert.Greater(t, readPositions, 0)
	adapter.mu.Lock()
	assert.Zero(t, adapter.updateCalls, "the independent position protection must not be modified")
	adapter.mu.Unlock()
	verification, ok := res.Result["verification"].(map[string]any)
	require.True(t, ok, "result must include independent-position verification: %+v", res.Result)
	assert.Equal(t, "unproven", verification["position_attribution"])
	assert.GreaterOrEqual(t, toFloat(verification["matching_positions"]), float64(1))
}

// AC-12: no implicit route to the sorted first running trader. Multiple
// accounts still require clarification, and an explicit account stays bound to
// that account even when another account has a running trader.
func TestUHTA24AC12NoFirstRunningTraderFallback(t *testing.T) {
	env := newUHTA24TestEnv(t)
	exA := env.createExchange(t, "user-a", "ex-first-runner", "461", 5000)
	exB := env.createExchange(t, "user-a", "ex-explicit", "462", 1000)
	env.createRunningTrader(t, "user-a", "trader-first", "ex-first-runner", 8, true)

	raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a",
		`{"action":"open_long","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	assert.Contains(t, raw, "account_clarification_required", "a running trader must not choose the account")
	aOpen, _, _, _, _, _ := exA.counts()
	bOpen, _, _, _, _, _ := exB.counts()
	assert.Zero(t, aOpen+bOpen)

	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-explicit","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageSent, res.Stage)
	aOpen, _, _, _, _, _ = exA.counts()
	bOpen, _, _, _, _, _ = exB.counts()
	assert.Zero(t, aOpen, "manual trade must not be redirected to the running trader's account")
	assert.Equal(t, 1, bOpen, "the explicit account must be the only exchange write")
}

// AC-13: an assistant stop reply, session clear, or cancel call after the
// trade was accepted must never cancel or rewrite the accepted execution
// intent or submit a compensating exchange order.
func TestUHTA24AC13AssistantStopNeverCancelsAcceptedTrade(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-stop-reply", "463", 1000)
	proposal := uhta24CreateProposal(t, env, "user-a",
		`{"action":"open_long","exchange_id":"ex-stop-reply","symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, store.IntentStageSent, res.Stage)
	exRow, err := env.store.Exchange().GetByID("user-a", "ex-stop-reply")
	require.NoError(t, err)
	intent, err := env.store.ExecutionIntent().GetByAccountAction(exRow.AccountKey, res.OperationID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	require.Equal(t, store.IntentStageSent, intent.Stage)

	_, err = env.agent.CancelProposal(context.Background(), "user-a", proposal.ProposalID, "zh")
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)
	env.agent.advanceProposalSession("user-a")
	_, _ = env.agent.PrepareTurn(context.Background(), "user-a", &ChatRequest{Message: "停止", Lang: "zh"})

	after, err := env.store.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, store.IntentStageSent, after.Stage)
	assert.Equal(t, intent.ExchangeOrderID, after.ExchangeOrderID)
	open, closeLong, closeShort, _, _, _ := adapter.counts()
	assert.Equal(t, 1, open)
	assert.Zero(t, closeLong+closeShort, "assistant stop must never impersonate an order cancellation")
}

func jsonUnmarshalString(raw string, target any) error {
	return json.Unmarshal([]byte(raw), target)
}
