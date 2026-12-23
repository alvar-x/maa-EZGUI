package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

func (s *Server) registerUpdates() {
	for _, route := range []string{
		"GET /api/v1/updates/status",
		"PUT /api/v1/updates/policy",
		"POST /api/v1/updates/panel/check",
		"POST /api/v1/updates/panel/apply",
		"POST /api/v1/updates/maa/check",
		"POST /api/v1/updates/maa/apply",
		"POST /api/v1/updates/maa/rollback",
		"POST /api/v1/updates/apk/check",
		"POST /api/v1/updates/apk/apply",
		"POST /api/v1/updates/apk/upload",
		"DELETE /api/v1/updates/history/{id}",
	} {
		s.mux.Handle(route, s.requireAuth(http.HandlerFunc(s.handleUpdates)))
	}
}
func (s *Server) handleUpdates(w http.ResponseWriter, r *http.Request) {
	m := s.cfg.Updates
	if m == nil {
		writeError(w, 503, errors.New("更新服务未配置"))
		return
	}
	ctx := r.Context()
	kind, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v1/updates/"), "/")
	var err error
	switch {
	case kind == "policy":
		err = s.updatePanelPolicy(r)
	case r.Method == http.MethodDelete && kind == "history":
		err = m.DismissHistory(ctx, r.PathValue("id"))
	case action == "upload" && kind == "apk":
		name, decodeErr := url.PathUnescape(r.Header.Get("X-APK-Filename"))
		if decodeErr != nil {
			writeError(w, 400, errors.New("无效的 APK 文件名"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, update.MaxAPKUploadBytes)
		err = m.UploadAPK(ctx, name, r.ContentLength, r.Body)
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge || errors.Is(err, update.ErrAPKTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, update.ErrAPKTooLarge)
			return
		}
	case action == "check":
		err = m.Check(ctx, kind)
	case action == "apply":
		err = m.Apply(ctx, kind, true)
	case action == "rollback":
		err = m.Rollback(ctx)
	}
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, 409, errors.New("当前有投屏或任务占用设备，请先退出屏幕或等待任务结束"))
		} else {
			writeError(w, 400, err)
		}
		return
	}
	snap, err := m.Status(ctx)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, 200, snap)
}

func (s *Server) updatePanelPolicy(r *http.Request) error {
	var body struct {
		Auto *bool `json:"panelAutoUpdate"`
	}
	if err := decodeJSON(r, &body); err != nil || body.Auto == nil {
		return errors.New("请指定 panelAutoUpdate")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	// Preserve unrelated preferences and credentials, including fields from
	// newer clients, without a masked settings round-trip.
	ps := map[string]json.RawMessage{}
	raw, err := s.cfg.Store.GetSetting(r.Context(), "panel.settings")
	if err == nil {
		if json.Unmarshal([]byte(raw), &ps) != nil || ps == nil {
			return errors.New("无法读取面板设置")
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	ps["panelAutoUpdate"], _ = json.Marshal(*body.Auto)
	data, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	if err = s.cfg.Store.SetSetting(r.Context(), "panel.settings", string(data)); err != nil {
		return err
	}
	s.cfg.SSE.Publish("settings.changed", map[string]bool{"changed": true})
	return nil
}
