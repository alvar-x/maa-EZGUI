package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func (s *Server) registerUpdates() {
	for _, route := range []string{"GET /api/v1/updates/status", "POST /api/v1/updates/maa/check", "POST /api/v1/updates/maa/apply", "POST /api/v1/updates/maa/rollback", "POST /api/v1/updates/apk/check", "POST /api/v1/updates/apk/apply", "DELETE /api/v1/updates/history/{id}"} {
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
	case r.Method == http.MethodDelete && kind == "history":
		err = m.DismissHistory(ctx, r.PathValue("id"))
	case action == "check":
		err = m.Check(ctx, kind)
	case action == "apply":
		err = m.Apply(ctx, kind, true)
	case action == "rollback":
		err = m.Rollback(ctx)
	}
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, 409, err)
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
