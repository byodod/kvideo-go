package api

import (
	"testing"

	"kvideo/internal/model"
)

func TestSameEpisodeAcrossPlaylistOrders(t *testing.T) {
	ref := model.Episode{Name: "第20261128期", URL: "https://primary.example/today"}
	episodes := []model.Episode{
		{Name: "第20240106期", URL: "https://alternate.example/old"},
		{Name: "第20261128期", URL: "https://alternate.example/today"},
		{Name: "第20261128期上", URL: "https://alternate.example/part"},
	}
	got, ok := findEpisode(ref, episodes, false)
	if !ok || got.URL != episodes[1].URL {
		t.Fatalf("wrong episode: %+v", got)
	}
	if _, ok := findEpisode(ref, []model.Episode{episodes[0], episodes[2]}, false); ok {
		t.Fatal("matched another date or a different cut")
	}
	episodes[1].InferredName = true
	if _, ok := findEpisode(ref, episodes, false); ok {
		t.Fatal("matched an inferred name")
	}
}

func TestSameWorkPreservesSeasonAndYear(t *testing.T) {
	show := &model.VideoDetail{Name: "节目 第四季", Year: "2026"}
	if !sameWork(show, &model.VideoDetail{Name: "《节目》第４季", Year: "2026"}) {
		t.Fatal("equivalent season labels did not match")
	}
	for _, other := range []*model.VideoDetail{
		{Name: "节目 第三季", Year: "2026"},
		{Name: "节目 第四季", Year: "2025"},
	} {
		if sameWork(show, other) {
			t.Fatalf("matched another work: %+v", other)
		}
	}
	if !sameEpisode(model.Episode{Name: "第 01 集"}, model.Episode{Name: "E1"}) {
		t.Fatal("equivalent numbered labels did not match")
	}
	if sameWork(&model.VideoDetail{Name: "同名", Year: "2026", TypeName: "剧情片"},
		&model.VideoDetail{Name: "同名", Year: "2026", TypeName: "国产剧"}) {
		t.Fatal("matched a film and a series")
	}
}

func TestKnownReleaseYearAliases(t *testing.T) {
	show := &model.VideoDetail{Name: "射雕英雄传", Year: "2017", TypeName: "国产剧"}
	for _, alias := range []*model.VideoDetail{
		{Name: "射雕英雄传2017", Year: "2017", TypeName: "国产剧"},
		{Name: "射雕英雄传（2017）", TypeName: "国产剧"},
		{Name: "射雕英雄传2017版", TypeName: "国产剧"},
	} {
		if !sameWork(show, alias) {
			t.Fatalf("same release did not match: %+v", alias)
		}
	}
	if sameWork(show, &model.VideoDetail{Name: "射雕英雄传2003", Year: "2003", TypeName: "国产剧"}) {
		t.Fatal("another release matched")
	}
	if got := identifyWork("2012", "2009", "科幻片"); got.Title != "2012" {
		t.Fatalf("numeric movie title changed: %+v", got)
	}
}
