package stream

import (
	"net"
	"strings"
	"testing"
)

const master = `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=640x360
low.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=2800000,RESOLUTION=1280x720,CODECS="avc1.4d401f,mp4a.40.2"
high.m3u8
`

const media = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:4
#EXT-X-KEY:METHOD=AES-128,URI="key.bin"
#EXT-X-MAP:URI="init.mp4"
#EXTINF:4.0,
seg0.ts
#EXTINF:4.0,
seg1.ts
#EXT-X-ENDLIST
`

func TestParseMaster(t *testing.T) {
	m := ParseManifest(master)
	if !m.Master || len(m.Variants) != 2 {
		t.Fatalf("master parse failed: %+v", m)
	}
	if m.Resolution() != "1280x720" {
		t.Fatalf("resolution=%q", m.Resolution())
	}
	best := m.BestVariant(720)
	if best == nil || best.Height != 720 {
		t.Fatalf("best variant wrong: %+v", best)
	}
	if m.BestVariant(360).Height != 360 {
		t.Fatalf("cap at 360 failed: %+v", m.BestVariant(360))
	}
}

func TestParseMedia(t *testing.T) {
	m := ParseManifest(media)
	if m.Master {
		t.Fatal("media playlist flagged as master")
	}
	if len(m.Segments) != 2 || len(m.Durations) != 2 {
		t.Fatalf("segments=%d durations=%d", len(m.Segments), len(m.Durations))
	}
	if !m.Encrypted {
		t.Fatal("expected encryption detected")
	}
	if m.MapURI != "init.mp4" {
		t.Fatalf("map uri=%q", m.MapURI)
	}
	if !m.EndList || m.Live {
		t.Fatalf("endlist/live flags wrong: endlist=%v live=%v", m.EndList, m.Live)
	}
}

func TestRewritePlaylist(t *testing.T) {
	out := RewritePlaylist(media, "https://cdn.example.com/a/b/index.m3u8", "/api/proxy", "src1", "", "")
	for _, want := range []string{
		`/api/proxy?src=src1&url=https%3A%2F%2Fcdn.example.com%2Fa%2Fb%2Fseg0.ts`,
		`/api/proxy?src=src1&url=https%3A%2F%2Fcdn.example.com%2Fa%2Fb%2Fseg1.ts`,
		`URI="/api/proxy?src=src1&url=https%3A%2F%2Fcdn.example.com%2Fa%2Fb%2Fkey.bin"`,
		`URI="/api/proxy?src=src1&url=https%3A%2F%2Fcdn.example.com%2Fa%2Fb%2Finit.mp4"`,
		"#EXT-X-ENDLIST",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rewritten playlist missing %q\n--- got ---\n%s", want, out)
		}
	}
	if strings.Contains(out, "URI=\"/api/proxy?src=src1&url=https%3A%2F%2Fcdn.example.com%2Fa%2Fb%2Fseg0.ts\" ") {
		// sanity: attribute rewrites keep the closing quote
	}
	// Relative references must never leak through unproxied.
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "/api/proxy?") {
			t.Errorf("unproxied line leaked: %q", line)
		}
	}
}

func TestRewritePlaylistIdempotent(t *testing.T) {
	once := RewritePlaylist(media, "https://cdn.example.com/x/index.m3u8", "/api/proxy", "s", "", "")
	twice := RewritePlaylist(once, "https://cdn.example.com/x/index.m3u8", "/api/proxy", "s", "", "")
	if once != twice {
		t.Fatalf("rewrite is not idempotent:\n%s\n---\n%s", once, twice)
	}
}

func TestIsM3U8(t *testing.T) {
	if !isM3U8([]byte("#EXTM3U\n#EXT-X-VERSION:3")) {
		t.Fatal("failed to detect m3u8")
	}
	if isM3U8([]byte("\x47\x40\x11\x10")) {
		t.Fatal("false positive on binary")
	}
}

func TestIsPublicIP(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":         true,
		"1.1.1.1":         true,
		"127.0.0.1":       false,
		"10.1.2.3":        false,
		"172.16.5.5":      false,
		"192.168.1.1":     false,
		"169.254.169.254": false,
		"100.64.0.1":      false,
		"0.0.0.0":         false,
		"::1":             false,
		"fd00::1":         false,
		"fe80::1":         false,
		"2606:4700::1111": true,
	}
	for s, want := range cases {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("bad test ip %q", s)
		}
		if got := isPublicIP(ip); got != want {
			t.Errorf("isPublicIP(%s)=%v want %v", s, got, want)
		}
	}
}

func TestGuardBlocksPrivate(t *testing.T) {
	g := NewGuard(false, nil)
	for _, raw := range []string{
		"http://127.0.0.1/x", "http://localhost:8080/x", "http://10.0.0.1/",
		"file:///etc/passwd", "ftp://example.com/x", "http://user:pass@example.com/x",
	} {
		if _, err := g.Validate(raw); err == nil {
			t.Errorf("guard accepted %q", raw)
		}
	}

	open := NewGuard(true, nil)
	if _, err := open.Validate("http://127.0.0.1:18090/hls/master.m3u8"); err != nil {
		t.Fatalf("allow-private guard rejected loopback: %v", err)
	}
}

func TestGuardAllowList(t *testing.T) {
	g := NewGuard(true, []string{"example.com", ".cdn.example.net"})
	cases := map[string]bool{
		"example.com":         true,
		"sub.example.com":     true,
		"cdn.example.net":     true,
		"x.cdn.example.net":   true,
		"evil.com":            false,
		"example.com.evil.io": false,
	}
	for host, want := range cases {
		if got := g.hostAllowed(host); got != want {
			t.Errorf("hostAllowed(%q)=%v want %v", host, got, want)
		}
	}
}
