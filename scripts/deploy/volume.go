package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nofx/accountlock"
)

func runVolume(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: deploy volume init|check ...")
	}
	switch args[0] {
	case "init":
		return runVolumeInit(args[1:])
	case "check":
		return runVolumeCheck(args[1:])
	default:
		return fmt.Errorf("unknown volume command %q", args[0])
	}
}

func runVolumeInit(args []string) error {
	fs := flag.NewFlagSet("volume init", flag.ExitOnError)
	dir := fs.String("dir", "", "lock volume directory")
	volumeID := fs.String("volume-id", "", "volume identity")
	var deployments []string
	fs.Func("deployment", "deployment ID allowed to use the volume (repeatable)", func(v string) error {
		deployments = append(deployments, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *volumeID == "" {
		return fmt.Errorf("--dir and --volume-id are required")
	}
	if len(deployments) == 0 {
		return fmt.Errorf("at least one --deployment is required")
	}
	if err := accountlock.InitVolume(*dir, *volumeID, deployments...); err != nil {
		return err
	}
	fmt.Printf("volume %s initialised at %s for deployments %v\n", *volumeID, *dir, deployments)
	return nil
}

func runVolumeCheck(args []string) error {
	fs := flag.NewFlagSet("volume check", flag.ExitOnError)
	dir := fs.String("dir", "", "lock volume directory")
	volumeID := fs.String("volume-id", "", "expected volume identity")
	var deployments []string
	fs.Func("deployment", "deployment ID that must be registered (repeatable)", func(v string) error {
		deployments = append(deployments, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *volumeID == "" {
		return fmt.Errorf("--dir and --volume-id are required")
	}
	if err := CheckVolume(*dir, *volumeID, deployments); err != nil {
		return err
	}
	fmt.Printf("volume %s ok: %d deployment(s) registered\n", *volumeID, len(deployments))
	return nil
}

// CheckVolume validates the marker, the deployment registrations and the
// uniqueness of the deployment IDs sharing the volume. It fails on a foreign
// marker, an unregistered deployment or a stale registration.
func CheckVolume(dir, volumeID string, deployments []string) error {
	marker, err := accountlock.ReadMarker(dir)
	if err != nil {
		return err
	}
	if marker.VolumeID != volumeID {
		return fmt.Errorf("volume %s is %q, expected %q", dir, marker.VolumeID, volumeID)
	}
	seen := make(map[string]bool, len(deployments))
	for _, id := range deployments {
		if seen[id] {
			return fmt.Errorf("deployment ID %q is registered twice", id)
		}
		seen[id] = true
		path := filepath.Join(dir, accountlock.DeploymentsDir, id+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("deployment %q is not registered on %s: %w", id, volumeID, err)
		}
		var record accountlock.Deployment
		if err := json.Unmarshal(raw, &record); err != nil {
			return fmt.Errorf("deployment %q has an invalid record: %w", id, err)
		}
		if record.DeploymentID != id || record.VolumeID != volumeID {
			return fmt.Errorf("deployment %q records %q on volume %q", id, record.DeploymentID, record.VolumeID)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, accountlock.DeploymentsDir))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !seen[name] {
			return fmt.Errorf("deployment %q is registered on %s but not expected; remove the stale record or include it", name, volumeID)
		}
	}
	return nil
}

func runHandoff(args []string) error {
	fs := flag.NewFlagSet("handoff", flag.ExitOnError)
	dir := fs.String("dir", "", "lock volume directory")
	accountKey := fs.String("account-key", "", "real account digest")
	from := fs.String("from", "", "current owning deployment")
	to := fs.String("to", "", "receiving deployment")
	handoffID := fs.String("handoff-id", "", "unique handoff ID")
	evidence := fs.String("evidence", "", "JSON verification record")
	reason := fs.String("reason", "", "operator reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *accountKey == "" || *from == "" || *to == "" || *handoffID == "" || *evidence == "" {
		return fmt.Errorf("--dir, --account-key, --from, --to, --handoff-id and --evidence are required")
	}
	if err := checkHandoffEvidence(*evidence, *accountKey, *from); err != nil {
		return err
	}
	if err := accountlock.Handoff(*dir, *accountKey, *from, *to, *handoffID, *reason); err != nil {
		return err
	}
	fmt.Printf("account %s released from %s to %s (handoff %s)\n", *accountKey, *from, *to, *handoffID)
	return nil
}

// handoffEvidence is the operator's verification record. The handoff refuses
// without proof that the original writer stopped and its pending actions were
// settled; the source field names where that proof came from.
type handoffEvidence struct {
	AccountKey    string `json:"account_key"`
	From          string `json:"from_deployment"`
	LiveWriters   int    `json:"live_writers"`
	PendingAction int    `json:"pending_actions"`
	OpenPositions int    `json:"open_positions"`
	OpenOrders    int    `json:"open_orders"`
	VerifiedFrom  string `json:"verified_from"`
	VerifiedAt    string `json:"verified_at"`
}

func checkHandoffEvidence(path, accountKey, from string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read handoff evidence: %w", err)
	}
	var evidence handoffEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil {
		return fmt.Errorf("handoff evidence is not valid JSON: %w", err)
	}
	if evidence.AccountKey != accountKey || evidence.From != from {
		return fmt.Errorf("handoff evidence names account %q on %q, not %q on %q",
			evidence.AccountKey, evidence.From, accountKey, from)
	}
	if evidence.VerifiedFrom == "" || evidence.VerifiedAt == "" {
		return fmt.Errorf("handoff evidence must name verified_from and verified_at")
	}
	if evidence.LiveWriters != 0 {
		return fmt.Errorf("handoff refused: %d live writer(s) remain on %s", evidence.LiveWriters, from)
	}
	if evidence.PendingAction != 0 {
		return fmt.Errorf("handoff refused: %d pending action(s) remain on %s", evidence.PendingAction, from)
	}
	return nil
}
