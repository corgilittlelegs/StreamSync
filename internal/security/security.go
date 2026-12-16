package security

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrBlockedIP indicates a target resolved to a disallowed private/local/metadata address.
	ErrBlockedIP = errors.New("blocked non-public IP address")
	// ErrInvalidScheme indicates a disallowed URL scheme.
	ErrInvalidScheme = errors.New("disallowed URL scheme")

	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	benchPrefix = netip.MustParsePrefix("198.18.0.0/15")
)

// ValidateExternalURL ensures a URL uses http/https and has a valid non-empty hostname.
func ValidateExternalURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return nil, fmt.Errorf("empty or control-character URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: %q", ErrInvalidScheme, u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("missing URL hostname")
	}
	return u, nil
}

// IsBlockedIP returns true for loopback, private, link-local/metadata, CGNAT, multicast, or unspecified IPs.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// Unmap IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1).
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if cgnatPrefix.Contains(addr) || benchPrefix.Contains(addr) {
		return true
	}
	return false
}

// NewSafeHTTPClient builds an http.Client that blocks private/metadata IPs at dial time
// (mitigating SSRF and DNS rebinding) and validates redirect targets on every hop.
func NewSafeHTTPClient(timeout time.Duration, maxRedirects int) *http.Client {
	dialer := &net.Dialer{
		Timeout:   minDuration(timeout, 4*time.Second),
		KeepAlive: 15 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if IsBlockedIP(ip) {
				return fmt.Errorf("%w: %s", ErrBlockedIP, host)
			}
			return nil
		},
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   minDuration(timeout, 4*time.Second),
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if _, err := ValidateExternalURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

// ResolveLocalFile resolves a local:// URI strictly inside allowedDir without traversal or symlink escape.
func ResolveLocalFile(allowedDir, rawURI string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(rawURI), "local://") {
		return "", fmt.Errorf("not a local:// URI")
	}
	rel := strings.TrimPrefix(rawURI, "local://")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("invalid local path")
	}

	absBase, err := filepath.Abs(allowedDir)
	if err != nil {
		return "", err
	}
	if realBase, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = realBase
	}

	candidate := filepath.Clean(filepath.Join(absBase, rel))
	if candidate != absBase && !strings.HasPrefix(candidate, absBase+string(os.PathSeparator)) {
		return "", fmt.Errorf("path traversal rejected: %q", rawURI)
	}

	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve local file: %w", err)
	}
	if realTarget != absBase && !strings.HasPrefix(realTarget, absBase+string(os.PathSeparator)) {
		return "", fmt.Errorf("symlink escape rejected: %q", rawURI)
	}
	return realTarget, nil
}

// SanitizeText strips CR, LF, NUL, and control characters from playlist text fields.
func SanitizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\x00' || (r < 0x20 && r != '\t') || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// SanitizeAttr strips control characters and replaces double quotes to prevent M3U attribute breakout.
func SanitizeAttr(s string) string {
	cleaned := SanitizeText(s)
	return strings.ReplaceAll(cleaned, `"`, `'`)
}

// SafeHTTPHeaderValue strips CRLF/control chars and rejects values starting with '-' to prevent ffprobe flag injection.
func SafeHTTPHeaderValue(s string) (string, bool) {
	cleaned := SanitizeText(s)
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", false
	}
	return cleaned, true
}

// RedactURL removes userinfo and sensitive query parameters before logging.
func RedactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "<invalid-url>"
	}
	if u.User != nil {
		u.User = url.User("redacted")
	}
	q := u.Query()
	changed := false
	for k := range q {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "pass") ||
			strings.Contains(lk, "key") || strings.Contains(lk, "auth") ||
			strings.Contains(lk, "secret") {
			q.Set(k, "REDACTED")
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// ValidateHostWithLookup resolves host DNS explicitly (useful for tests or pre-checks).
func ValidateHostWithLookup(ctx context.Context, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return fmt.Errorf("%w: %s", ErrBlockedIP, host)
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if IsBlockedIP(a.IP) {
			return fmt.Errorf("%w: %s -> %s", ErrBlockedIP, host, a.IP.String())
		}
	}
	return nil
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
