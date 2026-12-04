package source

import (
	"path/filepath"
	"testing"
)

func TestParseSourcePayload(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"array", `[{"name":"A","baseUrl":"https://a.com/api"},{"name":"B","baseUrl":"https://b.com/api"}]`, 2},
		{"sources wrapper", `{"sources":[{"name":"A","baseUrl":"https://a.com/api"}]}`, 1},
		{"list wrapper", `{"list":[{"name":"A","baseUrl":"https://a.com/api"},{"name":"B","baseUrl":"https://b.com/api"}]}`, 2},
		{"single object", `{"name":"A","baseUrl":"https://a.com/api"}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSourcePayload([]byte(tc.raw))
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d sources want %d", len(got), tc.want)
			}
		})
	}

	if _, err := ParseSourcePayload([]byte("not json")); err == nil {
		t.Fatal("expected error for garbage payload")
	}
	if _, err := ParseSourcePayload(nil); err == nil {
		t.Fatal("expected error for empty payload")
	}
}

func TestImportMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.json")
	store := NewStore(path, nil)

	incoming := []struct {
		name string
		base string
	}{
		{"源甲", "https://a.com/api"},
		{"源乙", "https://b.com/api"},
	}
	var list []struct{ n, b string }
	for _, s := range incoming {
		list = append(list, struct{ n, b string }{s.name, s.base})
	}

	srcs := []struct{}{}
	_ = srcs
	payload := `[{"name":"源甲","baseUrl":"https://a.com/api/"},{"name":"源乙","baseUrl":"https://b.com/api"}]`
	parsed, err := ParseSourcePayload([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Import(store, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 2 || res.Total != 2 {
		t.Fatalf("first import: %+v", res)
	}

	// Re-import with a renamed entry: same baseUrl must update in place.
	again, _ := ParseSourcePayload([]byte(`[{"name":"源甲-改名","baseUrl":"https://a.com/api"}]`))
	res2, err := Import(store, again)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Updated != 1 || res2.Total != 2 {
		t.Fatalf("re-import should update, got %+v", res2)
	}
	for _, s := range store.List() {
		if s.BaseURL == "https://a.com/api" && s.Name != "源甲-改名" {
			t.Fatalf("name not updated: %+v", s)
		}
	}
}

func TestRetiredTelegramSourcesAreSkipped(t *testing.T) {
	const payload = `[
		{"id":"vod","name":"视频源","baseUrl":"https://example.com/api"},
		{"id":"tg-example","kind":"telegram","baseUrl":"https://example.invalid/channel"}
	]`
	parsed, err := ParseSourcePayload([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(filepath.Join(t.TempDir(), "sources.json"), parsed)
	if got := store.List(); len(got) != 1 || got[0].ID != "vod" {
		t.Fatalf("source registry after startup: %+v", got)
	}
	result, err := Import(store, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 0 || result.Updated != 1 || result.Total != 1 {
		t.Fatalf("legacy import: %+v", result)
	}
	if _, ok := store.Get("tg-example"); ok {
		t.Fatal("legacy source was restored by import")
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Hello World": "hello-world",
		"资源 A":        "a",
		"   ":         "",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q)=%q want %q", in, got, want)
		}
	}
}
