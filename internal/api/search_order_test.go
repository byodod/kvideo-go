package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kvideo/internal/auth"
	"kvideo/internal/config"
	"kvideo/internal/health"
	"kvideo/internal/model"
	"kvideo/internal/source"
)

func TestSearchUsesFirstSlotsForHighestHealth(t *testing.T) {
	n := searchFanout + 2
	visited := make(chan string, n)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visited <- strings.TrimPrefix(r.URL.Path, "/")
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"code":1,"pagecount":1,"list":[]}`)
	}))
	defer upstream.Close()

	scorer := health.NewScorer()
	var sources []model.Source
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("s%02d", i)
		sources = append(sources, model.Source{ID: id, Name: id, BaseURL: upstream.URL + "/" + id, Priority: i + 1})
		scorer.Record(health.Outcome{SourceID: id, Kind: health.KindSearch, OK: i >= 2, Latency: 15 * time.Millisecond})
	}
	s := &Server{auth: auth.NewManager(&config.Config{}), scorer: scorer, client: source.NewClient(),
		store: source.NewStore(filepath.Join(t.TempDir(), "sources.json"), sources)}
	server := httptest.NewServer(http.HandlerFunc(s.handleSearchStream))
	defer server.Close()
	defer unblock()

	finished := make(chan error, 1)
	go func() {
		resp, err := server.Client().Post(server.URL, "application/json", bytes.NewBufferString(`{"query":"测试"}`))
		if err == nil {
			_, err = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		finished <- err
	}()
	timeout := time.After(5 * time.Second)
	for i := 0; i < searchFanout; i++ {
		select {
		case id := <-visited:
			if id == "s00" || id == "s01" {
				t.Fatalf("lower-health source %s took a first-wave slot", id)
			}
		case <-timeout:
			t.Fatal("timed out waiting for ranked first wave")
		}
	}
	unblock()
	for range 2 {
		select {
		case <-visited:
		case <-timeout:
			t.Fatal("remaining sources were not searched")
		}
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}
