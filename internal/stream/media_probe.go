package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"kvideo/internal/model"
)

const (
	manifestProbeLimit = 1 << 20
	segmentProbeLimit  = 256 << 10
)

type mediaSample struct {
	body        []byte
	url         *url.URL
	ttfb        time.Duration
	status      int
	contentType string
}

type mediaPlaylist struct {
	manifest   *Manifest
	url        *url.URL
	text       string
	resolution string
	variants   int
}

func (p *Prober) sample(ctx context.Context, uri *url.URL, headers map[string]string, limit int64, ranged bool) (mediaSample, error) {
	if _, err := p.guard.Validate(uri.String()); err != nil {
		return mediaSample{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri.String(), nil)
	if err != nil {
		return mediaSample{}, err
	}
	req.Header.Set("User-Agent", defaultUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", uri.Scheme+"://"+uri.Host+"/")
	applyHeaders(req, headers)
	if ranged {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", limit-1))
	}
	started := time.Now()
	resp, err := p.secure.Do(req)
	if err != nil {
		return mediaSample{}, err
	}
	defer resp.Body.Close()
	result := mediaSample{url: resp.Request.URL, ttfb: time.Since(started), status: resp.StatusCode, contentType: resp.Header.Get("Content-Type")}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	result.body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	return result, err
}

func playlistText(body []byte) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(body)), "\ufeff"))
}

func (p *Prober) mediaPlaylist(ctx context.Context, initial mediaSample, headers map[string]string, depth int) (mediaPlaylist, error) {
	text := playlistText(initial.body)
	if len(initial.body) > manifestProbeLimit || !strings.HasPrefix(text, "#EXTM3U") {
		return mediaPlaylist{}, fmt.Errorf("invalid HLS playlist")
	}
	m := ParseManifest(text)
	if len(m.Segments) > 0 && !m.Master {
		return mediaPlaylist{manifest: m, url: initial.url, text: text}, nil
	}
	if depth >= 2 || len(m.Variants) == 0 {
		return mediaPlaylist{}, fmt.Errorf("no media segments in HLS playlist")
	}
	best := m.BestVariant(1080)
	var choices []Variant
	if best != nil {
		choices = append(choices, *best)
	}
	for _, v := range m.Variants {
		if len(choices) >= 2 {
			break
		}
		if best == nil || v.URI != best.URI {
			choices = append(choices, v)
		}
	}
	for _, v := range choices {
		uri, err := initial.url.Parse(v.URI)
		if err != nil {
			continue
		}
		variant, err := p.sample(ctx, uri, headers, manifestProbeLimit, false)
		if err != nil {
			continue
		}
		if media, err := p.mediaPlaylist(ctx, variant, headers, depth+1); err == nil {
			media.variants = len(m.Variants)
			if media.resolution == "" {
				media.resolution = v.Resolution
			}
			return media, nil
		}
	}
	return mediaPlaylist{}, fmt.Errorf("no usable HLS rendition")
}

func (p *Prober) sampleRef(ctx context.Context, base *url.URL, ref string, headers map[string]string, limit int64) (mediaSample, error) {
	uri, err := base.Parse(ref)
	if err != nil {
		return mediaSample{}, err
	}
	result, err := p.sample(ctx, uri, headers, limit, true)
	if err != nil && (result.status == 400 || result.status == 403 || result.status == 405 || result.status == 416) {
		return p.sample(ctx, uri, headers, limit, false)
	}
	return result, err
}

func recognizableMedia(body []byte) bool {
	if len(body) >= 12 {
		size := binary.BigEndian.Uint32(body[:4])
		if size >= 8 || size == 1 {
			switch string(body[4:8]) {
			case "ftyp", "styp", "moof", "moov", "sidx", "mdat":
				return true
			}
		}
		if string(body[:4]) == "RIFF" && string(body[8:12]) == "AVI " {
			return true
		}
	}
	for _, prefix := range [][]byte{[]byte("FLV\x01"), []byte("OggS"), {0x1a, 0x45, 0xdf, 0xa3}, {0, 0, 1, 0xba}} {
		if bytes.HasPrefix(body, prefix) && len(body) >= 16 {
			return true
		}
	}
	if len(body) > 7 && body[0] == 0xff && body[1]&0xf6 == 0xf0 {
		return true
	}
	for offset := 0; offset < 188 && offset+376 < len(body); offset++ {
		if body[offset] == 0x47 && body[offset+188] == 0x47 && body[offset+376] == 0x47 {
			return true
		}
	}
	return false
}

func mediaErrorBody(sample mediaSample) bool {
	ctype := strings.ToLower(sample.contentType)
	if strings.Contains(ctype, "html") || strings.Contains(ctype, "json") {
		return true
	}
	prefix := bytes.ToLower(bytes.TrimSpace(sample.body[:min(128, len(sample.body))]))
	return bytes.HasPrefix(prefix, []byte("<!doctype")) || bytes.HasPrefix(prefix, []byte("<html")) ||
		bytes.HasPrefix(prefix, []byte("<?xml")) || bytes.HasPrefix(prefix, []byte("{\""))
}

func (p *Prober) firstSegment(ctx context.Context, media mediaPlaylist, headers map[string]string) (mediaSample, error) {
	m := media.manifest
	if m.MapURI != "" {
		init, err := p.sampleRef(ctx, media.url, m.MapURI, headers, segmentProbeLimit)
		if err != nil || !recognizableMedia(init.body) {
			return mediaSample{}, fmt.Errorf("invalid HLS initialization segment")
		}
	}
	seg, err := p.sampleRef(ctx, media.url, m.Segments[0], headers, segmentProbeLimit)
	if err != nil {
		return seg, err
	}
	if mediaErrorBody(seg) {
		return seg, fmt.Errorf("HLS segment returned a web page")
	}
	if recognizableMedia(seg.body) {
		return seg, nil
	}
	if m.Encrypted && len(m.Keys) > 0 && len(seg.body) >= 16 && strings.Contains(media.text, "METHOD=AES-128") {
		key, err := p.sampleRef(ctx, media.url, m.Keys[0], headers, 32)
		if err == nil && len(key.body) == 16 {
			return seg, nil
		}
	}
	return seg, fmt.Errorf("HLS segment contains no recognized media")
}

func (p *Prober) playablePlaylist(media mediaPlaylist) (mediaPlaylist, AdInfo) {
	if !p.skipAds || strings.Contains(media.url.RawQuery, "noskip=1") {
		return media, AdInfo{}
	}
	if text, ads := DetectAdsAndStrip(media.text); ads.Detected {
		if parsed := ParseManifest(text); len(parsed.Segments) > 0 {
			media.text, media.manifest = text, parsed
			return media, ads
		}
	}
	return media, AdInfo{}
}

func vodDuration(media mediaPlaylist) float64 {
	if !media.manifest.EndList && !strings.Contains(media.text, "#EXT-X-PLAYLIST-TYPE:VOD") {
		return 0
	}
	var total float64
	for _, d := range media.manifest.Durations {
		if d > 0 && !math.IsInf(d, 0) {
			total += d
		}
	}
	return math.Round(total*10) / 10
}

func startsPlaylist(sample mediaSample) bool {
	return strings.HasPrefix(playlistText(sample.body[:min(128, len(sample.body))]), "#EXTM3U")
}

// Duration reads VOD manifests without loading media segments.
func (p *Prober) Duration(ctx context.Context, raw, sourceID string) (seconds float64, directMedia bool) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	u, err := url.Parse(raw)
	if err != nil {
		return 0, false
	}
	headers := p.sourceHeaders(sourceID)
	initial, err := p.sample(ctx, u, headers, manifestProbeLimit, false)
	if err != nil {
		return 0, false
	}
	if !startsPlaylist(initial) {
		return 0, !mediaErrorBody(initial) && recognizableMedia(initial.body)
	}
	media, err := p.mediaPlaylist(ctx, initial, headers, 0)
	if err != nil {
		return 0, false
	}
	media, _ = p.playablePlaylist(media)
	return vodDuration(media), false
}

func (p *Prober) probe(ctx context.Context, raw string, headers map[string]string) (res model.StreamProbe) {
	res = model.StreamProbe{URL: raw, CheckedAt: time.Now()}
	start := time.Now()
	defer func() { res.TotalMS = int(time.Since(start).Milliseconds()) }()
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	uri, err := url.Parse(raw)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	initial, err := p.sample(ctx, uri, headers, manifestProbeLimit, false)
	res.StatusCode, res.TTFBMS = initial.status, int(initial.ttfb.Milliseconds())
	if err != nil {
		res.Error = err.Error()
		return res
	}
	sample := initial
	if startsPlaylist(initial) {
		res.HLS = true
		media, err := p.mediaPlaylist(ctx, initial, headers, 0)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		media, ads := p.playablePlaylist(media)
		m := media.manifest
		res.Variants, res.Segments = media.variants, len(m.Segments)
		res.Resolution, res.Encrypted = media.resolution, m.Encrypted
		res.DurationS, res.AdBlocks, res.AdSeconds = vodDuration(media), ads.Blocks, ads.RemovedSeconds
		sample, err = p.firstSegment(ctx, media, headers)
		if err != nil {
			if sample.status >= 400 {
				res.StatusCode = sample.status
			}
			res.Error = err.Error()
			return res
		}
	} else if mediaErrorBody(initial) || !recognizableMedia(initial.body) {
		res.Error = "response contains no recognized media"
		return res
	}
	res.OK = true
	if seconds := time.Since(start).Seconds(); seconds > 0 {
		res.Bandwidth = int64(float64(len(sample.body)) / seconds)
	}
	return res
}
