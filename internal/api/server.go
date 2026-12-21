package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/incident"
	"github.com/maa-ezgui/maa-ezgui/internal/prts"
	"github.com/maa-ezgui/maa-ezgui/internal/sequence"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

type PanelSettings struct {
	MaxSequenceBlocks int                     `json:"maxSequenceBlocks"`
	PanelAutoUpdate   bool                    `json:"panelAutoUpdate"`
	MAAAutoUpdate     bool                    `json:"maaAutoUpdate"`
	MAAUpdateDelay    int                     `json:"maaUpdateDelaySec"`
	APKAutoUpdate     bool                    `json:"apkAutoUpdate"`
	APKUpdateDelay    int                     `json:"apkUpdateDelaySec"`
	Timezone          string                  `json:"timezone"`
	GraceShutdownSec  int                     `json:"graceShutdownSec"`
	Notifications     *incident.ExtraChannels `json:"notifications"`
	WebhookURL        string                  `json:"webhookUrl"`
	UpdateProxyURL    string                  `json:"updateProxyUrl"`
}

func DefaultPanelSettings() PanelSettings {
	return PanelSettings{
		Notifications:     &incident.ExtraChannels{},
		MaxSequenceBlocks: sequence.DefaultMaxBlocks,
		MAAAutoUpdate:     true,
		MAAUpdateDelay:    3600,
		APKAutoUpdate:     true,
		APKUpdateDelay:    3600,
		Timezone:          "Asia/Shanghai",
		GraceShutdownSec:  600,
		UpdateProxyURL:    "",
	}
}

type ServerConfig struct {
	Doctor         doctor.Config
	SimMode        bool
	Updates        *update.Manager
	PRTS           *prts.Client
	CookieSuffix   string
	OnRestart      func()
	Store          *store.Store
	Tasks          *task.Service
	Coordinator    domain.CoordinatorService
	Executor       domain.MAAExecutor
	SSE            *SSEHub
	ScreenUpstream string
	AttemptsDir    string
	MAAFilesDir    string
	StaticFS       fs.FS
	Version        string
	Commit         string
	DisableAuth    bool // For local automated tests or explicit dev mode only
}

type Server struct {
	iconIndex   iconIndexCache
	settingsMu  sync.Mutex
	streamsMu   sync.Mutex
	streams     map[*sessionStream]struct{}
	cfg         ServerConfig
	auth        *AuthManager
	screenProxy http.Handler
	mux         *http.ServeMux
}

func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.PRTS == nil {
		cfg.PRTS = &prts.Client{Store: cfg.Store, Offline: true}
	}
	if cfg.SSE == nil {
		cfg.SSE = NewSSEHub(128)
	}
	proxy, err := NewScreenProxy(cfg.ScreenUpstream)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:         cfg,
		auth:        NewAuthManager(cfg.Store, cfg.CookieSuffix),
		screenProxy: proxy,
		streams:     make(map[*sessionStream]struct{}),
		mux:         http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Security headers on all responses
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	if !strings.HasPrefix(r.URL.Path, "/screen-proxy/") {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	}
	// CSRF / Origin check on state-changing requests and WebSocket upgrades
	if !s.isSameOriginSafe(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden_origin"})
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	s.registerUpdates()
	// Public health probes (both root SRS paths and /api/v1 paths) & auth routes
	s.mux.HandleFunc("GET /health/live", s.handleHealthLive)
	s.mux.HandleFunc("GET /health/ready", s.handleHealthReady)
	s.mux.HandleFunc("GET /api/v1/health/live", s.handleHealthLive)
	s.mux.HandleFunc("GET /api/v1/health/ready", s.handleHealthReady)
	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)

	// Protected API routes
	s.mux.Handle("POST /api/v1/auth/logout-all", s.requireAuth(http.HandlerFunc(s.handleAuthLogoutAll)))
	s.mux.Handle("POST /api/v1/auth/password", s.requireAuth(http.HandlerFunc(s.handleAuthChangePassword)))

	s.mux.Handle("GET /api/v1/onboarding/status", s.requireAuth(http.HandlerFunc(s.handleOnboarding)))
	s.mux.Handle("POST /api/v1/onboarding/state", s.requireAuth(http.HandlerFunc(s.handleOnboarding)))
	s.mux.Handle("GET /api/v1/overview", s.requireAuth(http.HandlerFunc(s.handleOverview)))
	s.mux.Handle("GET /api/v1/events", s.requireAuth(s.cfg.SSE))
	s.mux.Handle("GET /api/v1/schemas/tasks", s.requireAuth(http.HandlerFunc(s.handleListTaskSchemas)))

	// Screen & Device lifecycle (zero-jargon)
	s.mux.Handle("POST /api/v1/screen/open-game", s.requireAuth(http.HandlerFunc(s.handleOpenGame)))
	s.mux.Handle("POST /api/v1/screen/open", s.requireAuth(http.HandlerFunc(s.handleOpenScreen)))
	s.mux.Handle("POST /api/v1/screen/leases/{leaseId}/heartbeat", s.requireAuth(http.HandlerFunc(s.handleHeartbeatLease)))
	s.mux.Handle("DELETE /api/v1/screen/leases/{leaseId}", s.requireAuth(http.HandlerFunc(s.handleReleaseLease)))
	s.mux.Handle("POST /api/v1/device/open-vm", s.requireAuth(http.HandlerFunc(s.handleOpenVM)))
	s.mux.Handle("POST /api/v1/device/shutdown", s.requireAuth(http.HandlerFunc(s.handleShutdownVM)))
	s.mux.Handle("POST /api/v1/device/launch-game", s.requireAuth(http.HandlerFunc(s.handleLaunchGameOnDevice)))
	s.mux.Handle("POST /api/v1/device/keyevent", s.requireAuth(http.HandlerFunc(s.handleSendKeyEvent)))
	s.mux.Handle("POST /api/v1/device/power-policy", s.requireAuth(http.HandlerFunc(s.handleSetPowerPolicy)))
	s.mux.Handle("GET /api/v1/device/volume", s.requireAuth(http.HandlerFunc(s.handleGetVolume)))
	s.mux.Handle("POST /api/v1/device/volume", s.requireAuth(http.HandlerFunc(s.handleAdjustVolume)))
	s.mux.Handle("GET /api/v1/device/files", s.requireAuth(http.HandlerFunc(s.handleListDeviceFiles)))
	s.mux.Handle("POST /api/v1/device/files/upload", s.requireAuth(http.HandlerFunc(s.handleUploadDeviceFile)))
	s.mux.Handle("GET /api/v1/device/files/download", s.requireAuth(http.HandlerFunc(s.handleDownloadDeviceFile)))
	s.mux.Handle("POST /api/v1/device/keep-alive", s.requireAuth(http.HandlerFunc(s.handleSetKeepAlive)))

	// Scoped MAA Config/Data File Manager (Settings)
	s.mux.Handle("GET /api/v1/extensions/icons/{kind}/{id}", s.requireAuth(http.HandlerFunc(s.handleIcon)))
	s.mux.Handle("GET /api/v1/extensions/catalog", s.requireAuth(http.HandlerFunc(s.handleExtensionCatalog)))
	s.mux.Handle("GET /api/v1/extensions/copilot/{code}", s.requireAuth(http.HandlerFunc(s.handleCopilot)))
	s.mux.Handle("GET /api/v1/runs/{runId}/recognition", s.requireAuth(http.HandlerFunc(s.handleRecognition)))
	s.mux.Handle("GET /api/v1/maa/files", s.requireAuth(http.HandlerFunc(s.handleListMAAFiles)))
	s.mux.Handle("POST /api/v1/maa/files/upload", s.requireAuth(http.HandlerFunc(s.handleUploadMAAFile)))
	s.mux.Handle("GET /api/v1/maa/files/download", s.requireAuth(http.HandlerFunc(s.handleDownloadMAAFile)))
	s.mux.Handle("DELETE /api/v1/maa/files", s.requireAuth(http.HandlerFunc(s.handleDeleteMAAFile)))
	s.mux.Handle("POST /api/v1/maa/files/mkdir", s.requireAuth(http.HandlerFunc(s.handleMkdirMAAFile)))

	// Runs & Ephemeral Overview Quick Run
	s.mux.Handle("GET /api/v1/runs", s.requireAuth(http.HandlerFunc(s.handleListRuns)))
	s.mux.Handle("POST /api/v1/runs/ephemeral", s.requireAuth(http.HandlerFunc(s.handleRunEphemeral)))
	s.mux.Handle("POST /api/v1/runs/manual", s.requireAuth(http.HandlerFunc(s.handleRunManual)))
	s.mux.Handle("POST /api/v1/runs/active/cancel", s.requireAuth(http.HandlerFunc(s.handleCancelActiveRun)))
	s.mux.Handle("GET /api/v1/runs/{runId}/logs", s.requireAuth(http.HandlerFunc(s.handleRunLogs)))

	// SingleTasks (OOP Objects)
	s.mux.Handle("GET /api/v1/tasks", s.requireAuth(http.HandlerFunc(s.handleListTasks)))
	s.mux.Handle("POST /api/v1/tasks", s.requireAuth(http.HandlerFunc(s.handleCreateTask)))
	s.mux.Handle("GET /api/v1/tasks/{taskId}", s.requireAuth(http.HandlerFunc(s.handleGetTask)))
	s.mux.Handle("PUT /api/v1/tasks/{taskId}", s.requireAuth(http.HandlerFunc(s.handleUpdateTask)))
	s.mux.Handle("DELETE /api/v1/tasks/{taskId}", s.requireAuth(http.HandlerFunc(s.handleDeleteTask)))
	s.mux.Handle("POST /api/v1/tasks/dry-run", s.requireAuth(http.HandlerFunc(s.handleDryRunDraft)))
	s.mux.Handle("POST /api/v1/tasks/{taskId}/dry-run", s.requireAuth(http.HandlerFunc(s.handleDryRunTask)))
	s.mux.Handle("POST /api/v1/tasks/{taskId}/copy-visual", s.requireAuth(http.HandlerFunc(s.handleCopySourceToVisual)))

	// Plans & Schedules (Daily / Weekly Composite)
	s.mux.Handle("GET /api/v1/plans", s.requireAuth(http.HandlerFunc(s.handleListPlans)))
	s.mux.Handle("POST /api/v1/plans", s.requireAuth(http.HandlerFunc(s.handleUpsertPlan)))
	s.mux.Handle("PUT /api/v1/plans/{planId}", s.requireAuth(http.HandlerFunc(s.handleUpsertPlan)))
	s.mux.Handle("DELETE /api/v1/plans/{planId}", s.requireAuth(http.HandlerFunc(s.handleDeletePlan)))
	s.mux.Handle("PUT /api/v1/schedules/{scheduleId}", s.requireAuth(http.HandlerFunc(s.handleUpdateSchedule)))

	s.mux.Handle("GET /api/v1/sequence", s.requireAuth(http.HandlerFunc(s.handleGetSequence)))
	s.mux.Handle("POST /api/v1/sequence/preview", s.requireAuth(http.HandlerFunc(s.handlePreviewSequence)))
	s.mux.Handle("POST /api/v1/sequence/apply", s.requireAuth(http.HandlerFunc(s.handleApplySequence)))
	s.mux.Handle("PUT /api/v1/sequence", s.requireAuth(http.HandlerFunc(s.handleApplySequence)))
	s.mux.Handle("POST /api/v1/system/reset-defaults", s.requireAuth(http.HandlerFunc(s.handleResetDefaults)))
	s.mux.Handle("POST /api/v1/system/restart", s.requireAuth(http.HandlerFunc(s.handleRestart)))

	s.mux.Handle("POST /api/v1/date-schedules", s.requireAuth(http.HandlerFunc(s.handleCreateDate)))
	s.mux.Handle("GET /api/v1/date-schedules/{id}", s.requireAuth(http.HandlerFunc(s.handleGetDate)))
	s.mux.Handle("GET /api/v1/prts/events", s.requireAuth(http.HandlerFunc(s.handlePRTS)))
	s.mux.Handle("GET /api/v1/incidents/{incidentId}", s.requireAuth(http.HandlerFunc(s.handleIncident)))
	s.mux.Handle("GET /api/v1/incidents/{incidentId}/diagnostics", s.requireAuth(http.HandlerFunc(s.handleDiagnostics)))
	s.mux.Handle("GET /api/v1/incidents/{incidentId}/screenshot", s.requireAuth(http.HandlerFunc(s.handleScreenshot)))
	// Incidents
	s.mux.Handle("GET /api/v1/incidents", s.requireAuth(http.HandlerFunc(s.handleListIncidents)))
	s.mux.Handle("POST /api/v1/incidents/{incidentId}/resolve", s.requireAuth(http.HandlerFunc(s.handleResolveIncident)))

	// Settings (includes Updates metadata & Node capabilities)
	s.mux.Handle("GET /api/v1/settings", s.requireAuth(http.HandlerFunc(s.handleGetSettings)))
	s.mux.Handle("PUT /api/v1/settings", s.requireAuth(http.HandlerFunc(s.handleUpdateSettings)))

	// Authenticated Screen Reverse Proxy (/screen-proxy/*) — separated from Vue Router /screen
	s.mux.Handle("/screen-proxy/", s.requireAuth(s.screenProxy))
	s.mux.Handle("/screen-proxy", s.requireAuth(http.RedirectHandler("/screen-proxy/", http.StatusMovedPermanently)))

	// Embedded Vue 3 SPA fallback
	s.mux.Handle("/", s.spaHandler())
}

type sessionStreamKey struct{}

type sessionStream struct {
	auth   *AuthManager
	hash   string
	cancel context.CancelFunc
}

func (s *Server) closeStreams(hash string) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	for stream := range s.streams {
		if hash == "" || hash == stream.hash {
			stream.cancel()
		}
	}
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	_, isSSE := next.(*SSEHub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.DisableAuth {
			next.ServeHTTP(w, r)
			return
		}
		token := s.auth.ExtractToken(r)
		hash := hashToken(token)
		if token != "" && (isSSE || strings.EqualFold(r.Header.Get("Upgrade"), "websocket")) {
			// Register before validating. Revocation either cancels this request
			// or has already invalidated its session in the database.
			ctx, cancel := context.WithCancel(r.Context())
			stream := &sessionStream{s.auth, hash, cancel}
			s.streamsMu.Lock()
			s.streams[stream] = struct{}{}
			s.streamsMu.Unlock()
			defer func() {
				cancel()
				s.streamsMu.Lock()
				delete(s.streams, stream)
				s.streamsMu.Unlock()
			}()
			r = r.WithContext(context.WithValue(ctx, sessionStreamKey{}, stream))
		}
		if token == "" || !s.auth.validSession(r.Context(), hash) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---- Health & Auth ----

func (s *Server) handleHealthLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.cfg.Version,
		"commit":  s.cfg.Commit,
	})
}

func (s *Server) handleHealthReady(w http.ResponseWriter, r *http.Request) {
	// Sleeping Redroid is healthy; only check DB + coordinator state readability.
	if _, err := s.cfg.Store.GetDeviceState(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded"})
		return
	}
	bundleID := ""
	if s.cfg.Executor != nil {
		bundleID, _ = s.cfg.Executor.ActiveBundleID(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ready",
		"bundleId": bundleID,
		"version":  s.cfg.Version,
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	init, err := s.auth.IsInitialized(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	authed := s.cfg.DisableAuth || s.auth.AuthenticateRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"initialized":   init,
		"authenticated": authed,
		"authDisabled":  s.cfg.DisableAuth,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if !s.auth.CheckRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts", "detail": "登录尝试过于频繁，请 5 分钟后再试"})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.auth.SetupPassword(r.Context(), body.Password); err != nil {
		s.auth.RecordLoginFailure(r)
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "already_initialized"})
			return
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.auth.ClearLoginFailures(r)
	if _, err := s.auth.IssueSession(r.Context(), w, r); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.CheckRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts", "detail": "登录尝试过于频繁，请 5 分钟后再试"})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ok, err := s.auth.VerifyPassword(r.Context(), body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		s.auth.RecordLoginFailure(r)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
		return
	}
	s.auth.ClearLoginFailures(r)
	if _, err := s.auth.IssueSession(r.Context(), w, r); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeCurrent(r); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if token := s.auth.ExtractToken(r); token != "" {
		s.closeStreams(hashToken(token))
	}
	s.auth.ClearCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogoutAll(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeAll(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.closeStreams("")
	s.cfg.SSE.CloseAll()
	s.auth.ClearCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.auth.ChangePassword(r.Context(), body.CurrentPassword, body.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.closeStreams("")
	s.cfg.SSE.CloseAll()
	if _, err := s.auth.IssueSession(r.Context(), w, r); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- Overview & Schemas ----

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	snap, err := s.cfg.Coordinator.Snapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	snap.DailyTips = []domain.DailyTip{}
	now := time.Now()
	if current, err := s.sequenceEngine(r.Context()).Current(r.Context(), now); err == nil {
		snap.ExclusiveWindow = current.ExclusiveWindow
	}
	s.addEventTips(r, &snap, now)
	snap.ServerTime = now.UnixMilli()
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleListTaskSchemas(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"schemaVersion": s.cfg.Tasks.Registry().SchemaVersion(),
		"steps":         s.cfg.Tasks.Registry().List(),
	})
}

// ---- Screen & Device Lifecycle ----

func (s *Server) handleOpenGame(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientID string `json:"clientId"`
	}
	_ = decodeJSON(r, &body)
	if body.ClientID == "" {
		body.ClientID = "browser"
	}
	info, err := s.cfg.Coordinator.OpenGame(r.Context(), body.ClientID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleOpenScreen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientID string `json:"clientId"`
	}
	_ = decodeJSON(r, &body)
	if body.ClientID == "" {
		body.ClientID = "browser"
	}
	info, err := s.cfg.Coordinator.OpenScreen(r.Context(), body.ClientID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleOpenVM(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Coordinator.OpenVM(r.Context()); err != nil {
		writeDomainError(w, err)
		return
	}
	snap, _ := s.cfg.Coordinator.Snapshot(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"deviceState": "ready",
		"keepAlive":   snap.Device.KeepAlive,
		"powerPolicy": snap.Device.PowerPolicy,
	})
}

func (s *Server) handleHeartbeatLease(w http.ResponseWriter, r *http.Request) {
	leaseID := r.PathValue("leaseId")
	info, err := s.cfg.Coordinator.HeartbeatLease(r.Context(), leaseID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleReleaseLease(w http.ResponseWriter, r *http.Request) {
	leaseID := r.PathValue("leaseId")
	if err := s.cfg.Coordinator.ReleaseLease(r.Context(), leaseID); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetKeepAlive(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.cfg.Coordinator.SetKeepAlive(r.Context(), body.Enabled); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keepAlive": body.Enabled})
}

// ---- Runs ----

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	runs, err := s.cfg.Store.ListRecentRuns(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if runs == nil {
		runs = []domain.RunSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleRunEphemeral(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string                   `json:"name"`
		Force      bool                     `json:"force"`
		RequestKey string                   `json:"requestKey"`
		Visual     domain.VisualTaskPayload `json:"visual"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !body.Force && s.blockedByCalendar(w, r) {
		return
	}
	run, err := s.cfg.Tasks.EnqueueEphemeralRun(r.Context(), body.Name, body.Visual, body.RequestKey)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.cfg.SSE.Publish("run.queued", map[string]any{"runId": run.ID, "origin": run.Origin})
	_ = s.cfg.Coordinator.TriggerDrain(r.Context())
	writeJSON(w, http.StatusCreated, run)
}

func (s *Server) handleRunManual(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TaskID     string `json:"taskId"`
		Force      bool   `json:"force"`
		RequestKey string `json:"requestKey"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !body.Force && s.blockedByCalendar(w, r) {
		return
	}
	run, err := s.cfg.Tasks.EnqueueManualRun(r.Context(), body.TaskID, body.RequestKey)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.cfg.SSE.Publish("run.queued", map[string]any{"runId": run.ID, "origin": run.Origin})
	_ = s.cfg.Coordinator.TriggerDrain(r.Context())
	writeJSON(w, http.StatusCreated, run)
}

func (s *Server) handleCancelActiveRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RetainLeaseID string `json:"retainLeaseId"`
	}
	_ = decodeJSON(r, &body)
	if err := s.cfg.Coordinator.CancelActiveRun(r.Context(), body.RetainLeaseID); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRunLogs(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("runId")
	att, err := s.cfg.Store.GetLatestAttemptByRun(r.Context(), runID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	readLog := func(name string) string {
		if !filepath.IsLocal(att.ID) || filepath.Base(att.ID) != att.ID || att.ID == "." {
			return ""
		}
		f := s.artifact(filepath.Join(s.cfg.AttemptsDir, att.ID), name)
		if f == nil {
			return ""
		}
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, 2<<20))
		return string(b)
	}
	steps, _ := s.cfg.Store.ListStepResults(r.Context(), att.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"attempt": att,
		"steps":   steps,
		"stdout":  readLog("stdout.log"),
		"stderr":  readLog("stderr.log"),
	})
}

// ---- Tasks ----

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	includeArchived := r.URL.Query().Get("archived") == "1"
	tasks, err := s.cfg.Store.ListSingleTasks(r.Context(), includeArchived, r.URL.Query().Get("includeEphemeral") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if tasks == nil {
		tasks = []domain.SingleTask{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.cfg.Store.GetSingleTask(r.Context(), r.PathValue("taskId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var body domain.SingleTask
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	created, err := s.cfg.Tasks.CreateSingleTask(r.Context(), body)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	var body domain.SingleTask
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	body.ID = r.PathValue("taskId")
	updated, err := s.cfg.Tasks.UpdateSingleTask(r.Context(), body)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	archive := r.URL.Query().Get("archive") == "1"
	if err := s.cfg.Store.DeleteOrArchiveSingleTask(r.Context(), r.PathValue("taskId"), archive); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDryRunDraft(w http.ResponseWriter, r *http.Request) {
	var draft domain.SingleTask
	if err := decodeJSON(r, &draft); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if draft.Mode == "" {
		draft.Mode = domain.TaskModeVisual
	}
	snap, _, _, err := s.cfg.Tasks.FreezeTask(draft)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}
	var output string
	if s.cfg.Executor != nil {
		output, err = s.cfg.Executor.DryRun(r.Context(), snap.Compiled.TOML)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"ok":     false,
				"error":  err.Error(),
				"output": output,
				"toml":   snap.Compiled.TOML,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"output": output,
		"toml":   snap.Compiled.TOML,
		"steps":  snap.Compiled.Steps,
	})
}

func (s *Server) handleDryRunTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.cfg.Store.GetSingleTask(r.Context(), r.PathValue("taskId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	snap, _, _, err := s.cfg.Tasks.FreezeTask(t)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var output string
	if s.cfg.Executor != nil {
		output, err = s.cfg.Executor.DryRun(r.Context(), snap.Compiled.TOML)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"ok":     false,
				"error":  err.Error(),
				"output": output,
				"toml":   snap.Compiled.TOML,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"output": output,
		"toml":   snap.Compiled.TOML,
		"steps":  snap.Compiled.Steps,
	})
}

func (s *Server) handleCopySourceToVisual(w http.ResponseWriter, r *http.Request) {
	created, err := s.cfg.Tasks.CopySourceToVisual(r.Context(), r.PathValue("taskId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// ---- Plans & Schedules ----

func (s *Server) handleListPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := s.cfg.Store.ListPlansWithSchedules(r.Context(), r.URL.Query().Get("includeEphemeral") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if plans == nil {
		plans = []domain.PlanWithSchedule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans})
}

func (s *Server) handleUpsertPlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Plan     domain.Plan      `json:"plan"`
		Schedule *domain.Schedule `json:"schedule,omitempty"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if id := r.PathValue("planId"); id != "" {
		body.Plan.ID = id
	}
	saved, err := s.cfg.Tasks.SavePlan(r.Context(), body.Plan, body.Schedule)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	writeJSON(w, status, saved)
}

func (s *Server) handleDeletePlan(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Store.DeletePlan(r.Context(), r.PathValue("planId")); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	existing, err := s.cfg.Store.GetSchedule(r.Context(), r.PathValue("scheduleId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var body struct {
		Enabled    *bool  `json:"enabled"`
		Timezone   string `json:"timezone"`
		CatchupSec *int   `json:"catchupSec"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.Enabled != nil {
		existing.Enabled = *body.Enabled
	}
	if body.Timezone != "" {
		if _, err := time.LoadLocation(body.Timezone); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		existing.Timezone = body.Timezone
	}
	if body.CatchupSec != nil && *body.CatchupSec > 0 {
		existing.CatchupSec = *body.CatchupSec
	}
	existing.LastExpandedAt = time.Now().UTC().UnixMilli()
	updated, err := s.cfg.Store.UpdateSchedule(r.Context(), existing)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// ---- Incidents & Settings ----

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	onlyOpen := r.URL.Query().Get("open") == "1"
	items, err := s.cfg.Store.ListIncidents(r.Context(), 50, onlyOpen)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if items == nil {
		items = []domain.Incident{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"incidents": items})
}

func (s *Server) handleResolveIncident(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Store.ResolveIncident(r.Context(), r.PathValue("incidentId"), time.Now().UTC().UnixMilli()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) loadSettings(ctx context.Context) PanelSettings {
	ps := DefaultPanelSettings()
	raw, err := s.cfg.Store.GetSetting(ctx, "panel.settings")
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &ps)
	}
	if ps.Notifications == nil {
		ps.Notifications = &incident.ExtraChannels{}
	}
	ps.MaxSequenceBlocks = max(1, min(24, ps.MaxSequenceBlocks))
	return ps
}

func (ps PanelSettings) masked() PanelSettings {
	n := *ps.Notifications
	ps.Notifications = &n
	for _, field := range []*string{&ps.WebhookURL, &n.TelegramToken, &n.SMTPPassword} {
		if *field != "" {
			*field = incident.Mask
		}
	}
	return ps
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	ps := s.loadSettings(r.Context()).masked()
	snap, _ := s.cfg.Coordinator.Snapshot(r.Context())
	bundleID := ""
	if s.cfg.Executor != nil {
		bundleID, _ = s.cfg.Executor.ActiveBundleID(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":     ps,
		"capabilities": snap.Capabilities,
		"version":      s.cfg.Version,
		"commit":       s.cfg.Commit,
		"maaBundleId":  bundleID,
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	body := DefaultPanelSettings()
	body.Notifications = nil // Older clients omit this group.
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.Timezone == "" {
		body.Timezone = "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(body.Timezone); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.GraceShutdownSec < 30 {
		body.GraceShutdownSec = 30
	}
	if body.MAAUpdateDelay < 0 {
		body.MAAUpdateDelay = 3600
	}
	if body.APKUpdateDelay < 0 {
		body.APKUpdateDelay = 3600
	}
	body.MaxSequenceBlocks = max(1, min(24, body.MaxSequenceBlocks))
	body.WebhookURL = strings.TrimSpace(body.WebhookURL)
	if body.WebhookURL != "" && body.WebhookURL != incident.Mask {
		u, err := url.Parse(body.WebhookURL)
		if err != nil || u == nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			writeError(w, http.StatusBadRequest, errors.New("失败通知 Webhook 地址无效"))
			return
		}
		if !incident.PublicWebhookHost(u.Hostname()) {
			writeError(w, http.StatusBadRequest, errors.New("失败通知 Webhook 禁止指向内网或回环地址"))
			return
		}
	}
	body.UpdateProxyURL = strings.TrimSpace(body.UpdateProxyURL)
	if body.UpdateProxyURL != "" {
		if _, err := prts.ParseProxyURL(body.UpdateProxyURL); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("更新代理地址格式无效（示例：http://127.0.0.1:7890）"))
			return
		}
	}
	s.saveSettings(w, r, body)
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request, body PanelSettings) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	previous := s.loadSettings(r.Context())
	if body.WebhookURL == incident.Mask {
		body.WebhookURL = previous.WebhookURL
	}
	if body.Notifications == nil {
		body.Notifications = previous.Notifications
	}
	if err := body.Notifications.Validate(*previous.Notifications); err != nil {
		writeError(w, 400, err)
		return
	}
	b, err := json.Marshal(body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.cfg.Store.SetSetting(r.Context(), "panel.settings", string(b)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if s.cfg.Coordinator != nil && body.GraceShutdownSec >= 30 && body.GraceShutdownSec != previous.GraceShutdownSec {
		s.cfg.Coordinator.SetGraceDuration(time.Duration(body.GraceShutdownSec) * time.Second)
	}
	s.cfg.SSE.Publish("settings.changed", map[string]bool{"changed": true})
	writeJSON(w, http.StatusOK, map[string]any{"settings": body.masked()})
}

// ---- SPA Static Handler ----

func (s *Server) spaHandler() http.Handler {
	var fileServer http.Handler
	if s.cfg.StaticFS != nil {
		fileServer = http.FileServer(http.FS(s.cfg.StaticFS))
	}
	authedScreen := s.requireAuth(s.screenProxy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ws-scrcpy's bundled frontend hardcodes WebSocket URLs at the origin root (`/?action=multiplex`
		// or `/?action=proxy-adb&...`) even when served under `/screen-proxy/`. Forward authenticated
		// root WebSocket upgrades to the screen upstream so both direct-stream and device-list UIs work.
		if r.URL.Path == "/" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			authedScreen.ServeHTTP(w, r)
			return
		}
		if fileServer == nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
			return
		}
		clean := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if _, err := fs.Stat(s.cfg.StaticFS, clean); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA history fallback -> index.html
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})
}

// ---- Helpers ----

func (s *Server) isSameOriginSafe(r *http.Request) bool {
	isUpgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	isMutation := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	if !isMutation && !isUpgrade {
		return true
	}
	if s.cfg.DisableAuth {
		return true
	}
	// Bearer token API callers are not vulnerable to browser cookie CSRF.
	if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		return true
	}
	if secSite := r.Header.Get("Sec-Fetch-Site"); secSite != "" && secSite != "same-origin" && secSite != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case errors.Is(err, store.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
	}
}
