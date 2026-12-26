package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/streamsync/iptv/internal/checker"
	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/state"
)

func TestProcessCustomPlaylistsTargetedValidationAndHosting(t *testing.T) {
	outDir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	settings := config.DefaultSettings()

	// Seed a stale hosted playlist that should be removed.
	stalePath := filepath.Join(outDir, "custom", "old-list.m3u")
	if err := state.WriteFileAtomic(stalePath, []byte("#EXTM3U\n")); err != nil {
		t.Fatal(err)
	}

	customCfg := config.CustomPlaylistsFile{
		Version: 1,
		Playlists: []config.CustomPlaylist{
			{
				ID:           "hosted-mix",
				Name:         "Hosted Mix",
				Host:         true,
				GroupMode:    "single",
				AutoFailover: true,
				Channels: []config.CustomChannelRef{
					{ChannelID: "Main.in", Name: "Already Checked Main", FallbackURL: "https://main.example.com/live.m3u8"},
					{ChannelID: "Custom.in", Name: "Custom Live", FallbackURL: "https://custom.example.com/live.m3u8"},
				},
			},
			{
				ID:           "unhosted-draft",
				Name:         "Unhosted Draft",
				Host:         false,
				GroupMode:    "category",
				AutoFailover: true,
				Channels: []config.CustomChannelRef{
					{ChannelID: "Draft.in", Name: "Should Not Probe", FallbackURL: "https://draft.example.com/live.m3u8"},
				},
			},
		},
	}

	mainResults := []checker.Result{
		{
			Channel: m3u.Channel{
				Name:         "Main",
				URL:          "https://main.example.com/live.m3u8",
				CanonicalURL: "https://main.example.com/live.m3u8",
			},
			Alive:      true,
			Resolution: "1080p",
		},
	}

	var probed []string
	stubValidate := func(ctx context.Context, channels []m3u.Channel, s config.Settings) []checker.Result {
		out := make([]checker.Result, len(channels))
		for i, ch := range channels {
			probed = append(probed, ch.URL)
			out[i] = checker.Result{Channel: ch, Alive: true, Resolution: "720p"}
		}
		return out
	}

	prev := state.Store{Channels: map[string]state.ChannelRecord{}}
	next := state.Store{Channels: map[string]state.ChannelRecord{}}

	payload := processCustomPlaylists(
		context.Background(),
		now,
		customCfg,
		nil,
		mainResults,
		prev,
		&next,
		settings,
		nil,
		outDir,
		false,
		stubValidate,
	)

	// Only custom.example.com should be probed: main was deduped, draft was skipped.
	if len(probed) != 1 || probed[0] != "https://custom.example.com/live.m3u8" {
		t.Fatalf("unexpected probed URLs: %v", probed)
	}

	// Hosted file must exist with 2 working channels.
	hostedBytes, err := os.ReadFile(filepath.Join(outDir, "custom", "hosted-mix.m3u"))
	if err != nil {
		t.Fatalf("expected hosted-mix.m3u to exist: %v", err)
	}
	if !strings.Contains(string(hostedBytes), "Custom Live") || !strings.Contains(string(hostedBytes), "Already Checked Main") {
		t.Fatalf("unexpected hosted-mix.m3u content:\n%s", string(hostedBytes))
	}

	// Unhosted and stale files must NOT exist.
	if _, err := os.Stat(filepath.Join(outDir, "custom", "unhosted-draft.m3u")); !os.IsNotExist(err) {
		t.Fatalf("unhosted draft playlist should not be written")
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale custom playlist should be removed")
	}

	if len(payload.Playlists) != 2 || payload.Playlists[0].WorkingCount != 2 || payload.Playlists[1].Host {
		t.Fatalf("unexpected status payload: %+v", payload)
	}
}
