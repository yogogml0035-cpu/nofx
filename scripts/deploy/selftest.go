package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nofx/accountlock"
)

type selfTestCase struct {
	name string
	fn   func() error
}

func runSelfTest(args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("self-test takes no arguments")
	}
	defer cleanupTempDirs()
	failures := 0
	for _, tc := range selfTestCases() {
		if err := tc.fn(); err != nil {
			failures++
			fmt.Printf("FAIL %s: %v\n", tc.name, err)
			continue
		}
		fmt.Printf("PASS %s\n", tc.name)
	}
	if failures > 0 {
		return fmt.Errorf("%d self-test case(s) failed", failures)
	}
	fmt.Println("deploy self-test passed")
	return nil
}

func selfTestCases() []selfTestCase {
	return []selfTestCase{
		{"recovery: ready summary passes", func() error { return expectRecoveryPass(summary("ready", 0, nil, nil, nil)) }},
		{"recovery: recovered below expected fails", func() error {
			s := summary("ready", 0, nil, nil, nil)
			s.Recovered = 1
			return expectRecoveryFail(s, "recovered=1 expected=2")
		}},
		{"recovery: expected zero fails", func() error {
			s := summary("ready", 0, nil, nil, nil)
			s.Expected = 0
			s.Recovered = 0
			return expectRecoveryFail(s, "expects nothing")
		}},
		{"recovery: restricted with conflicts and pending fails", func() error {
			return expectRecoveryFail(summary("restricted", 0, []RecoveryConflict{{AccountKey: "acct-a", ConflictKind: "multiple_desired_running", Reason: "multiple_desired_running"}}, []string{"order-1"}, nil), "conflicts")
		}},
		{"recovery: failed status fails", func() error {
			return expectRecoveryFail(summary("failed", 0, nil, nil, []string{"trader-b"}), "failed")
		}},
		{"recovery: restarted user-stopped trader fails", func() error {
			return expectRecoveryFail(summary("ready", 1, nil, nil, nil), "restarted")
		}},
		{"recovery: ready with a pending object fails", func() error {
			return expectRecoveryFail(summary("ready", 0, nil, []string{"order-2"}, nil), "incomplete")
		}},
		{"recovery: ready with a restricted object fails", func() error {
			return expectRecoveryFail(summary("ready", 0, nil, nil, []string{"trader-c"}), "incomplete")
		}},
		{"recovery: missing endpoint fails", func() error {
			return expectRecoveryFail(rawSummary(http.StatusNotFound, `{"error":"not found"}`), "404")
		}},
		{"recovery: server error fails", func() error {
			return expectRecoveryFail(rawSummary(http.StatusInternalServerError, `boom`), "500")
		}},
		{"recovery: invalid JSON fails", func() error {
			return expectRecoveryFail(rawSummary(http.StatusOK, `not-json`), "invalid JSON")
		}},
		{"recovery: unreachable endpoint fails", func() error {
			_, err := CheckRecovery(context.Background(), "http://127.0.0.1:1/api/workspace/recovery", "", time.Second)
			if err == nil {
				return fmt.Errorf("unreachable endpoint passed")
			}
			return nil
		}},
		{"update: port move fails", func() error {
			return expectTargetFail(harnessState("18999", "1", "1", "abc"), harnessState("18884", "1", "1", "abc"), false, false, "moved its published ports")
		}},
		{"update: port move passes when expected", func() error {
			return compareTargetState("harness", harnessState("18999", "1", "1", "abc"), harnessState("18884", "1", "1", "abc"), false, true)
		}},
		{"update: protocol change after the build needs coordination", func() error {
			return expectTargetFail(harnessState("18999", "1", "1", "abc"), harnessState("18999", "2", "1", "abc"), false, false, "coordinated update")
		}},
		{"update: protocol change passes when coordinated", func() error {
			return compareTargetState("harness", harnessState("18999", "1", "1", "abc"), harnessState("18999", "2", "1", "abc"), true, false)
		}},
		{"update: artifact shape change fails even when coordinated", func() error {
			before, after := harnessState("18999", "1", "1", "abc"), harnessState("18999", "1", "1", "abc")
			after.Labels[labelBinaries] = "nofx"
			return expectTargetFail(before, after, true, true, "artifact shape")
		}},
		{"update: unknown provenance fails even when coordinated", func() error {
			return expectTargetFail(harnessState("18999", "1", "1", "abc"), harnessState("18999", "1", "1", "unknown"), true, true, labelRevision)
		}},
		{"update: a new revision passes", func() error {
			return compareTargetState("harness", harnessState("18999", "1", "1", "abc"), harnessState("18999", "1", "1", "def"), false, false)
		}},
		{"update: the frontend carries no artifact labels to gate", func() error {
			return compareTargetState("frontend", containerState{}, containerState{}, false, false)
		}},
		{"volume: init and check pass", func() error {
			dir := mustTempDir()
			if err := accountlock.InitVolume(dir, "vol-test", "main", "dev"); err != nil {
				return err
			}
			return CheckVolume(dir, "vol-test", []string{"main", "dev"})
		}},
		{"volume: wrong volume id fails", func() error {
			dir := mustTempDir()
			if err := accountlock.InitVolume(dir, "vol-test", "main"); err != nil {
				return err
			}
			if err := CheckVolume(dir, "other", []string{"main"}); err == nil {
				return fmt.Errorf("wrong volume id passed")
			}
			return nil
		}},
		{"volume: unregistered deployment fails", func() error {
			dir := mustTempDir()
			if err := accountlock.InitVolume(dir, "vol-test", "main"); err != nil {
				return err
			}
			if err := CheckVolume(dir, "vol-test", []string{"main", "dev"}); err == nil {
				return fmt.Errorf("unregistered deployment passed")
			}
			return nil
		}},
		{"volume: duplicate deployment ids fail", func() error {
			dir := mustTempDir()
			if err := accountlock.InitVolume(dir, "vol-test", "main"); err != nil {
				return err
			}
			if err := CheckVolume(dir, "vol-test", []string{"main", "main"}); err == nil {
				return fmt.Errorf("duplicate deployment ids passed")
			}
			return nil
		}},
		{"handoff: verified evidence releases the account", func() error {
			dir, key := initAssignedVolume()
			evidence := filepath.Join(dir, "evidence.json")
			if err := writeEvidence(evidence, key, "main", 0, 0); err != nil {
				return err
			}
			if err := runHandoff([]string{
				"--dir", dir, "--account-key", key, "--from", "main", "--to", "dev",
				"--handoff-id", "h1", "--evidence", evidence,
			}); err != nil {
				return err
			}
			owner, err := accountlock.ReadOwner(dir, key)
			if err != nil {
				return err
			}
			if owner == nil || owner.State != accountlock.OwnerReleased {
				return fmt.Errorf("owner was not released: %+v", owner)
			}
			return nil
		}},
		{"handoff: live writer refuses", func() error {
			dir, key := initAssignedVolume()
			evidence := filepath.Join(dir, "evidence.json")
			if err := writeEvidence(evidence, key, "main", 1, 0); err != nil {
				return err
			}
			err := runHandoff([]string{
				"--dir", dir, "--account-key", key, "--from", "main", "--to", "dev",
				"--handoff-id", "h2", "--evidence", evidence,
			})
			if err == nil || !strings.Contains(err.Error(), "live writer") {
				return fmt.Errorf("live writer passed: %v", err)
			}
			return nil
		}},
		{"handoff: pending action refuses", func() error {
			dir, key := initAssignedVolume()
			evidence := filepath.Join(dir, "evidence.json")
			if err := writeEvidence(evidence, key, "main", 0, 2); err != nil {
				return err
			}
			err := runHandoff([]string{
				"--dir", dir, "--account-key", key, "--from", "main", "--to", "dev",
				"--handoff-id", "h3", "--evidence", evidence,
			})
			if err == nil || !strings.Contains(err.Error(), "pending action") {
				return fmt.Errorf("pending action passed: %v", err)
			}
			return nil
		}},
	}
}

func summary(status string, wronglyRestarted int, conflicts []RecoveryConflict, pending, restricted []string) RecoverySummary {
	if conflicts == nil {
		conflicts = []RecoveryConflict{}
	}
	if pending == nil {
		pending = []string{}
	}
	if restricted == nil {
		restricted = []string{}
	}
	return RecoverySummary{
		Status: status, Phase: status, Expected: 2, Recovered: 2,
		WronglyRestarted: wronglyRestarted,
		ConflictCount:    len(conflicts),
		PendingCount:     len(pending),
		RestrictedCount:  len(restricted),
		Conflicts:        conflicts,
		Pending:          pending,
		Restricted:       restricted,
	}
}

func rawSummary(status int, body string) RecoverySummary {
	return RecoverySummary{Status: fmt.Sprintf("%d:%s", status, body)}
}

func expectRecoveryPass(s RecoverySummary) error {
	_, err := checkAgainstServer(s)
	return err
}

func expectRecoveryFail(s RecoverySummary, want string) error {
	_, err := checkAgainstServer(s)
	if err == nil {
		return fmt.Errorf("summary %+v passed", s)
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		return fmt.Errorf("error %q does not mention %q", err, want)
	}
	return nil
}

// harnessState is one Harness container's ports and labels, keyed by host port
// and the three compatibility labels plus the build revision.
func harnessState(port, protocol, storage, revision string) containerState {
	return containerState{
		Ports: []string{"127.0.0.1:" + port + "->8787/tcp"},
		Labels: map[string]string{
			labelHarnessProtocol: protocol, labelStorageSchema: storage,
			labelBinaries: expectedBinaries, labelRevision: revision,
		},
	}
}

func expectTargetFail(before, after containerState, coordinated, expectPortChange bool, want string) error {
	err := compareTargetState("harness", before, after, coordinated, expectPortChange)
	if err == nil {
		return fmt.Errorf("target state change passed")
	}
	if !strings.Contains(err.Error(), want) {
		return fmt.Errorf("error %q does not mention %q", err, want)
	}
	return nil
}

// checkAgainstServer feeds a summary through a real HTTP server so the check
// exercises status codes and body parsing, not just the Pass method.
func checkAgainstServer(s RecoverySummary) (RecoverySummary, error) {
	if strings.Contains(s.Status, ":") {
		parts := strings.SplitN(s.Status, ":", 2)
		var status int
		if _, err := fmt.Sscanf(parts[0], "%d", &status); err != nil {
			return s, err
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(parts[1]))
		}))
		defer srv.Close()
		return CheckRecovery(context.Background(), srv.URL, "", 2*time.Second)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	return CheckRecovery(context.Background(), srv.URL, "", 2*time.Second)
}

func initAssignedVolume() (string, string) {
	dir := mustTempDir()
	if err := accountlock.InitVolume(dir, "vol-test", "main", "dev"); err != nil {
		panic(err)
	}
	key := "account-key-test"
	if err := accountlock.RecordOwner(dir, accountlock.Owner{
		AccountKey: key, DeploymentID: "main", State: accountlock.OwnerAssigned,
	}); err != nil {
		panic(err)
	}
	return dir, key
}

var tempDirs []string

func mustTempDir() string {
	dir, err := os.MkdirTemp("", "deploy-selftest-")
	if err != nil {
		panic(err)
	}
	tempDirs = append(tempDirs, dir)
	return dir
}

func cleanupTempDirs() {
	for _, dir := range tempDirs {
		_ = os.RemoveAll(dir)
	}
	tempDirs = nil
}

func writeEvidence(path, accountKey, from string, liveWriters, pending int) error {
	raw, err := json.Marshal(handoffEvidence{
		AccountKey: accountKey, From: from, LiveWriters: liveWriters, PendingAction: pending,
		VerifiedFrom: "test-db", VerifiedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
