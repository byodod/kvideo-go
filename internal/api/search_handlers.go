package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kvideo/internal/health"
	"kvideo/internal/model"
)

// searchEvent is one SSE frame emitted by /api/search/stream.
type searchEvent struct {
	Type             string            `json:"type"`
	Videos           []model.VideoItem `json:"videos,omitempty"`
	Source           string            `json:"source,omitempty"`
	Latency          int               `json:"latency,omitempty"`
	CompletedSources int               `json:"completedSources,omitempty"`
	TotalSources     int               `json:"totalSources,omitempty"`
	TotalVideosFound int               `json:"totalVideosFound,omitempty"`
	MaxPageCount     int               `json:"maxPageCount,omitempty"`
	Message          string            `json:"message,omitempty"`
}

const (
	maxTotalVideos   = 2000
	maxPagesPerSrc   = 3
	perSourceTimeout = 20 * time.Second
	searchFanout     = 12
)

func (s *Server) handleSearchStream(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query   string   `json:"query"`
		Sources []string `json:"sources"`
		Page    int      `json:"page"`
		Scope   string   `json:"scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "query required")
		return
	}
	if len(query) > 100 {
		query = query[:100]
	}

	// Scope isolation: normal visitors can only ever search normal sources.
	scope := body.Scope
	if !s.premiumAllowed(r) {
		scope = "normal"
	}
	if strings.TrimSpace(scope) == "" {
		scope = "normal"
	}
	var selected []model.Source
	if len(body.Sources) > 0 {
		selected = s.filterSearchSources(r, body.Sources)
	} else {
		selected = s.visibleSources(r, s.store.Enabled())
	}
	selected = filterByScope(selected, scope)
	if len(selected) == 0 {
		writeError(w, http.StatusBadRequest, "no valid sources")
		return
	}
	// Dynamic ordering: healthiest sources first so useful results stream earlier.
	selected = s.scorer.Rank(selected)

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var sendMu sync.Mutex
	send := func(ev searchEvent) {
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	send(searchEvent{Type: "start", TotalSources: len(selected), MaxPageCount: maxPagesPerSrc})

	var completed int32
	var found int32
	sem := make(chan struct{}, searchFanout)
	var wg sync.WaitGroup

	for _, src := range selected {
		select {
		case sem <- struct{}{}:
		case <-r.Context().Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func(src model.Source) {
			defer wg.Done()
			defer func() { <-sem }()

			if r.Context().Err() != nil {
				return
			}

			start := time.Now()
			ctx, cancel := context.WithTimeout(r.Context(), perSourceTimeout)
			defer cancel()

			if !s.scorer.Allow(src.ID) {
				// Circuit open: skip the upstream call and report progress.
				done := atomic.AddInt32(&completed, 1)
				send(searchEvent{Type: "progress", CompletedSources: int(done), TotalSources: len(selected), TotalVideosFound: int(atomic.LoadInt32(&found))})
				return
			}

			res, err := s.client.Search(ctx, src, query, 1)
			latency := time.Since(start)
			if err != nil {
				if r.Context().Err() != nil {
					return
				}
				s.errors.Record("search", "upstream", src.ID, 0)
				s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindSearch, OK: false, Latency: latency, Err: err.Error()})
				done := atomic.AddInt32(&completed, 1)
				s.sendIfOpen(r, send, searchEvent{Type: "progress", CompletedSources: int(done), TotalSources: len(selected), TotalVideosFound: int(atomic.LoadInt32(&found))})
				return
			}
			s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindSearch, OK: true, Latency: latency})

			score := s.scorer.Score(src.ID)
			total := atomic.AddInt32(&found, int32(len(res.Items)))
			annotateSearchItems(res.Items, src.Name, score, latency)
			done := atomic.AddInt32(&completed, 1)
			if len(res.Items) > 0 {
				s.sendIfOpen(r, send, searchEvent{
					Type: "videos", Videos: res.Items, Source: src.ID,
					Latency:          int(latency.Milliseconds()),
					CompletedSources: int(done), TotalSources: len(selected),
					TotalVideosFound: int(total),
				})
			}
			s.sendIfOpen(r, send, searchEvent{Type: "progress", CompletedSources: int(done), TotalSources: len(selected), TotalVideosFound: int(total)})

			// Fetch remaining pages, capped.
			maxPages := res.PageCount
			if maxPages > maxPagesPerSrc {
				maxPages = maxPagesPerSrc
			}
			for pg := 2; pg <= maxPages; pg++ {
				if r.Context().Err() != nil || atomic.LoadInt32(&found) >= maxTotalVideos {
					break
				}
				pctx, pcancel := context.WithTimeout(r.Context(), perSourceTimeout)
				pageRes, perr := s.client.Search(pctx, src, query, pg)
				pcancel()
				if perr != nil {
					break
				}
				annotateSearchItems(pageRes.Items, src.Name, score, latency)
				if len(pageRes.Items) == 0 {
					break
				}
				total = atomic.AddInt32(&found, int32(len(pageRes.Items)))
				s.sendIfOpen(r, send, searchEvent{
					Type: "videos", Videos: pageRes.Items, Source: src.ID,
					Latency:          int(latency.Milliseconds()),
					CompletedSources: int(done), TotalSources: len(selected), TotalVideosFound: int(total),
				})
			}
		}(src)
	}

	wg.Wait()
	s.sendIfOpen(r, send, searchEvent{Type: "complete", TotalVideosFound: int(atomic.LoadInt32(&found)), TotalSources: len(selected), MaxPageCount: maxPagesPerSrc})
}

func annotateSearchItems(items []model.VideoItem, name string, score float64, latency time.Duration) {
	for i := range items {
		item := &items[i]
		item.SourceDisplayName = name
		item.SourceHealthScore = score
		item.Latency = int(latency.Milliseconds())
		work := identifyWork(item.Name, item.Year, item.TypeName)
		item.Work = &work
	}
}

func (s *Server) sendIfOpen(r *http.Request, send func(searchEvent), ev searchEvent) {
	if r.Context().Err() == nil {
		send(ev)
	}
}

func (s *Server) handleDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	sourceID := strings.TrimSpace(r.URL.Query().Get("source"))
	if id == "" || sourceID == "" {
		writeError(w, http.StatusBadRequest, "id and source are required")
		return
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

	cacheKey := sourceID + ":" + id
	if cached, ok := s.detailCache.Get(cacheKey); ok {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": cached, "cached": true})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	start := time.Now()
	detail, err := s.client.Detail(ctx, src, id)
	latency := time.Since(start)
	if err != nil {
		s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: false, Latency: latency, Err: err.Error()})
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "error": err.Error()})
		return
	}
	s.scorer.Record(health.Outcome{SourceID: src.ID, Kind: health.KindDetail, OK: true, Latency: latency})
	s.detailCache.Put(cacheKey, detail)

	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": detail})
}
