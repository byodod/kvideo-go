package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"kvideo/internal/model"
)

// ParseSourcePayload accepts the JSON shapes used by KVideo subscriptions:
// a bare array, {"sources":[...]}, {"list":[...]}, or a single source object.
func ParseSourcePayload(raw []byte) ([]model.Source, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty payload")
	}

	var arr []model.Source
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return arr, nil
	}

	var wrap struct {
		Sources []model.Source `json:"sources"`
		List    []model.Source `json:"list"`
		Data    []model.Source `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrap); err == nil {
		if len(wrap.Sources) > 0 {
			return wrap.Sources, nil
		}
		if len(wrap.List) > 0 {
			return wrap.List, nil
		}
		if len(wrap.Data) > 0 {
			return wrap.Data, nil
		}
	}

	var one model.Source
	if err := json.Unmarshal(raw, &one); err == nil && one.BaseURL != "" {
		return []model.Source{one}, nil
	}
	return nil, fmt.Errorf("unrecognised source JSON")
}

// FetchSubscription downloads a subscription JSON payload.
func FetchSubscription(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("subscription HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

// ImportResult summarises a merge.
type ImportResult struct {
	Imported int `json:"imported"`
	Updated  int `json:"updated"`
	Total    int `json:"total"`
}

// Import merges parsed sources into the store: existing sources are matched by
// normalised baseUrl (so re-importing a subscription updates in place) and new
// ones get a stable slug id.
func Import(store *Store, incoming []model.Source) (ImportResult, error) {
	existing := store.List()
	byBase := make(map[string]model.Source, len(existing))
	byID := make(map[string]bool, len(existing))
	for _, s := range existing {
		byBase[strings.TrimRight(strings.ToLower(s.BaseURL), "/")] = s
		byID[s.ID] = true
	}

	var res ImportResult
	merged := append([]model.Source(nil), existing...)

	for _, in := range incoming {
		in.Name = strings.TrimSpace(in.Name)
		in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		if in.IsTelegram() || in.BaseURL == "" {
			continue
		}
		if in.Name == "" {
			in.Name = in.BaseURL
		}
		key := strings.ToLower(in.BaseURL)
		if cur, ok := byBase[key]; ok {
			in.ID = cur.ID
			for i := range merged {
				if merged[i].ID == cur.ID {
					merged[i] = in
					break
				}
			}
			byBase[key] = in
			res.Updated++
			continue
		}
		if in.ID == "" || byID[in.ID] {
			in.ID = uniqueID(in, byID)
		}
		byID[in.ID] = true
		byBase[key] = in
		merged = append(merged, in)
		res.Imported++
	}

	if err := store.Replace(merged); err != nil {
		return res, err
	}
	res.Total = len(merged)
	return res, nil
}

func uniqueID(src model.Source, taken map[string]bool) string {
	base := "src-" + slugify(src.Name)
	if base == "src-" {
		base = "src-source"
	}
	if !taken[base] {
		return base
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !taken[candidate] {
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d", base, len(taken)+1)
}

func slugify(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_' || r == '.':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
