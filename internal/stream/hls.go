package stream

import (
	"strconv"
	"strings"
)

// Variant is one rendition advertised by a master playlist.
type Variant struct {
	URI        string
	Bandwidth  int
	Resolution string
	Width      int
	Height     int
	Codecs     string
	Audio      string
}

// Manifest is a parsed HLS playlist (master or media).
type Manifest struct {
	Master        bool
	Variants      []Variant
	Segments      []string
	Durations     []float64
	Keys          []string
	MapURI        string
	Media         []string
	TargetDur     float64
	Encrypted     bool
	EndList       bool
	Live          bool
}

// ParseManifest parses an m3u8 body.
func ParseManifest(body string) *Manifest {
	m := &Manifest{}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")

	var pendingVariant *Variant
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			v := parseStreamInf(line)
			pendingVariant = &v
			m.Master = true
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-KEY:") {
			if uri := attrURI(line); uri != "" {
				m.Keys = append(m.Keys, uri)
				if !strings.Contains(line, "METHOD=NONE") {
					m.Encrypted = true
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			if uri := attrURI(line); uri != "" {
				m.MapURI = uri
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MEDIA:") {
			if uri := attrURI(line); uri != "" {
				m.Media = append(m.Media, uri)
			}
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-TARGETDURATION:") {
			m.TargetDur, _ = strconv.ParseFloat(strings.TrimPrefix(line, "#EXT-X-TARGETDURATION:"), 64)
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-ENDLIST") {
			m.EndList = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			if strings.HasPrefix(line, "#EXTINF:") {
				d := strings.TrimPrefix(line, "#EXTINF:")
				if i := strings.IndexAny(d, ","); i >= 0 {
					d = d[:i]
				}
				if v, err := strconv.ParseFloat(strings.TrimSpace(d), 64); err == nil {
					m.Durations = append(m.Durations, v)
				}
			}
			continue
		}

		// URI line.
		if pendingVariant != nil {
			pendingVariant.URI = line
			m.Variants = append(m.Variants, *pendingVariant)
			pendingVariant = nil
			continue
		}
		if !m.Master {
			m.Segments = append(m.Segments, line)
		}
	}

	m.Live = !m.EndList && len(m.Segments) > 0
	return m
}

func parseStreamInf(line string) Variant {
	v := Variant{}
	for _, part := range splitAttrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:")) {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		val := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		switch key {
		case "BANDWIDTH":
			v.Bandwidth, _ = strconv.Atoi(val)
		case "RESOLUTION":
			v.Resolution = val
			if x := strings.SplitN(val, "x", 2); len(x) == 2 {
				v.Width, _ = strconv.Atoi(x[0])
				v.Height, _ = strconv.Atoi(x[1])
			}
		case "CODECS":
			v.Codecs = val
		case "AUDIO":
			v.Audio = val
		}
	}
	return v
}

func splitAttrs(s string) []string {
	var out []string
	var buf strings.Builder
	inQuote := false
	for _, r := range s {
		switch r {
		case '"':
			inQuote = !inQuote
			buf.WriteRune(r)
		case ',':
			if inQuote {
				buf.WriteRune(r)
			} else {
				out = append(out, buf.String())
				buf.Reset()
			}
		default:
			buf.WriteRune(r)
		}
	}
	if buf.Len() > 0 {
		out = append(out, buf.String())
	}
	return out
}

func attrURI(line string) string {
	const marker = `URI="`
	i := strings.Index(line, marker)
	if i < 0 {
		return ""
	}
	rest := line[i+len(marker):]
	if j := strings.IndexByte(rest, '"'); j >= 0 {
		return rest[:j]
	}
	return ""
}

// BestVariant picks the highest-bandwidth variant, or the one matching height.
func (m *Manifest) BestVariant(maxHeight int) *Variant {
	if len(m.Variants) == 0 {
		return nil
	}
	var best *Variant
	for i := range m.Variants {
		v := &m.Variants[i]
		if maxHeight > 0 && v.Height > maxHeight {
			continue
		}
		if best == nil || v.Bandwidth > best.Bandwidth {
			best = v
		}
	}
	if best == nil {
		best = &m.Variants[0]
	}
	return best
}

// Resolution returns the best resolution hint found in the manifest.
func (m *Manifest) Resolution() string {
	best := 0
	label := ""
	for _, v := range m.Variants {
		if v.Height > best {
			best = v.Height
			label = v.Resolution
		}
	}
	return label
}
