package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/streamsync/iptv/internal/security"
)

const (
	// DefaultGuidesURL is the public iptv-org guide mapping metadata endpoint.
	DefaultGuidesURL = "https://iptv-org.github.io/api/guides.json"
)

// EPGConfig controls targeted EPG planning, geo-block failover, and XMLTV merging.
type EPGConfig struct {
	Enabled           bool     `json:"enabled"`
	Days              int      `json:"days"`
	MaxSites          int      `json:"max_sites"`
	SiteTimeoutSec    int      `json:"site_timeout_sec"`
	ProbeTimeoutSec   int      `json:"probe_timeout_sec"`
	MaxFallbackBytes  int64    `json:"max_fallback_bytes"`
	GuidesURL         string   `json:"guides_url"`
	PreferredSites    []string `json:"preferred_sites"`
	FallbackXMLTVURLs []string `json:"fallback_xmltv_urls"`
	PublicBaseURL     string   `json:"public_base_url"`
}

// DefaultEPGConfig returns safe defaults for targeted EPG generation.
func DefaultEPGConfig() EPGConfig {
	return EPGConfig{
		Enabled:          true,
		Days:             2,
		MaxSites:         8,
		SiteTimeoutSec:   90,
		ProbeTimeoutSec:  10,
		MaxFallbackBytes: 50 * 1024 * 1024,
		GuidesURL:        DefaultGuidesURL,
		PreferredSites: []string{
			"tataplay.com",
			"dishtv.in",
			"airtelxstream.in",
			"zee5.com",
			"i.mjh.nz",
			"mytelly.co.uk",
			"sky.com",
			"tvpassport.com",
		},
		FallbackXMLTVURLs: []string{
			"https://epg.kanya.io/us/guide.xml.gz",
			"https://broadcastatlas.com/guide.xml.gz",
		},
	}
}

// LoadEPGConfig reads config/epg.json if present and validates URLs and operational bounds.
func LoadEPGConfig(path string) (EPGConfig, error) {
	cfg := DefaultEPGConfig()
	clean := filepath.Clean(path)
	data, err := os.ReadFile(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read epg config: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse epg config: %w", err)
	}
	if err := cfg.ValidateAndClamp(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// ValidateAndClamp bounds timeouts/limits and rejects unsafe URLs.
func (c *EPGConfig) ValidateAndClamp() error {
	c.Days = clampInt(c.Days, 1, 7)
	c.MaxSites = clampInt(c.MaxSites, 1, 20)
	c.SiteTimeoutSec = clampInt(c.SiteTimeoutSec, 15, 300)
	c.ProbeTimeoutSec = clampInt(c.ProbeTimeoutSec, 3, 30)
	c.MaxFallbackBytes = clampInt64(c.MaxFallbackBytes, 1024*1024, 150*1024*1024)

	c.GuidesURL = strings.TrimSpace(c.GuidesURL)
	if c.GuidesURL == "" {
		c.GuidesURL = DefaultGuidesURL
	}
	if _, err := security.ValidateExternalURL(c.GuidesURL); err != nil {
		return fmt.Errorf("invalid guides_url: %w", err)
	}

	var cleanFallbacks []string
	for _, raw := range c.FallbackXMLTVURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, err := security.ValidateExternalURL(raw); err != nil {
			return fmt.Errorf("invalid fallback_xmltv_url %q: %w", raw, err)
		}
		cleanFallbacks = append(cleanFallbacks, raw)
	}
	c.FallbackXMLTVURLs = cleanFallbacks

	var cleanSites []string
	for _, s := range c.PreferredSites {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			cleanSites = append(cleanSites, s)
		}
	}
	c.PreferredSites = cleanSites

	c.PublicBaseURL = strings.TrimRight(strings.TrimSpace(c.PublicBaseURL), "/")
	if c.PublicBaseURL != "" {
		if _, err := security.ValidateExternalURL(c.PublicBaseURL); err != nil {
			return fmt.Errorf("invalid public_base_url: %w", err)
		}
	}
	return nil
}

// PublicEPGURL resolves the canonical hosted epg.xml.gz URL if configured or running on GitHub Actions.
func (c EPGConfig) PublicEPGURL(githubRepo string) string {
	if base := strings.TrimRight(strings.TrimSpace(c.PublicBaseURL), "/"); base != "" {
		return base + "/epg.xml.gz"
	}
	repo := strings.TrimSpace(githubRepo)
	if parts := strings.Split(repo, "/"); len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		owner := strings.ToLower(parts[0])
		return fmt.Sprintf("https://%s.github.io/%s/epg.xml.gz", owner, parts[1])
	}
	return ""
}
