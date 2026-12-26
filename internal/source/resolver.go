package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
)

// ResolutionReport describes how a configured source was resolved during a sync run.
type ResolutionReport struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Method     string `json:"method"` // "primary" | "fallback_url" | "fallback_api" | "cache" | "local" | "failed"
	ChannelCnt int    `json:"channel_count"`
	Detail     string `json:"detail,omitempty"`
}

// ResolveAll fetches and parses every enabled source using fallback URLs, optional API fallback, and cache.
func ResolveAll(ctx context.Context, cfg config.SourcesFile, settings config.Settings, customDir, cacheDir string) ([]m3u.SourceBatch, []ResolutionReport, error) {
	client := security.NewSafeHTTPClient(time.Duration(settings.SourceFetchTimeoutSec)*time.Second, 5)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("create source cache dir: %w", err)
	}

	var batches []m3u.SourceBatch
	var reports []ResolutionReport

	for _, src := range cfg.Sources {
		if !src.Enabled {
			continue
		}
		batch, rep := resolveOne(ctx, client, src, settings, customDir, cacheDir)
		reports = append(reports, rep)
		if len(batch.Playlist.Channels) > 0 {
			batches = append(batches, batch)
		}
	}

	if len(batches) == 0 {
		return nil, reports, fmt.Errorf("all enabled playlist sources failed to resolve")
	}
	return batches, reports, nil
}

func resolveOne(ctx context.Context, client *http.Client, src config.SourceConfig, settings config.Settings, customDir, cacheDir string) (m3u.SourceBatch, ResolutionReport) {
	rep := ResolutionReport{ID: src.ID, Label: src.Label}
	cachePath := filepath.Join(cacheDir, src.ID+".m3u")

	var lastErr error
	for idx, rawURL := range src.URLs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "local://") {
			pl, rawBytes, err := loadLocalM3U(customDir, rawURL, settings.SourceMaxBytes)
			if err == nil && len(pl.Channels) > 0 {
				rep.Method = "local"
				rep.ChannelCnt = len(pl.Channels)
				_ = writeCache(cachePath, rawBytes)
				return m3u.SourceBatch{Source: src, Playlist: pl}, rep
			}
			lastErr = err
			continue
		}

		pl, rawBytes, err := fetchM3U(ctx, client, rawURL, settings.SourceMaxBytes)
		if err == nil && len(pl.Channels) > 0 {
			if idx == 0 {
				rep.Method = "primary"
			} else {
				rep.Method = "fallback_url"
				rep.Detail = fmt.Sprintf("resolved via fallback #%d", idx+1)
			}
			rep.ChannelCnt = len(pl.Channels)
			_ = writeCache(cachePath, rawBytes)
			return m3u.SourceBatch{Source: src, Playlist: pl}, rep
		}
		lastErr = err
	}

	// Fallback 2: Structured iptv-org API builder if configured.
	if src.FallbackAPI != nil && src.FallbackAPI.LanguageCode != "" {
		pl, err := BuildFromIPTVOrgAPI(ctx, client, *src.FallbackAPI, settings.SourceMaxBytes*3)
		if err == nil && len(pl.Channels) > 0 {
			rep.Method = "fallback_api"
			rep.ChannelCnt = len(pl.Channels)
			rep.Detail = "synthesized from structured iptv-org API"
			formatted := m3u.FormatM3U(pl.Channels, pl.EPGURLs, "extvlcopt")
			_ = writeCache(cachePath, []byte(formatted))
			return m3u.SourceBatch{Source: src, Playlist: pl}, rep
		}
		if err != nil {
			lastErr = err
		}
	}

	// Fallback 3: Last-known-good cached source snapshot.
	if data, err := os.ReadFile(cachePath); err == nil {
		if pl, parseErr := m3u.Parse(bytes.NewReader(data)); parseErr == nil && len(pl.Channels) > 0 {
			rep.Method = "cache"
			rep.ChannelCnt = len(pl.Channels)
			rep.Detail = "upstream unavailable; using cached snapshot"
			return m3u.SourceBatch{Source: src, Playlist: pl}, rep
		}
	}

	rep.Method = "failed"
	if lastErr != nil {
		rep.Detail = security.SanitizeText(lastErr.Error())
	} else {
		rep.Detail = "no channels resolved"
	}
	return m3u.SourceBatch{Source: src}, rep
}

func loadLocalM3U(customDir, rawURI string, maxBytes int64) (m3u.Playlist, []byte, error) {
	resolved, err := security.ResolveLocalFile(customDir, rawURI)
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	pl, err := m3u.Parse(bytes.NewReader(data))
	return pl, data, err
}

func fetchM3U(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) (m3u.Playlist, []byte, error) {
	u, err := security.ValidateExternalURL(rawURL)
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	req.Header.Set("User-Agent", "StreamSync/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return m3u.Playlist{}, nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, security.RedactURL(rawURL))
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return m3u.Playlist{}, nil, err
	}
	if !bytes.Contains(data, []byte("#EXTINF")) {
		return m3u.Playlist{}, nil, fmt.Errorf("response missing #EXTINF markers")
	}

	pl, err := m3u.Parse(bytes.NewReader(data))
	return pl, data, err
}

func writeCache(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type apiChannel struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	AltNames   []string `json:"alt_names"`
	Country    string   `json:"country"`
	Categories []string `json:"categories"`
	IsNSFW     bool     `json:"is_nsfw"`
	Closed     *string  `json:"closed"`
}

type apiFeed struct {
	Channel   string   `json:"channel"`
	ID        string   `json:"id"`
	IsMain    bool     `json:"is_main"`
	Languages []string `json:"languages"`
}

type apiStream struct {
	Channel   string   `json:"channel"`
	Feed      string   `json:"feed"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Quality   string   `json:"quality"`
	Labels    []string `json:"labels"`
	UserAgent string   `json:"user_agent"`
	Referrer  string   `json:"referrer"`
}

type apiLogo struct {
	Channel string `json:"channel"`
	Feed    string `json:"feed"`
	InUse   bool   `json:"in_use"`
	URL     string `json:"url"`
}

// BuildFromIPTVOrgAPI synthesizes an M3U playlist from iptv-org structured JSON API endpoints.
func BuildFromIPTVOrgAPI(ctx context.Context, client *http.Client, apiCfg config.FallbackAPICfg, maxBytes int64) (m3u.Playlist, error) {
	if apiCfg.ChannelsURL == "" || apiCfg.StreamsURL == "" || apiCfg.FeedsURL == "" {
		return m3u.Playlist{}, fmt.Errorf("incomplete fallback_api endpoints")
	}

	var channels []apiChannel
	if err := fetchJSON(ctx, client, apiCfg.ChannelsURL, maxBytes, &channels); err != nil {
		return m3u.Playlist{}, fmt.Errorf("fetch channels api: %w", err)
	}
	var feeds []apiFeed
	if err := fetchJSON(ctx, client, apiCfg.FeedsURL, maxBytes, &feeds); err != nil {
		return m3u.Playlist{}, fmt.Errorf("fetch feeds api: %w", err)
	}
	var streams []apiStream
	if err := fetchJSON(ctx, client, apiCfg.StreamsURL, maxBytes, &streams); err != nil {
		return m3u.Playlist{}, fmt.Errorf("fetch streams api: %w", err)
	}

	logoMap := make(map[string]string)
	if apiCfg.LogosURL != "" {
		var logos []apiLogo
		if err := fetchJSON(ctx, client, apiCfg.LogosURL, maxBytes, &logos); err == nil {
			for _, l := range logos {
				if !l.InUse || l.URL == "" {
					continue
				}
				if _, err := security.ValidateExternalURL(l.URL); err != nil {
					continue
				}
				key := l.Channel + "#" + l.Feed
				if _, exists := logoMap[key]; !exists {
					logoMap[key] = l.URL
				}
				if _, exists := logoMap[l.Channel]; !exists {
					logoMap[l.Channel] = l.URL
				}
			}
		}
	}

	chanMap := make(map[string]apiChannel, len(channels))
	for _, c := range channels {
		if c.IsNSFW || c.Closed != nil {
			continue
		}
		chanMap[c.ID] = c
	}

	targetLang := strings.ToLower(strings.TrimSpace(apiCfg.LanguageCode))
	matchingFeed := make(map[string]bool)
	mainLangMatch := make(map[string]bool)
	for _, f := range feeds {
		hasLang := false
		for _, l := range f.Languages {
			if strings.ToLower(l) == targetLang {
				hasLang = true
				break
			}
		}
		if !hasLang {
			continue
		}
		matchingFeed[f.Channel+"#"+f.ID] = true
		if f.IsMain {
			mainLangMatch[f.Channel] = true
		}
	}

	var pl m3u.Playlist
	for _, s := range streams {
		if _, err := security.ValidateExternalURL(s.URL); err != nil {
			continue
		}
		if s.Channel == "" {
			continue
		}
		if !matchingFeed[s.Channel+"#"+s.Feed] && !(s.Feed == "" && mainLangMatch[s.Channel]) {
			continue
		}
		c, ok := chanMap[s.Channel]
		if !ok {
			continue
		}

		name := s.Title
		if name == "" {
			name = c.Name
		}
		if s.Quality != "" && !strings.Contains(name, s.Quality) {
			name = fmt.Sprintf("%s (%s)", name, s.Quality)
		}
		for _, lbl := range s.Labels {
			if lbl != "" {
				name = fmt.Sprintf("%s [%s]", name, lbl)
			}
		}

		cat := "General"
		if len(c.Categories) > 0 && c.Categories[0] != "" {
			cat = strings.ToUpper(c.Categories[0][:1]) + c.Categories[0][1:]
		}

		logo := logoMap[s.Channel+"#"+s.Feed]
		if logo == "" {
			logo = logoMap[s.Channel]
		}

		pl.Channels = append(pl.Channels, m3u.Channel{
			Name:         security.SanitizeText(name),
			URL:          security.SanitizeText(s.URL),
			CanonicalURL: strings.TrimSpace(s.URL),
			TVGID:        security.SanitizeAttr(c.ID),
			Logo:         security.SanitizeAttr(logo),
			Category:     security.SanitizeAttr(cat),
			UserAgent:    security.SanitizeText(s.UserAgent),
			Referrer:     security.SanitizeText(s.Referrer),
		})
	}

	return pl, nil
}

func fetchJSON(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, dst any) error {
	u, err := security.ValidateExternalURL(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "StreamSync/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}
