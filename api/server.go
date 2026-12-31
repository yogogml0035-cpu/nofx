package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"nofx/auth"
	"nofx/crypto"
	"nofx/logger"
	"nofx/manager"
	"nofx/store"
	"nofx/trader/types"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"nofx/provider/gatemcp"
)

// Server HTTP API server
type Server struct {
	router                    *gin.Engine
	traderManager             *manager.TraderManager
	store                     *store.Store
	cryptoHandler             *CryptoHandler
	exchangeAccountStateCache *ExchangeAccountStateCache
	gateMCP                   *gatemcp.Client // Gate MCP 取数客户端；nil 时 handler 用进程单例（测试注入点）
	httpServer                *http.Server
	harnessServer             *http.Server // env-gated mTLS listener for the Harness protocol
	port                      int
	telegramReloadCh          chan<- struct{} // signal Telegram bot to reload
	authLimiter               *ipRateLimiter  // per-IP throttle for login/register
	// modelReloadMu serializes asynchronous model hot reloads started by the
	// force path; the HTTP response returns before the (potentially slow) load.
	modelReloadMu sync.Mutex
	// modelReloadWg lets tests wait for the asynchronous force reload to finish.
	modelReloadWg sync.WaitGroup
	// missingMigrationsFn defaults to store.MissingMigrations and is overridable in tests.
	missingMigrationsFn  func() ([]string, error)
	migrationGateMounted bool
}

// NewServer Creates API server
func NewServer(traderManager *manager.TraderManager, st *store.Store, cryptoService *crypto.CryptoService, port int) *Server {
	// Set to Release mode (reduce log output)
	gin.SetMode(gin.ReleaseMode)

	router := gin.Default()

	// Create crypto handler
	cryptoHandler := NewCryptoHandler(cryptoService)

	s := &Server{
		router:                    router,
		traderManager:             traderManager,
		store:                     st,
		cryptoHandler:             cryptoHandler,
		exchangeAccountStateCache: NewExchangeAccountStateCache(),
		port:                      port,
		// Auth throttle: allow a small burst (typos / page reloads) then ~1
		// attempt every 6s (10/min) sustained per IP. Generous for a human,
		// hostile to online password brute-force.
		authLimiter: newIPRateLimiter(1.0/6.0, 8),
	}
	s.missingMigrationsFn = func() ([]string, error) {
		if s.store == nil {
			return nil, nil
		}
		return s.store.MissingMigrations()
	}
	// Mount readiness gate before CORS and before every route group (including
	// routes registered later by RegisterAgentHandler).
	s.mountMigrationGate()
	router.Use(corsMiddleware())
	// The stop contract reports what the commit wrote; the post-stop protection
	// keeper gets its own probe adapter from the same exchange constructors.
	if traderManager != nil {
		traderManager.SetAdapterFactory(func(ex *store.Exchange, userID string) (types.Trader, error) {
			return buildExchangeProbeTrader(ex, userID)
		})
	}

	// Setup routes
	s.setupRoutes()

	return s
}

// corsMiddleware returns a CORS handler. Origins come from CORS_ALLOWED_ORIGINS
// (comma-separated). The literal value "*" enables permissive mode — DO NOT use
// in production: the JWT is sent via Authorization header so a wildcard ACAO
// makes stolen tokens replayable from any site.
func corsMiddleware() gin.HandlerFunc {
	raw := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	allowAny := raw == "*"
	var allowlist map[string]struct{}
	if !allowAny {
		allowlist = make(map[string]struct{})
		for _, o := range strings.Split(raw, ",") {
			o = strings.TrimSpace(o)
			if o == "" {
				continue
			}
			allowlist[o] = struct{}{}
		}
		if len(allowlist) == 0 {
			// Safe defaults for local development.
			for _, o := range []string{
				"http://localhost:3000",
				"http://127.0.0.1:3000",
				"http://localhost:5173",
				"http://127.0.0.1:5173",
			} {
				allowlist[o] = struct{}{}
			}
			logger.Warnf("[CORS] CORS_ALLOWED_ORIGINS not set; defaulting to localhost dev origins only. Set this env var for production.")
		}
		if allowAny {
			logger.Warnf("[CORS] CORS_ALLOWED_ORIGINS=* is INSECURE in production; restrict to your deployment origin(s).")
		}
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			switch {
			case allowAny:
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Set("Vary", "Origin")
			default:
				if _, ok := allowlist[origin]; ok {
					c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
					c.Writer.Header().Set("Vary", "Origin")
				}
				// Unknown origin: do not set ACAO; the browser will block.
			}
		}
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Last-Event-ID")
		c.Writer.Header().Set("Access-Control-Max-Age", "600")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusOK)
			return
		}
		c.Next()
	}
}

// setupRoutes Setup routes
func (s *Server) setupRoutes() {
	s.mountMigrationGate()
	// Ensure the auth throttle exists even when the Server was constructed
	// directly (e.g. in tests) rather than via NewServer.
	if s.authLimiter == nil {
		s.authLimiter = newIPRateLimiter(1.0/6.0, 8)
	}

	// API route group
	api := s.router.Group("/api")
	// Harness internal protocol (mTLS only; no user JWT).
	s.registerHarnessInternalRoutes()
	{
		// Health check
		api.Any("/health", s.handleHealth)

		// Admin login (used in admin mode, public)

		// System supported models and exchanges (no authentication required)
		s.route(api, "GET", "/supported-models", "List supported AI model providers", s.handleGetSupportedModels)
		s.route(api, "GET", "/supported-exchanges", "List supported exchange types", s.handleGetSupportedExchanges)

		// System config (no authentication required, for frontend to determine admin mode/registration status)
		s.route(api, "GET", "/config", "Get system configuration", s.handleGetSystemConfig)

		// Crypto related endpoints (no authentication required, not exposed to bot).
		// SECURITY: only the config + public-key endpoints are exposed. Transport
		// encryption is one-directional (client encrypts to the server's public key;
		// the server decrypts internally on the authenticated config-update handlers).
		// A public POST /crypto/decrypt would be a decryption oracle: any
		// unauthenticated caller could replay a captured ciphertext and get the
		// plaintext (exchange/API credentials) back. It is intentionally NOT
		// registered. See crypto_handler.go.
		api.GET("/crypto/config", s.cryptoHandler.HandleGetCryptoConfig)
		api.GET("/crypto/public-key", s.cryptoHandler.HandleGetPublicKey)

		// Market data (no authentication required)
		s.route(api, "GET", "/klines", "Candlestick data (?symbol=&interval=&limit=)", s.handleKlines)
		s.route(api, "GET", "/symbols", "Available trading symbols", s.handleSymbols)

		// Gate market data (no authentication required; upstream TTL-cached, fails fast as 502 with public category)
		s.route(api, "GET", "/market/overview", "Gate market overview", s.handleMarketOverview)
		s.route(api, "GET", "/market/fear-greed", "Fear & Greed index (change_24h derived server-side, null on cold start)", s.handleMarketFearGreed)
		s.route(api, "GET", "/market/news", "BTC news top N (?limit= default 20 max 50)", s.handleMarketNews)
		s.route(api, "GET", "/market/announcements", "Market announcements top N (?limit= default 10 max 50)", s.handleMarketAnnouncements)
		s.route(api, "GET", "/market/sentiment", "Social sentiment (?coin= default BTC)", s.handleMarketSentiment)
		s.route(api, "GET", "/market/liquidations", "Liquidation hotspots (30min rolling window, top 20)", s.handleMarketLiquidations)

		// Strategy config utilities (no authentication required)
		s.routeWithSchema(api, "POST", "/strategies/estimate-tokens", "Estimate token usage for a strategy config",
			`Body: {"config":<StrategyConfig v2 object, required — must contain "schema_version":2 and a top-level "market_reference" array>,"strategy_id":"<optional, EXACT id from GET /api/strategies>"}
Rejects config null, {}, unknown or duplicate market_reference items and schema_version != 2 with 400 STRATEGY_CONFIG_INVALID.`,
			s.handleEstimateTokens)

		// Authentication related routes (no authentication required).
		// These are throttled per-IP to blunt online password brute-force; see
		// ratelimit.go. Everything else in the public block is read-only or
		// idempotent, so the throttle is scoped to the credential endpoints.
		authRoutes := api.Group("/", rateLimitMiddleware(s.authLimiter))
		s.route(authRoutes, "POST", "/register", "Register new user", s.handleRegister)
		s.route(authRoutes, "POST", "/login", "User login, returns JWT token", s.handleLogin)
		// SECURITY: password/account recovery is NOT exposed over HTTP. An
		// unauthenticated recovery endpoint is a remote auth-bypass on any
		// public-facing deployment (the confirm phrase is in the frontend and
		// returned by the API, so it is friction, not authentication). Recovery
		// is now a local CLI run on the host — `nofx reset-password` /
		// `nofx reset-account` — which requires shell access the attacker lacks.
		// See cli.go.

		// Routes requiring authentication
		protected := api.Group("/", s.authMiddleware())
		{
			// Logout (add to blacklist)
			s.route(protected, "POST", "/logout", "Logout (blacklist token)", s.handleLogout)
			s.route(protected, "GET", "/agent/preferences", "Get persistent agent preferences", s.handleGetAgentPreferences)
			s.route(protected, "POST", "/agent/preferences", "Create persistent agent preference", s.handleCreateAgentPreference)
			s.route(protected, "DELETE", "/agent/preferences/:id", "Delete persistent agent preference", s.handleDeleteAgentPreference)

			// User account management
			s.routeWithSchema(protected, "PUT", "/user/password", "Change current user password",
				`Body: {"new_password":"<string, min 8 chars>"}`,
				s.handleChangePassword)

			// Server IP query (requires authentication, for whitelist configuration)
			s.route(protected, "GET", "/server-ip", "Get server public IP (for exchange whitelist)", s.handleGetServerIP)

			// Market reference detail (logged-in read-only; one of the twelve strategy inputs)
			s.route(protected, "GET", "/market/references/:key", "Get one market reference detail (key, source, as_of, status, items, extras)", s.handleMarketReference)

			s.routeWithSchema(protected, "GET", "/workspace/summary", "Get authenticated workspace overview across user's traders and open positions",
				`Query: ?hours=<optional int; default 168 (7 days), 0 = all history, max 8760>. Returns: {"from":"<RFC3339>","to":"<RFC3339>","hours":<int>,"revision":<int>,"account_coverage":{"covered":<int>,"total":<int>,"coverage":"x/y","cold_start_fallback":<bool>,...},"total_equity":<float, unique real accounts>,"trader_contribution":{"state":"known|known_zero|unknown","net":"<decimal|null>","known_subtotal":"<decimal>","complete":<bool>,"gaps":[...]},"known_unattributed":{...},"manual_only":{...},"manual_independent":{...},"completeness":{...},"traders":[{"trader_id":"<string>","exchange_id":"<string>","exchange_name":"<display>","shared_account":<bool>,"state":"...","net":"<decimal|null>","known_subtotal":"<decimal>","complete":<bool>,"gaps":[...],...}],"positions":[{"lifecycle_id":"<string>","management_status":"trader|manual|pending",...}]}`,
				s.handleWorkspaceSummary)
			s.routeWithSchema(protected, "POST", "/workspace/equity-history-batch", "Batch get contribution series for the current user's traders",
				`Body: {"trader_ids":["<optional trader_id list; omit for all owned traders>"],"hours":<int, optional; default 168, 0 = all>,"to":"<optional RFC3339 or Unix milliseconds>","revision":<optional int from a previous summary/batch>}. Returns: {"from":"...","to":"...","hours":<int>,"revision":<int>,"traders":{"<trader_id>":{"net":"<decimal|null>","known_subtotal":"<decimal>","complete":<bool>,"gaps":[...],"return":<optional ratio>,"start":"<RFC3339|null>","end":"<RFC3339|null>","segments":[{"start":"...","end":"...","account_key":"...","exchange_name":"...","shared_account":<bool>,"net":"<decimal>","points":[{"timestamp":"...","net":"<decimal>"}]}]}}}. A stale revision returns 409 WORKSPACE_REVISION_STALE with the new revision.`,
				s.handleWorkspaceEquityHistoryBatch)
			s.routeWithSchema(protected, "GET", "/workspace/recovery", "Get authenticated user's layered business recovery status and unresolved account conflicts",
				`Returns: {"status":"ready|recovering|restricted|failed","phase":"...","expected":<int>,"recovered":<int>,"stopped_by_user":<int>,"wrongly_restarted":<int>,"restricted_count":<int>,"failed_count":<int>,"conflict_count":<int>,"pending_count":<int>,"items":[...],"conflicts":[...],"pending":[...],"restricted":[...],"reasons":[...]}. Owner-scoped; never exposes other users' traders or conflicts.`,
				s.handleWorkspaceRecovery)
			s.routeWithSchema(protected, "POST", "/workspace/recovery/conflicts/resolve", "Explicitly resolve a multi-flag recovery conflict by keeping at most one candidate and stopping extras",
				`Body: {"account_key":"<account_key>","keep_trader_id":"<trader_id|null>","stop_trader_ids":["<trader_id>",...],"request_id":"<stable idempotency key>"}.`,
				s.handleWorkspaceRecoveryResolve)

			// AI trader management
			s.routeWithSchema(protected, "GET", "/my-traders", "List user's traders with status",
				`Returns: [{"trader_id":"<EXACT id — use this as trader_id in all ?trader_id= queries and POST /traders/:id/start|stop>","trader_name":"<string>","is_running":<bool>}]
NOTE: The id field is "trader_id" (NOT "id"). Always read trader_id from this endpoint before querying data.`,
				s.handleTraderList)
			s.routeWithSchema(protected, "GET", "/traders/:id/config", "Get full trader configuration",
				`:id = trader_id from GET /api/my-traders`,
				s.handleGetTraderConfig)
			s.routeWithSchema(protected, "POST", "/traders", "Create a new AI trader",
				`Body: {"name":"<string, required>","ai_model_id":"<EXACT id field from GET /api/models — e.g. 'abc123_deepseek', NOT the provider name 'deepseek'>","exchange_id":"<EXACT id field from GET /api/exchanges — e.g. '05785d3b-841e-...', NOT the type name>","strategy_id":"<EXACT id field from GET /api/strategies>","scan_interval_minutes":<int, default 3, range 3-60 — decision cadence; when it matches 5/15/30/60 minutes the decision starts 5s after that candle close, other values use a fixed timer; grid cycles are capped at 5m>}
IMPORTANT: ai_model_id and exchange_id must be the full "id" value from the Account State, not the provider/type name.
The initial balance is not part of the body: it is recorded from the exchange account's current principal. Change it afterwards with PUT /traders/:id.`,
				s.handleCreateTrader)
			s.routeWithSchema(protected, "PUT", "/traders/:id", "Update trader configuration",
				`:id = trader_id from GET /api/my-traders
Body: {"name":"<string>","ai_model_id":"<EXACT id from GET /api/models>","exchange_id":"<EXACT id from GET /api/exchanges>","strategy_id":"<EXACT id from GET /api/strategies>","scan_interval_minutes":<int, 3-60 — decision cadence; 5/15/30/60 align to that candle close +5s, other values use a fixed timer; grid cycles are capped at 5m>,"is_cross_margin":<bool>,"initial_balance":<number, must be above 0; omit or send 0 to keep the current value. When exchange_id changes to another account, the initial balance is reset and rebuilt from the new account's principal when the trader loads, unless a new value is sent in the same request>}
name, ai_model_id and exchange_id are required: send their current values when you only change other fields.`,
				s.handleUpdateTrader)
			s.routeWithSchema(protected, "DELETE", "/traders/:id", "Delete trader",
				`:id = trader_id from GET /api/my-traders. Stops and permanently removes the trader and all its data.`,
				s.handleDeleteTrader)
			s.routeWithSchema(protected, "POST", "/traders/:id/start", "Start trader — begins live trading",
				`:id = trader_id from GET /api/my-traders. No request body needed. The trader must have a valid exchange and AI model configured.`,
				s.handleStartTrader)
			// Position handover: the reviewed start snapshot and the per-lifecycle
			// manual restriction. close-position is owned by the execution ticket.
			s.routeWithSchema(protected, "GET", "/traders/:id/start-context", "Start context: positions, protection, pending orders and risk on an account that may already hold positions",
				`:id = trader_id from GET /api/my-traders. Returns context_id, request_id, expires_at (created_at + 60s), strategy version, account exposure and one entry per position with lifecycle_id, origin, protection, pending orders, permissions (visible/manage/add_risk), restriction and handover choices. Confirm with POST /api/traders/:id/start {request_id, context_id, decisions:[{lifecycle_id, choice: take_over|manual_only|add_protection|close, stop_loss}]}. A changed account, strategy version or restriction returns 409 STATE_CHANGED.`,
				s.handleStartContext)
			s.routeWithSchema(protected, "POST", "/traders/:id/positions/:lifecycle/management", "Set or lift a per-lifecycle manual-only or timed no-touch restriction",
				`:id = trader_id, :lifecycle = lifecycle_id from the start context. Body: {request_id, restriction: manual_only|no_touch|none, until (ms, optional; no_touch defaults to one hour), expected_revision (optional)}. The position is re-read first; a changed position or revision returns 409 STATE_CHANGED. Lifting bumps the revision, so old plans never revive.`,
				s.handlePositionManagement)
			s.routeWithSchema(protected, "POST", "/traders/:id/stop", "Stop trader — halts live trading",
				`:id = trader_id from GET /api/my-traders. Optional body {request_id, run_id, cancel}. The response reports operation_id, status (succeeded|failed|pending|severe) and the two facts the commit wrote: intent_written and authority_revoked. A repeated request_id returns the same result; a stale run_id returns 409 STOP_BATCH_CHANGED; an unconfirmed stop returns 503 STOP_UNCONFIRMED or STOP_SEVERE; cancel changes nothing.`,
				s.handleStopTrader)
			s.routeWithSchema(protected, "GET", "/traders/:id/stop-context", "Pre-stop explanation contract",
				`:id = trader_id from GET /api/my-traders. Read-only: in_flight_may_fill and in_flight_warning, authorized emergency_actions, positions_retained, protection_retained, grid_cancel_scope (null for non-grid traders; typed cancel scope for grid traders) and cancel_changes_nothing.`,
				s.handleStopContext)
			s.routeWithSchema(protected, "GET", "/traders/:id/stop-operations/:operation", "Read one stop operation result",
				`:id = trader_id, :operation = operation_id returned by POST /traders/:id/stop. Repeated queries return the same stored result.`,
				s.handleGetStopOperation)
			s.routeWithSchema(protected, "PUT", "/traders/:id/prompt", "Override the trader's AI system prompt",
				`Body: {"prompt":"<string — the full custom prompt text>"}`,
				s.handleUpdateTraderPrompt)
			s.routeWithSchema(protected, "POST", "/traders/:id/sync-balance", "Sync account balance from exchange",
				`:id = trader_id from GET /api/my-traders. No request body needed. Sets initial_balance to the exchange account's current principal (the balance excluding unrealized P&L).`,
				s.handleSyncBalance)
			s.routeWithSchema(protected, "POST", "/traders/:id/close-position", "Force-close an open position",
				`:id = trader_id from GET /api/my-traders.
Body: {"account_key":"<account_key from the start context>","lifecycle_id":"<lifecycle_id from the start context>","lifecycle_revision":<revision from the start context>,"quantity":<observed quantity>,"request_id":"<stable client request id>","symbol":"<optional contract>","side":"<optional LONG|SHORT>"}. A changed account, lifecycle, revision or quantity returns 409 STATE_CHANGED; an unproven send returns 202 with stage pending_verification.`,
				s.handleClosePosition)
			s.routeWithSchema(protected, "GET", "/traders/:id/grid-risk", "Get grid trading risk info",
				`:id = trader_id from GET /api/my-traders.`,
				s.handleGetGridRiskInfo)

			// AI cost tracking
			s.route(protected, "GET", "/ai-costs", "Get AI call costs for a trader (?trader_id=xxx&period=today)", s.handleGetAICosts)
			s.route(protected, "GET", "/ai-costs/summary", "Get AI cost summary (?period=today)", s.handleGetAICostsSummary)
			s.route(protected, "GET", "/ai-usage", "Per-call provider usage records and cost source (?trader_id=xxx&limit=50&period=all)", s.handleGetAIUsage)

			// AI model configuration
			s.routeWithSchema(protected, "GET", "/models", "List AI model configs",
				`Returns: [{"id":"<EXACT id — use this as ai_model_id when creating/updating a trader>","name":"<display name>","provider":"<short provider name — NOT a valid id>","enabled":<bool>,"reasoningEffort":"low|medium|high|xhigh|max","contextWindow":<int>,"maxOutputTokens":<int>,"api_protocol":"openai_responses|openai_chat_completions|anthropic_messages","usable":<bool — same verdict as the runtime gate>}]
CRITICAL: The "id" field (e.g. "abc123_deepseek") is what you must use for ai_model_id. The "provider" field ("deepseek") is NOT valid as an id.`,
				s.handleGetModelConfigs)
			s.routeWithSchema(protected, "PUT", "/models", "Configure an AI model",
				`Body: {"models":{"<EXACT model id from GET /api/models>":{"enabled":<bool>,"api_key":"<string>","custom_api_url":"<string, leave empty to use provider default>","custom_model_name":"<string, leave empty to use provider default>","reasoning_effort":"low|medium|high|xhigh|max","context_window":<int, default 1000000>,"max_output_tokens":<int, default 65536, must be <= context_window>,"api_protocol":"<string, optional: openai_responses|openai_chat_completions|anthropic_messages; omitted keeps the stored value, claude only accepts anthropic_messages>"}}}
Use the exact "id" from GET /api/models as the key. A provider slug (e.g. "deepseek") is accepted only as a legacy fallback when exactly one model has that provider; otherwise the API returns AMBIGUOUS_MODEL_PROVIDER.
context_window is the prompt+completion window. max_output_tokens is the per-request output cap including thinking; requests send the smaller of it and AI_MAX_TOKENS when set, and the effort floor is truncated by it.
Omitted context_window/max_output_tokens keep the stored value; explicit values must satisfy 0 < max_output_tokens <= context_window or nothing is written. A concurrent capability change returns 409 MODEL_CAPABILITY_CONFLICT; reload and retry.
api_protocol is validated against the row's provider before anything is written; an invalid value returns 400 INVALID_API_PROTOCOL and the whole batch is rejected.
Defaults when custom fields empty: openai→api.openai.com/v1, deepseek→api.deepseek.com, qwen→dashscope.aliyuncs.com/compatible-mode/v1, kimi→api.moonshot.ai/v1, grok→api.x.ai/v1, gemini→generativelanguage.googleapis.com/v1beta/openai, claude→api.anthropic.com/v1`,
				s.handleUpdateModelConfigs)

			// Exchange configuration
			s.routeWithSchema(protected, "GET", "/exchanges", "List exchange accounts",
				`Returns: [{"id":"<EXACT id — use this as exchange_id when creating/updating a trader>","exchange_type":"<e.g. okx, binance>","account_name":"<user label>","enabled":<bool>}]
CRITICAL: Always use the "id" field for exchange_id. Do not use "exchange_type" as an id.`,
				s.handleGetExchangeConfigs)
			s.routeWithSchema(protected, "GET", "/exchanges/account-state", "Get connection and balance state for each exchange account",
				`Returns: {"states":{"<exchange_id>":{"status":"ok|disabled|missing_credentials|invalid_credentials|permission_denied|unavailable","display_balance":"<string>","total_equity":<number>,"available_balance":<number>,"asset":"USDT|USDC","checked_at":"<RFC3339>","error_code":"<string>","error_message":"<string>"}}}
Use this endpoint to show balance and health in the exchange list without depending on traders.`,
				s.handleGetExchangeAccountStates)
			s.routeWithSchema(protected, "POST", "/exchanges", "Create a new exchange account",
				`Body: {"exchange_type":"<string>","account_name":"<string, user label>","enabled":true,"api_key":"<string>","secret_key":"<string>","passphrase":"<string, required for okx/gate/kucoin>"}
exchange_type values: "binance","bybit","okx","bitget","gate","kucoin","indodax" (CEX) | "aster","lighter" (DEX)
Required fields by exchange:
  binance/bybit/bitget/indodax: api_key + secret_key
  okx/gate/kucoin: api_key + secret_key + passphrase
  aster: aster_user + aster_signer + aster_private_key
  lighter: lighter_wallet_addr + lighter_private_key + lighter_api_key_private_key + lighter_api_key_index`,
				s.handleCreateExchange)
			s.routeWithSchema(protected, "PUT", "/exchanges", "Update an existing exchange account configuration",
				`Body: {"id":"<EXACT id from GET /api/exchanges>","exchange_type":"<string>","account_name":"<string>","enabled":<bool>,"api_key":"<string>","secret_key":"<string>","passphrase":"<string, for okx/gate/kucoin>"}
Use this to enable/disable an exchange or update API credentials. The "id" field is required to identify which exchange to update.`,
				s.handleUpdateExchangeConfigs)
			s.routeWithSchema(protected, "DELETE", "/exchanges/:id", "Delete exchange account",
				`:id = EXACT id from GET /api/exchanges. Permanently removes the exchange account and disconnects any traders using it.`,
				s.handleDeleteExchange)

			// Telegram bot configuration
			s.routeWithSchema(protected, "GET", "/telegram", "Get Telegram bot configuration",
				`Returns: {"bot_token":"<string>","model_id":"<EXACT id of configured AI model>","chat_id":"<bound Telegram chat id, empty if not bound>"}`,
				s.handleGetTelegramConfig)
			s.routeWithSchema(protected, "POST", "/telegram", "Set Telegram bot token and AI model",
				`Body: {"bot_token":"<string — Telegram BotFather token>","model_id":"<EXACT id from GET /api/models>"}
Both fields are required. After saving, issue a bind token via POST /api/telegram/bind-token and send /start <token> in private Telegram chat.`,
				s.handleUpdateTelegramConfig)
			s.routeWithSchema(protected, "POST", "/telegram/bind-token", "Issue single-use Telegram bind token",
				`Returns: {"token":"<64 hex raw>","command":"/start <token>","expires_at":"<RFC3339 UTC>","expires_in_seconds":120}. Single-use, 120s TTL; invalidated by expiry, consumption, Unbind or bot token change.`,
				s.handleIssueTelegramBindToken)
			s.routeWithSchema(protected, "POST", "/telegram/model", "Update Telegram bot AI model only",
				`Body: {"model_id":"<EXACT id from GET /api/models>"}`,
				s.handleUpdateTelegramModel)
			s.routeWithSchema(protected, "DELETE", "/telegram/binding", "Unbind Telegram account",
				`No body needed. Clears chat_id, username, bound_sender_id and bound_at and invalidates all outstanding bind tokens. Re-bind with POST /api/telegram/bind-token.`,
				s.handleUnbindTelegram)

			// Strategy management
			s.routeWithSchema(protected, "GET", "/strategies", "List user's strategies",
				`Returns: [{"id":"<EXACT id — use as strategy_id when creating/updating a trader>","name":"<string>","is_default":<bool>}]
CRITICAL: Always use the "id" field for strategy_id.`,
				s.handleGetStrategies)
			s.routeWithSchema(protected, "GET", "/strategies/default-config", "Get default strategy config with all fields and sensible values — use as reference for building configs",
				`No parameters needed. Returns a complete StrategyConfig object with all fields populated with recommended defaults. Read this before building a custom config.`,
				s.handleGetDefaultStrategyConfig)
			s.route(protected, "GET", "/strategies/:id", "Get strategy by ID", s.handleGetStrategy)
			s.routeWithSchema(protected, "POST", "/strategies", "Create a new trading strategy",
				`Body: {"name":"<string, required>","description":"<string, optional>","lang":"zh|en","config":<StrategyConfig object, OPTIONAL — if omitted the system applies complete working defaults automatically (static Gate perpetual coin list, all standard indicators, standard risk control)>}
IMPORTANT: For most use cases just POST {"name":"<name>"} — the backend fills everything in. Only include "config" when the user explicitly requests custom settings (specific coins, custom leverage, custom timeframes).

StrategyConfig v2 (config must contain "schema_version":2 and a top-level "market_reference" array; empty array = all off):
  schema_version: 2 (required)
  market_reference: subset of ["gainers","losers","turnover","funding_positive","funding_negative","liquidations","overview","fear_greed","btc_social","btc_news","market_announcements","gate_announcements"]
  ai_config.coin_source.static_coins: ["BTCUSDT","ETHUSDT"] — hand-picked Gate USDT perpetual symbols (the only coin source)
  ai_config.coin_source.excluded_coins: coins to filter out from the candidate list
  ai_config.indicators.klines.primary_timeframe: "10s"|"1m"|"5m"|"15m"|"30m"|"1h"|"4h"|"8h"|"1d"|"7d"|"1w"|"30d" (Gate candlestick intervals; D25)
  ai_config.indicators.klines.primary_count: number of candles (10-2000, Gate per-query ceiling)
  ai_config.indicators.klines.enable_multi_timeframe: true for trend/swing analysis
  ai_config.indicators.klines.selected_timeframes: e.g. ["5m","15m","1h","4h"]
  ai_config.indicators.enable_raw_klines: ALWAYS true (raw OHLCV required)
  ai_config.indicators.enable_ema / enable_macd / enable_rsi / enable_boll / enable_atr / enable_volume / enable_oi / enable_funding_rate: indicator switches
  ai_config.indicators.ema_periods / rsi_periods / atr_periods / boll_periods: indicator periods
  ai_config.risk_control.max_positions: max simultaneous positions (1=single coin, 3=diversified, 5=wide)
  ai_config.risk_control.btc_eth_max_leverage / altcoin_max_leverage: leverage caps
  ai_config.risk_control.position_percent: open notional = principal × percent (1-20, step 0.1, default 10)
  ai_config.risk_control.max_margin_usage: 0.5-0.95 (default 0.9)
  ai_config.risk_control.min_risk_reward_ratio: minimum profit/loss ratio (default 3)
  ai_config.risk_control.min_confidence: minimum AI confidence to open position (default 75)
  ai_config.prompt_sections.role_definition / trading_frequency / entry_standards / decision_process: editable system prompt sections
  ai_config.custom_prompt: extra free-form instruction
Rejected with 400 STRATEGY_CONFIG_INVALID: config null, {}, schema_version != 2, unknown or duplicate market_reference items, legacy top-level AI fields and ai_config.market_context.`,
				s.handleCreateStrategy)
			s.routeWithSchema(protected, "PUT", "/strategies/:id", "Update an existing strategy — WORKFLOW: 1) GET /api/strategies/:id first to read current config 2) Merge your changes into the full config 3) PUT with complete merged config 4) GET again to verify saved values",
				`Body: {"name":"<string>","description":"<string>","config":<complete StrategyConfig v2 — must contain "schema_version":2; omitted market_reference keeps the current selection, a submitted array replaces it>}
IMPORTANT: config is merged with existing values server-side, but always send the complete section you are modifying. config null, {}, old fields and invalid market_reference are rejected with 400 STRATEGY_CONFIG_INVALID.
After updating, always GET /api/strategies/:id to verify and show the user actual saved values.`,
				s.handleUpdateStrategy)
			s.routeWithSchema(protected, "DELETE", "/strategies/:id", "Delete strategy",
				`:id = EXACT id from GET /api/strategies. Cannot delete a strategy that is currently assigned to a trader.`,
				s.handleDeleteStrategy)
			s.routeWithSchema(protected, "POST", "/strategies/:id/duplicate", "Duplicate an existing strategy",
				`:id = EXACT id from GET /api/strategies. Creates a copy with " (copy)" appended to the name.`,
				s.handleDuplicateStrategy)

			// Data for specified trader (using query parameter ?trader_id=xxx)
			// IMPORTANT: All ?trader_id= values must be the EXACT "trader_id" field from GET /api/my-traders
			s.routeWithSchema(protected, "GET", "/status", "Trader running status",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"is_running":<bool>,"trader_id":"<string>"}`,
				s.handleStatus)
			s.routeWithSchema(protected, "GET", "/account", "Account balance and equity",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"balance":<float>,"equity":<float>,"unrealized_pnl":<float>,"initial_balance":<float>,"total_return_pct":<float>}`,
				s.handleAccount)
			s.routeWithSchema(protected, "GET", "/positions", "Current open positions",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: [{"symbol":"<string>","side":"long|short","size":<float>,"entry_price":<float>,"mark_price":<float>,"unrealized_pnl":<float>,"leverage":<int>}]`,
				s.handlePositions)
			s.routeWithSchema(protected, "GET", "/positions/history", "Closed position history",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handlePositionHistory)
			s.routeWithSchema(protected, "GET", "/trades", "Trade records",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handleTrades)
			s.routeWithSchema(protected, "GET", "/orders", "All order records",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>`,
				s.handleOrders)
			s.routeWithSchema(protected, "GET", "/orders/:id/fills", "Order fill details",
				`:id = order id from GET /api/orders`,
				s.handleOrderFills)
			s.routeWithSchema(protected, "GET", "/open-orders", "Open orders currently on exchange",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>`,
				s.handleOpenOrders)
			s.routeWithSchema(protected, "GET", "/decisions", "AI trading decisions (decision records)",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>&limit=<int, default 20>
Returns: [{"id":"<string>","symbol":"<string>","action":"open_long|open_short|close_long|close_short|hold","confidence":<int>,"reasoning":"<string>","created_at":"<timestamp>"}]`,
				s.handleDecisions)
			s.routeWithSchema(protected, "GET", "/decisions/latest", "Latest AI decisions (most recent scan results)",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns the most recent AI decision for each symbol analyzed in the last scan cycle.`,
				s.handleLatestDecisions)
			s.routeWithSchema(protected, "GET", "/statistics", "Trading performance statistics",
				`Query: ?trader_id=<EXACT trader_id from GET /api/my-traders>
Returns: {"total_trades":<int>,"winning_trades":<int>,"win_rate":<float>,"total_pnl":<float>,"sharpe_ratio":<float>,"max_drawdown":<float>}`,
				s.handleStatistics)

		}
	}
}

func (s *Server) mountMigrationGate() {
	if s == nil || s.router == nil || s.migrationGateMounted {
		return
	}
	s.migrationGateMounted = true
	s.router.Use(s.migrationReadinessMiddleware())
}

func (s *Server) migrationReadinessMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		checker := s.missingMigrationsFn
		if checker == nil && s.store != nil {
			checker = s.store.MissingMigrations
		}
		if checker == nil {
			c.Next()
			return
		}
		missing, err := checker()
		if err != nil || len(missing) > 0 {
			c.Header("Cache-Control", "no-store")
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"code": "MIGRATION_INCOMPLETE", "params": gin.H{},
			})
			return
		}
		c.Next()
	}
}

// handleHealth Health check
func (s *Server) handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"time":   c.Request.Context().Value("time"),
	})
}

// handleGetSystemConfig Get system configuration (configuration that client needs to know)
func (s *Server) handleGetSystemConfig(c *gin.Context) {
	userCount, _ := s.store.User().Count()
	c.JSON(http.StatusOK, gin.H{
		"initialized":      userCount > 0,
		"btc_eth_leverage": 10,
		"altcoin_leverage": 5,
	})
}

// handleGetServerIP Get server IP address (for whitelist configuration)
func (s *Server) handleGetServerIP(c *gin.Context) {
	// Try to get public IP via third-party API
	publicIP := getPublicIPFromAPI()

	// If third-party API fails, get first public IP from network interface
	if publicIP == "" {
		publicIP = getPublicIPFromInterface()
	}

	// If still cannot get it, return error
	if publicIP == "" {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to get public IP address"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"public_ip": publicIP,
		"message":   "Please add this IP address to the whitelist",
	})
}

// getPublicIPFromAPI Get public IP via third-party API (IPv4 only)
func getPublicIPFromAPI() string {
	// Try multiple public IP query services (IPv4-only endpoints)
	services := []string{
		"https://api4.ipify.org?format=text", // IPv4 only
		"https://ipv4.icanhazip.com",         // IPv4 only
		"https://v4.ident.me",                // IPv4 only
		"https://api.ipify.org?format=text",  // May return IPv4 or IPv6
	}

	client := &http.Client{
		Timeout: 5 * time.Second,
	}

	for _, service := range services {
		resp, err := client.Get(service)
		if err != nil {
			continue
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			body := make([]byte, 128)
			n, err := resp.Body.Read(body)
			if err != nil && err.Error() != "EOF" {
				continue
			}

			ip := strings.TrimSpace(string(body[:n]))
			parsedIP := net.ParseIP(ip)
			// Verify if it's a valid IPv4 address (not containing ":")
			if parsedIP != nil && parsedIP.To4() != nil {
				return ip
			}
		}
	}

	return ""
}

// getPublicIPFromInterface Get first public IP from network interface
func getPublicIPFromInterface() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}

	for _, iface := range interfaces {
		// Skip disabled interfaces and loopback interfaces
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			if ip == nil || ip.IsLoopback() {
				continue
			}

			// Only consider IPv4 addresses
			if ip.To4() != nil {
				ipStr := ip.String()
				// Exclude private IP address ranges
				if !isPrivateIP(ip) {
					return ipStr
				}
			}
		}
	}

	return ""
}

// isPrivateIP Determine if it's a private IP address
func isPrivateIP(ip net.IP) bool {
	// Private IP address ranges:
	// 10.0.0.0/8
	// 172.16.0.0/12
	// 192.168.0.0/16
	privateRanges := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
	}

	for _, cidr := range privateRanges {
		_, subnet, _ := net.ParseCIDR(cidr)
		if subnet.Contains(ip) {
			return true
		}
	}

	return false
}

// getTraderFromQuery requires a single full ?trader_id= owned by the caller.
// Names, prefixes, empty values, legacy ?trader= parameters and missing values
// are rejected; there is never a fallback to another trader.
func (s *Server) getTraderFromQuery(c *gin.Context) (*manager.TraderManager, string, error) {
	userID := c.GetString("user_id")
	if strings.TrimSpace(userID) == "" {
		return nil, "", fmt.Errorf("authenticated user is required")
	}
	if _, legacy := c.GetQuery("trader"); legacy {
		return nil, "", fmt.Errorf("legacy trader query parameter is not supported")
	}
	vals, ok := c.GetQueryArray("trader_id")
	if !ok || len(vals) != 1 {
		return nil, "", fmt.Errorf("exactly one trader_id query parameter is required")
	}
	traderID := vals[0]
	if traderID == "" || traderID != strings.TrimSpace(traderID) {
		return nil, "", fmt.Errorf("trader_id must be a non-empty full trader ID")
	}

	userTraders, err := s.store.Trader().List(userID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to load traders for this account: %w", err)
	}
	owned := false
	for _, t := range userTraders {
		if t != nil && t.ID == traderID {
			owned = true
			break
		}
	}
	if !owned {
		return nil, "", fmt.Errorf("trader not found for this account")
	}

	if _, err := s.traderManager.GetTrader(traderID); err != nil {
		if loadErr := s.traderManager.LoadUserTradersFromStore(s.store, userID); loadErr != nil {
			logger.Infof("⚠️ Failed to load traders for user %s: %v", userID, loadErr)
		}
	}
	return s.traderManager, traderID, nil
}

// authMiddleware JWT authentication middleware
func (s *Server) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Missing Authorization header"})
			c.Abort()
			return
		}

		// Check Bearer token format
		tokenParts := strings.Split(authHeader, " ")
		if len(tokenParts) != 2 || tokenParts[0] != "Bearer" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid Authorization format"})
			c.Abort()
			return
		}

		tokenString := tokenParts[1]

		// Blacklist check
		if auth.IsTokenBlacklisted(tokenString) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Token expired, please login again"})
			c.Abort()
			return
		}

		// Validate JWT token
		claims, err := auth.ValidateJWT(tokenString)
		if err != nil {
			logger.Errorf("[Auth] Invalid token: %v", err)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired token"})
			c.Abort()
			return
		}

		// Store user information in context
		c.Set("user_id", claims.UserID)
		c.Set("email", claims.Email)
		c.Next()
	}
}

// Start Start server
func (s *Server) Start() error {
	addr := fmt.Sprintf(":%d", s.port)
	logger.Infof("🌐 API server starting at http://localhost%s", addr)
	logger.Infof("📊 API Documentation:")
	logger.Infof("  • GET  /api/health           - Health check")
	logger.Infof("  • GET  /api/workspace/summary - Authenticated workspace overview (zero live exchange REST)")
	logger.Infof("  • POST /api/workspace/equity-history-batch - Authenticated batch equity history")
	logger.Infof("  • POST /api/traders          - Create new AI trader")
	logger.Infof("  • DELETE /api/traders/:id    - Delete AI trader")
	logger.Infof("  • POST /api/traders/:id/start - Start AI trader")
	logger.Infof("  • POST /api/traders/:id/stop  - Stop AI trader")
	logger.Infof("  • GET  /api/models           - Get AI model config")
	logger.Infof("  • PUT  /api/models           - Update AI model config")
	logger.Infof("  • GET  /api/exchanges        - Get exchange config")
	logger.Infof("  • PUT  /api/exchanges        - Update exchange config")
	logger.Infof("  • GET  /api/status?trader_id=xxx     - Specified trader's system status")
	logger.Infof("  • GET  /api/account?trader_id=xxx    - Specified trader's account info")
	logger.Infof("  • GET  /api/positions?trader_id=xxx  - Specified trader's position list")
	logger.Infof("  • GET  /api/decisions?trader_id=xxx  - Specified trader's decision log")
	logger.Infof("  • GET  /api/decisions/latest?trader_id=xxx - Specified trader's latest decisions")
	logger.Infof("  • GET  /api/statistics?trader_id=xxx - Specified trader's statistics")
	logger.Infof("  • GET  /api/performance?trader_id=xxx - Specified trader's AI learning performance analysis")
	logger.Info()

	if err := s.startHarnessTLSListener(); err != nil {
		return err
	}
	s.httpServer = &http.Server{
		Addr:    addr,
		Handler: s.router,
	}
	return s.httpServer.ListenAndServe()
}

// Shutdown Gracefully shutdown server
func (s *Server) Shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var firstErr error
	if s.harnessServer != nil {
		if err := s.harnessServer.Shutdown(ctx); err != nil {
			firstErr = err
		}
	}
	if s.httpServer != nil {
		if err := s.httpServer.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	waitStartedTraders(s)
	return firstErr
}

// SetTelegramReloadCh sets the channel used to signal the Telegram bot to reload
func (s *Server) SetTelegramReloadCh(ch chan<- struct{}) {
	s.telegramReloadCh = ch
}
