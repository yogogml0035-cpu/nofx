package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os/exec"
	"strings"
)

// Artifact labels baked by docker/Dockerfile.backend.
const (
	labelBinaries         = "io.nofx.image.binaries"
	labelHarnessProtocol  = "io.nofx.harness.protocol"
	labelStorageSchema    = "io.nofx.storage.schema"
	expectedBinaries      = "nofx,harness"
)

func runImage(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return fmt.Errorf("usage: deploy image check --image <ref>")
	}
	fs := flag.NewFlagSet("image check", flag.ExitOnError)
	ref := fs.String("image", "", "image reference")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(*ref) == "" {
		return fmt.Errorf("--image is required")
	}
	if err := CheckImage(*ref); err != nil {
		return err
	}
	fmt.Printf("image %s is the three-service artifact (nofx + harness)\n", *ref)
	return nil
}

// ImageLabels reads the artifact labels of an image.
func ImageLabels(ref string) (map[string]string, error) {
	out, err := exec.Command("docker", "image", "inspect", ref, "--format", "{{json .Config.Labels}}").Output()
	if err != nil {
		return nil, fmt.Errorf("inspect image %s: %w", ref, err)
	}
	var labels map[string]string
	if err := json.Unmarshal(out, &labels); err != nil {
		return nil, fmt.Errorf("image %s labels are not valid JSON: %w", ref, err)
	}
	return labels, nil
}

// CheckImage refuses a legacy two-service image: the labels must name both
// binaries and the protocol/storage contract, and both binaries must exist and
// be executable inside the image.
func CheckImage(ref string) error {
	labels, err := ImageLabels(ref)
	if err != nil {
		return err
	}
	if labels[labelBinaries] != expectedBinaries {
		return fmt.Errorf("image %s is not the three-service artifact: label %s=%q, want %q",
			ref, labelBinaries, labels[labelBinaries], expectedBinaries)
	}
	for _, label := range []string{labelHarnessProtocol, labelStorageSchema} {
		if strings.TrimSpace(labels[label]) == "" {
			return fmt.Errorf("image %s has no %s label", ref, label)
		}
	}
	cmd := exec.Command("docker", "run", "--rm", "--entrypoint", "/bin/sh", ref,
		"-c", "test -x /app/nofx && test -x /app/harness")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("image %s does not carry both binaries: %v: %s", ref, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// imageProtocolLabels returns the compatibility labels the single-service
// update compares between the running and the new image.
func imageProtocolLabels(ref string) (protocol, storage string, err error) {
	labels, err := ImageLabels(ref)
	if err != nil {
		return "", "", err
	}
	protocol = strings.TrimSpace(labels[labelHarnessProtocol])
	storage = strings.TrimSpace(labels[labelStorageSchema])
	if protocol == "" || storage == "" {
		return "", "", fmt.Errorf("image %s is not the three-service artifact: missing %s/%s labels",
			ref, labelHarnessProtocol, labelStorageSchema)
	}
	return protocol, storage, nil
}
