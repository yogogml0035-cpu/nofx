package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// show_in_competition / is_cross_margin 不能带 gorm default:true：带 default 的 bool 在 Create
// 时会把明确的 false 当零值省略，数据库默认值改回 true，用户选的“隐藏/逐仓”就丢了。
func TestCreateTraderPersistsFalseBooleans(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "trader.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	trader := &Trader{
		ID:                "trader-1",
		UserID:            "user-1",
		Name:              "hidden isolated",
		AIModelID:         "model-1",
		ExchangeID:        "exchange-1",
		ShowInCompetition: false,
		IsCrossMargin:     false,
	}
	require.NoError(t, st.Trader().Create(trader))

	stored, err := st.Trader().GetByID(trader.ID)
	require.NoError(t, err)
	assert.Equal(t, "user-1", stored.UserID)
	assert.False(t, stored.ShowInCompetition)
	assert.False(t, stored.IsCrossMargin)
}

// B3-4: starting clears the previous stop lifecycle; stopping an already
// stopped trader must not overwrite the real reason/time.
func TestMarkStartedClearsStopLifecycleAndMarkStoppedOnlyRewritesRunning(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "trader-lifecycle.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-life", UserID: "user-1", Name: "life", AIModelID: "m", ExchangeID: "e",
	}))
	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-life"))
	started, err := st.Trader().GetByID("trader-life")
	require.NoError(t, err)
	require.True(t, started.IsRunning)
	require.Empty(t, started.LastStopReason)
	require.Nil(t, started.LastStoppedAt)

	require.NoError(t, st.Trader().MarkStopped("user-1", "trader-life", "manual_stop"))
	stopped, err := st.Trader().GetByID("trader-life")
	require.NoError(t, err)
	require.False(t, stopped.IsRunning)
	require.Equal(t, "manual_stop", stopped.LastStopReason)
	require.NotNil(t, stopped.LastStoppedAt)
	stoppedAt := *stopped.LastStoppedAt

	// A later disable/reload event must not rewrite an already stopped trader.
	require.NoError(t, st.Trader().MarkStopped("user-1", "trader-life", "model_disabled"))
	unchanged, err := st.Trader().GetByID("trader-life")
	require.NoError(t, err)
	require.Equal(t, "manual_stop", unchanged.LastStopReason)
	require.NotNil(t, unchanged.LastStoppedAt)
	require.True(t, stoppedAt.Equal(*unchanged.LastStoppedAt))

	// A successful start clears both stop fields.
	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-life"))
	restarted, err := st.Trader().GetByID("trader-life")
	require.NoError(t, err)
	require.True(t, restarted.IsRunning)
	require.Empty(t, restarted.LastStopReason)
	require.Nil(t, restarted.LastStoppedAt)
}

// A3-08: a concurrent delete between the read and the conditional UPDATE must
// surface a retryable conflict, not ErrRecordNotFound/500.
func TestApplyModelUpdatesMissingRowReturnsConflict(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "model-gone.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName("default", "default_m1", "M", true, "sk-test", "", "", "low"))
	model, err := st.AIModel().Get("default", "default_m1")
	require.NoError(t, err)
	require.NoError(t, st.AIModel().Delete("default", model.ID))

	contextWindow := 200_000
	maxOutput := 100_000
	err = st.AIModel().applyModelUpdates(model, "", true, "", "", "", "", ModelCapabilityUpdate{
		ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput,
	})
	require.ErrorIs(t, err, ErrModelCapabilityConflict, "deleted row must map to a retryable conflict")
}

// A4-03: the latest real rendered prompt budget must persist on the trader row
// so gates can use it as a lower bound after a restart.
func TestRecordPromptBudgetPersistsOnTrader(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "trader-budget.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-budget", UserID: "user-1", Name: "budget", AIModelID: "m", ExchangeID: "e",
	}))
	require.NoError(t, st.Trader().RecordPromptBudget("user-1", "trader-budget", 551_364, 10_000, "hash-config-a"))
	stored, err := st.Trader().GetByID("trader-budget")
	require.NoError(t, err)
	require.Equal(t, 551_364, stored.LastPromptInputTokens)
	require.Equal(t, 10_000, stored.LastPromptOutputBudget)
	require.NotNil(t, stored.LastPromptAt)
	require.Equal(t, "hash-config-a", stored.LastPromptConfigHash)

	// A regular trader update must not wipe the persisted budget.
	record := *stored
	record.Name = "renamed"
	require.NoError(t, st.Trader().Update(&record))
	stored, err = st.Trader().GetByID("trader-budget")
	require.NoError(t, err)
	require.Equal(t, 551_364, stored.LastPromptInputTokens)

	// Zero/negative observations are ignored so a skipped cycle cannot erase it.
	require.NoError(t, st.Trader().RecordPromptBudget("user-1", "trader-budget", 0, 0, ""))
	stored, err = st.Trader().GetByID("trader-budget")
	require.NoError(t, err)
	require.Equal(t, 551_364, stored.LastPromptInputTokens)
}

func TestTraderRunningVsActiveDesire(t *testing.T) {
	cases := []struct {
		name         string
		desired      string
		runtime      string
		wantRunning  bool
		wantActive   bool
	}{
		{"stopped", TraderDesiredStopped, TraderRuntimeStopped, false, false},
		{"running", TraderDesiredRunning, TraderRuntimeRunning, true, true},
		{"recovering", TraderDesiredRunning, TraderRuntimeRecovering, false, true},
		{"restricted", TraderDesiredRunning, TraderRuntimeRestricted, false, true},
		{"stopped_desire_runtime_running", TraderDesiredStopped, TraderRuntimeRunning, false, true},
		{"failed", TraderDesiredRunning, TraderRuntimeFailed, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &Trader{DesiredState: tc.desired, RuntimeStatus: tc.runtime}
			if tr.Running() != tc.wantRunning {
				t.Fatalf("Running() = %v, want %v", tr.Running(), tc.wantRunning)
			}
			if tr.ActiveDesire() != tc.wantActive {
				t.Fatalf("ActiveDesire() = %v, want %v", tr.ActiveDesire(), tc.wantActive)
			}
		})
	}
}
