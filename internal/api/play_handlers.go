package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"kvideo/internal/health"
	"kvideo/internal/model"
	"kvideo/internal/stream"
)

// handleHealth returns the live source health table.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	list := s.visibleSources(r, s.store.List())
	out := s.scorer.SnapshotAll(list)
	writeJSON(w, http.StatusOK, map[string]any{"sources": out, "count": len(out), "time": time.Now()})
}

// handleProbeStream probes one media URL on demand.
func (s *Server) handleProbeStream(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeError(w, http.StatusBadRequest, "url required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res := s.prober.Probe(ctx, raw)
	writeJSON(w, http.StatusOK, res)
}

// handleResolve returns ranked playable candidates for one episode and races
// the healthiest ones so the player starts on the fastest working line.
func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := strings.TrimSpace(q.Get("id"))
	sourceID := strings.TrimSpace(q.Get("source"))
	epStr := q.Get("episode")
	title := strings.TrimSpace(q.Get("title"))

	if id == "" || sourceID == "" {
		writeError(w, http.StatusBadRequest, "id and source are required")
		return
	}
	episodeIdx := 0
	if epStr != "" {
		if n, err := strconv.Atoi(epStr); err == nil {
			episodeIdx = n
		}
	}

	src, ok := s.store.Get(sourceID)
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown source")
		return
	}
	if !s.canUseSource(r, src) {
		writeError(w, http.StatusForbidden, "premium access required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	detail, err := s.detailFor(ctx, src, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	candidates := s.candidatesFor(src, detail, episodeIdx)

	// Cross-source lookup by title: ask the two healthiest other sources for
	// the same title and append their matching line. This is what makes the
	// resolver able to fall back when one site is broken.
	if title != "" && len(candidates) < 4 {
		alt := s.altSourceCandidates(ctx, r, title, episodeIdx, sourceID, 6-len(candidates))
		candidates = append(candidates, alt...)
	}

	if len(candidates) == 0 {
		writeError(w, http.StatusNotFound, "no playable episode found")
		return
	}

	// Prepend a proxied URL to every candidate.
	for i := range candidates {
		candidates[i].ProxiedURL = proxyURL("/api/proxy", candidates[i].URL, candidates[i].Source, "")
	}

	// Race the top candidates by source health. Probing uses the source's own
	// headers, so a line that needs Referer/Cookie is judged fairly.
	sort.SliceStable(candidates, func(i, j int) bool {
		return s.scorer.Score(candidates[i].Source) > s.scorer.Score(candidates[j].Source)
	})
	raceN := 5
	if len(candidates) < raceN {
		raceN = len(candidates)
	}
	raceCands := make([]stream.Candidate, 0, raceN)
	for _, c := range candidates[:raceN] {
		raceCands = append(raceCands, stream.Candidate{
			SourceID: c.Source, SourceName: c.SourceName, Playlist: c.Playlist,
			Episode: c.EpisodeName, URL: c.URL,
		})
	}

	result, raceErr := s.prober.Race(ctx, raceCands, raceN)
	for i := range candidates {
		candidates[i].Score = s.scorer.Score(candidates[i].Source)
		candidates[i].Healthy = false
	}

	playable := false
	if raceErr == nil && result.Index >= 0 && result.Index < len(candidates) {
		i := result.Index
		candidates[i].TTFBMS = result.Probe.TTFBMS
		candidates[i].Bandwidth = result.Probe.Bandwidth
		candidates[i].Resolution = result.Probe.Resolution
		candidates[i].DurationS = result.Probe.DurationS
		candidates[i].AdBlocks = result.Probe.AdBlocks
		candidates[i].AdSeconds = result.Probe.AdSeconds
		candidates[i].Healthy = true
		candidates[i].Error = ""
		playable = true
		win := candidates[i]
		rest := append(append([]model.PlayCandidate{}, candidates[:i]...), candidates[i+1:]...)
		candidates = append([]model.PlayCandidate{win}, rest...)
	} else {
		// Be honest: nothing responded with playable media.
		failure := "线路不可播"
		if raceErr != nil {
			failure = raceErr.Error()
		}
		for i := 0; i < raceN && i < len(candidates); i++ {
			candidates[i].Healthy = false
			candidates[i].Error = failure
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"detail":     map[string]any{"name": detail.Name, "pic": detail.Pic, "episodes": detail.Episodes, "playlists": detail.Playlists},
		"candidates": candidates,
		"best":       candidates[0].ProxiedURL,
		"playable":   playable,
		"raceError":  errString(raceErr),
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *Server) detailFor(ctx context.Context, src model.Source, id string) (*model.VideoDetail, error) {
	if d, ok := s.detailCache.Get(src.ID + ":" + id); ok {
		return d, nil
	}
	start := time.Now()
	d, err := s.client.Detail(ctx, src, id)
	if err != nil {
		s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: false, Latency: time.Since(start), Err: err.Error()})
		return nil, err
	}
	s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: true, Latency: time.Since(start)})
	s.detailCache.Put(src.ID+":"+id, d)
	return d, nil
}

func (s *Server) candidatesFor(src model.Source, detail *model.VideoDetail, ep int) []model.PlayCandidate {
	var out []model.PlayCandidate
	for _, pl := range detail.Playlists {
		if len(pl.Episodes) == 0 {
			continue
		}
		idx := ep
		if idx < 0 || idx >= len(pl.Episodes) {
			idx = 0
		}
		epis := pl.Episodes[idx]
		if epis.URL == "" {
			continue
		}
		out = append(out, model.PlayCandidate{
			Source: src.ID, SourceName: src.Name, Playlist: pl.Name,
			EpisodeName: epis.Name, URL: epis.URL,
		})
	}
	return out
}

func (s *Server) altSourceCandidates(ctx context.Context, r *http.Request, title string, ep int, excludeID string, limit int) []model.PlayCandidate {
	if limit <= 0 {
		return nil
	}
	sources := s.scorer.Rank(s.store.Enabled())
	var out []model.PlayCandidate
	for _, src := range sources {
		if src.ID == excludeID || len(out) >= limit*2 || !s.canUseSource(r, src) {
			continue
		}
		if !s.scorer.Allow(src.ID) {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		res, err := s.client.Search(cctx, src, title, 1)
		cancel()
		if err != nil || len(res.Items) == 0 {
			continue
		}
		match := pickTitleMatch(res.Items, title)
		if match == "" {
			continue
		}
		dctx, dcancel := context.WithTimeout(ctx, 6*time.Second)
		d, derr := s.client.Detail(dctx, src, match)
		dcancel()
		if derr != nil {
			continue
		}
		out = append(out, s.candidatesFor(src, d, ep)...)
		if len(out) >= limit*2 {
			break
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func pickTitleMatch(items []model.VideoItem, title string) string {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	want := norm(title)
	for _, it := range items {
		if norm(it.Name) == want {
			return it.ID.String()
		}
	}
	// Fallback: prefix match.
	for _, it := range items {
		if strings.HasPrefix(norm(it.Name), want) || strings.HasPrefix(want, norm(it.Name)) {
			return it.ID.String()
		}
	}
	return ""
}

// proxyURL builds a proxied media URL with source attribution.
func proxyURL(path, target, srcID, referer string) string {
	v := url.Values{}
	v.Set("url", target)
	if srcID != "" {
		v.Set("src", srcID)
	}
	if referer != "" {
		v.Set("ref", referer)
	}
	return path + "?" + v.Encode()
}

var _ = json.Marshal




