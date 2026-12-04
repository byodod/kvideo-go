package stream

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"kvideo/internal/health"
)

const (
	maxManifestSize = 4 << 20
	segmentCacheTTL = 10 * time.Minute
	defaultUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// Proxy is the media relay: it validates targets (SSRF guard), rewrites HLS
// manifests so every child URI keeps flowing through us, forwards Range
// requests, caches small segments and reports stream-level health.
type Proxy struct {
	guard    *Guard
	secure   *http.Client
	relax    *http.Client
	cache    *Cache
	scorer   *health.Scorer
	log      *slog.Logger
	prefetch bool
	skipAds  bool

	srcHeaders func(srcID string) map[string]string

	mu      sync.Mutex
	relaxed map[string]bool
	cacheOn bool
}

// NewProxy builds a relay.
func NewProxy(guard *Guard, scorer *health.Scorer, cacheBytes int64, prefetch, skipAds bool, log *slog.Logger) *Proxy {
	if log == nil {
		log = slog.Default()
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true, // media is already compressed
	}
	trRelax := tr.Clone()
	trRelax.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec

	p := &Proxy{
		guard:    guard,
		secure:   &http.Client{Transport: tr},
		relax:    &http.Client{Transport: trRelax},
		scorer:   scorer,
		log:      log,
		prefetch: prefetch,
		skipAds:  skipAds,
		relaxed:  map[string]bool{},
	}
	if cacheBytes > 0 {
		p.cache = NewCache(cacheBytes, segmentCacheTTL)
	}
	return p
}

// SetSourceHeaders installs a resolver for per-source request headers
// (Referer / User-Agent / Cookie...) used when fetching media.
func (p *Proxy) SetSourceHeaders(f func(srcID string) map[string]string) { p.srcHeaders = f }

// Guard exposes the SSRF guard so other handlers (IPTV, image proxy) can
// validate user-supplied URLs with the same policy.
func (p *Proxy) Guard() *Guard { return p.guard }

// Handler serves GET /api/proxy?url=&src=&ref=&ua=.
func (p *Proxy) Handler() http.HandlerFunc { return p.HandlerFor("/api/proxy") }

// HandlerFor serves the relay with a custom rewrite base path.
func (p *Proxy) HandlerFor(rewritePath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			writeCORS(w)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		raw := r.URL.Query().Get("url")
		srcID := r.URL.Query().Get("src")
		referer := r.URL.Query().Get("ref")
		ua := r.URL.Query().Get("ua")

		target, err := p.guard.Validate(raw)
		if err != nil {
			p.fail(srcID, err)
			status := http.StatusBadRequest
			if errors.Is(err, ErrBlocked) {
				status = http.StatusForbidden
			}
			writeJSONError(w, status, err.Error())
			return
		}

		// Cache hit for plain segment GETs.
		cacheKey := target.String()
		if r.Header.Get("Range") == "" {
			if data, ctype, ok := p.cache.Get(cacheKey); ok {
				writeCORS(w)
				w.Header().Set("Content-Type", ctype)
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Header().Set("X-Cache", "HIT")
				if r.Method != http.MethodHead {
					_, _ = w.Write(data)
				}
				return
			}
		}

		extra := map[string]string{}
		if p.srcHeaders != nil && srcID != "" {
			extra = p.srcHeaders(srcID)
		}
		start := time.Now()
		resp, finalURL, err := p.fetch(r.Context(), target, r.Header.Get("Range"), chooseUA(ua), referer, extra)
		if err != nil {
			p.fail(srcID, err)
			writeJSONError(w, http.StatusBadGateway, "upstream fetch failed: "+err.Error())
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 400 {
			p.fail(srcID, fmt.Errorf("upstream HTTP %d", resp.StatusCode))
			// Pass through auth/geo errors verbatim so the player can react.
			writeCORS(w)
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, io.LimitReader(resp.Body, 64<<10))
			return
		}

		ctype := resp.Header.Get("Content-Type")
		isPlaylist := strings.Contains(strings.ToLower(ctype), "mpegurl") ||
			strings.HasSuffix(strings.ToLower(target.Path), ".m3u8") ||
			strings.HasSuffix(strings.ToLower(target.Path), ".m3u")

		if isPlaylist {
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize))
			if err != nil {
				p.fail(srcID, err)
				writeJSONError(w, http.StatusBadGateway, "read manifest failed")
				return
			}
			if isM3U8(body) {
				text := string(body)
				if p.skipAds && !strings.Contains(finalURL.RawQuery, "noskip=1") {
					stripped, adInfo := DetectAdsAndStrip(text)
					if adInfo.Detected {
						text = stripped
						w.Header().Set("X-Ad-Blocks", strconv.Itoa(adInfo.Blocks))
						w.Header().Set("X-Ad-Removed", strconv.FormatFloat(adInfo.RemovedSeconds, 'f', 1, 64))
						p.log.Debug("ads stripped", "url", finalURL.Redacted(), "blocks", adInfo.Blocks, "seconds", adInfo.RemovedSeconds)
					}
				}
				out := RewritePlaylist(text, finalURL.String(), rewritePath, srcID, referer, ua)
				p.ok(srcID, time.Since(start))
				writeCORS(w)
				w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("X-Manifest", "rewritten")
				_, _ = io.WriteString(w, out)
				if p.prefetch {
					p.prefetchSegments(finalURL, srcID, referer, ua)
				}
				return
			}
			err = fmt.Errorf("upstream returned an invalid HLS playlist")
			p.fail(srcID, err)
			writeJSONError(w, http.StatusBadGateway, err.Error())
			return
		}

		if strings.Contains(strings.ToLower(ctype), "text/html") {
			err = fmt.Errorf("upstream returned a web page instead of media")
			p.fail(srcID, err)
			writeJSONError(w, http.StatusBadGateway, err.Error())
			return
		}

		// Media segment / key: stream through, optionally caching whole segments.
		status := resp.StatusCode
		if status == http.StatusOK && r.Header.Get("Range") == "" && resp.ContentLength > 0 && resp.ContentLength < 4<<20 {
			data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			if err != nil {
				p.fail(srcID, err)
				writeJSONError(w, http.StatusBadGateway, "read segment failed")
				return
			}
			p.cache.Put(cacheKey, data, ctype)
			p.ok(srcID, time.Since(start))
			writeCORS(w)
			w.Header().Set("Content-Type", ctypeOrDefault(ctype))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Cache-Control", "private, max-age=300")
			w.Header().Set("X-Cache", "MISS")
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}

		p.ok(srcID, time.Since(start))
		writeCORS(w)
		copyHeader(w.Header(), resp.Header, "Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag")
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			buf := make([]byte, 64<<10)
			_, _ = io.CopyBuffer(w, resp.Body, buf)
		}
	}
}

// fetch performs a GET following redirects while re-validating every hop.
func (p *Proxy) fetch(ctx context.Context, u *url.URL, rangeHeader, ua, referer string, extra map[string]string) (*http.Response, *url.URL, error) {
	current := u
	for hop := 0; hop < 6; hop++ {
		reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, current.String(), nil)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "*/*")
		if referer != "" {
			req.Header.Set("Referer", referer)
		} else {
			req.Header.Set("Referer", current.Scheme+"://"+current.Host+"/")
		}
		for k, v := range extra {
			switch strings.ToLower(k) {
			case "host", "content-length", "range", "connection", "transfer-encoding":
				continue
			}
			req.Header.Set(k, v)
		}
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}

		client := p.clientFor(current.Host)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			if isCertErr(err) && !p.isRelaxed(current.Host) {
				p.markRelaxed(current.Host)
				continue
			}
			return nil, nil, err
		}

		// Manual redirect handling with re-validation.
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			cancel()
			if loc == "" {
				return nil, nil, errors.New("redirect without location")
			}
			next, err := current.Parse(loc)
			if err != nil {
				return nil, nil, err
			}
			if _, err := p.guard.Validate(next.String()); err != nil {
				return nil, nil, fmt.Errorf("redirect blocked: %w", err)
			}
			current = next
			continue
		}

		resp.Body = &cancelCloser{ReadCloser: resp.Body, cancel: cancel}
		return resp, current, nil
	}
	return nil, nil, errors.New("too many redirects")
}

type cancelCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (p *Proxy) clientFor(host string) *http.Client {
	p.mu.Lock()
	relax := p.relaxed[host]
	p.mu.Unlock()
	if relax {
		return p.relax
	}
	return p.secure
}

func (p *Proxy) markRelaxed(host string) {
	p.mu.Lock()
	p.relaxed[host] = true
	p.mu.Unlock()
}

func (p *Proxy) isRelaxed(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.relaxed[host]
}

func (p *Proxy) ok(srcID string, d time.Duration) {
	if p.scorer != nil && srcID != "" {
		p.scorer.Record(health.Outcome{SourceID: srcID, Kind: health.KindStream, OK: true, Latency: d})
		p.scorer.RecordStream(srcID, true)
	}
}

func (p *Proxy) fail(srcID string, err error) {
	if p.scorer != nil && srcID != "" {
		p.scorer.Record(health.Outcome{SourceID: srcID, Kind: health.KindStream, OK: false, Err: err.Error()})
		p.scorer.RecordStream(srcID, false)
	}
}

func (p *Proxy) prefetchSegments(manifestURL *url.URL, srcID, referer, ua string) {
	// Warm the connection by fetching the first segment's head; bounded to one
	// request per manifest and cancelled after 6 seconds.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL.String(), nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Range", "bytes=0-65535")
		resp, err := p.clientFor(manifestURL.Host).Do(req)
		if err != nil {
			return
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
	}()
}

// RewritePlaylist resolves every URI in an HLS playlist against base and
// routes it back through proxyPath.
func RewritePlaylist(body, baseURL, proxyPath, srcID, referer, ua string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return body
	}
	wrap := func(ref string) string {
		abs := ref
		if u, err := base.Parse(ref); err == nil {
			abs = u.String()
		}
		q := url.Values{}
		q.Set("url", abs)
		if srcID != "" {
			q.Set("src", srcID)
		}
		if referer != "" {
			q.Set("ref", referer)
		}
		if ua != "" && ua != defaultUA {
			q.Set("ua", ua)
		}
		return proxyPath + "?" + q.Encode()
	}

	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if idx := strings.Index(line, `URI="`); idx >= 0 {
				rest := line[idx+len(`URI="`):]
				if end := strings.IndexByte(rest, '"'); end >= 0 {
					uri := rest[:end]
					if !strings.Contains(uri, "/api/proxy") {
						lines[i] = line[:idx] + `URI="` + wrap(uri) + `"` + rest[end+1:]
					}
				}
			}
			continue
		}
		if strings.Contains(line, "/api/proxy") {
			continue
		}
		lines[i] = wrap(line)
	}
	return strings.Join(lines, "\n")
}

func isM3U8(body []byte) bool {
	s := strings.TrimSpace(string(body[:min(len(body), 512)]))
	return strings.HasPrefix(s, "#EXTM3U") || strings.HasPrefix(s, "#EXT-X-")
}

func chooseUA(custom string) string {
	custom = strings.TrimSpace(custom)
	if custom != "" && len(custom) <= 256 {
		return custom
	}
	return defaultUA
}

func ctypeOrDefault(ct string) string {
	if ct == "" {
		return "application/octet-stream"
	}
	return ct
}

func copyHeader(dst, src http.Header, keys ...string) {
	for _, k := range keys {
		if v := src.Get(k); v != "" {
			dst.Set(k, v)
		}
	}
}

func writeCORS(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Range, Content-Type")
	h.Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges, X-Cache")
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":`+strconv.Quote(msg)+`}`)
}

func isCertErr(err error) bool {
	s := err.Error()
	return strings.Contains(s, "certificate") || strings.Contains(s, "x509")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
