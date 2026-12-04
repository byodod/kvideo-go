package api_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kvideo/internal/api"
	"kvideo/internal/auth"
	"kvideo/internal/config"
	"kvideo/internal/diagnostic"
	"kvideo/internal/health"
	"kvideo/internal/model"
	"kvideo/internal/source"
	"kvideo/internal/stream"
	"kvideo/internal/web"
)

// stubUpstream emulates a MacCMS VOD API plus a small HLS tree.
func stubUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/provide/vod", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		if q.Get("ids") != "" {
			base := "http://" + r.Host
			row := map[string]any{
				"vod_id": q.Get("ids"), "vod_name": "测试片", "vod_pic": "",
				"vod_play_from": "m3u8",
				"vod_play_url":  "第01集$" + base + "/hls/master.m3u8#第02集$" + base + "/hls/media.m3u8",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "list": []any{row}})
			return
		}
		items := []map[string]any{
			{"vod_id": 7, "vod_name": "测试片·" + q.Get("wd"), "vod_remarks": "HD"},
			{"vod_id": 8, "vod_name": "测试片2·" + q.Get("wd")},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "pagecount": 1, "list": items})
	})

	mux.HandleFunc("/hls/master.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprint(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=640x360\nmedia.m3u8\n")
	})
	mux.HandleFunc("/hls/media.m3u8", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nhttp://%s/hls/seg0.ts\n#EXT-X-ENDLIST\n", r.Host)
	})
	mux.HandleFunc("/hls/seg0.ts", func(w http.ResponseWriter, r *http.Request) {
		payload := bytes.Repeat([]byte("TS"), 128*1024)
		for offset := 0; offset < len(payload); offset += 188 {
			payload[offset] = 0x47
		}
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	})

	return httptest.NewServer(mux)
}

type appHarness struct {
	ts      *httptest.Server
	client  *http.Client
	cookie  *http.Cookie
	baseURL string
}

func newHarness(t *testing.T, extraSources ...model.Source) *appHarness {
	t.Helper()
	upstream := stubUpstream(t)
	t.Cleanup(upstream.Close)

	dir := t.TempDir()
	cfg := &config.Config{
		Addr:         "127.0.0.1:0",
		DataDir:      dir,
		Version:      "test",
		SiteName:     "KVideo",
		SiteTitle:    "KVideo Test",
		SiteDesc:     "test",
		AdminPass:    "verify-pass",
		SessionKey:   []byte("0123456789abcdef0123456789abcdef"),
		MediaProxy:   true,
		AllowPrivate: true,
		MediaCacheMB: 8,
		CookieSecure: false,
		Probe: config.ProbeConfig{
			Interval: time.Minute, Timeout: 3 * time.Second,
			Concurrency: 1, Canary: "测试", StreamTTL: time.Minute,
		},
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	sources := []model.Source{
		{ID: "s1", Name: "桩源", BaseURL: upstream.URL, Priority: 1},
	}
	for _, extra := range extraSources {
		extra.BaseURL = upstream.URL
		sources = append(sources, extra)
	}
	store := source.NewStore(filepath.Join(dir, "sources.json"), sources)
	client := source.NewClient()
	scorer := health.NewScorer()
	guard := stream.NewGuard(true, nil)
	proxy := stream.NewProxy(guard, scorer, 8<<20, false, true, log)
	prober := stream.NewProber(guard, 3*time.Second, time.Minute, log)
	am := auth.NewManager(cfg)
	renderer, err := web.New()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}

	errorLog, err := diagnostic.Open(filepath.Join(dir, "error-log.json"))
	if err != nil {
		t.Fatalf("error log: %v", err)
	}
	srv := api.New(cfg, store, client, scorer, am, proxy, prober, renderer, log, errorLog)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	h := &appHarness{ts: ts, client: ts.Client(), baseURL: ts.URL}
	h.login(t, "verify-pass")
	return h
}

func (h *appHarness) login(t *testing.T, password string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"password": password})
	req, _ := http.NewRequest(http.MethodPost, h.baseURL+"/api/auth", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status %d", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.CookieName {
			h.cookie = c
			return
		}
	}
	t.Fatal("login did not set session cookie")
}

func (h *appHarness) get(t *testing.T, path string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.baseURL+path, nil)
	if h.cookie != nil {
		req.AddCookie(h.cookie)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, body
}

func TestEndToEndFlow(t *testing.T) {
	h := newHarness(t)

	// 1) Unauthenticated access is rejected.
	anon := &appHarness{ts: h.ts, client: h.client, baseURL: h.baseURL}
	resp, _ := anon.get(t, "/api/detail?id=7&source=s1")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous detail status=%d want 401", resp.StatusCode)
	}
	for _, path := range []string{"/api/proxy", "/api/iptv/stream"} {
		resp, _ := anon.get(t, path)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous %s status=%d want 401", path, resp.StatusCode)
		}
	}

	// 2) SSE search streams start + videos + complete.
	body, _ := json.Marshal(map[string]any{"query": "测试"})
	req, _ := http.NewRequest(http.MethodPost, h.baseURL+"/api/search/stream", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(h.cookie)
	sresp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	defer sresp.Body.Close()
	if ct := sresp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("search content-type=%q", ct)
	}
	var events []map[string]any
	sc := bufio.NewScanner(sresp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("bad SSE frame: %v", err)
		}
		events = append(events, ev)
	}
	if len(events) < 3 {
		t.Fatalf("expected start/videos/complete, got %d events", len(events))
	}
	if events[0]["type"] != "start" {
		t.Fatalf("first event=%v", events[0]["type"])
	}
	foundVideos := false
	for _, ev := range events {
		if ev["type"] == "videos" {
			foundVideos = true
		}
	}
	if !foundVideos {
		t.Fatal("no videos event received")
	}

	// 3) Detail resolves episodes and playlists.
	resp, dbody := h.get(t, "/api/detail?id=7&source=s1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", resp.StatusCode, dbody)
	}
	var detail struct {
		Success bool `json:"success"`
		Data    struct {
			Episodes  []model.Episode  `json:"episodes"`
			Playlists []model.Playlist `json:"playlists"`
		} `json:"data"`
	}
	if err := json.Unmarshal(dbody, &detail); err != nil {
		t.Fatalf("detail json: %v", err)
	}
	if !detail.Success || len(detail.Data.Episodes) != 2 {
		t.Fatalf("detail payload wrong: %s", dbody)
	}
	resp, dbody = h.get(t, "/api/episode/duration?id=7&source=s1&episode=1")
	if resp.StatusCode != http.StatusOK || !bytes.Contains(dbody, []byte("\"duration\":4")) {
		t.Fatalf("episode duration status=%d body=%s", resp.StatusCode, dbody)
	}
	resp, _ = h.get(t, "/api/play/resolve?id=7&source=s1&episode=4")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("out-of-range episode resolved status=%d", resp.StatusCode)
	}
	resp, _ = h.get(t, "/player?id=7&source=s1&episode=1&t=3")
	if resp.Request.URL.Path != "/play" || resp.Request.URL.Query().Get("t") != "3" {
		t.Fatalf("legacy link lost its target: %s", resp.Request.URL)
	}

	// 4) Resolver races candidates and returns a proxied best URL.
	resp, rbody := h.get(t, "/api/play/resolve?id=7&source=s1&episode=0")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve status=%d body=%s", resp.StatusCode, rbody)
	}
	var resolved struct {
		Best       string                `json:"best"`
		Candidates []model.PlayCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rbody, &resolved); err != nil {
		t.Fatalf("resolve json: %v", err)
	}
	if len(resolved.Candidates) == 0 || resolved.Best == "" {
		t.Fatalf("resolver returned nothing: %s", rbody)
	}
	if !strings.HasPrefix(resolved.Best, "/api/proxy?") {
		t.Fatalf("best url is not proxied: %q", resolved.Best)
	}

	// 5) Proxy rewrites the manifest and caches segments.
	upstreamMaster := resolved.Candidates[0].URL
	if i := strings.Index(upstreamMaster, "?"); i > 0 {
		upstreamMaster = upstreamMaster[:i]
	}
	resp, mbody := h.get(t, "/api/proxy?url="+url.QueryEscape(upstreamMaster)+"&src=s1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy manifest status=%d", resp.StatusCode)
	}
	if !strings.Contains(string(mbody), "/api/proxy?") || !strings.Contains(string(mbody), "src=s1") {
		t.Fatalf("manifest not rewritten: %s", mbody)
	}

	// Follow the rewritten media playlist.
	mediaPath := extractFirstURI(t, string(mbody))
	resp, mediaBody := h.get(t, mediaPath)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(mediaBody), "#EXTM3U") {
		t.Fatalf("media playlist failed: %d %s", resp.StatusCode, mediaBody)
	}
	segPath := extractFirstURI(t, string(mediaBody))
	resp, seg1 := h.get(t, segPath)
	if resp.StatusCode != http.StatusOK || len(seg1) == 0 {
		t.Fatalf("segment failed: %d len=%d", resp.StatusCode, len(seg1))
	}
	if got := resp.Header.Get("X-Cache"); got != "MISS" {
		t.Fatalf("first segment cache=%q want MISS", got)
	}
	resp2, seg2 := h.get(t, segPath)
	if got := resp2.Header.Get("X-Cache"); got != "HIT" {
		t.Fatalf("second segment cache=%q want HIT", got)
	}
	if !bytes.Equal(seg1, seg2) {
		t.Fatal("cached segment differs from origin segment")
	}

	// 6) Stall telemetry demotes the source in the health table.
	stall, _ := json.Marshal(map[string]string{"source": "s1", "url": segPath, "reason": "buffering"})
	sreq, _ := http.NewRequest(http.MethodPost, h.baseURL+"/api/telemetry/stall", bytes.NewReader(stall))
	sreq.Header.Set("Content-Type", "application/json")
	sreq.AddCookie(h.cookie)
	sres, err := h.client.Do(sreq)
	if err != nil {
		t.Fatalf("stall: %v", err)
	}
	sres.Body.Close()

	resp, hbody := h.get(t, "/api/health/sources")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status=%d", resp.StatusCode)
	}
	var healthResp struct {
		Sources []model.Health `json:"sources"`
	}
	if err := json.Unmarshal(hbody, &healthResp); err != nil {
		t.Fatalf("health json: %v", err)
	}
	if len(healthResp.Sources) != 1 {
		t.Fatalf("health entries=%d", len(healthResp.Sources))
	}
	if healthResp.Sources[0].FailStreak == 0 && healthResp.Sources[0].SuccessRate >= 1 {
		t.Fatalf("stall did not affect health: %+v", healthResp.Sources[0])
	}
}

func extractFirstURI(t *testing.T, playlist string) string {
	t.Helper()
	for _, line := range strings.Split(playlist, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return line
	}
	t.Fatalf("no URI found in playlist:\n%s", playlist)
	return ""
}

func TestPlaybackCarriesAllSourcesAndResolvesPickedEpisode(t *testing.T) {
	refs := url.Values{"source": {"s1"}, "id": {"7"}, "episode": {"1"}}
	var sources []model.Source
	for i := range 21 {
		id := fmt.Sprintf("extra-%d", i)
		sources = append(sources, model.Source{ID: id, Name: id})
		refs.Add("alt", id+":7")
	}
	refs.Add("alt", "unconfigured:7")
	refs.Add("alt", "extra-20:7")
	h := newHarness(t, sources...)
	response, body := h.get(t, "/api/play/resolve?"+refs.Encode())
	var resolved struct {
		Sources []struct{ ID string }
	}
	if err := json.Unmarshal(body, &resolved); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(resolved.Sources) != 22 || resolved.Sources[21].ID != "extra-20" {
		t.Fatalf("playback sources status=%d sources=%+v", response.StatusCode, resolved.Sources)
	}
	refs.Set("pick", "extra-20")
	response, body = h.get(t, "/api/play/sources?"+refs.Encode())
	var picked struct{ Candidates []model.PlayCandidate }
	if err := json.Unmarshal(body, &picked); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(picked.Candidates) != 1 || !picked.Candidates[0].Healthy ||
		picked.Candidates[0].Source != "extra-20" || picked.Candidates[0].EpisodeName != "第02集" {
		t.Fatalf("targeted same episode status=%d candidates=%+v", response.StatusCode, picked.Candidates)
	}
	refs.Set("pick", "unconfigured")
	if response, _ := h.get(t, "/api/play/sources?"+refs.Encode()); response.StatusCode != http.StatusNotFound {
		t.Fatalf("unconfigured source status=%d", response.StatusCode)
	}
}

func TestLoginRateLimit(t *testing.T) {
	h := newHarness(t)
	limited := false
	for i := 0; i < 10; i++ {
		body, _ := json.Marshal(map[string]string{"password": "wrong"})
		req, _ := http.NewRequest(http.MethodPost, h.baseURL+"/api/auth", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("login rate limit never triggered")
	}
}

func TestTemplatesRender(t *testing.T) {
	h := newHarness(t)
	pages := map[string]string{
		"/":         "KVideo",
		"/search":   "搜索",
		"/iptv":     "直播",
		"/health":   "健康",
		"/settings": "设置",
	}
	for path, want := range pages {
		resp, body := h.get(t, path)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status=%d", path, resp.StatusCode)
			continue
		}
		if !strings.Contains(string(body), want) {
			t.Errorf("%s missing %q", path, want)
		}
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
