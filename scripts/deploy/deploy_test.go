package main

import (
	"os"
	"strings"
	"testing"
)

// The same cases back the CLI self-test that make infra-check runs, so a
// failing contract cannot pass the gate either way.
func TestSelfTestCases(t *testing.T) {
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

func TestPrepareUpdateImageBuildsBeforeInspect(t *testing.T) {
	baseLabels := map[string]string{labelHarnessProtocol: "1", labelStorageSchema: "1"}

	t.Run("builds and tags unbuilt new image before inspecting labels", func(t *testing.T) {
		built := false
		var order []string
		err := prepareUpdateImage("nofx", "repo/backend:old", "repo/backend:new", false, false, baseLabels,
			func() error {
				order = append(order, "build")
				return nil
			},
			func() error {
				order = append(order, "tag")
				built = true
				return nil
			},
			func(ref string) (string, string, error) {
				order = append(order, "inspect:"+ref)
				if !built || ref != "repo/backend:new" {
					t.Fatalf("inspected %q before build/tag completed", ref)
				}
				return "1", "1", nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := strings.Join(order, ","); got != "build,tag,inspect:repo/backend:new" {
			t.Fatalf("call order = %q, want build,tag,inspect:repo/backend:new", got)
		}
	})

	t.Run("build failure skips tag and label inspection", func(t *testing.T) {
		err := prepareUpdateImage("nofx-harness", "repo/backend:old", "repo/backend:new", false, false, baseLabels,
			func() error { return os.ErrInvalid },
			func() error { t.Fatal("tag should not run after build failure"); return nil },
			func(string) (string, string, error) { t.Fatal("inspect should not run after build failure"); return "", "", nil },
		)
		if err != os.ErrInvalid {
			t.Fatalf("want build error, got %v", err)
		}
	})

	t.Run("protocol mismatch after build fails unless coordinated", func(t *testing.T) {
		err := prepareUpdateImage("nofx-harness", "repo/backend:same", "repo/backend:same", false, false, baseLabels,
			func() error { return nil },
			func() error { t.Fatal("tag should not run when image tag is unchanged"); return nil },
			func(string) (string, string, error) { return "2", "1", nil },
		)
		if err == nil || !strings.Contains(err.Error(), "coordinated update") {
			t.Fatalf("want coordinated update error, got %v", err)
		}
	})

	t.Run("no-build checks pre-built new image without overwriting tag", func(t *testing.T) {
		var inspected string
		err := prepareUpdateImage("nofx", "repo/backend:old", "repo/backend:new", true, false, baseLabels,
			func() error { t.Fatal("build should not run with noBuild"); return nil },
			func() error { t.Fatal("tag should not overwrite pre-built new image"); return nil },
			func(ref string) (string, string, error) {
				inspected = ref
				return "1", "1", nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if inspected != "repo/backend:new" {
			t.Fatalf("inspected %q, want repo/backend:new", inspected)
		}
	})

	t.Run("frontend skips label inspection", func(t *testing.T) {
		err := prepareUpdateImage("nofx-frontend", "repo/frontend:old", "repo/frontend:new", false, false, nil,
			func() error { return nil },
			func() error { return nil },
			func(string) (string, string, error) { t.Fatal("frontend should not inspect protocol labels"); return "", "", nil },
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
