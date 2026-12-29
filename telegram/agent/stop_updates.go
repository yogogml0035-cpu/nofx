package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"nofx/kernel"
	"nofx/store"
)

// StopMessageRef binds one stop operation_id to the single Telegram message
// that must be edited in place whenever pending cancellations resolve.
type StopMessageRef struct {
	OperationID string
	TraderID    string
	ChatID      int64
	MessageID   int
	Lang        string
	LastDigest  string
	LastStatus  string
	Resolved    bool
}

// StopMessageTracker tracks stop notifications by operation_id so pending
// cancel updates edit the original message instead of sending duplicates.
type StopMessageTracker struct {
	mu   sync.Mutex
	refs map[string]*StopMessageRef
}

// NewStopMessageTracker creates an empty operation-ID tracker.
func NewStopMessageTracker() *StopMessageTracker {
	return &StopMessageTracker{refs: make(map[string]*StopMessageRef)}
}

// Track registers or updates the original message coordinates for operationID.
// When LastDigest is empty and InitialText is passed via SetInitialText, the
// first unchanged sync produces zero edits.
func (t *StopMessageTracker) Track(ref StopMessageRef) {
	if t == nil || strings.TrimSpace(ref.OperationID) == "" || ref.MessageID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := ref
	t.refs[ref.OperationID] = &cp
}

// DigestText hashes rendered stop text for idempotent edit deduplication.
func DigestText(s string) string {
	return digestText(s)
}

// Get returns a snapshot of the tracked message reference for operationID.
func (t *StopMessageTracker) Get(operationID string) (StopMessageRef, bool) {
	if t == nil {
		return StopMessageRef{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	ref, ok := t.refs[strings.TrimSpace(operationID)]
	if !ok {
		return StopMessageRef{}, false
	}
	return *ref, true
}

// HasPendingCancels reports whether the stop operation still awaits cancel
// confirmation for the operation itself or any grid cancel item.
func HasPendingCancels(status string, items []store.GridCancelItem) bool {
	if status == store.StopOperationPending {
		return true
	}
	for _, item := range items {
		s := strings.TrimSpace(item.Status)
		if s == "" || s == store.GridCancelStatusPending {
			return true
		}
	}
	return false
}

// FormatStopOutcome builds the single summary message for a stop result,
// merging InFlightOrderStopWarning once (no duplicate warning message).
func FormatStopOutcome(opID, traderID, status, reason string, items []store.GridCancelItem, lang string, extraWarnings []string) string {
	en := isEnglish(lang)
	var b strings.Builder

	switch status {
	case store.StopOperationSucceeded:
		if HasPendingCancels(status, items) {
			if en {
				fmt.Fprintf(&b, "Stop decision committed for %s (operation %s) — cancellation pending confirmation.\n", traderID, opID)
			} else {
				fmt.Fprintf(&b, "交易员 %s 已停止决策（操作 %s）— 网格撤单未决，等待回查更新。\n", traderID, opID)
			}
		} else {
			if en {
				fmt.Fprintf(&b, "Trader %s stopped (operation %s).\n", traderID, opID)
			} else {
				fmt.Fprintf(&b, "交易员 %s 已停止（操作 %s）。\n", traderID, opID)
			}
		}
	case store.StopOperationPending:
		if en {
			fmt.Fprintf(&b, "Stop pending confirmation for %s (operation %s).\n", traderID, opID)
		} else {
			fmt.Fprintf(&b, "交易员 %s 停止待确认（操作 %s）。\n", traderID, opID)
		}
	case store.StopOperationSevere:
		if en {
			fmt.Fprintf(&b, "Stop unconfirmed (severe) for %s (operation %s).\n", traderID, opID)
		} else {
			fmt.Fprintf(&b, "交易员 %s 停止未确证（严重异常，操作 %s）。\n", traderID, opID)
		}
	default:
		if en {
			fmt.Fprintf(&b, "Stop status for %s: %s (operation %s).\n", traderID, status, opID)
		} else {
			fmt.Fprintf(&b, "交易员 %s 停止状态：%s（操作 %s）。\n", traderID, status, opID)
		}
	}

	if reason != "" {
		if en {
			fmt.Fprintf(&b, "Reason: %s\n", reason)
		} else {
			fmt.Fprintf(&b, "原因：%s\n", reason)
		}
	}

	if len(items) > 0 {
		if en {
			b.WriteString("\nGrid cancel items:\n")
		} else {
			b.WriteString("\n网格撤单明细：\n")
		}
		for _, item := range items {
			line := fmt.Sprintf("- %s: %s", item.OrderID, item.Status)
			if item.Reason != "" {
				line += " (" + item.Reason + ")"
			}
			b.WriteString(line + "\n")
		}
	}

	// Merge the single canonical warning once; never append a second copy.
	merged := mergeUniqueWarnings(kernel.InFlightOrderStopWarning(lang), extraWarnings)
	if len(merged) > 0 {
		b.WriteString("\n")
		for _, w := range merged {
			b.WriteString("⚠️ " + w + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func mergeUniqueWarnings(primary string, extra []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 1+len(extra))
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	add(primary)
	for _, e := range extra {
		add(e)
	}
	return out
}

func digestText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func decodeStoreCancelItems(raw string) []store.GridCancelItem {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var items []store.GridCancelItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	return items
}

// SyncStopOperation checks the latest stop result by operation_id and edits the
// original Telegram message only when rendered content changed. Returns
// updated=true only when an edit occurred (never sends a new message).
func (t *StopMessageTracker) SyncStopOperation(
	ctx context.Context,
	st *store.Store,
	execClient *confirmedActionClient,
	operationID string,
	editFn func(chatID int64, messageID int, text string) error,
) (updated bool, resolved bool, err error) {
	ref, ok := t.Get(operationID)
	if !ok {
		return false, false, fmt.Errorf("stop operation %s is not tracked", operationID)
	}
	if ref.Resolved {
		return false, true, nil
	}

	var (
		status string
		reason string
		items  []store.GridCancelItem
		extra  []string
	)
	loaded := false
	if execClient != nil && ref.TraderID != "" {
		if resp, getErr := execClient.GetStopOperation(ctx, ref.TraderID, ref.OperationID); getErr == nil && resp != nil {
			status = resp.Status
			reason = resp.Reason
			items = resp.CancelItems
			if resp.Warning != "" {
				extra = append(extra, resp.Warning)
			}
			loaded = true
		}
	}
	if !loaded && st != nil {
		if op, getErr := st.StopOperation().Get(ref.OperationID); getErr == nil && op != nil {
			status = op.Status
			reason = op.Reason
			items = decodeStoreCancelItems(op.CancelItems)
			loaded = true
		}
	}
	if !loaded {
		return false, false, fmt.Errorf("stop operation %s unavailable", ref.OperationID)
	}

	text := FormatStopOutcome(ref.OperationID, ref.TraderID, status, reason, items, ref.Lang, extra)
	digest := digestText(text)
	isResolved := !HasPendingCancels(status, items)

	t.mu.Lock()
	cur := t.refs[ref.OperationID]
	if cur == nil {
		t.mu.Unlock()
		return false, isResolved, nil
	}
	if cur.LastDigest == digest {
		cur.LastStatus = status
		cur.Resolved = isResolved
		t.mu.Unlock()
		return false, isResolved, nil
	}
	t.mu.Unlock()

	if editFn != nil {
		if err := editFn(ref.ChatID, ref.MessageID, text); err != nil {
			return false, false, err
		}
	}

	t.mu.Lock()
	if cur := t.refs[ref.OperationID]; cur != nil {
		cur.LastDigest = digest
		cur.LastStatus = status
		cur.Resolved = isResolved
	}
	t.mu.Unlock()
	return true, isResolved, nil
}
