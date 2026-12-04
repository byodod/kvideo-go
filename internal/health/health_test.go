package health

import (
	"testing"
	"time"

	"kvideo/internal/model"
)

func TestDecayFavoursRecentHistory(t *testing.T) {
	s := NewScorer()
	for i := 0; i < 10; i++ {
		s.Record(Outcome{SourceID: "a", OK: false, Err: "boom"})
	}

	// Pretend those ten failures are a month old.
	s.mu.Lock()
	e := s.stats["a"]
	e.decayedAt = time.Now().Add(-30 * 24 * time.Hour)
	s.mu.Unlock()

	for i := 0; i < 10; i++ {
		s.Record(Outcome{SourceID: "a", OK: true, Latency: 50 * time.Millisecond})
	}

	rate, ok := func() (float64, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return successRateLocked(s.stats["a"], time.Now())
	}()
	if !ok {
		t.Fatal("expected trustable success rate")
	}
	// Without decay this would be 10/20 = 0.5; with a 30-day half-life the old
	// failures weigh half as much, so the rate must be clearly higher.
	if rate <= 0.5 {
		t.Fatalf("decayed success rate=%.3f, want >0.5", rate)
	}
}

func TestBreakerOpensAndHalfOpens(t *testing.T) {
	s := NewScorer()
	if !s.Allow("a") {
		t.Fatal("fresh source should be allowed")
	}
	for i := 0; i < failStreakToOpen; i++ {
		s.Record(Outcome{SourceID: "a", Kind: KindSearch, OK: false, Err: "down"})
	}
	if s.Allow("a") {
		t.Fatal("breaker should be open after consecutive failures")
	}
	if got := s.Score("a"); got > 5 {
		t.Fatalf("open breaker score=%.1f, want <=5", got)
	}

	// Simulate the backoff elapsing.
	s.mu.Lock()
	s.stats["a"].openUntil = time.Now().Add(-time.Second)
	s.mu.Unlock()

	if !s.Allow("a") {
		t.Fatal("half-open breaker should allow a trial request")
	}
	if s.Allow("a") {
		t.Fatal("half-open window should only allow one probe")
	}
}

func TestRecoveryClosesBreaker(t *testing.T) {
	s := NewScorer()
	for i := 0; i < failStreakToOpen; i++ {
		s.Record(Outcome{SourceID: "a", OK: false})
	}
	s.mu.Lock()
	s.stats["a"].openUntil = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.Allow("a")

	s.Record(Outcome{SourceID: "a", OK: true, Latency: 80 * time.Millisecond})
	if got := s.Score("a"); got < 40 {
		t.Fatalf("recovered source score=%.1f, want >=40", got)
	}
	if !s.Allow("a") {
		t.Fatal("breaker should be closed after a success")
	}
}

func TestRankPrefersHealthy(t *testing.T) {
	s := NewScorer()
	for i := 0; i < 5; i++ {
		s.Record(Outcome{SourceID: "good", OK: true, Latency: 80 * time.Millisecond})
	}
	for i := 0; i < 5; i++ {
		s.Record(Outcome{SourceID: "bad", OK: false})
	}
	ranked := s.Rank([]model.Source{{ID: "bad", Priority: 1}, {ID: "good", Priority: 2}})
	if ranked[0].ID != "good" {
		t.Fatalf("ranked[0]=%s, want good", ranked[0].ID)
	}
}

