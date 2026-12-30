//go:build test

package faultinject

import (
	"fmt"
	"os"
)

// ExitCode is the process exit code used by every injected exit.
const ExitCode = 77

// At exits the process when Env equals point.
func At(point string) {
	if os.Getenv(Env) != point {
		return
	}
	fmt.Fprintf(os.Stderr, "faultinject: exit %s\n", point)
	os.Exit(ExitCode)
}

// BeforeCancelOld is the exit before the old protection order is cancelled.
func BeforeCancelOld() { At(PointBeforeCancel) }

// AfterCancelOldBeforeNew is the exit after the old order is cancelled and
// before the replacement order is placed.
func AfterCancelOldBeforeNew() { At(PointAfterCancelBeforeNew) }

// AfterNewActive is the exit after the replacement order takes effect.
func AfterNewActive() { At(PointAfterNewActive) }
