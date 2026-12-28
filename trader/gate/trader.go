package gate

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"nofx/trader/types"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gate/gateapi-go/v7"
)

// GateTrader implements types.Trader interface for Gate.io Futures
type GateTrader struct {
	apiKey    string
	secretKey string
	client    *gateapi.APIClient
	ctx       context.Context

	// Cache fields
	cachedBalance       map[string]interface{}
	balanceCacheTime    time.Time
	balanceCacheMutex   sync.RWMutex
	cachedPositions     []map[string]interface{}
	positionsCacheTime  time.Time
	positionsCacheMutex sync.RWMutex
	cacheDuration       time.Duration
	contractSpecs       contractSpecCache
	cachedUserID        string
	userIDMu            sync.Mutex
	amendUnsupportedAt  time.Time
	amendUnsupportedMu  sync.Mutex
	feeCache            map[string]cachedContractFee
	feeCacheMu          sync.RWMutex
	wsURL               string // optional override for tests; defaults to Gate Futures USDT WS v4
	authority           *writeGuard
	runRefMu            sync.RWMutex
	runID               int64
	strategyVersion     int64
	protectionStages    ProtectionStageRecorder
}

// SetRunReference stamps every order the background sync records with the run
// batch and adopted strategy version that produced it.
func (t *GateTrader) SetRunReference(runID, strategyVersion int64) {
	t.runRefMu.Lock()
	t.runID, t.strategyVersion = runID, strategyVersion
	t.runRefMu.Unlock()
}

type cachedContractFee struct {
	taker     float64
	maker     float64
	fetchedAt time.Time
	ttl       time.Duration
}

// parseRequiredSize 解析 Gate 必然返回的数量字段（SDK 以字符串给出，小数张合约带小数部分）
func parseRequiredSize(field, raw string) (float64, error) {
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", field, raw, err)
	}
	return v, nil
}

// parseOptionalSize 解析 Gate 在数值为 0 时不返回的数量字段，缺省按 0 计
func parseOptionalSize(field, raw string) (float64, error) {
	if raw == "" {
		return 0, nil
	}
	return parseRequiredSize(field, raw)
}

// parseOptionalRat 同 parseOptionalSize，但保留精确十进制值
func parseOptionalRat(field, raw string) (*big.Rat, error) {
	if raw == "" {
		return big.NewRat(0, 1), nil
	}
	return parseDecimal(field, raw)
}

// NewGateTrader creates a new Gate trader instance
func NewGateTrader(apiKey, secretKey string) *GateTrader {
	config := gateapi.NewConfiguration()
	// An egress proxy or test harness can point the adapter at another APIv4 host.
	if basePath := os.Getenv("GATE_API_BASE_PATH"); basePath != "" {
		config.BasePath = basePath
	}
	config.AddDefaultHeader("X-Gate-Channel-Id", "nofx")
	config.AddDefaultHeader("X-Gate-Size-Decimal", "1")
	// The SDK default HTTP client has no timeout — a hung connection would
	// stall the trading loop indefinitely. Pool idle connections across cycles.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 90 * time.Second
	authority := &writeGuard{base: transport}
	config.HTTPClient = &http.Client{
		Timeout:   30 * time.Second,
		Transport: authority,
	}
	client := gateapi.NewAPIClient(config)

	ctx := context.WithValue(context.Background(),
		gateapi.ContextGateAPIV4,
		gateapi.GateAPIV4{
			Key:    apiKey,
			Secret: secretKey,
		},
	)

	return &GateTrader{
		apiKey:        apiKey,
		secretKey:     secretKey,
		client:        client,
		ctx:           ctx,
		cacheDuration: 15 * time.Second,
		authority:     authority,
	}
}

// SetExecutionAuthority arms the adapter's write guard with the grant of the
// running instance. An adapter without an authority is not gated.
func (t *GateTrader) SetExecutionAuthority(a types.ExecutionAuthority) {
	t.authority.current.Store(&a)
}

// writeGuard refuses every mutating Gate request once the instance lost its
// execution epoch. Reads always pass so a dead instance can still reconcile.
type writeGuard struct {
	base    http.RoundTripper
	current atomic.Pointer[types.ExecutionAuthority]
}

func (g *writeGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		if authority := g.current.Load(); authority != nil {
			if err := (*authority).AuthorizeWrite(req.Method + " " + req.URL.Path); err != nil {
				return nil, err
			}
		}
	}
	return g.base.RoundTrip(req)
}

// convertSymbol converts symbol format (e.g., BTCUSDT -> BTC_USDT)
func (t *GateTrader) convertSymbol(symbol string) string {
	// If already in correct format
	if strings.Contains(symbol, "_") {
		return symbol
	}
	// Convert BTCUSDT to BTC_USDT
	if strings.HasSuffix(symbol, "USDT") {
		base := strings.TrimSuffix(symbol, "USDT")
		return base + "_USDT"
	}
	return symbol
}

// revertSymbol converts symbol back to standard format (e.g., BTC_USDT -> BTCUSDT)
func (t *GateTrader) revertSymbol(symbol string) string {
	return strings.ReplaceAll(symbol, "_", "")
}

// clearCache clears all caches
func (t *GateTrader) clearCache() {
	t.balanceCacheMutex.Lock()
	t.cachedBalance = nil
	t.balanceCacheMutex.Unlock()

	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionsCacheMutex.Unlock()
}

// Ensure GateTrader implements Trader interface
var _ types.Trader = (*GateTrader)(nil)

// 能力接口漂移必须在编译期暴露，不能静默退化为“不可分批”
var _ types.PartialCloser = (*GateTrader)(nil)
var _ types.FeeRateProvider = (*GateTrader)(nil)
var _ types.TrailingStopManager = (*GateTrader)(nil)
