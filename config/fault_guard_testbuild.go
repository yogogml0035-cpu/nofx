//go:build test

package config

// rejectFaultInjectionEnv is a no-op in the test builds the rehearsal rig uses.
func rejectFaultInjectionEnv() error { return nil }
