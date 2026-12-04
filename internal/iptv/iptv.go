// Package iptv parses live-TV playlists in the formats commonly used by the
// TVBox ecosystem: M3U/M3U8, plain-text "channel,url" lists, and JSON.
package iptv

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Channel is one normalised live channel.
type Channel struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Logo  string `json:"logo,omitempty"`
	Group string `json:"group,omitempty"`
}

// Format names returned by Detect.
const (
	FormatM3U  = "m3u"
	FormatTXT  = "txt"
	FormatJSON = "json"
)

var attrRe = regexp.MustCompile(`([\w-]+)="([^"]*)"`)

// Detect guesses the playlist format from the content.
func Detect(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "#EXTM3U") || strings.Contains(trimmed, "#EXTINF") {
		return FormatM3U
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return FormatJSON
	}
	return FormatTXT
}

// Parse auto-detects the format and returns channels.
func Parse(text string) ([]Channel, string) {
	switch Detect(text) {
	case FormatM3U:
		return ParseM3U(text), FormatM3U
	case FormatJSON:
		channels := ParseJSON(text)
		if len(channels) > 0 {
			return channels, FormatJSON
		}
		// Fall back: some "JSON" payloads are actually TXT with braces.
		return ParseTXT(text), FormatTXT
	default:
		return ParseTXT(text), FormatTXT
	}
}

// ParseM3U parses an extended M3U playlist.
func ParseM3U(text string) []Channel {
	var out []Channel
	var pending *Channel
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			attrs := map[string]string{}
			for _, m := range attrRe.FindAllStringSubmatch(line, -1) {
				attrs[strings.ToLower(m[1])] = m[2]
			}
			name := ""
			if i := strings.LastIndex(line, ","); i >= 0 {
				name = strings.TrimSpace(line[i+1:])
			}
			if name == "" {
				name = attrs["tvg-name"]
			}
			pending = &Channel{
				Name:  firstNonEmpty(attrs["tvg-name"], name),
				Logo:  attrs["tvg-logo"],
				Group: attrs["group-title"],
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pending != nil && isURL(line) {
			pending.URL = line
			out = append(out, *pending)
			pending = nil
		}
	}
	return out
}

// ParseTXT parses the "频道名,地址" text format, including "#genre#" groups.
func ParseTXT(text string) []Channel {
	var out []Channel
	group := ""
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#genre#") {
			group = strings.TrimSpace(strings.TrimPrefix(line, "#genre#"))
			group = strings.Trim(group, ",，")
			continue
		}
		// TVBox style writes the group as "组名,#genre#".
		if lower := strings.ToLower(line); strings.HasSuffix(lower, ",#genre#") {
			group = strings.TrimSpace(line[:len(line)-len(",#genre#")])
			group = strings.Trim(group, ",，")
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ",", 2)
		if len(parts) != 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		url := strings.TrimSpace(parts[1])
		// Some lists append per-channel headers after '$'.
		if i := strings.Index(url, "$"); i > 0 {
			url = url[:i]
		}
		if name == "" || !isURL(url) {
			continue
		}
		out = append(out, Channel{Name: name, URL: url, Group: group})
	}
	return out
}

// ParseJSON handles the two shapes used by TVBox-style configs:
//
//	{"lives":[{"name":"组","channels":[{"name":"台","urls":["u1","u2"]}]}]}
//	[{"name":"台","url":"u"}]
func ParseJSON(text string) []Channel {
	var tvbox struct {
		Lives []struct {
			Name     string `json:"name"`
			Channels []struct {
				Name string   `json:"name"`
				URLs []string `json:"urls"`
				URL  string   `json:"url"`
			} `json:"channels"`
		} `json:"lives"`
	}
	if err := json.Unmarshal([]byte(text), &tvbox); err == nil && len(tvbox.Lives) > 0 {
		var out []Channel
		for _, live := range tvbox.Lives {
			for _, ch := range live.Channels {
				urls := ch.URLs
				if len(urls) == 0 && ch.URL != "" {
					urls = []string{ch.URL}
				}
				if len(urls) == 0 {
					continue
				}
				out = append(out, Channel{Name: ch.Name, URL: urls[0], Group: live.Name})
			}
		}
		return out
	}

	var list []struct {
		Name  string `json:"name"`
		URL   string `json:"url"`
		Logo  string `json:"logo"`
		Group string `json:"group"`
	}
	if err := json.Unmarshal([]byte(text), &list); err == nil {
		var out []Channel
		for _, ch := range list {
			if ch.Name == "" || !isURL(ch.URL) {
				continue
			}
			out = append(out, Channel{Name: ch.Name, URL: ch.URL, Logo: ch.Logo, Group: ch.Group})
		}
		return out
	}
	return nil
}

func isURL(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "rtmp://") || strings.HasPrefix(lower, "rtsp://") ||
		strings.HasPrefix(lower, "udp://") || strings.HasPrefix(lower, "rtp://")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
