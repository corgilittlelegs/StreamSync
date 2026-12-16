package m3u

import (
	"strings"
	"testing"

	"github.com/streamsync/iptv/internal/config"
)

func TestParseAndNormalize(t *testing.T) {
	rawPan := "#EXTM3U x-tvg-url=\"https://epg.example.com/guide.xml.gz\"\r\n" +
		"#EXTINF:-1 tvg-id=\"ChanA.in\" tvg-logo=\"https://img.example.com/a.png\" group-title=\"Entertainment;Family\",Alpha TV [Not 24/7]\r\n" +
		"https://cdn.example.com/alpha.m3u8\r\n" +
		"#EXTINF:-1 tvg-id=\"ChanB.in\" http-user-agent=\"CustomUA/1.0\" group-title=\"News\",Beta News\r\n" +
		"#EXTVLCOPT:http-referrer=https://ref.example.com/\r\n" +
		"https://cdn.example.com/beta.m3u8\r\n" +
		"#EXTINF:-1 group-title=\"Evil\",Bad JS\r\n" +
		"javascript:alert(1)\r\n"

	plPan, err := Parse(strings.NewReader(rawPan))
	if err != nil {
		t.Fatalf("parse pan: %v", err)
	}
	if len(plPan.EPGURLs) != 1 || plPan.EPGURLs[0] != "https://epg.example.com/guide.xml.gz" {
		t.Fatalf("unexpected EPG URLs: %+v", plPan.EPGURLs)
	}
	if len(plPan.Channels) != 2 {
		t.Fatalf("expected 2 valid channels (javascript rejected), got %d", len(plPan.Channels))
	}
	if plPan.Channels[1].UserAgent != "CustomUA/1.0" || plPan.Channels[1].Referrer != "https://ref.example.com/" {
		t.Fatalf("expected preserved UA/Referer, got ua=%q ref=%q", plPan.Channels[1].UserAgent, plPan.Channels[1].Referrer)
	}

	rawHin := "#EXTM3U\n" +
		"#EXTINF:-1 group-title=\"News\",Beta News Duplicate\n" +
		"https://cdn.example.com/beta.m3u8\n" +
		"#EXTINF:-1 group-title=\"Movies\",Cinema One\n" +
		"https://cdn.example.com/cinema.m3u8\n"
	plHin, err := Parse(strings.NewReader(rawHin))
	if err != nil {
		t.Fatalf("parse hin: %v", err)
	}

	batches := []SourceBatch{
		{
			Source: config.SourceConfig{
				ID: "hindi", Label: "Hindi", Priority: 2,
				ExcludeTags: []string{"[Not 24/7]"},
			},
			Playlist: plHin,
		},
		{
			Source: config.SourceConfig{
				ID: "punjabi", Label: "Punjabi", Priority: 1,
				ExcludeTags: []string{"[Not 24/7]"},
			},
			Playlist: plPan,
		},
	}

	merged, _ := NormalizeAndMerge(batches, nil)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged channels (Not 24/7 excluded, duplicate deduped), got %d", len(merged))
	}
	if merged[0].Group != "Punjabi - News" || merged[1].Group != "Hindi - Movies" {
		t.Fatalf("unexpected grouping/order: %+v", merged)
	}

	rendered := FormatM3U(merged, plPan.EPGURLs, "extvlcopt")
	if !strings.Contains(rendered, `x-tvg-url="https://epg.example.com/guide.xml.gz"`) {
		t.Errorf("missing EPG header in output:\n%s", rendered)
	}
	if !strings.Contains(rendered, "#EXTVLCOPT:http-user-agent=CustomUA/1.0") {
		t.Errorf("missing EXTVLCOPT UA in output:\n%s", rendered)
	}
}

func TestFormatSanitizesNewlines(t *testing.T) {
	ch := Channel{
		Name:      "Test\r\n#EXTINF:-1,Injected",
		URL:       "https://cdn.example.com/live.m3u8",
		Group:     "Punjabi - News",
		UserAgent: "UA\r\nInjected",
	}
	out := FormatM3U([]Channel{ch}, nil, "extvlcopt")
	if strings.Contains(out, "\n#EXTINF:-1,Injected") || strings.Contains(out, "\nInjected") {
		t.Errorf("newline injection was not sanitized:\n%s", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 4 {
		t.Errorf("expected 4 M3U lines, got %d:\n%s", len(lines), out)
	}
}
