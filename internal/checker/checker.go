package checker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
	"github.com/streamsync/iptv/internal/security"
)

const defaultPlayerUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Result captures the validation outcome for a single channel.
type Result struct {
	Channel       m3u.Channel
	Alive         bool
	ProbeURL      string
	Resolution    string
	Codec         string
	FailureReason string
	FailureDetail string
}

type ffprobeCaps struct {
	AllowedExtensions        bool
	AllowedSegmentExtensions bool
	ExtensionPicky           bool
}

func detectFFprobeCaps() ffprobeCaps {
	out, err := exec.Command("ffprobe", "-v", "quiet", "-h", "demuxer=hls").Output()
	if err != nil {
		return ffprobeCaps{}
	}
	text := string(out)
	return ffprobeCaps{
		AllowedExtensions:        strings.Contains(text, "-allowed_extensions"),
		AllowedSegmentExtensions: strings.Contains(text, "-allowed_segment_extensions"),
		ExtensionPicky:           strings.Contains(text, "-extension_picky"),
	}
}

// ValidateAll runs Stage 1 (concurrent HTTP + HLS resolution) followed by Stage 2 (bounded ffprobe).
func ValidateAll(ctx context.Context, channels []m3u.Channel, settings config.Settings) []Result {
	results := make([]Result, len(channels))
	client := security.NewSafeHTTPClient(time.Duration(settings.Stage1TimeoutSec)*time.Second, 5)

	// Stage 1: bounded async HTTP + HLS manifest/segment check.
	sem1 := make(chan struct{}, settings.Stage1Concurrency)
	var wg1 sync.WaitGroup
	for i, ch := range channels {
		wg1.Add(1)
		go func(idx int, c m3u.Channel) {
			defer wg1.Done()
			select {
			case sem1 <- struct{}{}:
				defer func() { <-sem1 }()
			case <-ctx.Done():
				results[idx] = Result{Channel: c, FailureReason: "timeout", FailureDetail: "job deadline exceeded"}
				return
			}
			results[idx] = stage1Check(ctx, client, c, settings)
		}(i, ch)
	}
	wg1.Wait()

	if !settings.EnableFFprobe {
		return results
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return results
	}
	caps := detectFFprobeCaps()

	// Stage 2: bounded ffprobe verification on Stage-1 survivors.
	sem2 := make(chan struct{}, settings.Stage2Concurrency)
	var wg2 sync.WaitGroup
	for i := range results {
		if !results[i].Alive {
			continue
		}
		wg2.Add(1)
		go func(idx int) {
			defer wg2.Done()
			select {
			case sem2 <- struct{}{}:
				defer func() { <-sem2 }()
			case <-ctx.Done():
				results[idx].Alive = false
				results[idx].FailureReason = "timeout"
				results[idx].FailureDetail = "job deadline exceeded before ffprobe"
				return
			}
			stage2FFprobe(ctx, &results[idx], settings, caps)
		}(i)
	}
	wg2.Wait()

	return results
}

func stage1Check(ctx context.Context, client *http.Client, ch m3u.Channel, settings config.Settings) Result {
	res := Result{Channel: ch}
	timeout := time.Duration(settings.Stage1TimeoutSec) * time.Second
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, finalURL, contentType, statusCode, err := fetchSample(cctx, client, ch.URL, ch.UserAgent, ch.Referrer, settings.Stage1MaxBodyBytes, true)
	if err != nil {
		res.FailureReason, res.FailureDetail = classifyNetError(err)
		return res
	}
	if statusCode < 200 || statusCode >= 300 {
		res.FailureReason, res.FailureDetail = classifyHTTPStatus(statusCode)
		return res
	}
	if looksLikeHTML(contentType, body) {
		res.FailureReason = "html_response"
		res.FailureDetail = "server returned HTML page instead of media stream"
		return res
	}

	if isHLSPlaylist(finalURL.String(), contentType, body) {
		mediaURL, err := verifyHLS(cctx, client, finalURL, body, ch.UserAgent, ch.Referrer, settings.Stage1MaxBodyBytes, 0)
		if err != nil {
			reason, detail := classifyNetError(err)
			if reason == "network_error" {
				reason = "invalid_hls"
				detail = err.Error()
			}
			res.FailureReason = reason
			res.FailureDetail = detail
			return res
		}
		res.Alive = true
		res.ProbeURL = mediaURL
		return res
	}

	if len(body) == 0 {
		res.FailureReason = "empty_response"
		res.FailureDetail = "stream returned 0 bytes"
		return res
	}

	res.Alive = true
	return res
}

func verifyHLS(ctx context.Context, client *http.Client, baseURL *url.URL, manifest []byte, ua, ref string, maxBytes int64, depth int) (string, error) {
	if depth > 2 {
		return "", fmt.Errorf("HLS playlist recursion limit exceeded")
	}

	variants, segments := ParseHLSManifest(baseURL, manifest)
	if len(variants) > 0 {
		// Try up to 2 variants in case the first bitrate tier is stale.
		limit := len(variants)
		if limit > 2 {
			limit = 2
		}
		var lastErr error
		for i := 0; i < limit; i++ {
			vBody, vFinalURL, vCT, vStatus, err := fetchSample(ctx, client, variants[i], ua, ref, maxBytes, false)
			if err != nil {
				lastErr = err
				continue
			}
			if vStatus < 200 || vStatus >= 300 {
				_, detail := classifyHTTPStatus(vStatus)
				lastErr = fmt.Errorf("variant %s", detail)
				continue
			}
			if looksLikeHTML(vCT, vBody) {
				lastErr = fmt.Errorf("variant returned HTML")
				continue
			}
			if resolvedMedia, err := verifyHLS(ctx, client, vFinalURL, vBody, ua, ref, maxBytes, depth+1); err == nil {
				return resolvedMedia, nil
			} else {
				lastErr = err
			}
		}
		if lastErr != nil {
			return "", lastErr
		}
		return "", fmt.Errorf("no reachable HLS variant")
	}

	if len(segments) == 0 {
		return "", fmt.Errorf("HLS media playlist contains no segments")
	}

	// Probe the latest segment (or first segment) with a small byte-range GET.
	segURL := segments[0]
	if len(segments) > 1 {
		segURL = segments[len(segments)-1]
	}
	segBody, _, segCT, segStatus, err := fetchSample(ctx, client, segURL, ua, ref, 16384, true)
	if err != nil {
		return "", fmt.Errorf("segment probe failed: %w", err)
	}
	if segStatus < 200 || segStatus >= 300 {
		return "", fmt.Errorf("segment HTTP %d", segStatus)
	}
	if looksLikeHTML(segCT, segBody) {
		return "", fmt.Errorf("segment returned HTML error page")
	}
	if len(segBody) == 0 {
		return "", fmt.Errorf("segment returned 0 bytes")
	}
	return baseURL.String(), nil
}

// ParseHLSManifest extracts resolved variant URLs (from master playlists) and media segment URLs.
func ParseHLSManifest(baseURL *url.URL, manifest []byte) (variants []string, segments []string) {
	scanner := bufio.NewScanner(bytes.NewReader(manifest))
	expectVariant := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			expectVariant = true
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			if uri := extractQuotedAttr(line, "URI"); uri != "" {
				if resolved, ok := resolveSafeRef(baseURL, uri); ok {
					segments = append(segments, resolved)
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}

		resolved, ok := resolveSafeRef(baseURL, line)
		if !ok {
			expectVariant = false
			continue
		}
		if expectVariant {
			variants = append(variants, resolved)
			expectVariant = false
		} else {
			segments = append(segments, resolved)
		}
	}
	return variants, segments
}

func resolveSafeRef(baseURL *url.URL, ref string) (string, bool) {
	if baseURL == nil {
		return "", false
	}
	parsed, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", false
	}
	resolved := baseURL.ResolveReference(parsed)
	if _, err := security.ValidateExternalURL(resolved.String()); err != nil {
		return "", false
	}
	return resolved.String(), true
}

func fetchSample(ctx context.Context, client *http.Client, rawURL, ua, ref string, maxBytes int64, useRange bool) ([]byte, *url.URL, string, int, error) {
	u, err := security.ValidateExternalURL(rawURL)
	if err != nil {
		return nil, nil, "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, "", 0, err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	} else {
		req.Header.Set("User-Agent", defaultPlayerUA)
	}
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	if useRange {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxBytes-1))
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, "", 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil && !errors.Is(err, io.EOF) {
		// If we already received media bytes before server reset/closed, accept partial read for live streams.
		if len(body) == 0 {
			return nil, resp.Request.URL, resp.Header.Get("Content-Type"), resp.StatusCode, err
		}
	}
	return body, resp.Request.URL, resp.Header.Get("Content-Type"), resp.StatusCode, nil
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
}

func stage2FFprobe(ctx context.Context, res *Result, settings config.Settings, caps ffprobeCaps) {
	timeout := time.Duration(settings.Stage2TimeoutSec) * time.Second
	fctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()

	rwMicros := strconv.Itoa(settings.Stage2TimeoutSec * 1000000)
	args := []string{
		"-v", "quiet",
		"-print_format", "json",
		"-show_streams",
		"-probesize", "1000000",
		"-analyzeduration", "2000000",
		"-rw_timeout", rwMicros,
	}
	if caps.AllowedExtensions {
		args = append(args, "-allowed_extensions", "ALL")
	}
	if caps.AllowedSegmentExtensions {
		args = append(args, "-allowed_segment_extensions", "ALL")
	}
	if caps.ExtensionPicky {
		args = append(args, "-extension_picky", "0")
	}

	ua := res.Channel.UserAgent
	if ua == "" {
		ua = defaultPlayerUA
	}
	if safeUA, ok := security.SafeHTTPHeaderValue(ua); ok {
		args = append(args, "-user_agent", safeUA)
	}
	if safeRef, ok := security.SafeHTTPHeaderValue(res.Channel.Referrer); ok {
		args = append(args, "-headers", "Referer: "+safeRef+"\r\n")
	}

	probeTarget := res.ProbeURL
	if probeTarget == "" {
		probeTarget = res.Channel.URL
	}
	if _, err := security.ValidateExternalURL(probeTarget); err != nil {
		res.Alive = false
		res.FailureReason = "invalid_url"
		res.FailureDetail = err.Error()
		return
	}
	args = append(args, "-i", probeTarget)

	cmd := exec.Command("ffprobe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		res.Alive = false
		res.FailureReason = "ffprobe_failed"
		res.FailureDetail = "failed to start ffprobe"
		return
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-fctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-done
		res.Alive = false
		res.FailureReason = "timeout"
		res.FailureDetail = fmt.Sprintf("ffprobe timeout (>%ds)", settings.Stage2TimeoutSec)
		return
	}

	if waitErr != nil {
		res.Alive = false
		res.FailureReason = "ffprobe_failed"
		res.FailureDetail = "ffprobe could not decode valid stream"
		return
	}

	var parsed ffprobeOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		res.Alive = false
		res.FailureReason = "ffprobe_failed"
		res.FailureDetail = "invalid ffprobe output"
		return
	}

	hasMedia := false
	bestHeight := 0
	var videoCodec, audioCodec string
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			hasMedia = true
			if s.Height > bestHeight {
				bestHeight = s.Height
			}
			if videoCodec == "" && s.CodecName != "" {
				videoCodec = formatCodec(s.CodecName)
			}
		case "audio":
			hasMedia = true
			if audioCodec == "" && s.CodecName != "" {
				audioCodec = formatCodec(s.CodecName)
			}
		}
	}

	if !hasMedia {
		res.Alive = false
		res.FailureReason = "ffprobe_failed"
		res.FailureDetail = "no playable video or audio stream found"
		return
	}

	if bestHeight > 0 {
		res.Resolution = fmt.Sprintf("%dp", bestHeight)
	}
	if videoCodec != "" {
		res.Codec = videoCodec
	} else if audioCodec != "" {
		res.Codec = audioCodec
	}
}

func formatCodec(c string) string {
	switch strings.ToLower(c) {
	case "h264", "avc1":
		return "H.264"
	case "hevc", "h265":
		return "HEVC"
	case "aac":
		return "AAC"
	case "mp3":
		return "MP3"
	default:
		return strings.ToUpper(c)
	}
}

func isHLSPlaylist(rawURL, contentType string, body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if bytes.HasPrefix(trimmed, []byte("#EXTM3U")) {
		return true
	}
	lct := strings.ToLower(contentType)
	if strings.Contains(lct, "mpegurl") {
		return true
	}
	return strings.Contains(strings.ToLower(rawURL), ".m3u8") && bytes.Contains(trimmed, []byte("#EXT"))
}

func looksLikeHTML(contentType string, body []byte) bool {
	lct := strings.ToLower(contentType)
	if strings.Contains(lct, "text/html") || strings.Contains(lct, "application/xhtml") {
		return true
	}
	prefix := strings.ToLower(string(bytes.TrimSpace(body[:minInt(len(body), 256)])))
	return strings.HasPrefix(prefix, "<!doctype html") || strings.HasPrefix(prefix, "<html")
}

func extractQuotedAttr(line, key string) string {
	needle := key + `="`
	idx := strings.Index(line, needle)
	if idx == -1 {
		return ""
	}
	rest := line[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end == -1 {
		return ""
	}
	return rest[:end]
}

func classifyHTTPStatus(code int) (string, string) {
	switch code {
	case 403, 451:
		return "geo_blocked", fmt.Sprintf("HTTP %d (geo-blocked or edge denied)", code)
	case 404, 410:
		return "http_error", fmt.Sprintf("HTTP %d (not found)", code)
	default:
		return "http_error", fmt.Sprintf("HTTP %d", code)
	}
}

func classifyNetError(err error) (string, string) {
	if errors.Is(err, security.ErrBlockedIP) || errors.Is(err, security.ErrInvalidScheme) {
		return "blocked_ip", err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
		return "timeout", "connection or read timeout"
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		uerr.URL = security.RedactURL(uerr.URL)
	}
	msg := err.Error()
	if strings.Contains(msg, "HTTP 403") || strings.Contains(msg, "HTTP 451") {
		return "geo_blocked", msg
	}
	if strings.Contains(msg, "HTTP ") {
		return "http_error", msg
	}
	return "network_error", security.SanitizeText(msg)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
