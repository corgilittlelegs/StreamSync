package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SourcesFile defines the declarative playlist source configuration.
type SourcesFile struct {
	Version      int            `json:"version"`
	EPGURLs      []string       `json:"epg_urls"`
	BlocklistURL []string       `json:"blocklist_urls"`
	Sources      []SourceConfig `json:"sources"`
}

// SourceConfig describes a single upstream or local playlist source.
type SourceConfig struct {
	ID               string            `json:"id"`
	Label            string            `json:"label"`
	Enabled          bool              `json:"enabled"`
	Priority         int               `json:"priority"`
	Type             string            `json:"type"`
	URLs             []string          `json:"urls"`
	FallbackAPI      *FallbackAPICfg   `json:"fallback_api,omitempty"`
	ExcludeTags      []string          `json:"exclude_tags,omitempty"`
	CategoryOverride string            `json:"category_override,omitempty"`
	CategoryMap      map[string]string `json:"category_map,omitempty"`
}

// FallbackAPICfg points to structured iptv-org JSON API endpoints.
type FallbackAPICfg struct {
	LanguageCode string `json:"language_code"`
	ChannelsURL  string `json:"channels_url"`
	StreamsURL   string `json:"streams_url"`
	FeedsURL     string `json:"feeds_url"`
	LogosURL     string `json:"logos_url"`
}

// Settings controls validator concurrency, timeouts, and safety thresholds.
type Settings struct {
	Stage1Concurrency     int     `json:"stage1_concurrency"`
	Stage1TimeoutSec      int     `json:"stage1_timeout_sec"`
	Stage1MaxBodyBytes    int64   `json:"stage1_max_body_bytes"`
	Stage2Concurrency     int     `json:"stage2_concurrency"`
	Stage2TimeoutSec      int     `json:"stage2_timeout_sec"`
	EnableFFprobe         bool    `json:"enable_ffprobe"`
	GraceFailures         int     `json:"grace_failures"`
	MinKeepRatio          float64 `json:"min_keep_ratio"`
	HeaderFormat          string  `json:"header_format"`
	JobTimeoutMinutes     int     `json:"job_timeout_minutes"`
	SourceFetchTimeoutSec int     `json:"source_fetch_timeout_sec"`
	SourceMaxBytes        int64   `json:"source_max_bytes"`
}

// DefaultSettings returns conservative defaults for runtime settings.
func DefaultSettings() Settings {
	return Settings{
		Stage1Concurrency:     80,
		Stage1TimeoutSec:      8,
		Stage1MaxBodyBytes:    262144,
		Stage2Concurrency:     10,
		Stage2TimeoutSec:      15,
		EnableFFprobe:         true,
		GraceFailures:         1,
		MinKeepRatio:          0.25,
		HeaderFormat:          "extvlcopt",
		JobTimeoutMinutes:     18,
		SourceFetchTimeoutSec: 20,
		SourceMaxBytes:        10485760,
	}
}

// LoadSources reads, validates, and normalizes sources.json.
func LoadSources(path string) (SourcesFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SourcesFile{}, fmt.Errorf("read sources config: %w", err)
	}
	var cfg SourcesFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return SourcesFile{}, fmt.Errorf("parse sources config: %w", err)
	}
	if len(cfg.Sources) == 0 {
		return SourcesFile{}, fmt.Errorf("sources config contains no sources")
	}
	if len(cfg.Sources) > 50 {
		return SourcesFile{}, fmt.Errorf("too many sources (%d > 50 max)", len(cfg.Sources))
	}

	seenIDs := make(map[string]struct{}, len(cfg.Sources))
	for i := range cfg.Sources {
		s := &cfg.Sources[i]
		s.ID = strings.TrimSpace(s.ID)
		s.Label = strings.TrimSpace(s.Label)
		s.Type = strings.ToLower(strings.TrimSpace(s.Type))
		if s.Type == "" {
			s.Type = "m3u"
		}
		if s.ID == "" || s.Label == "" {
			return SourcesFile{}, fmt.Errorf("source index %d missing id or label", i)
		}
		if _, dup := seenIDs[s.ID]; dup {
			return SourcesFile{}, fmt.Errorf("duplicate source id %q", s.ID)
		}
		seenIDs[s.ID] = struct{}{}
		if s.Type != "m3u" && s.Type != "local" {
			return SourcesFile{}, fmt.Errorf("source %q has unsupported type %q", s.ID, s.Type)
		}
		if len(s.URLs) == 0 && s.FallbackAPI == nil {
			return SourcesFile{}, fmt.Errorf("source %q must specify urls or fallback_api", s.ID)
		}
	}
	return cfg, nil
}

// LoadSettings reads settings.json if present and clamps bounds to safe ranges.
func LoadSettings(path string) (Settings, error) {
	s := DefaultSettings()
	clean := filepath.Clean(path)
	data, err := os.ReadFile(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, fmt.Errorf("read settings config: %w", err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("parse settings config: %w", err)
	}
	s.Clamp()
	return s, nil
}

// Clamp bounds concurrency, timeouts, and memory caps to safe operational limits.
func (s *Settings) Clamp() {
	s.Stage1Concurrency = clampInt(s.Stage1Concurrency, 1, 200)
	s.Stage1TimeoutSec = clampInt(s.Stage1TimeoutSec, 2, 30)
	s.Stage1MaxBodyBytes = clampInt64(s.Stage1MaxBodyBytes, 32768, 2*1024*1024)
	s.Stage2Concurrency = clampInt(s.Stage2Concurrency, 1, 48)
	s.Stage2TimeoutSec = clampInt(s.Stage2TimeoutSec, 3, 30)
	s.GraceFailures = clampInt(s.GraceFailures, 0, 5)
	if s.MinKeepRatio < 0 {
		s.MinKeepRatio = 0
	} else if s.MinKeepRatio > 0.9 {
		s.MinKeepRatio = 0.9
	}
	switch strings.ToLower(strings.TrimSpace(s.HeaderFormat)) {
	case "pipe":
		s.HeaderFormat = "pipe"
	default:
		s.HeaderFormat = "extvlcopt"
	}
	s.JobTimeoutMinutes = clampInt(s.JobTimeoutMinutes, 2, 60)
	s.SourceFetchTimeoutSec = clampInt(s.SourceFetchTimeoutSec, 5, 60)
	s.SourceMaxBytes = clampInt64(s.SourceMaxBytes, 65536, 50*1024*1024)
}

func clampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func clampInt64(v, minV, maxV int64) int64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}
