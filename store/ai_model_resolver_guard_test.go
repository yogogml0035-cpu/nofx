package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func newResolverGuardStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "resolver-guard.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// F3: an explicit provider must not rewrite a resolved row that belongs to a
// different provider.
func TestUpsertWithProviderRejectsCrossProviderRow(t *testing.T) {
	st := newResolverGuardStore(t)
	require.NoError(t, st.AIModel().Create("user-1", "qwen", "Qwen", "deepseek", true, "sk-original", ""))

	_, err := st.AIModel().UpsertWithProvider(
		"user-1", "qwen", "qwen", "Hijacked", true, "sk-injected", "", "", "", ModelCapabilityUpdate{},
	)
	require.ErrorContains(t, err, "belongs to provider")

	stored, err := st.AIModel().Get("user-1", "qwen")
	require.NoError(t, err)
	require.Equal(t, "deepseek", stored.Provider)
	require.Equal(t, "Qwen", stored.Name, "a rejected write must not rename the row")
}

// B P3: a provider slug matching multiple rows must be rejected instead of
// arbitrarily updating the first row.
func TestResolveUpdateTargetRejectsAmbiguousProvider(t *testing.T) {
	st := newResolverGuardStore(t)
	require.NoError(t, st.AIModel().Create("user-1", "deepseek-1", "First", "deepseek", true, "sk-1", ""))
	require.NoError(t, st.AIModel().Create("user-1", "deepseek-2", "Second", "deepseek", true, "sk-2", ""))

	_, err := st.AIModel().ResolveUpdateTarget("user-1", "deepseek")
	require.ErrorIs(t, err, ErrAmbiguousModelProvider)

	// Exact ids still resolve without ambiguity.
	target, err := st.AIModel().ResolveUpdateTarget("user-1", "deepseek-2")
	require.NoError(t, err)
	require.NotNil(t, target)
	require.Equal(t, "deepseek-2", target.ID)
}
