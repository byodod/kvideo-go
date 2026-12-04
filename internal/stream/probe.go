package stream

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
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
	relax   *http.Client
	timeout time.Duration
	log     *slog.Logger

	mu    sync.Mutex
	cache map[string]cachedProbe
	ttl   time.Duration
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
	mk := func(insecure bool) *http.Client {
		tr := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 16,
			DisableCompression:  true,
		}
		if insecure {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
		}
		return &http.Client{Transport: tr}
	}
	return &Prober{
		guard: guard, secure: mk(false), relax: mk(true),
		timeout: timeout, ttl: ttl, log: log, cache: map[string]cachedProbe{},
	}
}

// Probe inspects one media URL (cached briefly).
func (p *Prober) Probe(ctx context.Context, raw string) model.StreamProbe {
	p.mu.Lock()
	if c, ok := p.cache[raw]; ok && time.Now().Before(c.expires) {
		p.mu.Unlock()
		return c.res
	}
	p.mu.Unlock()

	res := p.probe(ctx, raw)

	p.mu.Lock()
	p.cache[raw] = cachedProbe{res: res, expires: time.Now().Add(p.ttl)}
	p.mu.Unlock()
	return res
}

func (p *Prober) probe(ctx context.Context, raw string) model.StreamProbe {
	res := model.StreamProbe{URL: raw, CheckedAt: time.Now()}

	u, err := p.guard.Validate(raw)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	pctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	start := time.Now()
	body, ttfb, status, err := p.get(pctx, u, "")
	res.TTFBMS = int(ttfb.Milliseconds())
	res.StatusCode = status
	if err != nil {
		res.Error = err.Error()
		res.TotalMS = int(time.Since(start).Milliseconds())
		return res
	}
	if status >= 400 {
		res.Error = fmt.Sprintf("HTTP %d", status)
		res.TotalMS = int(time.Since(start).Milliseconds())
		return res
	}

	trimmed := strings.TrimSpace(string(body))
	if !strings.HasPrefix(trimmed, "#EXTM3U") && !strings.HasPrefix(trimmed, "#EXT-X-") {
		// Not HLS: a direct media file. TTFB is the only reliable signal.
		direct := *u
		return p.probeDirect(pctx, &res, direct, start, ttfb)
	}

	m := ParseManifest(trimmed)
	res.Segments = len(m.Segments)
	res.Encrypted = m.Encrypted
	res.OK = true

	mediaURL := *u
	mediaBody := trimmed
	if m.Master && len(m.Variants) > 0 {
		res.Variants = len(m.Variants)
		res.Resolution = m.Resolution()
		best := m.BestVariant(1080)
		if best != nil {
			vu, err := u.Parse(best.URI)
			if err == nil {
				if vbody, vttfb, vstatus, verr := p.get(pctx, vu, ""); verr == nil && vstatus == 200 {
					_ = vttfb
					mediaURL = *vu
					mediaBody = strings.TrimSpace(string(vbody))
					mm := ParseManifest(mediaBody)
					if len(mm.Segments) > 0 {
						m = mm
						res.Segments = len(mm.Segments)
						if mm.Resolution() != "" {
							res.Resolution = mm.Resolution()
						}
					}
				}
			}
		}
	}

	if len(m.Segments) > 0 {
		segRef := m.Segments[0]
		segURL, err := mediaURL.Parse(segRef)
		if err == nil {
			n, segTTFB, _, err := p.getBounded(pctx, segURL, "bytes=0-262143", 256<<10)
			if err == nil && n > 0 {
				elapsed := time.Since(start)
				res.Bandwidth = int64(float64(n) / elapsed.Seconds())
				_ = segTTFB
			}
		}
	}

	// Duration and advertising analysis for VOD media playlists.
	if m.EndList {
		var total float64
		for _, d := range m.Durations {
			total += d
		}
		res.DurationS = math.Round(total*10) / 10
		if _, adInfo := DetectAdsAndStrip(mediaBody); adInfo.Detected {
			res.AdBlocks = adInfo.Blocks
			res.AdSeconds = adInfo.RemovedSeconds
		}
	}

	res.TotalMS = int(time.Since(start).Milliseconds())
	if res.Bandwidth <= 0 && res.TTFBMS > 0 {
		res.Bandwidth = 1
	}
	return res
}

func (p *Prober) probeDirect(ctx context.Context, res *model.StreamProbe, u url.URL, start time.Time, ttfb time.Duration) model.StreamProbe {
	n, _, status, err := p.getBounded(ctx, &u, "bytes=0-262143", 256<<10)
	if err != nil {
		// Some origins reject Range on HEAD-ish probes; still report TTFB.
		res.OK = ttfb > 0
		res.StatusCode = status
		res.TotalMS = int(time.Since(start).Milliseconds())
		if n == 0 && ttfb == 0 {
			res.Error = err.Error()
		}
		return *res
	}
	if status < 200 || status >= 400 {
		res.OK = false
		res.StatusCode = status
		res.Error = fmt.Sprintf("HTTP %d", status)
		res.TotalMS = int(time.Since(start).Milliseconds())
		return *res
	}
	res.OK = true
	res.StatusCode = status
	elapsed := time.Since(start)
	if elapsed > 0 {
		res.Bandwidth = int64(float64(n) / elapsed.Seconds())
	}
	res.TotalMS = int(elapsed.Milliseconds())
	return *res
}

func (p *Prober) get(ctx context.Context, u *url.URL, rangeHeader string) ([]byte, time.Duration, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set("User-Agent", defaultUA)
	req.Header.Set("Accept", "*/*")
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	start := time.Now()
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, 0, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	ttfb := time.Since(start)
	if err != nil {
		return nil, ttfb, resp.StatusCode, err
	}
	return body, ttfb, resp.StatusCode, nil
}

func (p *Prober) getBounded(ctx context.Context, u *url.URL, rangeHeader string, limit int64) (int64, time.Duration, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, 0, 0, err
	}
	req.Header.Set("User-Agent", defaultUA)
	req.Header.Set("Accept", "*/*")
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	start := time.Now()
	resp, err := p.client().Do(req)
	if err != nil {
		return 0, 0, 0, err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, limit))
	ttfb := time.Since(start)
	return n, ttfb, resp.StatusCode, err
}

func (p *Prober) client() *http.Client { return p.secure }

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
		idx  int
		probe model.StreamProbe
	}
	ch := make(chan outcome, n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			ch <- outcome{idx: idx, probe: p.probe(raceCtx, cands[idx].URL)}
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


