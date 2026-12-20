package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

// SSEHub fans out sequenced domain events to connected clients with bounded replay buffer.
type SSEHub struct {
	mu                  sync.RWMutex
	notifyMu            sync.Mutex
	seq                 int64
	history             []domain.SSEEvent
	maxHist             int
	heartbeat           time.Duration
	clients             map[chan domain.SSEEvent]chan struct{}
	onClientCountChange func(int)
}

func (h *SSEHub) SetOnClientCountChange(fn func(int)) {
	h.mu.Lock()
	h.onClientCountChange = fn
	h.mu.Unlock()
	h.notifyClientCount()
}

// Serialize callbacks and sample the current count after taking the lock.
// The coordinator may publish an event back to this hub during the callback.
func (h *SSEHub) notifyClientCount() {
	h.notifyMu.Lock()
	defer h.notifyMu.Unlock()
	h.mu.RLock()
	count, fn := len(h.clients), h.onClientCountChange
	h.mu.RUnlock()
	if fn != nil {
		fn(count)
	}
}

func NewSSEHub(historySize int) *SSEHub {
	if historySize <= 0 {
		historySize = 128
	}
	return &SSEHub{
		history:   make([]domain.SSEEvent, 0, historySize),
		maxHist:   historySize,
		heartbeat: 20 * time.Second,
		clients:   make(map[chan domain.SSEEvent]chan struct{}),
	}
}

// CloseAll disconnects all active SSE subscribers (e.g., on logout-all or password rotation).
func (h *SSEHub) CloseAll() {
	h.mu.Lock()
	for ch, done := range h.clients {
		close(done)
		delete(h.clients, ch)
	}
	h.mu.Unlock()
	h.notifyClientCount()
}

func (h *SSEHub) Publish(eventType string, payload any) {
	h.mu.Lock()
	h.seq++
	ev := domain.SSEEvent{
		Seq:       h.seq,
		Type:      eventType,
		Timestamp: time.Now().UTC().UnixMilli(),
		Payload:   payload,
	}
	if len(h.history) >= h.maxHist {
		copy(h.history, h.history[1:])
		h.history[len(h.history)-1] = ev
	} else {
		h.history = append(h.history, ev)
	}
	for ch := range h.clients {
		select {
		case ch <- ev:
		default:
			// Slow subscriber drops oldest backlog; client reconciles on next snapshot.
		}
	}
	h.mu.Unlock()
}

func (h *SSEHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	var lastID int64
	if hdr := r.Header.Get("Last-Event-ID"); hdr != "" {
		if n, err := strconv.ParseInt(hdr, 10, 64); err == nil {
			lastID = n
		}
	}

	ch := make(chan domain.SSEEvent, 64)
	done := make(chan struct{})
	var replay []domain.SSEEvent

	h.mu.Lock()
	if lastID > 0 {
		for _, ev := range h.history {
			if ev.Seq > lastID {
				replay = append(replay, ev)
			}
		}
	}
	h.clients[ch] = done
	h.mu.Unlock()
	h.notifyClientCount()

	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
		h.notifyClientCount()
	}()

	stream, _ := r.Context().Value(sessionStreamKey{}).(*sessionStream)
	if stream != nil {
		// Cancellation must also interrupt a flush blocked on a slow reader.
		controller := http.NewResponseController(w)
		interrupted := make(chan struct{})
		stop := context.AfterFunc(r.Context(), func() {
			_ = controller.SetWriteDeadline(time.Now())
			close(interrupted)
		})
		defer func() {
			if !stop() {
				<-interrupted
				_ = controller.SetWriteDeadline(time.Time{})
			}
		}()
	}

	writeEvent := func(ev domain.SSEEvent) bool {
		if r.Context().Err() != nil {
			return false
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, string(b)); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Send initial comment so proxies flush headers immediately.
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	for _, ev := range replay {
		if !writeEvent(ev) {
			return
		}
	}

	ticker := time.NewTicker(h.heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case ev := <-ch:
			if !writeEvent(ev) {
				return
			}
		case <-ticker.C:
			if stream != nil && !stream.auth.validSession(r.Context(), stream.hash) {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
