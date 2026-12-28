package epg

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
)

// ActiveChannel represents a unique channel needing EPG coverage from main or hosted custom playlists.
type ActiveChannel struct {
	TVGID  string `json:"tvg_id"`
	BaseID string `json:"base_id"`
	Feed   string `json:"feed,omitempty"`
	Name   string `json:"name"`
	Logo   string `json:"logo,omitempty"`
}

// GuideEntry mirrors a record from iptv-org/api/guides.json.
type GuideEntry struct {
	Channel  string `json:"channel"`
	Feed     string `json:"feed"`
	Site     string `json:"site"`
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	Lang     string `json:"lang"`
}

// GuideCandidate is one ranked guide source option for a single channel.
type GuideCandidate struct {
	Site     string `json:"site"`
	SiteID   string `json:"site_id"`
	Lang     string `json:"lang,omitempty"`
	SiteName string `json:"site_name,omitempty"`
}

// PlannedChannel links an active playlist channel to its ordered fallback guide candidates.
type PlannedChannel struct {
	TVGID      string           `json:"tvg_id"`
	Name       string           `json:"name"`
	Candidates []GuideCandidate `json:"candidates"`
}

// Plan is serialized for the Node iptv-org/epg grabber script with geo-block failover.
type Plan struct {
	GeneratedAt     time.Time        `json:"generated_at"`
	Days            int              `json:"days"`
	SiteTimeoutSec  int              `json:"site_timeout_sec"`
	ProbeTimeoutSec int              `json:"probe_timeout_sec"`
	TotalActive     int              `json:"total_active"`
	MatchedCount    int              `json:"matched_count"`
	SiteOrder       []string         `json:"site_order"`
	ActiveChannels  []ActiveChannel  `json:"active_channels"`
	PlannedChannels []PlannedChannel `json:"planned_channels"`
}

// SiteReport records outcome of grabbing or probing a single guide source.
type SiteReport struct {
	Site     string `json:"site"`
	Status   string `json:"status"` // "ok" | "geo_blocked" | "error" | "fallback" | "skipped"
	Channels int    `json:"channels"`
	Programs int    `json:"programs"`
	File     string `json:"file,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// GrabReport is emitted by scripts/grab-epg.mjs.
type GrabReport struct {
	Sites []SiteReport `json:"sites"`
}

// Status is embedded into dist/data/status.json for the dashboard Diagnostics view.
type Status struct {
	UpdatedAt       time.Time    `json:"updated_at"`
	URL             string       `json:"url,omitempty"`
	TotalChannels   int          `json:"total_channels"`
	MatchedChannels int          `json:"matched_channels"`
	ProgrammeCount  int          `json:"programme_count"`
	CoveragePct     int          `json:"coverage_pct"`
	Warning         string       `json:"warning,omitempty"`
	Sites           []SiteReport `json:"sites"`
}

// CollectActiveChannels builds a deduplicated list of channels with non-empty tvg-id across playlists.
func CollectActiveChannels(playlists ...[]m3u.Channel) []ActiveChannel {
	seen := make(map[string]struct{})
	var out []ActiveChannel
	for _, list := range playlists {
		for _, ch := range list {
			tvgID := strings.TrimSpace(ch.TVGID)
			if tvgID == "" {
				continue
			}
			if _, ok := seen[tvgID]; ok {
				continue
			}
			seen[tvgID] = struct{}{}
			baseID, feed := splitTVGID(tvgID)
			logo := ""
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ch.Logo)), "https://") {
				logo = strings.TrimSpace(ch.Logo)
			}
			out = append(out, ActiveChannel{
				TVGID:  tvgID,
				BaseID: baseID,
				Feed:   feed,
				Name:   security.SanitizeText(ch.Name),
				Logo:   security.SanitizeAttr(logo),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].TVGID) < strings.ToLower(out[j].TVGID)
	})
	return out
}

// FetchGuides downloads and parses iptv-org/api/guides.json with safe client limits.
func FetchGuides(ctx context.Context, rawURL string, timeoutSec int) ([]GuideEntry, error) {
	u, err := security.ValidateExternalURL(rawURL)
	if err != nil {
		return nil, err
	}
	if timeoutSec <= 0 {
		timeoutSec = 25
	}
	client := security.NewSafeHTTPClient(time.Duration(timeoutSec)*time.Second, 5)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "StreamSync/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, security.RedactURL(rawURL))
	}
	// guides.json is ~25 MB uncompressed; cap at 80 MB.
	data, err := io.ReadAll(io.LimitReader(resp.Body, 80*1024*1024))
	if err != nil {
		return nil, err
	}
	var entries []GuideEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("parse guides.json: %w", err)
	}
	return entries, nil
}

// BuildPlan matches active channels against guides.json, orders failover sites, and selects up to MaxSites.
func BuildPlan(now time.Time, active []ActiveChannel, guides []GuideEntry, cfg config.EPGConfig) Plan {
	byChannel := make(map[string][]GuideEntry)
	for _, g := range guides {
		if g.Channel == "" || g.Site == "" || g.SiteID == "" {
			continue
		}
		g.Site = strings.ToLower(strings.TrimSpace(g.Site))
		byChannel[g.Channel] = append(byChannel[g.Channel], g)
	}

	prefRank := make(map[string]int, len(cfg.PreferredSites))
	for i, s := range cfg.PreferredSites {
		prefRank[strings.ToLower(s)] = i
	}

	siteHits := make(map[string]int)
	var planned []PlannedChannel

	for _, ch := range active {
		matches := byChannel[ch.BaseID]
		if len(matches) == 0 {
			continue
		}
		// Deduplicate per site while preferring exact feed matches.
		bestBySite := make(map[string]GuideEntry)
		for _, m := range matches {
			prev, exists := bestBySite[m.Site]
			exactNew := ch.Feed != "" && strings.EqualFold(m.Feed, ch.Feed)
			exactPrev := ch.Feed != "" && strings.EqualFold(prev.Feed, ch.Feed)
			if !exists || (exactNew && !exactPrev) {
				bestBySite[m.Site] = m
			}
		}

		var cands []GuideCandidate
		for site, g := range bestBySite {
			siteHits[site]++
			cands = append(cands, GuideCandidate{
				Site:     site,
				SiteID:   g.SiteID,
				Lang:     g.Lang,
				SiteName: security.SanitizeText(g.SiteName),
			})
		}

		sort.Slice(cands, func(i, j int) bool {
			ri, oki := prefRank[cands[i].Site]
			rj, okj := prefRank[cands[j].Site]
			if oki != okj {
				return oki
			}
			if oki && okj && ri != rj {
				return ri < rj
			}
			hi := siteHits[cands[i].Site]
			hj := siteHits[cands[j].Site]
			if hi != hj {
				return hi > hj
			}
			return cands[i].Site < cands[j].Site
		})

		planned = append(planned, PlannedChannel{
			TVGID:      ch.TVGID,
			Name:       ch.Name,
			Candidates: cands,
		})
	}

	// Build site order: honor preferred_sites order first (for reliability/days),
	// then fill remaining uncovered channels greedily by coverage up to MaxSites.
	uncovered := make(map[int]struct{}, len(planned))
	for i := range planned {
		uncovered[i] = struct{}{}
	}
	var siteOrder []string
	usedSites := make(map[string]struct{})
	markCovered := func(site string) {
		usedSites[site] = struct{}{}
		siteOrder = append(siteOrder, site)
		for idx := range uncovered {
			for _, c := range planned[idx].Candidates {
				if c.Site == site {
					delete(uncovered, idx)
					break
				}
			}
		}
	}

	for _, site := range cfg.PreferredSites {
		if len(siteOrder) >= cfg.MaxSites || len(uncovered) == 0 {
			break
		}
		if siteHits[site] == 0 {
			continue
		}
		coversAny := false
		for idx := range uncovered {
			for _, c := range planned[idx].Candidates {
				if c.Site == site {
					coversAny = true
					break
				}
			}
			if coversAny {
				break
			}
		}
		if coversAny {
			markCovered(site)
		}
	}

	for len(uncovered) > 0 && len(siteOrder) < cfg.MaxSites {
		cov := make(map[string]int)
		for idx := range uncovered {
			for _, c := range planned[idx].Candidates {
				if _, used := usedSites[c.Site]; !used {
					cov[c.Site]++
				}
			}
		}
		if len(cov) == 0 {
			break
		}
		bestSite := ""
		bestScore := -1
		for site, cnt := range cov {
			better := false
			if bestSite == "" || cnt > bestScore || (cnt == bestScore && site < bestSite) {
				better = true
			}
			if better {
				bestSite = site
				bestScore = cnt
			}
		}
		if bestSite == "" {
			break
		}
		markCovered(bestSite)
	}

	// Also append remaining backup sites up to MaxSites (ordered by total hits)
	// so geo-blocked primary sites seamlessly fail over to alternate sites.
	if len(siteOrder) < cfg.MaxSites {
		var backups []string
		for site := range siteHits {
			if _, used := usedSites[site]; !used {
				backups = append(backups, site)
			}
		}
		sort.Slice(backups, func(i, j int) bool {
			hi, hj := siteHits[backups[i]], siteHits[backups[j]]
			if hi != hj {
				return hi > hj
			}
			ri, oki := prefRank[backups[i]]
			rj, okj := prefRank[backups[j]]
			if oki != okj {
				return oki
			}
			if oki && okj && ri != rj {
				return ri < rj
			}
			return backups[i] < backups[j]
		})
		for _, s := range backups {
			if len(siteOrder) >= cfg.MaxSites {
				break
			}
			siteOrder = append(siteOrder, s)
		}
	}

	// Filter each channel's candidates down to siteOrder sorted in grab order so failover is deterministic.
	orderRank := make(map[string]int, len(siteOrder))
	for i, s := range siteOrder {
		orderRank[s] = i
	}
	for i := range planned {
		var kept []GuideCandidate
		for _, c := range planned[i].Candidates {
			if _, ok := orderRank[c.Site]; ok {
				kept = append(kept, c)
			}
		}
		sort.Slice(kept, func(a, b int) bool {
			return orderRank[kept[a].Site] < orderRank[kept[b].Site]
		})
		planned[i].Candidates = kept
	}

	return Plan{
		GeneratedAt:     now.UTC(),
		Days:            cfg.Days,
		SiteTimeoutSec:  cfg.SiteTimeoutSec,
		ProbeTimeoutSec: cfg.ProbeTimeoutSec,
		TotalActive:     len(active),
		MatchedCount:    len(planned),
		SiteOrder:       siteOrder,
		ActiveChannels:  active,
		PlannedChannels: planned,
	}
}

type xmlChannel struct {
	ID      string `xml:"id,attr"`
	Display string `xml:"display-name"`
	Icon    *struct {
		Src string `xml:"src,attr"`
	} `xml:"icon,omitempty"`
}

type xmlText struct {
	Lang  string `xml:"lang,attr,omitempty"`
	Value string `xml:",chardata"`
}

type xmlProgramme struct {
	Start   string    `xml:"start,attr"`
	Stop    string    `xml:"stop,attr"`
	Channel string    `xml:"channel,attr"`
	Title   []xmlText `xml:"title"`
	Sub     []xmlText `xml:"sub-title,omitempty"`
	Desc    []xmlText `xml:"desc,omitempty"`
	Cat     []xmlText `xml:"category,omitempty"`
}

// MergeXMLTV merges grabbed site XMLs and optional fallback XMLTV mirrors into a single compact gzip file.
func MergeXMLTV(
	ctx context.Context,
	active []ActiveChannel,
	grabReport GrabReport,
	fallbackURLs []string,
	maxFallbackBytes int64,
	outGZPath string,
	cacheGZPath string,
	publicURL string,
) (Status, error) {
	now := time.Now().UTC()
	st := Status{
		UpdatedAt:     now,
		URL:           publicURL,
		TotalChannels: len(active),
		Sites:         append([]SiteReport(nil), grabReport.Sites...),
	}

	if len(active) == 0 {
		st.Warning = "no active channels with tvg-id"
		return st, nil
	}

	wantedExact := make(map[string]string, len(active))
	wantedBase := make(map[string][]string, len(active))
	metaByID := make(map[string]ActiveChannel, len(active))
	for _, ch := range active {
		wantedExact[ch.TVGID] = ch.TVGID
		wantedBase[ch.BaseID] = append(wantedBase[ch.BaseID], ch.TVGID)
		metaByID[ch.TVGID] = ch
	}

	coveredChannels := make(map[string]bool)
	seenProgs := make(map[string]struct{})
	var programmes []xmlProgramme

	// Layer 1 & 2: Read grabbed XML files from iptv-org/epg in order.
	for i := range st.Sites {
		filePath := strings.TrimSpace(st.Sites[i].File)
		if filePath == "" || st.Sites[i].Status != "ok" {
			continue
		}
		f, err := os.Open(filepath.Clean(filePath))
		if err != nil {
			st.Sites[i].Status = "error"
			st.Sites[i].Detail = "could not read grabbed xml"
			continue
		}
		added, chCount := ingestXMLTVStream(f, wantedExact, wantedBase, coveredChannels, seenProgs, &programmes, false)
		_ = f.Close()
		st.Sites[i].Programs = added
		if chCount > 0 {
			st.Sites[i].Channels = chCount
		}
	}

	// Layer 3: Stream pre-hosted fallback XMLTV URLs only for still-uncovered channels.
	if len(coveredChannels) < len(active) && len(fallbackURLs) > 0 {
		client := security.NewSafeHTTPClient(30*time.Second, 5)
		for _, rawURL := range fallbackURLs {
			if len(coveredChannels) >= len(active) {
				break
			}
			rep := SiteReport{Site: redactHostLabel(rawURL)}
			added, chCount, err := ingestFallbackURL(ctx, client, rawURL, maxFallbackBytes, wantedExact, wantedBase, coveredChannels, seenProgs, &programmes)
			if err != nil {
				rep.Status = "error"
				rep.Detail = security.SanitizeText(err.Error())
			} else if added > 0 {
				rep.Status = "fallback"
				rep.Channels = chCount
				rep.Programs = added
			} else {
				rep.Status = "skipped"
				rep.Detail = "no matching uncovered channels"
			}
			st.Sites = append(st.Sites, rep)
		}
	}

	// Keep-last-good cache if this run produced 0 programmes.
	if len(programmes) == 0 {
		if cacheGZPath != "" {
			if cachedBytes, err := os.ReadFile(filepath.Clean(cacheGZPath)); err == nil && len(cachedBytes) > 0 {
				if err := writeBytesAtomic(outGZPath, cachedBytes); err == nil {
					st.Warning = "0 new programmes grabbed; keeping previous cached epg.xml.gz"
					return st, nil
				}
			}
		}
		st.Warning = "no EPG programmes available from any configured source"
		return st, nil
	}

	sort.Slice(programmes, func(i, j int) bool {
		if programmes[i].Channel != programmes[j].Channel {
			return programmes[i].Channel < programmes[j].Channel
		}
		return programmes[i].Start < programmes[j].Start
	})

	gzBytes, err := encodeXMLTVGzip(metaByID, coveredChannels, programmes)
	if err != nil {
		return st, err
	}
	if err := writeBytesAtomic(outGZPath, gzBytes); err != nil {
		return st, err
	}
	if cacheGZPath != "" {
		_ = writeBytesAtomic(cacheGZPath, gzBytes)
	}

	st.MatchedChannels = len(coveredChannels)
	st.ProgrammeCount = len(programmes)
	if st.TotalChannels > 0 {
		st.CoveragePct = int(float64(st.MatchedChannels) * 100 / float64(st.TotalChannels))
	}
	return st, nil
}

func ingestFallbackURL(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	maxBytes int64,
	wantedExact map[string]string,
	wantedBase map[string][]string,
	covered map[string]bool,
	seenProgs map[string]struct{},
	out *[]xmlProgramme,
) (int, int, error) {
	u, err := security.ValidateExternalURL(rawURL)
	if err != nil {
		return 0, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("User-Agent", "StreamSync/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnavailableForLegalReasons {
		return 0, 0, fmt.Errorf("geo_blocked (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var reader io.Reader = io.LimitReader(resp.Body, maxBytes)
	if strings.HasSuffix(strings.ToLower(u.Path), ".gz") || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid gzip: %w", err)
		}
		defer gz.Close()
		reader = io.LimitReader(gz, maxBytes*4)
	}

	added, chCnt := ingestXMLTVStream(reader, wantedExact, wantedBase, covered, seenProgs, out, true)
	return added, chCnt, nil
}

func ingestXMLTVStream(
	r io.Reader,
	wantedExact map[string]string,
	wantedBase map[string][]string,
	covered map[string]bool,
	seenProgs map[string]struct{},
	out *[]xmlProgramme,
	onlyUncovered bool,
) (int, int) {
	dec := xml.NewDecoder(r)
	added := 0
	matchedCh := make(map[string]struct{})
	// Track channels that were already covered BEFORE this source started (for fallback mode).
	alreadyCovered := make(map[string]bool, len(covered))
	if onlyUncovered {
		for k, v := range covered {
			if v {
				alreadyCovered[k] = true
			}
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "programme" {
			continue
		}
		var prog xmlProgramme
		if err := dec.DecodeElement(&prog, &se); err != nil {
			continue
		}
		targets := matchTargets(prog.Channel, wantedExact, wantedBase)
		if len(targets) == 0 {
			continue
		}
		for _, targetID := range targets {
			if onlyUncovered && alreadyCovered[targetID] {
				continue
			}
			key := targetID + "|" + prog.Start
			if _, dup := seenProgs[key]; dup {
				continue
			}
			seenProgs[key] = struct{}{}
			copyProg := prog
			copyProg.Channel = targetID
			*out = append(*out, copyProg)
			covered[targetID] = true
			matchedCh[targetID] = struct{}{}
			added++
		}
	}
	return added, len(matchedCh)
}

func matchTargets(rawID string, wantedExact map[string]string, wantedBase map[string][]string) []string {
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return nil
	}
	if exact, ok := wantedExact[rawID]; ok {
		return []string{exact}
	}
	base, _ := splitTVGID(rawID)
	if list, ok := wantedBase[base]; ok {
		return list
	}
	return nil
}

func encodeXMLTVGzip(meta map[string]ActiveChannel, covered map[string]bool, programmes []xmlProgramme) ([]byte, error) {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write([]byte(xml.Header)); err != nil {
		return nil, err
	}

	enc := xml.NewEncoder(gz)
	tvStart := xml.StartElement{
		Name: xml.Name{Local: "tv"},
		Attr: []xml.Attr{
			{Name: xml.Name{Local: "generator-info-name"}, Value: "StreamSync"},
		},
	}
	if err := enc.EncodeToken(tvStart); err != nil {
		return nil, err
	}

	var chIDs []string
	for id, ok := range covered {
		if ok {
			chIDs = append(chIDs, id)
		}
	}
	sort.Strings(chIDs)
	for _, id := range chIDs {
		m := meta[id]
		ch := xmlChannel{ID: id, Display: m.Name}
		if m.Logo != "" {
			ch.Icon = &struct {
				Src string `xml:"src,attr"`
			}{Src: m.Logo}
		}
		if err := enc.EncodeElement(ch, xml.StartElement{Name: xml.Name{Local: "channel"}}); err != nil {
			return nil, err
		}
	}

	for _, p := range programmes {
		if err := enc.EncodeElement(p, xml.StartElement{Name: xml.Name{Local: "programme"}}); err != nil {
			return nil, err
		}
	}
	if err := enc.EncodeToken(tvStart.End()); err != nil {
		return nil, err
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func splitTVGID(raw string) (base, feed string) {
	base, feed, _ = strings.Cut(strings.TrimSpace(raw), "@")
	return strings.TrimSpace(base), strings.TrimSpace(feed)
}

func redactHostLabel(raw string) string {
	u, err := security.ValidateExternalURL(raw)
	if err != nil {
		return "fallback"
	}
	return u.Host + u.Path
}

func writeBytesAtomic(path string, data []byte) error {
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0o755); err != nil {
		return err
	}
	tmp := clean + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, clean)
}
