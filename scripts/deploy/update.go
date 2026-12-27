package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// runUpdateService builds, re-tags and recreates exactly one service. Every
// other container ID must stay unchanged. A protocol or storage label change
// refuses the update unless --coordinated says the whole stack moves together.
func runUpdateService(args []string) error {
	fs := flag.NewFlagSet("update-service", flag.ExitOnError)
	composeFiles := fs.String("compose-files", "", "comma-separated Compose files")
	project := fs.String("project", "", "Compose project name")
	service := fs.String("service", "", "target service")
	newImage := fs.String("new-image", "", "image tag after the update")
	coordinated := fs.Bool("coordinated", false, "allow a protocol or storage change")
	noBuild := fs.Bool("no-build", false, "skip docker compose build")
	dryRun := fs.Bool("dry-run", false, "print the plan without changing anything")
	evidence := fs.String("evidence", "", "write before/after container IDs here")
	writeImageTo := fs.String("write-image-to", "", "persist the new image tag in this Compose file")
	timeout := fs.Duration("timeout", 3*time.Minute, "health wait")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *composeFiles == "" || *project == "" || *service == "" || *newImage == "" {
		return fmt.Errorf("--compose-files, --project, --service and --new-image are required")
	}
	files := strings.Split(*composeFiles, ",")
	cfg, err := readComposeConfig(files...)
	if err != nil {
		return err
	}
	target, ok := cfg.Services[*service]
	if !ok {
		return fmt.Errorf("service %q is not in %s", *service, *composeFiles)
	}
	before, err := recordContainerIDs(*project, files, cfg)
	if err != nil {
		return err
	}
	if strings.TrimSpace(before[*service]) == "" {
		return fmt.Errorf("service %q is not running; start the stack before a single-service update", *service)
	}
	if err := checkUpdateCompatibility(*service, target.Image, *newImage, *coordinated); err != nil {
		return err
	}
	if *dryRun {
		fmt.Printf("dry-run: service=%s image=%s -> %s files=%v project=%s build=%v\n",
			*service, target.Image, *newImage, files, *project, !*noBuild)
		return nil
	}
	if !*noBuild {
		if out, err := composeCommand(*project, files, "build", *service); err != nil {
			return fmt.Errorf("build %s: %v: %s", *service, err, strings.TrimSpace(out))
		}
	}
	if target.Image != "" && target.Image != *newImage {
		if out, err := exec.Command("docker", "tag", target.Image, *newImage).CombinedOutput(); err != nil {
			return fmt.Errorf("tag %s as %s: %v: %s", target.Image, *newImage, err, strings.TrimSpace(string(out)))
		}
	}
	upFiles := files
	if *writeImageTo != "" {
		// Persist the tag in the coordinator's Compose file.
		if err := setServiceImage(*writeImageTo, *service, *newImage); err != nil {
			return err
		}
	} else {
		// Default: never rewrite a repository Compose file. Recreate with a
		// temporary image override and leave the source untouched.
		override, err := os.CreateTemp("", "nofx-update-*.yml")
		if err != nil {
			return err
		}
		overrideName := override.Name()
		defer os.Remove(overrideName)
		if _, err := fmt.Fprintf(override, "services:\n  %s:\n    image: %s\n", *service, *newImage); err != nil {
			_ = override.Close()
			return err
		}
		if err := override.Close(); err != nil {
			return err
		}
		upFiles = append(append([]string{}, files...), overrideName)
	}
	if out, err := composeCommand(*project, upFiles, "up", "-d", "--no-deps", "--force-recreate", *service); err != nil {
		return fmt.Errorf("recreate %s: %v: %s", *service, err, strings.TrimSpace(out))
	}
	if err := waitServiceHealthy(*project, upFiles, *service, *timeout); err != nil {
		return err
	}
	after, err := recordContainerIDs(*project, files, cfg)
	if err != nil {
		return err
	}
	var changed []string
	for name, id := range after {
		if before[name] != id {
			changed = append(changed, name)
		}
	}
	for name, id := range before {
		if _, ok := after[name]; !ok && id != "" {
			changed = append(changed, name+"(gone)")
		}
	}
	if len(changed) != 1 || changed[0] != *service {
		return fmt.Errorf("single-service update changed %v, want only %s", changed, *service)
	}
	report := formatIDReport(before, after)
	fmt.Print(report)
	if *evidence != "" {
		if err := os.MkdirAll(filepath.Dir(*evidence), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(*evidence, []byte(report), 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("updated only %s to %s\n", *service, *newImage)
	return nil
}

// checkUpdateCompatibility refuses a protocol or storage change across a
// single-service update. A backend or Harness image that is not the
// three-service artifact is refused outright.
func checkUpdateCompatibility(service, currentImage, newImage string, coordinated bool) error {
	isHarness := strings.Contains(service, "harness")
	isBackend := service == "nofx" || strings.Contains(service, "backend") || strings.HasSuffix(service, "-nofx") || service == "nofx-peer"
	if !isHarness && !isBackend {
		return nil
	}
	newProtocol, newStorage, err := imageProtocolLabels(newImage)
	if err != nil {
		return err
	}
	currentProtocol, currentStorage, err := imageProtocolLabels(currentImage)
	if err != nil {
		return err
	}
	return compareCompatibility(service, currentProtocol, currentStorage, newProtocol, newStorage, coordinated)
}

// compareCompatibility is the pure compatibility verdict: the Harness protocol
// must match for any backend or Harness image, and the storage schema must
// match for a backend. A change is only allowed as a coordinated update.
func compareCompatibility(service, currentProtocol, currentStorage, newProtocol, newStorage string, coordinated bool) error {
	isHarness := strings.Contains(service, "harness")
	isBackend := service == "nofx" || strings.Contains(service, "backend") || strings.HasSuffix(service, "-nofx") || service == "nofx-peer"
	if !isHarness && !isBackend {
		return nil
	}
	if currentProtocol == newProtocol && (!isBackend || currentStorage == newStorage) {
		return nil
	}
	if coordinated {
		fmt.Printf("coordinated update: protocol %s->%s storage %s->%s\n",
			currentProtocol, newProtocol, currentStorage, newStorage)
		return nil
	}
	return fmt.Errorf("service %s needs a coordinated update: protocol %s->%s storage %s->%s; rerun with --coordinated after updating the whole stack",
		service, currentProtocol, newProtocol, currentStorage, newStorage)
}

func composeCommand(project string, files []string, name string, args ...string) (string, error) {
	full := []string{"compose", "-p", project}
	for _, file := range files {
		full = append(full, "-f", file)
	}
	full = append(full, name)
	full = append(full, args...)
	out, err := exec.Command("docker", full...).CombinedOutput()
	return string(out), err
}

func recordContainerIDs(project string, files []string, cfg composeConfig) (map[string]string, error) {
	ids := make(map[string]string, len(cfg.Services))
	for service := range cfg.Services {
		out, err := composeCommand(project, files, "ps", "-q", service)
		if err != nil {
			return nil, fmt.Errorf("ps %s: %v: %s", service, err, strings.TrimSpace(out))
		}
		ids[service] = strings.TrimSpace(out)
	}
	return ids, nil
}

func waitServiceHealthy(project string, files []string, service string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := composeCommand(project, files, "ps", "-q", service)
		if err == nil {
			cid := strings.TrimSpace(out)
			if cid != "" {
				status, _ := exec.Command("docker", "inspect", "-f",
					"{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}", cid).Output()
				switch strings.TrimSpace(string(status)) {
				case "healthy":
					return nil
				case "unhealthy", "exited", "dead":
					return fmt.Errorf("service %s is %s after the update", service, strings.TrimSpace(string(status)))
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("service %s did not become healthy in %s", service, timeout)
}

func formatIDReport(before, after map[string]string) string {
	var b strings.Builder
	b.WriteString("service before after\n")
	for _, service := range sortedKeys(before) {
		fmt.Fprintf(&b, "%s %s %s\n", service, before[service], after[service])
	}
	return b.String()
}

func sortedKeys(in map[string]string) []string {
	out := make([]string, 0, len(in))
	for key := range in {
		out = append(out, key)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
