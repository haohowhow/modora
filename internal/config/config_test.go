package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("MODORA_LISTEN", "")
	t.Setenv("MODORA_DB", "")
	t.Setenv("MODORA_PUBLIC_URL", "")
	t.Setenv("MODORA_KEY_FILE", "")
	t.Setenv("MODORA_CHECK_INTERVAL", "")
	t.Setenv("MODORA_RETAIN_RELEASES", "")
	t.Setenv("MODORA_UNATTENDED", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Listen != "127.0.0.1:8765" {
		t.Errorf("Listen = %q, want %q", cfg.Listen, "127.0.0.1:8765")
	}
	if cfg.DBPath != "data/modora.db" {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, "data/modora.db")
	}
	if cfg.CheckInterval != 6*time.Hour {
		t.Errorf("CheckInterval = %v, want %v", cfg.CheckInterval, 6*time.Hour)
	}
	if cfg.RetainReleases != 30 {
		t.Errorf("RetainReleases = %d, want 30", cfg.RetainReleases)
	}
	if cfg.UnattendedEnabled {
		t.Errorf("UnattendedEnabled = true, want false by default")
	}
}

func TestLoadOverridesAndValidation(t *testing.T) {
	t.Setenv("MODORA_LISTEN", "0.0.0.0:9000")
	t.Setenv("MODORA_DB", "/data/modora.db")
	t.Setenv("MODORA_PUBLIC_URL", "https://modora.example.test/")
	t.Setenv("MODORA_CHECK_INTERVAL", "2h")
	t.Setenv("MODORA_RETAIN_RELEASES", "50")
	t.Setenv("MODORA_UNATTENDED", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.PublicURL != "https://modora.example.test" {
		t.Errorf("PublicURL = %q, want trailing slash trimmed", cfg.PublicURL)
	}
	if cfg.CheckInterval != 2*time.Hour {
		t.Errorf("CheckInterval = %v, want 2h", cfg.CheckInterval)
	}
	if cfg.RetainReleases != 50 {
		t.Errorf("RetainReleases = %d, want 50", cfg.RetainReleases)
	}
	if !cfg.UnattendedEnabled {
		t.Errorf("UnattendedEnabled = false, want true")
	}

	t.Setenv("MODORA_CHECK_INTERVAL", "-5m")
	if _, err := Load(); err == nil {
		t.Error("expected error for negative MODORA_CHECK_INTERVAL")
	}

	t.Setenv("MODORA_CHECK_INTERVAL", "1h")
	t.Setenv("MODORA_RETAIN_RELEASES", "0")
	if _, err := Load(); err == nil {
		t.Error("expected error for zero MODORA_RETAIN_RELEASES")
	}

	t.Setenv("MODORA_RETAIN_RELEASES", "30")
	t.Setenv("MODORA_UNATTENDED", "not-a-bool")
	if _, err := Load(); err == nil {
		t.Error("expected error for invalid MODORA_UNATTENDED")
	}
}

func TestValidatePublicURL(t *testing.T) {
	cases := []struct {
		raw     string
		wantErr bool
	}{
		{"   ", false},
		{"https://example.com/", false},
		{"  https://example.com/  ", false},
		{"http://example.com", true},
		{"https://example.com/subpath", true},
		{"https://:443", true},
		{"https://user:pass@example.com", true},
		{"https://example.com?a=1", true},
		{"https://example.com#frag", true},
	}
	for _, tc := range cases {
		err := ValidatePublicURL(tc.raw)
		if tc.wantErr && err == nil {
			t.Errorf("ValidatePublicURL(%q) expected error, got nil", tc.raw)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("ValidatePublicURL(%q) unexpected error: %v", tc.raw, err)
		}
	}
	t.Setenv("MODORA_PUBLIC_URL", "  https://example.com/  ")
	t.Setenv("MODORA_CHECK_INTERVAL", "1h")
	t.Setenv("MODORA_RETAIN_RELEASES", "30")
	t.Setenv("MODORA_UNATTENDED", "false")
	cfg, err := Load()
	if err != nil || cfg.PublicURL != "https://example.com" {
		t.Fatalf("Load() PublicURL = %q, err=%v; want https://example.com", cfg.PublicURL, err)
	}
}

func TestConsoleModes(t *testing.T) {
	t.Setenv("MODORA_TRUSTED_PROXY", "")
	for _, mode := range []string{"", "password", "none", "proxy", "off"} {
		t.Setenv("MODORA_AUTH_MODE", mode)
		cfg, err := Load()
		if (err != nil) != (mode == "proxy" || mode == "off") {
			t.Fatalf("%q: %v", mode, err)
		}
		if err == nil && cfg.ConsoleAuth.Password() != (mode != "none") {
			t.Fatal(mode)
		}
	}
	t.Setenv("MODORA_AUTH_MODE", "proxy")
	t.Setenv("MODORA_TRUSTED_PROXY", "127.0.0.1")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}
