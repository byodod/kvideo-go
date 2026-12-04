package api

import (
	"context"
	"net/http"
	"strings"

	"kvideo/internal/model"
)

// premiumAllowed reports whether the caller may use premium-group sources.
// When no premium password is configured the group behaves like normal sources
// so that nothing becomes permanently invisible.
func (s *Server) premiumAllowed(r *http.Request) bool {
	if !s.auth.HasPremiumGate() {
		return true
	}
	sess := s.session(r)
	if sess == nil {
		return false
	}
	return sess.Can("premium")
}

func isPremiumSource(src model.Source) bool {
	return strings.EqualFold(src.GroupOrDefault(), "premium")
}

// visibleSources filters premium sources for callers without premium access.
func (s *Server) visibleSources(r *http.Request, list []model.Source) []model.Source {
	if s.premiumAllowed(r) {
		return list
	}
	out := make([]model.Source, 0, len(list))
	for _, src := range list {
		if isPremiumSource(src) {
			continue
		}
		out = append(out, src)
	}
	return out
}

// canUseSource checks single-source access (detail/resolve/play).
func (s *Server) canUseSource(r *http.Request, src model.Source) bool {
	return s.premiumAllowed(r) || !isPremiumSource(src)
}

// premiumSources returns only premium-group sources (for the premium page).
func (s *Server) premiumSources() []model.Source {
	var out []model.Source
	for _, src := range s.store.Enabled() {
		if isPremiumSource(src) {
			out = append(out, src)
		}
	}
	return out
}

// filterSearchSources applies premium filtering to an explicit id list.
func (s *Server) filterSearchSources(r *http.Request, ids []string) []model.Source {
	var selected []model.Source
	for _, id := range ids {
		if src, ok := s.store.Get(id); ok && src.IsEnabled() {
			selected = append(selected, src)
		}
	}
	return s.visibleSources(r, selected)
}

var _ = context.Background

// filterByScope narrows a source list to a search scope: "normal" excludes
// premium sources, "premium" keeps only them, anything else keeps everything.
func filterByScope(list []model.Source, scope string) []model.Source {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "premium":
		out := make([]model.Source, 0, len(list))
		for _, src := range list {
			if isPremiumSource(src) {
				out = append(out, src)
			}
		}
		return out
	case "normal", "":
		out := make([]model.Source, 0, len(list))
		for _, src := range list {
			if !isPremiumSource(src) {
				out = append(out, src)
			}
		}
		return out
	default:
		return list
	}
}
