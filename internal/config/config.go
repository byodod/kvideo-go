// Package config loads runtime configuration from environment variables and
// on-disk JSON, mirroring the parameter names of the original KVideo
// deployment so an existing .env can be reused unchanged.
package config

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kvideo/internal/model"
)

// Account is one password-protected identity.
type Account struct {
	Password    string   `json:"password"`
	Name        string   `json:"name"`
	Role        string   `json:"role"` // super_admin | admin | viewer
	Permissions []string `json:"permissions,omitempty"`
}

// ProbeConfig controls the active source prober.
type ProbeConfig struct {
	Interval    time.Duration
	Timeout     time.Duration
	Concurrency int
	Canary      string
	StreamTTL   time.Duration
}

// Config is the fully resolved application configuration.
type Config struct {
	Addr        string
	DataDir     string
	Version     string
	SiteName    string
	SiteTitle   string
	SiteDesc    string
	AdminPass   string
	PremiumPass string
	Accounts    []Account
	Sources     []model.Source
	IPTV        []string
	Subscriptions []string
	DanmakuAPI  string
	SessionKey  []byte
	Probe       ProbeConfig
	TrustProxy  bool
	MediaProxy  bool
	Debug       bool
	AllowPrivate bool
	AllowHosts   []string
	MediaCacheMB int
	Prefetch     bool
	SkipAds      bool
	CookieSecure bool
}

// Load resolves configuration from the environment, creating the data
// directory and a persistent session key on first run.
func Load() (*Config, error) {
	c := &Config{
		Addr:        env("ADDR", ":"+env("PORT", "3000")),
		DataDir:     env("DATA_DIR", "data"),
		Version:     env("KVIDEO_VERSION", "5.0.0-go"),
		SiteName:    env("NEXT_PUBLIC_SITE_NAME", env("SITE_NAME", "KVideo")),
		SiteTitle:   env("NEXT_PUBLIC_SITE_TITLE", env("SITE_TITLE", "KVideo - 视频聚合平台")),
		SiteDesc:    env("NEXT_PUBLIC_SITE_DESCRIPTION", env("SITE_DESCRIPTION", "视频聚合平台")),
		AdminPass:   env("ADMIN_PASSWORD", ""),
		PremiumPass: env("PREMIUM_PASSWORD", ""),
		DanmakuAPI:  env("KVIDEO_DANMAKU_UPSTREAM", env("DANMAKU_API_URL", "")),
		TrustProxy:  envBool("TRUST_PROXY", true),
		MediaProxy:  envBool("MEDIA_PROXY", true),
		Debug:       envBool("DEBUG", false),
		AllowPrivate: envBool("PROXY_ALLOW_PRIVATE", false),
		AllowHosts:   splitList(os.Getenv("PROXY_ALLOW_HOSTS")),
		MediaCacheMB: envInt("MEDIA_CACHE_MB", 48),
		Prefetch:     envBool("MEDIA_PREFETCH", true),
		SkipAds:      envBool("MEDIA_SKIP_ADS", true),
		CookieSecure: envBool("COOKIE_SECURE", true),
		Probe: ProbeConfig{
			Interval:    msDuration(env("PROBE_INTERVAL_MS", "300000"), 5*time.Minute),
			Timeout:     msDuration(env("PROBE_TIMEOUT_MS", "8000"), 8*time.Second),
			Concurrency: envInt("PROBE_CONCURRENCY", 4),
			Canary:      env("PROBE_CANARY", "你好"),
			StreamTTL:   msDuration(env("PROBE_STREAM_TTL_MS", "600000"), 10*time.Minute),
		},
	}

	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	key, err := loadOrCreateKey(filepath.Join(c.DataDir, ".session_key"))
	if err != nil {
		return nil, err
	}
	c.SessionKey = key

	c.Accounts = parseAccounts(os.Getenv("ACCOUNTS"))

	sources, err := loadSources(c.DataDir)
	if err != nil {
		return nil, err
	}
	c.Sources = sources

	c.IPTV = splitList(os.Getenv("IPTV_SOURCES"))
	c.Subscriptions = splitList(os.Getenv("SUBSCRIPTION_URLS"))

	if c.AdminPass == "" && c.PremiumPass == "" && len(c.Accounts) == 0 {
		// No gate configured: run wide open but say so loudly at startup.
		c.AdminPass = ""
	}
	return c, nil
}

// HasGate reports whether any password/account protection is configured.
func (c *Config) HasGate() bool {
	return c.AdminPass != "" || c.PremiumPass != "" || len(c.Accounts) > 0
}

func loadSources(dataDir string) ([]model.Source, error) {
	var raw []byte
	file := env("KVIDEO_SOURCES_FILE", filepath.Join(dataDir, "sources.json"))
	if b, err := os.ReadFile(file); err == nil {
		raw = b
	} else if v := strings.TrimSpace(os.Getenv("SUBSCRIPTION_SOURCES")); v != "" {
		raw = []byte(v)
	} else if v := strings.TrimSpace(os.Getenv("NEXT_PUBLIC_SUBSCRIPTION_SOURCES")); v != "" {
		raw = []byte(v)
	}
	if len(raw) == 0 {
		return nil, nil
	}

	// Accept: [ ... ], {"sources":[...]}, {"list":[...]}, or a single object.
	var arr []model.Source
	if err := json.Unmarshal(raw, &arr); err == nil {
		return normalizeSources(arr), nil
	}
	var wrap struct {
		Sources []model.Source `json:"sources"`
		List    []model.Source `json:"list"`
	}
	if err := json.Unmarshal(raw, &wrap); err == nil {
		if len(wrap.Sources) > 0 {
			return normalizeSources(wrap.Sources), nil
		}
		if len(wrap.List) > 0 {
			return normalizeSources(wrap.List), nil
		}
	}
	var one model.Source
	if err := json.Unmarshal(raw, &one); err == nil && one.BaseURL != "" {
		return normalizeSources([]model.Source{one}), nil
	}
	return nil, fmt.Errorf("cannot parse sources JSON (file %s)", file)
}

func normalizeSources(in []model.Source) []model.Source {
	out := make([]model.Source, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i, s := range in {
		if s.IsTelegram() {
			continue
		}
		s.Name = strings.TrimSpace(s.Name)
		s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
		if s.BaseURL == "" {
			continue
		}
		if s.ID == "" {
			s.ID = fmt.Sprintf("src-%d-%s", i+1, shortHash(s.BaseURL))
		}
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		if s.Priority == 0 {
			s.Priority = 1
		}
		if s.Name == "" {
			s.Name = s.ID
		}
		out = append(out, s)
	}
	return out
}

func parseAccounts(v string) []Account {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	var out []Account
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.Split(item, ":")
		if len(parts) < 2 {
			continue
		}
		acc := Account{Password: parts[0], Name: parts[1], Role: "viewer"}
		if len(parts) > 2 && parts[2] != "" {
			acc.Role = parts[2]
		}
		if len(parts) > 3 && parts[3] != "" {
			acc.Permissions = strings.Split(parts[3], "|")
		}
		out = append(out, acc)
	}
	return out
}

func loadOrCreateKey(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) >= 32 {
		return b, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func msDuration(v string, def time.Duration) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return def
	}
	return time.Duration(n) * time.Millisecond
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func shortHash(s string) string {
	const alphabet = "0123456789abcdef"
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	b := make([]byte, 6)
	for i := range b {
		b[i] = alphabet[h&0xf]
		h >>= 4
	}
	return string(b)
}




