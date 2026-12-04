package stream

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProbeReportsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	p := NewProber(NewGuard(true, nil), 2*time.Second, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	res := p.Probe(context.Background(), srv.URL+"/dead.m3u8")
	if res.OK {
		t.Fatalf("404 must not be reported as playable: %+v", res)
	}
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status=%d want 404", res.StatusCode)
	}
	if res.Error == "" {
		t.Fatal("expected an error message")
	}
}

func TestProbeHealthyHLS(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/index.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg0.ts\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/seg0.ts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		data := make([]byte, 256<<10)
		for offset := 0; offset < len(data); offset += 188 {
			data[offset] = 0x47
		}
		_, _ = w.Write(data)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := NewProber(NewGuard(true, nil), 3*time.Second, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	res := p.Probe(context.Background(), srv.URL+"/index.m3u8")
	if !res.OK {
		t.Fatalf("healthy playlist reported as dead: %+v", res)
	}
	if res.DurationS != 4 {
		t.Fatalf("duration=%v want 4", res.DurationS)
	}
	if res.Segments != 1 {
		t.Fatalf("segments=%d want 1", res.Segments)
	}
	if res.Bandwidth <= 0 {
		t.Fatalf("bandwidth=%d want >0", res.Bandwidth)
	}
}

func TestProbeRejectsHTMLAndBrokenHLS(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html><html>播放页</html>")
	})
	mux.HandleFunc("/html.m3u8", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\npage\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/missing.m3u8", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nmissing.ts\n#EXT-X-ENDLIST\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := NewProber(NewGuard(true, nil), 2*time.Second, time.Minute, nil)
	for _, path := range []string{"/page", "/html.m3u8", "/missing.m3u8"} {
		t.Run(path, func(t *testing.T) {
			if result := p.Probe(context.Background(), srv.URL+path); result.OK || result.Error == "" {
				t.Fatalf("invalid media marked playable: %+v", result)
			}
		})
	}
	if duration, direct := p.Duration(context.Background(), srv.URL+"/missing.m3u8", ""); duration != 4 || direct {
		t.Fatalf("duration requires only the VOD manifest; got %v, %v", duration, direct)
	}
}
