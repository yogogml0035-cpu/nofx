package telegram

import (
	"context"
	"errors"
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

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	nofxiagent "nofx/agent"
)

// BotClient abstracts the Telegram transport so tests can record every sent
// message, inline keyboard, edit, and callback answer without real Bot API traffic.
type BotClient interface {
	SelfUserName() string
	SelfID() int64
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

func (c *tgAPIClient) SelfID() int64 {
	if c.bot == nil {
		return 0
	}
	return c.bot.Self.ID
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
func WithLLMFactory(fn func(st *store.Store, userID string) mcp.AIClient) BotOption {
	return func(rc *botRuntimeConfig) {
		if fn != nil {
			rc.llmFactory = fn
		}
	}
}

func RunBotLoop(ctx context.Context, bot BotClient, cfg *config.Config, st *store.Store, opts ...BotOption) bool {
	return runBotLoop(ctx, bot, cfg, st, opts...)
}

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
	return e.agent.ExecuteExternalManualTrade(
		ctx, userID, proposalID, option, nofxiagent.ExternalManualTradeRequestFromSpec(spec),
	)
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
			agent.WithBotSelfID(bot.SelfID()),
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
			logger.Infof("Bot: user changed -> %s (%s)", botUserID, botUserEmail)
		}
		return true
	}
	resolveBotUser()

	type langChatKey struct {
		chatID   int64
		senderID int64
	}
	var langMu sync.Mutex
	awaitingLangMap := make(map[langChatKey]bool)

	freshTelegramCfg := func() *store.TelegramConfig {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		tcfg, err := st.TelegramConfig().GetContext(cctx)
		if err != nil {
			return nil
		}
		return tcfg
	}

	authorizeSender := func(chatID int64, chatType string, senderID int64, isCallback, isForwarded bool) bool {
		tcfg := freshTelegramCfg()
		if tcfg == nil || tcfg.ChatID == 0 || chatID <= 0 || chatType != "private" || isForwarded || senderID <= 0 {
			return false
		}
		if tcfg.BoundSenderID != nil {
			return *tcfg.BoundSenderID != 0 && chatID == tcfg.ChatID && senderID == *tcfg.BoundSenderID
		}
		if isCallback || chatID != tcfg.ChatID || senderID != chatID {
			return false
		}
		ok, err := st.TelegramConfig().BackfillBoundSender(chatID, senderID)
		return err == nil && ok
	}

	processMessage := func(chatID int64, uid string, text string) {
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
				sendProposalCard(ctx, bot, agents, st, uid, chatID, card, lang)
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

	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	updates := bot.GetUpdatesChan(u)

	for update := range updates {
		if update.CallbackQuery != nil {
			cq := update.CallbackQuery
			if cq.Message == nil || cq.Message.Chat == nil || cq.Message.From == nil || cq.From == nil {
				answerCallback(bot, cq.ID, "Unauthorized.")
				continue
			}
			chatID := cq.Message.Chat.ID
			chatType := cq.Message.Chat.Type
			senderID := cq.From.ID
			msgSenderID := cq.Message.From.ID
			msgID := cq.Message.MessageID
			isFwd := isForwardedMessage(cq.Message)

			if !authorizeSender(chatID, chatType, senderID, true, isFwd) {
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
			auth := agent.TelegramCardAuth{
				ChatID: chatID, ChatType: chatType, SenderID: senderID,
				MsgSenderID: msgSenderID, BotSelfID: bot.SelfID(), MsgID: int64(msgID),
				IsCallback: true, OrdinaryReply: false, IsForwarded: isFwd,
			}
			reply, out, cbErr := agents.HandleCallback(ctx, chatID, botUserID, proposalID, option, lang, auth)
			if cbErr != nil {
				toast := strings.TrimSpace(reply)
				if toast == "" {
					toast = localText(lang, "操作未执行，请核对卡片状态后重试。", "Action not executed. Check card status and retry.")
				}
				if r := []rune(toast); len(r) > 180 {
					toast = string(r[:180])
				}
				answerCallback(bot, cq.ID, toast)
				continue
			}
			if out != nil && len(out.TargetButtons) > 0 && msgID != 0 {
				rows := make([][]tgbotapi.InlineKeyboardButton, 0, len(out.TargetButtons))
				for _, b := range out.TargetButtons {
					rows = append(rows, []tgbotapi.InlineKeyboardButton{tgbotapi.NewInlineKeyboardButtonData(b.Text, b.CallbackData)})
				}
				bot.Send(tgbotapi.NewEditMessageReplyMarkup(chatID, msgID, tgbotapi.NewInlineKeyboardMarkup(rows...))) //nolint:errcheck
				answerCallback(bot, cq.ID, localText(lang, "请选择目标交易员", "Choose a target trader"))
				continue
			}
			if msgID != 0 {
				editText := reply
				if editText == "" && out != nil {
					editText = out.DisplayText
				}
				if editText != "" {
					edit := tgbotapi.NewEditMessageText(chatID, msgID, editText)
					bot.Send(edit) //nolint:errcheck
				}
			}
			toast := localText(lang, "已完成", "Done")
			if out != nil && out.Result != nil && out.Result.AlreadyProcessed {
				toast = localText(lang, "已返回原处理结果", "Original result returned")
			}
			answerCallback(bot, cq.ID, toast)
			if cbErr == nil && out != nil && out.StopOp != nil && msgID != 0 {
				registerStopTracker(agents, chatID, msgID, out, lang)
				if (rc.asyncUpdates || rc.enableStopPolling) && agent.HasPendingCancels(out.StopOp.Status, out.StopOp.CancelItems) {
					go pollStopUpdates(ctx, bot, agents, chatID, out.StopOp.OperationID, rc.pollInterval, rc.maxPolls)
				}
			}
			continue
		}

		msg := update.Message
		if msg == nil || msg.Chat == nil {
			continue
		}
		chatID := msg.Chat.ID
		chatType := msg.Chat.Type
		senderID := int64(0)
		if msg.From != nil {
			senderID = msg.From.ID
		}
		text := strings.TrimSpace(msg.Text)
		isFwd := isForwardedMessage(msg)

		// /start handling: only /start <token> in private non-forwarded chat binds; bare /start never binds.
		fields := strings.Fields(text)
		isStart := len(fields) > 0 && (fields[0] == "/start" || strings.HasPrefix(fields[0], "/start@"))
		if isStart {
			if chatType != "private" || chatID <= 0 {
				sendMsg(bot, chatID, localText(st.TelegramConfig().GetLanguage(),
					"请在与机器人的私聊中完成绑定，群聊不支持绑定。",
					"Please bind in a private chat with the bot. Group chats cannot be bound."))
				continue
			}
			langNow := st.TelegramConfig().GetLanguage()
			if len(fields) > 2 {
				sendMsg(bot, chatID, localText(langNow, "用法：/start <绑定令牌>，令牌请在 Web 设置中生成。", "Usage: /start <bind token>. Generate a token in Web settings."))
				continue
			}
			if len(fields) == 2 {
				if isFwd || msg.From == nil {
					sendMsg(bot, chatID, rebindPromptText(langNow))
					continue
				}
				resolveBotUser()
				if botUserID == "" {
					sendMsg(bot, chatID, "No account found. Open the web dashboard to register first.")
					continue
				}
				bindErr := st.TelegramConfig().ConsumeBindToken(fields[1], botUserID, chatID, msg.From.ID, msg.From.UserName)
				if bindErr != nil {
					switch {
					case errors.Is(bindErr, store.ErrTelegramOtherChatBound):
						sendMsg(bot, chatID, localText(langNow, "本机器人已绑定到另一个私聊，请先在 Web 设置中解绑。", "This bot is already bound to another private chat. Unbind in Web settings first."))
					case errors.Is(bindErr, store.ErrBindTokenExpired):
						sendMsg(bot, chatID, localText(langNow, "绑定令牌已过期，请在 Web 设置重新生成。", "Bind token expired. Please generate a new token in Web settings."))
					default:
						sendMsg(bot, chatID, localText(langNow, "绑定令牌无效或已使用，请在 Web 设置重新生成。", "Bind token is invalid or already used. Please generate a new token in Web settings."))
					}
					continue
				}
				logger.Infof("Telegram bound private chat %d to sender %d", chatID, msg.From.ID)
				sendMsg(bot, chatID, localText(langNow,
					"绑定成功。后续操作请点击原确认卡按钮或直接回复该原卡。",
					"Bound successfully. Authorize actions with buttons on the original card or a direct reply to that card."))
				continue
			}

			// Bare /start: status only for already authorized sender, never binds.
			if !authorizeSender(chatID, chatType, senderID, false, isFwd) {
				sendMsg(bot, chatID, bindPromptForUnboundText(langNow))
				continue
			}
			resolveBotUser()
			if botUserID == "" {
				sendMsg(bot, chatID, "No account found. Open the web dashboard to register first.")
				continue
			}
			sendMarkdownMsg(bot, chatID, statusMsg(st, botUserID, cfg.APIServerPort, st.TelegramConfig().GetLanguage()))
			continue
		}

		// In-memory credential scan never logs or forwards raw text.
		credDetected := text != "" && agent.ScanCredentials(text).Detected

		// Access control FIRST: before /lang, /help, awaitingLang, model checks and placeholder.
		if !authorizeSender(chatID, chatType, senderID, false, isFwd) {
			sendMsg(bot, chatID, rebindPromptText(st.TelegramConfig().GetLanguage()))
			continue
		}
		if credDetected {
			sendMsg(bot, chatID, agent.CredentialRedirectMessage(st.TelegramConfig().GetLanguage()))
			continue
		}

		lk := langChatKey{chatID: chatID, senderID: senderID}
		langMu.Lock()
		isAwaitingLang := awaitingLangMap[lk]
		langMu.Unlock()
		if isAwaitingLang {
			if chosen := parseLangChoice(text); chosen != "" {
				langMu.Lock()
				delete(awaitingLangMap, lk)
				langMu.Unlock()
				_ = st.TelegramConfig().SetLanguage(chosen)
				resolveBotUser()
				sendMarkdownMsg(bot, chatID, statusMsg(st, botUserID, cfg.APIServerPort, chosen))
			} else {
				sendMarkdownMsg(bot, chatID, langMenuMsg())
			}
			continue
		}

		if text == "/lang" {
			langMu.Lock()
			awaitingLangMap[lk] = true
			langMu.Unlock()
			sendMarkdownMsg(bot, chatID, langMenuMsg())
			continue
		}

		if text == "/help" {
			sendMarkdownMsg(bot, chatID, helpMsg(st.TelegramConfig().GetLanguage()))
			continue
		}

		// Proposal ID commands never execute: list visible pending cards only.
		if agent.IsProposalIDCommand(text) {
			resolveBotUser()
			if botUserID != "" {
				sendMsg(bot, chatID, agent.BuildTelegramPendingListPrompt(ctx, st, botUserID, time.Now().UTC(), st.TelegramConfig().GetLanguage()))
			} else {
				sendMsg(bot, chatID, localText(st.TelegramConfig().GetLanguage(), "请先完成绑定。", "Please bind first."))
			}
			continue
		}

		// Reply-to-card narrow directives route to THAT exact original message ID only.
		if msg.ReplyToMessage != nil {
			if directive := agent.ParseNarrowCardReplyDirective(text); directive != "" {
				langNow := st.TelegramConfig().GetLanguage()
				resolveBotUser()
				if botUserID == "" || agents == nil {
					sendMsg(bot, chatID, "No account found. Open the web dashboard to register.")
					continue
				}
				replyToMsgID := int64(msg.ReplyToMessage.MessageID)
				replyToSenderID := int64(0)
				if msg.ReplyToMessage.From != nil {
					replyToSenderID = msg.ReplyToMessage.From.ID
				}
				botSelfID := bot.SelfID()
				if replyToMsgID <= 0 || replyToSenderID == 0 || replyToSenderID != botSelfID {
					sendMsg(bot, chatID, localText(langNow,
						"未找到可验证的原确认卡，请点击有效原卡上的按钮操作。",
						"Original card could not be verified. Use buttons on a valid original card."))
					continue
				}
				lctx, lcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				refRow, lookupErr := st.ActionProposal().GetByTelegramMessageID(lctx, botUserID, replyToMsgID)
				lcancel()
				if lookupErr != nil || refRow == nil || refRow.TelegramMessageID == nil || *refRow.TelegramMessageID != replyToMsgID {
					sendMsg(bot, chatID, localText(langNow,
						"未找到对应的原确认卡，请点击有效原卡上的按钮操作。",
						"Original card not found. Use buttons on a valid original card."))
					continue
				}
				auth := agent.TelegramCardAuth{
					ChatID: chatID, ChatType: chatType, SenderID: senderID,
					MsgSenderID: replyToSenderID, BotSelfID: botSelfID, MsgID: replyToMsgID,
					IsCallback: false, OrdinaryReply: true, IsForwarded: false,
				}
				replyText, _, _ := agents.HandleCardReply(ctx, chatID, botUserID, refRow.ID, directive, langNow, auth)
				sendMsg(bot, chatID, replyText)
				continue
			}
		}

		// Standalone narrow confirm/cancel lists pending cards only (zero execution, zero LLM).
		if msg.ReplyToMessage == nil && agent.ParseNarrowCardReplyDirective(text) != "" {
			resolveBotUser()
			if botUserID != "" {
				sendMsg(bot, chatID, agent.BuildTelegramPendingListPrompt(ctx, st, botUserID, time.Now().UTC(), st.TelegramConfig().GetLanguage()))
			} else {
				sendMsg(bot, chatID, localText(st.TelegramConfig().GetLanguage(), "请先完成绑定。", "Please bind first."))
			}
			continue
		}

		if text == "" {
			continue
		}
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
			go processMessage(chatID, botUserID, text)
		} else {
			processMessage(chatID, botUserID, text)
		}
	}

	return true
}

func isForwardedMessage(m *tgbotapi.Message) bool {
	if m == nil {
		return true
	}
	return m.ForwardFrom != nil || m.ForwardSenderName != "" || m.ForwardDate != 0 ||
		m.ForwardFromChat != nil || m.ForwardFromMessageID != 0 || m.ForwardSignature != "" || m.IsAutomaticForward
}

func localText(lang, zh, en string) string {
	if lang == "zh" {
		return zh
	}
	return en
}

func rebindPromptText(lang string) string {
	return localText(lang,
		"未授权或绑定已失效。请在 Web 设置生成绑定令牌，并在私聊发送 /start <令牌> 完成绑定。",
		"Unauthorized or binding revoked. Generate a bind token in Web settings and send /start <token> in private chat.")
}

func bindPromptForUnboundText(lang string) string {
	return localText(lang,
		"请在 Web 设置 → Telegram 点击「生成绑定令牌」，并在与本机器人的私聊中发送 /start <令牌> 完成绑定。",
		"Generate a bind token in Web Settings -> Telegram and send /start <token> in a private chat with this bot.")
}

func stripInlineKeyboard(bot BotClient, chatID int64, messageID int) {
	if bot == nil || messageID == 0 {
		return
	}
	empty := tgbotapi.InlineKeyboardMarkup{InlineKeyboard: [][]tgbotapi.InlineKeyboardButton{}}
	_, _ = bot.Send(tgbotapi.NewEditMessageReplyMarkup(chatID, messageID, empty))
}

func sendProposalCard(ctx context.Context, bot BotClient, agents *agent.Manager, st *store.Store, userID string, chatID int64, card nofxiagent.ActionProposal, lang string) {
	msg := tgbotapi.NewMessage(chatID, agent.FormatProposalCard(card, lang))
	buttons := make([]tgbotapi.InlineKeyboardButton, 0, len(card.Options))
	for _, opt := range card.Options {
		data, err := agent.EncodeCallbackData(card.ProposalID, opt.Key)
		if err != nil {
			continue
		}
		buttons = append(buttons, tgbotapi.NewInlineKeyboardButtonData(agent.ProposalOptionLabel(opt, lang, len(card.AffectedTraders)), data))
	}
	if len(buttons) > 0 {
		msg.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(buttons)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if st == nil || userID == "" {
		sent, err := bot.Send(msg)
		if err == nil && sent.MessageID > 0 {
			stripInlineKeyboard(bot, chatID, sent.MessageID)
		}
		return
	}

	sent, err := bot.Send(msg)
	if err != nil || sent.MessageID <= 0 {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, ferr := st.ActionProposal().FailPendingDelivery(fctx, userID, card.ProposalID, time.Now().UTC())
		cancel()
		logger.Warnf("Telegram proposal card delivery failed for proposal %s (delivery_unconfirmed, persist_failed=%t)", card.ProposalID, ferr != nil)
		return
	}

	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	ok, casErr := st.ActionProposal().SetTelegramMessageID(dbCtx, userID, card.ProposalID, int64(sent.MessageID), time.Now().UTC())
	cancel()
	if casErr == nil && ok {
		if agents != nil {
			agents.RecordProposalMessage(card.ProposalID, chatID, sent.MessageID)
		}
		return
	}

	stripInlineKeyboard(bot, chatID, sent.MessageID)
	fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, ferr := st.ActionProposal().FailPendingDelivery(fctx, userID, card.ProposalID, time.Now().UTC())
	fcancel()
	logger.Warnf("Telegram proposal card message ID persistence failed for proposal %s (cas_error=%t fail_error=%t)", card.ProposalID, casErr != nil, ferr != nil)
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
• 创建策略、创建交易员（默认停止）与启动交易员分别成卡、分别授权

*确认与取消*
• 点击原确认卡下方按钮，或直接回复该原卡「确认」/「取消」
• 普通回复不能确认大额、共用修改或独立复制，请点击原卡对应按钮
• 单独发送「确认」只列出待确认卡片，不会执行

*绑定与命令*
• 首次使用或解绑后，在 Web 设置生成绑定令牌并在私聊发送 /start <令牌> 绑定
/start  — 查看当前状态
/lang   — 切换语言
/help   — 帮助

*安全提示*
请勿在对话中发送交易所 API Key/Secret，请前往 Web 端交易所配置页面填写。`
	}
	return `*NOFX Help*

*Query*
• "Show my positions"
• "What's my balance?"
• "List my traders"

*Draft & confirm (separate steps)*
• "Draft a BTC trend strategy"
• Strategy creation, trader creation (stopped by default) and startup are separate cards and confirmations

*Confirm & cancel*
• Tap buttons on the original card, or reply directly to that card with "confirm" / "cancel"
• Ordinary replies cannot confirm large orders, shared updates, or forks; tap the specific button
• Sending "confirm" by itself only lists pending cards and never executes

*Bind & commands*
• On first setup or after unbind, generate a bind token in Web Settings and send /start <token> in private chat
/start  — show current status
/lang   — change language
/help   — show this

*Security*
Never send exchange API keys or secrets in chat; use the Web Exchange configuration page.`
}
