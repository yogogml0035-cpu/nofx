package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	nofxiagent "nofx/agent"
	"nofx/store"
)

const (
	// ChannelTelegram isolates Telegram tasks, session generations and proposals
	// from the web workspace channel.
	ChannelTelegram = nofxiagent.ProposalChannelTelegram

	proposalTTL = 5 * time.Minute
)

var (
	// ErrCrossChannelProposal rejects referencing a proposal bound to another channel (e.g. web).
	ErrCrossChannelProposal = errors.New("cross-channel confirmation is forbidden")
	// ErrBindingChanged rejects confirmations after Telegram binding or user identity changed.
	ErrBindingChanged = errors.New("telegram binding or permission changed; proposal rejected")
	// ErrChainedActionForbidden rejects combined create-and-start requests.
	ErrChainedActionForbidden      = errors.New("chained create-and-start is forbidden; create and start require separate confirmations")
	ErrSpecialOptionRequiresButton = errors.New("special proposal option requires original card button")
)

type TelegramCardAuth struct {
	ChatID        int64
	ChatType      string
	SenderID      int64
	MsgSenderID   int64
	BotSelfID     int64
	MsgID         int64
	IsCallback    bool
	OrdinaryReply bool
	IsForwarded   bool
}

// BindingSnapshot captures server-verified Telegram identity at draft creation.
type BindingSnapshot struct {
	UserID        string `json:"user_id"`
	ChatID        int64  `json:"chat_id"`
	BoundAtNano   int64  `json:"bound_at_nano"`
	BoundSenderID int64  `json:"bound_sender_id,omitempty"`
	BindNonce     string `json:"bind_nonce,omitempty"`
}

// PermissionProvider decides whether the bound user/chat may execute actionKind.
// Returning false rejects drafting and immediately rejects confirmation.
type PermissionProvider func(userID string, chatID int64, actionKind string) (bool, string)

type proposalEnvelope struct {
	Binding   BindingSnapshot `json:"binding"`
	Payload   json.RawMessage `json:"payload"`
	BotSelfID int64           `json:"bot_self_id,omitempty"`
}

type proposalDraftInput struct {
	ObjectType      string
	ObjectID        string
	ObjectVersion   int64
	ActionKind      string
	ToolName        string
	TargetName      string
	Diff            []nofxiagent.ProposalDiffItem
	AffectedTraders []nofxiagent.ProposalAffectedTrader
	Warnings        []nofxiagent.ProposalWarning
	Options         []nofxiagent.ProposalOption
	Risk            string
	Payload         any
	ExpiresAt       time.Time
}

// StrategyDraftArgs is the structured tool payload for draft_strategy_action.
type StrategyDraftArgs struct {
	Action           string         `json:"action"`
	StrategyID       string         `json:"strategy_id"`
	Name             string         `json:"name"`
	Description      string         `json:"description"`
	Config           map[string]any `json:"config"`
	AllowClamped     bool           `json:"allow_clamped_update"`
	Confirmed        bool           `json:"confirmed,omitempty"`          // ignored structurally
	StartAfterCreate bool           `json:"start_after_create,omitempty"` // rejected
	AutoStart        bool           `json:"auto_start,omitempty"`         // rejected
	AndStart         bool           `json:"and_start,omitempty"`          // rejected
}

// TraderDraftArgs is the structured tool payload for draft_trader_action.
type TraderDraftArgs struct {
	Action              string `json:"action"`
	TraderID            string `json:"trader_id"`
	Name                string `json:"name"`
	AIModelID           string `json:"ai_model_id"`
	ExchangeID          string `json:"exchange_id"`
	StrategyID          string `json:"strategy_id"`
	ScanIntervalMinutes *int   `json:"scan_interval_minutes"`
	IsCrossMargin       *bool  `json:"is_cross_margin"`
	Confirmed           bool   `json:"confirmed,omitempty"`          // ignored structurally
	StartAfterCreate    bool   `json:"start_after_create,omitempty"` // rejected
	AutoStart           bool   `json:"auto_start,omitempty"`         // rejected
	AndStart            bool   `json:"and_start,omitempty"`          // rejected
}

type traderCreatePayload struct {
	TraderID            string  `json:"trader_id"`
	Name                string  `json:"name"`
	AIModelID           string  `json:"ai_model_id"`
	ExchangeID          string  `json:"exchange_id"`
	StrategyID          string  `json:"strategy_id"`
	ScanIntervalMinutes int     `json:"scan_interval_minutes"`
	IsCrossMargin       bool    `json:"is_cross_margin"`
	InitialBalance      float64 `json:"initial_balance"`
}

type traderUpdatePayload struct {
	TraderID            string `json:"trader_id"`
	AIModelID           string `json:"ai_model_id"`
	ExchangeID          string `json:"exchange_id"`
	StrategyID          string `json:"strategy_id"`
	ScanIntervalMinutes int    `json:"scan_interval_minutes"`
	IsCrossMargin       bool   `json:"is_cross_margin"`
}

type traderStopPayload struct {
	TraderID    string `json:"trader_id"`
	RunID       int64  `json:"run_id"`
	OperationID string `json:"operation_id,omitempty"`
	IsGrid      bool   `json:"is_grid,omitempty"`
}

type strategyWritePayload struct {
	StrategyID  string `json:"strategy_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ConfigJSON  string `json:"config_json"`
}

// ConfirmOutcome extends ProposalExecutionResult with optional stop tracking data.
type ConfirmOutcome struct {
	Result        *nofxiagent.ProposalExecutionResult
	StopOp        *stopOperationResponse
	IsGridStop    bool
	TraderID      string
	DisplayText   string
	TargetButtons []ProposalTargetButton
}

type ProposalTargetButton struct {
	Text         string
	CallbackData string
}

func (a *Agent) verifyTelegramCardEnvelopeDB(db *gorm.DB, callerUserID string, callerChatID int64, row *store.ActionProposal, env proposalEnvelope, auth TelegramCardAuth) error {
	if row == nil {
		return ErrBindingChanged
	}
	if row.Channel != ChannelTelegram {
		return ErrCrossChannelProposal
	}
	if callerUserID == "" || row.UserID != callerUserID || callerChatID == 0 || auth.ChatID != callerChatID {
		return ErrBindingChanged
	}
	if auth.ChatType != "private" || auth.IsForwarded || auth.SenderID == 0 || auth.MsgID == 0 || auth.MsgSenderID == 0 {
		return ErrBindingChanged
	}
	var cfg store.TelegramConfig
	if err := db.First(&cfg, 1).Error; err != nil || cfg.ChatID == 0 || cfg.BoundSenderID == nil || *cfg.BoundSenderID == 0 {
		return ErrBindingChanged
	}
	if cfg.ChatID != callerChatID || *cfg.BoundSenderID != auth.SenderID {
		return ErrBindingChanged
	}
	if a.botSelfID == 0 || auth.MsgSenderID != a.botSelfID {
		return ErrBindingChanged
	}
	if auth.BotSelfID != 0 && auth.BotSelfID != a.botSelfID {
		return ErrBindingChanged
	}
	if env.BotSelfID != 0 && env.BotSelfID != a.botSelfID {
		return ErrBindingChanged
	}
	if row.TelegramMessageID == nil || *row.TelegramMessageID == 0 || *row.TelegramMessageID != auth.MsgID {
		return ErrBindingChanged
	}
	if cfg.BoundAt.UTC().UnixNano() != env.Binding.BoundAtNano {
		return ErrBindingChanged
	}
	if cfg.BoundNonce == "" || env.Binding.BindNonce == "" || cfg.BoundNonce != env.Binding.BindNonce {
		return ErrBindingChanged
	}
	if env.Binding.BoundSenderID != 0 && *cfg.BoundSenderID != env.Binding.BoundSenderID {
		return ErrBindingChanged
	}
	return a.verifyLiveBindingDB(db, callerUserID, callerChatID, env.Binding, row.ActionKind)
}

func ordinaryReplyConfirmOption(optionsJSON string, requested string, ordinaryReply bool) (string, error) {
	if !ordinaryReply {
		return requested, nil
	}
	if requested != "" && requested != nofxiagent.ProposalOptionConfirm {
		return "", ErrSpecialOptionRequiresButton
	}
	resolved, err := store.ResolveProposalOption(optionsJSON, nofxiagent.ProposalOptionConfirm)
	if err != nil || resolved != nofxiagent.ProposalOptionConfirm {
		return "", ErrSpecialOptionRequiresButton
	}
	return nofxiagent.ProposalOptionConfirm, nil
}

func ParseNarrowCardReplyDirective(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	r := []rune(s)
	last := r[len(r)-1]
	if last == '.' || last == '。' || last == '!' || last == '！' {
		s = strings.TrimSpace(string(r[:len(r)-1]))
	}
	switch strings.ToLower(s) {
	case "确认", "confirm":
		return "confirm"
	case "取消", "cancel":
		return "cancel"
	default:
		return ""
	}
}

func IsProposalIDCommand(text string) bool {
	trimmed := strings.TrimSpace(text)
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	isVerb := func(v string) bool {
		switch strings.ToLower(v) {
		case "确认", "confirm", "取消", "cancel":
			return true
		}
		return false
	}
	first := strings.ToLower(fields[0])
	if strings.HasPrefix(first, "prop_") {
		return true
	}
	return len(fields) >= 2 && isVerb(first) && strings.HasPrefix(strings.ToLower(fields[1]), "prop_")
}

func IsStandaloneProposalDirective(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return ParseNarrowCardReplyDirective(trimmed) != "" || IsProposalIDCommand(trimmed)
}

func BuildTelegramPendingListPrompt(ctx context.Context, st *store.Store, userID string, now time.Time, lang string) string {
	if st == nil || strings.TrimSpace(userID) == "" {
		return labelOr("当前没有可操作的待确认卡片。", "No actionable pending cards right now.", lang)
	}
	gen, err := st.AgentTask().CurrentGeneration(ctx, userID, ChannelTelegram)
	if err != nil {
		return labelOr("暂时无法读取待确认列表，请点击原卡按钮操作。", "Could not read pending list; use buttons on the original card.", lang)
	}
	rows, err := st.ActionProposal().ListPending(ctx, userID, ChannelTelegram, gen, 50)
	if err != nil {
		return labelOr("暂时无法读取待确认列表，请点击原卡按钮操作。", "Could not read pending list; use buttons on the original card.", lang)
	}
	nowMS := now.UTC().UnixMilli()
	lines := make([]string, 0, 10)
	for _, r := range rows {
		if r.Status != store.ProposalStatusPending || r.SessionGeneration != gen || r.ExpiresAt <= nowMS {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s", nofxiagent.RenderProposalTitle(r.ActionKind, r.TargetName, false, lang)))
		if len(lines) >= 10 {
			break
		}
	}
	if len(lines) == 0 {
		return labelOr("当前没有待确认的操作。新操作请以原卡按钮授权。", "No pending actions right now. Use buttons on an original card to authorize.", lang)
	}
	body := strings.Join(lines, "\n")
	return labelOr(
		"待确认操作如下（文字确认不会执行任何操作）：\n"+body+"\n请点击对应原卡上的按钮，或直接回复该原卡「确认」/「取消」。",
		"Pending actions (plain text never executes them):\n"+body+"\nTap a button on the specific original card, or reply directly to that card with \"confirm\" / \"cancel\".",
		lang,
	)
}

func (a *Agent) captureBinding() (BindingSnapshot, error) {
	if a.st == nil {
		return BindingSnapshot{}, errors.New("store unavailable")
	}
	if a.userID == "" || a.chatID == 0 {
		return BindingSnapshot{}, ErrBindingChanged
	}
	cfg, err := a.st.TelegramConfig().Get()
	if err != nil || cfg == nil || cfg.ChatID == 0 {
		return BindingSnapshot{}, ErrBindingChanged
	}
	if cfg.ChatID != a.chatID {
		return BindingSnapshot{}, ErrBindingChanged
	}
	return BindingSnapshot{
		UserID:        a.userID,
		ChatID:        cfg.ChatID,
		BoundAtNano:   cfg.BoundAt.UTC().UnixNano(),
		BoundSenderID: derefInt64(cfg.BoundSenderID),
		BindNonce:     cfg.BoundNonce,
	}, nil
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func (a *Agent) verifyLiveBinding(callerUserID string, callerChatID int64, expected BindingSnapshot, actionKind string) error {
	if a.st == nil {
		return ErrBindingChanged
	}
	return a.verifyLiveBindingDB(a.st.GormDB(), callerUserID, callerChatID, expected, actionKind)
}

func (a *Agent) verifyLiveBindingDB(db *gorm.DB, callerUserID string, callerChatID int64, expected BindingSnapshot, actionKind string) error {
	if callerUserID == "" || callerChatID == 0 {
		return ErrBindingChanged
	}
	if expected.UserID != callerUserID || expected.ChatID != callerChatID {
		return ErrBindingChanged
	}
	var cfg store.TelegramConfig
	if err := db.First(&cfg, 1).Error; err != nil || cfg.ChatID == 0 {
		return ErrBindingChanged
	}
	if cfg.ChatID != expected.ChatID || cfg.BoundAt.UTC().UnixNano() != expected.BoundAtNano {
		return ErrBindingChanged
	}
	if allowed, reason := a.checkPermission(callerUserID, callerChatID, actionKind); !allowed {
		if reason == "" {
			return ErrBindingChanged
		}
		return fmt.Errorf("%w: %s", ErrBindingChanged, reason)
	}
	return nil
}

func (a *Agent) checkPermission(userID string, chatID int64, actionKind string) (bool, string) {
	if a.permCheck != nil {
		return a.permCheck(userID, chatID, actionKind)
	}
	return true, ""
}

func permissionDeniedText(reason string) string {
	if strings.TrimSpace(reason) == "" {
		return "permission denied for this action on telegram channel"
	}
	return "permission denied: " + reason
}

func (a *Agent) resolveProposalGeneration(ctx context.Context, taskID, userID string) (int64, error) {
	var generation int64
	if b, ok := nofxiagent.ProposalTaskBindingFromContext(ctx); ok && strings.TrimSpace(b.TaskID) != "" {
		generation = b.SessionGeneration
	} else if strings.TrimSpace(taskID) != "" {
		task, terr := a.st.AgentTask().GetTaskForUser(ctx, userID, ChannelTelegram, strings.TrimSpace(taskID))
		if terr != nil {
			return 0, fmt.Errorf("bind telegram proposal task %s: %w", taskID, terr)
		}
		generation = task.SessionGeneration
	} else {
		current, cerr := a.st.AgentTask().CurrentGeneration(ctx, userID, ChannelTelegram)
		if cerr != nil {
			return 0, cerr
		}
		generation = current
	}
	return generation, nil
}

func (a *Agent) persistProposal(ctx context.Context, taskID string, binding BindingSnapshot, in proposalDraftInput) (nofxiagent.ActionProposal, error) {
	payloadRaw, err := json.Marshal(in.Payload)
	if err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	envRaw, err := json.Marshal(proposalEnvelope{Binding: binding, Payload: payloadRaw, BotSelfID: a.botSelfID})
	if err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	generation, err := a.resolveProposalGeneration(ctx, taskID, binding.UserID)
	if err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	now := a.proposalNow()
	expiresAt := in.ExpiresAt
	if expiresAt.IsZero() {
		expiresAt = now.Add(proposalTTL)
	}
	if in.Diff == nil {
		in.Diff = []nofxiagent.ProposalDiffItem{}
	}
	if in.AffectedTraders == nil {
		in.AffectedTraders = []nofxiagent.ProposalAffectedTrader{}
	}
	if in.Warnings == nil {
		in.Warnings = []nofxiagent.ProposalWarning{}
	}
	if in.Risk == "" {
		in.Risk = "medium"
	}
	targetName := strings.TrimSpace(in.TargetName)
	if targetName == "" {
		if m, ok := in.Payload.(map[string]any); ok {
			if s, _ := m["name"].(string); strings.TrimSpace(s) != "" {
				targetName = strings.TrimSpace(s)
			} else if s, _ := m["symbol"].(string); strings.TrimSpace(s) != "" {
				targetName = strings.TrimSpace(s)
			}
		}
	}
	row := &store.ActionProposal{
		UserID:            binding.UserID,
		Channel:           ChannelTelegram,
		SessionGeneration: generation,
		TaskID:            taskID,
		ObjectType:        in.ObjectType,
		ObjectID:          in.ObjectID,
		ObjectVersion:     in.ObjectVersion,
		ActionKind:        in.ActionKind,
		ToolName:          in.ToolName,
		ArgsJSON:          string(envRaw),
		TargetName:        targetName,
		Diff:              mustMarshalString(in.Diff, "[]"),
		AffectedSet:       mustMarshalString(in.AffectedTraders, "[]"),
		Warnings:          mustMarshalString(in.Warnings, "[]"),
		Options:           mustMarshalString(in.Options, "[]"),
		ParameterDigest:   store.ProposalParameterDigest(string(payloadRaw)),
		Risk:              in.Risk,
		ExpiresAt:         expiresAt.UnixMilli(),
		CreatedAt:         now.UnixMilli(),
		UpdatedAt:         now.UnixMilli(),
	}
	if err := a.st.ActionProposal().Create(ctx, row); err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	return nofxiagent.ProjectProposalWire(a.st, row, binding.UserID)
}

func tgModelLabel(st *store.Store, userID, modelID string) string {
	if st == nil || strings.TrimSpace(modelID) == "" {
		return ""
	}
	if m, err := st.AIModel().GetOwned(userID, strings.TrimSpace(modelID)); err == nil && m != nil {
		name := strings.TrimSpace(m.Name)
		custom := strings.TrimSpace(m.CustomModelName)
		if name != "" && custom != "" && !strings.EqualFold(name, custom) {
			return name + " · " + custom
		}
		if name != "" {
			return name
		}
		return custom
	}
	return ""
}

func tgExchangeLabel(st *store.Store, userID, exchangeID string) string {
	if st == nil || strings.TrimSpace(exchangeID) == "" {
		return ""
	}
	if ex, err := st.Exchange().GetByID(userID, strings.TrimSpace(exchangeID)); err == nil && ex != nil {
		return nofxiagent.ManualAccountBusinessLabel(ex)
	}
	return ""
}

func tgStrategyLabel(st *store.Store, userID, strategyID string) string {
	if st == nil || strings.TrimSpace(strategyID) == "" {
		return ""
	}
	if s, err := st.Strategy().Get(userID, strings.TrimSpace(strategyID)); err == nil && s != nil {
		return strings.TrimSpace(s.Name)
	}
	return ""
}

func (a *Agent) draftStrategyAction(ctx context.Context, taskID, lang, argsJSON string) (string, *nofxiagent.ActionProposal) {
	if a.st == nil {
		return marshalJSONError("store unavailable"), nil
	}
	var args StrategyDraftArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalJSONError("invalid strategy arguments: " + err.Error()), nil
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "create_and_start" || args.StartAfterCreate || args.AutoStart || args.AndStart {
		return marshalJSONError(ErrChainedActionForbidden.Error()), nil
	}
	if containsLegacyMarketContext(args.Config) {
		return marshalJSONError("legacy ai_config.market_context is rejected; use schema_version 2 market_reference"), nil
	}

	binding, err := a.captureBinding()
	if err != nil {
		return marshalJSONError(err.Error()), nil
	}

	switch action {
	case "create", "duplicate":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionStrategyCreate); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftStrategyCreate(ctx, taskID, binding, lang, action, args)
	case "update":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionStrategyUpdate); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftStrategyUpdate(ctx, taskID, binding, lang, args)
	case "delete":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionStrategyDelete); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftStrategyDelete(ctx, taskID, binding, lang, args)
	default:
		return marshalJSONError("unsupported strategy action: " + action), nil
	}
}

func (a *Agent) draftStrategyCreate(ctx context.Context, taskID string, binding BindingSnapshot, lang, action string, args StrategyDraftArgs) (string, *nofxiagent.ActionProposal) {
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return marshalJSONError("strategy name is required"), nil
	}
	if err := ensureUniqueStrategyName(a.st, binding.UserID, name, ""); err != nil {
		return marshalJSONError(err.Error()), nil
	}
	baseCfg := store.GetDefaultStrategyConfig(normLang(lang))
	desc := strings.TrimSpace(args.Description)
	if action == "duplicate" {
		src, err := a.st.Strategy().Get(binding.UserID, strings.TrimSpace(args.StrategyID))
		if err != nil || src == nil || src.UserID != binding.UserID {
			return marshalJSONError("source strategy not found"), nil
		}
		var srcCfg store.StrategyConfig
		if err := json.Unmarshal([]byte(src.Config), &srcCfg); err != nil {
			return marshalJSONError("failed to decode source strategy config"), nil
		}
		baseCfg = srcCfg
		if desc == "" {
			desc = src.Description
		}
	}
	merged := baseCfg
	clampItems := []nofxiagent.ProposalWarning{}
	if len(args.Config) > 0 {
		m, err := store.MergeStrategyConfig(baseCfg, args.Config)
		if err != nil {
			return marshalJSONError("invalid strategy config: " + err.Error()), nil
		}
		before := m
		m.ClampLimits()
		rawWarnings := store.StrategyClampWarnings(before, m, normLang(lang))
		if len(rawWarnings) > 0 && !args.AllowClamped {
			return marshalJSONError("strategy parameters exceed risk limits: " + strings.Join(rawWarnings, "; ")), nil
		}
		merged = m
		clampItems = nofxiagent.BuildStrategyClampWarnings(before, m)
	}
	rawCfg, err := json.Marshal(merged)
	if err != nil {
		return marshalJSONError("failed to encode strategy config"), nil
	}
	stratID := fmt.Sprintf("strategy_%d", a.proposalNow().UnixNano())
	diff := []nofxiagent.ProposalDiffItem{
		{Field: "name", Before: "", After: name},
		{Field: "strategy_type", Before: "", After: merged.StrategyType},
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "strategy", ObjectID: stratID, ObjectVersion: 0,
		ActionKind: nofxiagent.ProposalActionStrategyCreate, ToolName: "draft_strategy_action",
		TargetName: name, Diff: diff, Warnings: clampItems,
		Options: defaultOptions(lang, "primary"), Risk: "low",
		Payload: strategyWritePayload{StrategyID: stratID, Name: name, Description: desc, ConfigJSON: string(rawCfg)},
	})
	if err != nil {
		return marshalJSONError("failed to persist strategy proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftStrategyUpdate(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args StrategyDraftArgs) (string, *nofxiagent.ActionProposal) {
	sid := strings.TrimSpace(args.StrategyID)
	existing, err := a.st.Strategy().Get(binding.UserID, sid)
	if err != nil || existing == nil || existing.UserID != binding.UserID {
		return marshalJSONError("strategy not found"), nil
	}
	if existing.IsDefault {
		return marshalJSONError("cannot modify system default strategy"), nil
	}
	name := existing.Name
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" {
		name = trimmed
	}
	if !strings.EqualFold(name, existing.Name) {
		if err := ensureUniqueStrategyName(a.st, binding.UserID, name, existing.ID); err != nil {
			return marshalJSONError(err.Error()), nil
		}
	}
	desc := existing.Description
	if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
		desc = trimmed
	}
	cfgJSON := existing.Config
	warnings := []nofxiagent.ProposalWarning{}
	diff := []nofxiagent.ProposalDiffItem{}
	if name != existing.Name {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "name", Before: existing.Name, After: name})
	}
	if desc != existing.Description {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "description", Before: existing.Description, After: desc})
	}
	if len(args.Config) > 0 {
		var curCfg store.StrategyConfig
		if strings.TrimSpace(existing.Config) != "" {
			if err := json.Unmarshal([]byte(existing.Config), &curCfg); err != nil {
				return marshalJSONError("existing strategy config is unreadable"), nil
			}
		}
		merged, err := store.MergeStrategyConfig(curCfg, args.Config)
		if err != nil {
			return marshalJSONError("invalid strategy config: " + err.Error()), nil
		}
		before := merged
		merged.ClampLimits()
		rawWarnings := store.StrategyClampWarnings(before, merged, normLang(lang))
		if len(rawWarnings) > 0 && !args.AllowClamped {
			return marshalJSONError("strategy parameters exceed risk limits: " + strings.Join(rawWarnings, "; ")), nil
		}
		warnings = append(warnings, nofxiagent.BuildStrategyClampWarnings(before, merged)...)
		raw, err := json.Marshal(merged)
		if err != nil {
			return marshalJSONError("failed to encode merged strategy config"), nil
		}
		cfgJSON = string(raw)
		if cfgJSON != existing.Config {
			diff = append(diff, nofxiagent.ProposalDiffItem{Field: "config", Before: fmt.Sprintf("v%d", existing.Version), After: "modified"})
		}
	}

	affected, err := listAffectedTraders(a.st, binding.UserID, existing.ID)
	if err != nil {
		return marshalJSONError("failed to inspect bound traders"), nil
	}
	options := defaultOptions(lang, "primary")
	if len(affected) >= 2 {
		warnings = append(warnings, nofxiagent.ProposalWarning{Code: "strategy_shared_scope", Params: map[string]any{"count": len(affected)}})
		options = []nofxiagent.ProposalOption{
			{Key: nofxiagent.ProposalOptionApplyShared, Style: "danger"},
			{Key: nofxiagent.ProposalOptionForkForTrader, Style: "primary"},
			{Key: nofxiagent.ProposalOptionCancel, Style: "secondary"},
		}
	} else if len(affected) == 1 && affected[0].IsRunning {
		warnings = append(warnings, nofxiagent.ProposalWarning{Code: "strategy_running_version_hold", Params: map[string]any{"trader_name": affected[0].TraderName}})
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "strategy", ObjectID: existing.ID, ObjectVersion: existing.Version,
		ActionKind: nofxiagent.ProposalActionStrategyUpdate, ToolName: "draft_strategy_action",
		TargetName: existing.Name, Diff: diff, AffectedTraders: affected, Warnings: warnings,
		Options: options, Risk: "medium",
		Payload: strategyWritePayload{StrategyID: existing.ID, Name: name, Description: desc, ConfigJSON: cfgJSON},
	})
	if err != nil {
		return marshalJSONError("failed to persist strategy update proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftStrategyDelete(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args StrategyDraftArgs) (string, *nofxiagent.ActionProposal) {
	sid := strings.TrimSpace(args.StrategyID)
	existing, err := a.st.Strategy().Get(binding.UserID, sid)
	if err != nil || existing == nil || existing.UserID != binding.UserID {
		return marshalJSONError("strategy not found"), nil
	}
	if existing.IsDefault {
		return marshalJSONError("cannot delete system default strategy"), nil
	}
	affected, err := listAffectedTraders(a.st, binding.UserID, sid)
	if err != nil {
		return marshalJSONError("failed to inspect bound traders"), nil
	}
	if len(affected) > 0 {
		return marshalJSONError(fmt.Sprintf("cannot delete strategy bound to %d trader(s)", len(affected))), nil
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "strategy", ObjectID: existing.ID, ObjectVersion: existing.Version,
		ActionKind: nofxiagent.ProposalActionStrategyDelete, ToolName: "draft_strategy_action",
		TargetName:      existing.Name,
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "strategy", Before: existing.Name, After: "deleted"}},
		AffectedTraders: affected,
		Warnings:        []nofxiagent.ProposalWarning{{Code: "irreversible_delete", Params: map[string]any{"kind": "strategy"}}},
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		Payload: strategyWritePayload{StrategyID: existing.ID, Name: existing.Name},
	})
	if err != nil {
		return marshalJSONError("failed to persist strategy delete proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftTraderAction(ctx context.Context, taskID, lang, argsJSON string) (string, *nofxiagent.ActionProposal) {
	if a.st == nil {
		return marshalJSONError("store unavailable"), nil
	}
	var args TraderDraftArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalJSONError("invalid trader arguments: " + err.Error()), nil
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "create_and_start" || args.StartAfterCreate || args.AutoStart || args.AndStart {
		return marshalJSONError(ErrChainedActionForbidden.Error()), nil
	}

	binding, err := a.captureBinding()
	if err != nil {
		return marshalJSONError(err.Error()), nil
	}

	switch action {
	case "create":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTraderCreate); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftTraderCreate(ctx, taskID, binding, lang, args)
	case "update":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTraderUpdate); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftTraderUpdate(ctx, taskID, binding, lang, args)
	case "start":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTraderStart); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftTraderStart(ctx, taskID, binding, lang, args)
	case "stop":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTraderStop); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftTraderStop(ctx, taskID, binding, lang, args)
	case "delete":
		if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTraderDelete); !allowed {
			return marshalJSONError(permissionDeniedText(reason)), nil
		}
		return a.draftTraderDelete(ctx, taskID, binding, lang, args)
	default:
		return marshalJSONError("unsupported trader action: " + action), nil
	}
}

func (a *Agent) draftTraderCreate(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args TraderDraftArgs) (string, *nofxiagent.ActionProposal) {
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return marshalJSONError("trader name is required"), nil
	}
	if err := ensureUniqueTraderName(a.st, binding.UserID, name, ""); err != nil {
		return marshalJSONError(err.Error()), nil
	}
	if err := validateTraderRefs(a.st, binding.UserID, args.AIModelID, args.ExchangeID, args.StrategyID); err != nil {
		return marshalJSONError(err.Error()), nil
	}
	scan := 5
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		scan = *args.ScanIntervalMinutes
	}
	if scan < 3 {
		scan = 3
	}
	if scan > 60 {
		scan = 60
	}
	cross := true
	if args.IsCrossMargin != nil {
		cross = *args.IsCrossMargin
	}
	exShort := strings.TrimSpace(args.ExchangeID)
	if len(exShort) > 8 {
		exShort = exShort[:8]
	}
	tid := fmt.Sprintf("%s_%s_%s", exShort, strings.TrimSpace(args.AIModelID), uuid.NewString())
	payload := traderCreatePayload{
		TraderID: tid, Name: name, AIModelID: strings.TrimSpace(args.AIModelID),
		ExchangeID: strings.TrimSpace(args.ExchangeID), StrategyID: strings.TrimSpace(args.StrategyID),
		ScanIntervalMinutes: scan, IsCrossMargin: cross,
	}
	if ex, err := a.st.Exchange().GetByID(binding.UserID, payload.ExchangeID); err == nil && ex != nil && a.equityFn != nil {
		if eq, _, _, eqErr := a.equityFn(ctx, binding.UserID, ex, ""); eqErr == nil && eq > 0 {
			payload.InitialBalance = eq
		}
	}
	diff := []nofxiagent.ProposalDiffItem{
		{Field: "name", Before: "", After: name},
		{Field: "ai_model_id", Before: "", After: tgModelLabel(a.st, binding.UserID, payload.AIModelID)},
		{Field: "exchange_id", Before: "", After: tgExchangeLabel(a.st, binding.UserID, payload.ExchangeID)},
		{Field: "strategy_id", Before: "", After: tgStrategyLabel(a.st, binding.UserID, payload.StrategyID)},
		{Field: "desired_state", Before: "", After: "stopped"},
	}
	if payload.InitialBalance > 0 {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "initial_balance", Before: "", After: fmt.Sprintf("%.2f", payload.InitialBalance), Unit: "USDT"})
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: tid, ObjectVersion: 0,
		ActionKind: nofxiagent.ProposalActionTraderCreate, ToolName: "draft_trader_action",
		TargetName: name, Diff: diff,
		Warnings: []nofxiagent.ProposalWarning{{Code: "create_does_not_start", Params: map[string]any{}}},
		Options:  defaultOptions(lang, "primary"), Risk: "medium",
		Payload: payload,
	})
	if err != nil {
		return marshalJSONError("failed to persist trader create proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftTraderUpdate(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args TraderDraftArgs) (string, *nofxiagent.ActionProposal) {
	existing, err := a.st.Trader().GetByID(strings.TrimSpace(args.TraderID))
	if err != nil || existing == nil || existing.UserID != binding.UserID {
		return marshalJSONError("trader not found"), nil
	}
	modelID, exID, stratID := existing.AIModelID, existing.ExchangeID, existing.StrategyID
	if v := strings.TrimSpace(args.AIModelID); v != "" {
		modelID = v
	}
	if v := strings.TrimSpace(args.ExchangeID); v != "" {
		exID = v
	}
	if v := strings.TrimSpace(args.StrategyID); v != "" {
		stratID = v
	}
	if err := validateTraderRefs(a.st, binding.UserID, modelID, exID, stratID); err != nil {
		return marshalJSONError(err.Error()), nil
	}
	if exID != existing.ExchangeID {
		accountKey := ""
		if ex, exErr := a.st.Exchange().GetByID(binding.UserID, existing.ExchangeID); exErr == nil && ex != nil {
			accountKey = ex.AccountKey
		}
		report, repErr := a.st.Trader().Responsibilities(existing.ID, pendingStopMarks(accountKey, binding.UserID, existing.ID))
		if repErr != nil {
			return marshalJSONError("failed to inspect trader responsibilities"), nil
		}
		report.ActiveRun = existing.ActiveDesire()
		if report.Blocking() {
			return marshalJSONError("REBIND_REQUIRES_STOP: trader still holds responsibilities: " + strings.Join(report.Reasons(), ", ")), nil
		}
	}
	scan := existing.ScanIntervalMinutes
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		scan = *args.ScanIntervalMinutes
		if scan < 3 {
			scan = 3
		}
		if scan > 60 {
			scan = 60
		}
	}
	cross := existing.IsCrossMargin
	if args.IsCrossMargin != nil {
		cross = *args.IsCrossMargin
	}
	diff := []nofxiagent.ProposalDiffItem{}
	if modelID != existing.AIModelID {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "ai_model_id", Before: tgModelLabel(a.st, binding.UserID, existing.AIModelID), After: tgModelLabel(a.st, binding.UserID, modelID)})
	}
	if exID != existing.ExchangeID {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "exchange_id", Before: tgExchangeLabel(a.st, binding.UserID, existing.ExchangeID), After: tgExchangeLabel(a.st, binding.UserID, exID)})
	}
	if stratID != existing.StrategyID {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "strategy_id", Before: tgStrategyLabel(a.st, binding.UserID, existing.StrategyID), After: tgStrategyLabel(a.st, binding.UserID, stratID)})
	}
	if scan != existing.ScanIntervalMinutes {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "scan_interval_minutes", Before: fmt.Sprintf("%d", existing.ScanIntervalMinutes), After: fmt.Sprintf("%d", scan), Unit: "min"})
	}
	if cross != existing.IsCrossMargin {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "is_cross_margin", Before: fmt.Sprintf("%v", existing.IsCrossMargin), After: fmt.Sprintf("%v", cross)})
	}
	warnings := []nofxiagent.ProposalWarning{}
	if exID != existing.ExchangeID {
		warnings = append(warnings, nofxiagent.ProposalWarning{Code: "initial_balance_reset", Params: map[string]any{}})
	}
	if existing.ActiveDesire() {
		warnings = append(warnings, nofxiagent.ProposalWarning{Code: "trader_running_reload", Params: map[string]any{"trader_name": existing.Name}})
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderVersion(existing),
		ActionKind: nofxiagent.ProposalActionTraderUpdate, ToolName: "draft_trader_action",
		TargetName:      existing.Name,
		Diff:            diff,
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: existing.ActiveDesire(), DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Warnings:        warnings,
		Options:         defaultOptions(lang, "primary"), Risk: "medium",
		Payload: traderUpdatePayload{TraderID: existing.ID, AIModelID: modelID, ExchangeID: exID, StrategyID: stratID, ScanIntervalMinutes: scan, IsCrossMargin: cross},
	})
	if err != nil {
		return marshalJSONError("failed to persist trader update proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftTraderStart(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args TraderDraftArgs) (string, *nofxiagent.ActionProposal) {
	full, err := a.st.Trader().GetFullConfig(binding.UserID, strings.TrimSpace(args.TraderID))
	if err != nil || full == nil || full.Trader == nil {
		return marshalJSONError("trader not found"), nil
	}
	if full.AIModel == nil || !full.AIModel.Enabled {
		return marshalJSONError("trader start blocked: bound AI model is disabled"), nil
	}
	if full.Exchange == nil || !full.Exchange.Enabled {
		return marshalJSONError("trader start blocked: bound exchange account is disabled"), nil
	}
	if full.Trader.ActiveDesire() {
		return marshalJSONError("trader is already running"), nil
	}
	stratVer := int64(0)
	if full.Strategy != nil {
		stratVer = full.Strategy.Version
	}
	gen, genErr := a.resolveProposalGeneration(ctx, taskID, binding.UserID)
	if genErr != nil {
		return marshalJSONError(genErr.Error()), nil
	}
	warnings := []nofxiagent.ProposalWarning{}
	holderID := nofxiagent.BuildPersistedLiveOccupantHolder(a.st, full.Exchange.AccountKey)
	warnings = append(warnings, nofxiagent.BuildStartOccupancyWarnings(a.st, holderID, binding.UserID)...)
	warnings = append(warnings, nofxiagent.BuildStartCardMutexWarnings(ctx, a.st, binding.UserID, ChannelTelegram, gen, full.Trader, full.Exchange)...)
	diff := []nofxiagent.ProposalDiffItem{{Field: "is_running", Before: "stopped", After: "running"}}
	if stratVer > 0 {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "strategy_version", Before: "", After: fmt.Sprintf("%d", stratVer)})
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: full.Trader.ID, ObjectVersion: traderVersion(full.Trader),
		ActionKind: nofxiagent.ProposalActionTraderStart, ToolName: "draft_trader_action",
		TargetName:      full.Trader.Name,
		Diff:            diff,
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: full.Trader.ID, TraderName: full.Trader.Name, IsRunning: false, DesiredState: full.Trader.DesiredState, RuntimeStatus: full.Trader.RuntimeStatus}},
		Warnings:        warnings,
		Options:         defaultOptions(lang, "primary"), Risk: "high",
		Payload: map[string]any{"trader_id": full.Trader.ID, "strategy_version": stratVer},
	})
	if err != nil {
		return marshalJSONError("failed to persist trader start proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftTraderStop(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args TraderDraftArgs) (string, *nofxiagent.ActionProposal) {
	tid := strings.TrimSpace(args.TraderID)
	existing, err := a.st.Trader().GetByID(tid)
	if err != nil || existing == nil || existing.UserID != binding.UserID {
		return marshalJSONError("trader not found"), nil
	}
	preview := BuildStopPreview(ctx, a.st, a.execClient, binding.UserID, tid, lang)
	warnings := StopProposalWarningItems(preview)
	opID := preview.OperationID
	if opID == "" {
		opID = fmt.Sprintf("tg_stop_%d", a.proposalNow().UnixNano())
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderVersion(existing),
		ActionKind: nofxiagent.ProposalActionTraderStop, ToolName: "draft_trader_action",
		TargetName:      existing.Name,
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "is_running", Before: "running", After: "stopped"}},
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: existing.ActiveDesire(), DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Warnings:        warnings,
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		Payload: traderStopPayload{TraderID: existing.ID, RunID: preview.RunID, OperationID: opID, IsGrid: preview.IsGrid},
	})
	if err != nil {
		return marshalJSONError("failed to persist trader stop proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

func (a *Agent) draftTraderDelete(ctx context.Context, taskID string, binding BindingSnapshot, lang string, args TraderDraftArgs) (string, *nofxiagent.ActionProposal) {
	existing, err := a.st.Trader().GetByID(strings.TrimSpace(args.TraderID))
	if err != nil || existing == nil || existing.UserID != binding.UserID {
		return marshalJSONError("trader not found"), nil
	}
	if existing.ActiveDesire() {
		return marshalJSONError("trader is running; stop it before deleting"), nil
	}
	accountKey := ""
	if ex, exErr := a.st.Exchange().GetByID(binding.UserID, existing.ExchangeID); exErr == nil && ex != nil {
		accountKey = ex.AccountKey
	}
	marks := pendingStopMarks(accountKey, binding.UserID, existing.ID)
	report, err := a.st.Trader().Responsibilities(existing.ID, marks)
	if err != nil {
		return marshalJSONError("failed to inspect trader responsibilities"), nil
	}
	if report.Blocking() {
		return marshalJSONError("trader still holds pending responsibilities: " + strings.Join(report.Reasons(), ", ")), nil
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderVersion(existing),
		ActionKind: nofxiagent.ProposalActionTraderDelete, ToolName: "draft_trader_action",
		TargetName:      existing.Name,
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "trader", Before: existing.Name, After: "deleted"}},
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: false, DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Warnings:        []nofxiagent.ProposalWarning{{Code: "irreversible_delete", Params: map[string]any{"kind": "trader"}}},
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		Payload: map[string]any{"trader_id": existing.ID},
	})
	if err != nil {
		return marshalJSONError("failed to persist trader delete proposal: " + err.Error()), nil
	}
	return marshalPendingCardResult(card, lang), &card
}

// ConfirmProposal enforces channel isolation, live Telegram binding/permission
// verification, atomic store arbitration, and zero-LLM deterministic execution.
func (a *Agent) ConfirmProposal(ctx context.Context, callerUserID string, callerChatID int64, proposalID, option, targetTraderID, lang string, auth TelegramCardAuth) (*ConfirmOutcome, error) {
	if a.st == nil {
		return nil, errors.New("store unavailable")
	}
	row, err := a.st.ActionProposal().GetForUser(ctx, callerUserID, proposalID)
	if err != nil {
		return nil, err
	}
	if row.Channel != ChannelTelegram {
		return nil, ErrCrossChannelProposal
	}
	var env proposalEnvelope
	if err := json.Unmarshal([]byte(row.ArgsJSON), &env); err != nil {
		return nil, ErrBindingChanged
	}
	// Outer pre-lock envelope + binding check runs BEFORE status switch so replay on
	// terminal rows still requires original card envelope and current binding.
	if err := a.verifyTelegramCardEnvelopeDB(a.st.GormDB(), callerUserID, callerChatID, row, env, auth); err != nil {
		return nil, err
	}
	effOption, err := ordinaryReplyConfirmOption(row.Options, option, auth.OrdinaryReply)
	if err != nil {
		return nil, err
	}
	option = effOption
	effLang := normLang(lang)
	if row.Status == store.ProposalStatusExecuting && row.ActionKind == nofxiagent.ProposalActionTradeExecute {
		row, _ = nofxiagent.ReconcileTradeProposalRowForRead(ctx, a.st, a.proposalNow(), row)
	}

	switch row.Status {
	case store.ProposalStatusConfirmed:
		return a.alreadyExternalOutcome(ctx, row, callerUserID, option, effLang), nil
	case store.ProposalStatusFailed:
		return a.alreadyExternalOutcome(ctx, row, callerUserID, option, effLang), nil
	case store.ProposalStatusExpired:
		return nil, store.ErrProposalExpired
	case store.ProposalStatusPending:
	case store.ProposalStatusSuperseded:
	default:
		return nil, store.ErrProposalAlreadyResolved
	}

	if isExternalProposalAction(row.ActionKind) {
		return a.confirmExternalProposal(ctx, callerUserID, callerChatID, row, env, option, effLang, auth)
	}

	resolvedOption := option
	if row.Status == store.ProposalStatusPending {
		resolvedOpt, err := store.ResolveProposalOption(row.Options, option)
		if err != nil {
			return nil, err
		}
		resolvedOption = resolvedOpt
		if err := a.precheckObjectState(ctx, row, env, resolvedOption, targetTraderID); err != nil {
			return nil, err
		}
	}

	validate := func(tx *gorm.DB, p *store.ActionProposal) error {
		if p.Channel != ChannelTelegram {
			return ErrCrossChannelProposal
		}
		var txEnv proposalEnvelope
		if err := json.Unmarshal([]byte(p.ArgsJSON), &txEnv); err != nil {
			return ErrBindingChanged
		}
		if err := a.verifyTelegramCardEnvelopeDB(tx, callerUserID, callerChatID, p, txEnv, auth); err != nil {
			return err
		}
		if _, err := ordinaryReplyConfirmOption(p.Options, option, auth.OrdinaryReply); err != nil {
			return err
		}
		return validateProposalTx(tx, p, txEnv.Payload, resolvedOption, targetTraderID)
	}
	exec := func(tx *gorm.DB, p *store.ActionProposal, opt string) (store.ProposalResult, error) {
		return executeConfigProposalTx(tx, p, env.Payload, opt, targetTraderID, a.proposalNow())
	}

	committed, already, err := a.st.ActionProposal().Confirm(ctx, callerUserID, row.ID, resolvedOption, a.proposalNow(), validate, exec)
	if err != nil {
		return nil, err
	}
	if committed.Status == store.ProposalStatusFailed {
		return a.alreadyExternalOutcome(ctx, committed, callerUserID, resolvedOption, effLang), nil
	}
	res, projErr := nofxiagent.ProjectChannelExecutionResult(a.st, committed, callerUserID, resolvedOption, effLang, already, a.proposalNow())
	if projErr != nil {
		return nil, projErr
	}
	msg := formatConfirmSuccess(row.ActionKind, effLang, false)
	if already {
		msg = labelOr("该操作已处理，返回原结果。", "Already processed; returning the original result.", effLang)
	}
	return &ConfirmOutcome{Result: res, DisplayText: msg}, nil
}

func isExternalProposalAction(kind string) bool {
	switch kind {
	case nofxiagent.ProposalActionTraderStart, nofxiagent.ProposalActionTraderStop, nofxiagent.ProposalActionTradeExecute:
		return true
	default:
		return false
	}
}

func (a *Agent) alreadyExternalOutcome(_ context.Context, row *store.ActionProposal, viewerUserID, option, effLang string) *ConfirmOutcome {
	res, err := nofxiagent.ProjectChannelExecutionResult(a.st, row, viewerUserID, option, effLang, true, a.proposalNow())
	if err != nil {
		res = &nofxiagent.ProposalExecutionResult{
			ProposalID: row.ID, Status: nofxiagent.ProposalStatus(row.Status), ActionKind: row.ActionKind,
			Option: option, Code: "PROPOSAL_EXECUTION_FAILED", Params: map[string]any{}, AlreadyProcessed: true,
		}
	}
	var msg string
	if res.Status == nofxiagent.ProposalStatusFailed {
		if card, cErr := nofxiagent.ProjectProposalWire(a.st, row, viewerUserID); cErr == nil {
			msg = nofxiagent.RenderCardReasonText(card, effLang)
		}
		if msg == "" {
			msg = nofxiagent.RenderProposalCodeText("PROPOSAL_EXECUTION_FAILED", nil, effLang)
		}
		if res.Result == nil {
			res.Result = map[string]any{}
		}
		res.Result["error"] = msg
		if res.Code == "" {
			res.Code = "PROPOSAL_EXECUTION_FAILED"
		}
	} else if row.ActionKind == nofxiagent.ProposalActionTradeExecute {
		msg = nofxiagent.FormatProposalResultText(*res, effLang)
	} else {
		msg = labelOr("该操作已处理，返回原结果。", "Already processed; returning the original result.", effLang)
	}
	return &ConfirmOutcome{Result: res, DisplayText: msg}
}

func truncateRunesSimple(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func (a *Agent) confirmExternalProposal(
	ctx context.Context,
	callerUserID string,
	callerChatID int64,
	row *store.ActionProposal,
	env proposalEnvelope,
	option string,
	effLang string,
	auth TelegramCardAuth,
) (*ConfirmOutcome, error) {
	var (
		stopResp   *stopOperationResponse
		isGridStop bool
		stopTID    string
		tradeSpec  ManualTradeSpec
	)
	// For trade.execute, preflight first without holding a DB tx across the live equity HTTP call,
	// then re-check both the 100% cap and the 25% confirm_large tier before claiming in TX1.
	if row.ActionKind == nofxiagent.ProposalActionTradeExecute {
		if err := json.Unmarshal(env.Payload, &tradeSpec); err != nil {
			return nil, err
		}
	}
	if row.ActionKind == nofxiagent.ProposalActionTradeExecute && row.Status == store.ProposalStatusPending {
		preflight, already, err := a.preflightExternalTrade(ctx, callerUserID, callerChatID, row.ID, option, auth)
		if err != nil {
			return nil, err
		}
		if already {
			return a.alreadyExternalOutcome(ctx, preflight, callerUserID, option, effLang), nil
		}
		resolvedOpt, err := store.ResolveProposalOption(preflight.Options, option)
		if err != nil {
			return nil, err
		}
		ex := mustGetExchange(a.st, callerUserID, tradeSpec.ExchangeID)
		if !strings.HasPrefix(tradeSpec.Action, "open_") {
			if err := a.verifyTelegramNonOpenTradeIdentity(tradeSpec, ex); err != nil {
				a.supersedeIfPending(ctx, callerUserID, row.ID)
				return nil, fmt.Errorf("%w: %v", store.ErrProposalStale, err)
			}
		}
		eq, _, _, eqErr := a.fetchManualEquity(ctx, ex, tradeSpec.Symbol)
		if eqErr != nil || eq <= 0 {
			return nil, errors.New("unable to re-verify live equity before trade execution")
		}
		if strings.HasPrefix(tradeSpec.Action, "open_") {
			if tradeSpec.EstimatedNotional > eq*tgTradeHardMaxOrderEquityRate {
				return nil, fmt.Errorf("equity dropped to %.2f USDT; order notional %.2f USDT exceeds safety cap", eq, tradeSpec.EstimatedNotional)
			}
			if resolvedOpt != nofxiagent.ProposalOptionConfirmLarge &&
				(tradeSpec.EstimatedNotional >= eq*tgTradeLargeOrderEquityRatio || tradeSpec.EstimatedNotional >= tgTradeLargeOrderNotionalUSDT) {
				a.supersedeIfPending(ctx, callerUserID, row.ID)
				return nil, fmt.Errorf("%w: equity dropped to %.2f USDT; order notional %.2f USDT now requires confirm_large", store.ErrProposalStale, eq, tradeSpec.EstimatedNotional)
			}
		}
	}

	// TX1: shared atomic pending -> executing claim in store/action_proposal.go.
	// For trade.execute, prepare the unique ExecutionIntent inside the SAME TX.
	releaseClaim := store.RegisterProposalClaim(row.ID)
	defer releaseClaim()
	claimOpts := []store.ProposalWriteOption{}
	if row.ActionKind == nofxiagent.ProposalActionTradeExecute {
		claimOpts = append(claimOpts, store.WithClaimInTxHook(func(tx *gorm.DB, p *store.ActionProposal) error {
			res, perr := nofxiagent.PrepareManualTradeProposalIntentTx(tx, p, tradeSpec)
			if perr != nil {
				return perr
			}
			raw, merr := json.Marshal(res)
			if merr != nil {
				return merr
			}
			p.Result = string(raw)
			return nil
		}))
	}
	claimed, resolvedOption, already, err := a.st.ActionProposal().ClaimExecuting(
		ctx, callerUserID, row.ID, option, a.proposalNow(),
		a.validateExternalClaimTx(callerUserID, callerChatID, auth, true), claimOpts...,
	)
	if err != nil {
		return nil, err
	}
	if already {
		return a.alreadyExternalOutcome(ctx, claimed, callerUserID, resolvedOption, effLang), nil
	}

	var (
		result         store.ProposalResult
		execErr        error
		errHTTPStat    int
		internalLogMsg string
		rawCause       error
	)
	switch claimed.ActionKind {
	case nofxiagent.ProposalActionTraderStart:
		var p struct {
			TraderID string `json:"trader_id"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		started, startErr := a.execClient.StartTrader(ctx, p.TraderID)
		if startErr != nil {
			code, httpStatus, wireParams, dbMeta := classifyTelegramStartFailure(a.st, callerUserID, p.TraderID, startErr)
			errHTTPStat = httpStatus
			rawCause = startErr
			payload := map[string]any{"code": code}
			safeDbParams := store.SanitizeSafeParamsMap(wireParams)
			delete(safeDbParams, "occupant_name")
			if len(safeDbParams) > 0 {
				payload["params"] = safeDbParams
			}
			for k, v := range dbMeta {
				payload[k] = v
			}
			result = store.ProposalResult{
				OperationID:   "op_start_" + p.TraderID,
				Stage:         "failed",
				Code:          code,
				RefreshScopes: []string{"workspace_summary", "traders", "status", "trader:" + p.TraderID},
				Payload:       payload,
			}
			safeMsg := nofxiagent.RenderProposalCodeText(code, wireParams, effLang)
			execErr = nofxiagent.NewProposalRuntimeError(code, httpStatus, wireParams, safeMsg, "", nil, startErr)
		} else {
			result = store.ProposalResult{
				OperationID:   "op_start_" + p.TraderID,
				Stage:         "running",
				RefreshScopes: []string{"workspace_summary", "traders", "status", "trader:" + p.TraderID},
				Payload:       started,
			}
		}
	case nofxiagent.ProposalActionTraderStop:
		var p traderStopPayload
		_ = json.Unmarshal(env.Payload, &p)
		stopTID = p.TraderID
		isGridStop = p.IsGrid
		opID := p.OperationID
		if opID == "" {
			opID = "op_" + strings.TrimPrefix(claimed.ID, "prop_")
		}
		resp, stopErr := a.execClient.StopTrader(ctx, p.TraderID, opID, p.RunID)
		if stopErr != nil && resp == nil {
			errHTTPStat = 500
			rawCause = stopErr
			result = store.ProposalResult{
				OperationID: opID, Stage: "failed", Code: "PROPOSAL_EXECUTION_FAILED",
				RefreshScopes: []string{"workspace_summary", "traders", "status", "positions", "trader:" + p.TraderID},
			}
			safeMsg := nofxiagent.RenderProposalCodeText("PROPOSAL_EXECUTION_FAILED", nil, effLang)
			execErr = nofxiagent.NewProposalRuntimeError("PROPOSAL_EXECUTION_FAILED", 500, nil, safeMsg, "", nil, stopErr)
		} else {
			stopResp = resp
			if stopResp.OperationID == "" {
				stopResp.OperationID = opID
			}
			result = store.ProposalResult{
				OperationID:   stopResp.OperationID,
				Stage:         stopResp.Status,
				RefreshScopes: []string{"workspace_summary", "traders", "status", "positions", "trader:" + p.TraderID},
				Payload: map[string]any{
					"operation_id":          stopResp.OperationID,
					"status":                stopResp.Status,
					"intent_written":        stopResp.IntentWritten,
					"authority_revoked":     stopResp.AuthorityRevoked,
					"cancel_items":          stopResp.CancelItems,
					"in_flight_cancel_risk": true,
				},
			}
		}
	case nofxiagent.ProposalActionTradeExecute:
		tradeRes, tradeErr := a.tradeExec.ExecuteManualTrade(ctx, callerUserID, claimed.ID, resolvedOption, tradeSpec)
		stage := ""
		if tradeRes != nil {
			if s, ok := tradeRes["stage"].(string); ok {
				stage = strings.ToLower(strings.TrimSpace(s))
			}
		}
		opID := "op_" + strings.TrimPrefix(claimed.ID, "prop_")
		if tradeErr != nil {
			rawCause = tradeErr
			if stage == "" {
				stage = store.IntentStageFailed
			}
			safeMsg := nofxiagent.RenderTradeStageText(effLang, stage, map[string]any{})
			execErr = nofxiagent.NewProposalRuntimeError("PROPOSAL_EXECUTION_FAILED", 500, nil, safeMsg, "", nil, tradeErr)
			errHTTPStat = 500
		}
		if stage == "" {
			stage = store.IntentStageSent
		}
		payload := map[string]any{}
		for k, v := range tradeRes {
			payload[k] = v
		}
		wireParams := map[string]any{}
		if sr, ok := payload["safe_reason"].(string); ok && sr != "" {
			wireParams["safe_reason"] = sr
		}
		switch stage {
		case store.IntentStageNotSent, store.IntentStageFailed, store.IntentStageCancelled, "rejected":
			if execErr == nil {
				reason, _ := tradeRes["error"].(string)
				internalLogMsg = fmt.Sprintf("manual trade %s", stage)
				if strings.TrimSpace(reason) != "" {
					internalLogMsg += ": " + strings.TrimSpace(reason)
				}
				rk := "trade_failed"
				if stage == store.IntentStageNotSent {
					rk = "not_sent"
					wireParams["reason_key"] = "not_sent"
				}
				payload["reason_key"] = rk
				safeMsg := nofxiagent.RenderTradeStageText(effLang, stage, wireParams)
				execErr = nofxiagent.NewProposalRuntimeError("PROPOSAL_EXECUTION_FAILED", 500, wireParams, safeMsg, internalLogMsg, nil, errors.New(internalLogMsg))
				errHTTPStat = 500
			}
		}
		result = store.ProposalResult{
			OperationID:   opID,
			Stage:         stage,
			Code:          resultCodeForTradeStage(stage),
			RefreshScopes: []string{"positions", "account", "orders", "workspace_summary"},
			Payload:       payload,
		}
	}

	// TX2: shared executing -> confirmed|failed transition in store/action_proposal.go.
	finCtx, finCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	finalRow, finalizeErr := a.st.ActionProposal().FinalizeExecuting(finCtx, callerUserID, claimed.ID, a.proposalNow(), result, execErr)
	finCancel()
	if finalizeErr != nil {
		return nil, finalizeErr
	}
	if execErr != nil {
		finalCard, cardErr := nofxiagent.ProjectProposalWire(a.st, finalRow, callerUserID)
		if cardErr != nil {
			return nil, cardErr
		}
		code := finalCard.Code
		if code == "" {
			code = "PROPOSAL_EXECUTION_FAILED"
		}
		params := finalCard.Params
		if params == nil {
			params = map[string]any{}
		}
		httpStatus := errHTTPStat
		if httpStatus <= 0 {
			httpStatus = 500
		}
		safeMsg := nofxiagent.RenderCardReasonText(finalCard, effLang)
		if strings.TrimSpace(safeMsg) == "" {
			safeMsg = nofxiagent.RenderProposalCodeText(code, params, effLang)
		}
		finalErr := nofxiagent.NewProposalRuntimeError(code, httpStatus, params, safeMsg, internalLogMsg, &finalCard, execErr)
		if rawCause != nil {
			return nil, &tgProposalCauseError{inner: finalErr, cause: rawCause}
		}
		return nil, finalErr
	}
	res, projErr := nofxiagent.ProjectChannelExecutionResult(a.st, finalRow, callerUserID, resolvedOption, effLang, false, a.proposalNow())
	if projErr != nil {
		return nil, projErr
	}
	msg := formatConfirmSuccess(finalRow.ActionKind, effLang, false)
	if stopResp != nil {
		extra := []string{}
		if stopResp.Warning != "" {
			extra = append(extra, stopResp.Warning)
		}
		msg = FormatStopOutcome(stopResp.OperationID, stopTID, stopResp.Status, stopResp.Reason, stopResp.CancelItems, effLang, extra)
	}
	if finalRow.ActionKind == nofxiagent.ProposalActionTradeExecute {
		msg = nofxiagent.FormatProposalResultText(*res, effLang)
	}
	return &ConfirmOutcome{
		Result:      res,
		StopOp:      stopResp,
		IsGridStop:  isGridStop,
		TraderID:    stopTID,
		DisplayText: msg,
	}, nil
}

// tgProposalCauseError keeps Go error-chain identity (errors.Is/As, including the
// typed runtime failure and original cause) while Error() exposes only clean text.
type tgProposalCauseError struct {
	inner error
	cause error
}

func (e *tgProposalCauseError) Error() string { return e.inner.Error() }

func (e *tgProposalCauseError) Unwrap() []error {
	if e.cause != nil {
		return []error{e.inner, e.cause}
	}
	return []error{e.inner}
}

func resultCodeForTradeStage(stage string) string {
	switch stage {
	case store.IntentStageNotSent, store.IntentStageFailed, store.IntentStageCancelled, "rejected":
		return "PROPOSAL_EXECUTION_FAILED"
	}
	return ""
}

// reconciledTelegramTradeStage joins live execution_intents on Telegram readback
// for executing or prepared/pending_verification snapshot stages.
func (a *Agent) reconciledTelegramTradeStage(row *store.ActionProposal, prev store.ProposalResult) string {
	if a == nil || a.st == nil || row == nil || row.ActionKind != nofxiagent.ProposalActionTradeExecute {
		return prev.Stage
	}
	if row.Status != store.ProposalStatusExecuting && prev.Stage != "prepared" && prev.Stage != "pending_verification" {
		return prev.Stage
	}
	_, stage := nofxiagent.ReconcileTradeProposalRowForRead(context.Background(), a.st, a.proposalNow(), row)
	if stage != "" {
		return stage
	}
	return prev.Stage
}

func classifyTelegramStartFailure(st *store.Store, uid, traderID string, startErr error) (string, int, map[string]any, map[string]any) {
	code := ""
	reasonKey := ""
	withPos := false
	occTraderID := ""
	occOwnerID, occName := "", ""
	raw := ""
	if startErr != nil {
		raw = startErr.Error()
	}
	if idx := strings.Index(raw, "{"); idx >= 0 {
		var body map[string]any
		if json.Unmarshal([]byte(raw[idx:]), &body) == nil {
			if s, ok := body["code"].(string); ok {
				code = strings.TrimSpace(s)
			}
			if s, ok := body["error_key"].(string); ok {
				switch s {
				case "trader.start.model_disabled":
					reasonKey = "model_disabled"
				case "trader.start.exchange_not_found", "trader.start.exchange_disabled":
					reasonKey = "exchange_disabled"
				case "trader.start.token_over_limit":
					reasonKey = "token_over_limit"
				}
			}
			if s, ok := body["occupant_trader_id"].(string); ok {
				occTraderID = strings.TrimSpace(s)
			}
			if p, ok := body["params"].(map[string]any); ok {
				if occTraderID == "" {
					if s, ok := p["occupant_trader_id"].(string); ok {
						occTraderID = strings.TrimSpace(s)
					}
				}
				if b, ok := p["with_positions"].(bool); ok {
					withPos = b
				}
			}
			if b, ok := body["with_positions"].(bool); ok {
				withPos = b
			}
		}
	}
	isKnown := func(c string) bool {
		switch c {
		case "ACCOUNT_BUSY", "HANDOVER_REQUIRED", "ACCOUNT_HANDOFF_REQUIRED", "ACCOUNT_IDENTITY_UNVERIFIED", "ACCOUNT_IDENTITY_UNSUPPORTED", "ACCOUNT_LOCK_UNAVAILABLE", "ACCOUNT_STATE_UNAVAILABLE":
			return true
		}
		return false
	}
	if !isKnown(code) {
		code = ""
		for _, cand := range []string{"ACCOUNT_BUSY", "ACCOUNT_HANDOFF_REQUIRED", "HANDOVER_REQUIRED", "ACCOUNT_IDENTITY_UNVERIFIED", "ACCOUNT_IDENTITY_UNSUPPORTED", "ACCOUNT_LOCK_UNAVAILABLE", "ACCOUNT_STATE_UNAVAILABLE"} {
			if strings.Contains(raw, cand) {
				code = cand
				break
			}
		}
	}
	accountKey := ""
	if st != nil && traderID != "" {
		if tr, err := st.Trader().GetByID(traderID); err == nil && tr != nil {
			if ex, err := st.Exchange().GetByID(uid, tr.ExchangeID); err == nil && ex != nil {
				accountKey = ex.AccountKey
			}
		}
	}
	if code == "HANDOVER_REQUIRED" && accountKey != "" {
		if holderID := nofxiagent.BuildPersistedLiveOccupantHolder(st, accountKey); holderID != "" {
			code = "ACCOUNT_BUSY"
			withPos = true
			occTraderID = holderID
		}
	}
	params := map[string]any{}
	meta := map[string]any{}
	switch code {
	case "ACCOUNT_BUSY":
		if occTraderID != "" && st != nil {
			if row, err := st.Trader().GetByID(occTraderID); err == nil && row != nil {
				occOwnerID = row.UserID
				if row.UserID == uid {
					occName = row.Name
				}
			}
		}
		if occOwnerID != "" {
			meta["occupant_owner_user_id"] = occOwnerID
		}
		if occTraderID != "" {
			meta["occupant_trader_id"] = occTraderID
		}
		if occName != "" {
			meta["occupant_name_at_failure"] = occName
			params["occupant_name"] = occName
		}
		if withPos {
			params["with_positions"] = true
			meta["with_positions"] = true
		}
		return code, 409, params, meta
	case "HANDOVER_REQUIRED":
		params["reason_key"] = "handover_required"
		return code, 409, params, meta
	case "ACCOUNT_HANDOFF_REQUIRED":
		params["reason_key"] = "account_handoff_required"
		return code, 409, params, meta
	case "ACCOUNT_IDENTITY_UNVERIFIED":
		params["reason_key"] = "identity_unverified"
		return code, 400, params, meta
	case "ACCOUNT_IDENTITY_UNSUPPORTED":
		params["reason_key"] = "identity_unsupported"
		return code, 400, params, meta
	case "ACCOUNT_LOCK_UNAVAILABLE":
		params["reason_key"] = "lock_unavailable"
		return code, 503, params, meta
	case "ACCOUNT_STATE_UNAVAILABLE":
		params["reason_key"] = "state_unavailable"
		return code, 503, params, meta
	default:
		if reasonKey == "" {
			reasonKey = "start_failed"
		}
		params["reason_key"] = reasonKey
		return "PROPOSAL_EXECUTION_FAILED", 500, params, meta
	}
}

func (a *Agent) preflightExternalTrade(ctx context.Context, callerUserID string, callerChatID int64, proposalID, option string, auth TelegramCardAuth) (*store.ActionProposal, bool, error) {
	p, err := a.st.ActionProposal().GetForUser(ctx, callerUserID, proposalID)
	if err != nil {
		return nil, false, err
	}
	if p.Channel != ChannelTelegram {
		return nil, false, ErrCrossChannelProposal
	}
	var env proposalEnvelope
	if err := json.Unmarshal([]byte(p.ArgsJSON), &env); err != nil {
		return nil, false, ErrBindingChanged
	}
	if err := a.verifyTelegramCardEnvelopeDB(a.st.GormDB(), callerUserID, callerChatID, p, env, auth); err != nil {
		return nil, false, err
	}
	if _, err := ordinaryReplyConfirmOption(p.Options, option, auth.OrdinaryReply); err != nil {
		return nil, false, err
	}
	switch p.Status {
	case store.ProposalStatusConfirmed:
		return p, true, nil
	case store.ProposalStatusFailed:
		return p, true, nil
	case store.ProposalStatusExpired:
		return nil, false, store.ErrProposalExpired
	case store.ProposalStatusPending:
	default:
		return nil, false, store.ErrProposalAlreadyResolved
	}
	now := a.proposalNow()
	if now.UnixMilli() >= p.ExpiresAt {
		if err := a.st.GormDB().WithContext(ctx).Model(&store.ActionProposal{}).
			Where("id = ? AND user_id = ? AND channel = ? AND status = ?",
				p.ID, strings.TrimSpace(callerUserID), ChannelTelegram, store.ProposalStatusPending).
			Updates(map[string]any{"status": store.ProposalStatusExpired, "updated_at": now.UnixMilli()}).Error; err != nil {
			return nil, false, err
		}
		return nil, false, store.ErrProposalExpired
	}
	if gen, genErr := a.st.AgentTask().CurrentGeneration(ctx, callerUserID, ChannelTelegram); genErr != nil {
		return nil, false, genErr
	} else if gen != p.SessionGeneration {
		a.supersedeIfPending(ctx, callerUserID, p.ID)
		return nil, false, store.ErrProposalStale
	}
	if _, err := store.ResolveProposalOption(p.Options, option); err != nil {
		return nil, false, err
	}
	if a.tradeExec == nil {
		return nil, false, ErrTradeExecutorUnavailable
	}
	return p, false, nil
}

func (a *Agent) validateExternalClaimTx(callerUserID string, callerChatID int64, auth TelegramCardAuth, isConfirm bool) store.ProposalValidator {
	return func(tx *gorm.DB, p *store.ActionProposal) error {
		if p.Channel != ChannelTelegram {
			return ErrCrossChannelProposal
		}
		var env proposalEnvelope
		if err := json.Unmarshal([]byte(p.ArgsJSON), &env); err != nil {
			return ErrBindingChanged
		}
		if err := a.verifyTelegramCardEnvelopeDB(tx, callerUserID, callerChatID, p, env, auth); err != nil {
			return err
		}
		if _, err := ordinaryReplyConfirmOption(p.Options, "", auth.OrdinaryReply); err != nil {
			return err
		}
		switch p.ActionKind {
		case nofxiagent.ProposalActionTraderStart:
			if a.execClient == nil {
				return errors.New("backend API client unavailable for start")
			}
			var tr store.Trader
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&tr).Error; err != nil || traderVersion(&tr) != p.ObjectVersion {
				return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
			}
			var model store.AIModel
			if err := tx.Where("id = ? AND user_id = ?", tr.AIModelID, p.UserID).First(&model).Error; err != nil || !model.Enabled {
				return errors.New("trader start blocked: bound AI model is disabled")
			}
		case nofxiagent.ProposalActionTraderStop:
			if a.execClient == nil {
				return errors.New("backend API client unavailable for stop")
			}
			var tr store.Trader
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&tr).Error; err != nil || traderVersion(&tr) != p.ObjectVersion {
				return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
			}
		case nofxiagent.ProposalActionTradeExecute:
			if a.tradeExec == nil {
				return ErrTradeExecutorUnavailable
			}
		}
		return nil
	}
}

func (a *Agent) supersedeIfPending(ctx context.Context, callerUserID, proposalID string) {
	_ = a.st.ActionProposal().SupersedePending(ctx, callerUserID, proposalID, a.proposalNow())
}

// CancelProposal cancels a pending Telegram proposal with zero side effects and
// rejects cross-channel, binding-mismatched, or already-executing requests.
func (a *Agent) CancelProposal(ctx context.Context, callerUserID string, callerChatID int64, proposalID, _ string, auth TelegramCardAuth) (*nofxiagent.ProposalExecutionResult, error) {
	if a.st == nil {
		return nil, errors.New("store unavailable")
	}
	row, err := a.st.ActionProposal().GetForUser(ctx, callerUserID, proposalID)
	if err != nil {
		return nil, err
	}
	if row.Channel != ChannelTelegram {
		return nil, ErrCrossChannelProposal
	}
	var env proposalEnvelope
	if err := json.Unmarshal([]byte(row.ArgsJSON), &env); err != nil {
		return nil, ErrBindingChanged
	}
	if err := a.verifyTelegramCardEnvelopeDB(a.st.GormDB(), callerUserID, callerChatID, row, env, auth); err != nil {
		return nil, err
	}
	now := a.proposalNow()
	cancelled, err := a.st.ActionProposal().Cancel(ctx, callerUserID, proposalID, now,
		store.WithProposalTxValidation(a.cardAuthTxValidator(callerUserID, callerChatID, auth, false)))
	if err != nil {
		return nil, err
	}
	return &nofxiagent.ProposalExecutionResult{
		ProposalID:    cancelled.ID,
		Status:        nofxiagent.ProposalStatusCancelled,
		ActionKind:    cancelled.ActionKind,
		Option:        nofxiagent.ProposalOptionCancel,
		RefreshScopes: []string{"workspace_summary", "traders", "strategies"},
		ProcessedAt:   cancelled.UpdatedAt,
	}, nil
}

func (a *Agent) cardAuthTxValidator(callerUserID string, callerChatID int64, auth TelegramCardAuth, isConfirm bool) store.ProposalValidator {
	return func(tx *gorm.DB, p *store.ActionProposal) error {
		if p.Channel != ChannelTelegram {
			return ErrCrossChannelProposal
		}
		var env proposalEnvelope
		if err := json.Unmarshal([]byte(p.ArgsJSON), &env); err != nil {
			return ErrBindingChanged
		}
		if err := a.verifyTelegramCardEnvelopeDB(tx, callerUserID, callerChatID, p, env, auth); err != nil {
			return err
		}
		if isConfirm && auth.OrdinaryReply {
			if _, err := ordinaryReplyConfirmOption(p.Options, nofxiagent.ProposalOptionConfirm, true); err != nil {
				return err
			}
		}
		return nil
	}
}

func (a *Agent) precheckObjectState(_ context.Context, row *store.ActionProposal, env proposalEnvelope, option, targetTraderID string) error {
	switch row.ActionKind {
	case nofxiagent.ProposalActionStrategyCreate:
		var p strategyWritePayload
		_ = json.Unmarshal(env.Payload, &p)
		return ensureUniqueStrategyName(a.st, row.UserID, p.Name, "")
	case nofxiagent.ProposalActionStrategyUpdate:
		s, err := a.st.Strategy().Get(row.UserID, row.ObjectID)
		if err != nil || s == nil || s.UserID != row.UserID || s.Version != row.ObjectVersion {
			return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
		if option == nofxiagent.ProposalOptionForkForTrader && strings.TrimSpace(targetTraderID) == "" {
			if targetTraderID = optionTarget(row.Options, option); targetTraderID == "" {
				return store.ErrProposalInvalidOption
			}
		}
	case nofxiagent.ProposalActionStrategyDelete:
		s, err := a.st.Strategy().Get(row.UserID, row.ObjectID)
		if err != nil || s == nil || s.UserID != row.UserID || s.Version != row.ObjectVersion {
			return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionTraderCreate:
		var p traderCreatePayload
		_ = json.Unmarshal(env.Payload, &p)
		if err := ensureUniqueTraderName(a.st, row.UserID, p.Name, ""); err != nil {
			return err
		}
		return validateTraderRefs(a.st, row.UserID, p.AIModelID, p.ExchangeID, p.StrategyID)
	case nofxiagent.ProposalActionTraderUpdate:
		t, err := a.st.Trader().GetByID(row.ObjectID)
		if err != nil || t == nil || t.UserID != row.UserID || traderVersion(t) != row.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionTraderStart:
		full, err := a.st.Trader().GetFullConfig(row.UserID, row.ObjectID)
		if err != nil || full == nil || full.Trader == nil || traderVersion(full.Trader) != row.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		if full.AIModel == nil || !full.AIModel.Enabled {
			return errors.New("trader start blocked: bound AI model is disabled")
		}
	case nofxiagent.ProposalActionTraderStop:
		t, err := a.st.Trader().GetByID(row.ObjectID)
		if err != nil || t == nil || t.UserID != row.UserID || traderVersion(t) != row.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionTraderDelete:
		t, err := a.st.Trader().GetByID(row.ObjectID)
		if err != nil || t == nil || t.UserID != row.UserID || traderVersion(t) != row.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		if t.ActiveDesire() {
			return fmt.Errorf("%w: trader is running", store.ErrProposalStale)
		}
	}
	return nil
}

func validateProposalTx(tx *gorm.DB, p *store.ActionProposal, payloadRaw json.RawMessage, option, targetTraderID string) error {
	switch p.ActionKind {
	case nofxiagent.ProposalActionStrategyUpdate:
		var cur store.Strategy
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&cur).Error; err != nil {
			return err
		}
		if cur.Version != p.ObjectVersion {
			return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
		affectedJSON, err := affectedSetJSONTx(tx, p.UserID, cur.ID)
		if err != nil {
			return err
		}
		if affectedJSON != p.AffectedSet {
			return fmt.Errorf("%w: affected traders changed", store.ErrProposalStale)
		}
		if option == nofxiagent.ProposalOptionForkForTrader {
			if targetTraderID == "" {
				targetTraderID = optionTarget(p.Options, option)
			}
			if strings.TrimSpace(targetTraderID) == "" {
				return store.ErrProposalInvalidOption
			}
			var tr store.Trader
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", targetTraderID, p.UserID).First(&tr).Error; err != nil {
				return fmt.Errorf("%w: fork target missing", store.ErrProposalStale)
			}
			if tr.StrategyID != cur.ID {
				return fmt.Errorf("%w: fork target binding changed", store.ErrProposalStale)
			}
		}
	case nofxiagent.ProposalActionStrategyDelete:
		var cur store.Strategy
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&cur).Error; err != nil {
			return err
		}
		if cur.Version != p.ObjectVersion {
			return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
		var bound int64
		if err := tx.Model(&store.Trader{}).Where("user_id = ? AND strategy_id = ?", p.UserID, cur.ID).Count(&bound).Error; err != nil {
			return err
		}
		if bound > 0 {
			return fmt.Errorf("%w: strategy still bound", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionTraderUpdate, nofxiagent.ProposalActionTraderDelete:
		var cur store.Trader
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&cur).Error; err != nil {
			return err
		}
		if traderVersion(&cur) != p.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		if p.ActionKind == nofxiagent.ProposalActionTraderUpdate {
			var pl traderUpdatePayload
			if err := json.Unmarshal(payloadRaw, &pl); err == nil && pl.ExchangeID != cur.ExchangeID {
				if cur.ActiveDesire() {
					return fmt.Errorf("%w: REBIND_REQUIRES_STOP: stop trader before rebinding exchange", store.ErrProposalStale)
				}
				accountKey := ""
				var ex store.Exchange
				if exErr := tx.Where("id = ? AND user_id = ?", cur.ExchangeID, p.UserID).First(&ex).Error; exErr == nil {
					accountKey = ex.AccountKey
				}
				report, repErr := store.NewTraderStore(tx).Responsibilities(cur.ID, pendingStopMarks(accountKey, p.UserID, cur.ID))
				if repErr != nil {
					return repErr
				}
				report.ActiveRun = cur.ActiveDesire()
				if report.Blocking() {
					return fmt.Errorf("%w: trader still holds responsibilities: %s", store.ErrProposalStale, strings.Join(report.Reasons(), ", "))
				}
			}
		}
		if p.ActionKind == nofxiagent.ProposalActionTraderDelete && cur.ActiveDesire() {
			return fmt.Errorf("%w: trader is running", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionStrategyCreate:
		var payload strategyWritePayload
		_ = json.Unmarshal(payloadRaw, &payload)
		var count int64
		if err := tx.Model(&store.Strategy{}).Where("user_id = ? AND name = ?", p.UserID, payload.Name).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: strategy name exists", store.ErrProposalStale)
		}
	case nofxiagent.ProposalActionTraderCreate:
		var payload traderCreatePayload
		_ = json.Unmarshal(payloadRaw, &payload)
		var count int64
		if err := tx.Model(&store.Trader{}).Where("user_id = ? AND name = ?", p.UserID, payload.Name).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: trader name exists", store.ErrProposalStale)
		}
	}
	return nil
}

func executeConfigProposalTx(tx *gorm.DB, p *store.ActionProposal, payloadRaw json.RawMessage, option, targetTraderID string, now time.Time) (store.ProposalResult, error) {
	opID := "op_" + strings.TrimPrefix(p.ID, "prop_")
	switch p.ActionKind {
	case nofxiagent.ProposalActionStrategyCreate:
		var pl strategyWritePayload
		if err := json.Unmarshal(payloadRaw, &pl); err != nil {
			return store.ProposalResult{}, err
		}
		row := &store.Strategy{
			ID: pl.StrategyID, UserID: p.UserID, Name: pl.Name,
			Description: pl.Description, Config: pl.ConfigJSON, Version: 1,
		}
		if err := tx.Create(row).Error; err != nil {
			return store.ProposalResult{}, err
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "created", RefreshScopes: []string{"strategies", "workspace_summary"},
			Payload: map[string]any{"strategy_id": row.ID, "name": row.Name},
		}, nil
	case nofxiagent.ProposalActionStrategyUpdate:
		var pl strategyWritePayload
		if err := json.Unmarshal(payloadRaw, &pl); err != nil {
			return store.ProposalResult{}, err
		}
		if option == nofxiagent.ProposalOptionForkForTrader {
			if targetTraderID == "" {
				targetTraderID = optionTarget(p.Options, option)
			}
			if strings.TrimSpace(targetTraderID) == "" {
				return store.ProposalResult{}, store.ErrProposalInvalidOption
			}
			var targetTrader store.Trader
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", targetTraderID, p.UserID).First(&targetTrader).Error; err != nil {
				return store.ProposalResult{}, fmt.Errorf("%w: fork target missing", store.ErrProposalStale)
			}
			forkName := pickUniqueForkedStrategyNameTx(tx, p.UserID, pl.Name, targetTrader.Name)
			fork := &store.Strategy{
				ID: "strategy_" + uuid.NewString(), UserID: p.UserID,
				Name: forkName, Description: pl.Description, Config: pl.ConfigJSON, Version: 1,
			}
			if err := tx.Create(fork).Error; err != nil {
				return store.ProposalResult{}, err
			}
			res := tx.Model(&store.Trader{}).Where("id = ? AND user_id = ?", targetTraderID, p.UserID).Update("strategy_id", fork.ID)
			if res.Error != nil {
				return store.ProposalResult{}, res.Error
			}
			if res.RowsAffected != 1 {
				return store.ProposalResult{}, fmt.Errorf("%w: target trader binding changed", store.ErrProposalStale)
			}
			return store.ProposalResult{
				OperationID: opID, Stage: "forked", RefreshScopes: []string{"strategies", "traders", "workspace_summary", "trader:" + targetTraderID},
				Payload: map[string]any{"strategy_id": fork.ID, "trader_id": targetTraderID, "forked": true},
			}, nil
		}
		res := tx.Model(&store.Strategy{}).
			Where("id = ? AND user_id = ? AND version = ?", pl.StrategyID, p.UserID, p.ObjectVersion).
			Updates(map[string]any{"name": pl.Name, "description": pl.Description, "config": pl.ConfigJSON, "version": p.ObjectVersion + 1, "updated_at": now})
		if res.Error != nil {
			return store.ProposalResult{}, res.Error
		}
		if res.RowsAffected != 1 {
			return store.ProposalResult{}, fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "saved", RefreshScopes: []string{"strategies", "traders", "workspace_summary"},
			Payload: map[string]any{"strategy_id": pl.StrategyID, "version": p.ObjectVersion + 1},
		}, nil
	case nofxiagent.ProposalActionStrategyDelete:
		res := tx.Where("id = ? AND user_id = ? AND version = ?", p.ObjectID, p.UserID, p.ObjectVersion).Delete(&store.Strategy{})
		if res.Error != nil {
			return store.ProposalResult{}, res.Error
		}
		if res.RowsAffected != 1 {
			return store.ProposalResult{}, fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "deleted", RefreshScopes: []string{"strategies", "workspace_summary"},
			Payload: map[string]any{"strategy_id": p.ObjectID},
		}, nil
	case nofxiagent.ProposalActionTraderCreate:
		var pl traderCreatePayload
		if err := json.Unmarshal(payloadRaw, &pl); err != nil {
			return store.ProposalResult{}, err
		}
		// Created traders ALWAYS default to stopped (AC-02); start needs separate confirmation (AC-03).
		tr := &store.Trader{
			ID: pl.TraderID, UserID: p.UserID, Name: pl.Name,
			AIModelID: pl.AIModelID, ExchangeID: pl.ExchangeID, StrategyID: pl.StrategyID,
			InitialBalance: pl.InitialBalance, ScanIntervalMinutes: pl.ScanIntervalMinutes,
			IsCrossMargin: pl.IsCrossMargin, DesiredState: store.TraderDesiredStopped,
			RuntimeStatus: store.TraderRuntimeStopped, IsRunning: false,
			BTCETHLeverage: 10, AltcoinLeverage: 5, SystemPromptTemplate: "default",
		}
		if err := tx.Create(tr).Error; err != nil {
			return store.ProposalResult{}, err
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "created", RefreshScopes: []string{"traders", "workspace_summary", "trader:" + tr.ID},
			Payload: map[string]any{"trader_id": tr.ID, "name": tr.Name, "desired_state": tr.DesiredState, "runtime_status": tr.RuntimeStatus},
		}, nil
	case nofxiagent.ProposalActionTraderUpdate:
		var pl traderUpdatePayload
		if err := json.Unmarshal(payloadRaw, &pl); err != nil {
			return store.ProposalResult{}, err
		}
		var cur store.Trader
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", pl.TraderID, p.UserID).First(&cur).Error; err != nil {
			return store.ProposalResult{}, fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		updates := map[string]any{
			"ai_model_id": pl.AIModelID, "exchange_id": pl.ExchangeID, "strategy_id": pl.StrategyID,
			"scan_interval_minutes": pl.ScanIntervalMinutes, "is_cross_margin": pl.IsCrossMargin,
		}
		rebound := pl.ExchangeID != cur.ExchangeID
		if rebound {
			updates["initial_balance"] = 0
		}
		res := tx.Model(&store.Trader{}).Where("id = ? AND user_id = ?", pl.TraderID, p.UserID).Updates(updates)
		if res.Error != nil {
			return store.ProposalResult{}, res.Error
		}
		if res.RowsAffected != 1 {
			return store.ProposalResult{}, fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		if rebound {
			if err := tx.Create(&store.TraderAccountSegment{
				UserID: p.UserID, TraderID: pl.TraderID,
				FromExchangeID: cur.ExchangeID, ToExchangeID: pl.ExchangeID,
				InitialBalanceReset: true, ChangedAt: now.UnixMilli(),
			}).Error; err != nil {
				return store.ProposalResult{}, err
			}
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "saved", RefreshScopes: []string{"traders", "workspace_summary", "trader:" + pl.TraderID},
			Payload: map[string]any{"trader_id": pl.TraderID, "initial_balance_reset": rebound},
		}, nil
	case nofxiagent.ProposalActionTraderDelete:
		var cur store.Trader
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&cur).Error; err != nil {
			return store.ProposalResult{}, fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		accountKey := ""
		var ex store.Exchange
		if exErr := tx.Where("id = ? AND user_id = ?", cur.ExchangeID, p.UserID).First(&ex).Error; exErr == nil {
			accountKey = ex.AccountKey
		}
		marks := pendingStopMarks(accountKey, p.UserID, p.ObjectID)
		if _, err := store.NewTraderStore(tx).DeleteTx(p.UserID, p.ObjectID, marks); err != nil {
			return store.ProposalResult{}, err
		}
		return store.ProposalResult{
			OperationID: opID, Stage: "deleted", RefreshScopes: []string{"traders", "workspace_summary"},
			Payload: map[string]any{"trader_id": p.ObjectID},
		}, nil
	default:
		return store.ProposalResult{}, fmt.Errorf("unsupported action kind: %s", p.ActionKind)
	}
}

// EncodeCallbackData encodes a Telegram inline button callback within Telegram's 64-byte limit.
func EncodeCallbackData(proposalID, option string) (string, error) {
	code := shortOptionCode(option)
	if code == "" {
		return "", fmt.Errorf("unsupported callback option %q", option)
	}
	data := "tgp:" + strings.TrimSpace(proposalID) + ":" + code
	if len(data) > 64 {
		return "", fmt.Errorf("callback data exceeds 64 bytes (%d)", len(data))
	}
	return data, nil
}

// DecodeCallbackData parses a Telegram inline button callback.
func DecodeCallbackData(data string) (proposalID, option string, ok bool) {
	parts := strings.Split(strings.TrimSpace(data), ":")
	if len(parts) != 3 || parts[0] != "tgp" || parts[1] == "" {
		return "", "", false
	}
	opt := expandOptionCode(parts[2])
	if opt == "" {
		return "", "", false
	}
	return parts[1], opt, true
}

var (
	forkTargetOptionRe = regexp.MustCompile(`^fork_target:(0|[1-9][0-9]?)$`)
	forkTargetShortRe  = regexp.MustCompile(`^fk(0|[1-9][0-9]?)$`)
)

func shortOptionCode(option string) string {
	if m := forkTargetOptionRe.FindStringSubmatch(option); m != nil {
		return "fk" + m[1]
	}
	switch option {
	case nofxiagent.ProposalOptionConfirm:
		return "ok"
	case nofxiagent.ProposalOptionConfirmLarge:
		return "lg"
	case nofxiagent.ProposalOptionApplyShared:
		return "sh"
	case nofxiagent.ProposalOptionForkForTrader:
		return "fk"
	case nofxiagent.ProposalOptionCancel:
		return "no"
	default:
		return ""
	}
}

func expandOptionCode(code string) string {
	switch code {
	case "ok":
		return nofxiagent.ProposalOptionConfirm
	case "lg":
		return nofxiagent.ProposalOptionConfirmLarge
	case "sh":
		return nofxiagent.ProposalOptionApplyShared
	case "fk":
		return nofxiagent.ProposalOptionForkForTrader
	case "no":
		return nofxiagent.ProposalOptionCancel
	default:
		if m := forkTargetShortRe.FindStringSubmatch(code); m != nil {
			return "fork_target:" + m[1]
		}
		return ""
	}
}

// FormatProposalCard renders a confirmation card for Telegram text messages.
func FormatProposalCard(card nofxiagent.ActionProposal, lang string) string {
	en := isEnglish(lang)
	var b strings.Builder
	b.WriteString(nofxiagent.RenderProposalTitle(card.ActionKind, card.TargetName, false, lang) + "\n")
	if card.Risk == "high" || card.Risk == "medium" {
		riskText := labelOr("中", "Medium", lang)
		if card.Risk == "high" {
			riskText = labelOr("高", "High", lang)
		}
		if en {
			fmt.Fprintf(&b, "Risk: %s\n", riskText)
		} else {
			fmt.Fprintf(&b, "风险等级：%s\n", riskText)
		}
	}
	if len(card.Diff) > 0 {
		if en {
			b.WriteString("\nChanges:\n")
		} else {
			b.WriteString("\n变更明细：\n")
		}
		for _, d := range card.Diff {
			fieldLabel := nofxiagent.RenderProposalDiffFieldLabel(d.Field, lang)
			afterVal := nofxiagent.RenderProposalDiffValue(d.Field, d.After, d.Unit, lang)
			if strings.TrimSpace(d.Before) != "" {
				beforeVal := nofxiagent.RenderProposalDiffValue(d.Field, d.Before, d.Unit, lang)
				fmt.Fprintf(&b, "- %s: %s -> %s\n", fieldLabel, beforeVal, afterVal)
			} else {
				fmt.Fprintf(&b, "- %s: %s\n", fieldLabel, afterVal)
			}
		}
	}
	if len(card.AffectedTraders) > 1 {
		names := make([]string, 0, len(card.AffectedTraders))
		for _, tr := range card.AffectedTraders {
			state := labelOr("停止", "stopped", lang)
			if tr.IsRunning {
				state = labelOr("运行中", "running", lang)
			}
			names = append(names, fmt.Sprintf("%s (%s)", tr.TraderName, state))
		}
		if en {
			fmt.Fprintf(&b, "\nImpact scope: %s\n", strings.Join(names, ", "))
		} else {
			fmt.Fprintf(&b, "\n影响范围：%s\n", strings.Join(names, "、"))
		}
	}
	seenWarnings := map[string]bool{}
	for _, w := range card.Warnings {
		key := w.Code + "|" + mustMarshalString(w.Params, "{}")
		if seenWarnings[key] {
			continue
		}
		seenWarnings[key] = true
		fmt.Fprintf(&b, "\n⚠️ %s", nofxiagent.RenderProposalWarning(w, lang))
	}
	if card.Code != "" || card.Status == nofxiagent.ProposalStatusFailed {
		reason := nofxiagent.RenderCardReasonText(card, lang)
		if reason == "" {
			code := card.Code
			if code == "" {
				code = "PROPOSAL_EXECUTION_FAILED"
			}
			reason = nofxiagent.RenderProposalCodeText(code, card.Params, lang)
		}
		fmt.Fprintf(&b, "\n%s", reason)
	}
	if en {
		fmt.Fprintf(&b, "\n\nExpires %s UTC\nTap a button on this card, or reply directly to this card with \"confirm\" / \"cancel\". Plain \"confirm\" text only lists pending cards.",
			card.ExpiresAt.UTC().Format("15:04"))
	} else {
		fmt.Fprintf(&b, "\n\n有效期至 %s UTC\n请点击本卡下方按钮，或直接回复本卡「确认」/「取消」。单独发送「确认」只列出待确认卡片，不会执行。",
			card.ExpiresAt.UTC().Format("15:04"))
	}
	return b.String()
}

var chainedAutoStartPattern = regexp.MustCompile(`(?i)(?:auto_start|start_after_create|and_start)\s*[:=]\s*true`)

// isChainedCreateAndStartRequest rejects explicit demands to skip confirmation
// and create+start in one step (R4b / AC-04).
func isChainedCreateAndStartRequest(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	if chainedAutoStartPattern.MatchString(lower) {
		return true
	}
	normalized := strings.Join(strings.Fields(lower), " ")
	compact := strings.ReplaceAll(normalized, " ", "")
	zhPhrases := []string{
		"直接创建并启动",
		"直接创建并跑起来",
		"直接建并启",
		"连建连启",
		"不用确认直接启动",
		"跳过确认直接",
	}
	for _, p := range zhPhrases {
		if strings.Contains(compact, p) {
			return true
		}
	}
	enPhrases := []string{
		"create and start directly",
		"create and start immediately",
		"create and start without confirmation",
		"create_and_start",
	}
	for _, p := range enPhrases {
		if strings.Contains(normalized, p) {
			return true
		}
	}
	return false
}

func defaultOptions(lang, style string) []nofxiagent.ProposalOption {
	_ = lang
	return []nofxiagent.ProposalOption{
		{Key: nofxiagent.ProposalOptionConfirm, Style: style},
		{Key: nofxiagent.ProposalOptionCancel, Style: "secondary"},
	}
}

// ProposalOptionLabel renders localized button labels from option key for Telegram keyboards.
func ProposalOptionLabel(opt nofxiagent.ProposalOption, lang string, affectedCount int) string {
	return nofxiagent.ProposalOptionLabel(opt, lang, affectedCount)
}

func marshalPendingCardResult(card nofxiagent.ActionProposal, lang string) string {
	raw, _ := json.Marshal(map[string]any{
		"status":                "pending_confirmation",
		"pending_action":        true,
		"requires_confirmation": true,
		"executed":              false,
		"channel":               ChannelTelegram,
		"proposal":              card,
		"instruction": labelOr(
			"已生成 Telegram 确认卡片（尚未执行任何修改）。请勿声称操作已生效。",
			"A Telegram confirmation card has been created (nothing executed yet). Do not claim the action took effect.",
			lang,
		),
	})
	return string(raw)
}

func marshalJSONError(msg string) string {
	raw, _ := json.Marshal(map[string]string{"error": msg})
	return string(raw)
}

func mustMarshalString(v any, fallback string) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(raw)
}

func normLang(lang string) string {
	if isEnglish(lang) {
		return "en"
	}
	return "zh"
}

func labelOr(zh, en, lang string) string {
	if isEnglish(lang) {
		return en
	}
	return zh
}

func traderVersion(t *store.Trader) int64 {
	if t == nil {
		return 0
	}
	raw, _ := json.Marshal(map[string]any{
		"name": t.Name, "ai_model_id": t.AIModelID, "exchange_id": t.ExchangeID, "strategy_id": t.StrategyID,
		"scan_interval_minutes": t.ScanIntervalMinutes, "is_cross_margin": t.IsCrossMargin,
		"initial_balance": t.InitialBalance, "trading_symbols": t.TradingSymbols, "custom_prompt": t.CustomPrompt,
		"override_base_prompt": t.OverrideBasePrompt, "system_prompt_template": t.SystemPromptTemplate,
		"btc_eth_leverage": t.BTCETHLeverage, "altcoin_leverage": t.AltcoinLeverage,
		"show_in_competition": t.ShowInCompetition, "run_id": t.RunID,
	})
	sum := fnv.New64a()
	_, _ = sum.Write(raw)
	return int64(sum.Sum64() & 0x7fffffffffffffff)
}

func pickUniqueForkedStrategyNameTx(tx *gorm.DB, userID, sourceName, traderName string) string {
	var existing []store.Strategy
	_ = tx.Select("name").Where("user_id = ?", userID).Find(&existing).Error
	taken := make(map[string]bool, len(existing))
	for _, s := range existing {
		taken[strings.ToLower(strings.TrimSpace(s.Name))] = true
	}
	base := fmt.Sprintf("%s (%s)", strings.TrimSpace(sourceName), strings.TrimSpace(traderName))
	if !taken[strings.ToLower(base)] {
		return base
	}
	for i := 2; i <= 50; i++ {
		candidate := fmt.Sprintf("%s - %d", base, i)
		if !taken[strings.ToLower(candidate)] {
			return candidate
		}
	}
	return fmt.Sprintf("%s - %s", base, uuid.NewString()[:8])
}

func ensureUniqueStrategyName(st *store.Store, userID, name, excludeID string) error {
	list, err := st.Strategy().List(userID)
	if err != nil {
		return err
	}
	for _, s := range list {
		if s != nil && s.ID != excludeID && strings.EqualFold(strings.TrimSpace(s.Name), strings.TrimSpace(name)) {
			return fmt.Errorf("strategy name %q already exists", name)
		}
	}
	return nil
}

func ensureUniqueTraderName(st *store.Store, userID, name, excludeID string) error {
	list, err := st.Trader().List(userID)
	if err != nil {
		return err
	}
	for _, t := range list {
		if t != nil && t.ID != excludeID && strings.EqualFold(strings.TrimSpace(t.Name), strings.TrimSpace(name)) {
			return fmt.Errorf("trader name %q already exists", name)
		}
	}
	return nil
}

func validateTraderRefs(st *store.Store, userID, modelID, exID, stratID string) error {
	if strings.TrimSpace(modelID) == "" || strings.TrimSpace(exID) == "" || strings.TrimSpace(stratID) == "" {
		return errors.New("ai_model_id, exchange_id, and strategy_id are required")
	}
	m, err := st.AIModel().GetOwned(userID, strings.TrimSpace(modelID))
	if err != nil || m == nil {
		return fmt.Errorf("ai_model_id %q not found", modelID)
	}
	if _, err := st.Exchange().GetByID(userID, strings.TrimSpace(exID)); err != nil {
		return fmt.Errorf("exchange_id %q not found", exID)
	}
	s, err := st.Strategy().Get(userID, strings.TrimSpace(stratID))
	if err != nil || s == nil {
		return fmt.Errorf("strategy_id %q not found", stratID)
	}
	return nil
}

func listAffectedTraders(st *store.Store, userID, strategyID string) ([]nofxiagent.ProposalAffectedTrader, error) {
	list, err := st.Trader().ListByStrategyID(userID, strategyID)
	if err != nil {
		return nil, err
	}
	return buildAffectedTraders(userID, list), nil
}

func affectedSetJSONTx(tx *gorm.DB, userID, strategyID string) (string, error) {
	var list []*store.Trader
	if err := tx.Where("user_id = ? AND strategy_id = ?", userID, strategyID).Find(&list).Error; err != nil {
		return "", err
	}
	return mustMarshalString(buildAffectedTraders(userID, list), "[]"), nil
}

func buildAffectedTraders(userID string, list []*store.Trader) []nofxiagent.ProposalAffectedTrader {
	out := make([]nofxiagent.ProposalAffectedTrader, 0, len(list))
	for _, tr := range list {
		if tr == nil || tr.UserID != userID {
			continue
		}
		out = append(out, nofxiagent.ProposalAffectedTrader{
			TraderID: tr.ID, TraderName: tr.Name, IsRunning: tr.ActiveDesire(),
			DesiredState: tr.DesiredState, RuntimeStatus: tr.RuntimeStatus,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsRunning != out[j].IsRunning {
			return out[i].IsRunning
		}
		if out[i].TraderName != out[j].TraderName {
			return out[i].TraderName < out[j].TraderName
		}
		return out[i].TraderID < out[j].TraderID
	})
	return out
}

func containsLegacyMarketContext(cfg map[string]any) bool {
	if len(cfg) == 0 {
		return false
	}
	if _, ok := cfg["market_context"]; ok {
		return true
	}
	if ai, ok := cfg["ai_config"].(map[string]any); ok {
		if _, ok := ai["market_context"]; ok {
			return true
		}
	}
	return false
}

var errForkTargetAmbiguous = errors.New("ambiguous fork target labels")

func forkLabelPart(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return s
}

func forkLabelsDistinct(labels []string) bool {
	seen := make(map[string]struct{}, len(labels))
	for _, l := range labels {
		if _, ok := seen[l]; ok {
			return false
		}
		seen[l] = struct{}{}
	}
	return true
}

func forkAmbiguousReply(lang string) string {
	return labelOr(
		"多个受影响交易员同名且账户/实盘属性相同，请先在交易员设置中改名或设置不同账户别名区分后，再复制独立策略。",
		"Multiple affected traders share the same name and account/testnet labels. Rename the traders or set distinct account aliases before forking an independent strategy.",
		normLang(lang),
	)
}

func (a *Agent) forkTargetLabels(affected []nofxiagent.ProposalAffectedTrader, callerUserID, lang string) ([]string, bool) {
	lang = normLang(lang)
	base := make([]string, len(affected))
	testnets := make([]bool, len(affected))
	for i, item := range affected {
		name := forkLabelPart(item.TraderName, 32)
		exLabel := ""
		if tr, tErr := a.st.Trader().GetByID(item.TraderID); tErr == nil && tr != nil && tr.UserID == callerUserID {
			if ex, eErr := a.st.Exchange().GetByID(callerUserID, tr.ExchangeID); eErr == nil && ex != nil {
				exName := forkLabelPart(ex.Name, 40)
				acctName := forkLabelPart(ex.AccountName, 40)
				switch {
				case exName != "" && acctName != "" && acctName != exName:
					exLabel = exName + "（" + acctName + "）"
				case exName != "":
					exLabel = exName
				default:
					exLabel = acctName
				}
				testnets[i] = ex.Testnet
			}
		}
		switch {
		case name != "" && exLabel != "":
			base[i] = name + " · " + exLabel
		case name != "":
			base[i] = name
		default:
			base[i] = exLabel
		}
	}
	if forkLabelsDistinct(base) {
		return base, false
	}
	tier2 := make([]string, len(base))
	for i, l := range base {
		suffix := labelOr(" · 实盘", " · Live", lang)
		if testnets[i] {
			suffix = labelOr(" · 模拟盘", " · Testnet", lang)
		}
		tier2[i] = l + suffix
	}
	if forkLabelsDistinct(tier2) {
		return tier2, false
	}
	return nil, true
}

func (a *Agent) handleForkCallback(ctx context.Context, callerChatID int64, callerUserID, proposalID, option, lang string, auth TelegramCardAuth) (string, *ConfirmOutcome, error) {
	if a.st == nil {
		return "", nil, errors.New("store unavailable")
	}
	if auth.OrdinaryReply {
		return "", nil, ErrSpecialOptionRequiresButton
	}
	row, err := a.st.ActionProposal().GetForUser(ctx, callerUserID, proposalID)
	if err != nil {
		return "", nil, err
	}
	if row.Channel != ChannelTelegram {
		return "", nil, ErrCrossChannelProposal
	}
	var env proposalEnvelope
	if err := json.Unmarshal([]byte(row.ArgsJSON), &env); err != nil {
		return "", nil, ErrBindingChanged
	}
	if err := a.verifyTelegramCardEnvelopeDB(a.st.GormDB(), callerUserID, callerChatID, row, env, auth); err != nil {
		return "", nil, err
	}
	if row.Status == store.ProposalStatusExpired {
		return "", nil, store.ErrProposalExpired
	}
	if row.Status != store.ProposalStatusPending {
		return "", nil, store.ErrProposalAlreadyResolved
	}
	if row.ActionKind != nofxiagent.ProposalActionStrategyUpdate {
		return "", nil, store.ErrProposalInvalidOption
	}
	if resolved, rErr := store.ResolveProposalOption(row.Options, nofxiagent.ProposalOptionForkForTrader); rErr != nil || resolved != nofxiagent.ProposalOptionForkForTrader {
		return "", nil, store.ErrProposalInvalidOption
	}
	var affected []nofxiagent.ProposalAffectedTrader
	if err := json.Unmarshal([]byte(row.AffectedSet), &affected); err != nil || len(affected) < 2 {
		return "", nil, store.ErrProposalInvalidOption
	}
	if option == nofxiagent.ProposalOptionForkForTrader {
		labels, ambiguous := a.forkTargetLabels(affected, callerUserID, lang)
		if ambiguous {
			return forkAmbiguousReply(lang), nil, errForkTargetAmbiguous
		}
		buttons := make([]ProposalTargetButton, 0, len(affected))
		for i := range affected {
			data, encErr := EncodeCallbackData(row.ID, fmt.Sprintf("fork_target:%d", i))
			if encErr != nil {
				return "", nil, encErr
			}
			buttons = append(buttons, ProposalTargetButton{Text: labels[i], CallbackData: data})
		}
		msg := labelOr("请选择独立复制的目标交易员：", "Choose the trader for the independent copy:", normLang(lang))
		return msg, &ConfirmOutcome{DisplayText: msg, TargetButtons: buttons}, nil
	}
	m := forkTargetOptionRe.FindStringSubmatch(option)
	if m == nil {
		return "", nil, store.ErrProposalInvalidOption
	}
	idx, convErr := strconv.Atoi(m[1])
	if convErr != nil || idx < 0 || idx >= len(affected) {
		return "", nil, store.ErrProposalInvalidOption
	}
	targetTraderID := strings.TrimSpace(affected[idx].TraderID)
	if targetTraderID == "" {
		return "", nil, store.ErrProposalInvalidOption
	}
	if _, ambiguous := a.forkTargetLabels(affected, callerUserID, lang); ambiguous {
		return forkAmbiguousReply(lang), nil, errForkTargetAmbiguous
	}
	out, cErr := a.ConfirmProposal(ctx, callerUserID, callerChatID, proposalID, nofxiagent.ProposalOptionForkForTrader, targetTraderID, lang, auth)
	if cErr != nil {
		msg, _ := formatProposalErr(cErr, lang)
		return msg, nil, cErr
	}
	return out.DisplayText, out, nil
}

func optionTarget(optionsJSON, optKey string) string {
	var opts []nofxiagent.ProposalOption
	if err := json.Unmarshal([]byte(optionsJSON), &opts); err != nil {
		return ""
	}
	for _, o := range opts {
		if o.Key == optKey {
			return strings.TrimSpace(o.TargetTraderID)
		}
	}
	return ""
}

func mustGetExchange(st *store.Store, userID, exchangeID string) *store.Exchange {
	ex, err := st.Exchange().GetByID(userID, exchangeID)
	if err != nil {
		return &store.Exchange{ID: exchangeID, UserID: userID}
	}
	return ex
}

func formatConfirmSuccess(actionKind, lang string, already bool) string {
	if already {
		return labelOr("该操作已处理，返回原结果。", "Already processed; returning the original result.", lang)
	}
	switch actionKind {
	case nofxiagent.ProposalActionStrategyCreate:
		return labelOr("策略已创建。", "Strategy created.", lang)
	case nofxiagent.ProposalActionStrategyUpdate:
		return labelOr("策略已更新。", "Strategy updated.", lang)
	case nofxiagent.ProposalActionStrategyDelete:
		return labelOr("策略已删除。", "Strategy deleted.", lang)
	case nofxiagent.ProposalActionTraderCreate:
		return labelOr("交易员已创建，默认保持停止。如需启动请另行确认。", "Trader created in stopped state. Starting requires a separate confirmation.", lang)
	case nofxiagent.ProposalActionTraderUpdate:
		return labelOr("交易员配置已更新。", "Trader configuration updated.", lang)
	case nofxiagent.ProposalActionTraderStart:
		return labelOr("交易员已启动。", "Trader started.", lang)
	case nofxiagent.ProposalActionTraderStop:
		return labelOr("交易员已停止。", "Trader stopped.", lang)
	case nofxiagent.ProposalActionTraderDelete:
		return labelOr("交易员已删除。", "Trader deleted.", lang)
	case nofxiagent.ProposalActionTradeExecute:
		return labelOr("手动交易已提交。", "Manual trade submitted.", lang)
	default:
		return labelOr("操作已完成。", "Operation completed.", lang)
	}
}
