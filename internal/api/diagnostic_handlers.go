package api

import (
	"encoding/json"
	"net/http"

	"kvideo/internal/diagnostic"
)

func (s *Server) handleErrorLog(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeError(w, http.StatusForbidden, "需要管理员权限")
		return
	}
	if s.errors == nil {
		writeError(w, http.StatusServiceUnavailable, "错误日志暂时不可用")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodPut {
		var policy diagnostic.Policy
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&policy); err != nil || !policy.Valid() {
			writeError(w, http.StatusBadRequest, "日志保留天数为 1–90 天，请选择上限处理方式")
			return
		}
		if err := s.errors.SetPolicy(policy); err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存日志设置")
			return
		}
	}
	state, total := s.errors.Snapshot(100)
	writeJSON(w, http.StatusOK, map[string]any{
		"policy": state.Policy, "entries": state.Entries, "total": total, "capacity": diagnostic.Capacity,
	})
}

func (s *Server) handleBrowserError(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&body) != nil {
		writeError(w, http.StatusBadRequest, "无效的错误记录")
		return
	}
	switch body.Code {
	case "script_error", "unhandled_promise", "search_transport", "fullscreen_failed":
		s.errors.Record("browser", body.Code, "", 0)
	default:
		writeError(w, http.StatusBadRequest, "无效的错误类型")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
