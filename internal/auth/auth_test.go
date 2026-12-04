package auth

import (
	"testing"

	"kvideo/internal/config"
)

func newManager() *Manager {
	return NewManager(&config.Config{
		SessionKey:  []byte("0123456789abcdef0123456789abcdef"),
		AdminPass:   "admin-pass",
		PremiumPass: "premium-pass",
		Accounts: []config.Account{
			{Password: "viewer-pass", Name: "张三", Role: "viewer", Permissions: []string{"iptv_access"}},
			{Password: "editor-pass", Name: "李四", Role: "admin"},
		},
	})
}

func TestAuthenticate(t *testing.T) {
	m := newManager()

	if s, ok := m.Authenticate("admin-pass", ""); !ok || s.Role != "super_admin" {
		t.Fatalf("admin auth failed: %+v", s)
	}
	if s, ok := m.Authenticate("premium-pass", "premium"); !ok || s.Mode != "premium" {
		t.Fatalf("premium auth failed: %+v", s)
	}
	if s, ok := m.Authenticate("viewer-pass", ""); !ok || s.Name != "张三" {
		t.Fatalf("account auth failed: %+v", s)
	}
	if s, ok := m.Authenticate("viewer-pass", ""); ok && s.Role != "viewer" {
		t.Fatalf("unexpected role %q", s.Role)
	}
	if _, ok := m.Authenticate("wrong", ""); ok {
		t.Fatal("wrong password accepted")
	}
	if _, ok := m.Authenticate("", ""); ok {
		t.Fatal("empty password accepted")
	}
}

func TestSessionRoundTrip(t *testing.T) {
	m := newManager()
	s, _ := m.Authenticate("viewer-pass", "")
	value, err := m.Sign(s)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	parsed, err := m.Parse(value)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed.AccountID != s.AccountID || parsed.ExpiresAt == 0 {
		t.Fatalf("round trip mismatch: %+v", parsed)
	}
}

func TestSessionTamper(t *testing.T) {
	m := newManager()
	s, _ := m.Authenticate("admin-pass", "")
	value, _ := m.Sign(s)

	// Flip a character in the payload segment.
	b := []byte(value)
	for i := 4; i < len(b); i++ {
		if b[i] != '.' {
			b[i] = 'A'
			break
		}
	}
	if _, err := m.Parse(string(b)); err == nil {
		t.Fatal("tampered session accepted")
	}

	// Wrong key must reject.
	other := newManager()
	other.key = []byte("ffffffffffffffffffffffffffffffff")
	if _, err := other.Parse(value); err == nil {
		t.Fatal("session accepted by a different key")
	}
}

func TestPermissions(t *testing.T) {
	m := newManager()
	viewer, _ := m.Authenticate("viewer-pass", "")
	if !viewer.Can("iptv_access") {
		t.Fatal("viewer lost granted permission")
	}
	if viewer.Can("source_management") {
		t.Fatal("viewer gained admin permission")
	}
	admin, _ := m.Authenticate("admin-pass", "")
	if !admin.Can("source_management") {
		t.Fatal("admin missing permission")
	}
	editor, _ := m.Authenticate("editor-pass", "")
	if !editor.Can("anything") {
		t.Fatal("admin role should bypass permission checks")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(0.0001, 2) // effectively no refill during the test
	if !l.Allow("1.2.3.4") || !l.Allow("1.2.3.4") {
		t.Fatal("burst should allow two requests")
	}
	if l.Allow("1.2.3.4") {
		t.Fatal("third request should be limited")
	}
	if !l.Allow("5.6.7.8") {
		t.Fatal("different key should have its own bucket")
	}
}
