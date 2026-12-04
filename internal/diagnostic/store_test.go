package diagnostic

import (
	"path/filepath"
	"testing"
	"time"
)

func TestPersistentErrorRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	batch := []Entry{
		{At: now.Add(-48 * time.Hour), Component: "search", Code: "old", Count: 1},
		{At: now.Add(-time.Minute), Component: "playback", Code: "media", Count: 1},
		{At: now.Add(-50 * time.Second), Component: "playback", Code: "media", Count: 1},
	}
	if err := store.flush(batch, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPolicy(Policy{Days: 1, OnFull: "pause"}); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	state, count := reopened.Snapshot(100)
	if count != 1 || state.Policy.Days != 1 || state.Policy.OnFull != "pause" || state.Entries[0].Count != 2 {
		t.Fatalf("unexpected retained data: %+v", state)
	}
}

func TestErrorLogFullPolicies(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "errors.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	previous := now.Add(-24 * time.Hour)
	store.state.Entries = make([]Entry, Capacity)
	for i := range store.state.Entries {
		store.state.Entries[i] = Entry{At: previous, Component: "http", Code: "existing", Count: 1}
	}
	next := []Entry{{At: now, Component: "playback", Code: "new", Count: 1}}
	if err := store.SetPolicy(Policy{Days: 7, OnFull: "pause"}); err != nil {
		t.Fatal(err)
	}
	if err := store.flush(next, now); err != nil {
		t.Fatal(err)
	}
	state, count := store.Snapshot(2)
	if count != Capacity || state.Entries[0].Code != "existing" {
		t.Fatal("a full paused log changed")
	}
	if err := store.SetPolicy(Policy{Days: 7, OnFull: "overwrite"}); err != nil {
		t.Fatal(err)
	}
	if err := store.flush(next, now); err != nil {
		t.Fatal(err)
	}
	state, count = store.Snapshot(2)
	if count != Capacity || state.Entries[0].Code != "new" {
		t.Fatal("overwrite did not replace the oldest entry")
	}
}
