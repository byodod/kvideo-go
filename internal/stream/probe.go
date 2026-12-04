package stream

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"kvideo/internal/model"
)

// Prober measures real playback quality of media URLs: manifest TTFB, variant
// resolution, first-segment TTFB and throughput.
type Prober struct {
	guard   *Guard
	secure  *http.Client
	timeout time.Duration
	log     *slog.Logger
	skipAds bool

	mu    sync.Mutex
	cache map[string]cachedProbe
	ttl   time.Duration

	srcHeaders func(srcID string) map[string]string
}

type cachedProbe struct {
	res     model.StreamProbe
	expires time.Time
}

// NewProber builds a stream prober.
func NewProber(guard *Guard, timeout time.Duration, ttl time.Duration, log *slog.Logger) *Prober {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if log == nil {
		log = slog.Default()
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 16,
		DisableCompression:  true,
	}
	secure := &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return fmt.Errorf("too many media redirects")
		}
		_, err := guard.Validate(req.URL.String())
		return err
	}}
	return &Prober{
		guard: guard, secure: secure, skipAds: true,
		timeout: timeout, ttl: ttl, log: log, cache: map[string]cachedProbe{},
	}
}

// SetSourceHeaders installs a resolver for per-source request headers, so
// probing uses the same Referer/User-Agent as playback.
func (p *Prober) SetSourceHeaders(f func(srcID string) map[string]string) { p.srcHeaders = f }

func (p *Prober) SetSkipAds(skip bool) { p.skipAds = skip }

func (p *Prober) sourceHeaders(id string) map[string]string {
	if p.srcHeaders == nil || id == "" {
		return nil
	}
	return p.srcHeaders(id)
}

// Probe inspects one media URL (cached briefly).
func (p *Prober) Probe(ctx context.Context, raw string) model.StreamProbe {
	return p.probeCached(ctx, raw, "")
}

// ProbeFor inspects a media URL using the configured headers of one source.
func (p *Prober) ProbeFor(ctx context.Context, raw, srcID string) model.StreamProbe {
	return p.probeCached(ctx, raw, srcID)
}

func (p *Prober) probeCached(ctx context.Context, raw, srcID string) model.StreamProbe {
	key := raw
	if srcID != "" {
		key = srcID + "|" + raw
	}
	p.mu.Lock()
	if c, ok := p.cache[key]; ok && time.Now().Before(c.expires) {
		p.mu.Unlock()
		return c.res
	}
	p.mu.Unlock()

	res := p.probe(ctx, raw, p.sourceHeaders(srcID))
	if ctx.Err() != nil {
		return res
	}
	ttl := p.ttl
	if !res.OK && ttl > 20*time.Second {
		ttl = 20 * time.Second
	}

	p.mu.Lock()
	now := time.Now()
	if len(p.cache) >= 1024 {
		var oldest string
		var expiry time.Time
		for k, c := range p.cache {
			if !now.Before(c.expires) {
				delete(p.cache, k)
			} else if oldest == "" || c.expires.Before(expiry) {
				oldest, expiry = k, c.expires
			}
		}
		if len(p.cache) >= 1024 && oldest != "" {
			delete(p.cache, oldest)
		}
	}
	p.cache[key] = cachedProbe{res: res, expires: now.Add(ttl)}
	p.mu.Unlock()
	return res
}

// applyHeaders overlays per-source headers, skipping hop-by-hop fields.
func applyHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		switch strings.ToLower(k) {
		case "host", "content-length", "range", "connection", "transfer-encoding":
			continue
		}
		req.Header.Set(k, v)
	}
}

// Rank probes URLs with bounded concurrency and returns them best-first.
func (p *Prober) Rank(ctx context.Context, urls []string, concurrency int) []model.StreamProbe {
	if concurrency <= 0 {
		concurrency = 4
	}
	sem := make(chan struct{}, concurrency)
	out := make([]model.StreamProbe, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = p.Probe(ctx, u)
		}(i, u)
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].OK != out[j].OK {
			return out[i].OK
		}
		return out[i].TTFBMS < out[j].TTFBMS
	})
	return out
}

// Candidate is one playable option to race.
type Candidate struct {
	SourceID   string
	SourceName string
	Playlist   string
	Episode    string
	URL        string
}

// RaceResult is the winning candidate plus its probe.
type RaceResult struct {
	Candidate Candidate
	Probe     model.StreamProbe
	All       []model.StreamProbe
	Index     int
}

// Race probes up to n candidates concurrently and returns the first healthy
// one, cancelling the losers. This is the "主动择优" primitive used when
// several sources claim to carry the same episode.
func (p *Prober) Race(ctx context.Context, cands []Candidate, n int) (RaceResult, error) {
	if len(cands) == 0 {
		return RaceResult{}, fmt.Errorf("no candidates")
	}
	if n <= 0 {
		n = 3
	}
	if n > len(cands) {
		n = len(cands)
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type outcome struct {
		idx   int
		probe model.StreamProbe
	}
	ch := make(chan outcome, n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			ch <- outcome{idx: idx, probe: p.probeCached(raceCtx, cands[idx].URL, cands[idx].SourceID)}
		}(i)
	}

	var collected []outcome
	for i := 0; i < n; i++ {
		select {
		case o := <-ch:
			collected = append(collected, o)
			if o.probe.OK {
				cancel()
				all := make([]model.StreamProbe, 0, len(collected))
				for _, c := range collected {
					all = append(all, c.probe)
				}
				return RaceResult{Candidate: cands[o.idx], Probe: o.probe, All: all, Index: o.idx}, nil
			}
		case <-ctx.Done():
			return RaceResult{}, ctx.Err()
		}
	}
	// Nothing healthy: return the least-bad probe for diagnostics.
	best := collected[0]
	for _, c := range collected[1:] {
		if c.probe.TTFBMS < best.probe.TTFBMS {
			best = c
		}
	}
	return RaceResult{Candidate: cands[best.idx], Probe: best.probe}, fmt.Errorf("no healthy candidate")
}
