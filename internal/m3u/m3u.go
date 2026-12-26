package m3u

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/security"
)

// Channel represents a single parsed and normalized IPTV entry.
type Channel struct {
	Name          string   `json:"name"`
	URL           string   `json:"url"`
	CanonicalURL  string   `json:"-"`
	TVGID         string   `json:"tvg_id,omitempty"`
	Logo          string   `json:"logo,omitempty"`
	Group         string   `json:"group"`
	Category      string   `json:"category"`
	SourceID      string   `json:"source_id"`
	Language      string   `json:"language"`
	Priority      int      `json:"-"`
	UserAgent     string   `json:"-"`
	Referrer      string   `json:"-"`
	ExtraVLC      []string `json:"-"`
	ExtraAttrs    string   `json:"-"`
	Resolution    string   `json:"resolution,omitempty"`
	Codec         string   `json:"codec,omitempty"`
	Status        string   `json:"status,omitempty"` // "live" | "grace"
	FailCount     int      `json:"fail_count,omitempty"`
	FailureReason string   `json:"failure_reason,omitempty"`
	FailureDetail string   `json:"failure_detail,omitempty"`
}

// Playlist represents a parsed M3U document.
type Playlist struct {
	EPGURLs  []string
	Channels []Channel
}

// Parse reads an M3U playlist from r, preserving EPG headers, #EXTINF attributes, and #EXTVLCOPT headers.
func Parse(r io.Reader) (Playlist, error) {
	var pl Playlist
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	var pendingExtInf string
	var pendingVLC []string

	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\xef\xbb\xbf"))
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "#EXTM3U") {
			attrs := parseAttrMap(strings.TrimPrefix(line, "#EXTM3U"))
			if epg := attrs["x-tvg-url"]; epg != "" {
				for _, u := range strings.Split(epg, ",") {
					u = strings.TrimSpace(u)
					if _, err := security.ValidateExternalURL(u); err == nil {
						pl.EPGURLs = appendUnique(pl.EPGURLs, u)
					}
				}
			}
			if epg := attrs["url-tvg"]; epg != "" {
				for _, u := range strings.Split(epg, ",") {
					u = strings.TrimSpace(u)
					if _, err := security.ValidateExternalURL(u); err == nil {
						pl.EPGURLs = appendUnique(pl.EPGURLs, u)
					}
				}
			}
			continue
		}

		if strings.HasPrefix(line, "#EXTINF:") {
			pendingExtInf = line
			pendingVLC = nil
			continue
		}

		if strings.HasPrefix(line, "#EXTVLCOPT:") {
			if pendingExtInf != "" {
				pendingVLC = append(pendingVLC, line)
			}
			continue
		}

		if strings.HasPrefix(line, "#") {
			continue
		}

		if pendingExtInf == "" {
			continue
		}

		ch, ok := buildChannel(pendingExtInf, pendingVLC, line)
		pendingExtInf = ""
		pendingVLC = nil
		if ok {
			pl.Channels = append(pl.Channels, ch)
		}
	}

	if err := scanner.Err(); err != nil {
		return pl, fmt.Errorf("scan m3u: %w", err)
	}
	return pl, nil
}

func buildChannel(extinf string, vlcLines []string, rawURL string) (Channel, bool) {
	streamURL, pipeUA, pipeRef := splitPipeHeaders(rawURL)
	if _, err := security.ValidateExternalURL(streamURL); err != nil {
		return Channel{}, false
	}

	attrs, displayName := parseExtInf(extinf)
	if displayName == "" {
		displayName = streamURL
	}

	ch := Channel{
		Name:         security.SanitizeText(displayName),
		URL:          security.SanitizeText(streamURL),
		CanonicalURL: CanonicalizeURL(streamURL),
		TVGID:        security.SanitizeAttr(attrs["tvg-id"]),
		Category:     security.SanitizeAttr(attrs["group-title"]),
		UserAgent:    security.SanitizeText(attrs["http-user-agent"]),
		Referrer:     security.SanitizeText(attrs["http-referrer"]),
	}

	if logo := strings.TrimSpace(attrs["tvg-logo"]); logo != "" {
		if _, err := security.ValidateExternalURL(logo); err == nil {
			ch.Logo = security.SanitizeAttr(logo)
		}
	}

	if ch.Referrer == "" && attrs["http-referer"] != "" {
		ch.Referrer = security.SanitizeText(attrs["http-referer"])
	}
	if pipeUA != "" && ch.UserAgent == "" {
		ch.UserAgent = security.SanitizeText(pipeUA)
	}
	if pipeRef != "" && ch.Referrer == "" {
		ch.Referrer = security.SanitizeText(pipeRef)
	}

	for _, opt := range vlcLines {
		val := strings.TrimSpace(strings.TrimPrefix(opt, "#EXTVLCOPT:"))
		lower := strings.ToLower(val)
		switch {
		case strings.HasPrefix(lower, "http-user-agent="):
			if ch.UserAgent == "" {
				ch.UserAgent = security.SanitizeText(val[len("http-user-agent="):])
			}
		case strings.HasPrefix(lower, "http-referrer="):
			if ch.Referrer == "" {
				ch.Referrer = security.SanitizeText(val[len("http-referrer="):])
			}
		case strings.HasPrefix(lower, "http-referer="):
			if ch.Referrer == "" {
				ch.Referrer = security.SanitizeText(val[len("http-referer="):])
			}
		default:
			if clean := security.SanitizeText(opt); clean != "" {
				ch.ExtraVLC = append(ch.ExtraVLC, clean)
			}
		}
	}

	return ch, true
}

// NormalizeAndMerge filters excluded tags/blocklisted URLs, normalizes categories into
// "<Language> - <Category>", deduplicates by canonical URL, and sorts deterministically.
func NormalizeAndMerge(sourceLists []SourceBatch, blocklist []string) ([]Channel, []string) {
	blocked := make(map[string]struct{}, len(blocklist))
	for _, b := range blocklist {
		if c := CanonicalizeURL(b); c != "" {
			blocked[c] = struct{}{}
		}
	}

	// Ensure sources process in ascending priority order so higher-priority language wins duplicates.
	batches := append([]SourceBatch(nil), sourceLists...)
	sort.SliceStable(batches, func(i, j int) bool {
		if batches[i].Source.Priority != batches[j].Source.Priority {
			return batches[i].Source.Priority < batches[j].Source.Priority
		}
		return batches[i].Source.ID < batches[j].Source.ID
	})

	seenURLs := make(map[string]struct{})
	var epgURLs []string
	var merged []Channel

	for _, batch := range batches {
		for _, epg := range batch.Playlist.EPGURLs {
			epgURLs = appendUnique(epgURLs, epg)
		}

		for _, ch := range batch.Playlist.Channels {
			if _, isBlocked := blocked[ch.CanonicalURL]; isBlocked {
				continue
			}
			if hasExcludedTag(ch.Name, batch.Source.ExcludeTags) {
				continue
			}
			if _, dup := seenURLs[ch.CanonicalURL]; dup {
				continue
			}
			seenURLs[ch.CanonicalURL] = struct{}{}

			cat := normalizeCategory(ch.Category, batch.Source)
			ch.Category = cat
			ch.Language = batch.Source.Label
			ch.SourceID = batch.Source.ID
			ch.Priority = batch.Source.Priority
			ch.Group = fmt.Sprintf("%s - %s", batch.Source.Label, cat)
			merged = append(merged, ch)
		}
	}

	SortChannels(merged)
	return merged, epgURLs
}

// SortChannels sorts by source priority ASC, category ASC, then channel name ASC.
func SortChannels(channels []Channel) {
	sort.SliceStable(channels, func(i, j int) bool {
		if channels[i].Priority != channels[j].Priority {
			return channels[i].Priority < channels[j].Priority
		}
		ci := strings.ToLower(channels[i].Category)
		cj := strings.ToLower(channels[j].Category)
		if ci != cj {
			return ci < cj
		}
		return strings.ToLower(channels[i].Name) < strings.ToLower(channels[j].Name)
	})
}

// SourceBatch ties a parsed playlist to its originating SourceConfig.
type SourceBatch struct {
	Source   config.SourceConfig
	Playlist Playlist
}

// FormatM3U renders a valid, sanitized M3U playlist string.
func FormatM3U(channels []Channel, epgURLs []string, headerFormat string) string {
	var b strings.Builder
	b.Grow(len(channels) * 220)

	if len(epgURLs) > 0 {
		cleanEPG := make([]string, 0, len(epgURLs))
		for _, u := range epgURLs {
			if _, err := security.ValidateExternalURL(u); err == nil {
				cleanEPG = appendUnique(cleanEPG, security.SanitizeAttr(u))
			}
		}
		if len(cleanEPG) > 0 {
			joined := strings.Join(cleanEPG, ",")
			b.WriteString(fmt.Sprintf(`#EXTM3U x-tvg-url="%s" url-tvg="%s"`, joined, joined))
			b.WriteByte('\n')
		} else {
			b.WriteString("#EXTM3U\n")
		}
	} else {
		b.WriteString("#EXTM3U\n")
	}

	for _, ch := range channels {
		b.WriteString("#EXTINF:-1")
		if ch.TVGID != "" {
			b.WriteString(fmt.Sprintf(` tvg-id="%s"`, security.SanitizeAttr(ch.TVGID)))
		}
		if ch.Logo != "" {
			b.WriteString(fmt.Sprintf(` tvg-logo="%s"`, security.SanitizeAttr(ch.Logo)))
		}
		if headerFormat != "pipe" {
			if ch.Referrer != "" {
				b.WriteString(fmt.Sprintf(` http-referrer="%s"`, security.SanitizeAttr(ch.Referrer)))
			}
			if ch.UserAgent != "" {
				b.WriteString(fmt.Sprintf(` http-user-agent="%s"`, security.SanitizeAttr(ch.UserAgent)))
			}
		}
		b.WriteString(fmt.Sprintf(` group-title="%s"`, security.SanitizeAttr(ch.Group)))
		b.WriteByte(',')
		b.WriteString(security.SanitizeText(ch.Name))
		b.WriteByte('\n')

		if headerFormat == "pipe" {
			b.WriteString(formatPipeURL(ch))
			b.WriteByte('\n')
			continue
		}

		if ch.UserAgent != "" {
			b.WriteString("#EXTVLCOPT:http-user-agent=")
			b.WriteString(security.SanitizeText(ch.UserAgent))
			b.WriteByte('\n')
		}
		if ch.Referrer != "" {
			b.WriteString("#EXTVLCOPT:http-referrer=")
			b.WriteString(security.SanitizeText(ch.Referrer))
			b.WriteByte('\n')
		}
		for _, opt := range ch.ExtraVLC {
			b.WriteString(security.SanitizeText(opt))
			b.WriteByte('\n')
		}
		b.WriteString(security.SanitizeText(ch.URL))
		b.WriteByte('\n')
	}
	return b.String()
}

func formatPipeURL(ch Channel) string {
	var params []string
	if ch.UserAgent != "" {
		params = append(params, "user-agent="+url.QueryEscape(ch.UserAgent))
	}
	if ch.Referrer != "" {
		params = append(params, "referer="+url.QueryEscape(ch.Referrer))
	}
	if len(params) == 0 {
		return security.SanitizeText(ch.URL)
	}
	return security.SanitizeText(ch.URL) + "|" + strings.Join(params, "&")
}

func parseExtInf(line string) (map[string]string, string) {
	body := strings.TrimPrefix(line, "#EXTINF:")
	commaIdx := findUnquotedComma(body)
	if commaIdx == -1 {
		return parseAttrMap(body), ""
	}
	attrPart := body[:commaIdx]
	name := strings.TrimSpace(body[commaIdx+1:])
	return parseAttrMap(attrPart), name
}

func findUnquotedComma(s string) int {
	inQuotes := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuotes = !inQuotes
		case ',':
			if !inQuotes {
				return i
			}
		}
	}
	return -1
}

func parseAttrMap(s string) map[string]string {
	attrs := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq == -1 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[i : i+eq]))
		if space := strings.LastIndexAny(key, " \t"); space != -1 {
			key = key[space+1:]
		}
		i += eq + 1
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		var val string
		if s[i] == '"' {
			i++
			end := strings.IndexByte(s[i:], '"')
			if end == -1 {
				val = s[i:]
				i = n
			} else {
				val = s[i : i+end]
				i += end + 1
			}
		} else {
			end := strings.IndexAny(s[i:], " \t")
			if end == -1 {
				val = s[i:]
				i = n
			} else {
				val = s[i : i+end]
				i += end
			}
		}
		if key != "" {
			attrs[key] = val
		}
	}
	return attrs
}

func splitPipeHeaders(raw string) (streamURL, ua, ref string) {
	trimmed := strings.TrimSpace(raw)
	idx := strings.IndexByte(trimmed, '|')
	if idx == -1 {
		return trimmed, "", ""
	}
	streamURL = strings.TrimSpace(trimmed[:idx])
	rawOpts := trimmed[idx+1:]
	for _, part := range strings.Split(rawOpts, "&") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v, err := url.QueryUnescape(strings.TrimSpace(kv[1]))
		if err != nil {
			v = strings.TrimSpace(kv[1])
		}
		switch k {
		case "user-agent":
			ua = v
		case "referer", "referrer":
			ref = v
		}
	}
	return streamURL, ua, ref
}

func normalizeCategory(raw string, src config.SourceConfig) string {
	if src.CategoryOverride != "" {
		return security.SanitizeAttr(src.CategoryOverride)
	}
	primary := strings.TrimSpace(strings.Split(raw, ";")[0])
	if primary != "" {
		if mapped, ok := src.CategoryMap[primary]; ok && mapped != "" {
			return security.SanitizeAttr(mapped)
		}
		if mapped, ok := src.CategoryMap[strings.ToLower(primary)]; ok && mapped != "" {
			return security.SanitizeAttr(mapped)
		}
		return security.SanitizeAttr(primary)
	}
	if def := src.CategoryMap["default"]; def != "" {
		return security.SanitizeAttr(def)
	}
	return "General"
}

func hasExcludedTag(name string, excludeTags []string) bool {
	if len(excludeTags) == 0 {
		return false
	}
	lowerName := strings.ToLower(name)
	for _, tag := range excludeTags {
		t := strings.ToLower(strings.TrimSpace(tag))
		if t != "" && strings.Contains(lowerName, t) {
			return true
		}
	}
	return false
}

// CanonicalizeURL normalizes scheme, host, and strips fragments for deduplication and state keys.
func CanonicalizeURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return u.String()
}

func appendUnique(slice []string, item string) []string {
	for _, existing := range slice {
		if existing == item {
			return slice
		}
	}
	return append(slice, item)
}
