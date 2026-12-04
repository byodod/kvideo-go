package health

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"kvideo/internal/model"
	"kvideo/internal/source"
)

// Prober runs small, rate-limited checks requested by an active viewer.
type Prober struct {
	client      *source.Client
	scorer      *Scorer
	interval    time.Duration
	timeout     time.Duration
	canary      string
	concurrency int
	log         *slog.Logger

	mu        sync.Mutex
	last      map[string]time.Time
	nextBatch time.Time
}

// NewProber wires a prober.
func NewProber(client *source.Client, scorer *Scorer, interval, timeout time.Duration, canary string, concurrency int, log *slog.Logger) *Prober {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if concurrency <= 0 {
		concurrency = 2
	}
	if canary == "" {
		canary = "你好"
	}
	if log == nil {
		log = slog.Default()
	}
	return &Prober{
		client: client, scorer: scorer,
		interval: interval, timeout: timeout, canary: canary,
		concurrency: min(concurrency, 3), log: log, last: map[string]time.Time{},
	}
}

// Check samples the least recently checked sources while the request is active.
func (p *Prober) Check(ctx context.Context, allowed []model.Source) int {
	if ctx.Err() != nil {
		return 0
	}
	batch := p.reserve(allowed)
	var wg sync.WaitGroup
	for _, src := range batch {
		wg.Go(func() { p.probe(ctx, src) })
	}
	wg.Wait()
	return len(batch)
}

func (p *Prober) reserve(allowed []model.Source) []model.Source {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if now.Before(p.nextBatch) {
		return nil
	}
	sources := slices.Clone(allowed)
	slices.SortStableFunc(sources, func(a, b model.Source) int { return p.last[a.ID].Compare(p.last[b.ID]) })
	batch := make([]model.Source, 0, p.concurrency)
	for _, src := range sources {
		if !src.IsEnabled() || (src.Probe != nil && src.Probe.Disabled) {
			continue
		}
		interval := p.interval
		if src.Probe != nil && src.Probe.IntervalMS > 0 {
			interval = max(interval, time.Duration(src.Probe.IntervalMS)*time.Millisecond)
		}
		if now.Sub(p.last[src.ID]) < interval || !p.scorer.Allow(src.ID) {
			continue
		}
		p.last[src.ID] = now
		batch = append(batch, src)
		if len(batch) == p.concurrency {
			break
		}
	}
	if len(batch) > 0 {
		p.nextBatch = now.Add(20 * time.Second)
	}
	return batch
}

func (p *Prober) probe(ctx context.Context, src model.Source) {
	if ctx.Err() != nil {
		return
	}
	canary := p.canary
	if src.Probe != nil && src.Probe.Canary != "" {
		canary = src.Probe.Canary
	}
	probeCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	start := time.Now()
	_, err := p.client.Search(probeCtx, src, canary, 1)
	latency := time.Since(start)
	if ctx.Err() != nil {
		return
	}

	if err != nil {
		p.scorer.RecordProbe(src.ID, false, latency, err.Error())
		p.log.Debug("probe failed", "source", src.ID, "latency_ms", latency.Milliseconds(), "err", err)
		return
	}
	p.scorer.RecordProbe(src.ID, true, latency, "")
}
