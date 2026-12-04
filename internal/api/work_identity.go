package api

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"kvideo/internal/model"
)

const releaseYearPattern = `(?:18|19|20|21)[0-9]{2}`

var workYear = regexp.MustCompile(releaseYearPattern)
var titledYear = regexp.MustCompile(`(?:[(（\[【]\s*` + releaseYearPattern + `\s*[)）\]】]|\s+` + releaseYearPattern + `|` + releaseYearPattern + `年?版)$`)
var seasonLabel = regexp.MustCompile(`第([0-9零〇一二两兩三四五六七八九十]+)([季部篇])`)

func workTitle(name string) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune("·・:：-—_()（）[]【】《》,，.。!！?？", r) {
			return -1
		}
		return r
	}, episodeText(name))
	return seasonLabel.ReplaceAllStringFunc(name, func(label string) string {
		parts := seasonLabel.FindStringSubmatch(label)
		if number := seasonNumber(parts[1]); number > 0 {
			return "第" + strconv.Itoa(number) + parts[2]
		}
		return label
	})
}

func seasonNumber(label string) int {
	if n, err := strconv.Atoi(label); err == nil {
		return n
	}
	label = strings.NewReplacer("两", "二", "兩", "二", "〇", "零").Replace(label)
	digit := func(s string) int {
		for n, r := range []rune("零一二三四五六七八九") {
			if s == string(r) {
				return n
			}
		}
		return -1
	}
	tens, ones, ok := strings.Cut(label, "十")
	if !ok {
		return digit(label)
	}
	high, low := 1, 0
	if tens != "" {
		high = digit(tens)
	}
	if ones != "" {
		low = digit(ones)
	}
	if high < 1 || low < 0 {
		return 0
	}
	return high*10 + low
}

func identifyWork(name, year, category string) model.WorkIdentity {
	name = strings.TrimSpace(name)
	id := model.WorkIdentity{Year: workYear.FindString(year)}
	if suffix := titledYear.FindString(name); suffix != "" {
		base := strings.TrimSpace(strings.TrimSuffix(name, suffix))
		labelYear := workYear.FindString(suffix)
		if base != "" && (id.Year == "" || id.Year == labelYear) {
			name, id.Year = base, labelYear
		}
	} else if id.Year != "" && strings.HasSuffix(name, id.Year) {
		base := strings.TrimSpace(strings.TrimSuffix(name, id.Year))
		r, _ := utf8.DecodeLastRuneInString(base)
		if unicode.IsLetter(r) {
			name = base
		}
	}
	id.Title = workTitle(name)
	kind := episodeText(category)
	switch {
	case strings.Contains(kind, "解说"), strings.Contains(kind, "解說"):
		id.Kind = "recap"
	case strings.Contains(kind, "综艺"), strings.Contains(kind, "綜藝"), strings.Contains(kind, "真人秀"):
		id.Kind = "variety"
	case strings.Contains(kind, "动漫"), strings.Contains(kind, "動漫"), strings.Contains(kind, "动画"), strings.Contains(kind, "動畫"):
		id.Kind = "animation"
	case strings.Contains(kind, "纪录"), strings.Contains(kind, "紀錄"):
		id.Kind = "documentary"
	case strings.Contains(kind, "短剧"), strings.Contains(kind, "短劇"):
		id.Kind = "short-series"
	case strings.Contains(kind, "电影"), strings.Contains(kind, "電影"), strings.HasSuffix(kind, "片"):
		id.Kind = "movie"
	case strings.HasSuffix(kind, "剧"), strings.HasSuffix(kind, "劇"), strings.Contains(kind, "电视剧"), strings.Contains(kind, "電視劇"):
		id.Kind = "series"
	}
	return id
}

func compatibleWorks(a, b model.WorkIdentity) bool {
	return a.Title != "" && a.Title == b.Title &&
		(a.Year == "" || b.Year == "" || a.Year == b.Year) &&
		(a.Kind == "" || b.Kind == "" || a.Kind == b.Kind)
}

func sameWork(reference, candidate *model.VideoDetail) bool {
	return compatibleWorks(
		identifyWork(reference.Name, reference.Year, reference.TypeName),
		identifyWork(candidate.Name, candidate.Year, candidate.TypeName),
	)
}
