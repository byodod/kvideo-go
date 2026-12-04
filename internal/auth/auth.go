// Package auth implements password/account authentication with HMAC-signed
// stateless session cookies, permission checks and per-IP rate limiting.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"kvideo/internal/config"
)

// CookieName is the session cookie name (kept compatible with the TS app).
const CookieName = "kvideo_session"

const sessionTTL = 30 * 24 * time.Hour

// Session is the signed payload stored in the cookie.
type Session struct {
	AccountID   string   `json:"accountId"`
	Username    string   `json:"username"`
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions,omitempty"`
	Mode        string   `json:"mode"` // legacy | account | premium
	IssuedAt    int64    `json:"iat"`
	ExpiresAt   int64    `json:"exp"`
}

// Can reports whether the session grants a permission.
func (s *Session) Can(perm string) bool {
	if s == nil {
		return false
	}
	if s.Role == "super_admin" || s.Role == "admin" {
		return true
	}
	for _, p := range s.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

// Manager signs and verifies sessions and validates passwords.
type Manager struct {
	key         []byte
	adminPass   string
	premiumPass string
	accounts    []config.Account
	secureCookie bool
}

// NewManager builds an auth manager.
func NewManager(cfg *config.Config) *Manager {
	return &Manager{
		key:          cfg.SessionKey,
		adminPass:    cfg.AdminPass,
		premiumPass:  cfg.PremiumPass,
		accounts:     cfg.Accounts,
		secureCookie: cfg.CookieSecure,
	}
}

// HasAdminGate reports whether an admin password is configured.
func (m *Manager) HasAdminGate() bool { return m.adminPass != "" || len(m.accounts) > 0 }

// HasPremiumGate reports whether a premium password is configured.
func (m *Manager) HasPremiumGate() bool { return m.premiumPass != "" }

// Authenticate validates a password and returns the matching session.
func (m *Manager) Authenticate(password, kind string) (*Session, bool) {
	password = strings.TrimSpace(password)
	if password == "" {
		return nil, false
	}
	if kind == "premium" && m.premiumPass != "" && subtleEqual(password, m.premiumPass) {
		return &Session{
			AccountID: "legacy-premium", Username: "premium", Name: "高级用户",
			Role: "viewer", Mode: "premium", Permissions: []string{"premium"},
		}, true
	}
	if m.adminPass != "" && subtleEqual(password, m.adminPass) {
		return &Session{
			AccountID: "legacy-admin", Username: "admin", Name: "超级管理员",
			Role: "super_admin", Mode: "legacy",
			Permissions: []string{"premium", "iptv_access", "source_management"},
		}, true
	}
	for _, acc := range m.accounts {
		if subtleEqual(password, acc.Password) {
			role := acc.Role
			if role == "" {
				role = "viewer"
			}
			return &Session{
				AccountID: "acct-" + acc.Name, Username: acc.Name, Name: acc.Name,
				Role: role, Mode: "account", Permissions: acc.Permissions,
			}, true
		}
	}
	return nil, false
}

// Sign encodes and signs a session into a cookie value.
func (m *Manager) Sign(s *Session) (string, error) {
	now := time.Now()
	s.IssuedAt = now.Unix()
	s.ExpiresAt = now.Add(sessionTTL).Unix()

	payload, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(body))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return "v1." + body + "." + sig, nil
}

// Parse verifies and decodes a cookie value.
func (m *Manager) Parse(value string) (*Session, error) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return nil, errors.New("malformed session")
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(parts[1]))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(want, got) {
		return nil, errors.New("bad signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(payload, &s); err != nil {
		return nil, err
	}
	if s.ExpiresAt > 0 && time.Now().Unix() > s.ExpiresAt {
		return nil, errors.New("session expired")
	}
	return &s, nil
}

// SetCookie writes the session cookie.
func (m *Manager) SetCookie(w http.ResponseWriter, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
	})
}

// ClearCookie expires the session cookie.
func (m *Manager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", HttpOnly: true,
		Secure: m.secureCookie, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

// FromRequest returns the session attached to a request (nil when absent).
func (m *Manager) FromRequest(r *http.Request) *Session {
	if s, ok := r.Context().Value(ctxKeySession).(*Session); ok {
		return s
	}
	c, err := r.Cookie(CookieName)
	if err != nil {
		return nil
	}
	s, err := m.Parse(c.Value)
	if err != nil {
		return nil
	}
	return s
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return hmac.Equal([]byte(a), []byte(b))
}

// ClientIP resolves the caller IP honouring Cloudflare/proxy headers.
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return v
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			first := strings.TrimSpace(strings.Split(v, ",")[0])
			if first != "" {
				return first
			}
		}
		if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" {
			return v
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

