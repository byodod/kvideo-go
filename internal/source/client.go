// Package source implements MacCMS (苹果CMS v10) API clients with retry,
// TLS fallback and per-source custom headers.
package source

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"kvideo/internal/model"
)

const (
	defaultTimeout = 15 * time.Second
	maxAttempts    = 3
	userAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// SearchResult is the outcome of one search call.
type SearchResult struct {
	Items     []model.VideoItem
	PageCount int
	Latency   time.Duration
}

// Client talks to MacCMS VOD APIs.
type Client struct {
	http     *http.Client
	insecure *http.Client

	mu    sync.Mutex
	relax map[string]bool // hosts known to need InsecureSkipVerify
}

// NewClient builds a client with a tuned transport.
func NewClient() *Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    false,
	}
	trInsecure := tr.Clone()
	trInsecure.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in per host after a cert failure

	return &Client{
		http:     &http.Client{Transport: tr, Timeout: 0},
		insecure: &http.Client{Transport: trInsecure, Timeout: 0},
		relax:    map[string]bool{},
	}
}

// HTTPClient exposes the shared client (used for subscription downloads).
func (c *Client) HTTPClient() *http.Client { return c.http }

// HTTP returns the shared client for a host (insecure variant when needed).
func (c *Client) HTTP(host string) *http.Client {
	c.mu.Lock()
	relax := c.relax[host]
	c.mu.Unlock()
	if relax {
		return c.insecure
	}
	return c.http
}

func (c *Client) relaxHost(host string) {
	c.mu.Lock()
	c.relax[host] = true
	c.mu.Unlock()
}

// Do performs a GET with retries, per-source headers and TLS fallback.
func (c *Client) Do(ctx context.Context, rawURL string, headers map[string]string, timeout time.Duration) (*http.Response, error) {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	host := u.Host

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "*/*")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := c.HTTP(host).Do(req)
		if err != nil {
			cancel()
			lastErr = err
			if isCertError(err) && !c.isRelaxed(host) {
				c.relaxHost(host)
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt < maxAttempts {
				time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
				continue
			}
			return nil, err
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("upstream HTTP %d", resp.StatusCode)
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			cancel()
			if attempt < maxAttempts {
				time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
				continue
			}
			return nil, lastErr
		}

		// Wrap the body so the timeout context stays alive while reading.
		resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
		return resp, nil
	}
	return nil, lastErr
}

func (c *Client) isRelaxed(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relax[host]
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func isCertError(err error) bool {
	var unknownAuthority interface{ Error() string }
	if errors.As(err, &unknownAuthority) {
		s := err.Error()
		return strings.Contains(s, "certificate") || strings.Contains(s, "x509")
	}
	return strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "x509")
}

// Search queries one source.
func (c *Client) Search(ctx context.Context, src model.Source, keyword string, page int) (*SearchResult, error) {
	start := time.Now()
	if page < 1 {
		page = 1
	}
	u, err := url.Parse(src.BaseURL + src.SearchPathOrDefault())
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("ac", "detail")
	q.Set("wd", keyword)
	q.Set("pg", fmt.Sprintf("%d", page))
	u.RawQuery = q.Encode()

	resp, err := c.Do(ctx, u.String(), src.Headers, defaultTimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}

	var decoded *model.SearchResponse
	if looksLikeXML(body) {
		decoded, err = parseSearchXML(body)
		if err != nil {
			return nil, err
		}
	} else {
		var jsonResp model.SearchResponse
		if err := json.Unmarshal(body, &jsonResp); err != nil {
			return nil, fmt.Errorf("decode search json: %w", err)
		}
		if int(jsonResp.Code) != 1 && int(jsonResp.Code) != 0 {
			msg := jsonResp.Msg
			if msg == "" {
				msg = "invalid API response"
			}
			return nil, errors.New(msg)
		}
		decoded = &jsonResp
	}

	items := decoded.List
	for i := range items {
		items[i].Source = src.ID
		items[i].SourceDisplayName = src.Name
	}
	pageCount := int(decoded.PageCount)
	if pageCount < 1 {
		pageCount = 1
	}
	return &SearchResult{Items: items, PageCount: pageCount, Latency: time.Since(start)}, nil
}

// Detail resolves a video id into episodes and playlists.
func (c *Client) Detail(ctx context.Context, src model.Source, id string) (*model.VideoDetail, error) {
	u, err := url.Parse(src.BaseURL + src.DetailPathOrDefault())
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("ac", "detail")
	q.Set("ids", id)
	u.RawQuery = q.Encode()

	resp, err := c.Do(ctx, u.String(), src.Headers, defaultTimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if looksLikeXML(body) {
		d, err := parseDetailXML(body)
		if err != nil {
			return nil, err
		}
		d.Source = src.ID
		return d, nil
	}
	var decoded model.DetailResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("decode detail json: %w", err)
	}
	if int(decoded.Code) != 1 && int(decoded.Code) != 0 {
		return nil, errors.New(decoded.Msg)
	}
	if len(decoded.List) == 0 {
		return nil, errors.New("video not found")
	}
	row := decoded.List[0]

	playlists := buildPlaylists(row.PlayFrom, row.PlayURL)
	if len(playlists) == 0 {
		return nil, errors.New("no playable source in detail response")
	}

	// Prefer a playlist whose code mentions m3u8, else the richest one.
	best := playlists[0]
	for _, pl := range playlists {
		if strings.Contains(strings.ToLower(pl.Code), "m3u8") && len(pl.Episodes) > 0 {
			best = pl
			break
		}
	}

	return &model.VideoDetail{
		ID:         row.ID.String(),
		Name:       row.Name,
		Pic:        row.Pic,
		Remarks:    row.Remarks,
		Year:       row.Year,
		Area:       row.Area,
		Actor:      row.Actor,
		Director:   row.Director,
		Content:    row.Content,
		TypeName:   row.TypeName,
		Lang:       row.Lang,
		Episodes:   best.Episodes,
		Source:     src.ID,
		SourceCode: best.Code,
		Playlists:  playlists,
	}, nil
}

func buildPlaylists(playFrom, playURL string) []model.Playlist {
	if strings.TrimSpace(playURL) == "" {
		return nil
	}
	froms := strings.Split(playFrom, "$$$")
	urls := strings.Split(playURL, "$$$")
	out := make([]model.Playlist, 0, len(urls))
	for i, raw := range urls {
		eps := ParseEpisodes(raw)
		if len(eps) == 0 {
			continue
		}
		code := ""
		if i < len(froms) {
			code = strings.TrimSpace(froms[i])
		}
		out = append(out, model.Playlist{Name: playlistLabel(code, i), Code: code, Episodes: eps})
	}
	return out
}

func playlistLabel(code string, idx int) string {
	c := strings.ToLower(code)
	switch {
	case strings.Contains(c, "m3u8"):
		return "HLS 线路"
	case strings.Contains(c, "mp4"):
		return "MP4 线路"
	default:
		if code != "" {
			return code
		}
		return fmt.Sprintf("线路 %d", idx+1)
	}
}

// ParseEpisodes splits a MacCMS vod_play_url value ("第1集$url#第2集$url").
func ParseEpisodes(raw string) []model.Episode {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "#")
	out := make([]model.Episode, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(strings.TrimSuffix(part, "$"))
		if part == "" {
			continue
		}
		name, link := "", ""
		if idx := strings.Index(part, "$"); idx >= 0 {
			name = strings.TrimSpace(part[:idx])
			link = strings.TrimSpace(part[idx+1:])
		} else {
			link = part
		}
		link = cleanMediaURL(link)
		if link == "" {
			continue
		}
		inferred := name == ""
		if inferred {
			name = fmt.Sprintf("第 %d 集", len(out)+1)
		}
		out = append(out, model.Episode{Name: name, URL: link, Index: len(out), InferredName: inferred})
	}
	return out
}

// cleanMediaURL collapses duplicate slashes outside the scheme and trims junk.
func cleanMediaURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		scheme, rest := raw[:i+3], raw[i+3:]
		for strings.Contains(rest, "//") && !strings.Contains(rest, "?") {
			rest = strings.Replace(rest, "//", "/", 1)
		}
		return scheme + rest
	}
	return raw
}
