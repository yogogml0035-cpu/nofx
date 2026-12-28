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
		{"recovery: ok summary passes", func() error { return expectRecoveryPass(summary("ok", 0, nil, nil, nil)) }},
		{"recovery: recovered below expected fails", func() error {
			s := summary("ok", 0, nil, nil, nil)
			s.Recovered = 1
			return expectRecoveryFail(s, "recovered=1 expected=2")
		}},
		{"recovery: expected zero fails", func() error {
			s := summary("ok", 0, nil, nil, nil)
			s.Expected = 0
			s.Recovered = 0
			return expectRecoveryFail(s, "expects nothing")
		}},
		{"recovery: restricted with conflicts and pending fails", func() error {
			return expectRecoveryFail(summary("restricted", 0, []string{"trader-a"}, []string{"order-1"}, nil), "conflicts")
		}},
		{"recovery: failed status fails", func() error {
			return expectRecoveryFail(summary("failed", 0, nil, nil, []string{"trader-b"}), "failed")
		}},
		{"recovery: restarted user-stopped trader fails", func() error {
			return expectRecoveryFail(summary("ok", 1, nil, nil, nil), "restarted")
		}},
		{"recovery: ok with a pending object fails", func() error {
			return expectRecoveryFail(summary("ok", 0, nil, []string{"order-2"}, nil), "incomplete")
		}},
		{"recovery: ok with a restricted object fails", func() error {
			return expectRecoveryFail(summary("ok", 0, nil, nil, []string{"trader-c"}), "incomplete")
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

func summary(status string, wronglyRestarted int, conflicts, pending, restricted []string) RecoverySummary {
	if conflicts == nil {
		conflicts = []string{}
	}
	if pending == nil {
		pending = []string{}
	}
	if restricted == nil {
		restricted = []string{}
	}
	return RecoverySummary{
		Status: status, Phase: "running", Expected: 2, Recovered: 2,
		WronglyRestarted: wronglyRestarted, Conflicts: conflicts, Pending: pending, Restricted: restricted,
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
