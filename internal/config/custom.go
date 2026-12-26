package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// MaxCustomPlaylists caps the number of saved custom playlists.
	MaxCustomPlaylists = 20
	// MaxCustomChannelsPerList caps channels per custom playlist to protect CI runtime.
	MaxCustomChannelsPerList = 500
)

var customSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// CustomPlaylistsFile defines user-curated custom playlists saved outside config/sources.json.
type CustomPlaylistsFile struct {
	Version   int              `json:"version"`
	Playlists []CustomPlaylist `json:"playlists"`
}

// CustomPlaylist defines a single named custom playlist and whether it is hosted/validated.
type CustomPlaylist struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Host         bool               `json:"host"`
	GroupMode    string             `json:"group_mode,omitempty"`
	AutoFailover bool               `json:"auto_failover"`
	Channels     []CustomChannelRef `json:"channels"`
}

// CustomChannelRef references an iptv-org channel/feed with an optional fallback URL or EPG ID override.
type CustomChannelRef struct {
	ChannelID   string `json:"channel_id,omitempty"`
	Feed        string `json:"feed,omitempty"`
	EPGID       string `json:"epg_id,omitempty"`
	Name        string `json:"name,omitempty"`
	FallbackURL string `json:"fallback_url,omitempty"`
}

// IsValidCustomSlug validates a URL-safe custom playlist slug (no traversal, uppercase, or spaces).
func IsValidCustomSlug(slug string) bool {
	return customSlugPattern.MatchString(slug)
}

// LoadCustomPlaylists loads and validates custom-playlists.json.
// A missing file is treated as an empty configuration.
func LoadCustomPlaylists(path string) (CustomPlaylistsFile, error) {
	clean := filepath.Clean(path)
	data, err := os.ReadFile(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return CustomPlaylistsFile{Version: 1, Playlists: []CustomPlaylist{}}, nil
		}
		return CustomPlaylistsFile{}, fmt.Errorf("read custom playlists config: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return CustomPlaylistsFile{Version: 1, Playlists: []CustomPlaylist{}}, nil
	}

	var cfg CustomPlaylistsFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return CustomPlaylistsFile{}, fmt.Errorf("parse custom playlists config: %w", err)
	}
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if len(cfg.Playlists) > MaxCustomPlaylists {
		return CustomPlaylistsFile{}, fmt.Errorf("too many custom playlists (%d > %d max)", len(cfg.Playlists), MaxCustomPlaylists)
	}

	seenIDs := make(map[string]struct{}, len(cfg.Playlists))
	for i := range cfg.Playlists {
		pl := &cfg.Playlists[i]
		pl.ID = strings.TrimSpace(pl.ID)
		pl.Name = strings.TrimSpace(pl.Name)
		if !IsValidCustomSlug(pl.ID) {
			return CustomPlaylistsFile{}, fmt.Errorf("custom playlist index %d has invalid id %q", i, pl.ID)
		}
		if _, dup := seenIDs[pl.ID]; dup {
			return CustomPlaylistsFile{}, fmt.Errorf("duplicate custom playlist id %q", pl.ID)
		}
		seenIDs[pl.ID] = struct{}{}

		if pl.Name == "" || len([]rune(pl.Name)) > 60 {
			return CustomPlaylistsFile{}, fmt.Errorf("custom playlist %q name must be 1..60 chars", pl.ID)
		}

		mode := strings.ToLower(strings.TrimSpace(pl.GroupMode))
		switch mode {
		case "", "category":
			pl.GroupMode = "category"
		case "single", "country":
			pl.GroupMode = mode
		default:
			return CustomPlaylistsFile{}, fmt.Errorf("custom playlist %q has unsupported group_mode %q", pl.ID, pl.GroupMode)
		}

		if len(pl.Channels) > MaxCustomChannelsPerList {
			return CustomPlaylistsFile{}, fmt.Errorf("custom playlist %q has too many channels (%d > %d max)", pl.ID, len(pl.Channels), MaxCustomChannelsPerList)
		}
		for j := range pl.Channels {
			ch := &pl.Channels[j]
			ch.ChannelID = strings.TrimSpace(ch.ChannelID)
			ch.Feed = strings.TrimSpace(ch.Feed)
			ch.Name = strings.TrimSpace(ch.Name)
			ch.FallbackURL = strings.TrimSpace(ch.FallbackURL)
			if ch.ChannelID == "" && ch.FallbackURL == "" {
				return CustomPlaylistsFile{}, fmt.Errorf("custom playlist %q channel index %d missing channel_id and fallback_url", pl.ID, j)
			}
		}
	}
	return cfg, nil
}
