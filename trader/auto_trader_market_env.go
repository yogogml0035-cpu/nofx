package trader

import (
	"context"
	"fmt"
	"strings"
	"time"

	"nofx/kernel"
	"nofx/mcp"
	"nofx/provider/gate"
	"nofx/provider/gatemcp"
	"nofx/store"
)

// Test seams for the round's reference source and frozen instant. Production
// reads the process Gate clients; the frozen instant is the cycle's own.
var (
	marketReferenceSource = func() gate.ReferenceSource {
		return gate.NewClientReferenceSource(gatemcp.Shared())
	}
	marketReferenceNow = time.Now
)

// marketReferenceSelection is the adopted run version's selection; it is read
// from the engine the instance was built with, never from a pending save.
func (at *AutoTrader) marketReferenceSelection() []string {
	if at == nil || at.strategyEngine == nil {
		return nil
	}
	return at.strategyEngine.GetConfig().MarketReference
}

// collectMarketReferenceSnapshot freezes the adopted run version's selected
// market reference inputs once per round. Only selected keys are collected
// (AC-13); a failed source stays inside its item and never blocks the cycle.
// An empty selection makes no Gate call and renders no section.
func (at *AutoTrader) collectMarketReferenceSnapshot(ctx context.Context, selection []string) *kernel.MarketReferenceSnapshot {
	if len(selection) == 0 {
		return nil
	}
	snap := kernel.CollectMarketReferenceSnapshot(ctx, selection, marketReferenceSource(), marketReferenceNow().UTC())
	usable, missing := 0, 0
	for _, ref := range snap.References {
		if ref.Status == gate.ReferenceStatusFailed {
			missing++
		} else {
			usable++
		}
	}
	at.logInfof("🌐 [%s] Market reference snapshot frozen at %s: %d usable, %d missing", at.name, snap.CollectedAt.Format(time.RFC3339), usable, missing)
	return snap
}

// gridMarketReferenceSummary builds the grid round's section with the same
// builder, budget and order as the normal loop; the grid symbol is the grid's
// only candidate (AC-01).
func (at *AutoTrader) gridMarketReferenceSummary(ctx context.Context, selection []string, symbol, lang string) *kernel.MarketReferenceSummary {
	snap := at.collectMarketReferenceSnapshot(ctx, selection)
	if snap == nil {
		return nil
	}
	return kernel.BuildMarketReferenceSummary(snap, selection, kernel.GridRelevance(symbol), kernel.MarketReferenceSummaryTokenBudget, kernel.Language(lang))
}

// gridMarketReferenceAudit freezes the grid round's summary with the request
// status the same classification as the normal loop derives from the client's
// own evidence: a failure before the request is written is not_sent, a written
// request without a receipt is receipt_unknown, a completed call is sent.
func (at *AutoTrader) gridMarketReferenceAudit(gridCtx *kernel.GridContext, callErr error) *store.MarketReferenceAudit {
	audit := gridCtx.MarketReference.Audit()
	audit.StrategyVersion = at.strategyRef.Version
	audit.RequestStatus = store.MarketRequestSent
	audit.Receipt = "ok"
	if callErr != nil {
		audit.RequestStatus = kernel.ModelRequestStatus(gridCallUsage(at.currentAIClient()), callErr)
		audit.Receipt = marketRequestReceipt(audit.RequestStatus, callErr)
	}
	return audit
}

// gridCallUsage carries the client's attempt trace for a failed grid call.
// A client without a trace is treated as having written the request, so a
// failure is never called not_sent without proof.
func gridCallUsage(client mcp.AIClient) *kernel.ModelUsage {
	if reporter, ok := client.(interface{ LastCallAttempts() int }); ok {
		return &kernel.ModelUsage{Attempts: reporter.LastCallAttempts()}
	}
	return &kernel.ModelUsage{Attempts: 1}
}

// stampMarketReferenceAudit puts the round's frozen summary on the record with
// the request status the call outcome proves (AC-10/AC-11). Without a rendered
// summary the audit still names the selection and records that nothing was
// sent.
func (at *AutoTrader) stampMarketReferenceAudit(record *store.DecisionRecord, ctx *kernel.Context, decision *kernel.FullDecision, selection []string, callErr error) {
	if at == nil || record == nil {
		return
	}
	var audit *store.MarketReferenceAudit
	switch {
	case decision != nil && decision.MarketReference != nil:
		audit = decision.MarketReference
	case ctx != nil && ctx.MarketReference != nil:
		audit = &store.MarketReferenceAudit{
			Selection:   append([]string(nil), selection...),
			CollectedAt: ctx.MarketReference.CollectedAt,
		}
	default:
		audit = &store.MarketReferenceAudit{Selection: append([]string(nil), selection...)}
	}
	status := store.MarketRequestNotSent
	if decision != nil {
		status = kernel.ModelRequestStatus(decision.ModelUsage, callErr)
	}
	audit.RequestStatus = status
	audit.Receipt = marketRequestReceipt(status, callErr)
	_, ref, revision := at.cycleEvidence()
	audit.StrategyVersion = ref.Version
	audit.ModelRevision = revision
	audit.RunID = at.RunBatchID()
	if decision != nil && decision.HarnessSummary != nil {
		audit.TaskID = decision.HarnessSummary.TaskID
		audit.ConnectionID = decision.HarnessSummary.ConnectionID
		audit.CycleKey = decision.HarnessSummary.CycleKey
	}
	record.MarketReference = audit
}

func marketRequestReceipt(status string, callErr error) string {
	reason := ""
	if callErr != nil {
		reason = strings.TrimSpace(callErr.Error())
		if len([]rune(reason)) > 160 {
			reason = string([]rune(reason)[:160]) + "..."
		}
	}
	switch status {
	case store.MarketRequestSent:
		return "ok"
	case store.MarketRequestReceiptUnknown:
		return fmt.Sprintf("unknown: %s", reason)
	default:
		if reason == "" {
			return "not sent"
		}
		return "not sent: " + reason
	}
}
