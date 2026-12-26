package source

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
)

const (
	// DefaultIPTVOrgChannelsURL is the public iptv-org channels catalog endpoint.
	DefaultIPTVOrgChannelsURL = "https://iptv-org.github.io/api/channels.json"
	// DefaultIPTVOrgFeedsURL is the public iptv-org feeds catalog endpoint.
	DefaultIPTVOrgFeedsURL = "https://iptv-org.github.io/api/feeds.json"
	// DefaultIPTVOrgStreamsURL is the public iptv-org streams catalog endpoint.
	DefaultIPTVOrgStreamsURL = "https://iptv-org.github.io/api/streams.json"
	// DefaultIPTVOrgLogosURL is the public iptv-org logos catalog endpoint.
	DefaultIPTVOrgLogosURL = "https://iptv-org.github.io/api/logos.json"
	// DefaultIPTVOrgCountriesURL is the public iptv-org countries lookup endpoint.
	DefaultIPTVOrgCountriesURL = "https://iptv-org.github.io/api/countries.json"
	// DefaultIPTVOrgLanguagesURL is the public iptv-org languages lookup endpoint.
	DefaultIPTVOrgLanguagesURL = "https://iptv-org.github.io/api/languages.json"
)

type apiCountry struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Flag string `json:"flag"`
}

type apiLanguage struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// DefaultIPTVOrgAPIConfig returns the default structured iptv-org JSON API endpoints.
func DefaultIPTVOrgAPIConfig() config.FallbackAPICfg {
	return config.FallbackAPICfg{
		ChannelsURL: DefaultIPTVOrgChannelsURL,
		FeedsURL:    DefaultIPTVOrgFeedsURL,
		StreamsURL:  DefaultIPTVOrgStreamsURL,
		LogosURL:    DefaultIPTVOrgLogosURL,
	}
}

// IPTVOrgDataset holds parsed iptv-org API records fetched once per sync run.
type IPTVOrgDataset struct {
	FetchedAt time.Time
	Channels  []apiChannel
	Feeds     []apiFeed
	Streams   []apiStream
	Logos     []apiLogo
	Countries []apiCountry
	Languages []apiLanguage

	chanByID     map[string]apiChannel
	feedLangs    map[string][]string // key: channel#feed
	mainLangs    map[string][]string // key: channel
	logoByKey    map[string]string   // key: channel#feed or channel
	countryNames map[string]string   // key: UPPER ISO alpha-2
	langNames    map[string]string   // key: lower ISO 639-3
	streamsBy    map[string][]apiStream
	streamsCh    map[string][]apiStream
}

// CatalogPayload is the compact unverified searchable catalog served to the frontend.
type CatalogPayload struct {
	UpdatedAt time.Time         `json:"updated_at"`
	Count     int               `json:"count"`
	Countries map[string]string `json:"countries,omitempty"`
	Languages map[string]string `json:"languages,omitempty"`
	Items     []CatalogEntry    `json:"items"`
}

// CatalogEntry uses short JSON keys to minimize payload size for the browser search index.
type CatalogEntry struct {
	ID         string   `json:"i,omitempty"` // channel_id (empty for unmapped streams)
	Name       string   `json:"n"`           // display name
	AltNames   []string `json:"a,omitempty"` // alternate search names
	Country    string   `json:"c,omitempty"` // ISO alpha-2 country code
	Languages  []string `json:"l,omitempty"` // ISO 639-3 language codes
	Categories []string `json:"g,omitempty"` // category IDs/names
	Feed       string   `json:"f,omitempty"` // feed id (e.g. HD, SD)
	Quality    string   `json:"q,omitempty"` // best known quality (e.g. 1080p)
	Labels     []string `json:"t,omitempty"` // e.g. ["Not 24/7", "Geo-blocked"]
	Streams    int      `json:"s"`           // number of streams available
	Logo       string   `json:"o,omitempty"` // https logo URL
	URL        string   `json:"u"`           // primary stream URL
}

// CustomCandidateGroup represents a single saved channel entry and its ordered stream candidates.
type CustomCandidateGroup struct {
	Ref        config.CustomChannelRef
	Key        string
	Display    string
	Candidates []m3u.Channel
}

// LoadIPTVOrgDataset fetches channels, feeds, streams, and logos once and builds lookup indexes.
func LoadIPTVOrgDataset(ctx context.Context, settings config.Settings, apiCfg config.FallbackAPICfg) (*IPTVOrgDataset, error) {
	if apiCfg.ChannelsURL == "" {
		apiCfg.ChannelsURL = DefaultIPTVOrgChannelsURL
	}
	if apiCfg.FeedsURL == "" {
		apiCfg.FeedsURL = DefaultIPTVOrgFeedsURL
	}
	if apiCfg.StreamsURL == "" {
		apiCfg.StreamsURL = DefaultIPTVOrgStreamsURL
	}
	if apiCfg.LogosURL == "" {
		apiCfg.LogosURL = DefaultIPTVOrgLogosURL
	}

	client := security.NewSafeHTTPClient(time.Duration(settings.SourceFetchTimeoutSec)*time.Second, 5)
	maxBytes := settings.SourceMaxBytes * 3
	if maxBytes < 20*1024*1024 {
		maxBytes = 20 * 1024 * 1024
	}

	ds := &IPTVOrgDataset{FetchedAt: time.Now().UTC()}
	if err := fetchJSON(ctx, client, apiCfg.ChannelsURL, maxBytes, &ds.Channels); err != nil {
		return nil, fmt.Errorf("fetch channels api: %w", err)
	}
	if err := fetchJSON(ctx, client, apiCfg.FeedsURL, maxBytes, &ds.Feeds); err != nil {
		return nil, fmt.Errorf("fetch feeds api: %w", err)
	}
	if err := fetchJSON(ctx, client, apiCfg.StreamsURL, maxBytes, &ds.Streams); err != nil {
		return nil, fmt.Errorf("fetch streams api: %w", err)
	}
	if apiCfg.LogosURL != "" {
		// Logos are optional enhancement; continue cleanly if logos.json fails.
		_ = fetchJSON(ctx, client, apiCfg.LogosURL, maxBytes, &ds.Logos)
	}
	// Human-readable country and language lookup tables (tiny, optional fallback).
	_ = fetchJSON(ctx, client, DefaultIPTVOrgCountriesURL, maxBytes, &ds.Countries)
	_ = fetchJSON(ctx, client, DefaultIPTVOrgLanguagesURL, maxBytes, &ds.Languages)
	ds.buildIndexes()
	return ds, nil
}

func (ds *IPTVOrgDataset) buildIndexes() {
	ds.chanByID = make(map[string]apiChannel, len(ds.Channels))
	for _, c := range ds.Channels {
		if c.ID == "" || c.IsNSFW || c.Closed != nil {
			continue
		}
		ds.chanByID[c.ID] = c
	}

	ds.feedLangs = make(map[string][]string, len(ds.Feeds))
	ds.mainLangs = make(map[string][]string, len(ds.Feeds)/2+1)
	for _, f := range ds.Feeds {
		if f.Channel == "" || len(f.Languages) == 0 {
			continue
		}
		key := f.Channel + "#" + f.ID
		ds.feedLangs[key] = appendUniqueStrings(ds.feedLangs[key], f.Languages...)
		if f.IsMain || len(ds.mainLangs[f.Channel]) == 0 {
			ds.mainLangs[f.Channel] = appendUniqueStrings(ds.mainLangs[f.Channel], f.Languages...)
		}
	}

	ds.logoByKey = make(map[string]string, len(ds.Logos))
	for _, l := range ds.Logos {
		if !l.InUse || l.URL == "" || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(l.URL)), "https://") {
			continue
		}
		if _, err := security.ValidateExternalURL(l.URL); err != nil {
			continue
		}
		key := l.Channel + "#" + l.Feed
		if _, ok := ds.logoByKey[key]; !ok {
			ds.logoByKey[key] = l.URL
		}
		if _, ok := ds.logoByKey[l.Channel]; !ok {
			ds.logoByKey[l.Channel] = l.URL
		}
	}

	ds.countryNames = make(map[string]string, len(ds.Countries))
	for _, c := range ds.Countries {
		code := strings.ToUpper(strings.TrimSpace(c.Code))
		name := security.SanitizeText(c.Name)
		if code != "" && name != "" {
			ds.countryNames[code] = name
		}
	}

	ds.langNames = make(map[string]string, len(ds.Languages))
	for _, l := range ds.Languages {
		code := strings.ToLower(strings.TrimSpace(l.Code))
		name := security.SanitizeText(l.Name)
		if code != "" && name != "" {
			ds.langNames[code] = name
		}
	}

	ds.streamsBy = make(map[string][]apiStream, len(ds.Streams))
	ds.streamsCh = make(map[string][]apiStream, len(ds.Streams)/2+1)
	for _, s := range ds.Streams {
		if _, err := security.ValidateExternalURL(s.URL); err != nil {
			continue
		}
		if s.Channel == "" {
			continue
		}
		key := s.Channel + "#" + s.Feed
		ds.streamsBy[key] = append(ds.streamsBy[key], s)
		ds.streamsCh[s.Channel] = append(ds.streamsCh[s.Channel], s)
	}
}

func (ds *IPTVOrgDataset) ensureIndexes() {
	if ds.chanByID == nil {
		ds.buildIndexes()
	}
}

// BuildSearchCatalog converts the dataset into a compact unverified catalog without probing streams.
func (ds *IPTVOrgDataset) BuildSearchCatalog() CatalogPayload {
	ds.ensureIndexes()
	type group struct {
		channelID string
		feed      string
		streams   []apiStream
	}

	groups := make(map[string]*group, len(ds.streamsBy))
	var order []string

	for _, s := range ds.Streams {
		if _, err := security.ValidateExternalURL(s.URL); err != nil {
			continue
		}
		if s.Channel != "" {
			if _, ok := ds.chanByID[s.Channel]; !ok {
				continue
			}
			key := s.Channel + "#" + s.Feed
			g, exists := groups[key]
			if !exists {
				g = &group{channelID: s.Channel, feed: s.Feed}
				groups[key] = g
				order = append(order, key)
			}
			g.streams = append(g.streams, s)
			continue
		}
		// Keep unmapped streams searchable using title + URL fallback.
		title := security.SanitizeText(s.Title)
		if title == "" {
			continue
		}
		key := "url#" + m3u.CanonicalizeURL(s.URL)
		if _, exists := groups[key]; exists {
			continue
		}
		groups[key] = &group{streams: []apiStream{s}}
		order = append(order, key)
	}

	items := make([]CatalogEntry, 0, len(order))
	for _, key := range order {
		g := groups[key]
		sorted := append([]apiStream(nil), g.streams...)
		sortStreamsByPreference(sorted)
		best := sorted[0]

		if g.channelID == "" {
			items = append(items, CatalogEntry{
				Name:    security.SanitizeText(best.Title),
				Quality: security.SanitizeText(best.Quality),
				Labels:  sanitizeSlice(best.Labels),
				Streams: len(sorted),
				URL:     security.SanitizeText(best.URL),
			})
			continue
		}

		c := ds.chanByID[g.channelID]
		langs := ds.feedLangs[g.channelID+"#"+g.feed]
		if len(langs) == 0 {
			langs = ds.mainLangs[g.channelID]
		}
		logo := ds.logoByKey[g.channelID+"#"+g.feed]
		if logo == "" {
			logo = ds.logoByKey[g.channelID]
		}

		name := security.SanitizeText(c.Name)
		if name == "" {
			name = security.SanitizeText(best.Title)
		}
		if g.feed != "" && !strings.EqualFold(g.feed, "SD") && !strings.Contains(strings.ToLower(name), strings.ToLower(g.feed)) {
			// Preserve concise feed hint only when distinct and not generic SD.
			if len(ds.streamsCh[g.channelID]) > len(g.streams) {
				name = fmt.Sprintf("%s (%s)", name, security.SanitizeText(g.feed))
			}
		}

		items = append(items, CatalogEntry{
			ID:         security.SanitizeAttr(c.ID),
			Name:       name,
			AltNames:   sanitizeSlice(c.AltNames),
			Country:    strings.ToUpper(security.SanitizeAttr(c.Country)),
			Languages:  sanitizeLowerSlice(langs),
			Categories: formatCategories(c.Categories),
			Feed:       security.SanitizeAttr(g.feed),
			Quality:    security.SanitizeText(best.Quality),
			Labels:     sanitizeSlice(best.Labels),
			Streams:    len(sorted),
			Logo:       security.SanitizeAttr(logo),
			URL:        security.SanitizeText(best.URL),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		li := strings.ToLower(items[i].Name)
		lj := strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].ID < items[j].ID
	})

	usedCountries := make(map[string]string)
	usedLanguages := make(map[string]string)
	for _, it := range items {
		if it.Country != "" {
			if name, ok := ds.countryNames[it.Country]; ok {
				usedCountries[it.Country] = name
			}
		}
		for _, code := range it.Languages {
			if name, ok := ds.langNames[code]; ok {
				usedLanguages[code] = name
			}
		}
	}

	return CatalogPayload{
		UpdatedAt: ds.FetchedAt,
		Count:     len(items),
		Countries: usedCountries,
		Languages: usedLanguages,
		Items:     items,
	}
}

// ResolveCustomCandidates builds ordered stream candidates for a single hosted custom playlist.
// If ds is nil, it falls back cleanly to each channel's saved fallback_url.
func ResolveCustomCandidates(pl config.CustomPlaylist, ds *IPTVOrgDataset) []CustomCandidateGroup {
	if ds != nil {
		ds.ensureIndexes()
	}

	groups := make([]CustomCandidateGroup, 0, len(pl.Channels))
	for idx, ref := range pl.Channels {
		var rawStreams []apiStream
		var chMeta apiChannel
		hasMeta := false
		logo := ""

		if ds != nil && ref.ChannelID != "" {
			if meta, ok := ds.chanByID[ref.ChannelID]; ok {
				chMeta = meta
				hasMeta = true
			}
			feedKey := ref.ChannelID + "#" + ref.Feed
			if ref.Feed != "" {
				rawStreams = append(rawStreams, ds.streamsBy[feedKey]...)
			}
			if len(rawStreams) == 0 || (pl.AutoFailover && len(ds.streamsCh[ref.ChannelID]) > len(rawStreams)) {
				rawStreams = appendUniqueStreams(rawStreams, ds.streamsCh[ref.ChannelID]...)
			}
			logo = ds.logoByKey[feedKey]
			if logo == "" {
				logo = ds.logoByKey[ref.ChannelID]
			}
		}

		sortStreamsByPreference(rawStreams)
		if !pl.AutoFailover && len(rawStreams) > 1 {
			rawStreams = rawStreams[:1]
		}

		display := security.SanitizeText(ref.Name)
		if display == "" && hasMeta {
			display = security.SanitizeText(chMeta.Name)
		}
		if display == "" && len(rawStreams) > 0 {
			display = security.SanitizeText(rawStreams[0].Title)
		}
		if display == "" {
			display = ref.ChannelID
		}

		cat := "General"
		if hasMeta && len(chMeta.Categories) > 0 && chMeta.Categories[0] != "" {
			cat = titleCase(chMeta.Categories[0])
		}
		country := "Global"
		if hasMeta && strings.TrimSpace(chMeta.Country) != "" {
			country = strings.ToUpper(strings.TrimSpace(chMeta.Country))
		}
		groupName := customGroupName(pl, cat, country)

		tvgID := strings.TrimSpace(ref.EPGID)
		if tvgID == "" {
			tvgID = ref.ChannelID
			if tvgID != "" && ref.Feed != "" {
				tvgID = tvgID + "@" + ref.Feed
			}
		}

		seenURLs := make(map[string]struct{})
		var candidates []m3u.Channel
		addCand := func(rawURL, quality, ua, referrer string) {
			if _, err := security.ValidateExternalURL(rawURL); err != nil {
				return
			}
			canon := m3u.CanonicalizeURL(rawURL)
			if _, dup := seenURLs[canon]; dup {
				return
			}
			seenURLs[canon] = struct{}{}
			name := display
			if quality != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(quality)) {
				name = fmt.Sprintf("%s (%s)", name, security.SanitizeText(quality))
			}
			candidates = append(candidates, m3u.Channel{
				Name:         name,
				URL:          security.SanitizeText(rawURL),
				CanonicalURL: canon,
				TVGID:        security.SanitizeAttr(tvgID),
				Logo:         security.SanitizeAttr(logo),
				Category:     security.SanitizeAttr(cat),
				Language:     security.SanitizeAttr(country),
				Group:        security.SanitizeAttr(groupName),
				SourceID:     "custom:" + pl.ID,
				Priority:     idx + 1,
				UserAgent:    security.SanitizeText(ua),
				Referrer:     security.SanitizeText(referrer),
			})
		}

		for _, s := range rawStreams {
			addCand(s.URL, s.Quality, s.UserAgent, s.Referrer)
		}
		if ref.FallbackURL != "" && (pl.AutoFailover || len(candidates) == 0) {
			addCand(ref.FallbackURL, "", "", "")
		}

		if len(candidates) == 0 {
			continue
		}
		key := fmt.Sprintf("%d:%s:%s", idx, ref.ChannelID, ref.Feed)
		groups = append(groups, CustomCandidateGroup{
			Ref:        ref,
			Key:        key,
			Display:    display,
			Candidates: candidates,
		})
	}
	return groups
}

// SaveCatalogCache persists the compact catalog JSON for fallback on transient API outages.
func SaveCatalogCache(path string, payload CatalogPayload) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0o755); err != nil {
		return err
	}
	return writeCache(clean, data)
}

// LoadCatalogCache reads a previously saved compact catalog JSON snapshot.
func LoadCatalogCache(path string) (CatalogPayload, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return CatalogPayload{}, err
	}
	var payload CatalogPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return CatalogPayload{}, err
	}
	return payload, nil
}

func customGroupName(pl config.CustomPlaylist, category, country string) string {
	switch pl.GroupMode {
	case "single":
		return security.SanitizeText(pl.Name)
	case "country":
		return country
	default:
		return category
	}
}

func sortStreamsByPreference(streams []apiStream) {
	sort.SliceStable(streams, func(i, j int) bool {
		ni := hasLabel(streams[i].Labels, "not 24/7")
		nj := hasLabel(streams[j].Labels, "not 24/7")
		if ni != nj {
			return !ni
		}
		gi := hasLabel(streams[i].Labels, "geo-blocked")
		gj := hasLabel(streams[j].Labels, "geo-blocked")
		if gi != gj {
			return !gi
		}
		hi := strings.HasPrefix(strings.ToLower(streams[i].URL), "https://")
		hj := strings.HasPrefix(strings.ToLower(streams[j].URL), "https://")
		if hi != hj {
			return hi
		}
		return qualityScore(streams[i].Quality) > qualityScore(streams[j].Quality)
	})
}

func hasLabel(labels []string, target string) bool {
	for _, l := range labels {
		if strings.EqualFold(strings.TrimSpace(l), target) {
			return true
		}
	}
	return false
}

func qualityScore(q string) int {
	q = strings.ToLower(strings.TrimSpace(q))
	q = strings.TrimSuffix(q, "p")
	q = strings.TrimSuffix(q, "i")
	if v, err := strconv.Atoi(q); err == nil {
		return v
	}
	return 0
}

func formatCategories(cats []string) []string {
	var out []string
	for _, c := range cats {
		c = titleCase(security.SanitizeText(c))
		if c != "" {
			out = appendUniqueStrings(out, c)
		}
	}
	return out
}

func titleCase(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func sanitizeSlice(in []string) []string {
	var out []string
	for _, s := range in {
		if c := security.SanitizeText(s); c != "" {
			out = appendUniqueStrings(out, c)
		}
	}
	return out
}

func sanitizeLowerSlice(in []string) []string {
	var out []string
	for _, s := range in {
		if c := strings.ToLower(security.SanitizeText(s)); c != "" {
			out = appendUniqueStrings(out, c)
		}
	}
	return out
}

func appendUniqueStrings(dst []string, items ...string) []string {
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		found := false
		for _, existing := range dst {
			if existing == item {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, item)
		}
	}
	return dst
}

func appendUniqueStreams(dst []apiStream, items ...apiStream) []apiStream {
	seen := make(map[string]struct{}, len(dst))
	for _, s := range dst {
		seen[m3u.CanonicalizeURL(s.URL)] = struct{}{}
	}
	for _, s := range items {
		c := m3u.CanonicalizeURL(s.URL)
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		dst = append(dst, s)
	}
	return dst
}
