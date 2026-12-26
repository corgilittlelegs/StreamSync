package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEPGConfigMissingReturnsDefaults(t *testing.T) {
	cfg, err := LoadEPGConfig(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Enabled || cfg.Days != 2 || cfg.GuidesURL != DefaultGuidesURL {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadEPGConfigRejectsUnsafeURLs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "epg.json")
	if err := os.WriteFile(p, []byte(`{"fallback_xmltv_urls":["javascript:alert(1)"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEPGConfig(p); err == nil {
		t.Fatalf("expected error for invalid fallback_xmltv_url")
	}

	if err := os.WriteFile(p, []byte(`{"guides_url":"file:///etc/passwd"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEPGConfig(p); err == nil {
		t.Fatalf("expected error for invalid guides_url")
	}
}

func TestPublicEPGURL(t *testing.T) {
	cfg := DefaultEPGConfig()
	if got := cfg.PublicEPGURL("Alice/StreamSync"); got != "https://alice.github.io/StreamSync/epg.xml.gz" {
		t.Fatalf("unexpected derived URL: %q", got)
	}
	cfg.PublicBaseURL = "https://tv.example.com/"
	if got := cfg.PublicEPGURL("Alice/StreamSync"); got != "https://tv.example.com/epg.xml.gz" {
		t.Fatalf("expected explicit base URL override, got %q", got)
	}
}
