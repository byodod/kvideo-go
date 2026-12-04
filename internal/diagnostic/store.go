// Package diagnostic persists a bounded, structured record of application errors.
package diagnostic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const Capacity = 2000

type Policy struct {
	Days   int    `json:"days"`
	OnFull string `json:"onFull"`
}

func (p Policy) Valid() bool {
	return p.Days >= 1 && p.Days <= 90 && (p.OnFull == "overwrite" || p.OnFull == "pause")
}

type Entry struct {
	At        time.Time `json:"at"`
	Component string    `json:"component"`
	Code      string    `json:"code"`
	Location  string    `json:"location,omitempty"`
	Status    int       `json:"status,omitempty"`
	Count     int       `json:"count"`
}

type State struct {
	Policy  Policy  `json:"policy"`
	Entries []Entry `json:"entries"`
}

type Store struct {
	path  string
	queue chan Entry
	mu    sync.Mutex
	state State
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, queue: make(chan Entry, 256),
		state: State{Policy: Policy{Days: 7, OnFull: "overwrite"}}}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := json.NewDecoder(io.LimitReader(file, 2<<20)).Decode(&s.state); err != nil {
		return nil, err
	}
	if !s.state.Policy.Valid() || len(s.state.Entries) > Capacity {
		return nil, errors.New("invalid persisted error log")
	}
	return s, nil
}

func (s *Store) Record(component, code, location string, status int) {
	if s == nil {
		return
	}
	entry := Entry{At: time.Now().UTC(), Component: component, Code: code, Location: location, Status: status, Count: 1}
	select {
	case s.queue <- entry:
	default:
		// Error reporting must not block playback or HTTP responses.
	}
}

func (s *Store) Run(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	pending := make([]Entry, 0, cap(s.queue))
	flush := func() {
	drain:
		for len(pending) < cap(pending) {
			select {
			case item := <-s.queue:
				pending = append(pending, item)
			default:
				break drain
			}
		}
		if err := s.flush(pending, time.Now()); err != nil {
			log.Warn("error log write failed", "err", err)
			return
		}
		pending = pending[:0]
	}
	for {
		select {
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			flush()
			return
		}
	}
}

func (s *Store) Snapshot(limit int) (State, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := retained(s.state.Entries, s.state.Policy, time.Now())
	total := len(entries)
	entries = append([]Entry{}, entries[max(0, total-limit):]...)
	slices.Reverse(entries)
	return State{Policy: s.state.Policy, Entries: entries}, total
}

func (s *Store) SetPolicy(policy Policy) error {
	if !policy.Valid() {
		return errors.New("invalid error log policy")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := State{Policy: policy, Entries: retained(s.state.Entries, policy, time.Now())}
	return s.commit(next)
}

func retained(entries []Entry, policy Policy, now time.Time) []Entry {
	expiry := now.Add(-time.Duration(policy.Days) * 24 * time.Hour)
	first := 0
	for first < len(entries) && entries[first].At.Before(expiry) {
		first++
	}
	return entries[first:]
}

func (s *Store) flush(batch []Entry, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := retained(s.state.Entries, s.state.Policy, now)
	if len(batch) == 0 && len(entries) == len(s.state.Entries) {
		return nil
	}
	entries = slices.Clone(entries)
	changed := len(entries) != len(s.state.Entries)
	for _, next := range batch {
		if n := len(entries); n > 0 {
			last := &entries[n-1]
			if next.At.Before(last.At) {
				next.At = last.At
			}
			if last.Component == next.Component && last.Code == next.Code &&
				last.Location == next.Location && last.Status == next.Status && next.At.Sub(last.At) < 30*time.Second {
				last.At, last.Count = next.At, last.Count+1
				changed = true
				continue
			}
		}
		if len(entries) >= Capacity {
			if s.state.Policy.OnFull == "pause" {
				continue
			}
			entries = entries[1:]
		}
		entries = append(entries, next)
		changed = true
	}
	if !changed {
		return nil
	}
	return s.commit(State{Policy: s.state.Policy, Entries: entries})
}

func (s *Store) commit(next State) error {
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".error-log-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(next)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return err
	}
	s.state = next
	return nil
}
