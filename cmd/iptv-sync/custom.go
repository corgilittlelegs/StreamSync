package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/streamsync/iptv/internal/checker"
	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
	"github.com/streamsync/iptv/internal/source"
	"github.com/streamsync/iptv/internal/state"
)

// CustomChannelStatus reports the status of an individual saved entry in a custom playlist.
type CustomChannelStatus struct {
	ChannelID     string `json:"channel_id,omitempty"`
	Feed          string `json:"feed,omitempty"`
	EPGID         string `json:"epg_id,omitempty"`
	Name          string `json:"name"`
	Group         string `json:"group,omitempty"`
	URL           string `json:"url,omitempty"`
	Logo          string `json:"logo,omitempty"`
	Resolution    string `json:"resolution,omitempty"`
	Codec         string `json:"codec,omitempty"`
	Status        string `json:"status"` // "live" | "grace" | "failed" | "draft"
	BackupUsed    bool   `json:"backup_used,omitempty"`
	FailCount     int    `json:"fail_count,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	FailureDetail string `json:"failure_detail,omitempty"`
}

// CustomPlaylistStatus is serialized to dist/data/custom-playlists.json for the dashboard.
type CustomPlaylistStatus struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Host         bool                  `json:"host"`
	GroupMode    string                `json:"group_mode"`
	AutoFailover bool                  `json:"auto_failover"`
	URL          string                `json:"url,omitempty"`
	UpdatedAt    time.Time             `json:"updated_at,omitempty"`
	TotalCount   int                   `json:"total_count"`
	WorkingCount int                   `json:"working_count"`
	LiveCount    int                   `json:"live_count"`
	GraceCount   int                   `json:"grace_count"`
	FailedCount  int                   `json:"failed_count"`
	Channels     []CustomChannelStatus `json:"channels"`
}

// CustomPlaylistsPayload wraps all custom playlist statuses.
type CustomPlaylistsPayload struct {
	UpdatedAt time.Time              `json:"updated_at"`
	Playlists []CustomPlaylistStatus `json:"playlists"`
}

type validateFunc func(ctx context.Context, channels []m3u.Channel, settings config.Settings) []checker.Result

func processCustomPlaylists(
	ctx context.Context,
	now time.Time,
	customCfg config.CustomPlaylistsFile,
	ds *source.IPTVOrgDataset,
	mainResults []checker.Result,
	prevState state.Store,
	nextState *state.Store,
	settings config.Settings,
	epgURLs []string,
	outDir string,
	force bool,
	validateFn validateFunc,
) CustomPlaylistsPayload {
	checked := make(map[string]checker.Result, len(mainResults))
	for _, r := range mainResults {
		key := r.Channel.CanonicalURL
		if key == "" {
			key = m3u.CanonicalizeURL(r.Channel.URL)
		}
		if key != "" {
			checked[key] = r
		}
	}

	// Resolve candidate groups only for playlists toggled Host=true.
	groupsByID := make(map[string][]source.CustomCandidateGroup)
	var toProbe []m3u.Channel
	queued := make(map[string]struct{})

	for _, pl := range customCfg.Playlists {
		if !pl.Host || len(pl.Channels) == 0 {
			continue
		}
		groups := source.ResolveCustomCandidates(pl, ds)
		groupsByID[pl.ID] = groups
		for _, grp := range groups {
			for _, cand := range grp.Candidates {
				key := cand.CanonicalURL
				if key == "" {
					key = m3u.CanonicalizeURL(cand.URL)
				}
				if _, already := checked[key]; already {
					continue
				}
				if _, inQueue := queued[key]; inQueue {
					continue
				}
				queued[key] = struct{}{}
				toProbe = append(toProbe, cand)
			}
		}
	}

	if len(toProbe) > 0 {
		log.Printf("validating %d unique custom stream candidates (deduped against main run)", len(toProbe))
		newResults := validateFn(ctx, toProbe, settings)
		for _, r := range newResults {
			key := r.Channel.CanonicalURL
			if key == "" {
				key = m3u.CanonicalizeURL(r.Channel.URL)
			}
			checked[key] = r
		}
	}

	customDir := filepath.Join(outDir, "custom")
	activeSlugs := make(map[string]struct{})
	payload := CustomPlaylistsPayload{
		UpdatedAt: now.UTC(),
		Playlists: make([]CustomPlaylistStatus, 0, len(customCfg.Playlists)),
	}

	for _, pl := range customCfg.Playlists {
		st := CustomPlaylistStatus{
			ID:           pl.ID,
			Name:         pl.Name,
			Host:         pl.Host,
			GroupMode:    pl.GroupMode,
			AutoFailover: pl.AutoFailover,
			TotalCount:   len(pl.Channels),
			Channels:     make([]CustomChannelStatus, 0, len(pl.Channels)),
		}

		if !pl.Host {
			for _, ref := range pl.Channels {
				name := ref.Name
				if name == "" {
					name = ref.ChannelID
				}
				st.Channels = append(st.Channels, CustomChannelStatus{
					ChannelID: ref.ChannelID,
					Feed:      ref.Feed,
					Name:      name,
					URL:       ref.FallbackURL,
					Status:    "draft",
				})
			}
			payload.Playlists = append(payload.Playlists, st)
			continue
		}

		st.URL = "custom/" + pl.ID + ".m3u"
		st.UpdatedAt = now.UTC()
		activeSlugs[pl.ID+".m3u"] = struct{}{}

		groups := groupsByID[pl.ID]
		var publishChannels []m3u.Channel

		for _, grp := range groups {
			var winner *m3u.Channel
			winnerStatus := ""
			winnerBackup := false
			winnerFailCount := 0
			winnerReason := ""
			winnerDetail := ""

			// First pass: record state updates and pick first live candidate.
			for idx, cand := range grp.Candidates {
				key := cand.CanonicalURL
				if key == "" {
					key = m3u.CanonicalizeURL(cand.URL)
				}
				res, ok := checked[key]
				if !ok {
					continue
				}
				rec := prevState.Channels[key]

				if res.Alive {
					chCopy := cand
					chCopy.Status = "live"
					chCopy.Resolution = res.Resolution
					chCopy.Codec = res.Codec
					if chCopy.Resolution == "" {
						chCopy.Resolution = rec.Resolution
					}
					if chCopy.Codec == "" {
						chCopy.Codec = rec.Codec
					}
					nextState.Channels[key] = state.ChannelRecord{
						ConsecutiveFails: 0,
						LastSeenLive:     now.UTC(),
						Resolution:       chCopy.Resolution,
						Codec:            chCopy.Codec,
					}
					if winner == nil {
						winner = &chCopy
						winnerStatus = "live"
						winnerBackup = idx > 0
					}
					continue
				}

				fails := rec.ConsecutiveFails + 1
				nextState.Channels[key] = state.ChannelRecord{
					ConsecutiveFails: fails,
					LastSeenLive:     rec.LastSeenLive,
					Resolution:       rec.Resolution,
					Codec:            rec.Codec,
				}
				if winner == nil && !rec.LastSeenLive.IsZero() && fails <= settings.GraceFailures && res.FailureReason != "blocked_ip" {
					chCopy := cand
					chCopy.Status = "grace"
					chCopy.FailCount = fails
					chCopy.Resolution = rec.Resolution
					chCopy.Codec = rec.Codec
					chCopy.FailureReason = res.FailureReason
					chCopy.FailureDetail = res.FailureDetail
					winner = &chCopy
					winnerStatus = "grace"
					winnerBackup = idx > 0
					winnerFailCount = fails
					winnerReason = res.FailureReason
					winnerDetail = res.FailureDetail
				} else if winnerReason == "" {
					winnerFailCount = fails
					winnerReason = res.FailureReason
					winnerDetail = res.FailureDetail
				}
			}

			if winner != nil {
				publishChannels = append(publishChannels, *winner)
				if winnerStatus == "live" {
					st.LiveCount++
				} else {
					st.GraceCount++
				}
				safeLogo := ""
				if strings.HasPrefix(strings.ToLower(winner.Logo), "https://") {
					safeLogo = winner.Logo
				}
				safeURL := ""
				if _, err := security.ValidateExternalURL(winner.URL); err == nil {
					safeURL = winner.URL
				}
				st.Channels = append(st.Channels, CustomChannelStatus{
					ChannelID:     grp.Ref.ChannelID,
					Feed:          grp.Ref.Feed,
					EPGID:         winner.TVGID,
					Name:          winner.Name,
					Group:         winner.Group,
					URL:           safeURL,
					Logo:          safeLogo,
					Resolution:    winner.Resolution,
					Codec:         winner.Codec,
					Status:        winnerStatus,
					BackupUsed:    winnerBackup,
					FailCount:     winnerFailCount,
					FailureReason: winnerReason,
					FailureDetail: winnerDetail,
				})
			} else {
				st.FailedCount++
				st.Channels = append(st.Channels, CustomChannelStatus{
					ChannelID:     grp.Ref.ChannelID,
					Feed:          grp.Ref.Feed,
					Name:          grp.Display,
					Status:        "failed",
					FailCount:     winnerFailCount,
					FailureReason: winnerReason,
					FailureDetail: winnerDetail,
				})
			}
		}

		st.WorkingCount = len(publishChannels)
		m3uPath := filepath.Join(customDir, pl.ID+".m3u")
		prevCount := countExistingChannels(m3uPath)

		// Skip main 25% sanity ratio so intentional removals take effect cleanly;
		// only guard against total wipeouts (0 working) when a previous hosted file exists.
		if len(publishChannels) == 0 && prevCount > 0 && !force && len(pl.Channels) > 0 {
			log.Printf("WARNING: custom playlist %q produced 0 working channels — keeping previous %s", pl.ID, st.URL)
		} else if len(publishChannels) > 0 || len(pl.Channels) == 0 {
			content := m3u.FormatM3U(publishChannels, epgURLs, settings.HeaderFormat)
			if err := state.WriteFileAtomic(m3uPath, []byte(content)); err != nil {
				log.Printf("warning: write custom playlist %s: %v", m3uPath, err)
			}
		}
		payload.Playlists = append(payload.Playlists, st)
	}

	cleanupStaleCustomPlaylists(customDir, activeSlugs)
	return payload
}

func cleanupStaleCustomPlaylists(customDir string, activeFiles map[string]struct{}) {
	entries, err := os.ReadDir(customDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".m3u") {
			continue
		}
		if _, keep := activeFiles[entry.Name()]; !keep {
			_ = os.Remove(filepath.Join(customDir, entry.Name()))
		}
	}
}
