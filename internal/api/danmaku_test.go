package api

import (
	"testing"

	"kvideo/internal/model"
)

func TestDanmakuMatchesProviderTitleAndEpisode(t *testing.T) {
	title := &model.VideoDetail{Name: "现在就出发第4季", Year: "2026", TypeName: "大陆综艺"}
	selection := playSelection{detail: title, episode: model.Episode{Name: "第8期上"}}
	titles := []danmakuSeries{
		{Title: "现在就出发 第三季(2026)【综艺】from tencent", Episodes: []danmakuEpisode{{ID: "3", Title: "第8期上"}}},
		{Title: "现在就出发 第四季(2026)【综艺】from tencent", Episodes: []danmakuEpisode{
			{ID: "4", Title: "【qq】 第8期下：下半场"},
			{ID: "5", Title: "【qq】 第8期花絮：幕后"},
			{ID: "6", Title: "【qq】 第9期上：新一期"},
			{ID: "7", Title: "【qq】 第八期上：节目标题"},
		}},
	}
	got := matchDanmaku(selection, titles)
	if len(got) != 1 || got[0].id != "7" {
		t.Fatalf("wrong match %+v, title score %d, reference %+v, candidate %+v", got,
			danmakuSeriesScore(identifyWork(title.Name, title.Year, title.TypeName), describeEpisode(selection.episode.Name), titles[1].Title),
			describeEpisode(selection.episode.Name), describeEpisode(titles[1].Episodes[3].Title))
	}
}

func TestDanmakuFavorMainEpisodeOnTheSameDate(t *testing.T) {
	selection := playSelection{detail: &model.VideoDetail{Name: "你好星期六", Year: "2022", TypeName: "大陆综艺"},
		episode: model.Episode{Name: "第20261128期"}}
	titles := []danmakuSeries{
		{Title: "你好，星期六 竖屏直拍(2026)【综艺】from 360", Episodes: []danmakuEpisode{{ID: "1", Title: "2026-11-28期"}}},
		{Title: "你好，星期六 2026(2026)【综艺】from 360", Episodes: []danmakuEpisode{
			{ID: "2", Title: "【imgo】 加更版：示例 2026-11-28期"},
			{ID: "3", Title: "【imgo】 正片标题 2026-11-29期"},
			{ID: "4", Title: "【imgo】 正片标题 2026-11-28期"},
		}},
	}
	got := matchDanmaku(selection, titles)
	if len(got) != 1 || got[0].id != "4" {
		t.Fatalf("matched another cut: %+v", got)
	}
}

func TestDanmakuKeepsCommentTimestamp(t *testing.T) {
	got := overlayComments([]providerComment{
		{Time: "0", Params: "6.125,1,255,provider", Text: "同行弹幕"},
		{Time: "18.5", Text: "补充弹幕"},
		{Time: "NaN", Text: "忽略"},
	})
	if len(got) != 2 || got[0].Time != 6.125 || got[0].Color != "#0000ff" || got[1].Time != 18.5 {
		t.Fatalf("unexpected overlay: %+v", got)
	}
}
