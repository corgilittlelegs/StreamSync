package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadCustomPlaylistsMissingFile(t *testing.T) {
	cfg, err := LoadCustomPlaylists(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("expected missing file to succeed, got %v", err)
	}
	if cfg.Version != 1 || len(cfg.Playlists) != 0 {
		t.Fatalf("unexpected empty config: %+v", cfg)
	}
}

func TestLoadCustomPlaylistsValid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "custom-playlists.json")
	raw := `{
		"version": 1,
		"playlists": [
			{
				"id": "sports-night",
				"name": "Sports Night",
				"host": true,
				"auto_failover": true,
				"channels": [
					{"channel_id": "DDSports.in", "feed": "HD", "fallback_url": "https://example.com/a.m3u8"}
				]
			},
			{
				"id": "draft-list",
				"name": "Draft List",
				"host": false,
				"group_mode": "country",
				"channels": []
			}
		]
	}`
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadCustomPlaylists(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Playlists) != 2 {
		t.Fatalf("expected 2 playlists, got %d", len(cfg.Playlists))
	}
	if cfg.Playlists[0].GroupMode != "category" {
		t.Errorf("expected default group_mode=category, got %q", cfg.Playlists[0].GroupMode)
	}
	if cfg.Playlists[1].GroupMode != "country" {
		t.Errorf("expected group_mode=country, got %q", cfg.Playlists[1].GroupMode)
	}
}

func TestLoadCustomPlaylistsRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"traversal slug", `{"version":1,"playlists":[{"id":"../evil","name":"Evil","host":true,"channels":[]}]}`},
		{"uppercase slug", `{"version":1,"playlists":[{"id":"Sports","name":"Sports","host":true,"channels":[]}]}`},
		{"space slug", `{"version":1,"playlists":[{"id":"my list","name":"My List","host":true,"channels":[]}]}`},
		{"duplicate slug", `{"version":1,"playlists":[{"id":"a","name":"A","channels":[]},{"id":"a","name":"B","channels":[]}]}`},
		{"bad group_mode", `{"version":1,"playlists":[{"id":"a","name":"A","group_mode":"random","channels":[]}]}`},
		{"empty name", `{"version":1,"playlists":[{"id":"a","name":"  ","channels":[]}]}`},
		{"empty channel ref", `{"version":1,"playlists":[{"id":"a","name":"A","channels":[{"name":"No ID or URL"}]}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "custom.json")
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadCustomPlaylists(p); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	t.Run("too many playlists", func(t *testing.T) {
		var items []string
		for i := 0; i < MaxCustomPlaylists+1; i++ {
			items = append(items, fmt.Sprintf(`{"id":"p-%d","name":"P %d","channels":[]}`, i, i))
		}
		p := filepath.Join(t.TempDir(), "custom.json")
		body := `{"version":1,"playlists":[` + strings.Join(items, ",") + `]}`
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCustomPlaylists(p); err == nil {
			t.Fatalf("expected error for exceeding MaxCustomPlaylists")
		}
	})
}
