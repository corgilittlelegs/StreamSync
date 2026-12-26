package source

import (
	"testing"
	"time"

	"github.com/streamsync/iptv/internal/config"
)

func TestBuildSearchCatalogFiltersAndRanks(t *testing.T) {
	closed := "2024-01-01"
	ds := &IPTVOrgDataset{
		FetchedAt: time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC),
		Channels: []apiChannel{
			{ID: "News.in", Name: "News One", AltNames: []string{"N1"}, Country: "in", Categories: []string{"news"}},
			{ID: "Adult.xx", Name: "Adult Ch", Country: "us", IsNSFW: true},
			{ID: "Old.uk", Name: "Old Ch", Country: "gb", Closed: &closed},
		},
		Feeds: []apiFeed{
			{Channel: "News.in", ID: "HD", IsMain: true, Languages: []string{"hin", "pan"}},
		},
		Streams: []apiStream{
			{Channel: "News.in", Feed: "HD", URL: "http://slow.example.com/news.m3u8", Quality: "720p", Labels: []string{"Not 24/7"}},
			{Channel: "News.in", Feed: "HD", URL: "https://fast.example.com/news.m3u8", Quality: "1080p"},
			{Channel: "Adult.xx", Feed: "SD", URL: "https://adult.example.com/live.m3u8"},
			{Channel: "Old.uk", Feed: "SD", URL: "https://old.example.com/live.m3u8"},
			{Channel: "", Title: "Unmapped Live", URL: "https://unmapped.example.com/live.m3u8", Quality: "576p"},
			{Channel: "", Title: "Bad Scheme", URL: "javascript:alert(1)"},
		},
		Logos: []apiLogo{
			{Channel: "News.in", Feed: "HD", InUse: true, URL: "https://img.example.com/news.png"},
			{Channel: "News.in", Feed: "HD", InUse: true, URL: "http://insecure.example.com/news.png"},
		},
		Countries: []apiCountry{
			{Code: "IN", Name: "India"},
			{Code: "ZZ", Name: "Unused Country"},
		},
		Languages: []apiLanguage{
			{Code: "hin", Name: "Hindi"},
			{Code: "pan", Name: "Punjabi"},
			{Code: "zzz", Name: "Unused Lang"},
		},
	}

	cat := ds.BuildSearchCatalog()
	if cat.Count != 2 || len(cat.Items) != 2 {
		t.Fatalf("expected 2 catalog entries (News.in + Unmapped Live), got %d: %+v", cat.Count, cat.Items)
	}
	if cat.Countries["IN"] != "India" || len(cat.Countries) != 1 {
		t.Fatalf("expected only used country India, got %+v", cat.Countries)
	}
	if cat.Languages["hin"] != "Hindi" || cat.Languages["pan"] != "Punjabi" || len(cat.Languages) != 2 {
		t.Fatalf("expected only used languages hin/pan, got %+v", cat.Languages)
	}

	news := cat.Items[0]
	if news.ID != "News.in" || news.Streams != 2 || news.URL != "https://fast.example.com/news.m3u8" {
		t.Fatalf("unexpected best stream selection: %+v", news)
	}
	if news.Country != "IN" || len(news.Languages) != 2 || news.Logo != "https://img.example.com/news.png" {
		t.Fatalf("unexpected metadata on News.in: %+v", news)
	}
	if len(news.AltNames) != 1 || news.AltNames[0] != "N1" {
		t.Fatalf("expected alt_names preserved, got %+v", news.AltNames)
	}
}

func TestResolveCustomCandidatesFailoverAndGrouping(t *testing.T) {
	ds := &IPTVOrgDataset{
		Channels: []apiChannel{
			{ID: "DDSports.in", Name: "DD Sports", Country: "IN", Categories: []string{"sports"}},
		},
		Streams: []apiStream{
			{Channel: "DDSports.in", Feed: "SD", URL: "https://backup.example.com/sd.m3u8", Quality: "576p"},
			{Channel: "DDSports.in", Feed: "HD", URL: "https://primary.example.com/hd.m3u8", Quality: "1080p"},
		},
	}

	pl := config.CustomPlaylist{
		ID:           "my-sports",
		Name:         "My Sports",
		Host:         true,
		GroupMode:    "single",
		AutoFailover: true,
		Channels: []config.CustomChannelRef{
			{ChannelID: "DDSports.in", Feed: "HD", FallbackURL: "https://fallback.example.com/fb.m3u8"},
		},
	}

	groups := ResolveCustomCandidates(pl, ds)
	if len(groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(groups))
	}
	cands := groups[0].Candidates
	if len(cands) != 3 {
		t.Fatalf("expected 3 failover candidates (HD + SD + fallback), got %d", len(cands))
	}
	if cands[0].URL != "https://primary.example.com/hd.m3u8" || cands[0].Group != "My Sports" {
		t.Fatalf("unexpected primary candidate: %+v", cands[0])
	}

	pl.AutoFailover = false
	pl.GroupMode = "country"
	groupsNoFailover := ResolveCustomCandidates(pl, ds)
	if len(groupsNoFailover[0].Candidates) != 1 {
		t.Fatalf("expected 1 candidate when auto_failover=false, got %d", len(groupsNoFailover[0].Candidates))
	}
	if groupsNoFailover[0].Candidates[0].Group != "IN" {
		t.Fatalf("expected country group=IN, got %q", groupsNoFailover[0].Candidates[0].Group)
	}
}
