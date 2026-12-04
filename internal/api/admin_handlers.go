package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"kvideo/internal/model"
	"kvideo/internal/source"
)

func (s *Server) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	list := s.store.List()
	health := s.scorer.SnapshotAll(list)
	writeJSON(w, http.StatusOK, map[string]any{"sources": list, "health": health})
}

func (s *Server) handleSourcesUpsert(w http.ResponseWriter, r *http.Request) {
	var src model.Source
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&src); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	src.Name = strings.TrimSpace(src.Name)
	src.BaseURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	if src.IsTelegram() {
		writeError(w, http.StatusBadRequest, "Telegram 片源功能已移除")
		return
	}
	if src.Name == "" || src.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "name and baseUrl are required")
		return
	}
	if !strings.HasPrefix(src.BaseURL, "http://") && !strings.HasPrefix(src.BaseURL, "https://") {
		writeError(w, http.StatusBadRequest, "baseUrl must be http(s)")
		return
	}
	if src.ID == "" {
		src.ID = "src-" + slug(src.Name)
	}
	if err := s.store.Upsert(src); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "source": src})
}

func (s *Server) handleSourcesDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "id required")
		return
	}
	if err := s.store.Delete(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "source"
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}


// handleSourcesImport accepts either a subscription URL or a JSON blob and
// merges the parsed sources into the registry.
func (s *Server) handleSourcesImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL  string `json:"url"`
		JSON string `json:"json"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}

	var raw []byte
	switch {
	case strings.TrimSpace(body.JSON) != "":
		raw = []byte(body.JSON)
	case strings.TrimSpace(body.URL) != "":
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		data, err := source.FetchSubscription(ctx, s.client.HTTPClient(), strings.TrimSpace(body.URL))
		if err != nil {
			writeError(w, http.StatusBadGateway, "订阅拉取失败: "+err.Error())
			return
		}
		raw = data
	default:
		writeError(w, http.StatusBadRequest, "url or json required")
		return
	}

	parsed, err := source.ParseSourcePayload(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "解析失败: "+err.Error())
		return
	}
	res, err := source.Import(s.store, parsed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "count": len(parsed)})
}

// handleSourcesExport dumps the registry as a downloadable JSON file.
func (s *Server) handleSourcesExport(w http.ResponseWriter, r *http.Request) {
	list := s.store.List()
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kvideo-sources.json"`)
	_, _ = w.Write(b)
}

