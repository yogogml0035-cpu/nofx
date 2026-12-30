package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// labelRevision is the commit the image was built from. An update expects it
// to move and refuses a backend or Harness image that lands on "unknown".
const labelRevision = "org.opencontainers.image.revision"

// runUpdateService builds, re-tags and recreates exactly one service. Every
// other container ID must stay unchanged, and the target's published ports and
// compatibility labels must survive unless the caller asked for the change.
func runUpdateService(args []string) error {
	fs := flag.NewFlagSet("update-service", flag.ExitOnError)
	composeFiles := fs.String("compose-files", "", "comma-separated Compose files")
	project := fs.String("project", "", "Compose project name")
	service := fs.String("service", "", "target service")
	newImage := fs.String("new-image", "", "image tag after the update")
	coordinated := fs.Bool("coordinated", false, "allow a protocol or storage change")
	expectPortChange := fs.Bool("expect-port-change", false, "allow the target's published host ports to move")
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
	if *dryRun {
		if *noBuild {
			if err := checkUpdateCompatibility(*service, target.Image, *newImage, *coordinated); err != nil {
				return err
			}
		}
		fmt.Printf("dry-run: service=%s image=%s -> %s files=%v project=%s build=%v\n",
			*service, target.Image, *newImage, files, *project, !*noBuild)
		return nil
	}
	before, err := recordContainerIDs(*project, files, cfg)
	if err != nil {
		return err
	}
	if strings.TrimSpace(before[*service]) == "" {
		return fmt.Errorf("service %q is not running; start the stack before a single-service update", *service)
	}
	targetBefore, err := inspectContainer(before[*service])
	if err != nil {
		return err
	}
	err = prepareUpdateImage(
		*service, target.Image, *newImage, *noBuild, *coordinated, targetBefore.Labels,
		func() error {
			if out, buildErr := composeCommand(*project, files, "build", *service); buildErr != nil {
				return fmt.Errorf("build %s: %v: %s", *service, buildErr, strings.TrimSpace(out))
			}
			return nil
		},
		func() error {
			if out, tagErr := exec.Command("docker", "tag", target.Image, *newImage).CombinedOutput(); tagErr != nil {
				return fmt.Errorf("tag %s as %s: %v: %s", target.Image, *newImage, tagErr, strings.TrimSpace(string(out)))
			}
			return nil
		},
		imageProtocolLabels,
	)
	if err != nil {
		return err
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
	targetAfter, err := inspectContainer(after[*service])
	if err != nil {
		return err
	}
	if err := compareTargetState(*service, targetBefore, targetAfter, *coordinated, *expectPortChange); err != nil {
		return err
	}
	report := formatUpdateReport(before, after, *service, targetBefore, targetAfter)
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

// containerState is what a single-service update must preserve for its target:
// the published host ports and the artifact labels of the running image.
type containerState struct {
	Ports  []string
	Labels map[string]string
}

// inspectContainer reads the running container's published ports and image
// labels. The image is resolved by ID, so a rebuild that moves the tag cannot
// rewrite the "before" picture.
func inspectContainer(cid string) (containerState, error) {
	var state containerState
	out, err := exec.Command("docker", "inspect", "-f", "{{json .NetworkSettings.Ports}}", cid).Output()
	if err != nil {
		return state, fmt.Errorf("inspect ports of container %s: %w", cid, err)
	}
	var bindings map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}
	if err := json.Unmarshal(out, &bindings); err != nil {
		return state, fmt.Errorf("ports of container %s are not valid JSON: %w", cid, err)
	}
	for target, hosts := range bindings {
		for _, host := range hosts {
			state.Ports = append(state.Ports, fmt.Sprintf("%s:%s->%s", host.HostIP, host.HostPort, target))
		}
	}
	slices.Sort(state.Ports)
	imageID, err := exec.Command("docker", "inspect", "-f", "{{.Image}}", cid).Output()
	if err != nil {
		return state, fmt.Errorf("inspect image of container %s: %w", cid, err)
	}
	state.Labels, err = ImageLabels(strings.TrimSpace(string(imageID)))
	return state, err
}

// compareTargetState is the post-update verdict for the recreated service:
// the published ports stay put unless the caller expects the move, the artifact
// shape never changes, the build provenance is never lost, and a protocol or
// storage change needs --coordinated exactly as it does before the build.
func compareTargetState(service string, before, after containerState, coordinated, expectPortChange bool) error {
	if !expectPortChange && !slices.Equal(before.Ports, after.Ports) {
		return fmt.Errorf("service %s moved its published ports %v -> %v; rerun with --expect-port-change only if the move is intended",
			service, before.Ports, after.Ports)
	}
	if before.Labels[labelBinaries] != after.Labels[labelBinaries] {
		return fmt.Errorf("service %s changed %s %q -> %q; a single-service update cannot change the artifact shape",
			service, labelBinaries, before.Labels[labelBinaries], after.Labels[labelBinaries])
	}
	if err := compareCompatibility(service,
		before.Labels[labelHarnessProtocol], before.Labels[labelStorageSchema],
		after.Labels[labelHarnessProtocol], after.Labels[labelStorageSchema], coordinated); err != nil {
		return err
	}
	if isHarnessOrBackend(service) {
		switch revision := strings.TrimSpace(after.Labels[labelRevision]); revision {
		case "", "unknown":
			return fmt.Errorf("service %s landed on an image with %s=%q; pass the build SHA (BUILD_SHA, or NOFX_ISO_BUILD_SHA in the iso rig) so the update keeps its provenance",
				service, labelRevision, revision)
		}
	}
	return nil
}

// prepareUpdateImage builds and tags the candidate before inspecting its
// compatibility labels so an unbuilt --new-image can be checked against the
// running container's image ID. With --no-build it validates the pre-built
// --new-image without overwriting it with the old tag.
func prepareUpdateImage(service, currentImage, newImage string, noBuild, coordinated bool, currentLabels map[string]string, buildFn, tagFn func() error, labelsFn func(string) (string, string, error)) error {
	if !noBuild {
		if err := buildFn(); err != nil {
			return err
		}
		if currentImage != "" && currentImage != newImage {
			if err := tagFn(); err != nil {
				return err
			}
		}
	}
	return checkNewImageCompatibility(service, currentLabels, newImage, coordinated, labelsFn)
}

func checkNewImageCompatibility(service string, currentLabels map[string]string, newImage string, coordinated bool, labelsFn func(string) (string, string, error)) error {
	if !isHarnessOrBackend(service) {
		return nil
	}
	newProtocol, newStorage, err := labelsFn(newImage)
	if err != nil {
		return err
	}
	return compareCompatibility(service,
		strings.TrimSpace(currentLabels[labelHarnessProtocol]),
		strings.TrimSpace(currentLabels[labelStorageSchema]),
		newProtocol, newStorage, coordinated)
}

// checkUpdateCompatibility refuses a protocol or storage change across a
// single-service update. A backend or Harness image that is not the
// three-service artifact is refused outright.
func checkUpdateCompatibility(service, currentImage, newImage string, coordinated bool) error {
	if !isHarnessOrBackend(service) {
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
	if !isHarnessOrBackend(service) {
		return nil
	}
	if currentProtocol == newProtocol && (!isBackend(service) || currentStorage == newStorage) {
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

// isHarnessOrBackend names the services whose image carries the three-service
// artifact labels. The frontend image has none and is never gated.
func isHarnessOrBackend(service string) bool {
	return isBackend(service) || strings.Contains(service, "harness")
}

func isBackend(service string) bool {
	return service == "nofx" || strings.Contains(service, "backend") || strings.HasSuffix(service, "-nofx") || service == "nofx-peer"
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

func formatUpdateReport(before, after map[string]string, service string, targetBefore, targetAfter containerState) string {
	var b strings.Builder
	b.WriteString("service before after\n")
	for _, service := range sortedKeys(before) {
		fmt.Fprintf(&b, "%s %s %s\n", service, before[service], after[service])
	}
	fmt.Fprintf(&b, "%s ports %v -> %v\n", service, targetBefore.Ports, targetAfter.Ports)
	for _, label := range []string{labelRevision, labelBinaries, labelHarnessProtocol, labelStorageSchema} {
		if targetBefore.Labels[label] == "" && targetAfter.Labels[label] == "" {
			continue
		}
		fmt.Fprintf(&b, "%s %s %s -> %s\n", service, label, targetBefore.Labels[label], targetAfter.Labels[label])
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
