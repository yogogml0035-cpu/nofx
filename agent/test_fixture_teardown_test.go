package agent

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
)

type teardownDrainBlockingStub struct {
	trader.Trader
	entered  chan struct{}
	release  chan struct{}
	wrote    chan struct{}
	inOnce   sync.Once
	outOnce  sync.Once
	endFlag  *atomic.Bool
	late     *atomic.Bool
	writeErr error
}

func (s *teardownDrainBlockingStub) GetPositions() ([]map[string]interface{}, error) { return nil, nil }
func (s *teardownDrainBlockingStub) ClearPositionsCache()                             {}

func (s *teardownDrainBlockingStub) SyncOrdersFromGate(traderID, _, _ string, st *store.Store) error {
	s.inOnce.Do(func() { close(s.entered) })
	select {
	case <-s.release:
	case <-time.After(10 * time.Second):
	}
	err := st.GormDB().Exec("UPDATE traders SET name = name WHERE id = ?", traderID).Error
	if s.endFlag.Load() {
		s.late.Store(true)
	}
	s.writeErr = err
	s.outOnce.Do(func() { close(s.wrote) })
	return err
}

func TestAgentFixtureTeardownDrainsDetachedKeeperWrites(t *testing.T) {
	var subtestEnded atomic.Bool
	var lateWrite atomic.Bool
	stub := &teardownDrainBlockingStub{
		entered: make(chan struct{}), release: make(chan struct{}), wrote: make(chan struct{}),
		endFlag: &subtestEnded, late: &lateWrite,
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(stub.release) }) }
	var detached *trader.AutoTrader
	t.Cleanup(func() {
		release()
		if detached != nil {
			detached.Stop()
		}
	})

	t.Run("keeper write drains before subtest store close and tempdir removal", func(t *testing.T) {
		a, st := newAgentTokenGateEnv(t, 1_000_000, true)
		startAgentTestTrader(t, a, st)
		instance, err := a.traderManager.GetTrader("trader-1")
		require.NoError(t, err)
		detached = instance

		a.traderManager.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
			return stub, nil
		})
		a.traderManager.StartStopKeeperFor(instance, st, "default", "trader-1")
		select {
		case <-stub.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("keeper did not enter its first sync pass")
		}

		a.traderManager.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
			return nil, errors.New("secondary keeper disabled in teardown probe")
		})
		require.NoError(t, st.Trader().MarkStopped("default", "trader-1", store.TraderStopReasonModelCapabilityReduced))
		a.traderManager.DetachTrader("trader-1")
		require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
		time.AfterFunc(400*time.Millisecond, release)
	})
	subtestEnded.Store(true)

	select {
	case <-stub.wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for blocked keeper store write after subtest teardown")
	}
	if detached != nil {
		detached.Stop()
	}
	assert.False(t, lateWrite.Load(), "keeper store write must drain before subtest teardown returns, not after")
	assert.NoError(t, stub.writeErr, "keeper store write must complete before st.Close (must not hit closed store)")
}

func TestAgentTokenGateFixtureWaitsForPendingRevoke(t *testing.T) {
	var releaseOnce sync.Once
	factoryEntered := make(chan struct{})
	releaseFactory := make(chan struct{})
	factoryDone := make(chan struct{})
	release := func() { releaseOnce.Do(func() { close(releaseFactory) }) }
	t.Cleanup(func() {
		release()
		select {
		case <-factoryDone:
		case <-time.After(5 * time.Second):
		}
	})

	t.Run("fixture waits for run-exited revoke pending at cleanup start", func(t *testing.T) {
		a, st := newAgentTokenGateEnv(t, 1_000_000, true)
		startAgentTestTrader(t, a, st)
		tm := a.traderManager
		inst, err := tm.GetTrader("trader-1")
		require.NoError(t, err)
		cfg, err := st.Trader().GetFullConfig("default", "trader-1")
		require.NoError(t, err)
		require.NotEmpty(t, cfg.Exchange.AccountKey)

		var factoryOnce sync.Once
		tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
			first := false
			factoryOnce.Do(func() { first = true; close(factoryEntered) })
			if first {
				<-releaseFactory
			}
			return nil, errors.New("revoke probe factory disabled")
		})
		go func() {
			defer close(factoryDone)
			tm.StartStopKeeperFor(inst, st, "default", "trader-1")
		}()
		select {
		case <-factoryEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("adapter factory did not enter execMu critical section")
		}

		inst.Stop()
		grant, err := st.AccountExecution().Get(cfg.Exchange.AccountKey)
		require.NoError(t, err)
		require.NotNil(t, grant)
		require.Equal(t, store.AccountExecutionGranted, grant.Status, "revoke must still be pending while execMu is held")
		time.AfterFunc(300*time.Millisecond, release)
	})
}
