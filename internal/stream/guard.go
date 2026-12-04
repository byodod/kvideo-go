package stream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrBlocked is returned when a URL targets a private or otherwise forbidden
// address (SSRF protection).
var ErrBlocked = errors.New("target address is not allowed")

// Guard validates outbound URLs: scheme allow-list, DNS resolution and
// private/link-local/metadata range blocking, with a short-lived DNS cache.
type Guard struct {
	allowPrivate bool
	allowHosts   []string // optional suffix allow-list; empty = any public host
	resolver     *net.Resolver

	mu    sync.Mutex
	cache map[string]dnsEntry
}

type dnsEntry struct {
	ips     []net.IP
	expires time.Time
}

// NewGuard builds a guard. allowHosts entries are matched as suffixes
// (e.g. ".example.com" or "example.com").
func NewGuard(allowPrivate bool, allowHosts []string) *Guard {
	return &Guard{
		allowPrivate: allowPrivate,
		allowHosts:   allowHosts,
		resolver:     net.DefaultResolver,
		cache:        map[string]dnsEntry{},
	}
}

// Validate parses and vets a user-supplied URL.
func (g *Guard) Validate(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty url")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("credentials in url are not allowed")
	}
	if u.Host == "" {
		return nil, errors.New("missing host")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("missing host")
	}

	if len(g.allowHosts) > 0 && !g.hostAllowed(host) {
		return nil, fmt.Errorf("%w: host %s not in allow-list", ErrBlocked, host)
	}

	ips, err := g.lookup(host)
	if err != nil {
		return nil, fmt.Errorf("dns lookup failed: %w", err)
	}
	for _, ip := range ips {
		if !g.allowPrivate && !isPublicIP(ip) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrBlocked, host, ip)
		}
	}
	return u, nil
}

func (g *Guard) hostAllowed(host string) bool {
	host = strings.ToLower(host)
	for _, allowed := range g.allowHosts {
		allowed = strings.ToLower(strings.TrimSpace(allowed))
		allowed = strings.TrimPrefix(allowed, ".")
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func (g *Guard) lookup(host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	g.mu.Lock()
	if e, ok := g.cache[host]; ok && time.Now().Before(e.expires) {
		g.mu.Unlock()
		return e.ips, nil
	}
	g.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ips, err := g.resolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("no addresses")
	}
	g.mu.Lock()
	g.cache[host] = dnsEntry{ips: ips, expires: time.Now().Add(5 * time.Minute)}
	g.mu.Unlock()
	return ips, nil
}

// isPublicIP rejects loopback, private, link-local, multicast, CGNAT and
// IPv6 unique-local ranges.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 100.64.0.0/10 CGNAT
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return false
		}
		// 169.254.0.0/16 already covered by link-local, keep explicit.
		if v4[0] == 169 && v4[1] == 254 {
			return false
		}
		// 0.0.0.0/8
		if v4[0] == 0 {
			return false
		}
		return true
	}
	// IPv6 unique local fc00::/7 and link local fe80::/10 are covered above,
	// but IsPrivate in older Go versions may miss ULA.
	if len(ip) == net.IPv6len && ip[0]&0xfe == 0xfc {
		return false
	}
	return true
}
