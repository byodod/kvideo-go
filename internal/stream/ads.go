package stream

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// Ad detection for HLS media playlists.
//
// The heuristic is ported from the TypeScript implementation used by the
// original KVideo: split the playlist into blocks on discontinuities, learn the
// "main content" pattern from the largest block, then score every other block
// on URL keywords, filename/path mismatch, duration mismatch, duration-grid
// anomalies and duplicate signatures. Blocks scoring >= threshold are treated
// as advertising and removed from the manifest we serve to the player.

const adThreshold = 5.0

// AdSegment is one media segment together with its playlist line index.
type AdSegment struct {
	URL       string
	Duration  float64
	LineIndex int
}

// AdBlock is a run of segments between discontinuities.
type AdBlock struct {
	Segments  []AdSegment
	StartLine int
	EndLine   int
	HasCue    bool
}

// AdInfo reports what was detected/removed.
type AdInfo struct {
	Detected       bool     `json:"detected"`
	Blocks         int      `json:"blocks"`
	RemovedSeconds float64  `json:"removedSeconds"`
	Reasons        []string `json:"reasons,omitempty"`
}

var adKeywords = []string{
	"advert", "preroll", "midroll", "postroll",
	"dai", "vast", "ima", "adjump", "commercial", "sponsor",
}

// TotalDuration sums EXTINF durations.
func totalDuration(lines []string) float64 {
	var sum float64
	for _, line := range lines {
		if strings.HasPrefix(line, "#EXTINF:") {
			if d, ok := parseExtinf(line); ok {
				sum += d
			}
		}
	}
	return sum
}

func parseExtinf(line string) (float64, bool) {
	rest := strings.TrimPrefix(line, "#EXTINF:")
	if i := strings.IndexByte(rest, ','); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSpace(rest)
	v, err := strconv.ParseFloat(rest, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// DetectAdsAndStrip removes ad blocks from a VOD media playlist.
// It returns the (possibly rewritten) playlist, what was removed, and whether
// anything changed.
func DetectAdsAndStrip(playlist string) (string, AdInfo) {
	info := AdInfo{}
	if !strings.Contains(playlist, "#EXT-X-ENDLIST") {
		// Live playlists: removing segments would break the sliding window.
		return playlist, info
	}
	lines := strings.Split(strings.ReplaceAll(playlist, "\r\n", "\n"), "\n")
	blocks := parseAdBlocks(lines)
	if len(blocks) < 2 {
		return playlist, info
	}

	pattern := learnAdPattern(blocks)
	dups := duplicateSignatureBlocks(blocks)

	remove := make(map[int]bool)
	for i, block := range blocks {
		score := scoreAdBlock(block, pattern, dups[i])
		if score < adThreshold {
			continue
		}
		info.Detected = true
		info.Blocks++
		for _, seg := range block.Segments {
			info.RemovedSeconds += seg.Duration
			if seg.LineIndex-1 >= 0 && strings.HasPrefix(strings.TrimSpace(lines[seg.LineIndex-1]), "#EXTINF:") {
				remove[seg.LineIndex-1] = true
			}
			remove[seg.LineIndex] = true
		}
		for ln := block.StartLine; ln <= block.EndLine && ln < len(lines); ln++ {
			trimmed := strings.TrimSpace(lines[ln])
			if strings.HasPrefix(trimmed, "#EXT-X-CUE-OUT") || strings.HasPrefix(trimmed, "#EXT-X-CUE-IN") {
				remove[ln] = true
			}
		}
		info.Reasons = append(info.Reasons, reasonFor(block, pattern, dups[i]))
	}

	if !info.Detected {
		return playlist, info
	}
	info.RemovedSeconds = math.Round(info.RemovedSeconds*10) / 10

	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if remove[i] {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), info
}

func reasonFor(block AdBlock, p adPattern, dup bool) string {
	switch {
	case block.HasCue:
		return "cue-tag"
	case dup:
		return "duplicate-signature"
	}
	for _, seg := range block.Segments {
		low := strings.ToLower(seg.URL)
		for _, kw := range adKeywords {
			if strings.Contains(low, kw) {
				return "keyword:" + kw
			}
		}
	}
	return "pattern"
}

func parseAdBlocks(lines []string) []AdBlock {
	blocks := []AdBlock{}
	cur := AdBlock{StartLine: 0}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "#EXT-X-CUE-OUT") || strings.HasPrefix(line, "#EXT-X-CUE-IN") {
			cur.HasCue = true
		}
		if line == "#EXT-X-DISCONTINUITY" {
			if len(cur.Segments) > 0 {
				cur.EndLine = i - 1
				blocks = append(blocks, cur)
			}
			cur = AdBlock{StartLine: i + 1}
			continue
		}
		if !strings.HasPrefix(line, "#EXTINF:") {
			continue
		}
		d, _ := parseExtinf(line)
		url := ""
		if i+1 < len(lines) {
			url = strings.TrimSpace(lines[i+1])
		}
		if url != "" && !strings.HasPrefix(url, "#") {
			cur.Segments = append(cur.Segments, AdSegment{URL: url, Duration: d, LineIndex: i + 1})
		}
	}
	if len(cur.Segments) > 0 {
		cur.EndLine = len(lines) - 1
		blocks = append(blocks, cur)
	}
	return blocks
}

func learnAdPattern(blocks []AdBlock) adPattern {
	var main AdBlock
	for _, b := range blocks {
		if len(b.Segments) > len(main.Segments) {
			main = b
		}
	}
	p := adPattern{}
	if len(main.Segments) == 0 {
		return p
	}

	names := make([]string, 0, len(main.Segments))
	var total float64
	for _, s := range main.Segments {
		names = append(names, filenameOf(s.URL))
		total += s.Duration
	}
	p.Prefix = commonPrefix(names)
	p.AvgDuration = total / float64(len(main.Segments))
	p.PathPrefix, p.Origin = locationOf(main.Segments[0].URL)
	p.NTSC = dominantNTSC(main.Segments)
	p.Film24 = dominantFilm24(main.Segments)
	return p
}

type adPattern struct {
	Prefix      string
	AvgDuration float64
	PathPrefix  string
	Origin      string
	NTSC        bool
	Film24      bool
}

func scoreAdBlock(b AdBlock, p adPattern, dup bool) float64 {
	if b.HasCue || dup {
		return 10
	}
	score := 0.0

	for _, seg := range b.Segments {
		low := strings.ToLower(seg.URL)
		for _, kw := range adKeywords {
			if strings.Contains(low, kw) {
				score += 2.5
				break
			}
		}
	}

	// All segment filenames diverge from the main content prefix.
	if len(p.Prefix) >= 2 && len(b.Segments) > 0 {
		all := true
		for _, seg := range b.Segments {
			if strings.HasPrefix(filenameOf(seg.URL), p.Prefix) {
				all = false
				break
			}
		}
		if all {
			score += 1.5
		}
	}

	// All segments live on a different path or origin.
	if len(b.Segments) > 0 && (p.PathPrefix != "" || p.Origin != "") {
		pathDiff, originDiff := true, true
		for _, seg := range b.Segments {
			pp, oo := locationOf(seg.URL)
			if pp == p.PathPrefix {
				pathDiff = false
			}
			if oo == "" || p.Origin == "" || oo == p.Origin {
				originDiff = false
			}
		}
		if pathDiff {
			score += 5
		} else if originDiff {
			score += 3.5
		}
	}

	// Average duration deviates strongly from the main content.
	if p.AvgDuration > 0 && len(b.Segments) > 0 && len(b.Segments) <= 6 {
		var sum float64
		for _, seg := range b.Segments {
			sum += seg.Duration
		}
		ratio := (sum / float64(len(b.Segments))) / p.AvgDuration
		if ratio < 0.6 || ratio > 1.8 {
			score += 1.5
		}
	}

	// Duration grid anomaly.
	if !p.NTSC && isSmallNTSC(b.Segments) {
		score += 3.5
	}
	if p.Film24 && isSmallIntegerDurations(b.Segments) {
		score += 3.5
	}
	return score
}

func duplicateSignatureBlocks(blocks []AdBlock) map[int]bool {
	out := map[int]bool{}
	if len(blocks) < 2 {
		return out
	}
	mainIdx, maxSegs := -1, 0
	for i, b := range blocks {
		if len(b.Segments) > maxSegs {
			maxSegs = len(b.Segments)
			mainIdx = i
		}
	}
	var mainAvg float64
	if mainIdx >= 0 && maxSegs > 0 {
		var sum float64
		for _, s := range blocks[mainIdx].Segments {
			sum += s.Duration
		}
		mainAvg = sum / float64(maxSegs)
	}

	bySig := map[string][]int{}
	for i, b := range blocks {
		if len(b.Segments) < 3 {
			continue
		}
		first := b.Segments[0].Duration
		uniform := true
		for _, s := range b.Segments {
			if math.Abs(s.Duration-first) >= 0.005 {
				uniform = false
				break
			}
		}
		if uniform && mainAvg > 0 && math.Abs(first-mainAvg) < 0.05 {
			continue
		}
		parts := make([]string, len(b.Segments))
		for j, s := range b.Segments {
			parts[j] = strconv.FormatFloat(s.Duration, 'f', 3, 64)
		}
		sig := strings.Join(parts, ",")
		bySig[sig] = append(bySig[sig], i)
	}

	maxOcc := int(math.Max(2, math.Floor(float64(len(blocks))*0.3)))
	for _, idxs := range bySig {
		if len(idxs) < 2 || len(idxs) > maxOcc {
			continue
		}
		for _, i := range idxs {
			if i != mainIdx && len(blocks[i].Segments) < int(float64(maxSegs)*0.8) {
				out[i] = true
			}
		}
	}
	return out
}

const (
	ntscFractions = "33,67,133,167,233,267,333,367,433,467,533,567,633,667,733,767,833,867,933,967"
	filmFractions = "2,4,6,8,12,16,20,24"
)

func msFraction(d float64) int {
	frac := math.Abs(d - math.Trunc(d))
	return int(math.Round(frac*1000)) % 1000
}

func fractionSet(csv string) map[int]bool {
	set := map[int]bool{}
	for _, part := range strings.Split(csv, ",") {
		var n int
		for _, r := range part {
			n = n*10 + int(r-'0')
		}
		set[n] = true
	}
	return set
}

var (
	ntscSet = fractionSet(ntscFractions)
	filmSet = fractionSet(filmFractions)
)

func matchingRatio(segs []AdSegment, set map[int]bool) float64 {
	if len(segs) == 0 {
		return 0
	}
	matches := 0
	for _, s := range segs {
		if set[msFraction(s.Duration)] {
			matches++
		}
	}
	return float64(matches) / float64(len(segs))
}

func dominantNTSC(segs []AdSegment) bool {
	return len(segs) >= 4 && matchingRatio(segs, ntscSet) > 0.3
}

func dominantFilm24(segs []AdSegment) bool {
	return len(segs) >= 4 && matchingRatio(segs, filmSet) > 0.35
}

func isSmallNTSC(segs []AdSegment) bool {
	return len(segs) >= 2 && len(segs) <= 10 && matchingRatio(segs, ntscSet) >= 0.8
}

func isSmallIntegerDurations(segs []AdSegment) bool {
	if len(segs) < 2 || len(segs) > 10 {
		return false
	}
	ints := 0
	for _, s := range segs {
		if msFraction(s.Duration) == 0 {
			ints++
		}
	}
	return ints >= 2 && float64(ints)/float64(len(segs)) >= 0.75
}

func filenameOf(raw string) string {
	u := raw
	if i := strings.Index(u, "://"); i >= 0 {
		if q := strings.IndexAny(u[i+3:], "?#"); q >= 0 {
			u = u[:i+3+q]
		}
		if j := strings.LastIndex(u, "/"); j >= 0 {
			return u[j+1:]
		}
		return u
	}
	if j := strings.LastIndex(u, "/"); j >= 0 {
		return u[j+1:]
	}
	return u
}

func locationOf(raw string) (pathPrefix, origin string) {
	u := raw
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			origin = u[:i+3] + rest[:j]
			path := rest[j:]
			if k := strings.LastIndex(path, "/"); k >= 0 {
				return path[:k+1], origin
			}
			return "/", origin
		}
		return "/", u
	}
	if k := strings.LastIndex(u, "/"); k >= 0 {
		return u[:k+1], ""
	}
	return "", ""
}

func commonPrefix(items []string) string {
	if len(items) < 2 {
		return ""
	}
	prefix := items[0]
	for _, it := range items[1:] {
		for !strings.HasPrefix(it, prefix) {
			prefix = prefix[:len(prefix)-1]
			if prefix == "" {
				return ""
			}
		}
	}
	return prefix
}

// sortBlocks is kept for potential debugging/tests.
func sortBlocks(blocks []AdBlock) {
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].StartLine < blocks[j].StartLine })
}

