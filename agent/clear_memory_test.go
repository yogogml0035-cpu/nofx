package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"nofx/store"
)

// AC-15: clear removes history, task state and onboarding state, and fences pre-clear cards.
func TestClearRemovesKeptConversationStateAndFencesCards(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agent-clear.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	a := New(nil, st, DefaultConfig(), slog.Default())
	userID := int64(42)
	ctx := context.Background()

	a.history.Add(userID, "assistant", "之前的回复")
	if err := a.saveTaskState(userID, TaskState{CurrentGoal: "配置模型"}); err != nil {
		t.Fatalf("seed task state: %v", err)
	}
	a.saveSetupState(userID, &SetupState{Step: "await_ai_model", AIProvider: "deepseek"})
	card, err := a.ensureProposals().Create(ctx, "default", proposalMeta{
		ObjectType: "strategy", ObjectID: "strat-x", ObjectVersion: 1,
		ToolName: "manage_strategy", ArgsJSON: `{"action":"delete","strategy_id":"strat-x"}`, Lang: "zh",
	}, ActionProposal{
		ActionKind: ProposalActionStrategyDelete, Title: "删除策略", Summary: "删除策略",
		Options: defaultConfirmCancelOptions("zh", "danger"),
	})
	if err != nil {
		t.Fatalf("seed proposal: %v", err)
	}

	reply, err := a.HandleMessage(ctx, userID, "/clear")
	if err != nil {
		t.Fatalf("clear returned error: %v", err)
	}
	if reply == "" {
		t.Fatalf("expected clear reply")
	}

	if got := a.history.Get(userID); len(got) != 0 {
		t.Fatalf("history not cleared: %+v", got)
	}
	if state := a.getTaskState(userID); state.CurrentGoal != "" || state.ActiveFlow != "" {
		t.Fatalf("task state not cleared: %+v", state)
	}
	if setup := a.getSetupState(userID); setup.Step != "" || setup.AIProvider != "" {
		t.Fatalf("setup state not cleared: %+v", setup)
	}
	stored, ok := a.ensureProposals().Get(ctx, "default", card.ProposalID)
	if !ok {
		t.Fatalf("the cleared card must still be readable for audit")
	}
	if stored.Status != ProposalStatusSuperseded {
		t.Fatalf("cleared card status = %q, want superseded", stored.Status)
	}
	if _, err := a.ConfirmProposal(ctx, "default", card.ProposalID, ProposalOptionConfirm, "", "zh"); err == nil {
		t.Fatalf("a pre-clear card must not be confirmable")
	}
}
