package manager

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type teardownDrainKeeperStub struct {
	types.Trader
	entered   chan struct{}
	fallback  <-chan struct{}
	results   chan error
	parkOnErr chan struct{}
	once      sync.Once
	tm        *TraderManager
}

func (s *teardownDrainKeeperStub) GetPositions() ([]map[string]interface{}, error) { return nil, nil }
func (s *teardownDrainKeeperStub) GetOpenOrders(string) ([]types.OpenOrder, error) { return nil, nil }

func (s *teardownDrainKeeperStub) SyncOrdersFromGate(traderID, _, _ string, st *store.Store) error {
	s.once.Do(func() { close(s.entered) })
	s.tm.mu.RLock()
	kstop := s.tm.keepers[traderID].stop
	s.tm.mu.RUnlock()
	select {
	case <-kstop:
	case <-s.fallback:
	}
	err := st.GormDB().Exec("UPDATE traders SET name = name WHERE id = ?", traderID).Error
	s.results <- err
	if err != nil {
		// On a closed-store failure, halt this pass so no later step queries a closed store.
		<-s.parkOnErr
	}
	return nil
}
func newStoppedOnCleanupManager(t *testing.T) *TraderManager {
	t.Helper()
	tm := NewTraderManager()
	t.Cleanup(func() { stopManagerForTest(t, tm) })
	return tm
}

func stopManagerForTest(t *testing.T, tm *TraderManager) {
	t.Helper()
	tm.mu.RLock()
	var ats []*trader.AutoTrader
	for _, at := range tm.traders {
		ats = append(ats, at)
	}
	var dones []chan struct{}
	for _, k := range tm.keepers {
		if k.at != nil {
			ats = append(ats, k.at)
		}
		if k.done != nil {
			dones = append(dones, k.done)
		}
	}
	authorities := make([]*store.ExecutionAuthority, 0, len(tm.authorities))
	for _, auth := range tm.authorities {
		if auth != nil {
			authorities = append(authorities, auth)
		}
	}
	tm.mu.RUnlock()

	for _, auth := range authorities {
		_ = auth.Revoke("test_cleanup")
	}
	tm.StopAll()
	for _, at := range ats {
		at.Stop()
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for _, done := range dones {
		select {
		case <-done:
		case <-timer.C:
			t.Errorf("timed out waiting for keeper goroutines to exit in test cleanup")
			return
		}
	}
	tm.execMu.Lock()
	tm.execMu.Unlock()
}

func TestStaticFixStopManagerStopsBackgroundWritesBeforeClose(t *testing.T) {
	const traderID = "trader-teardown-drain"
	fallback := make(chan struct{})
	stub := &teardownDrainKeeperStub{
		entered:   make(chan struct{}),
		fallback:  fallback,
		results:   make(chan error, 1),
		parkOnErr: make(chan struct{}),
	}
	t.Run("keeper write drains before store close", func(t *testing.T) {
		t.Cleanup(func() { close(fallback) })
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-teardown-drain", 58000977, "gate")
		env.addTrader(traderID, ex.ID, false)
		tm := newStoppedOnCleanupManager(t)
		stub.tm = tm
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return stub, nil })

		tm.StartStopKeeper(env.st, authorityUser, traderID)
		select {
		case <-stub.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("keeper did not enter sync pass")
		}
	})

	var writeErr error
	select {
	case writeErr = <-stub.results:
	case <-time.After(5 * time.Second):
		t.Fatal("keeper write did not finish during teardown")
	}
	require.NoError(t, writeErr, "keeper DB write must complete before teardown closes the store")
}
