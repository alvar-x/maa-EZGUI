package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/coordinator"
	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

type stubCoordinator struct {
	graceChanges []time.Duration
	drainCalled  int
	vmOpened     bool
	policy       domain.PowerPolicy
	lastKey      string
	gameClicks   int
}

func (s *stubCoordinator) Start(context.Context) error { return nil }
func (s *stubCoordinator) Stop(context.Context) error  { return nil }
func (s *stubCoordinator) Snapshot(context.Context) (domain.OverviewSnapshot, error) {
	state := domain.DeviceOff
	if s.vmOpened {
		state = domain.DeviceReady
	}
	pol := s.policy
	if pol == "" {
		pol = domain.PowerPolicyScreenIdle10m
	}
	return domain.OverviewSnapshot{
		Device: domain.DeviceStateRecord{
			StateVersion: 1,
			DeviceState:  state,
			Operation:    domain.OpNone,
			KeepAlive:    pol == domain.PowerPolicyAlwaysOn || s.vmOpened,
			PowerPolicy:  pol,
		},
		Capabilities: domain.Capabilities{NodeName: "test", TargetKind: "sim", CanPowerControl: true, CanStreamScreen: true, CanRunMAA: true},
	}, nil
}
func (s *stubCoordinator) OpenGame(context.Context, string) (domain.LeaseInfo, error) {
	return domain.LeaseInfo{LeaseID: "lease-1", ScreenURL: "/screen-proxy/", GameStarted: true}, nil
}
func (s *stubCoordinator) OpenScreen(context.Context, string) (domain.LeaseInfo, error) {
	return domain.LeaseInfo{LeaseID: "lease-2", ScreenURL: "/screen-proxy/"}, nil
}
func (s *stubCoordinator) OpenVM(context.Context) error {
	s.vmOpened = true
	return nil
}
func (s *stubCoordinator) ShutdownVM(context.Context) error {
	s.vmOpened = false
	return nil
}
func (s *stubCoordinator) LaunchGameOnDevice(context.Context) error {
	s.gameClicks++
	return nil
}
func (s *stubCoordinator) GetVolume(context.Context) (domain.VolumeState, error) {
	return domain.VolumeState{Level: 8, Max: 15}, nil
}
func (s *stubCoordinator) AdjustVolume(context.Context, string, *int) (domain.VolumeState, error) {
	return domain.VolumeState{Level: 9, Max: 15}, nil
}
func (s *stubCoordinator) SendKeyEvent(_ context.Context, key string) error {
	s.lastKey = key
	return nil
}
func (s *stubCoordinator) ListDeviceFiles(context.Context, string) ([]domain.DeviceFileEntry, error) {
	return []domain.DeviceFileEntry{}, nil
}
func (s *stubCoordinator) PushDeviceFile(context.Context, string, string) error { return nil }
func (s *stubCoordinator) PullDeviceFile(context.Context, string, string) error { return nil }
func (s *stubCoordinator) HeartbeatLease(context.Context, string) (domain.LeaseInfo, error) {
	return domain.LeaseInfo{LeaseID: "lease-1", ScreenURL: "/screen-proxy/"}, nil
}
func (s *stubCoordinator) ReleaseLease(context.Context, string) error { return nil }
func (s *stubCoordinator) SetKeepAlive(_ context.Context, enabled bool) error {
	if enabled {
		s.policy = domain.PowerPolicyAlwaysOn
	} else {
		s.policy = domain.PowerPolicyScreenIdle10m
	}
	return nil
}
func (s *stubCoordinator) SetPowerPolicy(_ context.Context, policy domain.PowerPolicy) error {
	s.policy = policy
	return nil
}
func (s *stubCoordinator) SetPanelActive(bool) {}
func (s *stubCoordinator) SetGraceDuration(d time.Duration) {
	s.graceChanges = append(s.graceChanges, d)
}
func (s *stubCoordinator) TriggerDrain(context.Context) error               { s.drainCalled++; return nil }
func (s *stubCoordinator) CancelActiveRun(context.Context, string) error    { return nil }
func (s *stubCoordinator) RecordIntervention(context.Context, string) error { return nil }
func (s *stubCoordinator) AcquireUpdateSlot(context.Context, string) (func(), error) {
	return func() {}, nil
}

func TestAuthSessionRateLimitAndScreenProxyProtection(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	taskSvc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := taskSvc.SeedDefaults(context.Background()); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	// Fake local ws-scrcpy upstream (also asserts panel Cookie is stripped!)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("cookie_leaked"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied:" + r.URL.Path))
	}))
	defer upstream.Close()

	coord := &stubCoordinator{}
	srv, err := NewServer(ServerConfig{
		Store:          st,
		Tasks:          taskSvc,
		Coordinator:    coord,
		ScreenUpstream: upstream.URL,
		Version:        "test",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// 1. Unauthenticated access to /api/v1/overview and /screen/ must fail with 401
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on overview, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/screen-proxy/index.html", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /screen-proxy/ without auth, got %d", rec.Code)
	}

	// 2. First-time setup issues HttpOnly cookie
	setupBody := bytes.NewBufferString(`{"password":"strong-password-123"}`)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/auth/setup", setupBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly session cookie, got %+v", cookies)
	}
	sessCookie := cookies[0]

	// 3. Second setup attempt must be rejected with 409
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/auth/setup", bytes.NewBufferString(`{"password":"another-pass"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate setup, got %d", rec.Code)
	}

	// 4. Authenticated /screen-proxy/index.html forwards cleanly with prefix stripped and cookie removed
	req := httptest.NewRequest("GET", "/screen-proxy/index.html", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "proxied:/index.html" {
		t.Fatalf("unexpected screen proxy response: %d %q", rec.Code, rec.Body.String())
	}

	// 4b. Cross-origin CSRF mutation must be rejected with 403
	csrfReq := httptest.NewRequest("POST", "/api/v1/device/keep-alive", bytes.NewBufferString(`{"enabled":true}`))
	csrfReq.Host = "panel.local:8088"
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, csrfReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin mutation, got %d", rec.Code)
	}

	// 5. Ephemeral Overview run does NOT mutate stored template
	origTask, err := st.GetSingleTask(context.Background(), "task-bili-daily")
	if err != nil {
		t.Fatalf("GetSingleTask: %v", err)
	}
	ephPayload := map[string]any{
		"name": "首页临时测试",
		"visual": map[string]any{
			"schemaVersion": 1,
			"postAction":    "release",
			"steps": []map[string]any{
				{"id": "s1", "definitionId": "Fight", "enabled": true, "params": map[string]any{"stage": "CE-6"}},
			},
		},
	}
	b, _ := json.Marshal(ephPayload)
	req = httptest.NewRequest("POST", "/api/v1/runs/ephemeral", bytes.NewReader(b))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("ephemeral run failed: %d %s", rec.Code, rec.Body.String())
	}
	if coord.drainCalled == 0 {
		t.Fatalf("expected coordinator TriggerDrain to be called")
	}
	afterTask, _ := st.GetSingleTask(context.Background(), "task-bili-daily")
	if afterTask.Revision != origTask.Revision {
		t.Fatalf("ephemeral run must NOT mutate stored template revision")
	}

	// 6. Logout-all invalidates session immediately
	req = httptest.NewRequest("POST", "/api/v1/auth/logout-all", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout-all failed: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/v1/overview", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout-all, got %d", rec.Code)
	}

	// 7. Rate limit triggers 429 after 8 bad password attempts
	for i := 0; i < 8; i++ {
		r := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBufferString(`{"password":"wrong"}`))
		r.RemoteAddr = "10.0.0.5:12345"
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBufferString(`{"password":"wrong"}`))
	r.RemoteAddr = "10.0.0.5:12345"
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after rate limit exceeded, got %d", w.Code)
	}
}

func TestSequenceApplyResetDefaultsAndInstanceCookie(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	taskSvc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := taskSvc.SeedDefaults(context.Background()); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	coord := &stubCoordinator{}
	srv, err := NewServer(ServerConfig{
		Store:        st,
		Tasks:        taskSvc,
		Coordinator:  coord,
		CookieSuffix: "8089",
		Version:      "test-v2",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// 1. Setup issues port-scoped cookie maa_ezgui_session_8089
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/auth/setup", bytes.NewBufferString(`{"password":"strong-password-123"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "maa_ezgui_session_8089" {
		t.Fatalf("expected port-scoped cookie maa_ezgui_session_8089, got %+v", cookies)
	}
	sessCookie := cookies[0]

	passwordHash, err := st.GetSetting(t.Context(), authSettingKey)
	if err != nil {
		t.Fatal(err)
	}
	originalTask, err := st.GetSingleTask(t.Context(), "task-bili-daily")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), "panel.settings", `{"maxSequenceBlocks":3}`); err != nil {
		t.Fatal(err)
	}

	// 2. Apply Active Sequence (revision 1 -> 2)
	seqBody := `{"expectedRevision":1,"sequence":{"timezone":"Asia/Shanghai","blocks":[{"id":"b1","position":0,"kind":"daily","refId":"plan-daily-default","name":"每日长草计划","repeatMode":"loop"}]}}`
	req := httptest.NewRequest("PUT", "/api/v1/sequence", bytes.NewBufferString(seqBody))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/sequence failed: %d %s", rec.Code, rec.Body.String())
	}

	var applied domain.SequencePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &applied); err != nil || applied.Sequence.Revision != 2 || applied.Sequence.MaxBlocks != 3 {
		t.Fatalf("unexpected apply result: %+v %v", applied, err)
	}

	// 3. Stale revision 1 must return 409 Conflict
	req = httptest.NewRequest("PUT", "/api/v1/sequence", bytes.NewBufferString(seqBody))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale expectedRevision, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Reset defaults must preserve password, tasks, and active sequence
	req = httptest.NewRequest("POST", "/api/v1/system/reset-defaults", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset-defaults failed: %d %s", rec.Code, rec.Body.String())
	}
	var reset struct {
		Settings PanelSettings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil || !reflect.DeepEqual(reset.Settings, DefaultPanelSettings()) {
		t.Fatalf("reset response: %+v %v", reset, err)
	}
	if hash, err := st.GetSetting(t.Context(), authSettingKey); err != nil || hash != passwordHash {
		t.Fatalf("password hash changed after reset: %v", err)
	}
	if task, err := st.GetSingleTask(t.Context(), originalTask.ID); err != nil || !reflect.DeepEqual(task, originalTask) {
		t.Fatalf("task changed after reset: %v", err)
	}
	// Auth still valid & tasks + active sequence intact
	req = httptest.NewRequest("GET", "/api/v1/sequence", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sequence fetch after reset-defaults failed: %d", rec.Code)
	}
	var preview domain.SequencePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	applied.Sequence.MaxBlocks = DefaultPanelSettings().MaxSequenceBlocks
	if !reflect.DeepEqual(preview.Sequence, applied.Sequence) {
		t.Fatalf("active sequence changed after reset: %+v", preview.Sequence)
	}
}

func TestSequenceRequestValidationAndPreview(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{Store: st, Tasks: svc, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/sequence"+path, bytes.NewBufferString(body)))
		if rec.Code != status {
			t.Fatalf("%s %s body %s: got %d %s, want %d", method, path, body, rec.Code, rec.Body.String(), status)
		}
		return rec
	}
	for _, body := range []string{
		`{}`, `{"expectedRevision":1,"sequence":{}}`, `{"expectedRevision":1,"sequence":{"blocks":null}}`,
		`{"expectedRevision":0,"sequence":{"blocks":[]}}`, `{"expectedRevision":-1,"sequence":{"blocks":[]}}`,
	} {
		request("PUT", "", body, http.StatusBadRequest)
	}
	const draft = `{"timezone":"UTC","blocks":[{"kind":"single","refId":"task-bili-daily","repeatMode":"once","status":"completed"}]}`
	for _, body := range []string{draft, `{"sequence":` + draft + `}`} {
		rec := request("POST", "/preview", body, http.StatusOK)
		var preview domain.SequencePreview
		if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || len(preview.Timeline) != 1 {
			t.Fatalf("invalid preview: %+v %v", preview, err)
		}
	}
	request("PUT", "", `{"expectedRevision":1,"sequence":{"blocks":[{"kind":"single","refId":"missing","repeatMode":"once","status":"completed"}]}}`, http.StatusNotFound)
	request("PUT", "", `{"expectedRevision":1,"sequence":`+draft+`}`, http.StatusOK)
	request("PUT", "", `{"expectedRevision":2,"sequence":{"blocks":[]}}`, http.StatusOK)
}

func TestCookieSuffixAndInitializedSetupGuard(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := NewAuthManager(st, "a-B_8 0;\r\n非")
	if auth.cookieName != sessionCookieName+"_a-B_80" {
		t.Fatalf("unexpected cookie name %q", auth.cookieName)
	}
	if err := st.InsertSettingIfAbsent(t.Context(), authSettingKey, `"existing"`); err != nil {
		t.Fatal(err)
	}
	if err := auth.SetupPassword(t.Context(), "short"); err != store.ErrConflict {
		t.Fatalf("initialization should be checked before password processing: %v", err)
	}
}

func TestOpenVMKeepsDeviceOnline(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	coord := &stubCoordinator{}
	srv, err := NewServer(ServerConfig{Store: st, Tasks: svc, Coordinator: coord, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/device/open-vm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/device/open-vm failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/overview failed: %d %s", rec.Code, rec.Body.String())
	}
	var snap domain.OverviewSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if snap.Device.DeviceState != domain.DeviceReady || !snap.Device.KeepAlive {
		t.Fatalf("expected device ready + keepAlive after open-vm, got state=%s keepAlive=%v", snap.Device.DeviceState, snap.Device.KeepAlive)
	}
}

func TestStep2API(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	coord := &stubCoordinator{}
	dir := t.TempDir()
	manager := update.New(update.Config{Store: st, Coordinator: coord, Device: device.NewSimAdapter(device.SimConfig{}), DataDir: dir, Tasks: svc, Source: &update.SimUpdateSource{}})
	if err := manager.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(ServerConfig{Store: st, Tasks: svc, AttemptsDir: dir, Coordinator: coord, Updates: manager, ScreenUpstream: "http://127.0.0.1:8000", DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	today := time.Now().In(loc).Format(time.DateOnly)
	var d domain.DateScheduleInstance
	data := request("POST", "date-schedules", fmt.Sprintf(`{"startDate":"%s","endDate":"%s","entries":[{"date":"%s","kind":"single","taskId":"task-bili-daily","localTime":"23:00"}]}`, today, today, today), 201)
	if err := json.Unmarshal(data, &d); err != nil || d.Name != "日期排班" || len(d.Entries) != 1 || d.Entries[0].TaskID == "task-bili-daily" {
		t.Fatal(d, err)
	}
	request("GET", "date-schedules/"+d.ID, "", 200)
	request("GET", "date-schedules/missing", "", 404)
	block := fmt.Sprintf(`{"kind":"date_schedule","refId":"%s"}`, d.ID)
	request("PUT", "sequence", `{"expectedRevision":1,"sequence":{"repeatMode":"loop","blocks":[`+block+","+block+`]}}`, 409)
	request("PUT", "sequence", `{"expectedRevision":1,"sequence":{"repeatMode":"loop","blocks":[`+block+`]}}`, 200)
	for _, path := range []string{"runs/manual", "runs/ephemeral"} {
		if !bytes.Contains(request("POST", path, "{}", 409), []byte("exclusive_window_active")) {
			t.Fatal(path)
		}
	}
	request("POST", "runs/manual", `{"taskId":"task-bili-daily","force":true}`, 201)
	request("POST", "device/open-vm", "{}", 200)
	if !bytes.Contains(request("GET", "prts/events?refresh=1", "", 200), []byte("fallback")) {
		t.Fatal("offline")
	}
	request("GET", "updates/status", "", 200)
	for _, op := range []string{"maa/check", "maa/apply", "maa/rollback", "apk/check", "apk/apply"} {
		request("POST", "updates/"+op, "{}", 200)
	}
	evidence := filepath.Join(dir, "attempt", "evidence", "inc")
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(evidence, "failure.png")
	if err := os.WriteFile(path, []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertIncident(ctx, domain.Incident{ID: "inc", EvidencePath: evidence}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(request("GET", "incidents/inc", "", 200), []byte(`"hasScreenshot":true`)) {
		t.Fatal("missing screenshot")
	}
	if string(request("GET", "incidents/inc/screenshot", "", 200)) != "png" {
		t.Fatal("wrong screenshot")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	request("GET", "incidents/inc/screenshot", "", 404)
	request("GET", "incidents/missing", "", 404)
}

func TestEphemeralTaskAndPlan(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	server, err := NewServer(ServerConfig{Store: st, Tasks: svc, Coordinator: &stubCoordinator{}, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body any, status int, result any) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.Bytes()
	}
	draft := domain.SingleTask{Name: "新任务", Mode: domain.TaskModeVisual, Ephemeral: true, Visual: task.DefaultBilibiliDailyPayload()}
	var single domain.SingleTask
	request("POST", "tasks", draft, 201, &single)
	if !single.Ephemeral || single.Name != "单次任务" || single.ID == "" {
		t.Fatal(single)
	}
	// Snapshots can share a library name, regardless of creation order.
	draft.Name, draft.Ephemeral = single.Name, false
	request("POST", "tasks", draft, 201, nil)
	draft.Ephemeral = true
	request("POST", "tasks", draft, 201, nil)
	request("PUT", "tasks/"+single.ID, draft, 409, nil)
	var daily domain.PlanWithSchedule
	request("POST", "plans", domain.PlanWithSchedule{Plan: domain.Plan{Kind: domain.PlanDaily, Ephemeral: true,
		Entries: []domain.PlanEntry{{TaskID: single.ID, LocalTime: "07:30"}},
	}}, 201, &daily)
	if !daily.Plan.Ephemeral || daily.Plan.Name != "日任务" || daily.Plan.ID == "" {
		t.Fatal(daily)
	}
	request("PUT", "plans/"+daily.Plan.ID, daily, 409, nil)
	for path, id := range map[string]string{"tasks": single.ID, "plans": daily.Plan.ID} {
		if bytes.Contains(request("GET", path, nil, 200, nil), []byte(id)) {
			t.Fatalf("%s leaked %s", path, id)
		}
		all := request("GET", path+"?includeEphemeral=1", nil, 200, nil)
		if !bytes.Contains(all, []byte(id)) || !bytes.Contains(all, []byte(`"ephemeral":true`)) {
			t.Fatalf("%s missing from %s", id, all)
		}
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	date := time.Now().In(loc).AddDate(0, 0, 1).Format(time.DateOnly)
	var calendar domain.DateScheduleInstance
	request("POST", "date-schedules", domain.DateScheduleInstance{StartDate: date, EndDate: date, Entries: []domain.DateScheduleEntry{
		{Date: date, Kind: domain.SeqBlockDaily, DailyPlanID: daily.Plan.ID},
		{Date: date, Kind: domain.SeqBlockSingle, TaskID: single.ID, LocalTime: "14:00"},
	}}, 201, &calendar)
	var week domain.PlanWithSchedule
	mon := 1
	request("POST", "plans", domain.PlanWithSchedule{Plan: domain.Plan{Kind: domain.PlanWeekly, Ephemeral: true,
		Entries: []domain.PlanEntry{{DailyPlanID: daily.Plan.ID, Weekday: &mon}},
	}}, 201, &week)
	if !week.Plan.Ephemeral || week.Plan.Name != "周任务" {
		t.Fatal(week)
	}
	var applied domain.SequencePreview
	request("POST", "sequence/apply", map[string]any{"expectedRevision": 1, "sequence": domain.ActiveSequence{
		RepeatMode: domain.RepeatLoop, Blocks: []domain.SequenceBlock{
			{Kind: domain.SeqBlockSingle, RefID: single.ID, LocalTime: "06:00"},
			{Kind: domain.SeqBlockDaily, RefID: daily.Plan.ID},
			{Kind: domain.SeqBlockWeekly, RefID: week.Plan.ID},
			{Kind: domain.SeqBlockDateSchedule, RefID: calendar.ID},
		},
	}}, 200, &applied)
	if len(applied.Sequence.Blocks) != 4 || len(applied.Timeline) == 0 || applied.Timeline[0].TaskID != single.ID {
		t.Fatalf("unexpected projection: %+v", applied)
	}
}

func TestMAAFilesAndDeviceControlEndpoints(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	coord := &stubCoordinator{}
	filesDir := t.TempDir()
	srv, err := NewServer(ServerConfig{
		Store:       st,
		Tasks:       svc,
		Coordinator: coord,
		MAAFilesDir: filesDir,
		DisableAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Power policy, nav keys, and standalone launch game
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/device/power-policy", strings.NewReader(`{"policy":"panel_active"}`)))
	if rec.Code != http.StatusOK || coord.policy != domain.PowerPolicyPanelActive {
		t.Fatalf("set power policy failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/device/power-policy", strings.NewReader(`{"policy":"invalid"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid policy, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/device/keyevent", strings.NewReader(`{"key":" home "}`)))
	if rec.Code != http.StatusOK || coord.lastKey != "home" || !strings.Contains(rec.Body.String(), `"key":"home"`) {
		t.Fatalf("keyevent failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/device/launch-game", nil))
	if rec.Code != http.StatusOK || coord.gameClicks != 1 {
		t.Fatalf("launch-game failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Scoped MAA files: mkdir, upload valid .json, reject .sh and traversal, list, download, delete
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/maa/files/mkdir", strings.NewReader(`{"scope":"infrast","dir":"","name":"custom"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("mkdir failed: %d %s", rec.Code, rec.Body.String())
	}

	upload := func(scope, dir, filename, content string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("scope", scope)
		_ = w.WriteField("dir", dir)
		part, _ := w.CreateFormFile("file", filename)
		_, _ = part.Write([]byte(content))
		_ = w.Close()
		req := httptest.NewRequest("POST", "/api/v1/maa/files/upload", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}

	// Valid infrast JSON upload
	rr := upload("infrast", "custom", "normal.json", `{"title":"plan"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("upload valid json failed: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"usagePath":"custom/normal.json"`) {
		t.Fatalf("expected relative usagePath for infrast, got: %s", rr.Body.String())
	}

	// Disallowed executable extension rejected
	rr = upload("infrast", "", "evil.sh", "#!/bin/sh\necho hi")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed extension, got %d %s", rr.Code, rr.Body.String())
	}

	// Traversal rejected on list & download
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/maa/files?scope=infrast&dir=../secret", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal list, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/maa/files/download?scope=infrast&path=../../etc/passwd", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal download, got %d", rec.Code)
	}

	// List & Download uploaded file
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/maa/files?scope=infrast&dir=custom", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "rootPath") || !strings.Contains(rec.Body.String(), `"normal.json"`) {
		t.Fatalf("list failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/maa/files/download?scope=infrast&path=custom/normal.json", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"title":"plan"}` {
		t.Fatalf("download failed: %d %s", rec.Code, rec.Body.String())
	}

	// Delete file then directory
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/maa/files?scope=infrast&path=custom/normal.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete file failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/maa/files?scope=infrast&path=custom", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete dir failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSettingsRejectMalformedTargetsAndPreserveGrace(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coord := &stubCoordinator{}
	srv, err := NewServer(ServerConfig{Store: st, Coordinator: coord, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	save := func(body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	save(`{"updateProxyUrl":"http://[::1"}`, 400)
	for _, host := range []string{"localhost", "LOCALHOST.", "device.local", "device.Local.", "127.0.0.1", "[::1]"} {
		save(fmt.Sprintf(`{"webhookUrl":"https://%s/hook"}`, host), 400)
	}
	save(`{"updateProxyUrl":"http://[::1]:8080"}`, 200)
	save(`{"graceShutdownSec":90}`, 200)
	save(`{"graceShutdownSec":90,"webhookUrl":"https://example.org/hook"}`, 200)
	if !reflect.DeepEqual(coord.graceChanges, []time.Duration{90 * time.Second}) {
		t.Fatalf("unexpected grace reset: %v", coord.graceChanges)
	}
}

func TestAuthSetupThrottleAndFailureExpiry(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(ServerConfig{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	a := srv.auth
	a.maxFailures = 2
	post := func(endpoint, password string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/auth/"+endpoint, strings.NewReader(fmt.Sprintf(`{"password":%q}`, password))))
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d: %s", endpoint, w.Code, want, w.Body)
		}
	}
	post("setup", "short", 400)
	post("setup", "short", 400)
	post("setup", "long-enough", 429)
	req := httptest.NewRequest("POST", "/", nil)
	a.ClearLoginFailures(req)
	if err := st.SetSetting(t.Context(), authSettingKey, `"initialized"`); err != nil {
		t.Fatal(err)
	}
	post("setup", "long-enough", 409)
	post("login", strings.Repeat("x", 73), 401)
	post("login", "anything", 429)
	for _, record := range []bool{true, false} {
		for i := range 513 {
			a.failWindow[fmt.Sprint(i)] = []time.Time{time.Now().Add(-time.Hour)}
		}
		if record {
			a.RecordLoginFailure(req)
		} else {
			a.CheckRateLimit(req)
		}
		if len(a.failWindow) != 1 || a.CheckRateLimit(req) {
			t.Fatal("expired clients not pruned or current limit lost")
		}
	}
}

func TestRunLogsBoundedAndConfined(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "attempt")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), bytes.Repeat([]byte("x"), (2<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "stdout.log"), filepath.Join(dir, "stderr.log")); err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(ServerConfig{Store: st, AttemptsDir: root, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"attempt", "nested/../attempt", "../attempt", "."} {
		run := domain.Run{ID: fmt.Sprint(i), Origin: domain.OriginManual, Status: domain.RunSucceeded, SnapshotJSON: "{}"}
		if ok, err := st.InsertRun(t.Context(), run); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := st.CreateAttempt(t.Context(), domain.Attempt{ID: id, RunID: run.ID, Status: domain.AttemptSucceeded}); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/runs/"+run.ID+"/logs", nil))
		var logs struct{ Stdout, Stderr string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &logs) != nil {
			t.Fatalf("log response: %d", w.Code)
		}
		want := 0
		if i == 0 {
			want = 2 << 20
		}
		if len(logs.Stdout) != want || logs.Stderr != "" {
			t.Fatalf("attempt %q: stdout=%d stderr=%d", id, len(logs.Stdout), len(logs.Stderr))
		}
	}
}

func TestUploadLimitsAndScopedSymlinks(t *testing.T) {
	base := t.TempDir()
	srv, err := NewServer(ServerConfig{MAAFilesDir: base, Coordinator: &stubCoordinator{}, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	upload := func(endpoint, scope, dir, name string, content io.Reader) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("scope", scope)
		_ = mw.WriteField("dir", dir)
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(part, content); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/v1/"+endpoint, &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if endpoint == "maa/files/upload?scope=infrast" && w.Code == 413 && buf.Len() == 0 {
			t.Fatal("multipart parser consumed the entire oversized request")
		}
		return w
	}
	for _, name := range []string{"/", `a\b`} {
		if w := upload("device/files/upload", "", "/sdcard", name, strings.NewReader("x")); w.Code != 400 {
			t.Fatalf("device file %q: %d", name, w.Code)
		}
	}
	const endpoint = "maa/files/upload?scope=infrast"
	if w := upload(endpoint, "infrast", "", "large.json", strings.NewReader(strings.Repeat("x", 13<<20))); w.Code != 413 {
		t.Fatalf("oversize: %d %s", w.Code, w.Body)
	}
	if w := upload(endpoint, "videos", "", "small.mp4", strings.NewReader("x")); w.Code != 400 {
		t.Fatalf("mismatched scope: %d", w.Code)
	}
	if w := upload(endpoint, "infrast", "", "ok.json", strings.NewReader("{}")); w.Code != 200 {
		t.Fatalf("valid scoped upload: %d %s", w.Code, w.Body)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "infrast", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("infrast", filepath.Join(base, "tasks")); err != nil {
		t.Fatal(err)
	}
	if w := upload(endpoint, "infrast", "link", "escape.json", strings.NewReader("{}")); w.Code != 400 {
		t.Fatalf("upload through link: %d", w.Code)
	}
	for _, tc := range []struct{ method, target, body string }{
		{"GET", "?scope=tasks", ""},
		{"GET", "?dir=link", ""},
		{"GET", "/download?path=link/escape.json", ""},
		{"DELETE", "?path=link/escape.json", ""},
		{"POST", "/mkdir", `{"dir":"link","name":"escape"}`},
	} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/v1/maa/files"+tc.target, strings.NewReader(tc.body)))
		if w.Code != 400 {
			t.Fatalf("%s %s: %d", tc.method, tc.target, w.Code)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("escaped scope: %v %v", entries, err)
	}
}

func TestSSEClientCountCallbacksAreOrdered(t *testing.T) {
	h := NewSSEHub(1)
	connected := make(chan struct{})
	release := make(chan struct{})
	counts := make(chan int, 4)
	h.SetOnClientCountChange(func(count int) {
		h.Publish("panel", count)
		if count == 1 {
			close(connected)
			<-release
		}
		counts <- count
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}()
	<-connected
	h.mu.RLock()
	var disconnected chan struct{}
	for _, done := range h.clients {
		disconnected = done
	}
	h.mu.RUnlock()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		h.CloseAll()
	}()
	<-disconnected // CloseAll has removed the client during the callback.
	close(release)
	<-finished
	<-closed
	close(counts)
	var got []int
	for n := range counts {
		got = append(got, n)
	}
	if len(got) < 3 || got[0] != 0 || got[1] != 1 || got[len(got)-1] != 0 {
		t.Fatalf("out of order counts: %v", got)
	}
}

func TestRootAndPrefixedWebSocketScreenProxy(t *testing.T) {
	var seen []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.RequestURI())
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(ServerConfig{Store: st, ScreenUpstream: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated root WebSocket upgrade must be rejected (401), never fall through to SPA.
	req := httptest.NewRequest("GET", "/?action=multiplex", nil)
	req.Host = "panel.local"
	req.Header.Set("Origin", "http://panel.local")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated root WS upgrade, got %d", rec.Code)
	}

	// Authenticated root and /screen-proxy/ WebSocket upgrades forward query params and strip credentials.
	srvAuthOff, err := NewServer(ServerConfig{Store: st, ScreenUpstream: upstream.URL, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"/?action=multiplex",
		"/screen-proxy/?action=proxy-adb&remote=tcp%3A8886&udid=redroid%3A5555",
	} {
		r := httptest.NewRequest("GET", target, nil)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Cookie", "maa_ezgui_session=secret")
		w := httptest.NewRecorder()
		srvAuthOff.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 proxying %s, got %d %s", target, w.Code, w.Body.String())
		}
	}
	want := []string{
		"/?action=multiplex",
		"/?action=proxy-adb&remote=tcp%3A8886&udid=redroid%3A5555",
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("upstream saw %v, want %v", seen, want)
	}
}

func TestNotificationSettingsSecrets(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(ServerConfig{Store: st, Coordinator: &stubCoordinator{}, DisableAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/settings", strings.NewReader(body)))
		if w.Code != want || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("unexpected status or secret disclosure: %d", w.Code)
		}
		return w.Body.String()
	}
	raw := `{"webhookUrl":"https://example.org/private","notifications":{"telegramToken":"13:private_test_1234567890","telegramChatId":"123","smtpHost":"smtp.example.org","smtpFrom":"a@example.org","smtpTo":"b@example.org","smtpPassword":"private"}}`
	request("PUT", raw, 200)
	var snapshot struct {
		Settings PanelSettings `json:"settings"`
	}
	if err = json.Unmarshal([]byte(request("GET", "", 200)), &snapshot); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(snapshot.Settings)
	if strings.Count(string(b), "********") != 3 {
		t.Fatal("missing masks")
	}
	request("PUT", string(b), 200)
	request("PUT", strings.Replace(string(b), "smtp.example.org", "smtp.example.net", 1), 400)
	request("PUT", strings.Replace(string(b), `"123"`, `"456"`, 1), 400)
	request("PUT", `{"webhookUrl":"********"}`, 200)
	ps := srv.loadSettings(t.Context())
	if ps.Notifications.SMTPPassword != "private" || ps.Notifications.TelegramToken != "13:private_test_1234567890" || ps.WebhookURL != "https://example.org/private" {
		t.Fatal("lost saved channels")
	}
	request("PUT", `{"notifications":{}}`, 200)
	if strings.Contains(request("GET", "", 200), "********") {
		t.Fatal("failed to clear")
	}
}

func TestValidateMAAJSONContent(t *testing.T) {
	t.Parallel()
	validCases := []struct {
		name string
		body []byte
	}{
		{"plain object", []byte(`{"title":"test","plans":[]}`)},
		{"utf8 bom object", append([]byte{0xEF, 0xBB, 0xBF}, []byte("{\"stage_name\":\"1-7\"}\n")...)},
	}
	for _, tc := range validCases {
		if err := validateMAAJSONContent(tc.body); err != nil {
			t.Fatalf("%s unexpectedly rejected: %v", tc.name, err)
		}
	}

	invalidCases := []struct {
		name string
		body []byte
	}{
		{"shell script renamed json", []byte("#!/bin/sh\nrm -rf /\n")},
		{"html script", []byte("<script>alert(1)</script>")},
		{"polyglot trailing garbage", []byte(`{"a":1}<script>alert(1)</script>`)},
		{"two json objects", []byte(`{"a":1}{"b":2}`)},
		{"json array", []byte(`[1,2,3]`)},
		{"json null", []byte(`null`)},
		{"nul byte", []byte("{\"a\":1}\x00")},
		{"invalid utf8", []byte{0xff, 0xfe, '{', '}'}},
	}
	for _, tc := range invalidCases {
		if err := validateMAAJSONContent(tc.body); err == nil {
			t.Fatalf("%s unexpectedly accepted", tc.name)
		}
	}
}

func TestRestartReservesIdleCoordinator(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	coord := coordinator.New(coordinator.Config{Store: st, AttemptsDir: t.TempDir(), Device: device.NewSimAdapter(device.SimConfig{}), Executor: maa.NewSimExecutor(maa.SimConfig{})})
	if err := coord.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer coord.Stop(context.Background())
	restarted := make(chan struct{}, 3)
	s := &Server{cfg: ServerConfig{Coordinator: coord, OnRestart: func() { restarted <- struct{}{} }}}
	request := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.handleRestart(rec, httptest.NewRequest("POST", "/api/v1/system/restart", nil))
		if rec.Code != want || want == 409 && !strings.Contains(rec.Body.String(), "稍后重试") {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	lease, err := coord.OpenScreen(ctx, "tab")
	if err != nil {
		t.Fatal(err)
	}
	request(409)
	select {
	case <-restarted:
		t.Fatal("restarted with live lease")
	case <-time.After(350 * time.Millisecond):
	}
	if err := coord.ReleaseLease(ctx, lease.LeaseID); err != nil {
		t.Fatal(err)
	}
	request(200)
	request(409)
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("restart callback missing")
	}
}

func TestIncidentLogHeadAndTail(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.InsertRun(ctx, domain.Run{ID: "run", Origin: domain.OriginManual, Status: domain.RunFailed}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAttempt(ctx, domain.Attempt{ID: "a", RunID: "run", Status: domain.AttemptFailed}); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	dir := filepath.Join(base, "a")
	evidence := filepath.Join(dir, "evidence")
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertIncident(ctx, domain.Incident{ID: "inc", AttemptID: "a", EvidencePath: evidence}); err != nil {
		t.Fatal(err)
	}
	first, last := strings.Repeat("A", 64<<10), strings.Repeat("Z", 192<<10)
	for path, data := range map[string]string{
		"stdout.log": first + "middle" + last, "stderr.log": first + last,
		"evidence/logcat.txt": first + "middle" + last,
		"evidence/meta.json":  `{"summary":"` + first + last + `"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{cfg: ServerConfig{Store: st, AttemptsDir: base}}
	req := httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("incidentId", "inc")
	rec := httptest.NewRecorder()
	s.handleIncident(rec, req)
	var got IncidentDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.MAA.Truncated || !got.Android.Truncated || got.MAA.Stderr != first+last || got.Meta == nil {
		t.Fatal("wrong truncation flags, exact-limit log or metadata")
	}
	for _, data := range []string{got.MAA.Stdout, got.Android.Logcat} {
		if !strings.HasPrefix(data, first) || !strings.HasSuffix(data, last) || !strings.Contains(data, "中间部分已省略") || strings.Contains(data, "middle") {
			t.Fatal("missing head, tail or truncation notice")
		}
	}
}
