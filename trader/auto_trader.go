package trader

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"nofx/kernel"
	"nofx/logger"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/store"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	"nofx/trader/indodax"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"
	"nofx/trader/types"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ModelCapability exposes the effective context window and output budget the
// running client was built with. Used by status/diagnostics and hot-reload tests.
func (at *AutoTrader) currentAIClient() mcp.AIClient {
	if at == nil {
		return nil
	}
	at.mcpClientMu.RLock()
	defer at.mcpClientMu.RUnlock()
	return at.mcpClient
}

// ReloadAIModel hot-swaps the AI client with the updated model capability and
// credentials. The trader keeps running: the next decision cycle reads the new
// client, so context window / output budget changes apply without stopping the
// loop or resetting position/protection state.
func (at *AutoTrader) ReloadAIModel(model *store.AIModel) error {
	if at == nil || model == nil {
		return fmt.Errorf("trader or model is nil")
	}
	provider := at.aiModel
	if strings.TrimSpace(provider) == "" {
		provider = model.Provider
	}
	opts := model.ClientOptions()
	// AC-06: a normal-trading model request must not be re-paid by the
	// transport after the upstream accepted it. The bounded retry belongs to the
	// Harness step marker, which refuses to redo an accepted step.
	opts = append(opts, mcp.WithMaxRetries(1))
	client := mcp.NewAIClientByProvider(provider, opts...)
	if client == nil {
		client = mcp.NewClient(opts...)
	}
	apiKey := strings.TrimSpace(string(model.APIKey))
	at.mcpClientMu.RLock()
	if apiKey == "" {
		apiKey = at.effectiveAPIKey
	}
	at.mcpClientMu.RUnlock()
	client.SetAPIKey(apiKey, model.CustomAPIURL, model.CustomModelName)

	at.mcpClientMu.Lock()
	at.mcpClient = client
	at.effectiveAPIKey = apiKey
	at.config.ContextWindow = model.ContextWindow
	at.config.MaxOutputTokens = model.MaxOutputTokens
	at.config.ReasoningEffort = model.ReasoningEffort
	at.config.CustomAPIURL = model.CustomAPIURL
	at.config.CustomModelName = model.CustomModelName
	at.config.APIProtocol = mcp.APIProtocol(model.APIProtocol)
	at.modelRevision = ModelRevisionOf(model)
	at.mcpClientMu.Unlock()

	capability := model.Capability()
	effectiveOutput := 0
	if embedder, ok := client.(mcp.ClientEmbedder); ok {
		effectiveOutput = embedder.BaseClient().MaxTokens
	}
	at.logInfof("🔄 AI client reloaded: model=%s context=%d max_output=%d effective_output=%d",
		model.Name, capability.ContextWindow, capability.MaxOutputTokens, effectiveOutput)
	return nil
}

func (at *AutoTrader) ModelCapability() (contextWindow, maxOutputTokens, outputBudget int) {
	client := at.currentAIClient()
	if client == nil {
		return 0, 0, 0
	}
	embedder, ok := client.(mcp.ClientEmbedder)
	if !ok {
		return 0, 0, 0
	}
	base := embedder.BaseClient()
	return base.ContextWindow, base.MaxOutputTokens, base.MaxTokens
}

// AIProtocol reports the wire protocol the current client was built with. It
// is the observable for hot-reload and restart tests; the protocol itself is
// never inferred from the provider.
func (at *AutoTrader) AIProtocol() mcp.APIProtocol {
	if at == nil {
		return ""
	}
	at.mcpClientMu.RLock()
	defer at.mcpClientMu.RUnlock()
	return at.config.APIProtocol
}

// RecordPromptBudget stores the actual input/output budget of the latest
// rendered runtime prompt (including live positions/orders). A3-01 consumes it
// when checking whether a model capability update would overflow this trader.
// The value is also persisted on the trader row (A4-03) so gates after a
// process restart can use it as a lower bound.
func (at *AutoTrader) RecordPromptBudget(inputTokens, outputBudget int) {
	if at == nil || inputTokens <= 0 {
		return
	}
	configHash := at.PromptConfigFingerprint()
	at.statusMu.Lock()
	at.lastPromptInputTokens = inputTokens
	at.lastPromptOutputBudget = outputBudget
	at.lastPromptAt = time.Now().UTC()
	at.lastPromptConfigHash = configHash
	at.statusMu.Unlock()
	if at.store != nil && at.userID != "" {
		if err := at.store.Trader().RecordPromptBudget(at.userID, at.id, inputTokens, outputBudget, configHash); err != nil {
			at.logWarnf("⚠ Failed to persist last prompt budget: %v", err)
		}
	}
}

// SeedPromptBudget restores the persisted last prompt budget when the trader
// is loaded from the store, without writing the same value back. The hash is
// restored too so gates can tell whether the observation still belongs to the
// loaded configuration (A5-02).
func (at *AutoTrader) SeedPromptBudget(inputTokens, outputBudget int, configHash string) {
	if at == nil || inputTokens <= 0 {
		return
	}
	at.statusMu.Lock()
	at.lastPromptInputTokens = inputTokens
	at.lastPromptOutputBudget = outputBudget
	at.lastPromptConfigHash = configHash
	at.statusMu.Unlock()
}

// PromptConfigFingerprint identifies the configuration whose prompt the
// runtime is rendering: the strategy engine config plus the bound model's
// resolved capability. ReloadAIModel mutates config under mcpClientMu.
func (at *AutoTrader) PromptConfigFingerprint() string {
	if at == nil {
		return ""
	}
	at.mcpClientMu.RLock()
	contextWindow := at.config.ContextWindow
	maxOutputTokens := at.config.MaxOutputTokens
	reasoningEffort := at.config.ReasoningEffort
	at.mcpClientMu.RUnlock()
	return kernel.PromptConfigFingerprint(at.GetStrategyConfig(), contextWindow, maxOutputTokens, reasoningEffort)
}

// LastPromptObservation returns the last real prompt input and the config hash
// it was measured against. Callers must ignore the token count when the hash
// does not match the configuration they are gating (A5-02).
func (at *AutoTrader) LastPromptObservation() (int, string) {
	if at == nil {
		return 0, ""
	}
	at.statusMu.RLock()
	defer at.statusMu.RUnlock()
	return at.lastPromptInputTokens, at.lastPromptConfigHash
}

// LastPromptInputTokens returns the last real rendered prompt input size.
func (at *AutoTrader) LastPromptInputTokens() int {
	if at == nil {
		return 0
	}
	at.statusMu.RLock()
	defer at.statusMu.RUnlock()
	return at.lastPromptInputTokens
}

// IsSafeMode reports whether the trader is in AI-failure safe mode and why.
func (at *AutoTrader) IsSafeMode() (bool, string) {
	if at == nil {
		return false, ""
	}
	at.statusMu.RLock()
	defer at.statusMu.RUnlock()
	return at.safeMode, at.safeModeReason
}

func (at *AutoTrader) logTag() string {
	if at == nil {
		return "[trader_id=unknown]"
	}
	if at.name != "" {
		return fmt.Sprintf("[trader_id=%s trader_name=%s]", at.id, at.name)
	}
	return fmt.Sprintf("[trader_id=%s]", at.id)
}

func (at *AutoTrader) logInfof(format string, args ...interface{}) {
	values := append([]interface{}{at.logTag()}, args...)
	logger.Infof("%s "+format, values...)
}

func (at *AutoTrader) logWarnf(format string, args ...interface{}) {
	values := append([]interface{}{at.logTag()}, args...)
	logger.Warnf("%s "+format, values...)
}

func (at *AutoTrader) logErrorf(format string, args ...interface{}) {
	values := append([]interface{}{at.logTag()}, args...)
	logger.Errorf("%s "+format, values...)
}

// AutoTraderConfig auto trading configuration (simplified version - AI makes all decisions)
type AutoTraderConfig struct {
	// Trader identification
	ID      string // Trader unique identifier (for log directory, etc.)
	Name    string // Trader display name
	AIModel   string // AI model: "qwen" or "deepseek"
	AIModelID string // Bound AIModel row ID for runtime authorization re-verification

	// Trading platform selection
	Exchange   string // Exchange type: "binance", "bybit", "okx", "bitget", "gate", "aster" or "lighter"
	ExchangeID string // Exchange account UUID (for multi-account support)

	// Binance API configuration
	BinanceAPIKey    string
	BinanceSecretKey string

	// Bybit API configuration
	BybitAPIKey    string
	BybitSecretKey string

	// OKX API configuration
	OKXAPIKey     string
	OKXSecretKey  string
	OKXPassphrase string

	// Bitget API configuration
	BitgetAPIKey     string
	BitgetSecretKey  string
	BitgetPassphrase string

	// Gate API configuration
	GateAPIKey    string
	GateSecretKey string

	// KuCoin API configuration
	KuCoinAPIKey     string
	KuCoinSecretKey  string
	KuCoinPassphrase string

	// Indodax API configuration
	IndodaxAPIKey    string
	IndodaxSecretKey string

	// Aster configuration
	AsterUser       string // Aster main wallet address
	AsterSigner     string // Aster API wallet address
	AsterPrivateKey string // Aster API wallet private key

	// LIGHTER configuration
	LighterWalletAddr       string // LIGHTER wallet address (L1 wallet)
	LighterPrivateKey       string // LIGHTER L1 private key (for account identification)
	LighterAPIKeyPrivateKey string // LIGHTER API Key private key (40 bytes, for transaction signing)
	LighterAPIKeyIndex      int    // LIGHTER API Key index (0-255)
	LighterTestnet          bool   // Whether to use testnet

	// AI configuration
	UseQwen     bool
	DeepSeekKey string
	QwenKey     string

	// Custom AI API configuration
	CustomAPIURL    string
	CustomAPIKey    string
	CustomModelName string
	// APIProtocol is the wire protocol of the bound model row. It is passed to
	// the initial client verbatim, so a process restart keeps the protocol the
	// user persisted instead of falling back to the provider default. Empty
	// fails closed at request time.
	APIProtocol     mcp.APIProtocol
	ReasoningEffort string
	// ContextWindow / MaxOutputTokens come from the bound AIModel row. Zero
	// means "not configured" and resolves to the global defaults.
	ContextWindow   int
	MaxOutputTokens int

	// Scan configuration
	ScanInterval time.Duration // Scan interval (recommended 3 minutes)

	// Account configuration
	InitialBalance float64 // Initial balance (for P&L calculation, must be set manually)

	// Risk control (only as hints, AI can make autonomous decisions)
	MaxDailyLoss    float64       // Maximum daily loss percentage (hint)
	MaxDrawdown     float64       // Maximum drawdown percentage (hint)
	StopTradingTime time.Duration // Pause duration after risk control triggers

	// Position mode
	IsCrossMargin bool // true=cross margin mode, false=isolated margin mode

	// Strategy configuration (use complete strategy config)
	StrategyConfig *store.StrategyConfig // Strategy configuration (includes coin sources, indicators, risk control, prompts, etc.)
	// StrategyRef names the immutable snapshot StrategyConfig was loaded from:
	// the strategy and the version a run batch adopted. A zero version means the
	// instance was built from the latest saved config without an adoption.
	StrategyRef store.RunStrategyRef
	// ModelRevision identifies the bound model row (id@updatedAt) the client was
	// built from, so a decision can be traced to the model config it used.
	ModelRevision string
}

// AutoTrader automatic trader
type AutoTrader struct {
	id                 string // Trader unique identifier
	name               string // Trader display name
	aiModel            string // AI model name
	exchange           string // Trading platform type (binance/bybit/etc)
	exchangeID         string // Exchange account UUID
	config             AutoTraderConfig
	trader             Trader // Use Trader interface (supports multiple platforms)
	mcpClientMu        sync.RWMutex
	mcpClient          mcp.AIClient
	effectiveAPIKey    string
	store              *store.Store           // Data storage (decision records, etc.)
	strategyEngine     *kernel.StrategyEngine // Strategy engine (uses strategy configuration)
	cycleNumber        int                    // Current cycle number
	initialBalance     float64
	dailyPnL           float64
	customPrompt       string // Custom trading strategy prompt
	overrideBasePrompt bool   // Whether to override base prompt
	lastResetTime      time.Time
	stopUntil          time.Time
	isRunning          bool
	isRunningMutex     sync.RWMutex // Mutex to protect isRunning flag
	// stopRequested marks an explicit stop (manual/force detach) so an in-flight
	// AI decision that has not reached the exchange can be discarded before
	// submitting an order (A5-09). It is cleared when the trader starts again.
	stopRequested bool
	statusMu      sync.RWMutex // Protects startTime/callCount/lastResetTime read by GetStatus while the loop runs
	startTime     time.Time    // System start time
	callCount     int          // AI call count
	// scanInterval is the effective cadence captured at construction. GetStatus
	// reads it while the decision harness may still normalize the strategy
	// config, so the status path must not read that mutable config.
	scanInterval           atomic.Int64
	strategyType           string
	gridSymbol             string
	positionFirstSeenTime  map[string]int64 // Position first seen time (symbol_side -> timestamp in milliseconds)
	positionFirstSeenMutex sync.RWMutex     // Protects positionFirstSeenTime (API reads it too)
	// protectionSnapshots 保存本进程每轮实际回读到的有效保护（Item #31 / C2.1 R5）：
	// 页面展示真实 SL/TP、状态与采集时刻；不在 API 请求里额外调用交易所。
	protectionSnapshots     map[string]positionProtectionSnapshot
	protectionSnapshotMutex sync.RWMutex
	stopMonitorCh           chan struct{}      // Used to stop monitoring goroutine
	monitorWg               sync.WaitGroup     // Used to wait for monitoring goroutine to finish
	peakPnLCache            map[string]float64 // Peak profit cache (symbol -> peak P&L percentage)
	peakPnLCacheMutex       sync.RWMutex       // Cache read-write lock
	// selfOpenedPositions 记录本进程刚开出的仓位（归一化 symbol_side），补上「开仓成交 → OrderSync
	// 把持仓落到 DB」之间的归属空窗（D40：归属不了就不管理，这段时间仓位仍是自己的）
	selfOpenedPositions map[string]bool
	selfOpenedMutex     sync.RWMutex
	// consecutiveRejectedRounds 连续出现被校验丢弃的决策的轮数（见 noteRejectedDecisions）
	consecutiveRejectedRounds     int
	protectionMonitorMu           sync.RWMutex
	openBlockReason               string
	monitorOpenBlockReason        string
	monitorIncidentOpenBlock      string
	protectionMonitorHealth       types.ProtectionMonitorHealth
	protectionReconcileInterval   time.Duration
	protectionWSBackoff           time.Duration
	lastProtectionAnomalyNotifyAt time.Time
	protectionAnomalyActive       bool
	watchpointPollInterval        time.Duration
	watchpointCooldownMs          int64
	milestoneCooldownMs           int64
	watchpointPriceFn             func(symbol string) (float64, error)
	watchpointClosedPriceFn       func(symbol, timeframe string) (float64, int64, error)
	watchpointFiredMu             sync.Mutex
	watchpointLastFired           map[string]int64
	milestoneLastFired            map[string]int64
	onHighPriorityDecisionEvent   func(reason string)
	inFlightProtectionOps         map[string]int
	cycleMu                       sync.Mutex
	cycleInFlight                 atomic.Bool
	cycleEvidenceMu               sync.RWMutex
	cycleStartedAt                time.Time
	cycleStrategyRef              store.RunStrategyRef
	cycleModelRevision            string
	highPriorityCooldown          time.Duration
	lastBalanceSyncTime           time.Time
	userID                        string     // User ID
	gridStateMu                   sync.RWMutex
	gridState                     *GridState // Grid trading state (only used when StrategyType == "grid_trading")
	consecutiveAIFailures         int        // Consecutive AI call failures
	safeMode                      bool       // Safe mode: no new positions, protect existing ones
	safeModeReason                string     // Why safe mode was activated
	// Last real rendered prompt budget observed by runCycle. A3-01 uses it to
	// cover live positions/orders that the save-time synthetic estimate cannot
	// see when a model window/max-output change would shrink a running trader.
	lastPromptInputTokens  int
	lastPromptOutputBudget int
	lastPromptAt           time.Time
	// lastPromptConfigHash identifies the strategy/model/template configuration
	// that produced the last real prompt observation (A5-02).
	lastPromptConfigHash string
	// strategyRef is the adopted snapshot of this instance (see AutoTraderConfig).
	strategyRef store.RunStrategyRef
	// accountKey is the real funding account this instance trades on. It keys
	// the position lifecycles the instance observes and hands over.
	accountKeyMu sync.RWMutex
	accountKey   string
	// lifecycleRefs is the last cycle's observed lifecycle state per position.
	// Autonomous actions compare a fresh read against it before the exchange
	// is touched, so a manual close-and-reopen never receives an old action.
	lifecycleRefsMu sync.RWMutex
	lifecycleRefs   map[string]lifecycleRef
	// runID is the run batch this instance writes decisions for. It is set once
	// the batch is persisted and never changes afterwards.
	runID atomic.Int64
	// modelRevision follows ReloadAIModel under mcpClientMu.
	modelRevision string
	// harnessClient/harnessLoop run the normal decision loop through the 04
	// service kernel. The remote client owns the model connection; a missing
	// Harness fails closed instead of reviving an in-process loop.
	harnessMu     sync.RWMutex
	harnessClient harnessTaskSubmitter
	harnessLoop   kernel.DecisionLoop
	harnessClose  func()
	harnessOnce   sync.Once
}

// NewAutoTrader creates an automatic trader
// st parameter is used to store decision records to database
func NewAutoTrader(config AutoTraderConfig, st *store.Store, userID string) (*AutoTrader, error) {
	// Set default values
	if config.ID == "" {
		config.ID = "default_trader"
	}
	if config.Name == "" {
		config.Name = "Default Trader"
	}
	if config.AIModel == "" {
		if config.UseQwen {
			config.AIModel = "qwen"
		} else {
			config.AIModel = "deepseek"
		}
	}

	// Initialize AI client based on provider
	var mcpClient mcp.AIClient
	aiModel := config.AIModel
	if config.UseQwen && aiModel == "" {
		aiModel = "qwen"
	}

	// Resolve API key (provider-specific overrides)
	apiKey := config.CustomAPIKey
	customURL := config.CustomAPIURL
	switch aiModel {
	case "qwen":
		if config.QwenKey != "" {
			apiKey = config.QwenKey
		}
	case "deepseek", "":
		if config.DeepSeekKey != "" {
			apiKey = config.DeepSeekKey
		}
	}

	// Create client via registry (covers all registered providers).
	// Reasoning effort and the resolved context capability come from the bound
	// model config, so the runtime budget gate and context truncation use the
	// same numbers as the start precheck.
	if aiModel == "" {
		aiModel = "deepseek"
	}
	capability := store.ResolveModelCapability(config.ContextWindow, config.MaxOutputTokens)
	clientOptions := store.CapabilityClientOptions(config.ReasoningEffort, capability)
	clientOptions = append(clientOptions, mcp.WithAPIProtocol(config.APIProtocol))
	clientOptions = append(clientOptions, mcp.WithMaxRetries(1))
	mcpClient = mcp.NewAIClientByProvider(aiModel, clientOptions...)
	if mcpClient == nil {
		mcpClient = mcp.NewClient(clientOptions...)
	}

	mcpClient.SetAPIKey(apiKey, customURL, config.CustomModelName)
	logger.Infof("🤖 [%s] Using %s AI", config.Name, aiModel)

	if config.CustomAPIURL != "" || config.CustomModelName != "" {
		logger.Infof("🔧 [%s] Custom config - URL: %s, Model: %s", config.Name, config.CustomAPIURL, config.CustomModelName)
	}

	// Set default trading platform
	if config.Exchange == "" {
		config.Exchange = "binance"
	}

	// Create corresponding trader based on configuration
	var trader Trader
	var err error

	// Record position mode (general)
	marginModeStr := "Cross Margin"
	if !config.IsCrossMargin {
		marginModeStr = "Isolated Margin"
	}
	logger.Infof("📊 [%s] Position mode: %s", config.Name, marginModeStr)

	switch config.Exchange {
	case "binance":
		logger.Infof("🏦 [%s] Using Binance Futures trading", config.Name)
		trader = binance.NewFuturesTrader(config.BinanceAPIKey, config.BinanceSecretKey, userID)
	case "bybit":
		logger.Infof("🏦 [%s] Using Bybit Futures trading", config.Name)
		trader = bybit.NewBybitTrader(config.BybitAPIKey, config.BybitSecretKey)
	case "okx":
		logger.Infof("🏦 [%s] Using OKX Futures trading", config.Name)
		trader = okx.NewOKXTrader(config.OKXAPIKey, config.OKXSecretKey, config.OKXPassphrase)
	case "bitget":
		logger.Infof("🏦 [%s] Using Bitget Futures trading", config.Name)
		trader = bitget.NewBitgetTrader(config.BitgetAPIKey, config.BitgetSecretKey, config.BitgetPassphrase)
	case "gate":
		logger.Infof("🏦 [%s] Using Gate.io Futures trading", config.Name)
		gt := gate.NewGateTrader(config.GateAPIKey, config.GateSecretKey)
		if st != nil {
			gt.SetProtectionStageRecorder(st.ProtectionReplacement())
		}
		trader = gt
	case "kucoin":
		logger.Infof("🏦 [%s] Using KuCoin Futures trading", config.Name)
		trader = kucoin.NewKuCoinTrader(config.KuCoinAPIKey, config.KuCoinSecretKey, config.KuCoinPassphrase)
	case "aster":
		logger.Infof("🏦 [%s] Using Aster trading", config.Name)
		trader, err = aster.NewAsterTrader(config.AsterUser, config.AsterSigner, config.AsterPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Aster trader: %w", err)
		}
	case "lighter":
		logger.Infof("🏦 [%s] Using LIGHTER trading", config.Name)

		if config.LighterWalletAddr == "" || config.LighterAPIKeyPrivateKey == "" {
			return nil, fmt.Errorf("Lighter requires wallet address and API Key private key")
		}

		// Lighter only supports mainnet (testnet disabled)
		trader, err = lighter.NewLighterTraderV2(
			config.LighterWalletAddr,
			config.LighterAPIKeyPrivateKey,
			config.LighterAPIKeyIndex,
			false, // Always use mainnet for Lighter
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize LIGHTER trader: %w", err)
		}
		logger.Infof("✓ LIGHTER trader initialized successfully")
	case "indodax":
		logger.Infof("🏦 [%s] Using Indodax Spot trading", config.Name)
		trader = indodax.NewIndodaxTrader(config.IndodaxAPIKey, config.IndodaxSecretKey)
	default:
		return nil, fmt.Errorf("unsupported trading platform: %s", config.Exchange)
	}

	// Initial balance: keep a valid value, rebuild an invalid one from the account principal
	if err := resolveInitialBalance(trader, st, userID, &config); err != nil {
		return nil, fmt.Errorf("[%s] %w", config.Name, err)
	}

	// Get last cycle number (for recovery)
	var cycleNumber int
	if st != nil {
		cycleNumber, _ = st.Decision().GetLastCycleNumber(config.ID)
		logger.Infof("📊 [%s] Decision records will be stored to database", config.Name)
	}

	// Create strategy engine (must have strategy config)
	if config.StrategyConfig == nil {
		return nil, fmt.Errorf("[%s] strategy not configured", config.Name)
	}
	strategyEngine := kernel.NewStrategyEngine(config.StrategyConfig)
	logger.Infof("✓ [%s] Using strategy engine (strategy configuration loaded)", config.Name)
	config.StrategyConfig.NormalizeProductSchema()
	strategyType, gridSymbol := "", ""
	if config.StrategyConfig != nil {
		strategyType = config.StrategyConfig.StrategyType
		if config.StrategyConfig.GridConfig != nil {
			gridSymbol = config.StrategyConfig.GridConfig.Symbol
		}
	}

	at := &AutoTrader{
		id:                    config.ID,
		name:                  config.Name,
		aiModel:               config.AIModel,
		exchange:              config.Exchange,
		exchangeID:            config.ExchangeID,
		config:                config,
		trader:                trader,
		mcpClient:             mcpClient,
		effectiveAPIKey:       apiKey,
		store:                 st,
		strategyEngine:        strategyEngine,
		strategyRef:           config.StrategyRef,
		modelRevision:         config.ModelRevision,
		cycleNumber:           cycleNumber,
		initialBalance:        config.InitialBalance,
		lastResetTime:         time.Now(),
		startTime:             time.Now(),
		callCount:             0,
		isRunning:             false,
		positionFirstSeenTime: make(map[string]int64),
		protectionSnapshots:   make(map[string]positionProtectionSnapshot),
		stopMonitorCh:         make(chan struct{}),
		monitorWg:             sync.WaitGroup{},
		peakPnLCache:          make(map[string]float64),
		peakPnLCacheMutex:     sync.RWMutex{},
		selfOpenedPositions:   make(map[string]bool),
		selfOpenedMutex:       sync.RWMutex{},
		lastBalanceSyncTime:   time.Now(),
		userID:                userID,
		strategyType:          strategyType,
		gridSymbol:            gridSymbol,
	}
	at.scanInterval.Store(int64(at.scanCadence()))
	if client, closeFn, err := newHarnessClient(at); err != nil {
		logger.Warnf("⚠ [%s] Harness client unavailable: %v", config.Name, err)
	} else {
		at.harnessClient = client
		at.harnessClose = closeFn
		loop := &traderDecisionLoop{at: at, client: client}
		at.harnessLoop = kernel.DecisionLoop{Remote: true, Run: loop.Run, Repair: loop.Repair}
	}
	return at, nil
}

// decisionLoop returns the configured Harness loop. Normal trading fails
// closed when the independent Harness is unavailable.
func (at *AutoTrader) decisionLoop() kernel.DecisionLoop {
	if at == nil {
		return unavailableTraderDecisionLoop()
	}
	at.harnessMu.RLock()
	defer at.harnessMu.RUnlock()
	if at.harnessLoop.Run == nil {
		return unavailableTraderDecisionLoop()
	}
	return at.harnessLoop
}

func (at *AutoTrader) cycleEvidence() (time.Time, store.RunStrategyRef, string) {
	at.cycleEvidenceMu.RLock()
	started, ref, revision := at.cycleStartedAt, at.cycleStrategyRef, at.cycleModelRevision
	at.cycleEvidenceMu.RUnlock()
	if ref.ID == "" && ref.Version == 0 {
		ref = at.strategyRef
	}
	if revision == "" {
		revision = at.ModelRevision()
	}
	return started, ref, revision
}

func (at *AutoTrader) beginCycleEvidence() {
	at.cycleEvidenceMu.Lock()
	at.cycleStartedAt = time.Now().UTC()
	at.cycleStrategyRef = at.strategyRef
	at.cycleModelRevision = at.ModelRevision()
	at.cycleEvidenceMu.Unlock()
}

func (at *AutoTrader) closeHarness() {
	if at == nil {
		return
	}
	at.harnessOnce.Do(func() {
		at.harnessMu.Lock()
		closeFn := at.harnessClose
		at.harnessClose = nil
		at.harnessMu.Unlock()
		if closeFn != nil {
			closeFn()
		}
	})
}

// resolveInitialBalance 校验并补齐初始资金。配置里的初始资金大于 0 时照用；不大于 0 是无效值
// （存量 trader 在交易所读数为 0 时被记成 0），此时读交易所账户的当前本金，以它重建、写回数据库
// 并记录日志。读不到本金或本金不为正时返回错误：没有有效的初始资金，盈亏与开仓金额都无从计算，
// trader 不加载。错误链里带着 types.ErrBalanceUnreadable 或 types.ErrPrincipalNotPositive，
// 上层按类型识别原因，不靠匹配文案。
func resolveInitialBalance(t Trader, st *store.Store, userID string, config *AutoTraderConfig) error {
	if config.InitialBalance > 0 {
		return nil
	}
	invalid := config.InitialBalance

	principal, err := types.ReadInitialBalance(t)
	if err != nil {
		return fmt.Errorf("initial balance %.2f is not valid: %w", invalid, err)
	}

	config.InitialBalance = principal
	logger.Warnf("⚠️ [%s] Initial balance %.2f is not valid, rebuilt from the current account principal: %.2f USDT",
		config.Name, invalid, principal)
	if st != nil {
		if err := st.Trader().UpdateInitialBalance(userID, config.ID, principal); err != nil {
			logger.Warnf("⚠️ [%s] Failed to save the rebuilt initial balance to database: %v", config.Name, err)
		}
	}
	return nil
}

// latestDecisionAt 返回最近一次已落库决策的时间；没有存储、没有记录或读取失败时返回零值。
func (at *AutoTrader) latestDecisionAt() time.Time {
	if at.store == nil {
		return time.Time{}
	}
	records, err := at.store.Decision().GetLatestRecords(at.id, 1)
	if err != nil || len(records) == 0 {
		return time.Time{}
	}
	return records[len(records)-1].Timestamp
}

// PrepareStart clears a prior stop request before launching Run asynchronously,
// so a Stop arriving before Run acquires isRunningMutex still cancels that start.
func (at *AutoTrader) PrepareStart() {
	at.isRunningMutex.Lock()
	if !at.isRunning {
		at.stopRequested = false
	}
	at.isRunningMutex.Unlock()
}

// Run runs the automatic trading main loop
func (at *AutoTrader) Run() error {
	at.isRunningMutex.Lock()
	if at.isRunning {
		at.isRunningMutex.Unlock()
		// 更新保存时 LoadUserTradersFromStore 会按 desired_state 自动恢复运行意愿，handler 随后又显式 Run；
		// 两个 goroutine 必须只有一个进入循环，否则同一个 trader 会并发决策、可能重复下单。
		logger.Infof("⏭ Trader %s is already running; duplicate Run ignored", at.id)
		return nil
	}
	if at.stopRequested {
		at.isRunningMutex.Unlock()
		logger.Infof("⏭ Trader %s stop already requested before Run entered; aborting start", at.id)
		return nil
	}
	// N1: requestStop 在同一把锁内读取并关闭该 channel；本循环只持有局部副本，
	// 避免停止请求与随后的重启在字段上竞争（读到/关闭了属于新循环的 channel）。
	stopMonitorCh := make(chan struct{})
	at.stopMonitorCh = stopMonitorCh
	// Publish startTime before the isRunning flag is visible to GetStatus (A3-05):
	// both locks are acquired in the same order (isRunningMutex -> statusMu),
	// so a status reader cannot observe running with a zero startTime.
	at.statusMu.Lock()
	at.startTime = time.Now()
	at.statusMu.Unlock()
	// The loop's WaitGroup slot is taken under the same lock that publishes
	// isRunning, so a Stop that observes the running flag always happens after
	// this Add. An Add racing with Wait is a WaitGroup misuse (and a race).
	at.monitorWg.Add(1)
	at.isRunning = true
	at.isRunningMutex.Unlock()
	defer at.monitorWg.Done()

	logger.Info("🚀 AI-driven automatic trading system started")
	at.logInfof("💰 Initial balance: %.2f USDT", at.initialBalance)
	scanInterval := at.scanCadence()
	if at.config.ScanInterval != scanInterval {
		at.logWarnf("⚠️ Requested scan interval %v; effective cadence is %v (manual range 3-60m, grid capped at 5m)", at.config.ScanInterval, scanInterval)
	}
	if cadence := scanTimeframeForInterval(scanInterval); cadence == "" {
		at.logInfof("⚙️  Scan every %v (not aligned to a candle close)", scanInterval)
	} else {
		at.logInfof("⚙️  Scan every %v, aligned to %s close + %v (UTC)", scanInterval, cadence, scanCloseDelay)
	}
	logger.Info("🤖 AI will make full decisions on leverage, position size, stop loss/take profit, etc.")

	// Start drawdown monitoring
	at.startDrawdownMonitor(stopMonitorCh)

	var (
		eventMu       sync.Mutex
		queuedEvent   string
		eventNotifyCh = make(chan struct{}, 1)
	)
	preferHighPriorityReason := func(current, incoming string) string {
		if current == "" {
			return incoming
		}
		if strings.HasPrefix(current, "watchpoint_hit:") || !strings.HasPrefix(incoming, "watchpoint_hit:") {
			return incoming
		}
		return current
	}
	if !at.IsGridStrategy() {
		at.protectionMonitorMu.Lock()
		at.onHighPriorityDecisionEvent = func(reason string) {
			eventMu.Lock()
			queuedEvent = preferHighPriorityReason(queuedEvent, reason)
			eventMu.Unlock()
			select {
			case eventNotifyCh <- struct{}{}:
			default:
			}
		}
		at.protectionMonitorMu.Unlock()
		defer func() {
			at.protectionMonitorMu.Lock()
			at.onHighPriorityDecisionEvent = nil
			at.protectionMonitorMu.Unlock()
		}()
		at.startProtectionMonitor(stopMonitorCh)
		at.startWatchpointMonitor(stopMonitorCh)
	}

	// Start Lighter order sync if using Lighter exchange
	if at.exchange == "lighter" {
		if lighterTrader, ok := at.trader.(*lighter.LighterTraderV2); ok && at.store != nil {
			lighterTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Lighter order+position sync enabled (every 30s)")
		}
	}

	// Start Bybit order sync if using Bybit exchange
	if at.exchange == "bybit" {
		if bybitTrader, ok := at.trader.(*bybit.BybitTrader); ok && at.store != nil {
			bybitTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Bybit order+position sync enabled (every 30s)")
		}
	}

	// Start OKX order sync if using OKX exchange
	if at.exchange == "okx" {
		if okxTrader, ok := at.trader.(*okx.OKXTrader); ok && at.store != nil {
			okxTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 OKX order+position sync enabled (every 30s)")
		}
	}

	// Start Bitget order sync if using Bitget exchange
	if at.exchange == "bitget" {
		if bitgetTrader, ok := at.trader.(*bitget.BitgetTrader); ok && at.store != nil {
			bitgetTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Bitget order+position sync enabled (every 30s)")
		}
	}

	// Start Aster order sync if using Aster exchange
	if at.exchange == "aster" {
		if asterTrader, ok := at.trader.(*aster.AsterTrader); ok && at.store != nil {
			asterTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Aster order+position sync enabled (every 30s)")
		}
	}

	// Start Binance order sync if using Binance exchange
	if at.exchange == "binance" {
		if binanceTrader, ok := at.trader.(*binance.FuturesTrader); ok && at.store != nil {
			binanceTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Binance order+position sync enabled (every 30s)")
		}
	}

	// Start Gate order sync if using Gate exchange
	if at.exchange == "gate" {
		if gateTrader, ok := at.trader.(*gate.GateTrader); ok && at.store != nil && !at.IsGridStrategy() {
			// 网格不消费 trader_positions，也不按备注区分下单入口：开启同步会把同一个账户上
			// AI trader 的成交记到网格名下（污染记录）。网格的仓位归属按网格品种判定（D40）。
			gateTrader.SetRunReference(at.RunBatchID(), at.strategyRef.Version)
			gateTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 Gate order+position sync enabled (every 30s)")
		}
	}

	// Start KuCoin order sync if using KuCoin exchange
	if at.exchange == "kucoin" {
		if kucoinTrader, ok := at.trader.(*kucoin.KuCoinTrader); ok && at.store != nil {
			kucoinTrader.StartOrderSync(at.id, at.exchangeID, at.exchange, at.store, 30*time.Second, stopMonitorCh)
			at.logInfof("🔄 KuCoin order+position sync enabled (every 30s)")
		}
	}

	// Check if this is a grid trading strategy
	isGridStrategy := at.IsGridStrategy()
	if isGridStrategy {
		at.logInfof("🔲 Grid trading strategy detected, initializing grid...")
		if err := at.InitializeGrid(); err != nil {
			at.logErrorf("❌ Failed to initialize grid: %v", err)
			// 已经启动的监控/同步 goroutine 要收掉，isRunning 也要复位；注意这里不能调 at.Stop()，
			// 因为本函数已 Add(1) 并在 defer 里 Done()，调用 monitorWg.Wait() 会自锁死。
			at.requestStop()
			return fmt.Errorf("grid initialization failed: %w", err)
		}
	}

	// 启动立即跑一轮；但保存配置/进程重启会重建 AutoTrader，如果 1 分钟内已经落过决策，
	// 这一轮会重复调用模型（甚至重复下单）。最近决策记录能跨进程看到上一轮，所以据此跳过。
	lastDecisionAt := time.Now()
	lastDecisionCompletedAt := lastDecisionAt
	skipImmediate := false
	if recent := at.latestDecisionAt(); !recent.IsZero() && time.Since(recent) < scanStartupGuard {
		lastDecisionAt = recent
		lastDecisionCompletedAt = recent
		skipImmediate = true
		at.logInfof("⏭ Skip immediate cycle: last decision was recorded %v ago (startup guard %v)", time.Since(recent).Round(time.Second), scanStartupGuard)
	}
	if !skipImmediate {
		if isGridStrategy {
			if err := at.RunGridCycle(); err != nil {
				at.logErrorf("❌ Grid execution failed: %v", err)
			}
		} else {
			if err := at.runCycle(); err != nil {
				at.logErrorf("❌ Execution failed: %v", err)
			}
		}
		lastDecisionCompletedAt = time.Now()
	}

	// 启动后的第一次对齐等待需要防抖（跳过离立即决策太近的边界）；之后按边界推进
	firstWait := true
	cooldown := at.highPriorityCooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	var pendingEventReason string
	var deferredTimer *time.Timer
	var deferredC <-chan time.Time
	stopDeferred := func() {
		if deferredTimer != nil {
			deferredTimer.Stop()
			deferredTimer = nil
			deferredC = nil
		}
	}
	defer stopDeferred()

	for {
		at.isRunningMutex.RLock()
		running := at.isRunning
		at.isRunningMutex.RUnlock()

		if !running {
			break
		}

		// 等待下一次扫描：以用户配置的扫描间隔为准；间隔正好等于某个 K 线周期时对齐该周期收线
		// + 固定延迟，否则按固定计时器运行。每轮重新读取配置，保存后重启即可生效。
		interval := at.scanCadence()
		wait := interval
		trigger, aligned, err := nextScanTrigger(time.Now(), interval, scanCloseDelay, firstWait)
		if aligned {
			if err != nil {
				at.logWarnf("⚠️ Scan schedule unavailable (%v); fallback to %v", err, wait)
			} else {
				if !firstWait && time.Since(lastDecisionAt) > interval+scanCloseDelay {
					at.logWarnf("⚠️ Previous cycle overran the scan interval; a scheduled boundary was skipped")
				}
				wait = time.Until(trigger)
				if wait < 0 {
					wait = 0
				}
				at.logInfof("⏰ Next scan at %s (UTC, %s close +%v)", trigger.Format(time.RFC3339), scanTimeframeForInterval(interval), scanCloseDelay)
			}
		} else {
			at.logInfof("⏰ Next scan in %v (scan interval)", wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
			firstWait = false
			stopDeferred()
			pendingEventReason = ""
			lastDecisionAt = time.Now()
			if isGridStrategy {
				if err := at.RunGridCycle(); err != nil {
					at.logErrorf("❌ Grid execution failed: %v", err)
				}
			} else {
				if err := at.runCycleWithReason("scheduled"); err != nil {
					at.logErrorf("❌ Execution failed: %v", err)
				}
			}
			lastDecisionCompletedAt = time.Now()
		case <-eventNotifyCh:
			timer.Stop()
			eventMu.Lock()
			reason := queuedEvent
			queuedEvent = ""
			eventMu.Unlock()
			if isGridStrategy || reason == "" {
				continue
			}
			if !lastDecisionCompletedAt.IsZero() && time.Since(lastDecisionCompletedAt) < cooldown {
				pendingEventReason = preferHighPriorityReason(pendingEventReason, reason)
				if deferredTimer == nil {
					remain := cooldown - time.Since(lastDecisionCompletedAt)
					if remain < 0 {
						remain = 0
					}
					deferredTimer = time.NewTimer(remain)
					deferredC = deferredTimer.C
				}
				at.logInfof("⏭ Deferred high-priority event %q until cooldown expires (queued=%q)", reason, pendingEventReason)
				continue
			}
			stopDeferred()
			pendingEventReason = ""
			at.logInfof("⚡ High-priority event %q triggered bounded decision cycle", reason)
			lastDecisionAt = time.Now()
			if err := at.runCycleWithReason(reason); err != nil {
				at.logErrorf("❌ Event-triggered execution failed (%s): %v", reason, err)
			}
			lastDecisionCompletedAt = time.Now()
		case <-deferredC:
			timer.Stop()
			reason := pendingEventReason
			pendingEventReason = ""
			stopDeferred()
			if isGridStrategy || reason == "" {
				continue
			}
			at.logInfof("⚡ Running deferred high-priority event %q after cooldown", reason)
			lastDecisionAt = time.Now()
			if err := at.runCycleWithReason(reason); err != nil {
				at.logErrorf("❌ Deferred event-triggered execution failed (%s): %v", reason, err)
			}
			lastDecisionCompletedAt = time.Now()
		case <-stopMonitorCh:
			timer.Stop()
			at.logInfof("⏹ Stop signal received, exiting automatic trading main loop")
			return nil
		}
	}

	return nil
}

// Stop stops the automatic trading
// requestStop publishes the stopped flag and signals the run/monitor
// goroutines without waiting for in-flight network calls. Returns true when it
// performed the transition.
func (at *AutoTrader) requestStop() bool {
	at.isRunningMutex.Lock()
	defer at.isRunningMutex.Unlock()
	at.stopRequested = true
	if !at.isRunning {
		return false
	}
	at.isRunning = false
	// N1: 读取、关闭、清空必须与 Run 的赋值在同一把锁内完成。否则并发的重启
	// 会替换字段，旧信号可能被关到新循环的 channel 上（丢停止）或只关到旧
	// channel（新循环继续跑）；字段读取本身也存在 DATA RACE。
	if stopCh := at.stopMonitorCh; stopCh != nil {
		at.stopMonitorCh = nil
		close(stopCh) // Notify monitoring goroutine to stop
	}
	return true
}

// Stop stops the automatic trading and waits for the run/monitor goroutines,
// even when RequestStop already signalled the transition.
func (at *AutoTrader) Stop() {
	stopped := at.requestStop()
	at.monitorWg.Wait()
	if stopped {
		logger.Info("⏹ Automatic trading system stopped")
	}
	at.closeHarness()
}

// RequestStop signals the trader to stop without waiting for an in-flight
// network call. Used by the model-capability force path so the HTTP request
// does not block on exchange timeouts; the DB stopped state is already
// persisted before this is called.
func (at *AutoTrader) RequestStop() {
	at.requestStop()
}

// GetID gets trader ID
func (at *AutoTrader) GetID() string {
	return at.id
}

// GetUnderlyingTrader returns the underlying Trader interface implementation
// This is used by grid trading and other components that need direct exchange access
func (at *AutoTrader) GetUnderlyingTrader() Trader {
	return at.trader
}

// GetName gets trader name
func (at *AutoTrader) GetName() string {
	return at.name
}

// GetAIModel gets AI model
func (at *AutoTrader) GetAIModel() string {
	return at.aiModel
}

// GetExchange gets exchange
func (at *AutoTrader) GetExchange() string {
	return at.exchange
}

// SetCustomPrompt sets custom trading strategy prompt
func (at *AutoTrader) SetCustomPrompt(prompt string) {
	at.customPrompt = prompt
}

// SetOverrideBasePrompt sets whether to override base prompt
func (at *AutoTrader) SetOverrideBasePrompt(override bool) {
	at.overrideBasePrompt = override
}

// GetSystemPromptTemplate gets current system prompt template name (from strategy config)
func (at *AutoTrader) GetSystemPromptTemplate() string {
	if at.strategyEngine != nil {
		config := at.strategyEngine.GetConfig()
		if config.CustomPrompt != "" {
			return "custom"
		}
	}
	return "strategy"
}

// GetCandidateCoins returns the current candidate coin set from the trader's strategy engine.
func (at *AutoTrader) GetCandidateCoins() ([]kernel.CandidateCoin, error) {
	if at.strategyEngine == nil {
		return nil, fmt.Errorf("strategy engine not configured")
	}
	return at.strategyEngine.GetCandidateCoins()
}

// GetStrategyConfig returns the current strategy config used by the trader.
func (at *AutoTrader) GetStrategyConfig() *store.StrategyConfig {
	if at.strategyEngine == nil {
		return at.config.StrategyConfig
	}
	return at.strategyEngine.GetConfig()
}

// AdoptedStrategy returns the immutable snapshot this instance runs: the
// strategy and the version adopted at its explicit start. A restore keeps it;
// only a new explicit start changes it.
func (at *AutoTrader) AdoptedStrategy() store.RunStrategyRef {
	if at == nil {
		return store.RunStrategyRef{}
	}
	return at.strategyRef
}

// SetRunBatch binds the instance to the run batch that was persisted for it.
// Decisions and recent-decision reads are scoped to this batch.
func (at *AutoTrader) SetRunBatch(runID int64) {
	if at == nil {
		return
	}
	at.runID.Store(runID)
}

// RunBatchID returns the run batch this instance writes for (0 before the
// batch is persisted).
func (at *AutoTrader) RunBatchID() int64 {
	if at == nil {
		return 0
	}
	return at.runID.Load()
}

// ModelID returns the resolved AI model row ID this client was built from.
func (at *AutoTrader) ModelID() string {
	if at == nil {
		return ""
	}
	return strings.TrimSpace(at.config.AIModelID)
}

// ModelRevision identifies the model row the current client was built from.
func (at *AutoTrader) ModelRevision() string {
	if at == nil {
		return ""
	}
	at.mcpClientMu.RLock()
	defer at.mcpClientMu.RUnlock()
	return at.modelRevision
}

// ModelRevisionOf names a model row by id, nanosecond update time, and a short
// auth/endpoint fingerprint so same-second or in-place credential edits change
// the revision.
func ModelRevisionOf(model *store.AIModel) string {
	if model == nil || model.ID == "" {
		return ""
	}
	if model.UpdatedAt.IsZero() && model.APIKey == "" && model.CustomAPIURL == "" && !model.Enabled {
		return model.ID
	}
	h := sha256.New()
	_, _ = h.Write([]byte(string(model.APIKey)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(model.CustomAPIURL))
	_, _ = h.Write([]byte{0})
	if model.Enabled {
		_, _ = h.Write([]byte("1"))
	} else {
		_, _ = h.Write([]byte("0"))
	}
	digest := hex.EncodeToString(h.Sum(nil)[:4])
	var nanos int64
	if !model.UpdatedAt.IsZero() {
		nanos = model.UpdatedAt.UnixNano()
	}
	return fmt.Sprintf("%s@%d:%s", model.ID, nanos, digest)
}

// GetStore gets data store (for external access to decision records, etc.)
func (at *AutoTrader) GetStore() *store.Store {
	return at.store
}

// calculatePnLPercentage calculates P&L percentage (based on margin, automatically considers leverage)
// Return rate = Unrealized P&L / Margin x 100%
func calculatePnLPercentage(unrealizedPnl, marginUsed float64) float64 {
	if marginUsed > 0 {
		return (unrealizedPnl / marginUsed) * 100
	}
	return 0.0
}
