package harness

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is the Harness process configuration. It deliberately has no field
// for the business DB, exchange keys or the trading lock volume.
type Config struct {
	ListenAddr      string
	DBPath          string
	ProtocolVersion string
	TLS             TLSConfig
	BackendURL      string
	MaxStepAttempts int
}

// ConfigEnvKeys returns the environment variables the process reads.
func ConfigEnvKeys() []string {
	return []string{
		"HARNESS_LISTEN_ADDR",
		"HARNESS_DB_PATH",
		"HARNESS_PROTOCOL_VERSION",
		"HARNESS_CERT_FILE",
		"HARNESS_KEY_FILE",
		"HARNESS_CA_FILE",
		"HARNESS_SERVER_NAME",
		"HARNESS_BACKEND_URL",
		"HARNESS_MAX_STEP_ATTEMPTS",
	}
}

// ConfigFromEnv reads the Harness process configuration.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		ListenAddr:      envValue("HARNESS_LISTEN_ADDR", "127.0.0.1:8787"),
		DBPath:          envValue("HARNESS_DB_PATH", "data/harness.db"),
		ProtocolVersion: envValue("HARNESS_PROTOCOL_VERSION", ProtocolVersion),
		TLS: TLSConfig{
			CertFile:   os.Getenv("HARNESS_CERT_FILE"),
			KeyFile:    os.Getenv("HARNESS_KEY_FILE"),
			CAFile:     os.Getenv("HARNESS_CA_FILE"),
			ServerName: os.Getenv("HARNESS_SERVER_NAME"),
		},
		BackendURL:      os.Getenv("HARNESS_BACKEND_URL"),
		MaxStepAttempts: 2,
	}
	if raw := strings.TrimSpace(os.Getenv("HARNESS_MAX_STEP_ATTEMPTS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("harness: invalid HARNESS_MAX_STEP_ATTEMPTS %q", raw)
		}
		cfg.MaxStepAttempts = parsed
	}
	return cfg, nil
}

// Validate rejects an incomplete or incompatible process configuration.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return errors.New("harness: listen address is required")
	}
	if strings.TrimSpace(c.DBPath) == "" {
		return errors.New("harness: db path is required")
	}
	if c.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("harness: protocol version %q is not supported (supported %q)", c.ProtocolVersion, ProtocolVersion)
	}
	if c.TLS.CertFile == "" || c.TLS.KeyFile == "" || c.TLS.CAFile == "" {
		return errors.New("harness: TLS certificate, key and CA files are required")
	}
	if c.BackendURL == "" {
		return errors.New("harness: backend URL is required")
	}
	u, err := url.Parse(c.BackendURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("harness: backend URL %q must be an http(s) URL", c.BackendURL)
	}
	if c.MaxStepAttempts <= 0 {
		return errors.New("harness: max step attempts must be positive")
	}
	return nil
}

func envValue(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
