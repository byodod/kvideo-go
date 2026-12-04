package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"kvideo/internal/auth"
)

func (s *Server) handleAuthInfo(w http.ResponseWriter, r *http.Request) {
	sess := s.session(r)
	resp := map[string]any{
		"hasAuth":            s.auth.HasAdminGate(),
		"hasPremiumAuth":     s.auth.HasPremiumGate(),
		"loginMode":          loginMode(s.auth.HasAdminGate()),
		"persistSession":     true,
		"subscriptionSources": strings.Join(s.sourceSubscriptionURLs(), ","),
		"iptvSources":        strings.Join(s.cfg.IPTV, ","),
		"mergeSources":       "",
		"danmakuApiUrl":      "/api/danmaku",
		"authenticated":      sess != nil,
		"siteName":           s.cfg.SiteName,
		"siteTitle":          s.cfg.SiteTitle,
	}
	if sess != nil {
		resp["session"] = publicSession(sess)
	}
	writeJSON(w, http.StatusOK, resp)
}

func loginMode(gated bool) string {
	if gated {
		return "legacy_password"
	}
	return "open"
}

func publicSession(s *auth.Session) map[string]any {
	return map[string]any{
		"accountId": s.AccountID, "username": s.Username, "name": s.Name,
		"role": s.Role, "mode": s.Mode, "permissions": s.Permissions,
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
		Kind     string `json:"kind"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request")
		return
	}
	if strings.TrimSpace(body.Password) == "" {
		writeError(w, http.StatusBadRequest, "Password required")
		return
	}
	sess, ok := s.auth.Authenticate(body.Password, body.Kind)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"valid": false, "message": "密码错误"})
		return
	}
	value, err := s.auth.Sign(sess)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session error")
		return
	}
	s.auth.SetCookie(w, value)
	writeJSON(w, http.StatusOK, map[string]any{
		"valid": true, "session": publicSession(sess),
		"hasAuth": s.auth.HasAdminGate(), "hasPremiumAuth": s.auth.HasPremiumGate(),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	sess := s.session(r)
	if sess == nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "session": publicSession(sess)})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	sources := s.visibleSources(r, s.store.List())
	pub := make([]map[string]any, 0, len(sources))
	for _, src := range sources {
		if !src.IsEnabled() {
			continue
		}
		pub = append(pub, map[string]any{
			"id": src.ID, "name": src.Name, "group": src.GroupOrDefault(), "priority": src.Priority,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sources":         pub,
		"iptvSources":     s.cfg.IPTV,
		"siteName":        s.cfg.SiteName,
		"siteTitle":       s.cfg.SiteTitle,
		"siteDescription": s.cfg.SiteDesc,
		"mediaProxy":      s.cfg.MediaProxy,
		"version":         s.cfg.Version,
		"serverTime":      time.Now().Format(time.RFC3339),
	})
}

func (s *Server) sourceSubscriptionURLs() []string { return nil }

