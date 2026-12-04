// Package api exposes the JSON/SSE HTTP surface and the server-rendered web UI.
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"kvideo/internal/auth"
	"kvideo/internal/config"
	"kvideo/internal/diagnostic"
	"kvideo/internal/health"
	"kvideo/internal/model"
	"kvideo/internal/source"
	"kvideo/internal/stream"
	"kvideo/internal/web"
)

// Server wires every dependency and owns the HTTP routing table.
type Server struct {
	cfg    *config.Config
	store  *source.Store
	client *source.Client
	scorer *health.Scorer
	check  *health.Prober
	auth   *auth.Manager
	proxy  *stream.Proxy
	prober *stream.Prober
	web    *web.Renderer
	log    *slog.Logger
	errors *diagnostic.Store

	loginLimiter     *auth.Limiter
	searchLimiter    *auth.Limiter
	proxyLimiter     *auth.Limiter
	apiLimiter       *auth.Limiter
	probeLimiter     *auth.Limiter
	iptvProbeLimiter *auth.Limiter
	errorLimiter     *auth.Limiter

	detailCache *ttlCache[*model.VideoDetail]
	doubanCache *ttlCache[[]byte]
}

// New builds the API server.
func New(cfg *config.Config, store *source.Store, client *source.Client, scorer *health.Scorer,
	am *auth.Manager, proxy *stream.Proxy, prober *stream.Prober, renderer *web.Renderer, log *slog.Logger, errorLog *diagnostic.Store) *Server {
	if log == nil {
		log = slog.Default()
	}
	headerResolver := func(srcID string) map[string]string {
		if src, ok := store.Get(srcID); ok && len(src.Headers) > 0 {
			return src.Headers
		}
		return nil
	}
	proxy.SetSourceHeaders(headerResolver)
	prober.SetSourceHeaders(headerResolver)
	prober.SetSkipAds(cfg.SkipAds)
	return &Server{
		cfg: cfg, store: store, client: client, scorer: scorer, auth: am,
		check: health.NewProber(client, scorer, cfg.Probe.Interval, cfg.Probe.Timeout, cfg.Probe.Canary, cfg.Probe.Concurrency, log),
		proxy: proxy, prober: prober, web: renderer, log: log, errors: errorLog,
		loginLimiter:     auth.NewLimiter(0.05, 5),
		searchLimiter:    auth.NewLimiter(0.5, 10),
		proxyLimiter:     auth.NewLimiter(60, 240),
		apiLimiter:       auth.NewLimiter(2, 40),
		probeLimiter:     auth.NewLimiter(6, 60),
		iptvProbeLimiter: auth.NewLimiter(0.2, 5),
		errorLimiter:     auth.NewLimiter(0.5, 10),
		detailCache:      newTTLCache[*model.VideoDetail](5 * time.Minute),
		doubanCache:      newTTLCache[[]byte](45 * time.Minute),
	}
}

// Handler returns the fully wrapped root handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// --- API ---
	mux.HandleFunc("GET /api/auth", s.handleAuthInfo)
	mux.HandleFunc("POST /api/auth", s.loginLimiter.Middleware(s.handleLogin))
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/session", s.handleSession)
	mux.HandleFunc("GET /api/config", s.handleConfig)

	mux.HandleFunc("POST /api/search/stream", s.searchLimiter.Middleware(s.requireAuth(s.handleSearchStream)))
	mux.HandleFunc("GET /api/detail", s.requireAuth(s.handleDetail))

	mux.HandleFunc("GET /api/play/resolve", s.requireAuth(s.handleResolve))
	mux.HandleFunc("GET /api/play/backup", s.requireAuth(s.apiLimiter.Middleware(s.handlePlaybackBackup)))
	mux.HandleFunc("GET /api/play/sources", s.requireAuth(s.apiLimiter.Middleware(s.handlePlaybackSources)))
	mux.HandleFunc("GET /api/play/ready", s.requireAuth(s.probeLimiter.Middleware(s.handlePlayableResult)))
	mux.HandleFunc("GET /api/episode/duration", s.requireAuth(s.probeLimiter.Middleware(s.handleEpisodeDuration)))
	mux.HandleFunc("GET /api/health/sources", s.handleHealth)
	mux.HandleFunc("POST /api/health/probe", s.requireAuth(s.apiLimiter.Middleware(s.handleHealthProbe)))
	mux.HandleFunc("GET /api/probe/stream", s.requireAuth(s.handleProbeStream))

	mux.HandleFunc("GET /api/proxy", s.requireAuth(s.proxyLimiter.Middleware(s.handleProxy)))
	mux.HandleFunc("GET /api/iptv/stream", s.requireAuth(s.proxyLimiter.Middleware(s.handleIPTVStream)))
	mux.HandleFunc("GET /api/iptv", s.requireAuth(s.handleIPTVPlaylist))
	mux.HandleFunc("GET /api/iptv/channels", s.requireAuth(s.handleIPTVChannels))
	mux.HandleFunc("POST /api/iptv/probe", s.requireAuth(s.iptvProbeLimiter.Middleware(s.handleIPTVProbe)))
	mux.HandleFunc("GET /api/danmaku", s.requireAuth(s.handleDanmaku))
	mux.HandleFunc("GET /api/douban/recommend", s.apiLimiter.Middleware(s.handleDoubanRecommend))
	mux.HandleFunc("GET /api/douban/image", s.handleDoubanImage)
	mux.HandleFunc("GET /api/douban/tags", s.apiLimiter.Middleware(s.handleDoubanTags))
	mux.HandleFunc("POST /api/telemetry/stall", s.requireAuth(s.handleStall))
	mux.HandleFunc("POST /api/telemetry/error", s.requireAuth(s.errorLimiter.Middleware(s.handleBrowserError)))
	mux.HandleFunc("GET /api/logs", s.requireAuth(s.handleErrorLog))
	mux.HandleFunc("PUT /api/logs", s.requireAuth(s.handleErrorLog))

	mux.HandleFunc("GET /api/sources", s.requirePermission("source_management", s.handleSourcesList))
	mux.HandleFunc("POST /api/sources", s.requirePermission("source_management", s.handleSourcesUpsert))
	mux.HandleFunc("DELETE /api/sources", s.requirePermission("source_management", s.handleSourcesDelete))
	mux.HandleFunc("POST /api/sources/import", s.requirePermission("source_management", s.handleSourcesImport))
	mux.HandleFunc("GET /api/sources/export", s.requirePermission("source_management", s.handleSourcesExport))
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.cfg.Version, "time": time.Now()})
	})

	// --- Web ---
	mux.HandleFunc("GET /", s.handleHome)
	mux.HandleFunc("GET /search", s.handleSearchPage)
	mux.HandleFunc("GET /detail", s.handleDetailPage)
	mux.HandleFunc("GET /play", s.handlePlayPage)
	mux.HandleFunc("GET /player", redirectPage("/play"))
	mux.HandleFunc("GET /iptv", s.handleIPTVPage)
	mux.HandleFunc("GET /library", s.handleLibraryPage)
	mux.HandleFunc("GET /favorites", redirectPage("/library"))
	mux.HandleFunc("GET /premium", s.handlePremiumPage)
	mux.HandleFunc("GET /settings", s.handleSettingsPage)
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("GET /health", s.handleHealthPage)
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(s.web.Static())))
	// The previous Next.js app registered a service worker on this origin.
	// Serving a self-unregistering stub replaces it and clears its caches so
	// returning visitors do not get stale pages after the cutover.
	mux.HandleFunc("GET /sw.js", s.handleServiceWorker)

	return s.recoverer(s.securityHeaders(s.auth.Middleware(s.logRequests(mux))))
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	if !s.cfg.HasGate() {
		return next
	}
	return s.auth.RequireAuth(next)
}

// requirePermission enforces a permission unless the deployment runs open
// (no password configured), which mirrors the upstream behaviour.
func (s *Server) requirePermission(perm string, next http.HandlerFunc) http.HandlerFunc {
	if !s.cfg.HasGate() {
		return next
	}
	return s.auth.RequirePermission(perm, next)
}

// ---- middleware ----

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.errors.Record("server", "panic", r.Pattern, http.StatusInternalServerError)
				s.log.Error("panic", "err", rec, "path", r.URL.Path, "stack", string(debug.Stack()))
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data: https:; media-src 'self' blob: https: "+
					"http:; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
					"connect-src 'self' https: http:; worker-src 'self' blob:; frame-ancestors 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		// Skip noisy static/segment logs at info level.
		if strings.HasPrefix(r.URL.Path, "/static/") {
			return
		}
		if rec.status >= 500 && r.Context().Err() == nil && r.URL.Path != "/api/logs" {
			s.errors.Record("http", "service_error", r.Pattern, rec.status)
		}
		s.log.Info("http",
			"method", r.Method, "path", r.URL.Path, "status", rec.status,
			"bytes", rec.bytes, "ms", time.Since(start).Milliseconds(),
			"ip", auth.ClientIP(r, s.cfg.TrustProxy))
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) session(r *http.Request) *auth.Session { return s.auth.FromRequest(r) }

func (s *Server) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// cacheStatic keeps UI assets fresh enough for upgrades while avoiding
// redundant re-downloads during a session.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		next.ServeHTTP(w, r)
	})
}

// handleServiceWorker replaces any legacy service worker with a stub that
// clears caches and unregisters itself.
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write([]byte(`self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    try {
      const keys = await caches.keys();
      await Promise.all(keys.map((k) => caches.delete(k)));
    } catch (e) {}
    try { await self.registration.unregister(); } catch (e) {}
  })());
});
`))
}
