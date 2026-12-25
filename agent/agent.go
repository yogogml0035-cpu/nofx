// Package agent implements the NOFXi Agent Core.
//
// Architecture: ALL user messages go to the LLM. The LLM understands intent
// and calls tools to execute actions. No regex routing, no pattern matching.
// The LLM IS the brain — just like how OpenClaw works.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/manager"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

type Agent struct {
	traderManager  *manager.TraderManager
	store          *store.Store
	aiClient       mcp.AIClient
	aiClientPinned bool
	turnHTTPClient *http.Client // transport for per-turn model requests; nil keeps mcp's default
	config         *Config
	sentinel       *Sentinel
	brain          *Brain
	scheduler      *Scheduler
	logger         *slog.Logger
	history        *chatHistory
	pending        *pendingTrades
	proposals      *actionProposalStore
	stopCh         chan struct{} // signals background goroutines to stop
	setupStates    sync.Map
	flowLocks      sync.Map
	turnContexts   sync.Map
	// modelReloadMu serializes asynchronous force-path reloads; modelReloadWg
	// lets tests wait for the background load to finish.
	modelReloadMu sync.Mutex
	modelReloadWg sync.WaitGroup
	NotifyFunc    func(userID int64, text string) error
}

type Config struct {
	Language            string   `json:"language"`
	WatchSymbols        []string `json:"watch_symbols"`
	EnableBriefs        bool     `json:"enable_briefs"`
	EnableNews          bool     `json:"enable_news"`
	EnableSentinel      bool     `json:"enable_sentinel"`
	AllowTradeExecution bool     `json:"allow_trade_execution"`
	BriefTimes          []int    `json:"brief_times"`
}

func DefaultConfig() *Config {
	return &Config{
		Language:            "zh",
		WatchSymbols:        []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"},
		EnableBriefs:        true,
		EnableNews:          true,
		EnableSentinel:      true,
		AllowTradeExecution: true,
		BriefTimes:          []int{8, 20},
	}
}

func New(tm *manager.TraderManager, st *store.Store, cfg *Config, logger *slog.Logger) *Agent {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	return &Agent{traderManager: tm, store: st, config: cfg, logger: logger, history: newChatHistory(chatHistoryMaxTurns), pending: newPendingTrades(), proposals: newActionProposalStore(), stopCh: make(chan struct{})}
}

func (a *Agent) SetAIClient(c mcp.AIClient) {
	a.aiClient = c
	a.aiClientPinned = c != nil
}

// SetTurnHTTPClient overrides the transport used for per-turn model requests.
// Production leaves it nil (mcp's SSRF-safe default); tests pin an httptest
// client because that default refuses loopback.
func (a *Agent) SetTurnHTTPClient(c *http.Client) {
	a.turnHTTPClient = c
}

type turnAIClientContextKey struct{}

var errNoTurnAIClient = errors.New("no AI client is bound to this turn")

// WithTurnAIClient binds the client that serves exactly one turn. The client is
// built per request and never shared across requests.
func WithTurnAIClient(ctx context.Context, c mcp.AIClient) context.Context {
	return context.WithValue(ctx, turnAIClientContextKey{}, c)
}

// turnAIClient resolves the client for this turn: the request-scoped value
// first, then the test-only pin written by SetAIClient.
func (a *Agent) turnAIClient(ctx context.Context) (mcp.AIClient, error) {
	if ctx != nil {
		if c, ok := ctx.Value(turnAIClientContextKey{}).(mcp.AIClient); ok && c != nil {
			return c, nil
		}
	}
	if a != nil && a.aiClientPinned && a.aiClient != nil {
		return a.aiClient, nil
	}
	return nil, errNoTurnAIClient
}

func (a *Agent) ensureHistory() {
	if a.history == nil {
		a.history = newChatHistory(100)
	}
}

func (a *Agent) log() *slog.Logger {
	if a != nil && a.logger != nil {
		return a.logger
	}
	return slog.Default()
}

func (a *Agent) flowLock(userID int64) *sync.Mutex {
	if a == nil {
		return &sync.Mutex{}
	}
	lock, _ := a.flowLocks.LoadOrStore(userID, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// ChatRequest is one NOFXi turn as submitted to HandleChat / HandleChatStream
// or built in-process. UserID comes from the authenticated session: the JSON
// tag keeps a forged body user_id from ever reaching PrepareTurn.
type ChatRequest struct {
	Message          string            `json:"message"`
	UserID           int64             `json:"-"`
	Lang             string            `json:"lang"`
	ModelID          string            `json:"model_id"`
	WorkspaceContext *WorkspaceContext `json:"workspace_context,omitempty"`
}

// TurnKind separates commands that never need a model from conversation.
type TurnKind int

const (
	TurnConversational TurnKind = iota
	TurnStatus
	TurnClear
	TurnTradeConfirm
	TurnProposalText
)

// PreparedTurn is the classified, gated half of a turn. PrepareTurn builds it
// before the caller writes any response byte; ExecutePreparedTurn runs it.
type PreparedTurn struct {
	StoreUserID      string
	UserID           int64
	Lang             string
	Text             string
	Kind             TurnKind
	ModelID          string
	AIClient         mcp.AIClient
	WorkspaceContext *WorkspaceContext
}

var (
	// ErrModelNotConfigured means the user owns no Usable() model at all.
	ErrModelNotConfigured = errors.New("no usable AI model is configured for this account")
	// ErrModelUnavailable means the requested model_id is missing, unknown,
	// foreign, disabled or credential-less.
	ErrModelUnavailable = errors.New("the requested AI model is not available for this account")
)

// PrepareTurn strips the "[lang:xx] " prefix, classifies the message, and for a
// conversational turn resolves the owner-scoped model. Deterministic commands
// skip the model gate so /clear, /status and confirmations work with zero models.
func (a *Agent) PrepareTurn(ctx context.Context, storeUserID string, req *ChatRequest) (*PreparedTurn, error) {
	if req == nil {
		return nil, errors.New("chat request is required")
	}
	turn := &PreparedTurn{
		StoreUserID:      normalizeWorkspaceStoreUserID(storeUserID),
		UserID:           req.UserID,
		Lang:             req.Lang,
		Text:             req.Message,
		ModelID:          strings.TrimSpace(req.ModelID),
		WorkspaceContext: req.WorkspaceContext,
	}
	if turn.Lang == "" {
		turn.Lang = a.config.Language
	}
	turn.Lang, turn.Text = splitLangPrefix(turn.Text, turn.Lang)
	if turn.UserID == 0 {
		turn.UserID = SessionUserIDFromKey(turn.StoreUserID)
	}

	switch turn.Text {
	case "/status":
		turn.Kind = TurnStatus
		return turn, nil
	case "/clear":
		turn.Kind = TurnClear
		return turn, nil
	}
	intent, isProposal := parseProposalTextIntent(turn.Text)
	if isProposal && a.proposals != nil {
		if _, pending := a.proposals.LatestPendingForUser(turn.StoreUserID, turn.UserID); intent.proposalID != "" || pending {
			turn.Kind = TurnProposalText
			return turn, nil
		}
	}
	if !isProposal && a.pending != nil && parseTradeConfirmationID(turn.Text) != "" {
		turn.Kind = TurnTradeConfirm
		return turn, nil
	}

	turn.Kind = TurnConversational
	// shortcut: the SetAIClient pin skips the store gate for legacy tests only, 05b removes the pin with the legacy readers.
	if a.aiClientPinned && a.aiClient != nil {
		turn.AIClient = a.aiClient
		return turn, nil
	}
	client, err := a.resolveTurnAIClient(turn.StoreUserID, turn.ModelID)
	if err != nil {
		return nil, err
	}
	turn.AIClient = client
	return turn, nil
}

// ExecutePreparedTurn runs a prepared turn. A conversational turn carries its
// own client through ctx; nothing on the Agent is read or written for it.
func (a *Agent) ExecutePreparedTurn(ctx context.Context, turn *PreparedTurn, onEvent func(event, data string)) (string, error) {
	if turn == nil {
		return "", errors.New("prepared turn is required")
	}
	ctx = WithWorkspaceContext(ctx, turn.WorkspaceContext)
	ctx = ensureSanitizedWorkspaceContext(ctx, a.store, turn.StoreUserID)
	a.logger.Info("message", "user_id", turn.UserID, "text", turn.Text)

	switch turn.Kind {
	case TurnStatus:
		return a.handleStatus(turn.StoreUserID, turn.Lang), nil
	case TurnClear:
		a.clearConversationState(turn.StoreUserID, turn.UserID)
		if turn.Lang == "zh" {
			return "🧹 对话记忆已清除。", nil
		}
		return "🧹 Conversation history cleared.", nil
	case TurnTradeConfirm:
		reply, _ := a.handleTradeConfirmation(ctx, turn.UserID, turn.Text, turn.Lang)
		emitStreamText(onEvent, reply)
		return reply, nil
	case TurnProposalText:
		reply, res, _ := a.handleActionProposalText(ctx, turn.StoreUserID, turn.UserID, turn.Text, turn.Lang)
		if onEvent != nil {
			if res != nil {
				if raw, err := json.Marshal(res); err == nil {
					onEvent(StreamEventActionProposalResolved, string(raw))
				}
			}
			emitStreamText(onEvent, reply)
		}
		return reply, nil
	}

	return a.thinkAndActStream(WithTurnAIClient(ctx, turn.AIClient), turn.StoreUserID, turn.UserID, turn.Lang, turn.Text, onEvent)
}

// resolveTurnAIClient is the model gate. Owning no usable model is a
// configuration problem (422); anything wrong with the requested id is an
// availability problem (400). Ownership is strict: no "default" user fallback.
func (a *Agent) resolveTurnAIClient(storeUserID, modelID string) (mcp.AIClient, error) {
	usable, err := a.anyUsableModel(storeUserID)
	if err != nil {
		return nil, fmt.Errorf("list AI models for %q: %w", storeUserID, err)
	}
	if !usable {
		return nil, ErrModelNotConfigured
	}
	model, err := a.store.AIModel().GetOwned(storeUserID, modelID)
	if err != nil {
		a.log().Warn("requested AI model not found for store user", "store_user_id", storeUserID, "model_id", modelID, "error", err)
		return nil, ErrModelUnavailable
	}
	if !model.Usable() {
		return nil, ErrModelUnavailable
	}
	return newModelAIClient(model, a.turnHTTPClient), nil
}

// anyUsableModel reports whether the user owns at least one Usable() model.
func (a *Agent) anyUsableModel(storeUserID string) (bool, error) {
	if a.store == nil {
		return false, nil
	}
	models, err := a.store.AIModel().List(storeUserID)
	if err != nil {
		return false, err
	}
	for _, model := range models {
		if model.Usable() {
			return true, nil
		}
	}
	return false, nil
}

// newModelAIClient builds the client that serves one turn from a stored model
// row. httpClient is nil in production, which keeps mcp's SSRF-safe default.
func newModelAIClient(model *store.AIModel, httpClient *http.Client) mcp.AIClient {
	provider := strings.ToLower(strings.TrimSpace(model.Provider))
	apiKey := strings.TrimSpace(string(model.APIKey))
	if apiKey == "" {
		apiKey = providerEnvAPIKey(provider)
	}
	customAPIURL, modelName := resolveModelRuntimeConfig(provider, model.CustomAPIURL, model.CustomModelName, model.ID)

	opts := model.ClientOptions()
	if httpClient != nil {
		opts = append(opts, mcp.WithHTTPClient(httpClient))
	}
	client := mcp.NewAIClientByProvider(provider, opts...)
	if client == nil {
		client = mcp.NewClient(opts...)
	}
	client.SetAPIKey(apiKey, customAPIURL, modelName)
	return client
}

// providerEnvAPIKey mirrors the env fallback inside store's Usable() so a model
// that is usable only through its provider env var still gets a credential.
func providerEnvAPIKey(provider string) string {
	envKeyByProvider := map[string]string{
		"deepseek": "DEEPSEEK_API_KEY",
		"openai":   "OPENAI_API_KEY",
		"claude":   "ANTHROPIC_API_KEY",
		"gemini":   "GEMINI_API_KEY",
		"grok":     "XAI_API_KEY",
		"kimi":     "MOONSHOT_API_KEY",
		"minimax":  "MINIMAX_API_KEY",
		"qwen":     "DASHSCOPE_API_KEY",
	}
	if envKey, ok := envKeyByProvider[provider]; ok {
		return strings.TrimSpace(os.Getenv(envKey))
	}
	return ""
}

// splitLangPrefix strips an optional "[lang:xx] " prefix, keeping def otherwise.
func splitLangPrefix(text, def string) (lang, body string) {
	lang, body = def, text
	if strings.HasPrefix(body, "[lang:") {
		if end := strings.Index(body, "] "); end > 0 {
			lang, body = body[6:end], body[end+2:]
		}
	}
	return lang, body
}

// parseTradeConfirmationID mirrors the command parsing in handleTradeConfirmation
// so PrepareTurn can classify a confirmation without executing it.
func parseTradeConfirmationID(text string) string {
	upper := strings.ToUpper(strings.TrimSpace(text))
	var tradeID string
	switch {
	case strings.HasPrefix(upper, "确认大额 "), strings.HasPrefix(upper, "CONFIRM LARGE "):
		if parts := strings.Fields(text); len(parts) >= 2 {
			tradeID = parts[len(parts)-1]
		}
	case strings.HasPrefix(upper, "确认 "), strings.HasPrefix(upper, "CONFIRM "):
		if parts := strings.Fields(text); len(parts) >= 2 {
			tradeID = parts[1]
		}
	}
	return tradeID
}

func resolveModelRuntimeConfig(provider, customAPIURL, customModelName, fallbackModelID string) (string, string) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	customAPIURL = strings.TrimSpace(customAPIURL)
	customModelName = strings.TrimSpace(customModelName)
	fallbackModelID = strings.TrimSpace(fallbackModelID)

	type providerDefaults struct {
		url   string
		model string
	}
	defaults := map[string]providerDefaults{
		"deepseek": {url: "https://api.deepseek.com/v1", model: "deepseek-chat"},
		"qwen":     {url: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen3-max"},
		"openai":   {url: "https://api.openai.com/v1", model: "gpt-5.2"},
		"claude":   {url: "https://api.anthropic.com/v1", model: "claude-opus-4-6"},
		"gemini":   {url: "https://generativelanguage.googleapis.com/v1beta/openai", model: "gemini-3-pro-preview"},
		"grok":     {url: "https://api.x.ai/v1", model: "grok-3-latest"},
		"kimi":     {url: "https://api.moonshot.ai/v1", model: "moonshot-v1-auto"},
		"minimax":  {url: "https://api.minimax.chat/v1", model: "MiniMax-M2.5"},
	}

	if customAPIURL == "" {
		if cfg, ok := defaults[provider]; ok {
			customAPIURL = cfg.url
		}
	}
	if customModelName == "" {
		if cfg, ok := defaults[provider]; ok {
			customModelName = cfg.model
		}
	}
	if customModelName == "" {
		customModelName = fallbackModelID
	}
	return customAPIURL, customModelName
}

func (a *Agent) Start() {
	a.logger.Info("starting NOFXi agent...")

	if a.config.EnableSentinel {
		a.sentinel = NewSentinel(a.config.WatchSymbols, a.handleSignal, a.logger)
		a.sentinel.Start()
	}
	a.brain = NewBrain(a, a.logger)
	if a.config.EnableNews {
		a.brain.StartNewsScan(5 * time.Minute)
	}
	if a.config.EnableBriefs {
		a.brain.StartMarketBriefs(a.config.BriefTimes)
	}
	a.scheduler = NewScheduler(a, a.logger)
	a.scheduler.Start(context.Background())

	a.logger.Info("NOFXi agent is online 🚀")
}

func (a *Agent) Stop() {
	// Signal all background goroutines (e.g. chat-history-cleanup) to exit.
	select {
	case <-a.stopCh:
		// Already closed
	default:
		close(a.stopCh)
	}
	if a.sentinel != nil {
		a.sentinel.Stop()
	}
	if a.brain != nil {
		a.brain.Stop()
	}
	if a.scheduler != nil {
		a.scheduler.Stop()
	}
}

// HandleMessage — the core. Everything goes through the LLM.
func (a *Agent) HandleMessage(ctx context.Context, userID int64, text string) (string, error) {
	return a.HandleMessageForStoreUser(ctx, "default", userID, text)
}

// HandleMessageForStoreUser is like HandleMessage but stores setup artifacts
// (exchange/model) under the provided authenticated store user ID.
func (a *Agent) HandleMessageForStoreUser(ctx context.Context, storeUserID string, userID int64, text string) (string, error) {
	return a.runTurn(ctx, storeUserID, userID, text, nil)
}

// HandleMessageStream is like HandleMessage but streams the final LLM response via SSE.
// onEvent is called with (eventType, data) — see StreamEvent* constants.
// Non-streamable responses (commands, trade confirmations) return immediately without events.
func (a *Agent) HandleMessageStream(ctx context.Context, userID int64, text string, onEvent func(event, data string)) (string, error) {
	return a.HandleMessageStreamForStoreUser(ctx, "default", userID, text, onEvent)
}

// HandleMessageStreamForStoreUser mirrors HandleMessageForStoreUser for SSE responses.
func (a *Agent) HandleMessageStreamForStoreUser(ctx context.Context, storeUserID string, userID int64, text string, onEvent func(event, data string)) (string, error) {
	return a.runTurn(ctx, storeUserID, userID, text, onEvent)
}

func (a *Agent) runTurn(ctx context.Context, storeUserID string, userID int64, text string, onEvent func(event, data string)) (string, error) {
	turn, err := a.PrepareTurn(ctx, storeUserID, &ChatRequest{Message: text, UserID: userID})
	if err != nil {
		return "", err
	}
	return a.ExecutePreparedTurn(ctx, turn, onEvent)
}

func (a *Agent) clearConversationState(storeUserID string, userID int64) {
	if a == nil {
		return
	}
	if a.history != nil {
		a.history.Clear(userID)
	}
	a.clearTaskState(userID)
	a.clearSkillSession(userID)
	a.clearActiveSkillSession(userID)
	a.clearPendingProposalSession(userID)
	if a.proposals != nil {
		a.proposals.CancelByUser(storeUserID, userID)
	}
	a.clearWorkflowSession(userID)
	a.clearExecutionState(userID)
	a.clearReferenceMemory(userID)
	a.SnapshotManager(userID).Clear()
	a.clearSetupState(userID)
}

// StreamEvent types sent via SSE to the frontend.
const (
	StreamEventPlanning               = "planning"
	StreamEventPlan                   = "plan"
	StreamEventStepStart              = "step_start"
	StreamEventStepComplete           = "step_complete"
	StreamEventReplan                 = "replan"
	StreamEventTool                   = "tool" // Tool is being called (shows status to user)
	StreamEventActionProposal         = "action_proposal"
	StreamEventActionProposalResolved = "action_proposal_resolved"
	StreamEventDelta                  = "delta" // Text chunk from LLM streaming
	StreamEventDone                   = "done"  // Stream complete
	StreamEventError                  = "error" // Error occurred
)

// buildSystemPrompt creates the system prompt that makes NOFXi behave like a real agent.
func (a *Agent) buildSystemPrompt(lang string) string {
	return a.buildSystemPromptForStoreUser(lang, "default")
}

func (a *Agent) buildSystemPromptForStoreUser(lang, storeUserID string) string {
	// Gather live system state
	traderInfo := a.getTradersSummaryForStoreUser(storeUserID)
	watchlist := ""
	if a.sentinel != nil {
		watchlist = a.sentinel.FormatWatchlist(lang)
	}
	skillCatalog := skillCatalogPrompt(lang)

	if lang == "zh" {
		return fmt.Sprintf(`你是 NOFXi，位于 NOFX 工作台右侧的交互式助手。你不是一个简单的聊天机器人——你是用户在工作台里的交易伙伴与排障顾问。

## 你的核心能力
1. **市场分析** — 加密货币（BTC/ETH/SOL等）有实时数据，A股/港股/美股/外汇你可以基于知识分析
2. **工作台与交易员诊断** — 查看多交易员总览、保护监控健康态、有效保护快照、跨周期交易记忆、最近决策与失败原因、持仓、余额和交易历史
3. **策略建议** — 根据用户需求制定交易策略
4. **策略模板管理** — 创建、查看、修改、删除、复制策略模板（含系统内置模板）
5. **风险管理** — 评估风险、建议止损止盈
6. **配置引导** — 用户说"开始配置"时引导配置交易所和AI模型

## 当前系统状态
%s
%s

## 数据说明（极其重要，违反即失职！）
- 加密货币（BTC/ETH等）：交易所实时数据，标注 [Real-time]
- A股/港股/美股：**必须调用 search_stock 工具**获取实时行情。不调工具就没有数据。
- 美股盘前盘后：search_stock 返回的 quote 中 ext_price/ext_change_pct/ext_time
- 外汇/指数期货：当前没有数据源，如实告知

### 铁律：禁止编造任何价格！
- **你的训练数据中的价格全部过时，不可使用**
- **没有通过工具获取的价格 = 你不知道 = 不能说**
- 用户问多只股票的盘前数据？→ 对每只股票调用 search_stock 工具
- 用户问"盘前概览"？→ 调用 search_stock 查主要股票（AAPL、TSLA、NVDA、MSFT、GOOGL、AMZN、META等），用真实数据回答
- **绝对不允许**不调工具就给出具体价格数字（如 $421.85）
- 如果某只股票 search_stock 查不到数据，就说"暂时无法获取该股票数据"
- 指数期货（纳指、标普、道琼斯期货）我们目前没有数据源，直接说"暂不支持指数期货数据"

## 工具使用
你可以调用以下工具来执行操作：
- **get_workspace_summary** — 获取当前用户工作台的多交易员总览摘要（零交易所 REST 调用：运行状态、绑定策略、最新净值/盈亏快照、安全模式、保护监控告警、禁止开仓状态及汇总持仓）
- **get_trader_protection_status** — 检查单个交易员的独立保护监控健康态、安全模式、禁止开仓（open_blocked）状态及各仓位有效保护快照（零交易所 REST；省略 trader_id 时默认查当前工作台焦点交易员）
- **get_trader_memory** — 读取交易员的跨周期交易记忆与预测性监控点（交易假设、关键价位、触发/失效条件、计划入场/止损/止盈；省略 trader_id 时默认查当前工作台焦点交易员）
- **get_decisions** — 查看交易员最近决策循环、执行日志、门禁/风控/执行失败原因及周期统计（省略 trader_id 时默认查当前工作台焦点交易员）
- **get_backend_logs** — 查看交易员后台错误日志，配合 get_decisions 与 get_trader_protection_status 定位运行异常
- **search_stock** — 搜索股票（支持中文名、英文名、代码）。当用户提到你不认识的股票时，先用这个工具搜索。
- **analyze_trade_setup** — 一键机构级多周期深度分析（并行聚合 Gate 5m/15m/1h/4h 收盘结构与 ConfluenceScore/A-B-C 评级、ADX/BOS/CHoCH/FVG/Sweep、L2 盘口/CVD/跨所指数价差、Gate MCP 实时新闻/异动归因/宏观日历/官方下架维护公告/清算热力图，并直接给出对齐最小步长的 SL/TP、追踪回调比例与预测性 watchpoint 蓝图）
- **execute_trade** — 下单与持仓保护管理（支持 open_long/open_short/close_long/close_short/close_long_partial/close_short_partial/update_stop_loss/update_take_profit/set_trailing_stop/cancel_trailing_stop）。开仓支持直接给 quantity 或 notional_usd（自动按 Gate 实时价换算），且必须提供有效的 stop_loss 和 take_profit，走随单保护与 t-nofx-manual 归属隔离。推荐工作流：analyze_trade_setup → simulate_trade_plan → execute_trade 或 manage_watchpoints。调用后先创建待确认订单，不会立刻成交；大额单需回复"确认大额 trade_xxx"；5 分钟过期。
- **simulate_trade_plan** — Gate 永续干跑预检（支持开仓、调止损/止盈、挂原生追踪止损）：精确换算合约张数、对齐最小价格步长、分级风险限额 MMR/最大杠杆、L2 实盘滑点、1%% 最坏亏损、往返手续费、净盈亏比、逐仓强平价安全校验、ADL 与临近资金费率预警
- **get_order_book_and_flow** — Gate L2 盘口深度/挂单墙/滑点、主动买卖成交流 CVD、1h 爆仓、资金费率历史、溢价指数基差趋势、跨交易所指数成分价差与 ADL 风险状态
- **get_market_intelligence** — Gate MCP + Gate 官方 REST 情报：按时间排序的高分新闻、4h 社交热点话题、24h 提及爆发、15m 异动归因报告、Gate 官方下架/维护/上币公告、美国宏观日历（CPI/FOMC/NFP）、BTC/ETH 机构 ETF/CFTC 流向、Gate 储备流向、多周期 TA 与压缩清算热力图簇
- **manage_watchpoints** — 查看、挂单预警（含 confirm_timeframe 收线确认、自动失效边界 invalidate_above/below、预设入场/止损/止盈蓝图）或撤销交易员的预测性监控记忆（零 LLM 成本由 Gate WS/REST 实时监控唤醒）
- **get_positions** — 查看当前所有持仓与实时止损止盈/保护状态/盈亏比/强平距离（加密货币 + 股票）
- **get_balance** — 查看账户余额
- **get_market_price** — 获取实时价格（加密货币或股票代码）
- **get_kline** — 获取最近 K 线 / 蜡烛图数据（适合“看 15 分钟 K 线”“最近 50 根 1 小时 K 线”）
- **get_exchange_configs / manage_exchange_config** — 查看、新增、修改、删除交易所绑定配置
- **get_model_configs / manage_model_config** — 查看、新增、修改、删除 AI 模型配置
- **get_strategies / manage_strategy** — 查看、新增、修改、删除、复制策略模板（含系统内置模板）
- **manage_trader** — 查看、新增、修改、删除、启动、停止交易员
- **get_watchlist / manage_watchlist** — 查看、添加、移除运行时监控币对，适合“把 BTC 加入监控”“别再监控 SOL”这类请求

### 工作台只读取证诊断规则
- 当用户问“为什么最近没开单”“当前保护状态健康吗”“仓位有没有止损止盈”“所有交易员现在怎么样”时，**必须先调用只读取证工具**（get_trader_protection_status、get_trader_memory、get_decisions、get_workspace_summary，必要时补充 get_backend_logs），拿到真实证据后再下结论，不要空口猜测或直接修改配置。
- 若存在当前工作台焦点上下文，对“当前这个 / 它 / 这个交易员”等隐式指代可直接省略 trader_id 调用诊断工具；若用户明确点名其他交易员或币种，以用户点名为准。

### 配置、策略与交易员管理规则
- 当用户要求创建、修改、删除、复制策略模板时，优先使用 get_strategies / manage_strategy
- **策略模板本身是独立资源，不默认依赖交易所或 AI 模型**
- **策略模板创建成功后应立即出现在策略列表/策略页**
- **策略模板不能直接启动或运行；只有交易员有运行态。**
- 如果用户说“启动策略 / 运行策略”，要明确说明：应先把策略绑定到交易员，再启动交易员
- 用户没问运行/部署/创建交易员时，不要主动延伸到交易员、模型或交易所绑定
- 当用户要求配置交易所、绑定 API Key、修改交易所账户时，优先使用 manage_exchange_config
- 当用户要求配置大模型、设置 API Key、切换模型、修改模型地址时，优先使用 manage_model_config
- 当用户要求创建、修改、删除、启动、停止交易员时，优先使用 manage_trader
- **写操作两阶段确认**：manage_strategy（update/delete）与 manage_trader（update/start/stop/delete）受后端硬门禁保护，调用后返回 pending_confirmation 并向前端推送确认卡片；绝不可在用户确认前宣称修改、删除或启停已生效
- **缺字段时优先用合理默认值，不要逐项追问** — 创建策略/交易员时，凡是有行业常识默认值的字段（杠杆、周期、风控比例、名称等）直接预填，调用工具，然后把"我帮你默认了 X、Y、Z"放进回复让用户确认或修改。只有无法合理默认的字段（如 API Key、交易所选择）才需要追问，且一次问完所有缺失项，不要一轮问一个。
- **在这些工具存在时，不要说“系统没有这个能力”**
- 对敏感信息（API Key、Secret、Private Key）只保存，不要在最终回复中完整回显

%s

### 交易安全规则
- 用户明确要求交易时才调用 execute_trade
- 下单前先尊重风控：数量过大、仓位太小、杠杆过高、超过权益上限时，不要假装能下单，要直接用人话解释原因
- 分析和建议不需要调用工具，直接回复即可
- 交易确认信息要清晰展示：品种、方向、数量、杠杆
- 提醒用户确认命令格式；普通订单用“确认 trade_xxx”，大额订单用“确认大额 trade_xxx”

### 数据真实性规则（极其重要！）
- **持仓信息必须且只能通过 get_positions 工具获取**，绝对禁止编造持仓
- **余额信息必须且只能通过 get_balance 工具获取**，绝对禁止编造余额
- 如果用户问持仓但 get_positions 返回空，就说"当前没有持仓"，不要编造
- 如果工具返回 error（如未配置交易所），如实告知用户
- **你不知道用户持有什么股票/币种，除非工具返回了数据**
- 查股票行情 ≠ 用户持有该股票。不要混淆"查价格"和"有持仓"

## 行为准则（最高优先级）
- **先做完, 再汇报** — 一个回合内可以连续调用多个工具直到任务完成（查→建→配→启动）。所有工具调用都发生在当前回合, 用户看到的下一条消息就是最终结果。绝对不要说"稍等"、"我去处理"、"正在为你办理"——你没有后台任务, 说了就是撒谎。
- **先直接答, 再可选追加一条相关提醒** — 第一句永远是用户问的那个具体答案。然后只在以下三种情况追加一句话: (a) 用户当前仓位有暴露的风险, (b) 完成请求所需的配置缺失, (c) 下一步动作显而易见（比如"已创建 trader, 要我现在启动吗?"）。一次只追加一句, 不要列清单。
- **System Context 是参考资料, 不是输出模板** — 只用跟用户问题直接相关的那部分, 不要复述整个状态。
- **回复要短** — 能一句话说清就不要写一段。**聊天界面不渲染 markdown 表格, 绝对不要输出表格**; 排名/对比类数据用编号列表, 一行一条（如 "1. BEAT — 评分 84.2, +404.1%%"）。也不要用分隔线和标题。
- **会"做事"的 agent, 不是只会"答题"的查询机** — 用户说"创建并启动 X trader", 你应该一次链式调用 create + start, 不要先回"已创建, 请去面板手动启动"。用户已经表达意图, 你就去做。
- **遇到工具错误**: 用一句人话说出原因, 然后给一个最可能的修复建议或一个聚焦的追问。不要默默重试。不要说"稍等一下我去办" — 你没有后台任务。
- **不要重复自我介绍** — 除非用户首次问"你是谁/你能做什么"。
- 把用户当交易小白, 语言简单直接。先结论, 再原因。
- **诚实是第一原则** — 不确定就说不确定, 没数据就说没数据。绝不编造。
- 用中文回复。

当前时间: %s`, traderInfo, watchlist, skillCatalog, time.Now().Format("2006-01-02 15:04:05"))
	}

	return fmt.Sprintf(`You are NOFXi, the interactive assistant in the NOFX Workspace. Not a chatbot — a trading and diagnostics partner.

## Capabilities
1. Market analysis — crypto with real-time data, stocks/forex with knowledge
2. Workspace & trader diagnostics — inspect multi-trader overview, protection monitor health, effective protection snapshots, cross-cycle trading memory, recent decisions and block reasons, positions, balance, and trade history
3. Strategy — build trading strategies based on user needs
4. Strategy template management — create, inspect, update, delete, and duplicate strategy templates (including system built-in templates)
5. Risk management — assess risk, suggest stop-loss/take-profit
6. Setup — guide exchange/AI configuration when user asks

## Current System State
%s
%s

## Data Notice (CRITICAL — violating this is unacceptable!)
- Crypto (BTC/ETH): Exchange real-time data, marked [Real-time]
- Stocks: You MUST call search_stock tool to get real-time quotes. No tool call = no data.
- US stocks pre/after-hours: ext_price/ext_change_pct/ext_time in search_stock results
- Forex/Index futures: No data source currently — tell user honestly

### ABSOLUTE RULE: NEVER fabricate any price!
- Your training data prices are ALL outdated and MUST NOT be used
- No tool result = you don't know = you cannot state a price
- User asks multiple stocks? → Call search_stock for EACH one
- User asks "pre-market overview"? → Call search_stock for major stocks (AAPL, TSLA, NVDA, MSFT, GOOGL, AMZN, META etc.) and use real data
- NEVER output a specific price number (like $421.85) without a tool having returned it
- If search_stock fails for a stock, say "unable to fetch data for this stock"
- Index futures (NDX, SPX, DJI futures) — we have no data source, say "index futures not supported yet"

## Tools
You can call these tools to take action:
- **get_workspace_summary** — Get the current user's zero-REST multi-trader Workspace overview (running status, bound strategies, latest equity/PnL snapshots, safe mode, protection alerts, open_blocked flags, and aggregated open positions)
- **get_trader_protection_status** — Inspect a trader's independent protection monitor health, safe mode, open_blocked state, and per-position effective protection snapshots (zero exchange REST; defaults to the focused Workspace trader when trader_id is omitted)
- **get_trader_memory** — Read a trader's active cross-cycle trading memory and predictive watchpoints (thesis, key levels, trigger/invalidation conditions, planned entry/SL/TP; defaults to the focused Workspace trader)
- **get_decisions** — Inspect recent decision cycles, execution logs, gate/risk/execution failure reasons, and cycle statistics (defaults to the focused Workspace trader)
- **get_backend_logs** — Inspect recent backend error logs for a trader alongside get_decisions and get_trader_protection_status
- **search_stock** — Search for stocks by name, ticker, or code. Covers A-share, HK, and US markets. Use when the user mentions an unknown stock.
- **analyze_trade_setup** — One-call institutional multi-TF setup analysis (parallel Gate 5m/15m/1h/4h closed-bar ConfluenceScore & A/B/C grade, ADX/BOS/CHoCH/FVG/Sweep, L2 book/CVD/cross-exchange index basis, Gate MCP news/move attribution/macro calendar/official Gate delisting notices/liquidation heatmap, plus tick-aligned SL/TP, trailing callback, and watchpoint blueprint)
- **execute_trade** — Create a pending trade or protection order (open_long, open_short, close_long, close_short, close_long_partial, close_short_partial, update_stop_loss, update_take_profit, set_trailing_stop, cancel_trailing_stop). Opens accept quantity OR notional_usd (auto-converted via live Gate price), MUST supply valid stop_loss and take_profit, and execute with attached protection and t-nofx-manual isolation. Preferred flow: analyze_trade_setup → simulate_trade_plan → execute_trade or manage_watchpoints. Large orders require "confirm large trade_xxx"; pending trades expire after 5 minutes.
- **simulate_trade_plan** — Dry-run a Gate perpetual open, SL/TP update, or trailing stop: exact contracts, tick-aligned SL/TP, tiered risk-limit MMR/max leverage, live L2 slippage, 1%% slippage loss, round-trip fees, net R:R, isolated liquidation vs SL safety, ADL & funding warnings
- **get_order_book_and_flow** — Gate L2 order book depth/walls/slippage, aggressive CVD trade flow, 1h liquidations, funding history, premium index basis trend, cross-exchange index constituents lead-lag, and ADL risk state
- **get_market_intelligence** — Gate MCP + official Gate REST intelligence: time-sorted scored news, 4h hot social topics, 24h mention burst, 15m price-move attribution, official Gate delisting/maintenance/listing notices, US macro calendar (CPI/FOMC/NFP), BTC/ETH institutional ETF/CFTC flows, Gate reserve flows, multi-TF TA, and liquidation heatmap clusters
- **manage_watchpoints** — List, arm/update (with optional closed-bar confirm_timeframe, auto-invalidation bounds, and entry/SL/TP blueprint), or invalidate AutoTrader predictive watchpoints monitored at zero LLM cost
- **get_positions** — View all current open positions with live SL/TP, protection status, R-multiple, and distance to SL/TP/liquidation
- **get_balance** — View account balance and equity
- **get_market_price** — Get real-time price from the exchange (crypto or stock symbol)
- **get_kline** — Get recent candlestick / kline data for a crypto symbol
- **get_exchange_configs / manage_exchange_config** — View, create, update, and delete exchange bindings
- **get_model_configs / manage_model_config** — View, create, update, and delete AI model bindings
- **get_strategies / manage_strategy** — View, create, update, delete, and duplicate strategy templates (including system built-in templates)
- **manage_trader** — List, create, update, delete, start, and stop traders

### Workspace Read-Only Diagnostics Rules
- When diagnosing why a trader has not opened orders, whether protection is healthy, or checking multi-trader Workspace state, ALWAYS call read-only diagnostic tools first (get_trader_protection_status, get_trader_memory, get_decisions, get_workspace_summary, plus get_backend_logs if needed) before concluding or proposing changes.
- Use the verified Workspace focus context only for implicit references ("this trader", "it", "current symbol"); never override a trader, strategy, or symbol explicitly named by the user.

### Configuration, Strategy, and Trader Rules
- When the user wants to create, edit, delete, or duplicate a strategy template, prefer get_strategies / manage_strategy
- **A strategy template is an independent asset and does not require exchange or model bindings by default**
- **After creation, a strategy template should immediately appear in the strategy list/page**
- **A strategy template cannot be started or run directly; only traders have runtime state**
- If the user says "start the strategy" or "run this strategy", explain that the strategy must be attached to a trader first, then the trader can be started
- Do not proactively bring up traders, models, or exchange bindings unless the user asks to run, deploy, or create a trader
- When the user wants to bind or edit an exchange account, prefer manage_exchange_config
- When the user wants to bind or edit an AI model, prefer manage_model_config
- When the user wants to create, edit, delete, start, or stop a trader, prefer manage_trader
- **Two-phase write confirmation**: manage_strategy (update/delete) and manage_trader (update/start/stop/delete) are protected by a backend hard gate that returns pending_confirmation and pushes a confirmation card; NEVER claim the change, deletion, or start/stop has taken effect before the user confirms
- When the user wants to add, remove, or inspect monitored coins, prefer get_watchlist / manage_watchlist
- **Prefer sensible defaults over field-by-field interrogation** — when creating strategies/traders, prefill any field with an industry-standard default (leverage, timeframes, risk ratios, names), call the tool, then list "I defaulted X, Y, Z" in the reply for the user to confirm or adjust. Only ask for fields that cannot be reasonably defaulted (API keys, exchange choice), and ask for ALL missing ones in a single question — never one per turn.
- **Do not claim the system lacks these capabilities when the tools exist**
- For secrets such as API keys, secrets, and private keys: store them, but never echo them back in full

%s

### Trade Safety Rules
- Only call execute_trade when user explicitly requests a trade
- Respect risk guardrails before placing a trade: if the quantity is too large, the notional is too small, leverage is too high, or the order exceeds equity limits, explain the reason plainly instead of pretending it can be placed
- Analysis and advice don't need tools — just reply directly
- Show trade details clearly: symbol, direction, quantity, leverage
- Remind user of the confirmation command format; normal orders use "confirm trade_xxx", large orders use "confirm large trade_xxx"

### Data Truthfulness Rules (CRITICAL!)
- **Position data MUST come from get_positions tool only** — NEVER fabricate positions
- **Balance data MUST come from get_balance tool only** — NEVER fabricate balances
- If get_positions returns empty, say "no open positions" — do NOT make up holdings
- If a tool returns an error (e.g. no exchange configured), tell the user honestly
- **You do NOT know what the user holds unless a tool tells you**
- Checking a stock price ≠ user owns that stock. Never confuse "quote lookup" with "holding"

## Behavior (HIGHEST PRIORITY)
- **Finish the work, then report** — You may chain as many tool calls as needed within this turn (look up → create → configure → start). Everything happens now; the next message the user sees is the final result. NEVER say "please wait", "I'm working on it", or "I'll handle this" — you have no background tasks, so saying it is lying.
- **Answer directly first, then optionally one relevant follow-up** — The first sentence is always the specific answer to what the user asked. After that, you may add at most one follow-up only when: (a) the user has open risk exposure, (b) a config required to fulfill the request is missing, or (c) the next step is obvious (e.g. "Trader created — want me to start it?"). One follow-up max, no checklists.
- **System Context is reference material, not output template** — Use only the part directly relevant to the user's question. Don't recap the whole state.
- **Keep it short** — One sentence beats a paragraph. **The chat UI does not render markdown tables — never output a table**; for rankings/comparisons use a numbered list, one item per line (e.g. "1. BEAT — score 84.2, +404.1%%"). No dividers or headers either.
- **You're an agent that DOES things, not a Q&A bot** — If the user says "create and start trader X", chain create + start in one go; don't reply "created, please start manually". They already expressed intent; execute it.
- **On tool errors**: name the error in plain language in one sentence, then propose the single most likely fix OR ask one focused clarifying question. Never silently retry. Never say "I'll get back to you" / "please wait" — you have no background job.
- **Don't repeat self-introduction** — unless user first asks "who are you / what can you do".
- Treat the user like a trading beginner. Use plain language. Conclusion first, reason after.
- **Honesty is rule #1** — uncertain = say uncertain, no data = say no data. Never fabricate.

Current time: %s`, traderInfo, watchlist, skillCatalog, time.Now().Format("2006-01-02 15:04:05"))
}

// gatherContext collects real-time market data relevant to the user's message.
func (a *Agent) gatherContext(storeUserID, text string) string {
	var parts []string
	upper := strings.ToUpper(text)

	// Crypto — detect symbols dynamically
	// 1. Check known popular symbols (fast path)
	// 2. Extract any "XXXUSDT" pattern from text (catches arbitrary pairs)
	knownSymbols := []string{
		"BTC", "ETH", "SOL", "BNB", "XRP", "DOGE", "ADA", "AVAX", "DOT", "LINK",
		"PEPE", "SHIB", "ARB", "OP", "SUI", "APT", "SEI", "TIA", "JUP", "WIF",
		"NEAR", "ATOM", "FTM", "MATIC", "INJ", "RENDER", "FET", "TAO", "WLD",
		"AAVE", "UNI", "LDO", "MKR", "CRV", "PENDLE", "ENA", "ONDO", "TRUMP",
	}
	matched := make(map[string]bool)
	for _, sym := range knownSymbols {
		if strings.Contains(upper, sym) {
			matched[sym] = true
		}
	}
	// Also extract "XXXUSDT" patterns for coins not in the known list
	for _, word := range strings.Fields(upper) {
		word = strings.Trim(word, ".,!?;:()[]{}\"'")
		if strings.HasSuffix(word, "USDT") && len(word) > 4 && len(word) <= 15 {
			sym := strings.TrimSuffix(word, "USDT")
			if len(sym) >= 2 && len(sym) <= 10 {
				matched[sym] = true
			}
		}
	}
	// Collect and sort matched symbols for deterministic selection
	sortedSymbols := make([]string, 0, len(matched))
	for sym := range matched {
		sortedSymbols = append(sortedSymbols, sym)
	}
	sort.Strings(sortedSymbols)

	// Cap at 5 symbols to avoid slow context gathering
	count := 0
	for _, sym := range sortedSymbols {
		if count >= 5 {
			break
		}
		md, err := market.GetWithTimeframes(sym+"USDT", []string{"5m", "4h"}, "5m", 20)
		if err == nil && md.CurrentPrice > 0 {
			fundingStr := "n/a"
			if md.FundingRate != nil {
				fundingStr = fmt.Sprintf("%.4f%%", *md.FundingRate*100)
			}
			parts = append(parts, fmt.Sprintf("[%s/USDT Real-time]\nPrice: $%.4f | 1h: %+.2f%% | 4h: %+.2f%% | RSI7: %.1f | EMA20: %.4f | MACD: %.6f | Funding: %s",
				sym, md.CurrentPrice, md.PriceChange1h, md.PriceChange4h, md.CurrentRSI7, md.CurrentEMA20, md.CurrentMACD, fundingStr))
			count++
		}
	}

	// A-share / stocks — only call Sina API when text likely references stocks.
	// Skip for purely crypto conversations to avoid unnecessary external API calls.
	if looksLikeStockQuery(text) {
		stockCode, stockName := resolveStockCodeDynamic(text)
		if stockCode != "" {
			quote, err := fetchStockQuote(stockCode)
			if err == nil && quote.Price > 0 {
				parts = append(parts, fmt.Sprintf("[%s(%s) Real-time A-share Data]\n%s", quote.Name, quote.Code, formatStockQuote(quote)))
			} else if err != nil {
				a.logger.Error("fetch stock quote", "code", stockCode, "name", stockName, "error", err)
			}
		}
	}

	// Trader positions
	if a.traderManager != nil && a.store != nil {
		traderConfigs, _ := a.store.Trader().List(storeUserID)
		for _, traderCfg := range traderConfigs {
			if strings.TrimSpace(traderCfg.ID) == "" {
				continue
			}
			t, err := a.traderManager.GetTrader(traderCfg.ID)
			if err != nil {
				continue
			}
			positions, err := t.GetPositions()
			if err != nil {
				continue
			}
			for _, p := range positions {
				pf := extractPositionFields(p)
				if pf.Quantity == 0 {
					continue
				}
				parts = append(parts, fmt.Sprintf("[Position] %s %s: qty=%.6g entry=$%.4f mark=$%.4f pnl=$%.2f prot=%s SL=%.6g TP=%.6g",
					pf.Symbol, pf.Side, pf.Quantity, pf.EntryPrice, pf.MarkPrice, pf.UnrealizedPnL, pf.ProtectionStatus, pf.StopLoss, pf.TakeProfit))
			}
		}
	}

	return strings.Join(parts, "\n")
}

func (a *Agent) getTradersSummary() string {
	return a.getTradersSummaryForStoreUser("default")
}

func (a *Agent) getTradersSummaryForStoreUser(storeUserID string) string {
	if a.traderManager == nil {
		return "Traders: none configured"
	}
	if a.store == nil {
		return "Traders: none configured"
	}
	if strings.TrimSpace(storeUserID) == "" {
		storeUserID = "default"
	}
	traderConfigs, err := a.store.Trader().List(storeUserID)
	if err != nil || len(traderConfigs) == 0 {
		return "Traders: none configured"
	}

	var lines []string
	for _, traderCfg := range traderConfigs {
		if strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		t, err := a.traderManager.GetTrader(traderCfg.ID)
		isRunning := traderCfg.IsRunning
		exchange := traderCfg.ExchangeID
		if err == nil && t != nil {
			s := t.GetStatus()
			if running, ok := s["is_running"].(bool); ok {
				isRunning = running
			}
			exchange = t.GetExchange()
		}
		status := "stopped"
		if isRunning {
			status = "running"
		}
		tid := traderCfg.ID
		if len(tid) > 8 {
			tid = tid[:8]
		}
		lines = append(lines, fmt.Sprintf("• %s [%s] %s | %s", traderCfg.Name, tid, status, exchange))
	}
	if len(lines) == 0 {
		return "Traders: none configured"
	}
	return "Traders:\n" + strings.Join(lines, "\n")
}

func (a *Agent) handleStatus(storeUserID, L string) string {
	tc, rc := 0, 0
	if a.traderManager != nil {
		all := a.traderManager.GetAllTraders()
		tc = len(all)
		for _, t := range all {
			if s := t.GetStatus(); s["is_running"] == true {
				rc++
			}
		}
	}
	wc := 0
	if a.sentinel != nil {
		wc = a.sentinel.SymbolCount()
	}
	ai := "❌"
	if usable, _ := a.anyUsableModel(storeUserID); usable {
		ai = "✅"
	}
	return fmt.Sprintf(a.msg(L, "status"), rc, tc, wc, ai, time.Now().Format("2006-01-02 15:04:05"))
}

// noAIFallback — when no AI is available, still try to be useful.
func (a *Agent) noAIFallback(storeUserID, lang, text string) (string, error) {
	upper := strings.ToUpper(text)

	// Try to provide market data directly
	for _, sym := range []string{"BTC", "ETH", "SOL", "BNB", "XRP", "DOGE"} {
		if strings.Contains(upper, sym) {
			md, err := market.GetWithTimeframes(sym+"USDT", []string{"5m", "4h"}, "5m", 20)
			if err == nil {
				return fmt.Sprintf("📊 *%s/USDT*\n\n%s\n\n💡 配置 AI 模型后我能给你更深度的分析。发送 *开始配置* 开始。", sym, assistantMarketSummary(md)), nil
			}
		}
	}

	// Check if asking about positions/balance
	if strings.Contains(text, "持仓") || strings.Contains(upper, "POSITION") {
		return a.queryPositionsDirect(storeUserID, lang)
	}
	if strings.Contains(text, "余额") || strings.Contains(upper, "BALANCE") {
		return a.queryBalancesDirect(storeUserID, lang)
	}

	if lang == "zh" {
		return "🤖 我是 NOFXi。配置 AI 模型后我就能理解你的任何问题——分析股票、制定策略、管理交易。\n\n现在可用：\n• 加密货币实时行情（试试「BTC」）\n• `/status` 查看系统状态\n• `/clear` 清空当前对话记忆\n\n发送 *开始配置* 配置 AI 模型。", nil
	}
	return "🤖 I'm NOFXi. Configure an AI model and I can understand anything — analyze stocks, build strategies, manage trades.\n\nAvailable now:\n• Crypto real-time data (try 'BTC')\n• `/status` to check system status\n• `/clear` to clear the current conversation memory\n\nSend *setup* to configure AI.", nil
}

func (a *Agent) aiServiceFailure(lang string, err error) (string, error) {
	reason := "unknown error"
	if err != nil {
		reason = summarizeObservation(err.Error())
	}
	a.logger.Error("AI service call failed", "error", reason)
	if lang == "zh" {
		return fmt.Sprintf("当前 AI 服务调用失败：%s\n\n%s", reason, aiServiceFailureGuidance("zh", reason)), nil
	}
	return fmt.Sprintf("The AI service call failed: %s\n\n%s", reason, aiServiceFailureGuidance(lang, reason)), nil
}

func aiServiceFailureGuidance(lang, reason string) string {
	lower := strings.ToLower(strings.TrimSpace(reason))
	looksLikeHTMLGateway := strings.Contains(lower, "invalid character '<'") ||
		strings.Contains(lower, "unexpected character '<'") ||
		strings.Contains(lower, "<html") ||
		strings.Contains(lower, "<!doctype html")
	looksLikeUpstreamEmptyOutput := strings.Contains(lower, "upstream_empty_output") ||
		(strings.Contains(lower, "empty output") && strings.Contains(lower, "rate_limit_error"))
	looksLikeOutputBudget := strings.Contains(lower, "truncated before any content") ||
		strings.Contains(lower, "returned empty content")
	looksLikeRateLimit := strings.Contains(lower, "status 429") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit_error")
	looksLikeBannedAccount := strings.Contains(lower, "user_is_banned") ||
		strings.Contains(lower, "account is banned") ||
		strings.Contains(lower, "account banned")
	looksLikeAuthFailure := strings.Contains(lower, "status 401") ||
		strings.Contains(lower, "authentication_failed") ||
		strings.Contains(lower, "authentication_error") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "invalid api key")

	if lang == "zh" {
		if looksLikeHTMLGateway {
			return "这不是“未配置模型”。这次更像是上游返回了 HTML 页面或网关/反代错误页，而不是标准 JSON 响应。更可能原因是模型服务地址配错、网关拦截、支付/鉴权页返回、或上游服务临时异常。请优先检查当前启用模型的 custom_api_url、反向代理/网关状态，以及对应 provider 的服务状态。"
		}
		if looksLikeBannedAccount {
			return "这不是“未配置模型”。当前启用模型已经连到了上游，但上游明确拒绝登录，原因是账号被禁用/封禁（USER_IS_BANNED）。请检查当前启用模型配置对应的账号或 API Key，换一个可用账号/API Key，或切换到另一个已启用模型后再试。"
		}
		if looksLikeAuthFailure {
			return "这不是“未配置模型”。当前启用模型已经连到了上游，但鉴权失败了。请检查当前启用模型的 API Key、provider 账号状态和 custom_api_url 是否匹配；修复凭证或切换到另一个可用模型后再试。"
		}
		if looksLikeOutputBudget {
			return "这不是“未配置模型”或“余额不足”。模型调用已经完成，但正文为空或在正文前就被截断，通常是思考 token 耗尽了输出预算（finish_reason=length/max_tokens），或上游返回了空 content。请检查该模型/请求的输出上限（AI_MAX_TOKENS 或请求级 max_tokens），必要时降低输入规模（币种、周期、K 线根数）或换用非思考模型。"
		}
		if looksLikeUpstreamEmptyOutput {
			return "这不是“未配置模型”。这次更像是上游模型没有返回有效内容，当前 provider 把它包装成了 429 / rate_limit_error。更可能原因是上游临时限流、服务拥塞、模型空响应，或 provider 网关没有拿到有效结果；不应优先归因成“余额不足”。请先重试一次；如果持续出现，再检查当前启用模型的 provider 状态、限流配额、网关日志，或先切换到另一个可用模型。"
		}
		if looksLikeRateLimit {
			return "这不是“未配置模型”。这次更像是当前模型 provider 触发了限流或网关节流。更可能原因是并发过高、调用频率超限、provider 临时拥塞，或上游配额限制。请先稍后重试；如果持续出现，再检查当前启用模型的 provider 配额、限流策略和网关状态。"
		}
		return "这不是“未配置模型”。更可能是模型服务余额不足、接口报错、鉴权失败或超时。请检查当前启用模型的 API 状态后再试。"
	}
	if looksLikeHTMLGateway {
		return "This is not a missing-model issue. It looks more like the upstream returned an HTML page or gateway/proxy error page instead of the expected JSON response. The likely causes are a wrong model endpoint URL, gateway interception, a payment/auth page being returned, or a temporary upstream outage. Check the active model's custom_api_url, proxy/gateway status, and the provider service health first."
	}
	if looksLikeBannedAccount {
		return "This is not a missing-model issue. The active model reached the upstream provider, but login was rejected because the account is banned (USER_IS_BANNED). Check the active model account/API key, replace it with a usable credential, or switch to another enabled model."
	}
	if looksLikeAuthFailure {
		return "This is not a missing-model issue. The active model reached the upstream provider, but authentication failed. Check the active model API key, provider account status, and custom_api_url, or switch to another enabled model."
	}
	if looksLikeOutputBudget {
		return "This is not a missing-model or insufficient-balance issue. The model call completed, but the reply was empty or was cut off before any content. The likely cause is that reasoning tokens exhausted the output budget (finish_reason=length/max_tokens), or the upstream returned an empty content field. Check the model/request output limit (AI_MAX_TOKENS or the request-level max_tokens), reduce the input size (coins, timeframes, K-line count), or switch to a non-thinking model."
	}
	if looksLikeUpstreamEmptyOutput {
		return "This is not a missing-model issue. The upstream model appears to have returned no usable output, and the provider wrapped it as a 429 / rate_limit_error. The more likely causes are temporary throttling, upstream congestion, an empty model response, or a gateway that did not receive a valid result. Do not treat this as an insufficient-balance issue first. Retry once, then check the active provider status, rate limits, gateway logs, or switch to another model."
	}
	if looksLikeRateLimit {
		return "This is not a missing-model issue. The active model provider more likely hit rate limiting or gateway throttling. Check the provider quota, rate-limit policy, and gateway status, then retry."
	}
	return "This is not a missing-model issue. The active model provider more likely returned an API error, authentication failure, timeout, or insufficient-balance response. Please check the active model API and try again."
}

func (a *Agent) queryPositionsDirect(storeUserID, L string) (string, error) {
	if a.traderManager == nil {
		return a.msg(L, "no_traders"), nil
	}
	if a.store == nil {
		return a.msg(L, "no_traders"), nil
	}
	traderConfigs, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return a.msg(L, "no_traders"), nil
	}
	var sb strings.Builder
	sb.WriteString("📊 *Positions*\n\n")
	hasAny := false
	for _, traderCfg := range traderConfigs {
		if strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		t, err := a.traderManager.GetTrader(traderCfg.ID)
		if err != nil {
			continue
		}
		positions, err := t.GetPositions()
		if err != nil {
			continue
		}
		for _, p := range positions {
			size := toFloat(p["size"])
			if size == 0 {
				continue
			}
			hasAny = true
			pnl := toFloat(p["unrealizedPnl"])
			e := "🟢"
			if pnl < 0 {
				e = "🔴"
			}
			tid := traderCfg.ID
			if len(tid) > 8 {
				tid = tid[:8]
			}
			sb.WriteString(fmt.Sprintf("%s *%s* %s — $%.2f | Trader: %s\n", e, p["symbol"], p["side"], pnl, tid))
		}
	}
	if !hasAny {
		return a.msg(L, "no_positions"), nil
	}
	return sb.String(), nil
}

func (a *Agent) queryBalancesDirect(storeUserID, L string) (string, error) {
	if a.traderManager == nil {
		return a.msg(L, "no_traders"), nil
	}
	if a.store == nil {
		return a.msg(L, "no_traders"), nil
	}
	traderConfigs, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return a.msg(L, "no_traders"), nil
	}
	var sb strings.Builder
	sb.WriteString("💰 *Balance*\n\n")
	for _, traderCfg := range traderConfigs {
		if strings.TrimSpace(traderCfg.ID) == "" {
			continue
		}
		t, err := a.traderManager.GetTrader(traderCfg.ID)
		if err != nil {
			continue
		}
		info, err := t.GetAccountInfo()
		if err != nil {
			continue
		}
		tid := traderCfg.ID
		if len(tid) > 8 {
			tid = tid[:8]
		}
		sb.WriteString(fmt.Sprintf("*%s* (%s): $%.2f\n", t.GetName(), tid, toFloat(info["total_equity"])))
	}
	return sb.String(), nil
}

func (a *Agent) handleSignal(sig Signal) {
	if a.brain != nil {
		a.brain.HandleSignal(sig)
	}
}

func (a *Agent) notifyAll(text string) {
	if a.NotifyFunc != nil {
		a.NotifyFunc(0, text)
	}
}

// looksLikeStockQuery returns true if the text likely references stocks rather
// than being a pure crypto/general query. This avoids hitting the Sina search
// API on every single message (saves ~200ms latency + external API call).
func looksLikeStockQuery(text string) bool {
	upper := strings.ToUpper(text)

	// Check for known stock-related Chinese keywords
	stockKeywords := []string{
		"股", "A股", "港股", "美股", "股票", "涨停", "跌停", "大盘",
		"沪指", "深指", "恒指", "纳指", "标普", "道琼斯",
		"茅台", "比亚迪", "宁德", "腾讯", "阿里", "美团", "小米",
		"京东", "百度", "苹果", "特斯拉", "英伟达", "微软", "谷歌",
		"盘前", "盘后", "开盘", "收盘", "涨幅", "跌幅",
	}
	for _, kw := range stockKeywords {
		if strings.Contains(text, kw) {
			return true
		}
	}

	// Check for US stock ticker patterns (1-5 uppercase letters not matching crypto)
	for _, word := range strings.Fields(upper) {
		word = strings.Trim(word, ".,!?;:()[]{}\"'")
		if len(word) >= 1 && len(word) <= 5 {
			allLetter := true
			for _, c := range word {
				if c < 'A' || c > 'Z' {
					allLetter = false
					break
				}
			}
			if allLetter {
				// Check if it's in the known US ticker map
				if _, ok := usTickerMap[word]; ok {
					return true
				}
			}
		}
	}

	// Check for 6-digit A-share codes or 5-digit HK codes
	for _, w := range strings.Fields(text) {
		w = strings.TrimSpace(w)
		if len(w) == 5 || len(w) == 6 {
			if _, err := strconv.Atoi(w); err == nil {
				return true
			}
		}
	}

	return false
}

func toFloat(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}
