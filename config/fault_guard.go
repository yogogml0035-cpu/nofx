//go:build !test

package config

import (
	"fmt"
	"log"
	"os"
	"strings"
)

// rejectFaultInjectionEnv keeps test-only exits out of production. A set
// variable is a configuration mistake, so the process refuses to start instead
// of silently ignoring it.
func rejectFaultInjectionEnv() error {
	value := strings.TrimSpace(os.Getenv("NOFX_FAULT_INJECT"))
	if value == "" {
		return nil
	}
	log.Printf("config: refusing to start with NOFX_FAULT_INJECT=%q: fault injection is test-build only", value)
	return fmt.Errorf("NOFX_FAULT_INJECT=%q is not allowed in a production build", value)
}
