package checker

import (
	"net/url"
	"testing"
)

func TestParseHLSManifest(t *testing.T) {
	base, _ := url.Parse("https://cdn.example.com/live/channel1/master.m3u8?token=abc")
	manifest := []byte(`#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=1200000,RESOLUTION=1280x720
720p/index.m3u8?hd=1
#EXT-X-STREAM-INF:BANDWIDTH=600000
javascript:alert(1)
`)
	variants, segments := ParseHLSManifest(base, manifest)
	if len(segments) != 0 {
		t.Errorf("expected 0 segments in master playlist, got %d", len(segments))
	}
	if len(variants) != 1 || variants[0] != "https://cdn.example.com/live/channel1/720p/index.m3u8?hd=1" {
		t.Errorf("unexpected resolved variants: %+v", variants)
	}

	mediaBase, _ := url.Parse("https://cdn.example.com/live/channel1/720p/index.m3u8?hd=1")
	mediaManifest := []byte(`#EXTM3U
#EXT-X-TARGETDURATION:6
#EXT-X-MAP:URI="init.mp4"
#EXTINF:6.0,
seg-101.ts?part=1
`)
	variants2, segs2 := ParseHLSManifest(mediaBase, mediaManifest)
	if len(variants2) != 0 || len(segs2) != 2 {
		t.Fatalf("expected 2 segments (init + ts), got variants=%d segs=%d", len(variants2), len(segs2))
	}
	if segs2[1] != "https://cdn.example.com/live/channel1/720p/seg-101.ts?part=1" {
		t.Errorf("unexpected resolved segment URL: %s", segs2[1])
	}
}
