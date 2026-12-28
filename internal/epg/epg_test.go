package epg

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/streamsync/iptv/internal/config"
	"github.com/streamsync/iptv/internal/m3u"
)

func TestCollectActiveChannelsAndBuildPlan(t *testing.T) {
	main := []m3u.Channel{
		{Name: "DD Sports", TVGID: "DDSports.in@HD", Logo: "https://img.example/dd.png"},
		{Name: "No ID Stream", TVGID: ""},
	}
	custom := []m3u.Channel{
		{Name: "DD Sports Dup", TVGID: "DDSports.in@HD"},
		{Name: "BBC News", TVGID: "BBCNews.uk@SD"},
	}

	active := CollectActiveChannels(main, custom)
	if len(active) != 2 {
		t.Fatalf("expected 2 unique active channels with tvg-id, got %d: %+v", len(active), active)
	}

	guides := []GuideEntry{
		{Channel: "DDSports.in", Feed: "HD", Site: "tataplay.com", SiteID: "123", Lang: "en"},
		{Channel: "DDSports.in", Feed: "SD", Site: "dishtv.in", SiteID: "456", Lang: "en"},
		{Channel: "BBCNews.uk", Feed: "SD", Site: "sky.com", SiteID: "789", Lang: "en"},
	}

	cfg := config.DefaultEPGConfig()
	plan := BuildPlan(time.Now().UTC(), active, guides, cfg)
	if plan.MatchedCount != 2 || len(plan.SiteOrder) != 3 {
		t.Fatalf("unexpected plan (expected dishtv + sky + tataplay backup): matched=%d sites=%v", plan.MatchedCount, plan.SiteOrder)
	}
	if plan.SiteOrder[0] != "dishtv.in" || plan.SiteOrder[1] != "sky.com" || plan.SiteOrder[2] != "tataplay.com" {
		t.Fatalf("expected [dishtv.in sky.com tataplay.com], got %v", plan.SiteOrder)
	}
}

func TestMergeXMLTVFiltersDedupsAndKeepsFallback(t *testing.T) {
	dir := t.TempDir()
	grabXML := filepath.Join(dir, "tataplay.xml")
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <programme start="20261226120000 +0530" stop="20261226130000 +0530" channel="DDSports.in@HD">
    <title lang="en">Live Cricket</title>
  </programme>
  <programme start="20261226120000 +0530" stop="20261226130000 +0530" channel="DDSports.in@HD">
    <title lang="en">Live Cricket Dup</title>
  </programme>
  <programme start="20261226120000 +0530" stop="20261226130000 +0530" channel="Unwanted.xx@SD">
    <title lang="en">Skip Me</title>
  </programme>
</tv>`
	if err := os.WriteFile(grabXML, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	active := []ActiveChannel{
		{TVGID: "DDSports.in@HD", BaseID: "DDSports.in", Feed: "HD", Name: "DD Sports"},
	}
	rep := GrabReport{
		Sites: []SiteReport{
			{Site: "tataplay.com", Status: "ok", File: grabXML},
			{Site: "dishtv.in", Status: "geo_blocked", Detail: "HTTP 403"},
		},
	}

	outGZ := filepath.Join(dir, "epg.xml.gz")
	cacheGZ := filepath.Join(dir, "cache.xml.gz")
	st, err := MergeXMLTV(context.Background(), active, rep, nil, 10*1024*1024, outGZ, cacheGZ, "https://example.github.io/StreamSync/epg.xml.gz")
	if err != nil {
		t.Fatalf("MergeXMLTV failed: %v", err)
	}
	if st.MatchedChannels != 1 || st.ProgrammeCount != 1 || st.CoveragePct != 100 {
		t.Fatalf("unexpected EPG status: %+v", st)
	}

	gzData, err := os.ReadFile(outGZ)
	if err != nil {
		t.Fatal(err)
	}
	gr, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	xmlBytes, err := io.ReadAll(gr)
	if err != nil {
		t.Fatal(err)
	}
	xmlText := string(xmlBytes)
	if !strings.Contains(xmlText, "Live Cricket") || strings.Contains(xmlText, "Skip Me") {
		t.Fatalf("unexpected merged XMLTV:\n%s", xmlText)
	}
}

func TestMergeXMLTVKeepsCachedOnZeroProgrammes(t *testing.T) {
	dir := t.TempDir()
	cacheGZ := filepath.Join(dir, "cache.xml.gz")
	outGZ := filepath.Join(dir, "epg.xml.gz")
	if err := os.WriteFile(cacheGZ, []byte("cached-gz-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	active := []ActiveChannel{{TVGID: "A.in@SD", BaseID: "A.in", Feed: "SD", Name: "A"}}
	st, err := MergeXMLTV(context.Background(), active, GrabReport{}, nil, 1024*1024, outGZ, cacheGZ, "")
	if err != nil {
		t.Fatal(err)
	}
	if st.Warning == "" {
		t.Fatalf("expected warning when keeping cached file")
	}
	got, err := os.ReadFile(outGZ)
	if err != nil || string(got) != "cached-gz-bytes" {
		t.Fatalf("expected previous cached epg.xml.gz preserved, got %q err=%v", string(got), err)
	}
}
