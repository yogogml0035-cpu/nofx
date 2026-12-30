package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type proposalTextAction string

const (
	proposalTextConfirm proposalTextAction = "confirm"
	proposalTextCancel  proposalTextAction = "cancel"
)

type parsedProposalTextIntent struct {
	action     proposalTextAction
	proposalID string
	option     string
}

func parseProposalOptionToken(token string) string {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "共用", "全部", "shared", ProposalOptionApplyShared:
		return ProposalOptionApplyShared
	case "独立", "复制", "fork", ProposalOptionForkForTrader:
		return ProposalOptionForkForTrader
	default:
		return ""
	}
}

func parseProposalTextIntent(text string) (parsedProposalTextIntent, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return parsedProposalTextIntent{}, false
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return parsedProposalTextIntent{}, false
	}

	if len(fields) >= 2 && strings.HasPrefix(strings.ToLower(fields[1]), "prop_") {
		cmd := strings.ToLower(fields[0])
		id := fields[1]
		switch cmd {
		case "取消", "cancel":
			return parsedProposalTextIntent{action: proposalTextCancel, proposalID: id}, true
		case "确认", "confirm", "确认修改", "确认执行":
			opt := ""
			if len(fields) >= 3 {
				opt = parseProposalOptionToken(fields[2])
			}
			return parsedProposalTextIntent{action: proposalTextConfirm, proposalID: id, option: opt}, true
		case "确认大额", "confirm large":
			return parsedProposalTextIntent{action: proposalTextConfirm, proposalID: id, option: ProposalOptionConfirmLarge}, true
		case "确认共用":
			return parsedProposalTextIntent{action: proposalTextConfirm, proposalID: id, option: ProposalOptionApplyShared}, true
		case "确认独立":
			return parsedProposalTextIntent{action: proposalTextConfirm, proposalID: id, option: ProposalOptionForkForTrader}, true
		}
	}

	normalized := strings.ToLower(strings.Join(fields, " "))
	switch normalized {
	case "取消", "取消修改", "取消操作", "cancel":
		return parsedProposalTextIntent{action: proposalTextCancel}, true
	case "确认", "确认修改", "确认执行", "确认删除", "确认启动", "确认停止", "confirm":
		return parsedProposalTextIntent{action: proposalTextConfirm}, true
	case "确认大额", "确认大额执行", "confirm large", "confirm large trade":
		return parsedProposalTextIntent{action: proposalTextConfirm, option: ProposalOptionConfirmLarge}, true
	case "确认共用", "确认 共用", "确认全部修改", "确认 全部", "确认 " + ProposalOptionApplyShared,
		"confirm shared", "confirm " + ProposalOptionApplyShared, ProposalOptionApplyShared:
		return parsedProposalTextIntent{action: proposalTextConfirm, option: ProposalOptionApplyShared}, true
	case "确认独立", "确认 独立", "确认复制独立", "确认 复制", "确认 " + ProposalOptionForkForTrader,
		"confirm fork", "confirm " + ProposalOptionForkForTrader, ProposalOptionForkForTrader:
		return parsedProposalTextIntent{action: proposalTextConfirm, option: ProposalOptionForkForTrader}, true
	default:
		return parsedProposalTextIntent{}, false
	}
}

func (a *Agent) handleActionProposalText(ctx context.Context, storeUserID string, userID int64, text, lang string) (string, *ProposalExecutionResult, bool) {
	if a == nil || a.proposals == nil {
		return "", nil, false
	}
	intent, ok := parseProposalTextIntent(text)
	if !ok {
		return "", nil, false
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	effLang := normalizeProposalLang(lang)

	channel, generation := a.CurrentProposalSession(ctx, uid)
	proposalID := intent.proposalID
	if proposalID == "" {
		pendings := a.proposals.ListPendingForUser(ctx, uid, channel, generation, 10)
		if len(pendings) == 0 {
			return "", nil, false
		}
		if len(pendings) > 1 {
			emitActionProposalEvent(ctx, pendings[0])
			reply := "有多个待确认操作，请点击具体卡片确认，或回复“确认 prop_xxx”。"
			if effLang == "en" {
				reply = "Several actions are waiting for confirmation. Click the specific card, or reply \"confirm prop_xxx\"."
			}
			if a.history != nil {
				a.history.Add(userID, "user", text)
				a.history.Add(userID, "assistant", reply)
			}
			return reply, nil, true
		}
		proposalID = pendings[0].ProposalID
	}

	var (
		res *ProposalExecutionResult
		err error
	)
	if intent.action == proposalTextCancel {
		res, err = a.CancelProposal(ctx, uid, proposalID, effLang)
	} else {
		targetTraderID := ""
		if wc := WorkspaceContextFromContext(ctx); wc != nil {
			targetTraderID = wc.TraderID
		}
		res, err = a.ConfirmProposal(ctx, uid, proposalID, intent.option, targetTraderID, effLang)
	}

	reply := formatProposalTextOutcome(res, err, effLang)
	var stale *ProposalStaleError
	var runtimeFailure *proposalRuntimeFailure
	if err != nil && intent.proposalID != "" && !errors.As(err, &stale) && !errors.As(err, &runtimeFailure) {
		// A stale or unknown id re-displays the newest card so the user confirms
		// current content instead of guessing. A stale confirm already emitted
		// its re-displayed card, or has nothing it may show.
		if pendings := a.proposals.ListPendingForUser(ctx, uid, channel, generation, 1); len(pendings) > 0 {
			emitActionProposalEvent(ctx, pendings[0])
		}
	}
	if a.history != nil {
		a.history.Add(userID, "user", text)
		a.history.Add(userID, "assistant", reply)
	}
	if err != nil {
		return reply, nil, true
	}
	return reply, res, true
}

func formatProposalTextOutcome(res *ProposalExecutionResult, err error, lang string) string {
	if err == nil && res != nil {
		if len(res.Warnings) == 0 {
			return res.Message
		}
		return res.Message + "\n\n⚠️ " + strings.Join(res.Warnings, "\n⚠️ ")
	}
	var runtimeFailure *proposalRuntimeFailure
	if errors.As(err, &runtimeFailure) {
		return runtimeFailure.Error()
	}
	if lang == "en" {
		switch {
		case errors.Is(err, ErrProposalNotFound):
			return "This confirmation proposal was not found. If you still want to proceed, please ask NOFXi to propose it again to create a new confirmation card."
		case errors.Is(err, ErrProposalForbidden):
			return "You do not have permission to act on this confirmation proposal."
		case errors.Is(err, ErrProposalExpired):
			return "This confirmation proposal has expired. Please request the change again."
		case errors.Is(err, ErrProposalAlreadyResolved):
			return "This confirmation proposal has already been processed."
		case errors.Is(err, ErrProposalStale):
			return "This confirmation proposal no longer matches the current object. The card has been refreshed; please review and confirm again."
		case errors.Is(err, ErrProposalInvalidOption):
			if strings.Contains(err.Error(), ProposalOptionConfirmLarge) {
				return "This order requires the explicit large-confirmation option on the card."
			}
			return "This strategy is shared by multiple traders. Please reply \"confirm shared\" (apply to all) or \"confirm fork\" (fork for one trader), or click an option on the confirmation card."
		default:
			return fmt.Sprintf("Failed to execute the confirmed action: %s", err.Error())
		}
	}
	switch {
	case errors.Is(err, ErrProposalNotFound):
		return "未找到该待确认操作；如需继续，请重新发起以生成新确认卡。"
	case errors.Is(err, ErrProposalForbidden):
		return "无权操作该待确认提案。"
	case errors.Is(err, ErrProposalExpired):
		return "该确认提案已过期，请重新发起修改请求。"
	case errors.Is(err, ErrProposalAlreadyResolved):
		return "该确认提案已处理，无需重复操作。"
	case errors.Is(err, ErrProposalStale):
		return "该确认提案与当前对象不一致，已重新展示，请核对后再确认。"
	case errors.Is(err, ErrProposalInvalidOption):
		if strings.Contains(err.Error(), ProposalOptionConfirmLarge) {
			return "该订单需要明确点击卡片上的“确认大额执行”，普通确认不会发单。"
		}
		return "该策略被多个交易员共用，请明确回复「确认共用」（影响全部绑定交易员）或「确认独立」（复制独立策略仅改当前交易员），或直接点击卡片按钮。"
	default:
		return fmt.Sprintf("确认执行失败：%s", err.Error())
	}
}
