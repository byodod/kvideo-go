package source

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"

	"kvideo/internal/model"
)

// MacCMS XML ("苹果CMS" 旧版接口) parsing. Many older VOD sites return RSS-style
// XML instead of JSON; we detect it from the body and convert to the same
// internal model so the rest of the app does not care.

type xmlRSS struct {
	XMLName xml.Name  `xml:"rss"`
	List    xmlList   `xml:"list"`
}

type xmlList struct {
	Page      string     `xml:"page,attr"`
	PageCount string     `xml:"pagecount,attr"`
	Videos    []xmlVideo `xml:"video"`
}

type xmlVideo struct {
	ID      string    `xml:"id"`
	Name    string    `xml:"name"`
	Pic     string    `xml:"pic"`
	Remarks string    `xml:"remarks"`
	Des     string    `xml:"des"`
	Type    string    `xml:"type"`
	Year    string    `xml:"year"`
	Area    string    `xml:"area"`
	Lang    string    `xml:"lang"`
	Actor   string    `xml:"actor"`
	Director string   `xml:"director"`
	DL      xmlDL     `xml:"dl"`
}

type xmlDL struct {
	Entries []xmlDD `xml:"dd"`
}

type xmlDD struct {
	Flag  string `xml:"flag,attr"`
	Value string `xml:",chardata"`
}

func looksLikeXML(body []byte) bool {
	// Skip a UTF-8 BOM and leading whitespace before deciding.
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	for _, b := range body {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '<':
			return true
		default:
			return false
		}
	}
	return false
}

func parseIntSafe(s string) int {
	var n int
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// parseSearchXML converts a MacCMS XML search response.
func parseSearchXML(body []byte) (*model.SearchResponse, error) {
	var doc xmlRSS
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode xml search: %w", err)
	}
	items := make([]model.VideoItem, 0, len(doc.List.Videos))
	for _, v := range doc.List.Videos {
		if v.ID == "" || v.Name == "" {
			continue
		}
		items = append(items, model.VideoItem{
			ID:      model.FlexString(v.ID),
			Name:    v.Name,
			Pic:     v.Pic,
			TypeName: v.Type,
			Remarks: v.Remarks,
			Year:    v.Year,
			Area:    v.Area,
			Actor:   v.Actor,
			Director: v.Director,
			Content: v.Des,
			Lang:    v.Lang,
		})
	}
	pageCount := parseIntSafe(doc.List.PageCount)
	if pageCount < 1 {
		pageCount = 1
	}
	return &model.SearchResponse{
		Code:      model.FlexInt(1),
		List:      items,
		PageCount: model.FlexInt(pageCount),
		Page:      model.FlexInt(parseIntSafe(doc.List.Page)),
	}, nil
}

// parseDetailXML converts a MacCMS XML detail response.
func parseDetailXML(body []byte) (*model.VideoDetail, error) {
	var doc xmlRSS
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode xml detail: %w", err)
	}
	if len(doc.List.Videos) == 0 {
		return nil, fmt.Errorf("video not found")
	}
	v := doc.List.Videos[0]

	var froms, urls []string
	for _, dd := range v.DL.Entries {
		if strings.TrimSpace(dd.Value) == "" {
			continue
		}
		froms = append(froms, strings.TrimSpace(dd.Flag))
		urls = append(urls, dd.Value)
	}
	playlists := buildPlaylists(strings.Join(froms, "$$$"), strings.Join(urls, "$$$"))
	if len(playlists) == 0 {
		return nil, fmt.Errorf("no playable source in XML detail")
	}
	best := playlists[0]
	for _, pl := range playlists {
		if strings.Contains(strings.ToLower(pl.Code), "m3u8") && len(pl.Episodes) > 0 {
			best = pl
			break
		}
	}
	return &model.VideoDetail{
		ID:         v.ID,
		Name:       v.Name,
		Pic:        v.Pic,
		Remarks:    v.Remarks,
		Year:       v.Year,
		Area:       v.Area,
		Actor:      v.Actor,
		Director:   v.Director,
		Content:    v.Des,
		TypeName:   v.Type,
		Lang:       v.Lang,
		Episodes:   best.Episodes,
		SourceCode: best.Code,
		Playlists:  playlists,
	}, nil
}




