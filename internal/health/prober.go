package health

import (
	"context"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"kvideo/internal/model"
	"kvideo/internal/source"
)

// Prober actively polls every enabled source so that health data exists even
// when nobody is searching, and so that recovered sources leave the breaker.
type Prober struct {
	client      *source.Client
	store       *source.Store
	scorer      *Scorer
	interval    time.Duration
	timeout     time.Duration
	canary      string
	concurrency int
	log         *slog.Logger

	mu   sync.Mutex
	last map[string]time.Time
}

// NewProber wires a prober.
func NewProber(client *source.Client, store *source.Store, scorer *Scorer, interval, timeout time.Duration, canary string, concurrency int, log *slog.Logger) *Prober {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if canary == "" {
		canary = "你好"
	}
	if log == nil {
		log = slog.Default()
	}
	return &Prober{
		client: client, store: store, scorer: scorer,
		interval: interval, timeout: timeout, canary: canary,
		concurrency: concurrency, log: log, last: map[string]time.Time{},
	}
}

// Run blocks until ctx is cancelled, probing on a jittered interval.
func (p *Prober) Run(ctx context.Context) {
	// First pass shortly after boot so the dashboard is populated quickly.
	select {
	case <-time.After(20 * time.Second):
	case <-ctx.Done():
		return
	}
	p.ProbeAll(ctx)

	for {
		jitter := time.Duration(rand.Int63n(int64(p.interval) / 4))
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.interval + jitter):
			p.ProbeAll(ctx)
		}
	}
}

// ProbeAll probes every enabled source once with bounded concurrency.
func (p *Prober) ProbeAll(ctx context.Context) {
	list := p.store.Enabled()
	sem := make(chan struct{}, p.concurrency)
	var wg sync.WaitGroup
	for _, src := range list {
		if !p.due(src) {
			continue
		}
		wg.Add(1)
		go func(src model.Source) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p.ProbeOne(ctx, src)
		}(src)
	}
	wg.Wait()
}

func (p *Prober) due(src model.Source) bool {
	if src.Probe != nil && src.Probe.Disabled {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	last, ok := p.last[src.ID]
	if !ok || time.Since(last) > p.interval {
		p.last[src.ID] = time.Now()
		return true
	}
	return false
}

// ProbeOne runs a canary search against one source and records the result.
func (p *Prober) ProbeOne(ctx context.Context, src model.Source) {
	canary := p.canary
	if src.Probe != nil && src.Probe.Canary != "" {
		canary = src.Probe.Canary
	}
	timeout := p.timeout
	if src.Probe != nil && src.Probe.IntervalMS > 0 {
		// per-source interval is applied by the scheduler in future revisions
		_ = src.Probe.IntervalMS
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	_, err := p.client.Search(probeCtx, src, canary, 1)
	latency := time.Since(start)

	if err != nil {
		p.scorer.RecordProbe(src.ID, false, latency, err.Error())
		p.log.Debug("probe failed", "source", src.ID, "latency_ms", latency.Milliseconds(), "err", err)
		return
	}
	p.scorer.RecordProbe(src.ID, true, latency, "")
}
