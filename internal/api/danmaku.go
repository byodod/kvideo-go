package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"kvideo/internal/model"
)

var (
	danmakuProviderSuffix = regexp.MustCompile(`(?i)([\s】）)\]])from\s+[-\p{L}\p{N}_.]+$`)
	danmakuCategorySuffix = regexp.MustCompile(`【(?:综艺|綜藝|电影|電影|电视剧|電視劇|动漫|動漫|动画|動畫|番剧|纪录片|其他|TV|OVA)】$`)
	danmakuYearSuffix     = regexp.MustCompile(`[（(]((?:18|19|20|21)[0-9]{2})[）)]$`)
	danmakuProviderPrefix = regexp.MustCompile(`^(?:【[a-z0-9_-]+】|\[[a-z0-9_-]+\])`)
	danmakuDate           = regexp.MustCompile(`(20[0-9]{2})[-./年]?(0[1-9]|1[0-2])[-./月]?(0[1-9]|[12][0-9]|3[01])`)
	danmakuOrdinal        = regexp.MustCompile(`^(?:第|episode|ep|e)?([0-9]{1,3}|[零〇一二两兩三四五六七八九十]+)(?:[集期话話]|$)`)
	danmakuPart           = regexp.MustCompile(`(?:期|集|话|話|日|[0-9])([上中下])(?:半场|半場|集|篇|部|期)?(?:$|[(:、,_-])`)
)

type danmakuEpisode struct {
	ID    model.FlexString `json:"episodeId"`
	Title string           `json:"episodeTitle"`
}

type danmakuSeries struct {
	Title    string           `json:"animeTitle"`
	Episodes []danmakuEpisode `json:"episodes"`
}

type episodeLabel struct {
	text, date, part, extra string
	number                  int
}

func describeEpisode(label string) episodeLabel {
	label = danmakuProviderPrefix.ReplaceAllString(episodeText(label), "")
	info := episodeLabel{text: workTitle(label), number: -1}
	if date := danmakuDate.FindStringSubmatch(label); date != nil {
		day, err := time.Parse("20060102", date[1]+date[2]+date[3])
		if err == nil {
			info.date = day.Format("20060102")
		}
	}
	head, _, _ := strings.Cut(label, ":")
	if part := danmakuPart.FindStringSubmatch(head); part != nil {
		info.part = part[1]
	}
	if ordinal := danmakuOrdinal.FindStringSubmatch(head); ordinal != nil {
		info.number = seasonNumber(ordinal[1])
	}
	for _, extra := range []string{"还有加更", "加更", "先导", "预告", "花絮", "彩蛋", "直拍", "探班", "特别企划", "特辑", "抢先", "好六看好剧", "回顾", "会员版", "精简版"} {
		if strings.Contains(head, extra) {
			info.extra = extra
			break
		}
	}
	return info
}

func danmakuSeriesScore(identity model.WorkIdentity, reference episodeLabel, raw string) int {
	name := strings.TrimSpace(danmakuProviderSuffix.ReplaceAllString(strings.TrimSpace(raw), "$1"))
	name = strings.TrimSpace(danmakuCategorySuffix.ReplaceAllString(name, ""))
	year := danmakuYearSuffix.FindStringSubmatch(name)
	if len(year) != 0 {
		name = strings.TrimSpace(danmakuYearSuffix.ReplaceAllString(name, ""))
	}
	title := workTitle(name)
	if identity.Title == "" {
		return 0
	}
	if reference.date != "" {
		targetYear := reference.date[:4]
		if title == identity.Title+targetYear {
			return 4
		}
		if title == identity.Title {
			if len(year) != 0 && year[1] == targetYear {
				return 4
			}
			return 3
		}
		return 0
	}
	if title != identity.Title || (len(year) != 0 && identity.Year != "" && year[1] != identity.Year) {
		return 0
	}
	return 3
}

func danmakuEpisodeScore(reference, candidate episodeLabel, movie bool) int {
	if reference.text != "" && reference.text == candidate.text {
		return 4
	}
	if reference.part != candidate.part || reference.extra != candidate.extra {
		return 0
	}
	if reference.date != "" && candidate.date != "" {
		if reference.date == candidate.date {
			return 3
		}
		return 0
	}
	if reference.number >= 0 && reference.number == candidate.number {
		return 2
	}
	if movie && candidate.extra == "" && candidate.part == "" && candidate.date == "" &&
		(candidate.number == 1 || candidate.text == "正片" || candidate.text == "全片" || candidate.text == "完整版") {
		return 1
	}
	return 0
}

type danmakuMatch struct {
	id    string
	score int
}

func matchDanmaku(selection playSelection, titles []danmakuSeries) []danmakuMatch {
	identity := identifyWork(selection.detail.Name, selection.detail.Year, selection.detail.TypeName)
	movie := identity.Kind == "movie" && len(selection.episodes) == 1
	if selection.episode.InferredName && !movie {
		return nil
	}
	reference := describeEpisode(selection.episode.Name)
	var matches []danmakuMatch
	for _, title := range titles {
		titleScore := danmakuSeriesScore(identity, reference, title.Title)
		if titleScore == 0 {
			continue
		}
		for _, ep := range title.Episodes {
			if score := danmakuEpisodeScore(reference, describeEpisode(ep.Title), movie); score > 0 && ep.ID != "" {
				matches = append(matches, danmakuMatch{id: ep.ID.String(), score: 5*score + titleScore})
			}
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	return matches
}

type providerComment struct {
	Time   model.FlexString `json:"t"`
	Params string           `json:"p"`
	Text   string           `json:"m"`
}

type overlayComment struct {
	Time  float64 `json:"t"`
	Text  string  `json:"text"`
	Color string  `json:"color"`
}

func overlayComments(comments []providerComment) []overlayComment {
	const maxComments = 20_000
	out := make([]overlayComment, 0, min(maxComments, len(comments)))
	for _, comment := range comments {
		fields := strings.SplitN(comment.Params, ",", 4)
		stamp, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			stamp, err = strconv.ParseFloat(comment.Time.String(), 64)
		}
		text := strings.TrimSpace(comment.Text)
		if err != nil || math.IsNaN(stamp) || math.IsInf(stamp, 0) || stamp < 0 || text == "" {
			continue
		}
		color := "#ffffff"
		if len(fields) >= 3 {
			if value, err := strconv.ParseUint(fields[2], 10, 32); err == nil {
				hex := strconv.FormatUint(value&0xffffff, 16)
				color = "#" + strings.Repeat("0", 6-len(hex)) + hex
			}
		}
		runes := []rune(text)
		out = append(out, overlayComment{Time: stamp, Text: string(runes[:min(len(runes), 80)]), Color: color})
		if len(out) >= maxComments {
			break
		}
	}
	return out
}

func (s *Server) readDanmaku(ctx context.Context, target string, result any) error {
	resp, err := s.client.Do(ctx, target, map[string]string{"Accept": "application/json", "User-Agent": "KVideo-Go/1.0"}, 14*time.Second)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("danmaku upstream returned an unsuccessful response")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(result)
}

func (s *Server) handleEpisodeDanmaku(w http.ResponseWriter, r *http.Request, base string) {
	selection, ok := s.selectEpisode(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	title := strings.TrimSpace(selection.detail.Name)
	terms := []string{title}
	if alias := workTitle(title); alias != "" && alias != title {
		terms = append(terms, alias)
	}
	tried := make(map[string]bool)
	lookupFailed := false
	for _, term := range terms {
		var found struct {
			Success *bool           `json:"success"`
			Animes  []danmakuSeries `json:"animes"`
		}
		if err := s.readDanmaku(ctx, base+"/api/v2/search/episodes?anime="+url.QueryEscape(term), &found); err != nil || (found.Success != nil && !*found.Success) {
			lookupFailed = true
			continue
		}
		for _, candidate := range matchDanmaku(selection, found.Animes) {
			if tried[candidate.id] || len(tried) >= 3 {
				continue
			}
			tried[candidate.id] = true
			var data struct {
				Success  *bool             `json:"success"`
				Comments []providerComment `json:"comments"`
			}
			target := base + "/api/v2/comment/" + url.PathEscape(candidate.id) + "?withRelated=true"
			if err := s.readDanmaku(ctx, target, &data); err != nil || (data.Success != nil && !*data.Success) {
				lookupFailed = true
				continue
			}
			if comments := overlayComments(data.Comments); len(comments) > 0 {
				w.Header().Set("Cache-Control", "private, no-store")
				writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
				return
			}
		}
	}
	if lookupFailed {
		writeError(w, http.StatusBadGateway, "弹幕服务暂未返回有效结果")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"comments": []overlayComment{}})
}
