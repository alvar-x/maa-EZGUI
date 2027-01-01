package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/sequence"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func (s *Server) sequenceEngine(ctx context.Context) *sequence.Engine {
	e := sequence.NewEngine(s.cfg.Store, s.cfg.Tasks, s.cfg.SSE)
	e.MaxBlocks = s.loadSettings(ctx).MaxSequenceBlocks
	return e
}

func (s *Server) handleGetSequence(w http.ResponseWriter, r *http.Request) {
	result, err := s.sequenceEngine(r.Context()).Current(r.Context(), time.Now())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handlePreviewSequence(w http.ResponseWriter, r *http.Request) {
	// Accept a bare draft as well as the same envelope used by Apply.
	var body struct {
		domain.ActiveSequence
		Sequence *domain.ActiveSequence `json:"sequence"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	draft := body.ActiveSequence
	if body.Sequence != nil {
		draft = *body.Sequence
	}
	result, err := s.sequenceEngine(r.Context()).Draft(r.Context(), draft, time.Now())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleApplySequence(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sequence         *domain.ActiveSequence `json:"sequence"`
		ExpectedRevision int                    `json:"expectedRevision"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.Sequence == nil || body.Sequence.Blocks == nil || body.ExpectedRevision <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请提供有效的 sequence.blocks 与正整数 expectedRevision"))
		return
	}
	result, err := s.sequenceEngine(r.Context()).Apply(r.Context(), *body.Sequence, body.ExpectedRevision, time.Now())
	if err != nil {
		if errors.Is(err, sequence.ErrDateScheduleConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "date_schedule_conflict"})
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "revision_conflict"})
			return
		}
		writeDomainError(w, err)
		return
	}
	s.cfg.SSE.Publish("sequence.changed", map[string]any{"revision": result.Sequence.Revision})
	if s.cfg.Coordinator != nil {
		_ = s.cfg.Coordinator.TriggerDrain(r.Context())
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleResetDefaults(w http.ResponseWriter, r *http.Request) {
	s.saveSettings(w, r, DefaultPanelSettings())
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OnRestart == nil {
		writeError(w, http.StatusNotImplemented, errors.New("当前环境不支持自动重启控制面"))
		return
	}
	if s.cfg.Coordinator != nil {
		// Keep the slot until shutdown, including the response flush delay.
		if _, err := s.cfg.Coordinator.AcquireUpdateSlot(r.Context(), "restart"); err != nil {
			if errors.Is(err, store.ErrConflict) {
				writeError(w, http.StatusConflict, errors.New("当前有任务、投屏或更新正在进行，请稍后重试"))
			} else {
				writeDomainError(w, err)
			}
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "正在安全重启控制面…"})
	time.AfterFunc(300*time.Millisecond, s.cfg.OnRestart)
}

func (s *Server) handleCreateDate(w http.ResponseWriter, r *http.Request) {
	var d domain.DateScheduleInstance
	if err := decodeJSON(r, &d); err != nil {
		writeError(w, 400, err)
		return
	}
	d, err := s.sequenceEngine(r.Context()).CreateDateSchedule(r.Context(), d, time.Now())
	if err != nil {
		writeError(w, 400, err)
		return
	}
	writeJSON(w, 201, d)
}
func (s *Server) handleGetDate(w http.ResponseWriter, r *http.Request) {
	d, err := s.cfg.Store.GetDateScheduleInstance(r.Context(), r.PathValue("id"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, 200, d)
}
func (s *Server) blockedByCalendar(w http.ResponseWriter, r *http.Request) bool {
	result, err := s.sequenceEngine(r.Context()).Current(r.Context(), time.Now())
	if err != nil {
		writeDomainError(w, err)
		return true
	}
	if win := result.ExclusiveWindow; win != nil && win.Active && win.Kind == "date_schedule" {
		writeJSON(w, 409, map[string]any{"error": "exclusive_window_active", "exclusiveWindow": win})
		return true
	}
	return false
}
