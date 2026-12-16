package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/streamsync/iptv/internal/checker"
	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
)

// ChannelRecord persists recent check outcomes for flap protection.
type ChannelRecord struct {
	ConsecutiveFails int       `json:"consecutive_fails"`
	LastSeenLive     time.Time `json:"last_seen_live,omitempty"`
	Resolution       string    `json:"resolution,omitempty"`
	Codec            string    `json:"codec,omitempty"`
}

// Store holds per-URL check history across runs.
type Store struct {
	UpdatedAt time.Time                `json:"updated_at"`
	Channels  map[string]ChannelRecord `json:"channels"`
}

// ReconcileOutcome separates live/grace channels to publish from failed channels for diagnostics.
type ReconcileOutcome struct {
	Active      []m3u.Channel
	Failed      []m3u.Channel
	LiveCount   int
	GraceCount  int
	FailedCount int
}

// Load reads state.json if present, returning an empty Store otherwise.
func Load(path string) (Store, error) {
	s := Store{Channels: make(map[string]ChannelRecord)}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, fmt.Errorf("read state file: %w", err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		// Corrupted cache should reset gracefully rather than crashing CI.
		return Store{Channels: make(map[string]ChannelRecord)}, nil
	}
	if s.Channels == nil {
		s.Channels = make(map[string]ChannelRecord)
	}
	return s, nil
}

// Save writes state.json atomically.
func Save(path string, s Store) error {
	s.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data)
}

// Reconcile applies flap-protection grace rules and updates state records.
func Reconcile(now time.Time, prev Store, results []checker.Result, settings config.Settings) (ReconcileOutcome, Store) {
	next := Store{
		UpdatedAt: now.UTC(),
		Channels:  make(map[string]ChannelRecord, len(results)),
	}
	var out ReconcileOutcome

	for _, res := range results {
		ch := res.Channel
		key := ch.CanonicalURL
		if key == "" {
			key = ch.URL
		}
		rec := prev.Channels[key]

		if res.Alive {
			ch.Status = "live"
			ch.Resolution = res.Resolution
			ch.Codec = res.Codec
			if ch.Resolution == "" {
				ch.Resolution = rec.Resolution
			}
			if ch.Codec == "" {
				ch.Codec = rec.Codec
			}
			next.Channels[key] = ChannelRecord{
				ConsecutiveFails: 0,
				LastSeenLive:     now.UTC(),
				Resolution:       ch.Resolution,
				Codec:            ch.Codec,
			}
			out.Active = append(out.Active, ch)
			out.LiveCount++
			continue
		}

		fails := rec.ConsecutiveFails + 1
		next.Channels[key] = ChannelRecord{
			ConsecutiveFails: fails,
			LastSeenLive:     rec.LastSeenLive,
			Resolution:       rec.Resolution,
			Codec:            rec.Codec,
		}

		// Grace window only applies to streams that were previously verified live and not SSRF-blocked.
		if !rec.LastSeenLive.IsZero() && fails <= settings.GraceFailures && res.FailureReason != "blocked_ip" {
			ch.Status = "grace"
			ch.FailCount = fails
			ch.Resolution = rec.Resolution
			ch.Codec = rec.Codec
			ch.FailureReason = res.FailureReason
			ch.FailureDetail = res.FailureDetail
			out.Active = append(out.Active, ch)
			out.GraceCount++
			continue
		}

		ch.Status = "failed"
		ch.FailCount = fails
		ch.FailureReason = res.FailureReason
		ch.FailureDetail = res.FailureDetail
		out.Failed = append(out.Failed, ch)
		out.FailedCount++
	}

	m3u.SortChannels(out.Active)
	return out, next
}

// CheckSanity prevents catastrophic playlist wipes on transient upstream/network outages.
func CheckSanity(newCount, prevCount int, minKeepRatio float64) error {
	if newCount == 0 {
		return fmt.Errorf("sanity gate tripped: 0 working channels produced")
	}
	if prevCount >= 20 && minKeepRatio > 0 {
		minAllowed := int(float64(prevCount) * minKeepRatio)
		if newCount < minAllowed {
			return fmt.Errorf("sanity gate tripped: %d channels < %.0f%% floor of previous %d", newCount, minKeepRatio*100, prevCount)
		}
	}
	return nil
}

// WriteFileAtomic creates parent directories and writes data via a temp file + rename.
func WriteFileAtomic(path string, data []byte) error {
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
