//go:build !test

package faultinject

import (
	"bytes"
	"log"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProductionHooksAreNoOps(t *testing.T) {
	for _, point := range []string{PointBeforeCancel, PointAfterCancelBeforeNew, PointAfterNewActive, "unknown"} {
		t.Setenv(Env, point)
		var buf bytes.Buffer
		require.Equal(t, "done", standInReplacement(log.New(&buf, "", 0)), "point %s", point)
		require.Contains(t, buf.String(), "reached "+PointAfterNewActive)
	}
	t.Setenv(Env, "")
	require.Equal(t, "done", standInReplacement(log.New(os.Stderr, "", 0)))
}
