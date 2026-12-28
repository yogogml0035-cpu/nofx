package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

	closedLongCalls   int
	closedShortCalls  int
	closeErr          error
	closeResult       map[string]interface{}
	partialCalls      int
	partialErr        error
	partialStatus     types.PartialCloseStatus
	partialResult     types.PartialCloseResult
	updateCalls       int
	updateErr         error
	protection        types.PositionProtection
	sizeCheckCalls    int
	sizeCheckErr      error
	openOrderID       string
	closeOrderID      string
	partialOrderID    string
	protectionAfterOp *types.PositionProtection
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

func (s *uhta24ManualAdapter) CloseLong(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closedLongCalls++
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

func (s *uhta24ManualAdapter) CloseShort(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closedShortCalls++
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
	assert.Contains(t, pending.Proposal.Title, "ex-account-b")
	aOpen, _, _, _, _, _ = exA.counts()
	bOpen, _, _, _, _, _ = exB.counts()
	assert.Zero(t, aOpen)
	assert.Zero(t, bOpen, "creating the confirmation card must not submit an order")
}

func jsonUnmarshalString(raw string, target any) error {
	return json.Unmarshal([]byte(raw), target)
}
