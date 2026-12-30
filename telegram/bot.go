package telegram

import (
	"context"
	"nofx/config"
	"nofx/logger"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/store"
	"nofx/telegram/agent"
	"os"
	"strings"
	"sync"
	"time"

	nofxiagent "nofx/agent"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// BotClient abstracts the Telegram transport so tests can record every sent
// message, inline keyboard, edit, and callback answer without real Bot API traffic.
type BotClient interface {
	SelfUserName() string
	Send(c tgbotapi.Chattable) (tgbotapi.Message, error)
	GetUpdatesChan(config tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel
}

type tgAPIClient struct {
	bot *tgbotapi.BotAPI
}

func (c *tgAPIClient) SelfUserName() string {
	if c.bot == nil {
		return ""
	}
	return c.bot.Self.UserName
}

func (c *tgAPIClient) Send(ch tgbotapi.Chattable) (tgbotapi.Message, error) {
	return c.bot.Send(ch)
}

func (c *tgAPIClient) GetUpdatesChan(cfg tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel {
	return c.bot.GetUpdatesChan(cfg)
}

// BotOption customizes runBotLoop for controlled testing.
type BotOption func(*botRuntimeConfig)

type botRuntimeConfig struct {
	llmFactory        func(st *store.Store, userID string) mcp.AIClient
	managerOpts       []agent.ManagerOption
	hasEquityFetcher  bool
	asyncUpdates      bool
	enableStopPolling bool
	pollInterval      time.Duration
	maxPolls          int
}

// WithEquityFetcher wires an EquityFetcher into the Telegram agent managers
// created by Start / runBotLoop. When omitted and APIServerPort > 0, runBotLoop
// defaults to querying GET /api/exchanges/account-state (states[exchangeID]).
func WithEquityFetcher(fn agent.EquityFetcher) BotOption {
	return func(rc *botRuntimeConfig) {
		if fn != nil {
			rc.hasEquityFetcher = true
			rc.managerOpts = append(rc.managerOpts, agent.WithEquityFetcher(fn))
		}
	}
}

// WithManualTradeExecutor wires a host ManualTradeExecutor into the Telegram
// agent managers created by Start / runBotLoop.
func WithManualTradeExecutor(exec agent.ManualTradeExecutor) BotOption {
	return func(rc *botRuntimeConfig) {
		if exec != nil {
			rc.managerOpts = append(rc.managerOpts, agent.WithManualTradeExecutor(exec))
		}
	}
}

type agentManualTradeExecutor struct {
	agent *nofxiagent.Agent
}

// NewAgentManualTradeExecutor adapts *nofxiagent.Agent to Telegram's
// ManualTradeExecutor interface. It returns nil when a is nil so callers fail
// honestly instead of panicking.
func NewAgentManualTradeExecutor(a *nofxiagent.Agent) agent.ManualTradeExecutor {
	if a == nil {
		return nil
	}
	return &agentManualTradeExecutor{agent: a}
}

func (e *agentManualTradeExecutor) ExecuteManualTrade(
	ctx context.Context,
	userID, proposalID, option string,
	spec agent.ManualTradeSpec,
) (map[string]any, error) {
	if e == nil || e.agent == nil {
		return nil, agent.ErrTradeExecutorUnavailable
	}
	return e.agent.ExecuteExternalManualTrade(ctx, userID, proposalID, option, nofxiagent.ExternalManualTradeRequest{
		ExchangeID:        spec.ExchangeID,
		AccountKey:        spec.AccountKey,
		Action:            spec.Action,
		Symbol:            spec.Symbol,
		Quantity:          spec.Quantity,
		NotionalUSD:       spec.NotionalUSD,
		ClosePercent:      spec.ClosePercent,
		Leverage:          spec.Leverage,
		StopLoss:          spec.StopLoss,
		TakeProfit:        spec.TakeProfit,
		EquityAtProposal:  spec.EquityAtProposal,
		AvailableBalance:  spec.AvailableBalance,
		ReferencePrice:    spec.ReferencePrice,
		EstimatedNotional: spec.EstimatedNotional,
		RequiresLarge:     spec.RequiresLarge,
	})
}

// Start initializes and runs the Telegram bot in a blocking supervisor loop.
// Supports hot-reload via reloadCh. Must be called as a goroutine from main.go.
func Start(cfg *config.Config, st *store.Store, reloadCh <-chan struct{}, opts ...BotOption) {
	for {
		token := resolveToken(cfg, st)
		if token == "" {
			logger.Info("Telegram bot disabled (no token configured), waiting for reload signal...")
			<-reloadCh
			continue
		}

		stopped := runBot(token, cfg, st, opts...)
		if !stopped {
			return
		}

		<-reloadCh
		logger.Info("Reloading Telegram bot with new token...")
	}
}

func resolveToken(_ *config.Config, st *store.Store) string {
	dbCfg, err := st.TelegramConfig().Get()
	if err == nil && dbCfg.BotToken != "" {
		return dbCfg.BotToken
	}
	return ""
}

func runBot(token string, cfg *config.Config, st *store.Store, opts ...BotOption) bool {
	bot, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		logger.Errorf("Telegram bot failed to start: %v", err)
		return false
	}
	logger.Infof("Telegram bot @%s started", bot.Self.UserName)
	allOpts := append([]BotOption{func(rc *botRuntimeConfig) {
		rc.asyncUpdates = true
	}}, opts...)
	return runBotLoop(context.Background(), &tgAPIClient{bot: bot}, cfg, st, allOpts...)
}

func runBotLoop(ctx context.Context, bot BotClient, cfg *config.Config, st *store.Store, opts ...BotOption) bool {
	rc := &botRuntimeConfig{
		llmFactory:   newLLMClient,
		pollInterval: 3 * time.Second,
		maxPolls:     20,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(rc)
		}
	}

	var (
		botUserID    string
		botUserEmail string
		botToken     string
		agents       *agent.Manager
	)

	currentBoundChatID := func() int64 {
		id, err := st.TelegramConfig().GetBoundChatID()
		if err != nil {
			return 0
		}
		return id
	}

	resolveBotUser := func() bool {
		users, err := st.User().GetAll()
		if err != nil || len(users) == 0 {
			return false
		}
		u := users[0]
		if u.ID == botUserID && agents != nil {
			return true
		}
		newToken, err := agent.GenerateBotToken(u.ID)
		if err != nil {
			logger.Errorf("Failed to generate bot JWT for user %s: %v", u.ID, err)
			return false
		}
		prev := botUserID
		botUserID = u.ID
		botUserEmail = u.Email
		botToken = newToken
		mgrOpts := append([]agent.ManagerOption{
			agent.WithStore(st),
			agent.WithLangFunc(func() string { return st.TelegramConfig().GetLanguage() }),
		}, rc.managerOpts...)
		if !rc.hasEquityFetcher && cfg != nil && cfg.APIServerPort > 0 {
			mgrOpts = append(mgrOpts, agent.WithEquityFetcher(agent.NewAccountStateEquityFetcher(cfg.APIServerPort, botToken)))
		}
		agents = agent.NewManager(cfg.APIServerPort, botToken, botUserEmail, botUserID,
			func() mcp.AIClient { return rc.llmFactory(st, botUserID) },
			mgrOpts...,
		)
		if prev == "" {
			logger.Infof("Bot: resolved user %s (%s)", botUserID, botUserEmail)
		} else {
			logger.Infof("Bot: user changed → %s (%s)", botUserID, botUserEmail)
		}
		return true
	}
	resolveBotUser()

	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	updates := bot.GetUpdatesChan(u)

	awaitingLang := false

	processMessage := func(chatID int64, text string) {
		lang := st.TelegramConfig().GetLanguage()
		sent, err := bot.Send(tgbotapi.NewMessage(chatID, "⏳"))
		placeholderID := 0
		if err == nil {
			placeholderID = sent.MessageID
		}

		var (
			mu       sync.Mutex
			lastEdit time.Time
		)
		hooks := agent.RunHooks{
			OnChunk: func(accumulated string) {
				if placeholderID == 0 {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if accumulated != "⏳" && time.Since(lastEdit) < time.Second {
					return
				}
				lastEdit = time.Now()
				edit := tgbotapi.NewEditMessageText(chatID, placeholderID, accumulated)
				bot.Send(edit) //nolint:errcheck
			},
			OnProposal: func(card nofxiagent.ActionProposal) {
				sendProposalCard(bot, agents, chatID, card, lang)
			},
		}

		outcome := agents.RunWithHooks(ctx, chatID, text, hooks)
		reply := outcome.Reply
		if outcome.ConfirmOutcome != nil && outcome.ConfirmOutcome.StopOp != nil {
			if out := outcome.ConfirmOutcome; out.StopOp != nil && placeholderID != 0 {
				registerStopTracker(agents, chatID, placeholderID, out, lang)
				if (rc.asyncUpdates || rc.enableStopPolling) && agent.HasPendingCancels(out.StopOp.Status, out.StopOp.CancelItems) {
					go pollStopUpdates(ctx, bot, agents, chatID, out.StopOp.OperationID, rc.pollInterval, rc.maxPolls)
				}
			}
		}

		if placeholderID != 0 {
			edit := tgbotapi.NewEditMessageText(chatID, placeholderID, reply)
			edit.ParseMode = "Markdown"
			if _, err := bot.Send(edit); err != nil {
				edit2 := tgbotapi.NewEditMessageText(chatID, placeholderID, reply)
				bot.Send(edit2) //nolint:errcheck
			}
		} else {
			msg := tgbotapi.NewMessage(chatID, reply)
			msg.ParseMode = "Markdown"
			if _, err := bot.Send(msg); err != nil {
				msg.ParseMode = ""
				bot.Send(msg) //nolint:errcheck
			}
		}
	}

	for update := range updates {
		// ── Inline button callback (deterministic confirmation/cancel, zero LLM) ──
		if update.CallbackQuery != nil {
			cq := update.CallbackQuery
			chatID := int64(0)
			msgID := 0
			if cq.Message != nil && cq.Message.Chat != nil {
				chatID = cq.Message.Chat.ID
				msgID = cq.Message.MessageID
			}
			allowedChatID := currentBoundChatID()
			if allowedChatID == 0 || chatID != allowedChatID {
				answerCallback(bot, cq.ID, "Unauthorized.")
				continue
			}
			resolveBotUser()
			if botUserID == "" || agents == nil {
				answerCallback(bot, cq.ID, "No account found.")
				continue
			}
			proposalID, option, ok := agent.DecodeCallbackData(cq.Data)
			if !ok {
				answerCallback(bot, cq.ID, "Invalid action.")
				continue
			}
			lang := st.TelegramConfig().GetLanguage()
			reply, out, _ := agents.HandleCallback(ctx, chatID, botUserID, proposalID, option, lang)
			answerCallback(bot, cq.ID, "Processed")
			if msgID != 0 {
				edit := tgbotapi.NewEditMessageText(chatID, msgID, reply)
				bot.Send(edit) //nolint:errcheck
			} else {
				sendMsg(bot, chatID, reply)
			}
			if out != nil && out.StopOp != nil && msgID != 0 {
				registerStopTracker(agents, chatID, msgID, out, lang)
				if (rc.asyncUpdates || rc.enableStopPolling) && agent.HasPendingCancels(out.StopOp.Status, out.StopOp.CancelItems) {
					go pollStopUpdates(ctx, bot, agents, chatID, out.StopOp.OperationID, rc.pollInterval, rc.maxPolls)
				}
			}
			continue
		}

		if update.Message == nil {
			continue
		}
		chatID := update.Message.Chat.ID
		text := strings.TrimSpace(update.Message.Text)
		allowedChatID := currentBoundChatID()

		// ── Credential interception FIRST (before logging, tasks, history, or LLM) ──
		if text != "" && agent.ScanCredentials(text).Detected {
			lang := st.TelegramConfig().GetLanguage()
			sendMsg(bot, chatID, agent.CredentialRedirectMessage(lang))
			continue
		}

		// ── Language selection (triggered only by /lang) ──────────────────────
		if awaitingLang && allowedChatID != 0 && chatID == allowedChatID {
			if lang := parseLangChoice(text); lang != "" {
				awaitingLang = false
				st.TelegramConfig().SetLanguage(lang) //nolint:errcheck
				sendMarkdownMsg(bot, chatID, statusMsg(st, botUserID, cfg.APIServerPort, lang))
			} else {
				sendMarkdownMsg(bot, chatID, langMenuMsg())
			}
			continue
		}

		// ── /start ────────────────────────────────────────────────────────────
		if text == "/start" {
			resolveBotUser()
			if botUserID == "" {
				sendMsg(bot, chatID,
					"No account found.\nOpen the web dashboard to register, then send /start.")
				continue
			}
			if allowedChatID == 0 {
				username := ""
				if update.Message.From != nil {
					username = update.Message.From.UserName
				}
				if err := st.TelegramConfig().BindUser(chatID, "@"+username); err != nil {
					logger.Errorf("Failed to bind Telegram user: %v", err)
					sendMsg(bot, chatID, "Binding failed. Please try again.")
					continue
				}
				logger.Infof("Telegram bound to @%s (chatID: %d)", username, chatID)
			} else if chatID != allowedChatID {
				sendMsg(bot, chatID, "This bot is already bound to another account.")
				continue
			} else if agents != nil {
				agents.Reset(chatID)
			}
			lang := st.TelegramConfig().GetLanguage()
			sendMarkdownMsg(bot, chatID, statusMsg(st, botUserID, cfg.APIServerPort, lang))
			continue
		}

		// ── /lang ─────────────────────────────────────────────────────────────
		if text == "/lang" {
			awaitingLang = true
			sendMarkdownMsg(bot, chatID, langMenuMsg())
			continue
		}

		// ── /help ─────────────────────────────────────────────────────────────
		if text == "/help" {
			lang := st.TelegramConfig().GetLanguage()
			sendMarkdownMsg(bot, chatID, helpMsg(lang))
			continue
		}

		// ── Access control (always re-read from live binding) ─────────────────
		if allowedChatID != 0 && chatID != allowedChatID {
			sendMsg(bot, chatID, "Unauthorized.")
			continue
		}
		if allowedChatID == 0 {
			sendMsg(bot, chatID, "Send /start first.")
			continue
		}
		if text == "" {
			continue
		}

		// ── Refresh user before every AI call ────────────────────────────────
		resolveBotUser()
		if botUserID == "" {
			sendMsg(bot, chatID, "No account found. Open the web dashboard to register.")
			continue
		}

		lang := st.TelegramConfig().GetLanguage()
		if rc.llmFactory(st, botUserID) == nil {
			sendMarkdownMsg(bot, chatID, statusMsg(st, botUserID, cfg.APIServerPort, lang))
			continue
		}

		if rc.asyncUpdates {
			go processMessage(chatID, text)
		} else {
			processMessage(chatID, text)
		}
	}

	return true
}

func sendProposalCard(bot BotClient, agents *agent.Manager, chatID int64, card nofxiagent.ActionProposal, lang string) {
	msg := tgbotapi.NewMessage(chatID, agent.FormatProposalCard(card, lang))
	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(card.Options))
	for _, opt := range card.Options {
		data, err := agent.EncodeCallbackData(card.ProposalID, opt.Key)
		if err != nil {
			continue
		}
		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(opt.Label, data))
	}
	if len(buttons) > 0 {
		msg.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(buttons)
	}
	if sent, err := bot.Send(msg); err == nil && agents != nil {
		agents.RecordProposalMessage(card.ProposalID, chatID, sent.MessageID)
	}
}

func registerStopTracker(agents *agent.Manager, chatID int64, msgID int, out *agent.ConfirmOutcome, lang string) {
	if agents == nil || out == nil || out.StopOp == nil || msgID == 0 {
		return
	}
	extra := []string{}
	if out.StopOp.Warning != "" {
		extra = append(extra, out.StopOp.Warning)
	}
	text := agent.FormatStopOutcome(out.StopOp.OperationID, out.TraderID, out.StopOp.Status, out.StopOp.Reason, out.StopOp.CancelItems, lang, extra)
	agents.StopTracker().Track(agent.StopMessageRef{
		OperationID: out.StopOp.OperationID,
		TraderID:    out.TraderID,
		ChatID:      chatID,
		MessageID:   msgID,
		Lang:        lang,
		LastStatus:  out.StopOp.Status,
		LastDigest:  agent.DigestText(text),
		Resolved:    !agent.HasPendingCancels(out.StopOp.Status, out.StopOp.CancelItems),
	})
}

func pollStopUpdates(ctx context.Context, bot BotClient, agents *agent.Manager, chatID int64, opID string, interval time.Duration, maxPolls int) {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	if maxPolls <= 0 {
		maxPolls = 20
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for i := 0; i < maxPolls; i++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, resolved, err := agents.SyncStopOperation(ctx, chatID, opID, func(cid int64, mid int, text string) error {
				_, sendErr := bot.Send(tgbotapi.NewEditMessageText(cid, mid, text))
				return sendErr
			})
			if err == nil && resolved {
				return
			}
		}
	}
}

func answerCallback(bot BotClient, callbackID, text string) {
	_, _ = bot.Send(tgbotapi.NewCallback(callbackID, text))
}

func sendMsg(bot BotClient, chatID int64, text string) {
	msg := tgbotapi.NewMessage(chatID, text)
	bot.Send(msg) //nolint:errcheck
}

func sendMarkdownMsg(bot BotClient, chatID int64, text string) {
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ParseMode = "Markdown"
	if _, err := bot.Send(msg); err != nil {
		plain := tgbotapi.NewMessage(chatID, text)
		bot.Send(plain) //nolint:errcheck
	}
}

// ── LLM client ───────────────────────────────────────────────────────────────

func newLLMClient(st *store.Store, userID string) mcp.AIClient {
	if tgCfg, err := st.TelegramConfig().Get(); err == nil && tgCfg.ModelID != "" {
		if model, err := st.AIModel().Get(userID, tgCfg.ModelID); err == nil && model.Enabled {
			apiKey := string(model.APIKey)
			if apiKey != "" {
				client := clientForProvider(model.Provider, model.ClientOptions()...)
				client.SetAPIKey(apiKey, model.CustomAPIURL, model.CustomModelName)
				logger.Infof("Telegram agent: provider=%s user=%s effort=%s", model.Provider, userID, model.ReasoningEffort)
				return client
			}
		}
	}

	if model, err := st.AIModel().GetDefault(userID); err == nil {
		apiKey := string(model.APIKey)
		if apiKey != "" {
			client := clientForProvider(model.Provider, model.ClientOptions()...)
			client.SetAPIKey(apiKey, model.CustomAPIURL, model.CustomModelName)
			logger.Infof("Telegram agent: provider=%s user=%s effort=%s", model.Provider, userID, model.ReasoningEffort)
			return client
		}
	}

	for _, pair := range []struct{ provider, key, url string }{
		{"deepseek", os.Getenv("DEEPSEEK_API_KEY"), mcp.DefaultDeepSeekBaseURL},
		{"openai", os.Getenv("OPENAI_API_KEY"), ""},
		{"claude", os.Getenv("ANTHROPIC_API_KEY"), ""},
	} {
		if pair.key != "" {
			client := clientForProvider(pair.provider, store.DefaultModelClientOptions("")...)
			client.SetAPIKey(pair.key, pair.url, "")
			return client
		}
	}
	return nil
}

func clientForProvider(provider string, opts ...mcp.ClientOption) mcp.AIClient {
	client := mcp.NewAIClientByProvider(provider, opts...)
	if client == nil {
		client = mcp.NewAIClientByProvider("deepseek", opts...)
	}
	return client
}

// ── Status & Help messages ───────────────────────────────────────────────────

func statusMsg(st *store.Store, userID string, _ int, lang string) string {
	webURL := "http://localhost:3000"

	hasModel := false
	if _, err := st.AIModel().GetDefault(userID); err == nil {
		hasModel = true
	}

	hasExchange := false
	if exchanges, err := st.Exchange().List(userID); err == nil {
		for _, e := range exchanges {
			if e.Enabled {
				hasExchange = true
				break
			}
		}
	}

	if !hasModel || !hasExchange {
		missing := ""
		if lang == "zh" {
			if !hasModel {
				missing += "\n❌ AI 模型 → 设置 → AI 模型 → 添加"
			}
			if !hasExchange {
				missing += "\n❌ 交易所 → 设置 → 交易所 → 添加"
			}
			return "⚙️ *需要完成初始配置*\n\n打开 Web 管理界面完成配置：\n→ " + webURL + "\n" + missing + "\n\n配置完成后发送 /start"
		}
		if !hasModel {
			missing += "\n❌ AI Model → Settings → AI Models → Add"
		}
		if !hasExchange {
			missing += "\n❌ Exchange → Settings → Exchanges → Add"
		}
		return "⚙️ *Setup required*\n\nOpen the web dashboard to complete setup:\n→ " + webURL + "\n" + missing + "\n\nSend /start when done."
	}

	if lang == "zh" {
		return `✅ *NOFX 就绪！*

直接告诉我你想做什么：

📊 "查看我的持仓"
💰 "账户余额多少"
🤖 "帮我起草 BTC 趋势策略"（创建默认停止，启动需另行确认）
⏹ "停止交易员"（先展示撤单范围与保护说明）

/help 查看更多 · /lang 切换语言`
	}
	return `✅ *NOFX is ready!*

Just tell me what you want:

📊 "Show my positions"
💰 "What's my balance?"
🤖 "Draft a BTC trend strategy" (traders start stopped; startup requires separate confirmation)
⏹ "Stop trader" (previews cancel scope and protection notices first)

/help for more · /lang to change language`
}

func langMenuMsg() string {
	return "🌐 *Choose your language*\n\n1 — English\n2 — 中文\n\nReply with 1 or 2"
}

func parseLangChoice(text string) string {
	switch strings.TrimSpace(text) {
	case "1", "en", "EN", "English", "english":
		return "en"
	case "2", "zh", "ZH", "中文", "chinese", "Chinese":
		return "zh"
	}
	return ""
}

func helpMsg(lang string) string {
	if lang == "zh" {
		return `*NOFX 使用指南*

*查询*
• "查看我的持仓"
• "账户余额多少"
• "列出我的交易员"

*起草与确认（分步授权）*
• "帮我起草 BTC 趋势策略"
• "起草创建交易员"（默认停止，启动需另行确认）

*控制*
• "启动交易员"（独立确认与复核）
• "停止交易员"（先预览撤单范围，取消零撤单）

*安全提示*
请勿在对话中发送交易所 API Key/Secret，请前往 Web 端交易所配置页面填写。

*命令*
/start — 刷新状态与重置 Telegram 会话
/lang  — 切换语言
/help  — 帮助`
	}
	return `*NOFX Help*

*Query*
• "Show my positions"
• "What's my balance?"
• "List my traders"

*Draft & confirm (separate steps)*
• "Draft a BTC trend strategy"
• "Draft creating a trader" (created stopped; starting needs separate confirmation)

*Control*
• "Start trader" (separate confirmation & re-verification)
• "Stop trader" (previews cancel scope; cancelling sends zero cancels)

*Security*
Never send exchange API keys or secrets in chat; use the Web Exchange configuration page.

*Commands*
/start — refresh status and reset Telegram session
/lang  — change language
/help  — show this`
}
