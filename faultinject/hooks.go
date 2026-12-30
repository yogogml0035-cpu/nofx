//go:build !test

package faultinject

// At is a no-op in production builds. The test-build implementation in
// hooks_testbuild.go exits the process when Env matches point.
func At(string) {}

// BeforeCancelOld is the exit before the old protection order is cancelled.
func BeforeCancelOld() {}

// AfterCancelOldBeforeNew is the exit after the old order is cancelled and
// before the replacement order is placed.
func AfterCancelOldBeforeNew() {}

// AfterNewActive is the exit after the replacement order takes effect.
func AfterNewActive() {}
