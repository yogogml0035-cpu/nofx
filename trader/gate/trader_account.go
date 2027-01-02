package gate

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"nofx/trader/types"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

// VerifyAccountIdentity proves which futures funding account this credential
// controls from fresh signed responses: GET /futures/usdt/accounts names the
// account and every entry of GET /futures/usdt/positions must agree. Nothing
// here reads cachedUserID, and the master-account detail endpoint is not a
// proof: a sub-account is identified by its own id or not at all.
func (t *GateTrader) VerifyAccountIdentity(ctx context.Context) (types.AccountIdentity, error) {
	authCtx, cancel := t.signedContext(ctx)
	defer cancel()

	uid, err := t.resolveUserIDFromFuturesAccount(authCtx)
	if err != nil {
		return types.AccountIdentity{}, fmt.Errorf("gate identity: the futures account read did not name a user: %w", err)
	}
	if uid <= 0 {
		return types.AccountIdentity{}, fmt.Errorf("gate identity: the futures account read named user %d", uid)
	}
	positions, _, err := t.client.FuturesApi.ListPositions(authCtx, "usdt", nil)
	if err != nil {
		return types.AccountIdentity{}, fmt.Errorf("gate identity: the positions read failed: %w", err)
	}
	for _, pos := range positions {
		if pos.User <= 0 {
			return types.AccountIdentity{}, fmt.Errorf("gate identity: position %s carries no user", pos.Contract)
		}
		if pos.User != uid {
			return types.AccountIdentity{}, fmt.Errorf("gate identity: position %s user %d disagrees with the account user %d", pos.Contract, pos.User, uid)
		}
	}
	environment := t.endpointEnvironment()
	if environment == "" {
		return types.AccountIdentity{}, errors.New("gate identity: the endpoint environment cannot be confirmed")
	}
	return types.AccountIdentity{
		Venue:       "gate",
		Environment: environment,
		AccountID:   strconv.FormatInt(uid, 10),
	}, nil
}

// endpointEnvironment is the host of the APIv4 base path the signed requests
// actually use. The same account id on another host is another account.
func (t *GateTrader) endpointEnvironment() string {
	basePath := strings.TrimRight(t.client.GetConfig().BasePath, "/")
	if basePath == "" {
		basePath = "https://api.gateio.ws/api/v4"
	}
	parsed, err := url.Parse(basePath)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Host)
}

// balanceCurrency 本金与可用于合约额度的计价币种（钱包总额接口的换算目标、合约的结算币种）
const balanceCurrency = "USDT"

func cloneMap(src map[string]interface{}) map[string]interface{} {
	if src == nil {
		return nil
	}
	dst := make(map[string]interface{}, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func clonePositionMaps(src []map[string]interface{}) []map[string]interface{} {
	if src == nil {
		return nil
	}
	dst := make([]map[string]interface{}, len(src))
	for i, m := range src {
		dst[i] = cloneMap(m)
	}
	return dst
}

// GetBalance 按统一账户的口径取数（计划文档第 5 节）：
//
//	本金           = 钱包总额 total.amount − total.borrowed（不含未实现盈亏，已实现盈亏计入）
//	未实现盈亏     = 钱包总额 total.unrealised_pnl
//	可用于合约的额度 = 合约账户 available
//
// 合约账户的 total 只适用于经典合约账户，统一账户下恒为 0，不能作钱包余额。
// 权益（本金 + 未实现盈亏）由 types.ParseAccountBalance 得出，这里不单独报告。
func (t *GateTrader) GetBalance() (map[string]interface{}, error) {
	// Check cache
	t.balanceCacheMutex.RLock()
	if t.cachedBalance != nil && time.Since(t.balanceCacheTime) < t.cacheDuration {
		cached := cloneMap(t.cachedBalance)
		t.balanceCacheMutex.RUnlock()
		return cached, nil
	}
	t.balanceCacheMutex.RUnlock()

	var (
		wallet      gateapi.TotalBalance
		walletErr   error
		accounts    gateapi.FuturesAccount
		accountsErr error
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		wallet, _, walletErr = t.client.WalletApi.GetTotalBalance(t.ctx, &gateapi.GetTotalBalanceOpts{
			Currency: optional.NewString(balanceCurrency),
		})
	}()
	go func() {
		defer wg.Done()
		accounts, _, accountsErr = t.client.FuturesApi.ListFuturesAccounts(t.ctx, "usdt")
	}()
	wg.Wait()

	if walletErr != nil {
		return nil, fmt.Errorf("failed to get wallet total balance: %w", walletErr)
	}
	if accountsErr != nil {
		return nil, fmt.Errorf("failed to get futures account: %w", accountsErr)
	}

	principal, err := walletPrincipal(&wallet.Total)
	if err != nil {
		return nil, err
	}
	unrealizedPnl, err := parseOptionalRat("total.unrealised_pnl", wallet.Total.UnrealisedPnl)
	if err != nil {
		return nil, err
	}
	available, err := parseOptionalRat("available", accounts.Available)
	if err != nil {
		return nil, err
	}

	result := map[string]interface{}{
		types.BalanceKeyPrincipal:     principal,
		types.BalanceKeyAvailable:     ratFloat(available),
		types.BalanceKeyUnrealizedPnL: ratFloat(unrealizedPnl),
	}

	// Update cache
	t.balanceCacheMutex.Lock()
	t.cachedBalance = cloneMap(result)
	t.balanceCacheTime = time.Now()
	t.balanceCacheMutex.Unlock()

	return result, nil
}

// walletPrincipal 本金 = total.amount − total.borrowed，按精确十进制相减后再转为 float64。
// total.amount 必然存在：缺失或解析失败都报错，不按 0 计——统一账户下它是本金的唯一来源。
// total.borrowed 缺省按 0 计：SDK 文档把这几个字段都标为可选（实测为 0 时仍然返回 "0"，这里是防御性处理）；
// 有值但解析失败即报错。
// 响应的币种带值时必须是请求的币种，否则读数的单位不对。
func walletPrincipal(total *gateapi.AccountBalance) (float64, error) {
	if total.Currency != "" && total.Currency != balanceCurrency {
		return 0, fmt.Errorf("wallet total balance currency is %q, want %q", total.Currency, balanceCurrency)
	}
	amount, err := parseDecimal("total.amount", total.Amount)
	if err != nil {
		return 0, err
	}
	borrowed, err := parseOptionalRat("total.borrowed", total.Borrowed)
	if err != nil {
		return 0, err
	}
	return ratFloat(new(big.Rat).Sub(amount, borrowed)), nil
}

// positionLeverage 从持仓条目读当前杠杆的实际值（计划文档 F12、回撤监控）。
// 优先 lever——官方文档写明它「表示仓位当前杠杆，逐仓和全仓都可以该字段表示，逐步替换
// leverage 与 cross_leverage_limit」（字段原文见 docs/research/gate/gate-leverage-margin-docs.md）；读不到再按
// 同模式旧字段兜底（逐仓 leverage、全仓 cross_leverage_limit）；都读不到按 0（不可用）计。
// 持仓列表是展示与监控读数路径，不是下单风险路径：杠杆读不出不让整条查询失败
// （设置路径的严格互证语义见 marginSettingsFromPosition），监控侧对不可用值按 F12 回落 10 倍。
func positionLeverage(position *gateapi.Position) float64 {
	if lev, err := positiveIntField("lever", position.Lever); err == nil {
		return float64(lev)
	}
	field, raw := "leverage", position.Leverage
	if position.PosMarginMode == marginModeCross {
		field, raw = "cross_leverage_limit", position.CrossLeverageLimit
	}
	if lev, err := positiveIntField(field, raw); err == nil {
		return float64(lev)
	}
	return 0
}

// GetPositions retrieves all open positions
func (t *GateTrader) GetPositions() ([]map[string]interface{}, error) {
	// Check cache
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cached := clonePositionMaps(t.cachedPositions)
		t.positionsCacheMutex.RUnlock()
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()

	// Fetch from API
	positions, _, err := t.client.FuturesApi.ListPositions(t.ctx, "usdt", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	var result []map[string]interface{}
	for _, pos := range positions {
		size, err := parseDecimal("position size", pos.Size)
		if err != nil {
			return nil, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		if size.Sign() == 0 {
			continue // Skip empty positions
		}

		entryPrice, err := parseRequiredSize("entry price", pos.EntryPrice)
		if err != nil {
			return nil, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		if entryPrice <= 0 {
			return nil, fmt.Errorf("position %s has invalid non-positive entry price %q", pos.Contract, pos.EntryPrice)
		}
		markPrice, err := parseRequiredSize("mark price", pos.MarkPrice)
		if err != nil {
			return nil, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		if markPrice <= 0 {
			return nil, fmt.Errorf("position %s has invalid non-positive mark price %q", pos.Contract, pos.MarkPrice)
		}
		// 强平价与未实现盈亏在部分仓位形态下会缺省（空串=0），但非空值必须能解析，不能静默落成 0。
		liqPrice, err := parseOptionalSize("liquidation price", pos.LiqPrice)
		if err != nil {
			return nil, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		unrealizedPnl, err := parseOptionalSize("unrealized pnl", pos.UnrealisedPnl)
		if err != nil {
			return nil, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		leverage := positionLeverage(&pos)

		// Gate 返回的持仓张数换算为标的币数量：元数据经 GetContractSpec 精确解析，
		// 失败即报错，不再回落 multiplier=1（猜测值）
		spec, err := t.GetContractSpec(pos.Contract)
		if err != nil {
			return nil, fmt.Errorf("failed to get contract info for %s: %w", pos.Contract, err)
		}
		positionAmt := spec.contractQuantity(new(big.Rat).Abs(size))
		ot := pos.OpenTime
		if ot > 0 && ot < 1_000_000_000_000 {
			ot *= 1000
		}

		// Determine side based on position size
		side := "long"
		if size.Sign() < 0 {
			side = "short"
		}

		item := map[string]interface{}{
			"symbol":           pos.Contract,
			"positionAmt":      positionAmt,
			"entryPrice":       entryPrice,
			"markPrice":        markPrice,
			"unRealizedProfit": unrealizedPnl,
			"leverage":         leverage,
			"liquidationPrice": liqPrice,
			"side":             side,
		}
		if ot > 0 {
			item["openTime"] = ot
		}
		result = append(result, item)
	}

	// Update cache
	t.positionsCacheMutex.Lock()
	t.cachedPositions = clonePositionMaps(result)
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()

	return result, nil
}

// GetClosedPnL retrieves closed position PnL records
func (t *GateTrader) GetClosedPnL(startTime time.Time, limit int) ([]types.ClosedPnLRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}

	opts := &gateapi.ListPositionCloseOpts{
		Limit: optional.NewInt32(int32(limit)),
		From:  optional.NewInt64(startTime.Unix()),
	}

	closedPositions, _, err := t.client.FuturesApi.ListPositionClose(t.ctx, "usdt", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to get closed positions: %w", err)
	}

	records := make([]types.ClosedPnLRecord, 0, len(closedPositions))
	for _, pos := range closedPositions {
		pnl, _ := strconv.ParseFloat(pos.Pnl, 64)

		record := types.ClosedPnLRecord{
			Symbol:      t.revertSymbol(pos.Contract),
			Side:        pos.Side,
			RealizedPnL: pnl,
			ExitTime:    time.Unix(int64(pos.Time), 0).UTC(),
			CloseType:   "unknown",
		}

		records = append(records, record)
	}

	return records, nil
}

const (
	contractFeeCacheTTL         = 10 * time.Minute
	contractFeeFallbackCacheTTL = 2 * time.Minute
	defaultGateTakerFeeRate     = 0.0005
	defaultGateMakerFeeRate     = 0.0002
)

// GetContractFee returns the account's live futures taker/maker fee rates from
// Gate API v4 GET /futures/usdt/fee (cached 10m per contract), gracefully falling
// back to ContractSpec.TakerFeeRate / VIP0 defaults when the fee endpoint is unavailable.
func (t *GateTrader) GetContractFee(symbol string) (float64, float64, error) {
	contract := t.convertSymbol(symbol)
	if contract == "" {
		return defaultGateTakerFeeRate, defaultGateMakerFeeRate, nil
	}

	t.feeCacheMu.RLock()
	if entry, ok := t.feeCache[contract]; ok && time.Since(entry.fetchedAt) < entry.ttl {
		t.feeCacheMu.RUnlock()
		return entry.taker, entry.maker, nil
	}
	t.feeCacheMu.RUnlock()

	var taker, maker float64
	ttl := contractFeeCacheTTL
	fees, _, err := t.client.FuturesApi.GetFuturesFee(t.ctx, "usdt", &gateapi.GetFuturesFeeOpts{
		Contract: optional.NewString(contract),
	})
	if err == nil && len(fees) > 0 {
		feeEntry, ok := fees[contract]
		if !ok {
			for _, v := range fees {
				feeEntry = v
				ok = true
				break
			}
		}
		if ok {
			if v, parseErr := strconv.ParseFloat(feeEntry.TakerFee, 64); parseErr == nil && v >= 0 && v < 0.05 {
				taker = v
			}
			if v, parseErr := strconv.ParseFloat(feeEntry.MakerFee, 64); parseErr == nil && v >= -0.01 && v < 0.05 {
				maker = v
			}
		}
	}

	if taker <= 0 {
		ttl = contractFeeFallbackCacheTTL
		if spec, specErr := t.GetContractSpec(contract); specErr == nil && spec.TakerFeeRate > 0 {
			taker = spec.TakerFeeRate
			if maker == 0 && spec.MakerFeeRate != 0 {
				maker = spec.MakerFeeRate
			}
		}
	}
	if taker <= 0 {
		taker = defaultGateTakerFeeRate
	}
	if maker == 0 {
		maker = defaultGateMakerFeeRate
	}

	t.feeCacheMu.Lock()
	if t.feeCache == nil {
		t.feeCache = make(map[string]cachedContractFee)
	}
	t.feeCache[contract] = cachedContractFee{
		taker:     taker,
		maker:     maker,
		fetchedAt: time.Now(),
		ttl:       ttl,
	}
	t.feeCacheMu.Unlock()
	return taker, maker, nil
}
