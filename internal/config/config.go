package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Build metadata injected via -ldflags at build time.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

// BuildInfo exposes immutable build metadata for health/meta endpoints.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
}

// CurrentBuildInfo returns the build metadata compiled into this binary.
func CurrentBuildInfo() BuildInfo {
	return BuildInfo{
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
	}
}

type ConsoleAuth struct {
	Mode         string
	TrustedProxy netip.Addr
}

func (a ConsoleAuth) Password() bool { return a.Mode == "" || a.Mode == "password" }

// Config holds runtime settings loaded from MODORA_* environment variables.
type Config struct {
	ConsoleAuth       ConsoleAuth
	Listen            string
	DBPath            string
	PublicURL         string
	KeyFile           string
	CheckInterval     time.Duration
	RetainReleases    int
	UnattendedEnabled bool
}

// Load reads runtime configuration from environment variables with safe development defaults.
func Load() (Config, error) {
	cfg := Config{
		Listen:         envOrDefault("MODORA_LISTEN", "127.0.0.1:8765"),
		DBPath:         envOrDefault("MODORA_DB", "data/modora.db"),
		PublicURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("MODORA_PUBLIC_URL")), "/"),
		KeyFile:        strings.TrimSpace(os.Getenv("MODORA_KEY_FILE")),
		CheckInterval:  6 * time.Hour,
		RetainReleases: 30,
	}

	cfg.ConsoleAuth.Mode = envOrDefault("MODORA_AUTH_MODE", "password")
	switch cfg.ConsoleAuth.Mode {
	case "password", "none":
	case "proxy":
		ip, err := netip.ParseAddr(strings.TrimSpace(os.Getenv("MODORA_TRUSTED_PROXY")))
		if err != nil || ip.IsUnspecified() {
			return Config{}, fmt.Errorf("proxy mode requires a valid MODORA_TRUSTED_PROXY IP address")
		}
		cfg.ConsoleAuth.TrustedProxy = ip.Unmap()
	default:
		return Config{}, fmt.Errorf("MODORA_AUTH_MODE must be password, none or proxy")
	}

	if raw := strings.TrimSpace(os.Getenv("MODORA_CHECK_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid MODORA_CHECK_INTERVAL %q: must be a positive duration", raw)
		}
		cfg.CheckInterval = d
	}

	if raw := strings.TrimSpace(os.Getenv("MODORA_RETAIN_RELEASES")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid MODORA_RETAIN_RELEASES %q: must be >= 1", raw)
		}
		cfg.RetainReleases = n
	}

	if raw := strings.TrimSpace(os.Getenv("MODORA_UNATTENDED")); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid MODORA_UNATTENDED %q: must be a boolean", raw)
		}
		cfg.UnattendedEnabled = enabled
	}
	if cfg.PublicURL != "" {
		if err := ValidatePublicURL(cfg.PublicURL); err != nil {
			return Config{}, err
		}
	}

	return cfg, nil
}

// ValidatePublicURL verifies that MODORA_PUBLIC_URL is a bare HTTPS origin
// (no credentials, path, query, or fragment) with a non-empty hostname.
func ValidatePublicURL(raw string) error {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil ||
		!strings.EqualFold(u.Scheme, "https") ||
		u.Host == "" ||
		u.Hostname() == "" ||
		u.User != nil ||
		(u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return fmt.Errorf("invalid MODORA_PUBLIC_URL %q: must be an HTTPS origin without credentials, path, query, or fragment", raw)
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
