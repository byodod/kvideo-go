// Package health tracks per-source reliability: a time-decayed success rate
// (30-day half-life), EWMA latency, stream success rate and a circuit breaker.
// It powers dynamic ordering of sources and automatic failover.
package health

import (
	"math"
	"sort"
	"sync"
	"time"

	"kvideo/internal/model"
)

// Kind labels the origin of an observation.
type Kind string

const (
	KindSearch Kind = "search"
	KindDetail Kind = "detail"
	KindStream Kind = "stream"
	KindProbe  Kind = "probe"
)

// Outcome is one observation recorded against a source.
type Outcome struct {
	SourceID string
	Kind     Kind
	OK       bool
	Latency  time.Duration
	Err      string
}

const (
	failStreakToOpen = 3
	baseBackoff      = 30 * time.Second
	maxBackoff       = 5 * time.Minute

	// Observations decay with a 30-day half-life, so a source that was healthy
	// a month ago does not outrank one that is healthy today. This mirrors the
	// "recent playback quality matters most" ranking used by TV-box clients.
	halfLife = 30 * 24 * time.Hour

	// Minimum total weight before the decayed success rate is trusted.
	minWeight = 0.05
)

type entry struct {
	okWeight    float64
	totalWeight float64
	decayedAt   time.Time
	events      int

	// EWMA of latency in milliseconds (successful requests only).
	ewmaMS  float64
	hasEWMA bool

	failStreak    int
	successStreak int
	openUntil     time.Time
	backoff       time.Duration

	lastErr      string
	lastProbe    time.Time
	probeLatency time.Duration
	probeOK      bool

	streamAttempts int
	streamOK       int
	probes         int
}

// Scorer keeps health state for every source id.
type Scorer struct {
	mu    sync.RWMutex
	stats map[string]*entry
}

// NewScorer builds an empty scorer.
func NewScorer() *Scorer {
	return &Scorer{stats: map[string]*entry{}}
}

func (s *Scorer) entryLocked(id string) *entry {
	e, ok := s.stats[id]
	if !ok {
		e = &entry{backoff: baseBackoff, decayedAt: time.Now()}
		s.stats[id] = e
	}
	return e
}

// decayLocked applies exponential decay to the accumulated weights.
func decayLocked(e *entry, now time.Time) {
	if e.decayedAt.IsZero() {
		e.decayedAt = now
		return
	}
	dt := now.Sub(e.decayedAt)
	if dt <= 0 {
		return
	}
	factor := math.Exp(-dt.Hours() / halfLife.Hours() * math.Ln2)
	e.okWeight *= factor
	e.totalWeight *= factor
	e.decayedAt = now
}

// Record stores one observation and updates the breaker.
func (s *Scorer) Record(o Outcome) {
	if o.SourceID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(o.SourceID)
	now := time.Now()
	decayLocked(e, now)

	e.events++
	e.totalWeight += 1
	if o.OK {
		e.okWeight += 1
	}

	if o.OK {
		e.failStreak = 0
		e.successStreak++
		e.openUntil = time.Time{}
		e.backoff = baseBackoff
		if o.Latency > 0 {
			ms := float64(o.Latency.Milliseconds())
			if !e.hasEWMA {
				e.ewmaMS = ms
				e.hasEWMA = true
			} else {
				e.ewmaMS = 0.7*e.ewmaMS + 0.3*ms
			}
		}
		return
	}

	e.failStreak++
	e.successStreak = 0
	if o.Err != "" {
		e.lastErr = truncate(o.Err, 200)
	}
	if e.failStreak >= failStreakToOpen && now.After(e.openUntil) {
		e.openUntil = now.Add(e.backoff)
		if e.backoff < maxBackoff {
			e.backoff *= 2
			if e.backoff > maxBackoff {
				e.backoff = maxBackoff
			}
		}
	}
}

// RecordStream tracks stream-level probes separately (weighted in the score).
func (s *Scorer) RecordStream(sourceID string, ok bool) {
	if sourceID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(sourceID)
	e.streamAttempts++
	if ok {
		e.streamOK++
	}
}

// RecordProbe stores the outcome of an active probe.
func (s *Scorer) RecordProbe(sourceID string, ok bool, latency time.Duration, errMsg string) {
	s.mu.Lock()
	e := s.entryLocked(sourceID)
	e.lastProbe = time.Now()
	e.probeLatency = latency
	e.probeOK = ok
	e.probes++
	if errMsg != "" {
		e.lastErr = truncate(errMsg, 200)
	}
	s.mu.Unlock()
	s.Record(Outcome{SourceID: sourceID, Kind: KindProbe, OK: ok, Latency: latency, Err: errMsg})
}

// Allow reports whether a request may be attempted (circuit breaker gate).
func (s *Scorer) Allow(sourceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(sourceID)
	if e.openUntil.IsZero() {
		return true
	}
	if time.Now().After(e.openUntil) {
		// Half-open: allow one attempt, push the window forward so we do not
		// stampede the source while the trial request is in flight.
		e.openUntil = time.Now().Add(10 * time.Second)
		return true
	}
	return false
}

// Score returns a 0..100 quality score.
func (s *Scorer) Score(sourceID string) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(sourceID)
	return scoreLocked(e, time.Now())
}

// successRateLocked returns the decayed success rate and whether there is
// enough evidence to trust it.
func successRateLocked(e *entry, now time.Time) (float64, bool) {
	decayLocked(e, now)
	if e.totalWeight < minWeight {
		return 0, false
	}
	return clamp01(e.okWeight / e.totalWeight), true
}

func scoreLocked(e *entry, now time.Time) float64 {
	avail, ok := successRateLocked(e, now)
	if !ok {
		avail = 0.7
	}

	lat := 0.8
	if e.hasEWMA {
		lat = 1 - math.Min(1, e.ewmaMS/2500)
	}

	stream := 0.6
	if e.streamAttempts > 0 {
		stream = float64(e.streamOK) / float64(e.streamAttempts)
	}

	score := 100 * (0.5*avail + 0.3*lat + 0.2*stream)
	if !e.openUntil.IsZero() && now.Before(e.openUntil) {
		score = math.Min(score, 5)
	}
	return math.Round(score*10) / 10
}

// Snapshot returns the health record for one source.
func (s *Scorer) Snapshot(src model.Source) model.Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entryLocked(src.ID)
	now := time.Now()

	success, _ := successRateLocked(e, now)
	streamRate := 0.0
	if e.streamAttempts > 0 {
		streamRate = float64(e.streamOK) / float64(e.streamAttempts)
	}

	state := "closed"
	if !e.openUntil.IsZero() {
		if now.Before(e.openUntil) {
			state = "open"
		} else {
			state = "half-open"
		}
	}

	return model.Health{
		SourceID:     src.ID,
		Name:         src.Name,
		Score:        scoreLocked(e, now),
		State:        state,
		LatencyMS:    int(e.ewmaMS),
		Samples:      int(math.Round(e.totalWeight)),
		SuccessRate:  math.Round(success*100) / 100,
		FailStreak:   e.failStreak,
		LastError:    e.lastErr,
		LastProbe:    e.lastProbe,
		ProbeLatency: int(e.probeLatency.Milliseconds()),
		ProbeOK:      e.probeOK,
		StreamProbes: e.streamAttempts,
		StreamOKRate: math.Round(streamRate*100) / 100,
	}
}

// SnapshotAll returns health for every source, sorted by score desc.
func (s *Scorer) SnapshotAll(sources []model.Source) []model.Health {
	out := make([]model.Health, 0, len(sources))
	for _, src := range sources {
		out = append(out, s.Snapshot(src))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// Rank orders sources by score, best first.
func (s *Scorer) Rank(sources []model.Source) []model.Source {
	type pair struct {
		src   model.Source
		score float64
	}
	ps := make([]pair, 0, len(sources))
	for _, src := range sources {
		ps = append(ps, pair{src: src, score: s.Score(src.ID)})
	}
	sort.SliceStable(ps, func(i, j int) bool {
		if math.Abs(ps[i].score-ps[j].score) > 0.5 {
			return ps[i].score > ps[j].score
		}
		if ps[i].src.Priority != ps[j].src.Priority {
			return ps[i].src.Priority < ps[j].src.Priority
		}
		return ps[i].src.Name < ps[j].src.Name
	})
	out := make([]model.Source, len(ps))
	for i, p := range ps {
		out[i] = p.src
	}
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
