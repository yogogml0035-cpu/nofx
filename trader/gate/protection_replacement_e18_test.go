//go:build test

package gate

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/faultinject"
	"nofx/store"
	"nofx/trader/types"
)

type printingStageRecorder struct {
	store *store.ProtectionReplacementStore
	log   *log.Logger
}

func (r *printingStageRecorder) CreateOrGetProtectionReplacement(repl *store.ProtectionReplacement) (*store.ProtectionReplacement, error) {
	got, err := r.store.CreateOrGetProtectionReplacement(repl)
	r.log.Printf("stage=%s", store.ProtectionStagePlanned)
	return got, err
}

func (r *printingStageRecorder) UpdateProtectionReplacementStage(id, stage string, upd store.ProtectionReplacementUpdate) error {
	err := r.store.UpdateProtectionReplacementStage(id, stage, upd)
	r.log.Printf("stage=%s", stage)
	return err
}

// runE18Replacement performs the real cancel-old -> place-new replacement with
// a recorder that prints each persisted stage. The faultinject hooks exit the
// child at the selected boundary.
func runE18Replacement(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendIneffective = true
	mock.mu.Unlock()
	st, err := store.New(filepath.Join(t.TempDir(), "e18.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	gt.SetProtectionStageRecorder(&printingStageRecorder{store: st.ProtectionReplacement(), log: log.New(os.Stderr, "", 0)})
	_, err = gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
		ReplacementID: "pr-e18", IntentID: "intent-e18", AccountKey: "acct-e18", TraderID: "trader-e18",
		LifecycleID: "lc-e18", LifecycleRevision: 1,
	})
	require.NoError(t, err)
}

// E18: each exit point is reachable in the real replacement path, and the
// stage before it is already durable.
func TestE18ProtectionReplacementExitPoints(t *testing.T) {
	if os.Getenv("NOFX_E18_GATE_HELPER") != "" {
		runE18Replacement(t)
		return
	}
	for _, point := range []string{
		faultinject.PointBeforeCancel,
		faultinject.PointAfterCancelBeforeNew,
		faultinject.PointAfterNewActive,
	} {
		t.Run(point, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=TestE18ProtectionReplacementExitPoints")
			cmd.Env = append(os.Environ(), "NOFX_E18_GATE_HELPER=1", faultinject.Env+"="+point)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr, "stderr: %s", stderr.String())
			require.Equal(t, faultinject.ExitCode, exitErr.ExitCode(), "stderr: %s", stderr.String())
			require.Contains(t, stderr.String(), "stage="+store.ProtectionStagePlanned)
			switch point {
			case faultinject.PointBeforeCancel:
				require.NotContains(t, stderr.String(), "stage="+store.ProtectionStageOldCancelled)
			case faultinject.PointAfterCancelBeforeNew:
				require.Contains(t, stderr.String(), "stage="+store.ProtectionStageOldCancelled)
				require.NotContains(t, stderr.String(), "stage="+store.ProtectionStageNewPlaced)
			case faultinject.PointAfterNewActive:
				require.Contains(t, stderr.String(), "stage="+store.ProtectionStageConfirmed)
			}
		})
	}
}
