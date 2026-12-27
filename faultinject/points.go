// Package faultinject marks the process exits a rehearsal can trigger. The
// real exits live behind the `test` build tag; production builds get the
// no-op stubs in hooks.go and cannot reach them.
package faultinject

// Env is the process environment variable that selects one exit point.
const Env = "NOFX_FAULT_INJECT"

// E18 protection-replacement exit points, in replacement order.
const (
	PointBeforeCancel         = "before_cancel"
	PointAfterCancelBeforeNew = "after_cancel_before_new"
	PointAfterNewActive       = "after_new_active"
)
