package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	nofxiagent "nofx/agent"
	"nofx/kernel"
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
	Title           string
	Summary         string
	Diff            []nofxiagent.ProposalDiffItem
	AffectedTraders []nofxiagent.ProposalAffectedTrader
	Warnings        []string
	Options         []nofxiagent.ProposalOption
	Risk            string
	DataReliability string
	Lang            string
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
	Result      *nofxiagent.ProposalExecutionResult
	StopOp      *stopOperationResponse
	IsGridStop  bool
	TraderID    string
	DisplayText string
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
		lines = append(lines, fmt.Sprintf("- %s", r.Title))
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

func (a *Agent) persistProposal(ctx context.Context, taskID string, binding BindingSnapshot, in proposalDraftInput) (nofxiagent.ActionProposal, error) {
	payloadRaw, err := json.Marshal(in.Payload)
	if err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	envRaw, err := json.Marshal(proposalEnvelope{Binding: binding, Payload: payloadRaw, BotSelfID: a.botSelfID})
	if err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	var generation int64
	if b, ok := nofxiagent.ProposalTaskBindingFromContext(ctx); ok && strings.TrimSpace(b.TaskID) != "" {
		generation = b.SessionGeneration
	} else if strings.TrimSpace(taskID) != "" {
		task, terr := a.st.AgentTask().GetTaskForUser(ctx, binding.UserID, ChannelTelegram, strings.TrimSpace(taskID))
		if terr != nil {
			return nofxiagent.ActionProposal{}, fmt.Errorf("bind telegram proposal task %s: %w", taskID, terr)
		}
		generation = task.SessionGeneration
	} else {
		current, cerr := a.st.AgentTask().CurrentGeneration(ctx, binding.UserID, ChannelTelegram)
		if cerr != nil {
			return nofxiagent.ActionProposal{}, cerr
		}
		generation = current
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
		in.Warnings = []string{}
	}
	if in.Risk == "" {
		in.Risk = "medium"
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
		Lang:              normLang(in.Lang),
		Title:             in.Title,
		Summary:           in.Summary,
		Diff:              mustMarshalString(in.Diff, "[]"),
		AffectedSet:       mustMarshalString(in.AffectedTraders, "[]"),
		Warnings:          mustMarshalString(in.Warnings, "[]"),
		Options:           mustMarshalString(in.Options, "[]"),
		ParameterDigest:   store.ProposalParameterDigest(string(payloadRaw)),
		Risk:              in.Risk,
		DataReliability:   in.DataReliability,
		ExpiresAt:         expiresAt.UnixMilli(),
		CreatedAt:         now.UnixMilli(),
		UpdatedAt:         now.UnixMilli(),
	}
	if err := a.st.ActionProposal().Create(ctx, row); err != nil {
		return nofxiagent.ActionProposal{}, err
	}
	return wireCardFromRow(row), nil
}

func wireCardFromRow(row *store.ActionProposal) nofxiagent.ActionProposal {
	card := nofxiagent.ActionProposal{
		ProposalID:        row.ID,
		ActionKind:        row.ActionKind,
		Title:             row.Title,
		Summary:           row.Summary,
		ExpiresAt:         time.UnixMilli(row.ExpiresAt).UTC(),
		Status:            nofxiagent.ProposalStatus(row.Status),
		Channel:           row.Channel,
		SessionGeneration: row.SessionGeneration,
		TaskID:            row.TaskID,
		ObjectType:        row.ObjectType,
		ObjectID:          row.ObjectID,
		ObjectVersion:     row.ObjectVersion,
		Risk:              row.Risk,
		DataReliability:   row.DataReliability,
		ParameterDigest:   row.ParameterDigest,
		Diff:              []nofxiagent.ProposalDiffItem{},
		AffectedTraders:   []nofxiagent.ProposalAffectedTrader{},
		Warnings:          []string{},
		Options:           []nofxiagent.ProposalOption{},
	}
	_ = json.Unmarshal([]byte(row.Diff), &card.Diff)
	_ = json.Unmarshal([]byte(row.AffectedSet), &card.AffectedTraders)
	_ = json.Unmarshal([]byte(row.Warnings), &card.Warnings)
	_ = json.Unmarshal([]byte(row.Options), &card.Options)
	return card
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
	warnings := []string{}
	if len(args.Config) > 0 {
		m, err := store.MergeStrategyConfig(baseCfg, args.Config)
		if err != nil {
			return marshalJSONError("invalid strategy config: " + err.Error()), nil
		}
		before := m
		m.ClampLimits()
		warnings = store.StrategyClampWarnings(before, m, normLang(lang))
		if len(warnings) > 0 && !args.AllowClamped {
			return marshalJSONError("strategy parameters exceed risk limits: " + strings.Join(warnings, "; ")), nil
		}
		merged = m
	}
	rawCfg, err := json.Marshal(merged)
	if err != nil {
		return marshalJSONError("failed to encode strategy config"), nil
	}
	stratID := fmt.Sprintf("strategy_%d", a.proposalNow().UnixNano())
	title := labelOr(fmt.Sprintf("确认创建策略「%s」", name), fmt.Sprintf("Confirm creating strategy %q", name), lang)
	summary := labelOr(
		fmt.Sprintf("将创建策略模板「%s」。模板本身不会交易，绑定交易员后仍需单独确认启动。", name),
		fmt.Sprintf("Create strategy template %q. A template does not trade; starting any trader requires separate confirmation.", name),
		lang,
	)
	reliability := labelOr("配置来自本次对话；未使用实时行情或账户数据。", "Draft derived from this conversation; no live market or account data was used.", lang)
	diff := []nofxiagent.ProposalDiffItem{
		{Field: "name", Label: labelOr("策略名称", "Strategy Name", lang), Before: labelOr("（无）", "(none)", lang), After: name},
		{Field: "strategy_type", Label: labelOr("策略类型", "Strategy Type", lang), Before: labelOr("（无）", "(none)", lang), After: merged.StrategyType},
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "strategy", ObjectID: stratID, ObjectVersion: 0,
		ActionKind: nofxiagent.ProposalActionStrategyCreate, ToolName: "draft_strategy_action",
		Title: title, Summary: summary, Diff: diff, Warnings: warnings,
		Options: defaultOptions(lang, "primary"), Risk: "low", DataReliability: reliability, Lang: lang,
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
	warnings := []string{}
	diff := []nofxiagent.ProposalDiffItem{}
	if name != existing.Name {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "name", Label: labelOr("策略名称", "Strategy Name", lang), Before: existing.Name, After: name})
	}
	if desc != existing.Description {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "description", Label: labelOr("描述", "Description", lang), Before: existing.Description, After: desc})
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
		warnings = store.StrategyClampWarnings(before, merged, normLang(lang))
		if len(warnings) > 0 && !args.AllowClamped {
			return marshalJSONError("strategy parameters exceed risk limits: " + strings.Join(warnings, "; ")), nil
		}
		raw, err := json.Marshal(merged)
		if err != nil {
			return marshalJSONError("failed to encode merged strategy config"), nil
		}
		cfgJSON = string(raw)
		if cfgJSON != existing.Config {
			diff = append(diff, nofxiagent.ProposalDiffItem{Field: "config", Label: labelOr("策略配置", "Config", lang), Before: fmt.Sprintf("v%d", existing.Version), After: labelOr("已修改配置项", "updated fields", lang)})
		}
	}

	affected, err := listAffectedTraders(a.st, binding.UserID, existing.ID)
	if err != nil {
		return marshalJSONError("failed to inspect bound traders"), nil
	}
	options := defaultOptions(lang, "primary")
	if len(affected) >= 2 {
		warnings = append(warnings, labelOr(
			fmt.Sprintf("该策略被 %d 个交易员共用，请选择全部修改或复制独立策略。", len(affected)),
			fmt.Sprintf("This strategy is shared by %d traders. Choose apply_shared or fork_for_trader.", len(affected)),
			lang,
		))
		options = []nofxiagent.ProposalOption{
			{Key: nofxiagent.ProposalOptionApplyShared, Label: labelOr("全部修改", "Apply to all", lang), Style: "danger"},
			{Key: nofxiagent.ProposalOptionForkForTrader, Label: labelOr("复制独立策略", "Fork for one trader", lang), Style: "primary", TargetTraderID: affected[0].TraderID},
			{Key: nofxiagent.ProposalOptionCancel, Label: labelOr("取消", "Cancel", lang), Style: "secondary"},
		}
	}
	title := labelOr(fmt.Sprintf("确认修改策略「%s」", existing.Name), fmt.Sprintf("Confirm updating strategy %q", existing.Name), lang)
	summary := labelOr(fmt.Sprintf("将修改策略「%s」（v%d），影响 %d 个绑定交易员。", existing.Name, existing.Version, len(affected)),
		fmt.Sprintf("Update strategy %q (v%d), affecting %d bound trader(s).", existing.Name, existing.Version, len(affected)), lang)
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "strategy", ObjectID: existing.ID, ObjectVersion: existing.Version,
		ActionKind: nofxiagent.ProposalActionStrategyUpdate, ToolName: "draft_strategy_action",
		Title: title, Summary: summary, Diff: diff, AffectedTraders: affected, Warnings: warnings,
		Options: options, Risk: "medium",
		DataReliability: labelOr("本地已保存配置；未使用实时行情。", "Local saved config; no live market data was used.", lang),
		Lang:            lang,
		Payload:         strategyWritePayload{StrategyID: existing.ID, Name: name, Description: desc, ConfigJSON: cfgJSON},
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
		Title:           labelOr(fmt.Sprintf("确认删除策略「%s」", existing.Name), fmt.Sprintf("Confirm deleting strategy %q", existing.Name), lang),
		Summary:         labelOr(fmt.Sprintf("将永久删除策略模板「%s」。", existing.Name), fmt.Sprintf("Permanently delete strategy %q.", existing.Name), lang),
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "strategy", Label: labelOr("策略模板", "Strategy", lang), Before: existing.Name, After: labelOr("（已删除）", "(deleted)", lang)}},
		AffectedTraders: affected,
		Warnings:        []string{labelOr("策略删除后不可恢复。", "Deleting a strategy cannot be undone.", lang)},
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		DataReliability: labelOr("本地已保存配置；已核对无绑定交易员。", "Local saved config; verified zero bound traders.", lang),
		Lang:            lang,
		Payload:         strategyWritePayload{StrategyID: existing.ID, Name: existing.Name},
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
	reliability := labelOr("绑定配置已核验；创建后默认停止，不会自动连接交易所下单。", "Bindings verified; trader defaults to stopped and places no orders.", lang)
	if ex, err := a.st.Exchange().GetByID(binding.UserID, payload.ExchangeID); err == nil && ex != nil && a.equityFn != nil {
		if eq, _, _, eqErr := a.equityFn(ctx, binding.UserID, ex, ""); eqErr == nil && eq > 0 {
			payload.InitialBalance = eq
			reliability = labelOr("初始余额来自实时账户查询；交易员默认保持停止。", "Initial balance from live account query; trader remains stopped by default.", lang)
		}
	}
	diff := []nofxiagent.ProposalDiffItem{
		{Field: "name", Label: labelOr("名称", "Name", lang), Before: labelOr("（无）", "(none)", lang), After: name},
		{Field: "ai_model_id", Label: labelOr("绑定模型", "AI Model", lang), Before: labelOr("（无）", "(none)", lang), After: payload.AIModelID},
		{Field: "exchange_id", Label: labelOr("绑定交易所", "Exchange", lang), Before: labelOr("（无）", "(none)", lang), After: payload.ExchangeID},
		{Field: "strategy_id", Label: labelOr("绑定策略", "Strategy", lang), Before: labelOr("（无）", "(none)", lang), After: payload.StrategyID},
		{Field: "desired_state", Label: labelOr("初始状态", "Initial State", lang), Before: labelOr("（无）", "(none)", lang), After: labelOr("停止（需另行确认启动）", "stopped (start requires separate confirmation)", lang)},
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: tid, ObjectVersion: 0,
		ActionKind: nofxiagent.ProposalActionTraderCreate, ToolName: "draft_trader_action",
		Title:    labelOr(fmt.Sprintf("确认创建交易员「%s」（默认停止）", name), fmt.Sprintf("Confirm creating trader %q (stopped by default)", name), lang),
		Summary:  labelOr(fmt.Sprintf("将创建交易员「%s」，创建后默认保持停止；如需启动须另行确认与复核。", name), fmt.Sprintf("Create trader %q in stopped state. Starting it requires a separate confirmation and re-verification.", name), lang),
		Diff:     diff,
		Warnings: []string{labelOr("创建不会自动启动交易员。", "Creation never starts the trader automatically.", lang)},
		Options:  defaultOptions(lang, "primary"), Risk: "medium", DataReliability: reliability, Lang: lang,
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
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "ai_model_id", Label: labelOr("绑定模型", "AI Model", lang), Before: existing.AIModelID, After: modelID})
	}
	if exID != existing.ExchangeID {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "exchange_id", Label: labelOr("绑定交易所", "Exchange", lang), Before: existing.ExchangeID, After: exID})
	}
	if stratID != existing.StrategyID {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "strategy_id", Label: labelOr("绑定策略", "Strategy", lang), Before: existing.StrategyID, After: stratID})
	}
	if scan != existing.ScanIntervalMinutes {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "scan_interval_minutes", Label: labelOr("扫描间隔", "Scan Interval", lang), Before: fmt.Sprintf("%d", existing.ScanIntervalMinutes), After: fmt.Sprintf("%d", scan)})
	}
	if cross != existing.IsCrossMargin {
		diff = append(diff, nofxiagent.ProposalDiffItem{Field: "is_cross_margin", Label: labelOr("保证金模式", "Margin Mode", lang), Before: fmt.Sprintf("%v", existing.IsCrossMargin), After: fmt.Sprintf("%v", cross)})
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderVersion(existing),
		ActionKind: nofxiagent.ProposalActionTraderUpdate, ToolName: "draft_trader_action",
		Title:           labelOr(fmt.Sprintf("确认修改交易员「%s」", existing.Name), fmt.Sprintf("Confirm updating trader %q", existing.Name), lang),
		Summary:         labelOr(fmt.Sprintf("将更新交易员「%s」的 %d 项绑定或参数。", existing.Name, len(diff)), fmt.Sprintf("Update %d field(s) on trader %q.", len(diff), existing.Name), lang),
		Diff:            diff,
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: existing.ActiveDesire(), DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Options:         defaultOptions(lang, "primary"), Risk: "medium",
		DataReliability: labelOr("本地已保存配置；修改不自动启动交易员。", "Local saved config; update never auto-starts the trader.", lang),
		Lang:            lang,
		Payload:         traderUpdatePayload{TraderID: existing.ID, AIModelID: modelID, ExchangeID: exID, StrategyID: stratID, ScanIntervalMinutes: scan, IsCrossMargin: cross},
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
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: full.Trader.ID, ObjectVersion: traderVersion(full.Trader),
		ActionKind: nofxiagent.ProposalActionTraderStart, ToolName: "draft_trader_action",
		Title:           labelOr(fmt.Sprintf("确认启动交易员「%s」", full.Trader.Name), fmt.Sprintf("Confirm starting trader %q", full.Trader.Name), lang),
		Summary:         labelOr(fmt.Sprintf("将单独复核并启动交易员「%s」（采用策略版本 v%d）。", full.Trader.Name, stratVer), fmt.Sprintf("Re-verify and start trader %q (strategy v%d).", full.Trader.Name, stratVer), lang),
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "desired_state", Label: labelOr("运行状态", "Status", lang), Before: labelOr("已停止", "stopped", lang), After: labelOr("运行中", "running", lang)}},
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: full.Trader.ID, TraderName: full.Trader.Name, IsRunning: false, DesiredState: full.Trader.DesiredState, RuntimeStatus: full.Trader.RuntimeStatus}},
		Warnings:        []string{labelOr("确认启动时将再次复核绑定、模型可用性与权限。", "Bindings, model status and permissions will be re-verified on confirmation.", lang)},
		Options:         defaultOptions(lang, "primary"), Risk: "high",
		DataReliability: labelOr(fmt.Sprintf("策略版本 v%d 与模型状态已读取；最终启动前由后端再次核验账户锁与风险门禁。", stratVer), fmt.Sprintf("Strategy v%d and model status read; backend re-checks account authority and gates on start.", stratVer), lang),
		Lang:            lang,
		Payload:         map[string]any{"trader_id": full.Trader.ID, "strategy_version": stratVer},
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
	warnings := FormatStopWarnings(preview, lang)
	opID := preview.OperationID
	if opID == "" {
		opID = fmt.Sprintf("tg_stop_%d", a.proposalNow().UnixNano())
	}
	summary := labelOr(
		fmt.Sprintf("将停止交易员「%s」。确认前请核对撤单范围与保护说明。", existing.Name),
		fmt.Sprintf("Stop trader %q. Review cancel scope and protection notices before confirming.", existing.Name),
		lang,
	)
	reliability := labelOr("停止说明与停止契约同源；取消零撤单。", "Stop preview shares the canonical stop contract; cancelling sends zero cancels.", lang)
	if preview.IsGrid {
		count := 0
		if preview.GridScope != nil {
			count = len(preview.GridScope.CancelItems)
		}
		summary = labelOr(
			fmt.Sprintf("将停止网格交易员「%s」：只撤本人 %d 笔未成交增险单，保留持仓与保护。", existing.Name, count),
			fmt.Sprintf("Stop grid trader %q: cancel only %d own unfilled risk-increasing order(s); keep positions and protection.", existing.Name, count),
			lang,
		)
		reliability = labelOr("网格撤单范围源自 GridStopScope/stop-context；取消零撤单。", "Grid cancel scope comes from GridStopScope/stop-context; cancelling sends zero cancels.", lang)
	}
	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderVersion(existing),
		ActionKind: nofxiagent.ProposalActionTraderStop, ToolName: "draft_trader_action",
		Title:           labelOr(fmt.Sprintf("确认停止交易员「%s」", existing.Name), fmt.Sprintf("Confirm stopping trader %q", existing.Name), lang),
		Summary:         summary,
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "desired_state", Label: labelOr("运行状态", "Status", lang), Before: labelOr("运行中", "running", lang), After: labelOr("已停止", "stopped", lang)}},
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: existing.ActiveDesire(), DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Warnings:        warnings,
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		DataReliability: reliability, Lang: lang,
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
		Title:           labelOr(fmt.Sprintf("确认删除交易员「%s」", existing.Name), fmt.Sprintf("Confirm deleting trader %q", existing.Name), lang),
		Summary:         labelOr(fmt.Sprintf("将永久删除交易员「%s」。", existing.Name), fmt.Sprintf("Permanently delete trader %q.", existing.Name), lang),
		Diff:            []nofxiagent.ProposalDiffItem{{Field: "trader", Label: labelOr("交易员", "Trader", lang), Before: existing.Name, After: labelOr("（已删除）", "(deleted)", lang)}},
		AffectedTraders: []nofxiagent.ProposalAffectedTrader{{TraderID: existing.ID, TraderName: existing.Name, IsRunning: false, DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus}},
		Warnings:        []string{labelOr("删除操作不可撤销。", "Deleting a trader cannot be undone.", lang)},
		Options:         defaultOptions(lang, "danger"), Risk: "high",
		DataReliability: labelOr("本地已保存配置；已核对无运行态与未决责任。", "Local saved config; verified stopped with no blocking responsibilities.", lang),
		Lang:            lang,
		Payload:         map[string]any{"trader_id": existing.ID},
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
	if strings.TrimSpace(lang) == "" {
		effLang = normLang(row.Lang)
	}
	if row.Status == store.ProposalStatusExecuting && row.ActionKind == nofxiagent.ProposalActionTradeExecute {
		row, _ = nofxiagent.ReconcileTradeProposalRowForRead(ctx, a.st, a.proposalNow(), row)
	}

	switch row.Status {
	case store.ProposalStatusConfirmed:
		return a.alreadyExternalOutcome(ctx, row, option, effLang), nil
	case store.ProposalStatusFailed:
		return a.alreadyExternalOutcome(ctx, row, option, effLang), nil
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
		return a.alreadyExternalOutcome(ctx, committed, resolvedOption, effLang), nil
	}
	storedRes, _ := committed.DecodeResult()
	msg := formatConfirmSuccess(row.ActionKind, effLang, already)
	res := &nofxiagent.ProposalExecutionResult{
		ProposalID:       committed.ID,
		Status:           nofxiagent.ProposalStatus(committed.Status),
		ActionKind:       committed.ActionKind,
		Option:           resolvedOption,
		Message:          msg,
		Result:           storedRes.Payload,
		RefreshScopes:    storedRes.RefreshScopes,
		OperationID:      storedRes.OperationID,
		Stage:            storedRes.Stage,
		ProcessedAt:      storedRes.ProcessedAt,
		AlreadyProcessed: already,
	}
	return &ConfirmOutcome{
		Result:      res,
		DisplayText: msg,
	}, nil
}

func isExternalProposalAction(kind string) bool {
	switch kind {
	case nofxiagent.ProposalActionTraderStart, nofxiagent.ProposalActionTraderStop, nofxiagent.ProposalActionTradeExecute:
		return true
	default:
		return false
	}
}

func (a *Agent) alreadyExternalOutcome(ctx context.Context, row *store.ActionProposal, option, effLang string) *ConfirmOutcome {
	prev, _ := row.DecodeResult()
	if row.Status == store.ProposalStatusFailed {
		msg := cleanTelegramFailureText(row, effLang)
		payload := make(map[string]any, len(prev.Payload)+1)
		for k, v := range prev.Payload {
			if k != "error" && k != "error_user_safe" {
				payload[k] = v
			}
		}
		payload["error"] = msg
		res := &nofxiagent.ProposalExecutionResult{
			ProposalID: row.ID, Status: nofxiagent.ProposalStatusFailed, ActionKind: row.ActionKind,
			Option: option, Message: msg,
			Result: payload, RefreshScopes: prev.RefreshScopes, OperationID: prev.OperationID,
			Stage: prev.Stage, ProcessedAt: prev.ProcessedAt, AlreadyProcessed: true,
		}
		return &ConfirmOutcome{Result: res, DisplayText: msg}
	}
	stage := a.reconciledTelegramTradeStage(row, prev)
	if stage != "" {
		prev.Stage = stage
	}
	msg := labelOr("该操作已处理，返回原结果。", "Already processed; returning original result.", effLang)
	if row.ActionKind == nofxiagent.ProposalActionTradeExecute && stage == "pending_verification" {
		msg = labelOr("该操作已处理：交易结果待核，未盲目重发，不代表已成交。", "Already processed: trade outcome is pending verification and was not resent.", effLang)
	}
	res := &nofxiagent.ProposalExecutionResult{
		ProposalID: row.ID, Status: nofxiagent.ProposalStatusConfirmed, ActionKind: row.ActionKind,
		Option: option, Message: msg,
		Result: prev.Payload, RefreshScopes: prev.RefreshScopes, OperationID: prev.OperationID,
		Stage: prev.Stage, ProcessedAt: prev.ProcessedAt, AlreadyProcessed: true,
	}
	return &ConfirmOutcome{Result: res, DisplayText: msg}
}

func cleanTelegramFailureText(row *store.ActionProposal, lang string) string {
	if row != nil {
		if res, err := row.DecodeResult(); err == nil && res.Payload != nil {
			if s, ok := res.Payload["error"].(string); ok && strings.TrimSpace(s) != "" {
				if safe, _ := res.Payload["error_user_safe"].(bool); safe {
					return truncateRunesSimple(strings.TrimSpace(s), 240)
				}
			}
		}
	}
	return labelOr(
		"操作执行失败，本次操作未生效。请核对当前状态后再重试。",
		"Action execution failed and did not take effect. Check current state before retrying.",
		lang,
	)
}

func truncateRunesSimple(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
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
			return a.alreadyExternalOutcome(ctx, preflight, option, effLang), nil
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
		return a.alreadyExternalOutcome(ctx, claimed, resolvedOption, effLang), nil
	}

	var (
		result  store.ProposalResult
		execErr error
	)
	switch claimed.ActionKind {
	case nofxiagent.ProposalActionTraderStart:
		var p struct {
			TraderID string `json:"trader_id"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		started, startErr := a.execClient.StartTrader(ctx, p.TraderID)
		if startErr != nil {
			if strings.Contains(startErr.Error(), "API error 409") && strings.Contains(startErr.Error(), "HANDOVER_REQUIRED") {
				execErr = errors.New(labelOr(
					"该账户当前有持仓，请先前往 Web 工作台确认交接后再启动。",
					"This account has open positions. Please confirm handover in the Web Workspace before starting.",
					effLang,
				))
			} else {
				execErr = startErr
			}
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
			execErr = stopErr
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
					"operation_id":      stopResp.OperationID,
					"status":            stopResp.Status,
					"reason":            stopResp.Reason,
					"intent_written":    stopResp.IntentWritten,
					"authority_revoked": stopResp.AuthorityRevoked,
					"cancel_items":      stopResp.CancelItems,
					"warning":           kernel.InFlightOrderStopWarning(effLang),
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
			execErr = tradeErr
			if stage == "" {
				stage = store.IntentStageFailed
			}
		}
		if stage == "" {
			stage = store.IntentStageSent
		}
		switch stage {
		case store.IntentStageNotSent, store.IntentStageFailed, store.IntentStageCancelled, "rejected":
			if execErr == nil {
				reason, _ := tradeRes["error"].(string)
				if strings.TrimSpace(reason) == "" {
					reason = fmt.Sprintf("manual trade %s", stage)
				}
				execErr = fmt.Errorf("manual trade %s: %s", stage, reason)
			}
		}
		result = store.ProposalResult{
			OperationID:   opID,
			Stage:         stage,
			RefreshScopes: []string{"positions", "account", "orders", "workspace_summary"},
			Payload:       tradeRes,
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
		return nil, execErr
	}
	storedRes, _ := finalRow.DecodeResult()
	msg := formatConfirmSuccess(finalRow.ActionKind, effLang, false)
	if finalRow.ActionKind == nofxiagent.ProposalActionTradeExecute && storedRes.Stage == "pending_verification" {
		msg = labelOr("交易结果待核：已核对真实委托与持仓，未盲目重发，不代表已成交。", "Trade outcome is pending verification; orders and positions were checked and not resent.", effLang)
	}
	if stopResp != nil {
		extra := []string{}
		if stopResp.Warning != "" {
			extra = append(extra, stopResp.Warning)
		}
		msg = FormatStopOutcome(stopResp.OperationID, stopTID, stopResp.Status, stopResp.Reason, stopResp.CancelItems, effLang, extra)
	}
	res := &nofxiagent.ProposalExecutionResult{
		ProposalID:       finalRow.ID,
		Status:           nofxiagent.ProposalStatusConfirmed,
		ActionKind:       finalRow.ActionKind,
		Option:           resolvedOption,
		Message:          msg,
		Result:           storedRes.Payload,
		RefreshScopes:    storedRes.RefreshScopes,
		OperationID:      storedRes.OperationID,
		Stage:            storedRes.Stage,
		ProcessedAt:      storedRes.ProcessedAt,
		AlreadyProcessed: false,
	}
	return &ConfirmOutcome{
		Result:      res,
		StopOp:      stopResp,
		IsGridStop:  isGridStop,
		TraderID:    stopTID,
		DisplayText: msg,
	}, nil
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
func (a *Agent) CancelProposal(ctx context.Context, callerUserID string, callerChatID int64, proposalID, lang string, auth TelegramCardAuth) (*nofxiagent.ProposalExecutionResult, error) {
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
	effLang := normLang(lang)
	if strings.TrimSpace(lang) == "" {
		effLang = normLang(cancelled.Lang)
	}
	msg := labelOr("已取消该操作，未执行任何修改，零撤单。", "Action cancelled. No changes were made and zero order cancellations were sent.", effLang)
	return &nofxiagent.ProposalExecutionResult{
		ProposalID:    cancelled.ID,
		Status:        nofxiagent.ProposalStatusCancelled,
		ActionKind:    cancelled.ActionKind,
		Option:        nofxiagent.ProposalOptionCancel,
		Message:       msg,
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

func shortOptionCode(option string) string {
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
		return ""
	}
}

// FormatProposalCard renders a confirmation card for Telegram text messages.
func FormatProposalCard(card nofxiagent.ActionProposal, lang string) string {
	en := isEnglish(lang)
	var b strings.Builder
	b.WriteString(card.Title + "\n")
	if card.Summary != "" {
		b.WriteString(card.Summary + "\n")
	}
	if card.DataReliability != "" {
		if en {
			fmt.Fprintf(&b, "\nData reliability: %s\n", card.DataReliability)
		} else {
			fmt.Fprintf(&b, "\n数据可靠性：%s\n", card.DataReliability)
		}
	}
	if card.Risk != "" {
		if en {
			fmt.Fprintf(&b, "Risk level: %s\n", card.Risk)
		} else {
			fmt.Fprintf(&b, "风险等级：%s\n", card.Risk)
		}
	}
	if len(card.Diff) > 0 {
		if en {
			b.WriteString("\nChanges:\n")
		} else {
			b.WriteString("\n变更明细：\n")
		}
		for _, d := range card.Diff {
			fmt.Fprintf(&b, "- %s: %s -> %s\n", d.Label, d.Before, d.After)
		}
	}
	if len(card.AffectedTraders) > 0 {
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
	for _, w := range card.Warnings {
		fmt.Fprintf(&b, "\n⚠️ %s", w)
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
	return []nofxiagent.ProposalOption{
		{Key: nofxiagent.ProposalOptionConfirm, Label: labelOr("确认执行", "Confirm", lang), Style: style},
		{Key: nofxiagent.ProposalOptionCancel, Label: labelOr("取消", "Cancel", lang), Style: "secondary"},
	}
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
