package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nofx/accountlock"
)

// The same cases back the CLI self-test that make infra-check runs, so a
// failing contract cannot pass the gate either way.
func TestSelfTestCases(t *testing.T) {
	t.Cleanup(cleanupTempDirs)
	for _, tc := range selfTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.fn(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompareCompatibility(t *testing.T) {
	cases := []struct {
		name, service, curProto, curStore, newProto, newStore string
		coordinated                                           bool
		wantErr                                               string
	}{
		{"same artifact", "nofx", "1", "1", "1", "1", false, ""},
		{"frontend is not gated", "frontend", "1", "1", "2", "2", false, ""},
		{"protocol change needs coordination", "nofx", "1", "1", "2", "1", false, "coordinated update"},
		{"protocol change allowed when coordinated", "nofx", "1", "1", "2", "1", true, ""},
		{"backend storage change needs coordination", "nofx", "1", "1", "1", "2", false, "coordinated update"},
		{"harness storage change is not gated", "harness", "1", "1", "1", "2", false, ""},
		{"harness protocol change needs coordination", "nofx-harness", "1", "1", "2", "1", false, "coordinated update"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := compareCompatibility(tc.service, tc.curProto, tc.curStore, tc.newProto, tc.newStore, tc.coordinated)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error mentioning %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestCheckVolumeRejectsStaleDeployment(t *testing.T) {
	dir := mustTempDir()
	if err := accountlock.InitVolume(dir, "vol-test", "main", "dev"); err != nil {
		t.Fatal(err)
	}
	// A record for a deployment the operator no longer expects is stale.
	stale := `{"deployment_id":"old-stack","volume_id":"vol-test","registered_at":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "deployments", "old-stack.json"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckVolume(dir, "vol-test", []string{"main", "dev"}); err == nil {
		t.Fatal("stale deployment record passed")
	}
}
