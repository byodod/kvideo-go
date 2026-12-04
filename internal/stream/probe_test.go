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
		_, _ = w.Write(make([]byte, 256<<10))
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
