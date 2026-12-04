// Package model contains the wire types shared by the aggregator, the HTTP API
// and the web UI. Field names mirror the MacCMS (苹果CMS) conventions used by
// virtually every Chinese VOD API so that upstream JSON can be decoded with
// minimal transformation.
package model

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// FlexInt tolerates upstream APIs that emit numbers as strings (page="1").
type FlexInt int

// UnmarshalJSON accepts numbers, numeric strings and null.
func (f *FlexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		n, _ := strconv.Atoi(strings.TrimSpace(s))
		*f = FlexInt(n)
		return nil
	}
	var n float64
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = FlexInt(int(n))
	return nil
}

// FlexString tolerates upstream APIs that emit numeric or string IDs.
type FlexString string

// UnmarshalJSON accepts numbers, strings and null.
func (f *FlexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = FlexString(s)
		return nil
	}
	*f = FlexString(bytes.Trim(b, `"`))
	return nil
}

// String returns the underlying value.
func (f FlexString) String() string { return string(f) }

const SourceTelegram = "telegram"

// Source is one configured VOD API endpoint.
type Source struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	BaseURL    string            `json:"baseUrl"`
	Kind       string            `json:"kind,omitempty"` // identifies retired Telegram entries in older configs
	SearchPath string            `json:"searchPath,omitempty"`
	DetailPath string            `json:"detailPath,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Priority   int               `json:"priority,omitempty"`
	Group      string            `json:"group,omitempty"` // normal | premium
	Enabled    *bool             `json:"enabled,omitempty"`
	// Optional per-source probing overrides.
	Probe *SourceProbe `json:"probe,omitempty"`
}

// SourceProbe tunes active probing for a single source.
type SourceProbe struct {
	Disabled   bool   `json:"disabled,omitempty"`
	Canary     string `json:"canary,omitempty"`     // keyword used by the active probe
	IntervalMS int    `json:"intervalMs,omitempty"` // 0 = use global default
}

// IsEnabled reports whether the source is switched on (default true).
func (s Source) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

func (s Source) IsTelegram() bool { return s.Kind == SourceTelegram }

// GroupOrDefault normalises the group name.
func (s Source) GroupOrDefault() string {
	if s.Group == "" {
		return "normal"
	}
	return s.Group
}

// SearchPathOrDefault returns the MacCMS search path.
func (s Source) SearchPathOrDefault() string {
	if s.SearchPath == "" {
		return "/provide/vod"
	}
	return s.SearchPath
}

// DetailPathOrDefault returns the MacCMS detail path.
func (s Source) DetailPathOrDefault() string {
	if s.DetailPath == "" {
		return "/provide/vod"
	}
	return s.DetailPath
}

// WorkIdentity carries the attributes used to group records for the same work.
type WorkIdentity struct {
	Title string `json:"title"`
	Year  string `json:"year,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

// VideoItem is one search result.
type VideoItem struct {
	ID                FlexString    `json:"vod_id"`
	Name              string        `json:"vod_name"`
	Pic               string        `json:"vod_pic,omitempty"`
	TypeName          string        `json:"type_name,omitempty"`
	Remarks           string        `json:"vod_remarks,omitempty"`
	Year              string        `json:"vod_year,omitempty"`
	Area              string        `json:"vod_area,omitempty"`
	Actor             string        `json:"vod_actor,omitempty"`
	Director          string        `json:"vod_director,omitempty"`
	Content           string        `json:"vod_content,omitempty"`
	Lang              string        `json:"vod_lang,omitempty"`
	Source            string        `json:"source"`
	SourceDisplayName string        `json:"sourceDisplayName,omitempty"`
	SourceHealthScore float64       `json:"sourceHealth,omitempty"`
	Latency           int           `json:"latency,omitempty"`
	Work              *WorkIdentity `json:"work,omitempty"`
}

// Episode is one playable episode inside a detail response.
type Episode struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Index        int    `json:"index"`
	InferredName bool   `json:"inferredName,omitempty"`
}

// VideoDetail is the resolved detail payload.
type VideoDetail struct {
	ID         string    `json:"vod_id"`
	Name       string    `json:"vod_name"`
	Pic        string    `json:"vod_pic"`
	Remarks    string    `json:"vod_remarks,omitempty"`
	Year       string    `json:"vod_year,omitempty"`
	Area       string    `json:"vod_area,omitempty"`
	Actor      string    `json:"vod_actor,omitempty"`
	Director   string    `json:"vod_director,omitempty"`
	Content    string    `json:"vod_content,omitempty"`
	TypeName   string    `json:"type_name,omitempty"`
	Lang       string    `json:"vod_lang,omitempty"`
	Episodes   []Episode `json:"episodes"`
	Source     string    `json:"source"`
	SourceCode string    `json:"source_code"`
	// Playlists holds every play_from/play_url group so the UI can offer a
	// fallback line when the preferred one is degraded.
	Playlists []Playlist `json:"playlists,omitempty"`
}

// Playlist is one "线路" (播放源线路) inside a detail payload.
type Playlist struct {
	Name     string    `json:"name"`
	Code     string    `json:"code"`
	Episodes []Episode `json:"episodes"`
}

// Upstream response envelopes.

// SearchResponse is the MacCMS search envelope.
// Field types vary between sites (page may be "1" or 1), so the numeric
// fields use FlexInt and the list items decode themselves tolerantly.
type SearchResponse struct {
	Code      FlexInt     `json:"code"`
	Msg       string      `json:"msg"`
	Page      FlexInt     `json:"page"`
	PageCount FlexInt     `json:"pagecount"`
	Limit     FlexString  `json:"limit"`
	Total     FlexInt     `json:"total"`
	List      []VideoItem `json:"list"`
}

// DetailResponse is the MacCMS detail envelope.
type DetailResponse struct {
	Code FlexInt          `json:"code"`
	Msg  string           `json:"msg"`
	List []DetailListItem `json:"list"`
}

// DetailListItem mirrors the raw MacCMS detail row.
type DetailListItem struct {
	ID       FlexString `json:"vod_id"`
	Name     string     `json:"vod_name"`
	Pic      string     `json:"vod_pic"`
	Remarks  string     `json:"vod_remarks"`
	Year     string     `json:"vod_year"`
	Area     string     `json:"vod_area"`
	Actor    string     `json:"vod_actor"`
	Director string     `json:"vod_director"`
	Content  string     `json:"vod_content"`
	TypeName string     `json:"type_name"`
	Lang     string     `json:"vod_lang"`
	PlayFrom string     `json:"vod_play_from"`
	PlayURL  string     `json:"vod_play_url"`
}

// UnmarshalJSON accepts numeric/string/array values for any detail field.
func (d *DetailListItem) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	str := func(key string) string { return ScalarToString(raw[key]) }
	d.ID = FlexString(str("vod_id"))
	d.Name = str("vod_name")
	d.Pic = str("vod_pic")
	d.Remarks = str("vod_remarks")
	d.Year = str("vod_year")
	d.Area = str("vod_area")
	d.Actor = str("vod_actor")
	d.Director = str("vod_director")
	d.Content = str("vod_content")
	d.TypeName = str("type_name")
	d.Lang = str("vod_lang")
	d.PlayFrom = str("vod_play_from")
	d.PlayURL = str("vod_play_url")
	return nil
}

// UnmarshalJSON accepts numbers where strings are expected and vice versa, as
// real-world MacCMS deployments are inconsistent about scalar types.
func (v *VideoItem) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	str := func(key string) string { return ScalarToString(raw[key]) }
	v.ID = FlexString(str("vod_id"))
	v.Name = str("vod_name")
	v.Pic = str("vod_pic")
	v.TypeName = str("type_name")
	v.Remarks = str("vod_remarks")
	v.Year = str("vod_year")
	v.Area = str("vod_area")
	v.Actor = str("vod_actor")
	v.Director = str("vod_director")
	v.Content = str("vod_content")
	v.Lang = str("vod_lang")
	v.Source = str("source")
	v.SourceDisplayName = str("sourceDisplayName")
	return nil
}

// ScalarToString converts a JSON scalar (string/number/bool/null/array) into a
// display string. Arrays are kept as their raw JSON text.
func ScalarToString(raw json.RawMessage) string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return ""
	}
	switch t[0] {
	case '"':
		var s string
		if err := json.Unmarshal(t, &s); err == nil {
			return s
		}
		return string(t)
	case '{', '[':
		return string(t)
	default:
		return string(t)
	}
}

// Health is the exposed source health snapshot.
type Health struct {
	SourceID     string    `json:"sourceId"`
	Name         string    `json:"name"`
	Score        float64   `json:"score"`     // 0..100, higher is better
	State        string    `json:"state"`     // closed | half-open | open
	LatencyMS    int       `json:"latencyMs"` // EWMA
	Samples      int       `json:"samples"`
	SuccessRate  float64   `json:"successRate"` // 0..1 over recent window
	FailStreak   int       `json:"failStreak"`
	LastError    string    `json:"lastError,omitempty"`
	LastProbe    time.Time `json:"lastProbe,omitempty"`
	ProbeLatency int       `json:"probeLatencyMs,omitempty"`
	ProbeOK      bool      `json:"probeOk"`
	StreamProbes int       `json:"streamProbes"`
	StreamOKRate float64   `json:"streamOkRate"`
}

// PlayCandidate is one playable line returned by the resolver.
type PlayCandidate struct {
	Source      string  `json:"source"`
	SourceName  string  `json:"sourceName"`
	Playlist    string  `json:"playlist"`
	EpisodeName string  `json:"episodeName"`
	URL         string  `json:"url"`
	ProxiedURL  string  `json:"proxiedUrl"`
	Score       float64 `json:"score"`
	TTFBMS      int     `json:"ttfbMs,omitempty"`
	Bandwidth   int64   `json:"bandwidthBps,omitempty"`
	Resolution  string  `json:"resolution,omitempty"`
	Healthy     bool    `json:"healthy"`
	HLS         bool    `json:"hls,omitempty"`
	DurationS   float64 `json:"durationS,omitempty"`
	AdBlocks    int     `json:"adBlocks,omitempty"`
	AdSeconds   float64 `json:"adSeconds,omitempty"`
	Error       string  `json:"error,omitempty"`
}

// StreamProbe is the result of probing one media URL.
type StreamProbe struct {
	URL        string    `json:"url"`
	OK         bool      `json:"ok"`
	HLS        bool      `json:"hls,omitempty"`
	StatusCode int       `json:"statusCode"`
	TTFBMS     int       `json:"ttfbMs"`
	TotalMS    int       `json:"totalMs"`
	Bandwidth  int64     `json:"bandwidthBps"`
	Resolution string    `json:"resolution,omitempty"`
	Variants   int       `json:"variants"`
	Segments   int       `json:"segments"`
	Encrypted  bool      `json:"encrypted"`
	DurationS  float64   `json:"durationS,omitempty"`
	AdBlocks   int       `json:"adBlocks,omitempty"`
	AdSeconds  float64   `json:"adSeconds,omitempty"`
	Error      string    `json:"error,omitempty"`
	CheckedAt  time.Time `json:"checkedAt"`
}
