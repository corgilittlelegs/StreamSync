package security

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.10",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"::1",
		"::ffff:127.0.0.1",
		"fe80::1",
		"fc00::1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if !IsBlockedIP(ip) {
			t.Errorf("expected %s to be blocked", s)
		}
	}

	allowed := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if IsBlockedIP(ip) {
			t.Errorf("expected %s to be allowed", s)
		}
	}
}

func TestValidateExternalURL(t *testing.T) {
	bad := []string{
		"",
		"javascript:alert(1)",
		"data:text/html,<script>",
		"file:///etc/passwd",
		"https://example.com/a\r\nb",
		"https:///missing-host",
	}
	for _, raw := range bad {
		if _, err := ValidateExternalURL(raw); err == nil {
			t.Errorf("expected error for %q", raw)
		}
	}

	if _, err := ValidateExternalURL("https://example.com/live.m3u8?token=abc"); err != nil {
		t.Errorf("unexpected error for valid URL: %v", err)
	}
}

func TestSafeHTTPClientBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewSafeHTTPClient(2*time.Second, 3)
	resp, err := client.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("expected SSRF dial block against loopback server %s", srv.URL)
	}
}

func TestSafeHTTPHeaderValue(t *testing.T) {
	if _, ok := SafeHTTPHeaderValue("-i /etc/passwd"); ok {
		t.Error("expected leading dash header to be rejected")
	}
	if _, ok := SafeHTTPHeaderValue(""); ok {
		t.Error("expected empty header to be rejected")
	}
	val, ok := SafeHTTPHeaderValue("Mozilla/5.0\r\nX-Injected: 1")
	if !ok || strings.ContainsAny(val, "\r\n") {
		t.Errorf("expected sanitized single-line header, got %q (ok=%v)", val, ok)
	}
}

func TestResolveLocalFile(t *testing.T) {
	dir := t.TempDir()
	customDir := filepath.Join(dir, "custom")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodFile := filepath.Join(customDir, "mine.m3u")
	if err := os.WriteFile(goodFile, []byte("#EXTM3U\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(customDir, "escape.m3u")
	_ = os.Symlink(outsideFile, linkPath)

	if got, err := ResolveLocalFile(customDir, "local://mine.m3u"); err != nil || !strings.HasSuffix(got, "mine.m3u") {
		t.Errorf("expected valid local file, got %q err=%v", got, err)
	}
	if _, err := ResolveLocalFile(customDir, "local://../secret.txt"); err == nil {
		t.Error("expected path traversal rejection")
	}
	if _, err := ResolveLocalFile(customDir, "local://escape.m3u"); err == nil {
		t.Error("expected symlink escape rejection")
	}
}

func TestRedactURL(t *testing.T) {
	got := RedactURL("https://user:pass@example.com/live?token=secret123&ch=1")
	if strings.Contains(got, "pass") || strings.Contains(got, "secret123") {
		t.Errorf("sensitive data leaked in redacted URL: %s", got)
	}
}
