package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"kvideo/internal/model"
)

// ErrNotFound is returned when a source id is unknown.
var ErrNotFound = errors.New("source not found")

// Store is a thread-safe, hot-reloadable source registry backed by a JSON file.
type Store struct {
	mu   sync.RWMutex
	list []model.Source
	byID map[string]model.Source
	path string
}

// NewStore builds a store. path may be empty to disable persistence.
func NewStore(path string, initial []model.Source) *Store {
	s := &Store{path: path, byID: map[string]model.Source{}}
	s.replaceLocked(sanitize(initial))
	return s
}

func (s *Store) replaceLocked(list []model.Source) {
	s.list = append([]model.Source(nil), list...)
	s.byID = make(map[string]model.Source, len(list))
	for _, src := range list {
		s.byID[src.ID] = src
	}
	sort.SliceStable(s.list, func(i, j int) bool {
		if s.list[i].Priority != s.list[j].Priority {
			return s.list[i].Priority < s.list[j].Priority
		}
		return s.list[i].Name < s.list[j].Name
	})
}

// List returns every configured source ordered by priority.
func (s *Store) List() []model.Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]model.Source(nil), s.list...)
}

// Enabled returns only sources that are switched on.
func (s *Store) Enabled() []model.Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Source, 0, len(s.list))
	for _, src := range s.list {
		if src.IsEnabled() {
			out = append(out, src)
		}
	}
	return out
}

// Get resolves one source by id.
func (s *Store) Get(id string) (model.Source, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src, ok := s.byID[id]
	return src, ok
}

// Replace swaps the whole registry and persists it.
func (s *Store) Replace(list []model.Source) error {
	clean := sanitize(list)
	s.mu.Lock()
	s.replaceLocked(clean)
	snapshot := append([]model.Source(nil), s.list...)
	path := s.path
	s.mu.Unlock()
	return persist(path, snapshot)
}

// Upsert inserts or updates a single source.
func (s *Store) Upsert(src model.Source) error {
	s.mu.Lock()
	list := make([]model.Source, 0, len(s.list)+1)
	found := false
	for _, cur := range s.list {
		if cur.ID == src.ID {
			list = append(list, src)
			found = true
			continue
		}
		list = append(list, cur)
	}
	if !found {
		list = append(list, src)
	}
	s.replaceLocked(sanitize(list))
	snapshot := append([]model.Source(nil), s.list...)
	path := s.path
	s.mu.Unlock()
	return persist(path, snapshot)
}

// Delete removes a source by id.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	list := make([]model.Source, 0, len(s.list))
	for _, cur := range s.list {
		if cur.ID == id {
			continue
		}
		list = append(list, cur)
	}
	s.replaceLocked(list)
	snapshot := append([]model.Source(nil), s.list...)
	path := s.path
	s.mu.Unlock()
	return persist(path, snapshot)
}

func sanitize(in []model.Source) []model.Source {
	out := make([]model.Source, 0, len(in))
	seen := map[string]bool{}
	for i, s := range in {
		s.Name = strings.TrimSpace(s.Name)
		s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
		if s.IsTelegram() || s.BaseURL == "" {
			continue
		}
		if s.ID == "" {
			s.ID = fmt.Sprintf("src-%d", i+1)
		}
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		if s.Priority == 0 {
			s.Priority = 1
		}
		out = append(out, s)
	}
	return out
}

func persist(path string, list []model.Source) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
