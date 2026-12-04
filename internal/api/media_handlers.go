package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"kvideo/internal/health"
	"kvideo/internal/iptv"
)

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.MediaProxy {
		writeError(w, http.StatusForbidden, "media proxy disabled on this deployment")
		return
	}
	if id := r.URL.Query().Get("src"); id != "" {
		if src, ok := s.store.Get(id); !ok || !s.canUseSource(r, src) {
			writeError(w, http.StatusForbidden, "source unavailable")
			return
		}
	}
	s.proxy.Handler()(w, r)
}

func (s *Server) handleIPTVStream(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.MediaProxy {
		writeError(w, http.StatusForbidden, "IPTV relay disabled on this deployment")
		return
	}
	s.proxy.HandlerFor("/api/iptv/stream")(w, r)
}

// handleIPTVPlaylist fetches and returns an M3U playlist so the browser does
// not hit CORS on the provider.
func (s *Server) handleIPTVPlaylist(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeJSON(w, http.StatusOK, map[string]any{"sources": s.cfg.IPTV})
		return
	}
	if s.proxy != nil {
		if _, err := s.proxy.Guard().Validate(raw); err != nil {
			writeError(w, http.StatusForbidden, "playlist url blocked: "+err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	headers := map[string]string{"Referer": originOf(raw)}
	resp, err := s.client.Do(ctx, raw, headers, 15*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to fetch playlist: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}

// handleDanmaku proxies the configured danmaku backend (LogVar compatible API).
func (s *Server) handleDanmaku(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	action := q.Get("action")
	apiURL := strings.TrimSpace(q.Get("apiUrl"))
	if action == "" {
		writeError(w, http.StatusBadRequest, "Missing action parameter")
		return
	}
	base, ok := s.danmakuBase(apiURL)
	if !ok {
		writeError(w, http.StatusBadRequest, "danmaku api not allowed")
		return
	}

	var target string
	switch action {
	case "episode":
		s.handleEpisodeDanmaku(w, r, base)
		return
	case "search":
		kw := strings.TrimSpace(q.Get("keyword"))
		if kw == "" {
			writeError(w, http.StatusBadRequest, "Missing keyword parameter")
			return
		}
		target = base + "/api/v2/search/episodes?anime=" + url.QueryEscape(kw)
	case "comments":
		ep := strings.TrimSpace(q.Get("episodeId"))
		if ep == "" {
			writeError(w, http.StatusBadRequest, "Missing episodeId parameter")
			return
		}
		target = base + "/api/v2/comment/" + url.PathEscape(ep) + "?withRelated=true"
	default:
		writeError(w, http.StatusBadRequest, `Invalid action. Use "episode", "search" or "comments".`)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	resp, err := s.client.Do(ctx, target, map[string]string{"Accept": "application/json", "User-Agent": "KVideo-Go/1.0"}, 15*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Failed to fetch from danmaku API")
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

func (s *Server) danmakuBase(requested string) (string, bool) {
	requested = strings.TrimSpace(requested)
	if requested == "" || requested == "/api/danmaku" {
		if s.cfg.DanmakuAPI == "" {
			return "", false
		}
		return strings.TrimRight(s.cfg.DanmakuAPI, "/"), true
	}
	configured := strings.TrimRight(s.cfg.DanmakuAPI, "/")
	if configured != "" && strings.TrimRight(requested, "/") == configured {
		return configured, true
	}
	return "", false
}

// handleDoubanRecommend proxies 豆瓣 search_subjects and rewrites covers.
func (s *Server) handleDoubanRecommend(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tag := q.Get("tag")
	if tag == "" {
		tag = "热门"
	}
	typ := q.Get("type")
	if typ != "tv" {
		typ = "movie"
	}
	limit := q.Get("page_limit")
	if limit == "" {
		limit = "20"
	}
	start := q.Get("page_start")
	if start == "" {
		start = "0"
	}

	cacheKey := "rec:" + typ + ":" + tag + ":" + start + ":" + limit
	if body, ok := s.doubanCache.Get(cacheKey); ok {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Cache", "HIT")
		_, _ = w.Write(body)
		return
	}

	target := "https://movie.douban.com/j/search_subjects?type=" + typ +
		"&tag=" + url.QueryEscape(tag) + "&sort=recommend&page_limit=" + url.QueryEscape(limit) + "&page_start=" + url.QueryEscape(start)
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	resp, err := s.client.Do(ctx, target, map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36",
		"Referer":    "https://movie.douban.com/",
	}, 12*time.Second)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"subjects": []any{}, "error": "Failed to fetch recommendations"})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	var payload struct {
		Subjects []map[string]any `json:"subjects"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"subjects": []any{}, "error": "bad upstream payload"})
		return
	}
	for _, item := range payload.Subjects {
		if cover, ok := item["cover"].(string); ok && cover != "" {
			item["cover"] = "/api/douban/image?url=" + url.QueryEscape(cover)
		}
	}
	out, _ := json.Marshal(payload)
	s.doubanCache.Put(cacheKey, out)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Cache", "MISS")
	_, _ = w.Write(out)
}

// handleDoubanImage proxies Douban posters through the SSRF guard.
func (s *Server) handleDoubanImage(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		http.Error(w, "url required", http.StatusBadRequest)
		return
	}
	if s.proxy != nil {
		if _, err := s.proxy.Guard().Validate(raw); err != nil {
			http.Error(w, "image url blocked", http.StatusForbidden)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	resp, err := s.client.Do(ctx, raw, map[string]string{"Referer": "https://movie.douban.com/"}, 12*time.Second)
	if err != nil {
		http.Error(w, "fetch failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

// handleDoubanTags returns the curated tag sets used by the home page.
func (s *Server) handleDoubanTags(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"movie": []string{"热门", "最新", "豆瓣高分", "冷门佳片", "华语", "欧美", "韩国", "日本"},
		"tv":    []string{"热门", "最新", "国产剧", "美剧", "日剧", "韩剧", "综艺", "纪录片"},
	})
}

// handleStall records a client-side playback stall so the source is demoted.
func (s *Server) handleStall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string `json:"source"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	reason := body.Reason
	switch reason {
	case "media", "network", "startup", "buffering", "mismatch":
	default:
		reason = "stall"
	}
	if src, ok := s.store.Get(body.Source); ok && s.canUseSource(r, src) {
		s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindStream, OK: false, Err: "client stall: " + reason})
		s.scorer.RecordStream(src.ID, false)
		s.errors.Record("playback", reason, src.ID, 0)
		s.log.Warn("playback stall", "source", src.ID, "reason", reason)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/"
}

// handleIPTVProbe tests a batch of live channel URLs so dead links can be
// marked before the user clicks them.
func (s *Server) handleIPTVProbe(w http.ResponseWriter, r *http.Request) {
	type item struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	var body struct {
		Channels []item `json:"channels"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(body.Channels) == 0 {
		writeError(w, http.StatusBadRequest, "channels required")
		return
	}
	if len(body.Channels) > 200 {
		body.Channels = body.Channels[:200]
	}

	type result struct {
		Name   string  `json:"name"`
		URL    string  `json:"url"`
		OK     bool    `json:"ok"`
		TTFBMS int     `json:"ttfbMs"`
		DurS   float64 `json:"durationS,omitempty"`
		Error  string  `json:"error,omitempty"`
	}
	results := make([]result, len(body.Channels))

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, ch := range body.Channels {
		wg.Add(1)
		go func(i int, ch item) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pctx, pc := context.WithTimeout(ctx, 8*time.Second)
			defer pc()
			probe := s.prober.Probe(pctx, ch.URL)
			results[i] = result{Name: ch.Name, URL: ch.URL, OK: probe.OK, TTFBMS: probe.TTFBMS, DurS: probe.DurationS, Error: probe.Error}
		}(i, ch)
	}
	wg.Wait()

	alive := 0
	for _, x := range results {
		if x.OK {
			alive++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "alive": alive, "total": len(results)})
}

// handleIPTVChannels fetches a playlist and returns normalised channels,
// auto-detecting M3U / TXT / JSON formats.
func (s *Server) handleIPTVChannels(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeJSON(w, http.StatusOK, map[string]any{"sources": s.cfg.IPTV})
		return
	}
	if s.proxy != nil {
		if _, err := s.proxy.Guard().Validate(raw); err != nil {
			writeError(w, http.StatusForbidden, "playlist url blocked: "+err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	resp, err := s.client.Do(ctx, raw, map[string]string{"Referer": originOf(raw)}, 15*time.Second)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to fetch playlist: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed to read playlist")
		return
	}

	channels, format := iptv.Parse(string(body))
	writeJSON(w, http.StatusOK, map[string]any{
		"format": format, "count": len(channels), "channels": channels,
	})
}
