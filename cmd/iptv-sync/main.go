package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/streamsync/iptv/internal/checker"
	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/epg"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
	"github.com/streamsync/iptv/internal/source"
	"github.com/streamsync/iptv/internal/state"
)

type StatusPayload struct {
	UpdatedAt       time.Time                 `json:"updated_at"`
	DurationMS      int64                     `json:"duration_ms"`
	TotalCandidates int                       `json:"total_candidates"`
	WorkingCount    int                       `json:"working_count"`
	LiveCount       int                       `json:"live_count"`
	GraceCount      int                       `json:"grace_count"`
	FailedCount     int                       `json:"failed_count"`
	GeoBlockedCount int                       `json:"geo_blocked_count"`
	SanityWarning   string                    `json:"sanity_warning,omitempty"`
	Sources         []source.ResolutionReport `json:"sources"`
	LanguageCounts  map[string]int            `json:"language_counts"`
	FailureCounts   map[string]int            `json:"failure_counts"`
	Diagnostics     []DiagnosticItem          `json:"diagnostics"`
	EPG             *epg.Status               `json:"epg,omitempty"`
}

type DiagnosticItem struct {
	Name      string `json:"name"`
	Language  string `json:"language"`
	Group     string `json:"group"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
	FailCount int    `json:"fail_count"`
}

type PublicChannel struct {
	Name          string `json:"name"`
	Language      string `json:"language"`
	Category      string `json:"category"`
	Group         string `json:"group"`
	URL           string `json:"url,omitempty"`
	Logo          string `json:"logo,omitempty"`
	Resolution    string `json:"resolution,omitempty"`
	Codec         string `json:"codec,omitempty"`
	Status        string `json:"status"`
	FailCount     int    `json:"fail_count,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	FailureDetail string `json:"failure_detail,omitempty"`
}

func main() {
	configDir := flag.String("config-dir", "config", "directory containing sources.json and settings.json")
	customDir := flag.String("custom-dir", "custom", "directory for local:// playlists")
	cacheDir := flag.String("cache-dir", "cache", "directory for cached source snapshots and state")
	webDir := flag.String("web-dir", "web", "directory containing static web dashboard assets")
	outDir := flag.String("out-dir", "dist", "output directory deployed to GitHub Pages")
	stateFile := flag.String("state-file", "cache/state.json", "path to flap-protection state file")
	skipFFprobe := flag.Bool("skip-ffprobe", false, "skip Stage 2 ffprobe verification")
	skipCatalog := flag.Bool("skip-catalog", false, "skip fetching iptv-org catalog index")
	skipEPG := flag.Bool("skip-epg", false, "skip EPG planning and merging")
	epgPlanOut := flag.String("epg-plan-out", "", "write targeted EPG plan JSON for scripts/grab-epg.mjs")
	epgFinalize := flag.Bool("epg-finalize", false, "merge grabbed XMLTV files and fallback mirrors into dist/epg.xml.gz")
	epgReport := flag.String("epg-report", "cache/epg-grab-report.json", "path to JSON grab report from scripts/grab-epg.mjs")
	force := flag.Bool("force", false, "override sanity gate and overwrite playlist.m3u")
	flag.Parse()

	started := time.Now()

	epgCfg, err := config.LoadEPGConfig(filepath.Join(*configDir, "epg.json"))
	if err != nil {
		log.Fatalf("load epg.json: %v", err)
	}
	publicEPGURL := epgCfg.PublicEPGURL(os.Getenv("GITHUB_REPOSITORY"))

	if *epgFinalize {
		runEPGFinalize(epgCfg, *cacheDir, *outDir, *epgReport, publicEPGURL)
		return
	}

	sourcesCfg, err := config.LoadSources(filepath.Join(*configDir, "sources.json"))
	if err != nil {
		log.Fatalf("load sources.json: %v", err)
	}
	customCfgPath := filepath.Join(*configDir, "custom-playlists.json")
	customCfg, err := config.LoadCustomPlaylists(customCfgPath)
	if err != nil {
		log.Fatalf("load custom-playlists.json: %v", err)
	}
	settings, err := config.LoadSettings(filepath.Join(*configDir, "settings.json"))
	if err != nil {
		log.Fatalf("load settings.json: %v", err)
	}
	if *skipFFprobe {
		settings.EnableFFprobe = false
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(settings.JobTimeoutMinutes)*time.Minute)
	defer cancel()

	batches, resReports, err := source.ResolveAll(ctx, sourcesCfg, settings, *customDir, filepath.Join(*cacheDir, "sources"))
	if err != nil {
		log.Fatalf("resolve sources: %v", err)
	}

	candidates, parsedEPGs := m3u.NormalizeAndMerge(batches, sourcesCfg.BlocklistURL)
	var allEPGs []string
	if publicEPGURL != "" && epgCfg.Enabled && !*skipEPG {
		allEPGs = []string{publicEPGURL}
	} else {
		allEPGs = mergeStrings(sourcesCfg.EPGURLs, parsedEPGs)
	}
	log.Printf("resolved %d unique candidate channels across %d enabled sources", len(candidates), len(batches))

	prevState, err := state.Load(*stateFile)
	if err != nil {
		log.Printf("warning: %v", err)
	}

	results := checker.ValidateAll(ctx, candidates, settings)
	outcome, nextState := state.Reconcile(time.Now().UTC(), prevState, results, settings)

	// Check previous published playlist count for sanity gate.
	playlistPath := filepath.Join(*outDir, "playlist.m3u")
	prevCount := countExistingChannels(playlistPath)

	var sanityWarning string
	if sanityErr := state.CheckSanity(len(outcome.Active), prevCount, settings.MinKeepRatio); sanityErr != nil && !*force {
		if prevCount > 0 {
			sanityWarning = sanityErr.Error() + " — keeping previous playlist.m3u"
			log.Printf("WARNING: %s", sanityWarning)
		} else {
			log.Fatalf("%v", sanityErr)
		}
	} else {
		m3uContent := m3u.FormatM3U(outcome.Active, allEPGs, settings.HeaderFormat)
		if err := state.WriteFileAtomic(playlistPath, []byte(m3uContent)); err != nil {
			log.Fatalf("write playlist.m3u: %v", err)
		}
	}

	// Load shared iptv-org API dataset once (unverified metadata for search catalog + custom resolution).
	var dataset *source.IPTVOrgDataset
	catalogCachePath := filepath.Join(*cacheDir, "catalog.json")
	catalogOutPath := filepath.Join(*outDir, "data", "catalog.json")
	if !*skipCatalog {
		ds, dsErr := source.LoadIPTVOrgDataset(ctx, settings, source.DefaultIPTVOrgAPIConfig())
		if dsErr != nil {
			log.Printf("warning: fetch iptv-org catalog dataset: %v", dsErr)
		} else {
			dataset = ds
			catPayload := ds.BuildSearchCatalog()
			if err := source.SaveCatalogCache(catalogCachePath, catPayload); err != nil {
				log.Printf("warning: save catalog cache: %v", err)
			}
			if catBytes, err := json.Marshal(catPayload); err == nil {
				if err := state.WriteFileAtomic(catalogOutPath, catBytes); err != nil {
					log.Printf("warning: write catalog.json: %v", err)
				}
			}
			log.Printf("built unverified catalog index with %d channels", catPayload.Count)
		}
	}
	if dataset == nil {
		if cached, err := source.LoadCatalogCache(catalogCachePath); err == nil {
			if catBytes, err := json.Marshal(cached); err == nil {
				_ = state.WriteFileAtomic(catalogOutPath, catBytes)
			}
			log.Printf("using cached catalog index (%d channels)", cached.Count)
		}
	}

	customPayload := processCustomPlaylists(
		ctx,
		time.Now().UTC(),
		customCfg,
		dataset,
		results,
		prevState,
		&nextState,
		settings,
		allEPGs,
		*outDir,
		*force,
		checker.ValidateAll,
	)

	if err := state.Save(*stateFile, nextState); err != nil {
		log.Printf("warning: save state: %v", err)
	}

	// Copy static web assets and sources.json into output directory.
	if err := copyWebAssets(*webDir, *outDir); err != nil {
		log.Fatalf("copy web assets: %v", err)
	}
	if rawSources, err := os.ReadFile(filepath.Join(*configDir, "sources.json")); err == nil {
		if err := state.WriteFileAtomic(filepath.Join(*outDir, "config", "sources.json"), rawSources); err != nil {
			log.Fatalf("copy sources.json to dist: %v", err)
		}
	}
	if rawCustom, err := os.ReadFile(customCfgPath); err == nil {
		if err := state.WriteFileAtomic(filepath.Join(*outDir, "config", "custom-playlists.json"), rawCustom); err != nil {
			log.Fatalf("copy custom-playlists.json to dist: %v", err)
		}
	} else if emptyCustom, err := json.MarshalIndent(config.CustomPlaylistsFile{Version: 1, Playlists: []config.CustomPlaylist{}}, "", "  "); err == nil {
		_ = state.WriteFileAtomic(filepath.Join(*outDir, "config", "custom-playlists.json"), append(emptyCustom, '\n'))
	}
	if cpBytes, err := json.MarshalIndent(customPayload, "", "  "); err == nil {
		if err := state.WriteFileAtomic(filepath.Join(*outDir, "data", "custom-playlists.json"), cpBytes); err != nil {
			log.Fatalf("write data/custom-playlists.json: %v", err)
		}
	}

	// Build targeted EPG plan across main active + all hosted custom playlists.
	if *epgPlanOut != "" && epgCfg.Enabled && !*skipEPG {
		var customActive []m3u.Channel
		for _, pl := range customPayload.Playlists {
			if !pl.Host {
				continue
			}
			for _, ch := range pl.Channels {
				if ch.Status != "live" && ch.Status != "grace" {
					continue
				}
				tvgID := ch.EPGID
				if tvgID == "" && ch.ChannelID != "" {
					tvgID = ch.ChannelID
					if ch.Feed != "" {
						tvgID = tvgID + "@" + ch.Feed
					}
				}
				customActive = append(customActive, m3u.Channel{
					Name:  ch.Name,
					TVGID: tvgID,
					Logo:  ch.Logo,
				})
			}
		}
		activeEPG := epg.CollectActiveChannels(outcome.Active, customActive)
		guides, gErr := epg.FetchGuides(ctx, epgCfg.GuidesURL, settings.SourceFetchTimeoutSec)
		if gErr != nil {
			log.Printf("warning: fetch guides.json for EPG plan: %v", gErr)
		}
		plan := epg.BuildPlan(time.Now().UTC(), activeEPG, guides, epgCfg)
		if pBytes, err := json.MarshalIndent(plan, "", "  "); err == nil {
			if err := state.WriteFileAtomic(*epgPlanOut, pBytes); err != nil {
				log.Printf("warning: write EPG plan: %v", err)
			} else {
				log.Printf("wrote EPG plan: %d/%d active channels matched across %d sites", plan.MatchedCount, plan.TotalActive, len(plan.SiteOrder))
			}
		}
	}

	// Build compact frontend JSON payloads.
	pubChannels := make([]PublicChannel, 0, len(outcome.Active))
	langCounts := make(map[string]int)
	for _, ch := range outcome.Active {
		langCounts[ch.Language]++
		logo := ""
		if strings.HasPrefix(strings.ToLower(ch.Logo), "https://") {
			logo = ch.Logo
		}
		safeURL := ""
		if _, err := security.ValidateExternalURL(ch.URL); err == nil {
			safeURL = ch.URL
		}
		pubChannels = append(pubChannels, PublicChannel{
			Name:          ch.Name,
			Language:      ch.Language,
			Category:      ch.Category,
			Group:         ch.Group,
			URL:           safeURL,
			Logo:          logo,
			Resolution:    ch.Resolution,
			Codec:         ch.Codec,
			Status:        ch.Status,
			FailCount:     ch.FailCount,
			FailureReason: ch.FailureReason,
			FailureDetail: ch.FailureDetail,
		})
	}

	failureCounts := make(map[string]int)
	diags := make([]DiagnosticItem, 0, len(outcome.Failed))
	for _, ch := range outcome.Failed {
		reason := ch.FailureReason
		if reason == "" {
			reason = "unknown"
		}
		failureCounts[reason]++
		diags = append(diags, DiagnosticItem{
			Name:      ch.Name,
			Language:  ch.Language,
			Group:     ch.Group,
			Reason:    reason,
			Detail:    ch.FailureDetail,
			FailCount: ch.FailCount,
		})
	}

	status := StatusPayload{
		UpdatedAt:       time.Now().UTC(),
		DurationMS:      time.Since(started).Milliseconds(),
		TotalCandidates: len(candidates),
		WorkingCount:    len(outcome.Active),
		LiveCount:       outcome.LiveCount,
		GraceCount:      outcome.GraceCount,
		FailedCount:     outcome.FailedCount,
		GeoBlockedCount: failureCounts["geo_blocked"],
		SanityWarning:   sanityWarning,
		Sources:         resReports,
		LanguageCounts:  langCounts,
		FailureCounts:   failureCounts,
		Diagnostics:     diags,
	}

	if plBytes, err := json.Marshal(pubChannels); err != nil {
		log.Fatalf("marshal playlist.json: %v", err)
	} else if err := state.WriteFileAtomic(filepath.Join(*outDir, "data", "playlist.json"), plBytes); err != nil {
		log.Fatalf("write playlist.json: %v", err)
	}

	if stBytes, err := json.MarshalIndent(status, "", "  "); err != nil {
		log.Fatalf("marshal status.json: %v", err)
	} else if err := state.WriteFileAtomic(filepath.Join(*outDir, "data", "status.json"), stBytes); err != nil {
		log.Fatalf("write status.json: %v", err)
	}

	log.Printf("done in %s: %d working (%d live, %d grace), %d failed (%d geo-blocked)",
		time.Since(started).Round(time.Millisecond),
		len(outcome.Active), outcome.LiveCount, outcome.GraceCount,
		outcome.FailedCount, failureCounts["geo_blocked"])
}

func runEPGFinalize(epgCfg config.EPGConfig, cacheDir, outDir, reportPath, publicEPGURL string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	planPath := filepath.Join(cacheDir, "epg-plan.json")
	var plan epg.Plan
	if data, err := os.ReadFile(filepath.Clean(planPath)); err != nil {
		log.Printf("warning: read EPG plan %s: %v", planPath, err)
	} else if err := json.Unmarshal(data, &plan); err != nil {
		log.Printf("warning: parse EPG plan: %v", err)
	}

	var grabRep epg.GrabReport
	if data, err := os.ReadFile(filepath.Clean(reportPath)); err == nil {
		_ = json.Unmarshal(data, &grabRep)
	}

	outGZ := filepath.Join(outDir, "epg.xml.gz")
	cacheGZ := filepath.Join(cacheDir, "epg.xml.gz")
	epgStatus, err := epg.MergeXMLTV(ctx, plan.ActiveChannels, grabRep, epgCfg.FallbackXMLTVURLs, epgCfg.MaxFallbackBytes, outGZ, cacheGZ, publicEPGURL)
	if err != nil {
		log.Printf("warning: merge EPG: %v", err)
		epgStatus.Warning = err.Error()
	}

	statusPath := filepath.Join(outDir, "data", "status.json")
	if raw, err := os.ReadFile(statusPath); err == nil {
		var status StatusPayload
		if err := json.Unmarshal(raw, &status); err == nil {
			status.EPG = &epgStatus
			if updated, err := json.MarshalIndent(status, "", "  "); err == nil {
				_ = state.WriteFileAtomic(statusPath, updated)
			}
		}
	}

	log.Printf("EPG finalized: %d/%d channels (%d%%), %d programmes",
		epgStatus.MatchedChannels, epgStatus.TotalChannels, epgStatus.CoveragePct, epgStatus.ProgrammeCount)
}

func countExistingChannels(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pl, err := m3u.Parse(bytes.NewReader(data))
	if err != nil {
		return 0
	}
	return len(pl.Channels)
}

func copyWebAssets(webDir, outDir string) error {
	entries, err := os.ReadDir(webDir)
	if err != nil {
		return fmt.Errorf("read web dir: %w", err)
	}
	hashes := make(map[string]string)
	files := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		data, err := os.ReadFile(filepath.Join(webDir, name))
		if err != nil {
			return err
		}
		files[name] = data
		sum := sha256.Sum256(data)
		hashes[name] = hex.EncodeToString(sum[:4])
	}
	for name, data := range files {
		if name == "index.html" {
			html := string(data)
			if h, ok := hashes["styles.css"]; ok {
				html = strings.ReplaceAll(html, `href="styles.css"`, `href="styles.css?v=`+h+`"`)
			}
			if h, ok := hashes["app.js"]; ok {
				html = strings.ReplaceAll(html, `src="app.js"`, `src="app.js?v=`+h+`"`)
			}
			data = []byte(html)
		}
		if err := state.WriteFileAtomic(filepath.Join(outDir, name), data); err != nil {
			return err
		}
	}
	return nil
}

func mergeStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}
