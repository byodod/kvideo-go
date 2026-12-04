package api

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"

	"kvideo/internal/auth"
)

// pageData is the common view model handed to every template.
type pageData struct {
	Title          string
	SiteName       string
	SiteDesc       string
	Version        string
	Page           string
	Query          string
	Authed         bool
	IsAdmin        bool
	HasGate        bool
	HasPremium     bool
	PremiumAllowed bool
	PremiumSources []string
	AssetVer       string
	Session        *auth.Session
	Extra          map[string]string
}

func (s *Server) page(r *http.Request, name, title string) pageData {
	sess := s.session(r)
	return pageData{
		Title:          title,
		SiteName:       s.cfg.SiteName,
		SiteDesc:       s.cfg.SiteDesc,
		Version:        s.cfg.Version,
		Page:           name,
		Authed:         sess != nil,
		IsAdmin:        s.isAdmin(r),
		HasGate:        s.auth.HasAdminGate(),
		HasPremium:     s.auth.HasPremiumGate(),
		PremiumAllowed: s.premiumAllowed(r),
		AssetVer:       s.web.AssetVersion(),
		Session:        sess,
		Extra:          map[string]string{},
	}
}

// gate redirects anonymous visitors to the login page when a password is set.
func (s *Server) gate(w http.ResponseWriter, r *http.Request) bool {
	if !s.auth.HasAdminGate() {
		return true
	}
	if s.session(r) != nil {
		return true
	}
	next := url.QueryEscape(r.URL.RequestURI())
	http.Redirect(w, r, "/login?next="+next, http.StatusFound)
	return false
}

func (s *Server) render(w http.ResponseWriter, page string, data pageData) {
	var buf bytes.Buffer
	if err := s.web.Render(&buf, page, data); err != nil {
		s.log.Error("render failed", "page", page, "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if !s.gate(w, r) {
		return
	}
	s.render(w, "home", s.page(r, "home", s.cfg.SiteTitle))
}

func (s *Server) handleSearchPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := s.page(r, "search", "搜索 · "+s.cfg.SiteName)
	data.Query = q
	s.render(w, "search", data)
}

func (s *Server) handleDetailPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	q := r.URL.Query()
	data := s.page(r, "detail", "详情 · "+s.cfg.SiteName)
	data.Extra["id"] = q.Get("id")
	data.Extra["source"] = q.Get("source")
	data.Extra["title"] = q.Get("title")
	s.render(w, "detail", data)
}

func (s *Server) handlePlayPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	q := r.URL.Query()
	data := s.page(r, "player", "播放 · "+s.cfg.SiteName)
	data.Extra["id"] = q.Get("id")
	data.Extra["source"] = q.Get("source")
	data.Extra["episode"] = q.Get("episode")
	data.Extra["playlist"] = q.Get("pl")
	data.Extra["title"] = q.Get("title")
	s.render(w, "player", data)
}

func redirectPage(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Redirect(w, r, path+"?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		http.Redirect(w, r, path, http.StatusFound)
	}
}

func (s *Server) handleIPTVPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	s.render(w, "iptv", s.page(r, "iptv", "直播 · "+s.cfg.SiteName))
}

func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	if !s.isAdmin(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.render(w, "settings", s.page(r, "settings", "设置 · "+s.cfg.SiteName))
}

func (s *Server) handleHealthPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	s.render(w, "health", s.page(r, "health", "源健康 · "+s.cfg.SiteName))
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, "login", s.page(r, "login", "登录 · "+s.cfg.SiteName))
}

// isAdmin reports whether the caller may manage sources. Open deployments
// (no password) grant everyone admin so the app stays usable.
func (s *Server) isAdmin(r *http.Request) bool {
	if !s.cfg.HasGate() {
		return true
	}
	sess := s.session(r)
	return sess != nil && sess.Can("source_management")
}

func (s *Server) handleLibraryPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	s.render(w, "library", s.page(r, "library", "我的片单 · "+s.cfg.SiteName))
}

func (s *Server) handlePremiumPage(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	data := s.page(r, "premium", "高级专区 · "+s.cfg.SiteName)
	data.PremiumAllowed = s.premiumAllowed(r)
	for _, src := range s.premiumSources() {
		data.PremiumSources = append(data.PremiumSources, src.Name)
	}
	s.render(w, "premium", data)
}
