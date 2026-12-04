package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"kvideo/internal/health"
	"kvideo/internal/model"
	"kvideo/internal/stream"
)

type playSelection struct {
	source   model.Source
	detail   *model.VideoDetail
	episodes []model.Episode
	episode  model.Episode
	playlist int
}

var episodeNumber = regexp.MustCompile("^(?:第|episode|ep|e)?0*([0-9]{1,4})(?:集|期|话|話)?$")

func episodeText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		return unicode.ToLower(r)
	}, s)
}

func sameEpisode(left, right model.Episode) bool {
	a, b := episodeText(left.Name), episodeText(right.Name)
	if left.InferredName || right.InferredName || a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	n, m := episodeNumber.FindStringSubmatch(a), episodeNumber.FindStringSubmatch(b)
	return len(n) == 2 && len(m) == 2 && n[1] == m[1]
}

func findEpisode(reference model.Episode, candidates []model.Episode, sameSource bool) (model.Episode, bool) {
	if sameSource {
		for _, candidate := range candidates {
			if candidate.URL != "" && candidate.URL == reference.URL {
				return candidate, true
			}
		}
	}
	var match model.Episode
	for _, candidate := range candidates {
		if candidate.URL == "" || !sameEpisode(reference, candidate) {
			continue
		}
		if match.URL != "" && candidate.URL != match.URL {
			return model.Episode{}, false
		}
		match = candidate
	}
	return match, match.URL != ""
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	list := s.visibleSources(r, s.store.List())
	out := s.scorer.SnapshotAll(list)
	writeJSON(w, http.StatusOK, map[string]any{"sources": out, "count": len(out), "time": time.Now()})
}

func (s *Server) handleHealthProbe(w http.ResponseWriter, r *http.Request) {
	sources := s.visibleSources(r, s.store.Enabled())
	tested := s.check.Check(r.Context(), sources)
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]int{"tested": tested})
}

func (s *Server) handleProbeStream(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeError(w, http.StatusBadRequest, "url required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.prober.Probe(ctx, raw))
}

func (s *Server) selectEpisode(w http.ResponseWriter, r *http.Request) (playSelection, bool) {
	q := r.URL.Query()
	id, sourceID := strings.TrimSpace(q.Get("id")), strings.TrimSpace(q.Get("source"))
	src, ok := s.store.Get(sourceID)
	if id == "" || !ok || !src.IsEnabled() {
		writeError(w, http.StatusBadRequest, "影片或视频源无效")
		return playSelection{}, false
	}
	if !s.canUseSource(r, src) {
		writeError(w, http.StatusForbidden, "premium access required")
		return playSelection{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	detail, err := s.detailFor(ctx, src, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, "片源详情暂不可用")
		return playSelection{}, false
	}
	eps, playlist, episode := detail.Episodes, -1, 0
	if value := q.Get("pl"); value != "" {
		if playlist, err = strconv.Atoi(value); err != nil || playlist < 0 || playlist >= len(detail.Playlists) {
			writeError(w, http.StatusBadRequest, "无效的线路编号")
			return playSelection{}, false
		}
		eps = detail.Playlists[playlist].Episodes
	}
	if value := q.Get("episode"); value != "" {
		episode, err = strconv.Atoi(value)
	}
	if err != nil || episode < 0 || episode >= len(eps) || eps[episode].URL == "" {
		writeError(w, http.StatusNotFound, "该线路没有这集")
		return playSelection{}, false
	}
	return playSelection{source: src, detail: detail, episodes: eps, episode: eps[episode], playlist: playlist}, true
}

func mediaCandidate(src model.Source, ep model.Episode, label string) model.PlayCandidate {
	u, _ := url.Parse(ep.URL)
	hls := u != nil && strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
	return model.PlayCandidate{
		Source: src.ID, SourceName: src.Name, Playlist: label, EpisodeName: ep.Name,
		URL: ep.URL, ProxiedURL: proxyURL("/api/proxy", ep.URL, src.ID, ""), HLS: hls,
	}
}

func candidatesFor(src model.Source, detail *model.VideoDetail, reference model.Episode, sameSource bool) []model.PlayCandidate {
	seen := make(map[string]bool)
	var out []model.PlayCandidate
	for _, playlist := range detail.Playlists {
		ep, ok := findEpisode(reference, playlist.Episodes, sameSource)
		if !ok || seen[ep.URL] {
			continue
		}
		seen[ep.URL] = true
		out = append(out, mediaCandidate(src, ep, playlist.Name))
	}
	if sameSource && !seen[reference.URL] {
		out = append(out, mediaCandidate(src, reference, "当前线路"))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].HLS && !out[j].HLS })
	return out
}

func (s *Server) verifyCandidates(ctx context.Context, candidates []model.PlayCandidate, limit int) []model.PlayCandidate {
	options := make([]stream.Candidate, 0, min(limit, len(candidates)))
	for _, c := range candidates[:min(limit, len(candidates))] {
		options = append(options, stream.Candidate{SourceID: c.Source, URL: c.URL})
	}
	result, err := s.prober.Race(ctx, options, len(options))
	if err != nil {
		return candidates
	}
	win, p := candidates[result.Index], result.Probe
	win.Healthy, win.HLS = true, p.HLS
	win.TTFBMS, win.Bandwidth, win.Resolution = p.TTFBMS, p.Bandwidth, p.Resolution
	win.DurationS, win.AdBlocks, win.AdSeconds = p.DurationS, p.AdBlocks, p.AdSeconds
	win.Score = s.scorer.Score(win.Source)
	return append([]model.PlayCandidate{win}, slices.Delete(candidates, result.Index, result.Index+1)...)
}

func playable(candidates []model.PlayCandidate) bool {
	return len(candidates) > 0 && candidates[0].Healthy
}

func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	candidates := s.verifyCandidates(ctx, candidatesFor(selection.source, selection.detail, selection.episode, true), 5)
	cancel()
	if !playable(candidates) {
		if backup, ok := s.findBackup(r, selection); ok {
			candidates = append([]model.PlayCandidate{backup}, candidates...)
		}
	}
	var best, raceError string
	if playable(candidates) {
		best = candidates[0].ProxiedURL
	} else {
		raceError = "当前分集没有通过媒体验证的线路"
		if r.Context().Err() == nil {
			s.errors.Record("playback", "no_source", selection.source.ID, 0)
		}
	}
	sources := []playbackSource{{ID: selection.source.ID, Name: selection.source.Name}}
	for _, option := range s.aggregateOptions(r, selection.source.ID, nil) {
		sources = append(sources, playbackSource{ID: option.source.ID, Name: option.source.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true, "playable": playable(candidates), "candidates": candidates, "best": best, "raceError": raceError,
		"sources": sources,
		"detail":  map[string]any{"name": selection.detail.Name, "pic": selection.detail.Pic, "episodes": selection.episodes, "playlists": selection.detail.Playlists},
	})
}

func (s *Server) handlePlaybackBackup(w http.ResponseWriter, r *http.Request) {
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	backup, found := s.findBackup(r, selection)
	writeJSON(w, http.StatusOK, map[string]any{"playable": found, "candidate": backup})
}

type backupOption struct {
	source model.Source
	id     string
}

type playbackSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) aggregateOptions(r *http.Request, primary string, excluded []string) []backupOption {
	seen := make(map[string]bool)
	var options []backupOption
	for _, ref := range r.URL.Query()["alt"] {
		sourceID, id, ok := strings.Cut(ref, ":")
		if !ok || id == "" || len(id) > 128 || sourceID == primary || seen[sourceID] || slices.Contains(excluded, sourceID) {
			continue
		}
		src, ok := s.store.Get(sourceID)
		if !ok || !src.IsEnabled() || !s.canUseSource(r, src) {
			continue
		}
		seen[sourceID] = true
		options = append(options, backupOption{source: src, id: id})
	}
	return options
}

func (s *Server) handlePlaybackSources(w http.ResponseWriter, r *http.Request) {
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "private, no-store")
	options := s.aggregateOptions(r, selection.source.ID, nil)
	if pick := r.URL.Query().Get("pick"); pick != "" {
		index := slices.IndexFunc(options, func(option backupOption) bool { return option.source.ID == pick })
		if index < 0 {
			writeError(w, http.StatusNotFound, "该片源不在当前作品的聚合列表中")
			return
		}
		option := options[index]
		var candidates []model.PlayCandidate
		if !selection.episode.InferredName {
			var err error
			candidates, err = s.candidatesFromDetail(ctx, option.source, option.id, selection)
			if err != nil {
				writeError(w, http.StatusBadGateway, "片源详情暂不可用")
				return
			}
		}
		candidates = s.verifyCandidates(ctx, candidates, 2)
		writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
		return
	}
	candidates := []model.PlayCandidate{}
	if !selection.episode.InferredName {
		candidates = s.collectBackups(ctx, selection, options, nil, false)
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}

func (s *Server) findBackup(r *http.Request, selection playSelection) (model.PlayCandidate, bool) {
	if selection.episode.InferredName {
		return model.PlayCandidate{}, false
	}
	query := r.URL.Query()
	excluded := strings.Split(query.Get("exclude"), ",")
	var otherLines []model.PlayCandidate
	if tried := query["skipUrl"]; len(tried) > 0 && !slices.Contains(excluded, selection.source.ID) {
		otherLines = slices.DeleteFunc(candidatesFor(selection.source, selection.detail, selection.episode, true), func(c model.PlayCandidate) bool {
			return slices.Contains(tried, c.URL)
		})
	}
	options := s.aggregateOptions(r, selection.source.ID, excluded)
	hints := len(options)
	seen := make(map[string]bool, hints)
	for _, option := range options {
		seen[option.source.ID] = true
	}
	for _, candidate := range s.scorer.Rank(s.visibleSources(r, s.store.Enabled())) {
		if candidate.ID == selection.source.ID || seen[candidate.ID] || slices.Contains(excluded, candidate.ID) || !s.scorer.Allow(candidate.ID) {
			continue
		}
		options = append(options, backupOption{source: candidate})
		if len(options) == hints+18 {
			break
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	winners := s.collectBackups(ctx, selection, options, otherLines, true)
	if len(winners) == 0 {
		return model.PlayCandidate{}, false
	}
	return winners[0], true
}

func (s *Server) collectBackups(ctx context.Context, selection playSelection, options []backupOption, otherLines []model.PlayCandidate, firstOnly bool) []model.PlayCandidate {
	work := make(chan backupOption, len(options))
	for _, option := range options {
		work <- option
	}
	close(work)
	found := make(chan model.PlayCandidate, len(options)+1)
	var workers sync.WaitGroup
	workerLimit := 4
	if firstOnly {
		workerLimit = 6
	}
	if len(otherLines) > 0 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if lines := s.verifyCandidates(ctx, otherLines, 3); playable(lines) {
				found <- lines[0]
			}
		}()
	}
	for i := 0; i < min(workerLimit, len(options)); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for option := range work {
				if ctx.Err() != nil {
					return
				}
				if c := s.backupFrom(ctx, option, selection); c.Healthy {
					found <- c
					if firstOnly {
						return
					}
				}
			}
		}()
	}
	go func() {
		workers.Wait()
		close(found)
	}()
	winners := []model.PlayCandidate{}
	for {
		select {
		case candidate, ok := <-found:
			if !ok {
				return winners
			}
			winners = append(winners, candidate)
			if firstOnly {
				return winners
			}
		case <-ctx.Done():
			return winners
		}
	}
}

func (s *Server) backupFrom(ctx context.Context, option backupOption, selection playSelection) model.PlayCandidate {
	if option.id != "" {
		return s.backupForDetail(ctx, option.source, option.id, selection)
	}
	result, err := s.client.Search(ctx, option.source, selection.detail.Name, 1)
	if err != nil {
		return model.PlayCandidate{}
	}
	ref := identifyWork(selection.detail.Name, selection.detail.Year, selection.detail.TypeName)
	for _, item := range result.Items {
		if !compatibleWorks(ref, identifyWork(item.Name, item.Year, item.TypeName)) {
			continue
		}
		if c := s.backupForDetail(ctx, option.source, item.ID.String(), selection); c.Healthy {
			return c
		}
	}
	return model.PlayCandidate{}
}

func (s *Server) candidatesFromDetail(ctx context.Context, source model.Source, id string, selection playSelection) ([]model.PlayCandidate, error) {
	detail, err := s.detailFor(ctx, source, id)
	if err != nil || !sameWork(selection.detail, detail) {
		return nil, err
	}
	return candidatesFor(source, detail, selection.episode, false), nil
}

func (s *Server) backupForDetail(ctx context.Context, source model.Source, id string, selection playSelection) model.PlayCandidate {
	options, _ := s.candidatesFromDetail(ctx, source, id, selection)
	options = slices.DeleteFunc(options, func(c model.PlayCandidate) bool { return c.URL == selection.episode.URL })
	if matches := s.verifyCandidates(ctx, options, 2); playable(matches) {
		return matches[0]
	}
	return model.PlayCandidate{}
}

func (s *Server) handlePlayableResult(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out := s.verifyCandidates(ctx, candidatesFor(selection.source, selection.detail, selection.episode, true), 3)
	writeJSON(w, http.StatusOK, map[string]any{"playable": playable(out), "startupMs": time.Since(started).Milliseconds()})
}

func (s *Server) handleEpisodeDuration(w http.ResponseWriter, r *http.Request) {
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	options := candidatesFor(selection.source, selection.detail, selection.episode, true)
	out := map[string]any{"duration": nil}
	for _, c := range options[:min(len(options), 2)] {
		duration, direct := s.prober.Duration(ctx, c.URL, c.Source)
		if duration > 0 {
			out["duration"] = duration
			break
		}
		if direct {
			out["mediaUrl"] = c.ProxiedURL
			break
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) detailFor(ctx context.Context, src model.Source, id string) (*model.VideoDetail, error) {
	if d, ok := s.detailCache.Get(src.ID + ":" + id); ok {
		return d, nil
	}
	start := time.Now()
	d, err := s.client.Detail(ctx, src, id)
	if err != nil {
		if ctx.Err() == nil {
			s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: false, Latency: time.Since(start), Err: err.Error()})
		}
		return nil, err
	}
	s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: true, Latency: time.Since(start)})
	s.detailCache.Put(src.ID+":"+id, d)
	return d, nil
}

func proxyURL(path, target, srcID, referer string) string {
	v := url.Values{"url": {target}}
	if srcID != "" {
		v.Set("src", srcID)
	}
	if referer != "" {
		v.Set("ref", referer)
	}
	return fmt.Sprintf("%s?%s", path, v.Encode())
}
