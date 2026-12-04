package source

import (
	"testing"

	"kvideo/internal/model"
)

func TestParseEpisodes(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string // expected URLs in order
		wantN int
	}{
		{"standard", "第01集$http://a/1.m3u8#第02集$http://a/2.m3u8", []string{"http://a/1.m3u8", "http://a/2.m3u8"}, 2},
		{"no name", "http://a/1.m3u8#http://a/2.m3u8", []string{"http://a/1.m3u8", "http://a/2.m3u8"}, 2},
		{"trailing separator", "第1集$http://a/1.m3u8#", []string{"http://a/1.m3u8"}, 1},
		{"empty", "", nil, 0},
		{"double slash cleanup", "第1集$http://a//b//1.m3u8", []string{"http://a/b/1.m3u8"}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseEpisodes(tc.input)
			if len(got) != tc.wantN {
				t.Fatalf("len=%d want %d", len(got), tc.wantN)
			}
			for i, ep := range got {
				if ep.URL != tc.want[i] {
					t.Fatalf("episode %d url=%q want %q", i, ep.URL, tc.want[i])
				}
				if ep.Index != i {
					t.Fatalf("episode %d index=%d", i, ep.Index)
				}
				if ep.Name == "" {
					t.Fatalf("episode %d has empty name", i)
				}
			}
		})
	}
}

func TestBuildPlaylists(t *testing.T) {
	from := "m3u8$$$mp4"
	urls := "第1集$http://a/1.m3u8#第2集$http://a/2.m3u8$$$正片$http://a/mp4.mp4"
	pls := buildPlaylists(from, urls)
	if len(pls) != 2 {
		t.Fatalf("want 2 playlists, got %d", len(pls))
	}
	if pls[0].Code != "m3u8" || len(pls[0].Episodes) != 2 {
		t.Fatalf("first playlist wrong: %+v", pls[0])
	}
	if pls[1].Code != "mp4" || len(pls[1].Episodes) != 1 {
		t.Fatalf("second playlist wrong: %+v", pls[1])
	}
	if pls[0].Name != "HLS 线路" {
		t.Fatalf("unexpected label %q", pls[0].Name)
	}
}

func TestCleanMediaURL(t *testing.T) {
	cases := map[string]string{
		"http://a//b//c.m3u8":     "http://a/b/c.m3u8",
		"https://a.com/x.m3u8":    "https://a.com/x.m3u8",
		"  http://a/b.m3u8  ":     "http://a/b.m3u8",
		"http://a/b.m3u8?x=1//2":  "http://a/b.m3u8?x=1//2",
	}
	for in, want := range cases {
		if got := cleanMediaURL(in); got != want {
			t.Errorf("cleanMediaURL(%q)=%q want %q", in, got, want)
		}
	}
}

func TestSanitizeSources(t *testing.T) {
	if got := sanitize(nil); len(got) != 0 {
		t.Fatalf("empty input should stay empty, got %d", len(got))
	}
	got := sanitize([]model.Source{
		{Name: "A", BaseURL: "http://a/"},
		{Name: "B", BaseURL: ""},
		{Name: "A dup", ID: "src-1", BaseURL: "http://b"},
	})
	if len(got) != 1 {
		t.Fatalf("want 1 valid source, got %d", len(got))
	}
	if got[0].BaseURL != "http://a" {
		t.Fatalf("trailing slash not trimmed: %q", got[0].BaseURL)
	}
	if got[0].ID == "" {
		t.Fatal("id not generated")
	}
}

