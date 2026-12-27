package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

type composeService struct {
	Image       string            `json:"image"`
	Ports       []composePort     `json:"ports"`
	Volumes     []composeVolume   `json:"volumes"`
	Environment map[string]any    `json:"environment"`
	EnvFile     json.RawMessage   `json:"env_file,omitempty"`
	Entrypoint  []string          `json:"entrypoint,omitempty"`
}

type composePort struct {
	Target    int    `json:"target"`
	Published string `json:"published"`
	HostIP    string `json:"host_ip"`
	Mode      string `json:"mode"`
}

type composeVolume struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

type composeConfig struct {
	Services map[string]composeService `json:"services"`
	Volumes  map[string]struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
	} `json:"volumes"`
}

func runCompose(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: deploy compose render|check ...")
	}
	switch args[0] {
	case "render":
		return runComposeRender(args[1:])
	case "check":
		return runComposeCheck(args[1:])
	default:
		return fmt.Errorf("unknown compose command %q", args[0])
	}
}

// renderData is every value the out-of-repo Compose templates need.
type renderData struct {
	SHA                   string
	Timezone              string
	MainPort              int
	DevPort               int
	MainDeploymentID      string
	DevDeploymentID       string
	LockVolume            string
	CertDir               string
	DevCertDir            string
	EnvFile               string
	DevEnvFile            string
	MainDataDir           string
	DevDataVolume         string
	HarnessDataVolume     string
	DevHarnessDataVolume  string
	BackendImage          string
	FrontendImage         string
	HarnessImage          string
}

func runComposeRender(args []string) error {
	fs := flag.NewFlagSet("compose render", flag.ExitOnError)
	out := fs.String("out", "", "output directory (must be outside .nofx-local)")
	sha := fs.String("sha", "", "candidate commit SHA for the image tags")
	timezone := fs.String("timezone", "Asia/Shanghai", "container timezone")
	mainPort := fs.Int("main-port", 8888, "main stack frontend port")
	devPort := fs.Int("dev-port", 1188, "dev-offline frontend port")
	mainID := fs.String("main-deployment-id", "nofx-main", "main stack deployment ID")
	devID := fs.String("dev-deployment-id", "nofx-dev-offline", "dev-offline deployment ID")
	lockVolume := fs.String("lock-volume", "nofx-execution", "shared execution lock volume")
	certDir := fs.String("cert-dir", "", "main stack certificate directory")
	devCertDir := fs.String("dev-cert-dir", "", "dev-offline certificate directory")
	envFile := fs.String("env-file", "", "main stack backend .env path")
	devEnvFile := fs.String("dev-env-file", "", "dev-offline backend .env path")
	mainDataDir := fs.String("main-data-dir", "", "main stack data directory")
	devDataVolume := fs.String("dev-data-volume", "nofx-dev-offline_data", "dev-offline data volume")
	harnessData := fs.String("harness-data-volume", "nofx-harness-data", "main stack Harness data volume")
	devHarnessData := fs.String("dev-harness-data-volume", "nofx-dev-offline_harness-data", "dev-offline Harness data volume")
	harnessImage := fs.String("harness-image", "", "independent Harness image tag (defaults to the backend image)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || *sha == "" {
		return fmt.Errorf("--out and --sha are required")
	}
	for name, value := range map[string]string{
		"cert-dir": *certDir, "dev-cert-dir": *devCertDir, "env-file": *envFile,
		"dev-env-file": *devEnvFile, "main-data-dir": *mainDataDir,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("--%s is required", name)
		}
	}
	if *mainID == *devID {
		return fmt.Errorf("deployment IDs must be unique: both are %q", *mainID)
	}
	if strings.Contains(filepath.Clean(*out), ".nofx-local") {
		return fmt.Errorf("--out must not be inside .nofx-local; render to a temp directory and copy deliberately")
	}
	data := renderData{
		SHA: *sha, Timezone: *timezone, MainPort: *mainPort, DevPort: *devPort,
		MainDeploymentID: *mainID, DevDeploymentID: *devID, LockVolume: *lockVolume,
		CertDir: *certDir, DevCertDir: *devCertDir, EnvFile: *envFile, DevEnvFile: *devEnvFile,
		MainDataDir: *mainDataDir, DevDataVolume: *devDataVolume,
		HarnessDataVolume: *harnessData, DevHarnessDataVolume: *devHarnessData,
		BackendImage:  "nofx-local/backend:" + *sha,
		FrontendImage: "nofx-local/frontend:" + *sha,
		HarnessImage:  *harnessImage,
	}
	if data.HarnessImage == "" {
		data.HarnessImage = data.BackendImage
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	mainPath := filepath.Join(*out, "main-compose.yml")
	if err := renderTemplate("docker/deploy/main-compose.yml", mainPath, data); err != nil {
		return err
	}
	devPath := filepath.Join(*out, "dev-offline-override.yml")
	if err := renderTemplate("docker/deploy/dev-offline-override.yml", devPath, data); err != nil {
		return err
	}
	if err := composeQuiet(mainPath); err != nil {
		return fmt.Errorf("rendered main compose is invalid: %w", err)
	}
	if err := composeQuiet("docker-compose.yml", devPath); err != nil {
		return fmt.Errorf("rendered dev-offline override is invalid: %w", err)
	}
	if err := checkHarnessIsolation(false, mainPath); err != nil {
		return fmt.Errorf("main compose: %w", err)
	}
	if err := checkHarnessIsolation(false, "docker-compose.yml", devPath); err != nil {
		return fmt.Errorf("dev-offline override: %w", err)
	}
	fmt.Printf("rendered %s and %s; deployment IDs %s / %s are unique\n",
		mainPath, devPath, data.MainDeploymentID, data.DevDeploymentID)
	return nil
}

func runComposeCheck(args []string) error {
	fs := flag.NewFlagSet("compose check", flag.ExitOnError)
	files := fs.String("files", "", "comma-separated Compose files")
	expected := fs.String("services", "", "optional comma-separated service list")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *files == "" {
		return fmt.Errorf("--files is required")
	}
	list := strings.Split(*files, ",")
	for _, file := range list {
		if err := composeQuiet(file); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		// The isolated rig publishes loopback debug ports by design; the
		// production stacks and templates must not publish the Harness at all.
		allowLoopback := filepath.Base(file) == "docker-compose.isolated.yml"
		if err := checkHarnessIsolation(allowLoopback, file); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if *expected != "" {
		cfg, err := readComposeConfig(list...)
		if err != nil {
			return err
		}
		for _, service := range strings.Split(*expected, ",") {
			if _, ok := cfg.Services[service]; !ok {
				return fmt.Errorf("service %q is missing from %s", service, *files)
			}
		}
	}
	fmt.Printf("compose config ok for %s\n", *files)
	return nil
}

func renderTemplate(src, dst string, data renderData) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tpl, err := template.New(filepath.Base(src)).Parse(string(raw))
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return err
	}
	return os.WriteFile(dst, buf.Bytes(), 0o644)
}

func composeQuiet(files ...string) error {
	args := []string{"compose"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "config", "--no-env-resolution", "--quiet")
	cmd := exec.Command("docker", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose config failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readComposeConfig(files ...string) (composeConfig, error) {
	var cfg composeConfig
	args := []string{"compose"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "config", "--no-env-resolution", "--format", "json")
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return cfg, fmt.Errorf("docker compose config failed: %v", err)
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		return cfg, fmt.Errorf("compose config is not valid JSON: %w", err)
	}
	return cfg, nil
}

// harnessService finds the independent Harness service of a stack. It accepts
// the base name nofx-harness and the rendered/stack name harness.
func harnessService(cfg composeConfig) (string, composeService, error) {
	for _, name := range []string{"nofx-harness", "harness"} {
		if service, ok := cfg.Services[name]; ok {
			return name, service, nil
		}
	}
	return "", composeService{}, fmt.Errorf("no independent Harness service found")
}

// checkHarnessIsolation enforces the three-service boundary: the Harness has
// no host port (loopback debug ports allowed only for the isolated rig) and
// mounts neither the backend .env, the business data volume nor the execution
// lock volume, and receives no backend secret.
func checkHarnessIsolation(allowLoopbackPorts bool, files ...string) error {
	cfg, err := readComposeConfig(files...)
	if err != nil {
		return err
	}
	name, harness, err := harnessService(cfg)
	if err != nil {
		return err
	}
	for _, port := range harness.Ports {
		if allowLoopbackPorts && port.HostIP == "127.0.0.1" {
			continue
		}
		return fmt.Errorf("Harness service %s publishes host port %s:%s", name, port.HostIP, port.Published)
	}
	hasCerts, hasData := false, false
	for _, vol := range harness.Volumes {
		switch {
		case vol.Target == "/certs":
			hasCerts = true
		case vol.Target == "/data":
			hasData = true
		case vol.Target == "/execution" || vol.Target == "/app/data" ||
			strings.HasSuffix(vol.Source, "/.env") || strings.HasSuffix(vol.Source, "/data.db") ||
			strings.Contains(vol.Source, "nofx-dev-offline_data") ||
			strings.Contains(vol.Source, "candidate-data"):
			return fmt.Errorf("Harness service %s mounts %s:%s, which belongs to the backend",
				name, vol.Source, vol.Target)
		}
	}
	if !hasCerts || !hasData {
		return fmt.Errorf("Harness service %s must mount its own certificates (/certs) and data (/data)", name)
	}
	for key := range harness.Environment {
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "DB_") || strings.HasPrefix(upper, "JWT_") ||
			strings.HasPrefix(upper, "DATA_ENCRYPTION") || strings.HasPrefix(upper, "RSA_PRIVATE") ||
			strings.HasPrefix(upper, "GATE_") {
			return fmt.Errorf("Harness service %s receives backend variable %s", name, key)
		}
	}
	return nil
}

// setServiceImage rewrites one service's image in a Compose file while keeping
// the rest of the document. The rendered templates carry no comments, so a
// structured re-marshal is safe for the single-service update.
func setServiceImage(path, service, image string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("%s is not valid YAML: %w", path, err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		return fmt.Errorf("%s has no services", path)
	}
	target, ok := services[service].(map[string]any)
	if !ok {
		return fmt.Errorf("%s has no service %q", path, service)
	}
	target["image"] = image
	out, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}
