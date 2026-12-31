package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nofx/kernel"
	"nofx/store"
)

// ProjectProposalWire is the single shared v2 wire projection for action
// proposals across Web HTTP, SSE/session, Telegram and internal helpers. It
// parses only structured fields, applies all-status result allowlist and A9
// ownership/visibility checks, and returns an error on corrupt stored JSON so
// session endpoints fail non-2xx instead of returning fake empty lists.
func ProjectProposalWire(st *store.Store, row *store.ActionProposal, viewerUserID string) (ActionProposal, error) {
	if row == nil {
		return ActionProposal{}, ErrProposalNotFound
	}
	diff, err := parseProposalDiffJSON(row.Diff)
	if err != nil {
		return ActionProposal{}, err
	}
	warnings, err := parseProposalWarningsJSON(row.Warnings)
	if err != nil {
		return ActionProposal{}, err
	}
	if row.Status != store.ProposalStatusPending {
		// Draft-time occupancy/mutex hints describe state at draft time; resolved
		// cards express outcome via status/code/params without stale occupant names.
		filtered := make([]ProposalWarning, 0, len(warnings))
		for _, w := range warnings {
			if w.Code == "account_occupied_running" || w.Code == "account_occupied_opaque" || w.Code == "account_start_card_mutex" {
				continue
			}
			filtered = append(filtered, w)
		}
		warnings = filtered
	}
	options, err := parseProposalOptionsJSON(row.Options)
	if err != nil {
		return ActionProposal{}, err
	}
	affected := []ProposalAffectedTrader{}
	if strings.TrimSpace(row.AffectedSet) != "" {
		if err := json.Unmarshal([]byte(row.AffectedSet), &affected); err != nil {
			return ActionProposal{}, fmt.Errorf("decode proposal affected set: %w", err)
		}
	}
	if viewerUserID == "" {
		viewerUserID = row.UserID
	}
	var storedResult store.ProposalResult
	if strings.TrimSpace(row.Result) != "" {
		dec, err := row.DecodeResult()
		if err != nil {
			return ActionProposal{}, err
		}
		storedResult = dec
	}
	code, params := store.ProposalCodeAndParams(row.Status, storedResult, viewerUserID)
	if params == nil {
		params = map[string]any{}
	}
	if code != "" {
		// A9 visibility re-check on the occupant trader record when stored.
		if _, hasName := params["occupant_name"]; hasName && st != nil {
			p := storedResult.Payload
			occTraderID, _ := p["occupant_trader_id"].(string)
			ownerID, _ := p["occupant_owner_user_id"].(string)
			if strings.TrimSpace(occTraderID) != "" {
				tr, tErr := st.Trader().GetByID(strings.TrimSpace(occTraderID))
				if tErr != nil || tr == nil || tr.UserID != ownerID || ownerID != viewerUserID {
					delete(params, "occupant_name")
				}
			}
		}
	}
	// Presentation-only account labels keyed by trader ID. Ownership is checked
	// for both viewer and row owner so cross-user viewers never receive labels.
	// Kept off ProposalAffectedTrader so AffectedSet/stale identity is unchanged.
	var accountContexts map[string]ProposalAccountContext
	if st != nil && viewerUserID != "" && row.UserID != "" {
		var candidateIDs []string
		seenCandidates := map[string]bool{}
		addCandidate := func(id string) {
			id = strings.TrimSpace(id)
			if id == "" || seenCandidates[id] {
				return
			}
			seenCandidates[id] = true
			candidateIDs = append(candidateIDs, id)
		}
		for _, item := range affected {
			addCandidate(item.TraderID)
		}
		if row.ObjectType == "trader" {
			addCandidate(row.ObjectID)
		}
		for _, id := range candidateIDs {
			tr, tErr := st.Trader().GetByID(id)
			if tErr != nil || tr == nil || tr.UserID == "" || tr.UserID != viewerUserID || tr.UserID != row.UserID {
				continue
			}
			exch, eErr := st.Exchange().GetByID(tr.UserID, tr.ExchangeID)
			if eErr != nil || exch == nil {
				continue
			}
			label := strings.TrimSpace(exch.DisplayName(""))
			if label == "" {
				continue
			}
			if r := []rune(label); len(r) > 120 {
				label = strings.TrimSpace(string(r[:120]))
			}
			if label == "" {
				continue
			}
			if accountContexts == nil {
				accountContexts = map[string]ProposalAccountContext{}
			}
			accountContexts[id] = ProposalAccountContext{AccountLabel: label, Testnet: exch.Testnet}
		}
	}
	card := ActionProposal{
		ProposalID:        row.ID,
		ActionKind:        row.ActionKind,
		TargetName:        strings.TrimSpace(row.TargetName),
		Diff:              diff,
		AffectedTraders:   affected,
		Warnings:          warnings,
		Options:           options,
		ExpiresAt:         time.UnixMilli(row.ExpiresAt).UTC(),
		CreatedAt:         time.UnixMilli(row.CreatedAt).UTC(),
		Status:            ProposalStatus(row.Status),
		Channel:           row.Channel,
		SessionGeneration: row.SessionGeneration,
		TaskID:            row.TaskID,
		ObjectType:        row.ObjectType,
		ObjectID:          row.ObjectID,
		ObjectVersion:     row.ObjectVersion,
		Risk:              row.Risk,
		Code:              code,
		Params:            params,
		Result:            store.ProjectSafeProposalResultMap(storedResult),
	}
	card.AccountContexts = accountContexts
	return card, nil
}

func (a *Agent) projectProposalRow(row *store.ActionProposal) (ActionProposal, error) {
	viewer := ""
	if row != nil {
		viewer = row.UserID
	}
	return ProjectProposalWire(a.store, row, viewer)
}

func parseProposalDiffJSON(raw string) ([]ProposalDiffItem, error) {
	out := []ProposalDiffItem{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("decode proposal diff: %w", err)
	}
	for _, item := range items {
		field := strings.TrimSpace(jsonString(item["field"]))
		if field == "" {
			continue
		}
		d := ProposalDiffItem{
			Field:  field,
			Before: jsonString(item["before"]),
			After:  jsonString(item["after"]),
			Unit:   jsonString(item["unit"]),
		}
		out = append(out, d)
	}
	return out, nil
}

func parseProposalWarningsJSON(raw string) ([]ProposalWarning, error) {
	out := []ProposalWarning{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &raws); err != nil {
		return nil, fmt.Errorf("decode proposal warnings: %w", err)
	}
	seen := map[string]bool{}
	for _, r := range raws {
		trimmed := strings.TrimSpace(string(r))
		if trimmed == "" || strings.HasPrefix(trimmed, `"`) {
			// Legacy free-text strings are never emitted on v2 wire cards.
			continue
		}
		var item struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(r, &item); err != nil {
			continue
		}
		code := strings.TrimSpace(item.Code)
		if code == "" {
			continue
		}
		params := store.SanitizeSafeParamsMap(item.Params)
		key := code + "\x00" + marshalStableParams(params)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ProposalWarning{Code: code, Params: params})
	}
	return out, nil
}

func parseProposalOptionsJSON(raw string) ([]ProposalOption, error) {
	out := []ProposalOption{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, fmt.Errorf("decode proposal options: %w", err)
	}
	for _, item := range items {
		key := strings.TrimSpace(jsonString(item["key"]))
		if key == "" {
			continue
		}
		opt := ProposalOption{Key: key}
		style := strings.ToLower(strings.TrimSpace(jsonString(item["style"])))
		switch style {
		case "primary", "danger", "secondary":
			opt.Style = style
		}
		if t := strings.TrimSpace(jsonString(item["target_trader_id"])); t != "" {
			opt.TargetTraderID = t
		}
		if t := strings.TrimSpace(jsonString(item["target_trader_name"])); t != "" {
			opt.TargetTraderName = t
		}
		out = append(out, opt)
	}
	return out, nil
}

func jsonString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case float64:
		return fmt.Sprintf("%g", val)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case json.Number:
		return val.String()
	default:
		return ""
	}
}

func marshalStableParams(m map[string]any) string {
	raw, _ := json.Marshal(m)
	return string(raw)
}

func dedupeProposalWarnings(items []ProposalWarning) []ProposalWarning {
	out := make([]ProposalWarning, 0, len(items))
	seen := map[string]bool{}
	for _, w := range items {
		code := strings.TrimSpace(w.Code)
		if code == "" {
			continue
		}
		params := store.SanitizeSafeParamsMap(w.Params)
		key := code + "\x00" + marshalStableParams(params)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ProposalWarning{Code: code, Params: params})
	}
	return out
}

// ProposalFailureWireInfo extracts structured failure data for HTTP and
// Telegram renderers without exposing unexported error fields or raw causes.
func ProposalFailureWireInfo(err error) (code string, params map[string]any, card *ActionProposal, httpStatus int, operationID string, ok bool) {
	var rf *proposalRuntimeFailure
	if !errors.As(err, &rf) || rf == nil {
		return "", nil, nil, 0, "", false
	}
	code = rf.Code
	if code == "" {
		code = "PROPOSAL_EXECUTION_FAILED"
	}
	if rf.Card != nil {
		if rf.Card.Code != "" {
			code = rf.Card.Code
		}
		params = store.SanitizeSafeParamsMap(rf.Card.Params)
		for k, v := range rf.Card.Result {
			if k == "operation_id" {
				if s, ok := v.(string); ok {
					operationID = s
				}
			}
		}
	}
	if params == nil {
		params = store.SanitizeSafeParamsMap(rf.Params)
	}
	httpStatus = rf.HTTPStatus
	if httpStatus <= 0 {
		httpStatus = 500
	}
	return code, params, rf.Card, httpStatus, operationID, true
}

// RenderProposalTitle renders localized card title from action kind and target
// business name only (no UUIDs, no stored title column).
func RenderProposalTitle(actionKind, targetName string, large bool, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	name := strings.TrimSpace(targetName)
	if name == "" {
		if en {
			name = "Not recorded"
		} else {
			name = "未记录"
		}
	}
	if en {
		switch actionKind {
		case ProposalActionStrategyCreate:
			return "Confirm creating strategy: " + name
		case ProposalActionStrategyUpdate:
			return "Confirm updating strategy: " + name
		case ProposalActionStrategyDelete:
			return "Confirm deleting strategy: " + name
		case ProposalActionTraderCreate:
			return "Confirm creating trader (stopped by default): " + name
		case ProposalActionTraderUpdate:
			return "Confirm updating trader: " + name
		case ProposalActionTraderStart:
			return "Confirm starting trader: " + name
		case ProposalActionTraderStop:
			return "Confirm stopping trader: " + name
		case ProposalActionTraderDelete:
			return "Confirm deleting trader: " + name
		case ProposalActionTradeExecute:
			if large {
				return "Confirm large trade: " + name
			}
			return "Confirm trade: " + name
		default:
			return "Confirm action: " + name
		}
	}
	switch actionKind {
	case ProposalActionStrategyCreate:
		return "确认创建策略「" + name + "」"
	case ProposalActionStrategyUpdate:
		return "确认修改策略「" + name + "」"
	case ProposalActionStrategyDelete:
		return "确认删除策略「" + name + "」"
	case ProposalActionTraderCreate:
		return "确认创建交易员「" + name + "」（默认停止）"
	case ProposalActionTraderUpdate:
		return "确认修改交易员「" + name + "」"
	case ProposalActionTraderStart:
		return "确认启动交易员「" + name + "」"
	case ProposalActionTraderStop:
		return "确认停止交易员「" + name + "」"
	case ProposalActionTraderDelete:
		return "确认删除交易员「" + name + "」"
	case ProposalActionTradeExecute:
		if large {
			return "确认大额交易 " + name
		}
		return "确认交易 " + name
	default:
		return "确认操作「" + name + "」"
	}
}

func paramString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	return strings.TrimSpace(jsonString(params[key]))
}

// RenderProposalCodeText renders a localized business reason from a structured
// code and safe params. It never emits stop-occupant instructions or raw errors.
func RenderProposalCodeText(code string, params map[string]any, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	occName := paramString(params, "occupant_name")
	withPos := false
	if params != nil {
		withPos, _ = params["with_positions"].(bool)
	}
	reasonKey := paramString(params, "reason_key")
	safeReason := paramString(params, "safe_reason")

	if code == "ACCOUNT_BUSY" {
		if occName != "" {
			if withPos {
				if en {
					return fmt.Sprintf("This exchange account is currently run autonomously by %q and has open positions requiring handover review. Only one trader may run on an account; nothing new was started.", occName)
				}
				return fmt.Sprintf("该交易所账户当前由「%s」自主运行且账户存在持仓需交接核对，同一账户只能运行一名交易员；本次启动未生效。", occName)
			}
			if en {
				return fmt.Sprintf("This exchange account is currently occupied by %q. Only one trader may run on an account; nothing new was started and no occupant was stopped.", occName)
			}
			return fmt.Sprintf("该交易所账户当前由「%s」占用，同一账户同时只能运行一名交易员；本次启动未生效，未停止任何占用方。", occName)
		}
		if en {
			return "This exchange account is currently in use by another occupant. Only one trader may run on an account; nothing new was started and no occupant was stopped."
		}
		return "该交易所账户当前被其他占用方使用，同一账户只能运行一名交易员；本次启动未生效，未停止任何占用方。"
	}

	if code == "delivery_unconfirmed" {
		if en {
			return "Card delivery was not confirmed and no action took effect. Please request a new card."
		}
		return "卡片投递未确认，本次操作未生效，请重新发起新卡。"
	}

	if rkText := renderReasonKeyText(reasonKey, params, lang); rkText != "" {
		return rkText
	}

	type pair struct{ zh, en string }
	table := map[string]pair{
		"HANDOVER_REQUIRED":            {"该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。", "This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started."},
		"ACCOUNT_HANDOFF_REQUIRED":     {"该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。", "This exchange account is assigned to another environment. Complete explicit handoff there before starting here."},
		"ACCOUNT_IDENTITY_UNVERIFIED":  {"暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。", "The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again."},
		"ACCOUNT_IDENTITY_UNSUPPORTED": {"该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。", "This exchange adapter cannot prove account identity, so autonomous start is unavailable."},
		"ACCOUNT_LOCK_UNAVAILABLE":     {"账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。", "The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later."},
		"ACCOUNT_STATE_UNAVAILABLE":    {"暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。", "Account positions and state could not be checked right now, so autonomous start was refused. Try again later."},
		"PROPOSAL_ALREADY_RESOLVED":    {"该提案已处理或正在处理中，不能重复操作。", "This proposal has already been resolved or is executing."},
		"PROPOSAL_EXPIRED":             {"该提案已过期，请重新发起。", "This proposal has expired. Please propose again."},
		"PROPOSAL_STALE":               {"提案绑定的对象、版本或会话已变化，请核对最新卡片后重新授权。", "Proposal target, version or session changed. Review the refreshed card and confirm again."},
		"PROPOSAL_INVALID_OPTION":      {"确认选项无效或不在原卡可选项内。", "Invalid proposal option for this card."},
		"PROPOSAL_VALIDATION_FAILED":   {"请求参数不合法或包含该操作不接受的字段。", "Invalid request parameters for this action."},
		"PROPOSAL_NOT_FOUND":           {"未找到该提案或无权在当前渠道访问，请重新发起。", "Proposal not found or not accessible on this channel. Please propose again."},
		"PROPOSAL_FORBIDDEN":           {"当前账号无权执行该提案。", "This account is not permitted to execute this proposal."},
		"PROPOSAL_TARGET_REQUIRED":     {"请通过具体原卡上的确认或取消按钮操作，不支持单独文字确认。", "Use the confirm or cancel buttons on a specific proposal card."},
		"POSITION_REF_STALE":           {"目标持仓已变化（版本已更新），请重新绑定最新仓位后再提交。", "Target position changed; rebind to the current position revision before submitting."},
		"PROPOSAL_EXECUTION_FAILED":    {"操作执行失败，本次操作未生效。请核对当前状态后再重试。", "Action execution failed and did not take effect. Check current state before retrying."},
		"PROPOSAL_INTERNAL_ERROR":      {"处理提案时出现内部错误，本次操作未确认生效。", "An internal error occurred while processing the proposal; the action is not confirmed as effective."},
	}
	if t, ok := table[code]; ok {
		if en {
			return t.en
		}
		return t.zh
	}
	if safeReason != "" {
		return safeReason
	}
	if en {
		return "The action could not be completed as requested. Check the current state before trying again."
	}
	return "本次操作未完成，未确认生效。请核对当前状态后再重试。"
}

func renderReasonKeyText(rk string, params map[string]any, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	safeReason := paramString(params, "safe_reason")
	switch rk {
	case "model_disabled":
		if en {
			return "The bound AI model is disabled, so start did not take effect. Enable the model first and propose start again."
		}
		return "绑定的 AI 模型当前已停用，启动未生效；请先启用模型后重新发起启动。"
	case "exchange_disabled":
		if en {
			return "The bound exchange configuration is missing or disabled, so start did not take effect."
		}
		return "绑定的交易所配置不存在或未启用，启动未生效；请检查交易所配置。"
	case "token_over_limit":
		if en {
			return "Start pre-check exceeded the model context budget; nothing was started."
		}
		return "启动预检超出模型上下文容量限制，本次启动未生效；请检查策略提示词或模型配置。"
	case "not_sent":
		if en {
			msg := "The trade was not sent because the pre-send check failed."
			if safeReason != "" {
				msg += " Reason: " + safeReason
			}
			return msg
		}
		msg := "提交前校验未通过，交易未发送。"
		if safeReason != "" {
			msg += " 原因：" + safeReason
		}
		return msg
	case "loss_at_stop_cap":
		if en {
			msg := "The trade was not executed."
			if safeReason != "" {
				msg += " Reason: " + safeReason
			}
			return msg
		}
		msg := "交易执行失败。"
		if safeReason != "" {
			msg += " 原因：" + safeReason
		}
		return msg
	case "trade_failed":
		if en {
			return "The trade was not executed."
		}
		return "交易执行失败。"
	case "trade_cancelled":
		if en {
			return "The trade was cancelled before execution."
		}
		return "交易在执行前已取消，未发送新订单。"
	case "start_failed":
		if en {
			return "Starting the trader failed and nothing was started. Check model, account and backend state, or ask NOFXi to prepare a new start card."
		}
		return "启动交易员失败，本次启动未生效。请检查模型、账户配置与后端运行状态后重试。"
	case "handover_required":
		if en {
			return "This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started."
		}
		return "该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。"
	case "account_handoff_required":
		if en {
			return "This exchange account is assigned to another environment. Complete explicit handoff there before starting here."
		}
		return "该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。"
	case "identity_unverified":
		if en {
			return "The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again."
		}
		return "暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。"
	case "identity_unsupported":
		if en {
			return "This exchange adapter cannot prove account identity, so autonomous start is unavailable."
		}
		return "该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。"
	case "lock_unavailable":
		if en {
			return "The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later."
		}
		return "账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。"
	case "state_unavailable":
		if en {
			return "Account positions and state could not be checked right now, so autonomous start was refused. Try again later."
		}
		return "暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。"
	}
	return ""
}

// FormatProposalResultText renders a ProposalExecutionResult in lang from
// structured fields (never from a stored localized message).
func FormatProposalResultText(res ProposalExecutionResult, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	if res.Status == ProposalStatusFailed {
		return proposalFailedViewReason(res.ActionKind, res.Stage, res.Code, res.Params, res.Result, lang)
	}
	if res.ActionKind == ProposalActionTradeExecute {
		if res.Stage != "" {
			pl := map[string]any{}
			if sr := paramString(res.Params, "safe_reason"); sr != "" {
				pl["safe_reason"] = sr
			}
			msg := tradeProposalMessage(lang, res.Stage, pl, false)
			if res.Stage == "close_incomplete" {
				if rq := remainingQtyText(res.Result); rq != "" {
					if en {
						msg += " Remaining quantity: " + rq
					} else {
						msg += " 剩余数量：" + rq
					}
				}
			}
			return msg
		}
	}
	switch res.Status {
	case ProposalStatusConfirmed:
		msg := confirmedProposalMessage(res.ActionKind, lang)
		if msg != "" {
			return msg
		}
	case ProposalStatusCancelled:
		if en {
			return "Action cancelled. No changes were made and zero order cancellations were sent."
		}
		return "已取消该操作，未执行任何修改，零撤单。"
	case ProposalStatusExecuting:
		if en {
			return "The action is executing; check its result shortly."
		}
		return "操作正在执行中，请稍后核对结果。"
	case ProposalStatusExpired:
		return RenderProposalCodeText("PROPOSAL_EXPIRED", nil, lang)
	case ProposalStatusSuperseded:
		return RenderProposalCodeText("PROPOSAL_ALREADY_RESOLVED", nil, lang)
	case ProposalStatusPending:
		if en {
			return "Awaiting confirmation on this card."
		}
		return "等待在原卡上确认。"
	}
	if res.Code != "" {
		return RenderProposalCodeText(res.Code, res.Params, lang)
	}
	if en {
		return "Action status: " + RenderProposalStageText(string(res.Status), lang)
	}
	return "当前状态：" + RenderProposalStageText(string(res.Status), lang)
}

func FormatProposalResultTextPtr(res *ProposalExecutionResult, lang string) string {
	if res == nil {
		return ""
	}
	return FormatProposalResultText(*res, lang)
}

func proposalFailedViewReason(actionKind, stage, code string, params map[string]any, payload map[string]any, lang string) string {
	lang = normalizeProposalLang(lang)
	if code == "" {
		code = "PROPOSAL_EXECUTION_FAILED"
	}
	rk := paramString(params, "reason_key")
	sr := paramString(params, "safe_reason")
	if code == "PROPOSAL_EXECUTION_FAILED" && rk == "" && sr == "" && payload != nil {
		if s, ok := payload["error"].(string); ok && strings.TrimSpace(s) != "" {
			return truncateRunes(strings.TrimSpace(s), 240)
		}
	}
	if isTradeProposalStage(actionKind, stage) {
		if stage == "" {
			stage = store.IntentStageFailed
		}
		return RenderTradeStageText(lang, stage, params)
	}
	return RenderProposalCodeText(code, params, lang)
}

// RenderCardReasonText renders a v2 card's structured code/params/stage reason in
// the requested language for channels and tests (never frozen strings).
func RenderCardReasonText(card ActionProposal, lang string) string {
	if card.Code == "" {
		return ""
	}
	stage := ""
	if card.Result != nil {
		stage, _ = card.Result["stage"].(string)
	}
	if isTradeProposalStage(card.ActionKind, stage) {
		if stage == "" {
			if paramString(card.Params, "reason_key") == "not_sent" {
				stage = store.IntentStageNotSent
			} else {
				stage = store.IntentStageFailed
			}
		}
		pl := map[string]any{}
		if sr := paramString(card.Params, "safe_reason"); sr != "" {
			pl["safe_reason"] = sr
		}
		msg := tradeProposalMessage(lang, stage, pl, false)
		if stage == "close_incomplete" {
			if rq := remainingQtyText(card.Result); rq != "" {
				if normalizeProposalLang(lang) == "en" {
					msg += " Remaining quantity: " + rq
				} else {
					msg += " 剩余数量：" + rq
				}
			}
		}
		return msg
	}
	return RenderProposalCodeText(card.Code, card.Params, lang)
}

// RenderTradeStageText renders a localized trade outcome message for a real
// execution stage with safe params (safe_reason only, never raw adapter text).
func RenderTradeStageText(lang, stage string, params map[string]any) string {
	pl := map[string]any{}
	if sr := paramString(params, "safe_reason"); sr != "" {
		pl["safe_reason"] = sr
	}
	return tradeProposalMessage(normalizeProposalLang(lang), stage, pl, false)
}

func remainingQtyText(m map[string]any) string {
	if m == nil {
		return ""
	}
	if v, ok := m["remaining_quantity"]; ok {
		if s := strings.TrimSpace(jsonString(v)); s != "" {
			return s
		}
	}
	if sub, ok := m["remaining"].(map[string]any); ok {
		if s := strings.TrimSpace(jsonString(sub["remaining_quantity"])); s != "" {
			return s
		}
	}
	return ""
}

func orderIDsParamText(p map[string]any) string {
	if p == nil {
		return ""
	}
	switch arr := p["order_ids"].(type) {
	case []string:
		return strings.Join(arr, ", ")
	case []any:
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// ProposalOptionLabel renders localized button labels from option key (no stored label).
func ProposalOptionLabel(opt ProposalOption, lang string, affectedCount int) string {
	en := normalizeProposalLang(lang) == "en"
	switch opt.Key {
	case ProposalOptionConfirm:
		if en {
			return "Confirm"
		}
		return "确认执行"
	case ProposalOptionConfirmLarge:
		if en {
			return "Confirm large trade"
		}
		return "确认大额执行"
	case ProposalOptionApplyShared:
		if en {
			return fmt.Sprintf("Apply to all %d traders", affectedCount)
		}
		return fmt.Sprintf("全部修改（影响 %d 个交易员）", affectedCount)
	case ProposalOptionForkForTrader:
		name := strings.TrimSpace(opt.TargetTraderName)
		if name != "" {
			if en {
				return "Fork independent strategy for " + name
			}
			return "复制独立策略仅改「" + name + "」"
		}
		if en {
			return "Fork independent strategy"
		}
		return "复制独立策略"
	case ProposalOptionCancel:
		if en {
			return "Cancel"
		}
		return "取消"
	default:
		if en {
			return "Action"
		}
		return "操作"
	}
}

func isTradeProposalStage(actionKind, stage string) bool {
	if actionKind == ProposalActionTradeExecute {
		return true
	}
	switch stage {
	case store.IntentStageNotSent, "pending_verification", "close_incomplete", "protection_unverified", "protection_unprotected":
		return true
	}
	return false
}

func RenderProposalStageText(stage, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	m := map[string][2]string{
		"prepared":               {"已准备未发送", "Prepared, not sent"},
		"dispatching":            {"正在提交交易所", "Dispatching"},
		"not_sent":               {"未发出", "Not sent"},
		"pending_verification":   {"结果待核（未重发）", "Pending verification (not resent)"},
		"close_incomplete":       {"已受理未平完", "Close accepted, incomplete"},
		"protection_unverified":  {"保护待核", "Protection unverified"},
		"protection_unprotected": {"保护不足", "Protection insufficient"},
		"sent":                   {"已提交", "Submitted"},
		"confirmed":              {"已成交", "Filled"},
		"committed":              {"已生效", "Committed"},
		"saved":                  {"已保存", "Saved"},
		"created":                {"已创建", "Created"},
		"forked":                 {"已复制独立策略", "Forked"},
		"running":                {"运行中", "Running"},
		"failed":                 {"失败", "Failed"},
		"cancelled":              {"已取消", "Cancelled"},
		"expired":                {"已过期", "Expired"},
		"superseded":             {"已失效", "Superseded"},
		"pending":                {"待确认", "Pending"},
		"executing":              {"执行中", "Executing"},
	}
	if v, ok := m[stage]; ok {
		if en {
			return v[1]
		}
		return v[0]
	}
	if en {
		return "Unrecorded stage"
	}
	return "未记录阶段"
}

func RenderProposalDiffFieldLabel(field, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	lookup := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(field), "ai_config."), "grid_config.")
	manual := map[string][2]string{
		"account":                       {"交易账户", "Account"},
		"action":                        {"动作", "Action"},
		"symbol":                        {"合约", "Symbol"},
		"position_side":                 {"持仓方向", "Position side"},
		"position_quantity":             {"原仓数量", "Position quantity"},
		"revision":                      {"持仓修订", "Position revision"},
		"quantity":                      {"数量", "Quantity"},
		"notional":                      {"预估名义金额", "Estimated notional"},
		"leverage":                      {"杠杆", "Leverage"},
		"equity":                        {"账户权益", "Account equity"},
		"risk_source":                   {"风控口径", "Risk basis"},
		"stop_loss":                     {"止损价", "Stop loss"},
		"take_profit":                   {"止盈价", "Take profit"},
		"target_price":                  {"目标触发价", "Target trigger price"},
		"observed_take_profit_price":    {"已观测止盈价", "Observed take-profit price"},
		"observed_take_profit_quantity": {"已观测止盈覆盖量", "Observed TP covered qty"},
		"observed_stop_loss_price":      {"已观测止损价", "Observed stop-loss price"},
		"environment":                   {"交易环境", "Environment"},
		"protection_impact":             {"保护单替换影响", "Protection impact"},
		"trailing_offset_pct":           {"追踪回调比例", "Trailing callback"},
		"trailing_activation_price":     {"追踪激活价", "Trailing activation"},
		"max_loss_at_stop":              {"止损最大亏损", "Max loss at stop"},
		"est_liq_price":                 {"估算强平价", "Est. liquidation price"},
		"strategy_version":              {"策略版本", "Strategy version"},
		"is_running":                    {"运行状态", "Status"},
		"desired_state":                 {"运行状态", "Desired state"},
		"config":                        {"策略配置", "Strategy config"},
		"trader":                        {"交易员", "Trader"},
		"strategy":                      {"策略", "Strategy"},
		"name":                          {"名称", "Name"},
		"initial_balance":               {"初始余额", "Initial balance"},
		"is_cross_margin":               {"保证金模式", "Margin mode"},
		"scan_interval_minutes":         {"扫描间隔", "Scan interval"},
		"ai_model_id":                   {"绑定模型", "AI model"},
		"exchange_id":                   {"绑定交易所", "Exchange"},
		"strategy_id":                   {"绑定策略", "Strategy"},
		"description":                   {"描述", "Description"},
		"strategy_type":                 {"策略类型", "Strategy type"},
	}
	if v, ok := manual[field]; ok {
		if en {
			return v[1]
		}
		return v[0]
	}
	if m := strategyDiffLabelsZh; en {
		m = strategyDiffLabelsEn
		if v, ok := m[lookup]; ok {
			return v
		}
	} else if v, ok := m[lookup]; ok {
		return v
	}
	if en {
		return "Setting"
	}
	return "配置项"
}

func RenderProposalDiffValue(field, val, unit, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	v := strings.TrimSpace(val)
	if v == "" {
		if en {
			return "Not recorded"
		}
		return "未记录"
	}
	labels := map[string][2]string{
		"stopped":                             {"已停止", "stopped"},
		"running":                             {"运行中", "running"},
		"testnet":                             {"模拟/测试网", "testnet"},
		"live":                                {"实盘", "live"},
		"cross":                               {"全仓", "Cross"},
		"isolated":                            {"逐仓", "Isolated"},
		"ai_trading":                          {"AI 自主交易", "AI trading"},
		"grid_trading":                        {"网格交易", "Grid trading"},
		"modified":                            {"已修改配置项", "Updated fields"},
		"long":                                {"做多", "Long"},
		"short":                               {"做空", "Short"},
		"true":                                {"是", "Yes"},
		"false":                               {"否", "No"},
		"deleted":                             {"已删除", "Deleted"},
		"default":                             {"默认风控与硬限额", "Default risk limits"},
		"running_trader":                      {"运行中交易员风控", "Running trader limits"},
		"cancel_all_partial_and_replace_full": {"先撤部分保护单再按全仓替换", "Cancel partial protection orders first, then replace at full position size"},
		"open_long":                           {"开多", "Open long"},
		"open_short":                          {"开空", "Open short"},
		"close_long":                          {"平多", "Close long"},
		"close_short":                         {"平空", "Close short"},
		"close_all":                           {"全部平仓", "Close all"},
		"close_long_partial":                  {"部分平多", "Partial close long"},
		"close_short_partial":                 {"部分平空", "Partial close short"},
		"update_stop_loss":                    {"调整止损", "Update stop loss"},
		"update_take_profit":                  {"调整止盈", "Update take profit"},
		"set_trailing_stop":                   {"设置追踪止损", "Set trailing stop"},
		"cancel_trailing_stop":                {"取消追踪止损", "Cancel trailing stop"},
	}
	if field == "is_cross_margin" {
		if v == "true" {
			if en {
				v = "cross"
			} else {
				return "全仓"
			}
		} else if v == "false" {
			if en {
				v = "isolated"
			} else {
				return "逐仓"
			}
		}
	}
	translatePart := func(part string) string {
		if l, ok := labels[part]; ok {
			if en {
				return l[1]
			}
			return l[0]
		}
		return part
	}
	out := translatePart(v)
	if strings.Contains(v, " · ") {
		parts := strings.Split(v, " · ")
		for i := range parts {
			parts[i] = translatePart(strings.TrimSpace(parts[i]))
		}
		out = strings.Join(parts, " · ")
	}
	if u := strings.TrimSpace(unit); u != "" {
		if u == "min" && !en {
			out += " 分钟"
		} else {
			out += " " + u
		}
	}
	return out
}

func RenderProposalWarning(w ProposalWarning, lang string) string {
	en := normalizeProposalLang(lang) == "en"
	p := w.Params
	occ := paramString(p, "occupant_name")
	other := paramString(p, "other_trader_name")
	count := paramString(p, "count")
	notional := paramString(p, "notional")
	tname := paramString(p, "trader_name")
	switch w.Code {
	case "account_occupied_running":
		if en {
			return fmt.Sprintf("Trader %q is currently occupying this exchange account. Only one trader may run on the same account.", occ)
		}
		return fmt.Sprintf("交易员「%s」正在占用该交易所账户，同一账户只能运行一名交易员。", occ)
	case "account_occupied_opaque":
		if en {
			return "This exchange account is currently occupied. Only one trader may run per account; starting while occupied is refused and never stops the occupant."
		}
		return "该交易所账户当前已被占用，同一账户只能运行一名交易员；占用期间确认启动会被拒绝且不会停止占用方。"
	case "account_start_card_mutex":
		if en {
			return fmt.Sprintf("Another pending start card for %q targets the same account. Only one of these start cards can run; confirm at most one.", other)
		}
		return fmt.Sprintf("同一账户已有「%s」的待确认启动卡，同一账户只能运行一名交易员；这些同账户启动卡互斥，只能确认其一。", other)
	case "initial_balance_reset":
		if en {
			return "Rebinding the exchange resets the initial balance, which is re-derived from the new account."
		}
		return "换绑交易所将重置初始余额，并按新账户重新计算。"
	case "strategy_shared_scope":
		if en {
			return fmt.Sprintf("This strategy is shared by %s traders; applying to all updates every bound trader.", count)
		}
		return fmt.Sprintf("该策略被 %s 个交易员共用，全部修改会同步影响所有绑定交易员。", count)
	case "strategy_running_version_hold":
		if en {
			return fmt.Sprintf("Trader %q is running and keeps its current strategy version until its next explicit start.", tname)
		}
		return fmt.Sprintf("交易员「%s」正在运行，本次保存不影响当前运行版本，将在下次主动启动时生效。", tname)
	case "trader_running_reload":
		if en {
			return fmt.Sprintf("Trader %q is running and will reload the new configuration after confirmation.", tname)
		}
		return fmt.Sprintf("交易员「%s」正在运行，确认后将重载配置。", tname)
	case "large_order_review":
		if en {
			return "Large-order review triggered (estimated notional " + notional + " USDT); explicit large confirmation is required."
		}
		return "已触发大额复核（预估名义 " + notional + " USDT），需明确选择大额确认。"
	case "manual_protection_tag":
		tag := paramString(p, "tag")
		if en {
			return "Protected manual open uses order tag " + tag + "; stop-loss and take-profit are verified after fill."
		}
		return "受保护手动开仓使用订单备注 " + tag + "，成交后核对止损止盈。"
	case "protection_replace_full":
		if en {
			return "Existing partial protection orders will be cancelled first and replaced with full-position protection orders."
		}
		return "已有部分保护单将先撤销，再按全仓数量放置替换保护单。"
	case "strategy_clamp_field":
		field := RenderProposalDiffFieldLabel(paramString(p, "field"), lang)
		if en {
			return fmt.Sprintf("%s clamped from %s to %s.", field, paramString(p, "before"), paramString(p, "after"))
		}
		return fmt.Sprintf("%s已从 %s 夹紧调整为 %s。", field, paramString(p, "before"), paramString(p, "after"))
	case "token_budget_notice":
		if paramString(p, "basis") == "observed" {
			if en {
				return "Recent observed prompt tokens plus output budget exceed a bound model context window."
			}
			return "最近实测 prompt 输入加上输出预算超过绑定模型上下文上限。"
		}
		if en {
			return "Estimated prompt tokens plus output budget exceed a bound model context window."
		}
		return "预估 prompt 输入加上输出预算超过绑定模型上下文上限。"
	case "in_flight_order_stop":
		return kernel.InFlightOrderStopWarning(lang)
	case "positions_protection_retained":
		if en {
			return "Existing positions and protective stop-loss/take-profit orders are retained."
		}
		return "保留持仓与保护单（止损/止盈保护单不会被撤销）。"
	case "grid_cancel_scope":
		idsText := orderIDsParamText(p)
		if en {
			out := fmt.Sprintf("Grid stop cancels only this grid's own unfilled risk-increasing orders (count %s); manual, other-trader and protective orders are untouched.", count)
			if idsText != "" {
				out += " Orders: " + idsText
			}
			return out
		}
		out := fmt.Sprintf("网格撤单范围：只撤本人增险单（本网格未成交增险单共 %s 笔），不撤人工单、他人挂单或保护单。", count)
		if idsText != "" {
			out += " 订单：" + idsText
		}
		return out
	case "emergency_action_notice":
		if en {
			return "Authorized emergency protection actions may still execute where required by protection rules."
		}
		return "已授权应急动作仍可能按保护规则执行。"
	case "cancel_confirmation_noop":
		if en {
			return "Cancelling this confirmation changes nothing and sends zero cancel requests."
		}
		return "取消本次确认不会改变状态，零撤单。"
	case "create_does_not_start":
		if en {
			return "The trader is created stopped and never starts automatically; starting requires a separate confirmation card."
		}
		return "交易员创建后默认保持停止，不会自动启动；启动需要另行确认。"
	case "trader_update_start_blocked":
		if en {
			return "Configuration was updated, but the start gate was not passed and the trader remained stopped."
		}
		return "配置已更新，但未通过启动门禁，交易员已保持停止状态。"
	case "irreversible_delete":
		if paramString(p, "kind") == "trader" {
			if en {
				return "Deleting a trader is permanent and cannot be undone."
			}
			return "删除交易员不可撤销，配置与运行记录将不再显示。"
		}
		if en {
			return "Deleting a strategy template is permanent and cannot be undone."
		}
		return "删除策略模板不可恢复，请确认不再需要该模板。"
	default:
		if en {
			return "Review the risk and impact notes on this card before confirming."
		}
		return "确认前请核对本卡的风险与影响提示。"
	}
}

// ProjectProposalResultForChannel returns (resultMap, code, params) using the
// shared allowlist and A9 projection for channel executors.
func ProjectProposalResultForChannel(st *store.Store, row *store.ActionProposal, viewerUserID, lang string) (map[string]any, string, map[string]any) {
	card, err := ProjectProposalWire(st, row, viewerUserID)
	if err != nil || row == nil {
		return map[string]any{}, "PROPOSAL_EXECUTION_FAILED", map[string]any{}
	}
	res, _ := row.DecodeResult()
	out := store.ProjectSafeProposalResultMap(res)
	out["refresh_scopes"] = res.RefreshScopes
	if card.Status == ProposalStatusFailed {
		reason := RenderProposalCodeText(card.Code, card.Params, lang)
		if isTradeProposalStage(card.ActionKind, res.Stage) {
			stage := res.Stage
			if card.Result != nil {
				if s, ok := card.Result["stage"].(string); ok && s != "" {
					stage = s
				}
			}
			pl := map[string]any{}
			if sr := paramString(card.Params, "safe_reason"); sr != "" {
				pl["safe_reason"] = sr
			}
			reason = tradeProposalMessage(lang, stage, pl, false)
		}
		out["error"] = reason
	}
	return out, card.Code, card.Params
}

// ProjectChannelExecutionResult builds a channel-neutral ProposalExecutionResult
// from a stored row with live intent reconciliation, A9 projection and allowlisted
// result map. DisplayText is derived separately by the caller via FormatProposalResultText.
func ProjectChannelExecutionResult(st *store.Store, row *store.ActionProposal, viewerUserID, option, lang string, already bool, now time.Time) (*ProposalExecutionResult, error) {
	if row == nil {
		return nil, ErrProposalNotFound
	}
	if viewerUserID == "" {
		viewerUserID = row.UserID
	}
	lang = normalizeProposalLang(lang)
	row, liveStage := ReconcileTradeProposalRowForRead(context.Background(), st, now, row)
	result, err := row.DecodeResult()
	if err != nil {
		return nil, err
	}
	if liveStage != "" {
		result.Stage = liveStage
	}
	projectRow := *row
	if rawRes, mErr := json.Marshal(result); mErr == nil {
		projectRow.Result = string(rawRes)
	}
	card, err := ProjectProposalWire(st, &projectRow, viewerUserID)
	if err != nil {
		return nil, err
	}
	safeResult := store.ProjectSafeProposalResultMap(result)
	isFailedView := row.Status == store.ProposalStatusFailed ||
		liveStage == store.IntentStageNotSent || liveStage == store.IntentStageFailed ||
		liveStage == store.IntentStageCancelled || liveStage == "rejected"
	status := ProposalStatus(row.Status)
	code := card.Code
	params := card.Params
	if params == nil {
		params = map[string]any{}
	}
	if isFailedView {
		status = ProposalStatusFailed
		if code == "" {
			code = "PROPOSAL_EXECUTION_FAILED"
		}
	}
	out := &ProposalExecutionResult{
		ProposalID: card.ProposalID, Status: status, ActionKind: card.ActionKind,
		Option: option, Code: code, Params: params, Warnings: card.Warnings,
		Result: safeResult, RefreshScopes: result.RefreshScopes, OperationID: result.OperationID,
		Stage: result.Stage, ProcessedAt: result.ProcessedAt, AlreadyProcessed: already,
	}
	if status == ProposalStatusFailed {
		safeResult["error"] = proposalFailedViewReason(out.ActionKind, out.Stage, out.Code, out.Params, result.Payload, lang)
	}
	return out, nil
}
