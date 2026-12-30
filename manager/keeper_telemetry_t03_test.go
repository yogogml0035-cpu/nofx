package manager

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type t03ScriptedKeeperAdapter struct {
	types.Trader
	mu             sync.Mutex
	syncCalls      int
	syncErr        error
	blockOnCall    int
	blockedEntered chan struct{}
	blockedOnce    sync.Once
	release        chan struct{}
}

func newT03ScriptedKeeperAdapter() *t03ScriptedKeeperAdapter {
	return &t03ScriptedKeeperAdapter{
		blockedEntered: make(chan struct{}),
		release:        make(chan struct{}),
	}
}

func (s *t03ScriptedKeeperAdapter) SyncOrdersFromGate(string, string, string, *store.Store) error {
	s.mu.Lock()
	s.syncCalls++
	call := s.syncCalls
	err := s.syncErr
	blockOn := s.blockOnCall
	s.mu.Unlock()
	if blockOn > 0 && call == blockOn {
		s.blockedOnce.Do(func() { close(s.blockedEntered) })
		<-s.release
	}
	return err
}

func (s *t03ScriptedKeeperAdapter) blockNextCallAndReturn(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockOnCall = s.syncCalls + 1
	s.syncErr = err
}

func (s *t03ScriptedKeeperAdapter) setSyncErr(err error) {
	s.mu.Lock()
	s.syncErr = err
	s.mu.Unlock()
}

func (s *t03ScriptedKeeperAdapter) GetPositions() ([]map[string]interface{}, error) {
	return []map[string]interface{}{}, nil
}

func (s *t03ScriptedKeeperAdapter) PositionProtection(string, string) (types.PositionProtection, error) {
	return types.PositionProtection{Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true}, nil
}

func (s *t03ScriptedKeeperAdapter) UpdateProtection(types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{}, nil
}

func findSummaryTrader(t *testing.T, s *WorkspaceSummary, id string) WorkspaceTraderSummary {
	t.Helper()
	for _, tr := range s.Traders {
		if tr.TraderID == id {
			return tr
		}
	}
	t.Fatalf("trader %s missing in workspace summary", id)
	return WorkspaceTraderSummary{}
}

func TestKeeperTelemetryStartupFailureAndCanonicalWireNames(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-kt-start", 58001101, "gate")
	env.addTrader("t-kt-start", ex.ID, false)
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, env.key("58001101"), time.Now()))

	tm := NewTraderManager()
	t.Cleanup(tm.StopAll)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	at, err := tm.GetTrader("t-kt-start")
	require.NoError(t, err)

	_, existsBefore := tm.KeeperTelemetry("t-kt-start")
	assert.False(t, existsBefore, "keeper telemetry is in-memory only, absent before any keeper lifecycle event")

	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
		return nil, errors.New("probe construction failed")
	})
	tm.StartStopKeeperFor(at, env.st, authorityUser, "t-kt-start")

	kt, ok := tm.KeeperTelemetry("t-kt-start")
	require.True(t, ok)
	assert.Positive(t, kt.InstanceGeneration)
	assert.Equal(t, KeeperStateInterrupted, kt.KeeperState)
	assert.Zero(t, kt.KeeperCheckedAtMs)
	assert.Equal(t, int64(trader.StopKeeperSyncInterval/time.Millisecond), kt.CheckInterval)
	assert.NotEmpty(t, kt.KeeperReason)

	raw, err := json.Marshal(kt)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(raw, &wire))
	assert.Contains(t, wire, "instance_generation")
	assert.Equal(t, "interrupted", wire["keeper_state"])
	assert.Contains(t, wire, "check_interval")
	assert.NotContains(t, wire, "last_checked_at_ms")
	assert.NotContains(t, wire, "state")

	summary, err := BuildWorkspaceSummary(env.st, tm, authorityUser)
	require.NoError(t, err)
	item := findSummaryTrader(t, summary, "t-kt-start")
	assert.Equal(t, KeeperStateInterrupted, item.KeeperState)
	assert.Equal(t, kt.InstanceGeneration, item.InstanceGeneration)
	assert.Equal(t, kt.CheckInterval, item.CheckInterval)
	assert.Equal(t, kt.KeeperCheckedAtMs, item.KeeperCheckedAtMs)
}

func TestKeeperTelemetryFreshnessAndCheckFailureKeepLastSuccessTime(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-kt-fresh", 58001102, "gate")
	env.addTrader("t-kt-fresh", ex.ID, false)
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, env.key("58001102"), time.Now()))

	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = time.Hour
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prevInterval })

	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clockMs := base.UnixMilli()
	advance := func(d time.Duration) {
		clockMu.Lock()
		clockMs += d.Milliseconds()
		clockMu.Unlock()
	}

	tm := NewTraderManager()
	t.Cleanup(tm.StopAll)
	tm.SetKeeperClock(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return time.UnixMilli(clockMs)
	})
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	at, err := tm.GetTrader("t-kt-fresh")
	require.NoError(t, err)

	adapter := newT03ScriptedKeeperAdapter()
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return adapter, nil })
	tm.StartStopKeeperFor(at, env.st, authorityUser, "t-kt-fresh")

	var first KeeperTelemetry
	require.Eventually(t, func() bool {
		kt, ok := tm.KeeperTelemetry("t-kt-fresh")
		if !ok || kt.KeeperState != KeeperStateActive {
			return false
		}
		first = kt
		return true
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, base.UnixMilli(), first.KeeperCheckedAtMs)
	assert.Equal(t, time.Hour.Milliseconds(), first.CheckInterval)

	advance(2 * time.Hour)
	atBoundary, _ := tm.KeeperTelemetry("t-kt-fresh")
	assert.Equal(t, KeeperStateActive, atBoundary.KeeperState)

	advance(time.Millisecond)
	stale, _ := tm.KeeperTelemetry("t-kt-fresh")
	assert.Equal(t, KeeperStateUnknown, stale.KeeperState)
	assert.Equal(t, first.KeeperCheckedAtMs, stale.KeeperCheckedAtMs)

	at2, prepErr := tm.PrepareAdoptedTrader(env.st, authorityUser, "t-kt-fresh")
	require.NoError(t, prepErr)
	require.NotNil(t, at2)
	adapter.setSyncErr(errors.New("sync boom"))
	tm.StartStopKeeperFor(at2, env.st, authorityUser, "t-kt-fresh")
	require.Eventually(t, func() bool {
		kt, _ := tm.KeeperTelemetry("t-kt-fresh")
		return kt.InstanceGeneration != first.InstanceGeneration && kt.KeeperState == KeeperStateUnknown && kt.KeeperReason == "check_failed"
	}, 2*time.Second, 5*time.Millisecond)
	afterFail, _ := tm.KeeperTelemetry("t-kt-fresh")
	assert.Zero(t, afterFail.KeeperCheckedAtMs, "new generation has no successful check yet, failed pass must not advance last_checked_at_ms")
}

func TestKeeperTelemetryIgnoresSupersededGenerationLateReports(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lateErr error
	}{
		{"late failure from superseded keeper", errors.New("late stale failure")},
		{"late success from superseded keeper", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuthorityEnv(t)
			ex := env.addExchange("key-kt-gen", 58001103, "gate")
			env.addTrader("t-kt-gen", ex.ID, false)
			require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, env.key("58001103"), time.Now()))

			prevInterval := trader.StopKeeperSyncInterval
			trader.StopKeeperSyncInterval = 20 * time.Millisecond
			t.Cleanup(func() { trader.StopKeeperSyncInterval = prevInterval })

			base := time.Date(2026, 12, 30, 13, 0, 0, 0, time.UTC)
			var clockMu sync.Mutex
			clockMs := base.UnixMilli()

			tm := NewTraderManager()
			t.Cleanup(tm.StopAll)
			tm.SetKeeperClock(func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return time.UnixMilli(clockMs)
			})
			require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
			at1, err := tm.GetTrader("t-kt-gen")
			require.NoError(t, err)

			a1 := newT03ScriptedKeeperAdapter()
			a2 := newT03ScriptedKeeperAdapter()
			var factoryMu sync.Mutex
			var factoryCalls int
			tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
				factoryMu.Lock()
				defer factoryMu.Unlock()
				factoryCalls++
				if factoryCalls == 1 {
					return a1, nil
				}
				return a2, nil
			})

			tm.StartStopKeeperFor(at1, env.st, authorityUser, "t-kt-gen")
			require.Eventually(t, func() bool {
				kt, _ := tm.KeeperTelemetry("t-kt-gen")
				return kt.KeeperState == KeeperStateActive
			}, 2*time.Second, 5*time.Millisecond)
			kt1, ok := tm.KeeperTelemetry("t-kt-gen")
			require.True(t, ok)

			a1.blockNextCallAndReturn(tc.lateErr)
			select {
			case <-a1.blockedEntered:
			case <-time.After(2 * time.Second):
				t.Fatal("keeper 1 did not reach its blocking sync pass")
			}

			at2, prepErr := tm.PrepareAdoptedTrader(env.st, authorityUser, "t-kt-gen")
			require.NoError(t, prepErr)
			require.NotNil(t, at2)

			tm.mu.RLock()
			done1 := tm.keepers["t-kt-gen"].done
			tm.mu.RUnlock()
			require.NotNil(t, done1)

			tm.StartStopKeeperFor(at2, env.st, authorityUser, "t-kt-gen")

			clockMu.Lock()
			clockMs += 10_000
			clockMu.Unlock()

			var kt2 KeeperTelemetry
			require.Eventually(t, func() bool {
				kt, _ := tm.KeeperTelemetry("t-kt-gen")
				if kt.InstanceGeneration <= kt1.InstanceGeneration || kt.KeeperState != KeeperStateActive {
					return false
				}
				kt2 = kt
				return true
			}, 2*time.Second, 5*time.Millisecond)
			require.Greater(t, kt2.InstanceGeneration, kt1.InstanceGeneration)
			assert.NotEqual(t, base.UnixMilli(), kt2.KeeperCheckedAtMs)

			close(a1.release)
			select {
			case <-done1:
			case <-time.After(2 * time.Second):
				t.Fatal("keeper 1 did not exit after release and supersession")
			}

			afterLate, ok := tm.KeeperTelemetry("t-kt-gen")
			require.True(t, ok)
			assert.Equal(t, kt2, afterLate)
		})
	}
}

func TestKeeperTelemetryHandoverStopAndIdempotencyT03(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-kt-stop", 58001110, "gate")
	accountKey := env.key("58001110")
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, accountKey, time.Now()))
	env.addTrader("t-kt-stop", ex.ID, false)

	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = time.Hour
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prevInterval })

	tm := NewTraderManager()
	t.Cleanup(tm.StopAll)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	at, err := tm.GetTrader("t-kt-stop")
	require.NoError(t, err)

	adapter := newT03ScriptedKeeperAdapter()
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return adapter, nil })
	tm.StartStopKeeperFor(at, env.st, authorityUser, "t-kt-stop")
	require.Eventually(t, func() bool {
		kt, ok := tm.KeeperTelemetry("t-kt-stop")
		return ok && kt.KeeperState == KeeperStateActive
	}, 2*time.Second, 5*time.Millisecond)
	first, _ := tm.KeeperTelemetry("t-kt-stop")

	tm.StartStopKeeperFor(at, env.st, authorityUser, "t-kt-stop")
	afterRepeat, _ := tm.KeeperTelemetry("t-kt-stop")
	assert.Equal(t, first.InstanceGeneration, afterRepeat.InstanceGeneration, "same-instance StartStopKeeperFor is idempotent and does not reset generation")
	assert.Equal(t, KeeperStateActive, afterRepeat.KeeperState)

	assert.Empty(t, tm.stopAccountKeepers("acct-unrelated"))
	stillActive, _ := tm.KeeperTelemetry("t-kt-stop")
	assert.Equal(t, KeeperStateActive, stillActive.KeeperState)

	dones := tm.stopAccountKeepers(accountKey)
	require.Len(t, dones, 1, "handover stop closes the keeper for the matching account")
	select {
	case <-dones[0]:
	case <-time.After(2 * time.Second):
		t.Fatal("keeper did not exit after handover stop")
	}
	stopped, ok := tm.KeeperTelemetry("t-kt-stop")
	require.True(t, ok)
	assert.Equal(t, KeeperStateInterrupted, stopped.KeeperState, "handover stop is a provable keeper stop -> interrupted")
	assert.Equal(t, "keeper_stopped", stopped.KeeperReason)
	assert.Equal(t, first.KeeperCheckedAtMs, stopped.KeeperCheckedAtMs, "interrupted keeps last successful check timestamp")
	assert.Greater(t, stopped.InstanceGeneration, first.InstanceGeneration, "stop bumps generation so in-flight reports cannot resurrect active")

	tm.StartStopKeeperFor(at, env.st, authorityUser, "t-kt-stop")
	require.Eventually(t, func() bool {
		kt, _ := tm.KeeperTelemetry("t-kt-stop")
		return kt.KeeperState == KeeperStateActive
	}, 2*time.Second, 5*time.Millisecond)
	tm.StopAll()
	afterStopAll, _ := tm.KeeperTelemetry("t-kt-stop")
	assert.Equal(t, KeeperStateInterrupted, afterStopAll.KeeperState, "StopAll provably stops keeper -> interrupted")
}
