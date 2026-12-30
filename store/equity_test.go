package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEquityTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "equity.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestEquityStore_ScopedEdgeSnapshotsAreDeterministic(t *testing.T) {
	st := newEquityTestStore(t)
	t0 := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	save := func(traderID string, at time.Time, equity float64) {
		t.Helper()
		require.NoError(t, st.Equity().Save(&EquitySnapshot{
			TraderID: traderID, Timestamp: at, TotalEquity: equity, Balance: equity,
		}))
	}

	// trader-a: one early row, then two rows tied at the later timestamp (higher ID is newest).
	save("trader-a", t0, 100)
	save("trader-a", t0.Add(time.Minute), 120)
	save("trader-a", t0.Add(time.Minute), 125)
	// trader-c: two rows tied at the earliest timestamp (lower ID is oldest).
	save("trader-c", t0, 300)
	save("trader-c", t0, 310)
	// trader-b belongs to another user and must never leak into a scoped query.
	save("trader-b", t0.Add(time.Hour), 9999)

	scoped := []string{"trader-a", "trader-c", "trader-missing"}

	latest, err := st.Equity().GetLatestByTraderIDs(scoped)
	require.NoError(t, err)
	require.Len(t, latest, 2)
	assert.NotContains(t, latest, "trader-b")
	assert.Equal(t, int64(3), latest["trader-a"].ID, "latest tie resolves to the highest ID")
	assert.InDelta(t, 125.0, latest["trader-a"].TotalEquity, 1e-9)
	assert.Equal(t, int64(5), latest["trader-c"].ID)

	earliest, err := st.Equity().GetEarliestByTraderIDs(scoped)
	require.NoError(t, err)
	require.Len(t, earliest, 2)
	assert.NotContains(t, earliest, "trader-b")
	assert.Equal(t, int64(1), earliest["trader-a"].ID)
	assert.InDelta(t, 100.0, earliest["trader-a"].TotalEquity, 1e-9)
	assert.Equal(t, int64(4), earliest["trader-c"].ID, "earliest tie resolves to the lowest ID")

	empty, err := st.Equity().GetLatestByTraderIDs(nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}
