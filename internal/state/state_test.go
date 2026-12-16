package state

import (
	"testing"
	"time"

	"github.com/streamsync/iptv/internal/checker"
	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
)

func TestReconcileGraceAndDrop(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	settings := config.DefaultSettings()
	settings.GraceFailures = 1

	prev := Store{
		Channels: map[string]ChannelRecord{
			"https://example.com/was-live.m3u8": {
				ConsecutiveFails: 0,
				LastSeenLive:     now.Add(-12 * time.Hour),
				Resolution:       "720p",
				Codec:            "H.264",
			},
			"https://example.com/twice-dead.m3u8": {
				ConsecutiveFails: 1,
				LastSeenLive:     now.Add(-24 * time.Hour),
			},
		},
	}

	results := []checker.Result{
		{
			Channel:       m3u.Channel{Name: "Was Live", URL: "https://example.com/was-live.m3u8", CanonicalURL: "https://example.com/was-live.m3u8"},
			Alive:         false,
			FailureReason: "timeout",
		},
		{
			Channel:       m3u.Channel{Name: "Twice Dead", URL: "https://example.com/twice-dead.m3u8", CanonicalURL: "https://example.com/twice-dead.m3u8"},
			Alive:         false,
			FailureReason: "timeout",
		},
		{
			Channel:       m3u.Channel{Name: "Blocked", URL: "https://127.0.0.1/live.m3u8", CanonicalURL: "https://127.0.0.1/live.m3u8"},
			Alive:         false,
			FailureReason: "blocked_ip",
		},
		{
			Channel:    m3u.Channel{Name: "Healthy", URL: "https://example.com/ok.m3u8", CanonicalURL: "https://example.com/ok.m3u8"},
			Alive:      true,
			Resolution: "1080p",
			Codec:      "H.264",
		},
	}

	out, next := Reconcile(now, prev, results, settings)
	if out.LiveCount != 1 || out.GraceCount != 1 || out.FailedCount != 2 {
		t.Fatalf("unexpected counts: live=%d grace=%d failed=%d", out.LiveCount, out.GraceCount, out.FailedCount)
	}
	if next.Channels["https://example.com/was-live.m3u8"].ConsecutiveFails != 1 {
		t.Errorf("expected ConsecutiveFails=1 for grace channel")
	}
}

func TestCheckSanity(t *testing.T) {
	if err := CheckSanity(0, 100, 0.25); err == nil {
		t.Error("expected sanity failure for 0 channels")
	}
	if err := CheckSanity(10, 100, 0.25); err == nil {
		t.Error("expected sanity failure when dropping below 25%")
	}
	if err := CheckSanity(60, 100, 0.25); err != nil {
		t.Errorf("unexpected sanity failure: %v", err)
	}
}
