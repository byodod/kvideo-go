package stream

import (
	"strings"
	"testing"
)

// mainContent + ad break: ad segments live on a different path with keyword.
const adPlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:4
#EXT-X-MEDIA-SEQUENCE:0
#EXTINF:4.000,
/content/seg0.ts
#EXTINF:4.000,
/content/seg1.ts
#EXTINF:4.000,
/content/seg2.ts
#EXTINF:4.000,
/content/seg3.ts
#EXT-X-DISCONTINUITY
#EXTINF:15.000,
https://ads.example.com/vast/preroll1.ts
#EXTINF:15.000,
https://ads.example.com/vast/preroll2.ts
#EXT-X-DISCONTINUITY
#EXTINF:4.000,
/content/seg4.ts
#EXTINF:4.000,
/content/seg5.ts
#EXT-X-ENDLIST
`

func TestDetectAdsAndStrip(t *testing.T) {
	out, info := DetectAdsAndStrip(adPlaylist)
	if !info.Detected {
		t.Fatal("expected ad detection")
	}
	if info.Blocks != 1 {
		t.Fatalf("blocks=%d want 1", info.Blocks)
	}
	if info.RemovedSeconds != 30 {
		t.Fatalf("removed=%v want 30", info.RemovedSeconds)
	}
	if strings.Contains(out, "ads.example.com") {
		t.Fatalf("ad segments leaked into output:\n%s", out)
	}
	if strings.Count(out, "#EXTINF:") != 6 {
		t.Fatalf("expected 6 content segments, got %d:\n%s", strings.Count(out, "#EXTINF:"), out)
	}
	if !strings.Contains(out, "#EXT-X-ENDLIST") {
		t.Fatal("endlist dropped")
	}
}

func TestDetectAdsKeepsCleanPlaylist(t *testing.T) {
	clean := `#EXTM3U
#EXT-X-TARGETDURATION:4
#EXTINF:4.000,
/content/seg0.ts
#EXTINF:4.000,
/content/seg1.ts
#EXT-X-ENDLIST
`
	out, info := DetectAdsAndStrip(clean)
	if info.Detected {
		t.Fatalf("false positive: %+v", info)
	}
	if out != clean {
		t.Fatal("clean playlist modified")
	}
}

func TestDetectAdsSkipsLive(t *testing.T) {
	live := `#EXTM3U
#EXT-X-TARGETDURATION:4
#EXTINF:4.000,
/content/seg0.ts
#EXTINF:15.000,
https://ads.example.com/vast/ad.ts
`
	out, info := DetectAdsAndStrip(live)
	if info.Detected || out != live {
		t.Fatal("live playlist must not be modified")
	}
}

func TestCueTagForcesAd(t *testing.T) {
	pl := `#EXTM3U
#EXT-X-TARGETDURATION:4
#EXTINF:4.000,
/content/seg0.ts
#EXT-X-DISCONTINUITY
#EXT-X-CUE-OUT:30
#EXTINF:4.000,
/content/seg1.ts
#EXT-X-CUE-IN
#EXT-X-DISCONTINUITY
#EXTINF:4.000,
/content/seg2.ts
#EXT-X-ENDLIST
`
	_, info := DetectAdsAndStrip(pl)
	if !info.Detected || info.Blocks != 1 {
		t.Fatalf("cue-tag block not detected: %+v", info)
	}
}

func TestTotalDurationParsing(t *testing.T) {
	lines := strings.Split(adPlaylist, "\n")
	if got := totalDuration(lines); got != 54 {
		t.Fatalf("total duration=%v want 54", got)
	}
}

func TestCommonPrefix(t *testing.T) {
	if got := commonPrefix([]string{"seg000.ts", "seg001.ts", "seg002.ts"}); got != "seg00" {
		t.Fatalf("prefix=%q", got)
	}
	if got := commonPrefix([]string{"a.ts", "b.ts"}); got != "" {
		t.Fatalf("prefix=%q", got)
	}
}

