//go:build test

package faultinject

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestE18ExitPoints(t *testing.T) {
	if point := os.Getenv("NOFX_E18_HELPER"); point != "" {
		_ = standInReplacement(log.New(os.Stderr, "", 0))
		return
	}
	for _, point := range []string{PointBeforeCancel, PointAfterCancelBeforeNew, PointAfterNewActive} {
		t.Run(point, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=TestE18ExitPoints")
			cmd.Env = append(os.Environ(), "NOFX_E18_HELPER=1", Env+"="+point)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr, "expected an exit, got stderr: %s", stderr.String())
			require.Equal(t, ExitCode, exitErr.ExitCode(), "stderr: %s", stderr.String())
			require.Contains(t, stderr.String(), "faultinject: exit "+point)
			require.Contains(t, stderr.String(), "reached "+point)
			for _, later := range pointsAfter(point) {
				require.NotContains(t, stderr.String(), "reached "+later, "exit must stop before %s", later)
			}
		})
	}
	t.Run("control reaches all three", func(t *testing.T) {
		var buf bytes.Buffer
		require.Equal(t, "done", standInReplacement(log.New(&buf, "", 0)))
		for _, point := range []string{PointBeforeCancel, PointAfterCancelBeforeNew, PointAfterNewActive} {
			require.Contains(t, buf.String(), "reached "+point)
		}
	})
}

func pointsAfter(point string) []string {
	all := []string{PointBeforeCancel, PointAfterCancelBeforeNew, PointAfterNewActive}
	for i, candidate := range all {
		if candidate == point {
			return all[i+1:]
		}
	}
	return nil
}

func TestAtIgnoresOtherPoints(t *testing.T) {
	t.Setenv(Env, PointAfterNewActive)
	require.NotPanics(t, func() { At(PointBeforeCancel) })
	require.NotPanics(t, func() { At("unknown") })
}
