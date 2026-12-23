package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/api"
	"github.com/maa-ezgui/maa-ezgui/internal/coordinator"
	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/incident"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/prts"
	"github.com/maa-ezgui/maa-ezgui/internal/schedule"
	"github.com/maa-ezgui/maa-ezgui/internal/sequence"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
	"github.com/maa-ezgui/maa-ezgui/web"
)

type Config struct {
	ListenAddr     string
	DataDir        string
	ComposeDir     string
	ADBAddr        string
	ScreenUpstream string
	MAABinary      string
	ControlSocket  string
	SimMode        bool
	DisableAuth    bool
	Version        string
	Commit         string
}

func DefaultConfig() Config {
	dataDir := os.Getenv("MAA_EZGUI_DATA_DIR")
	if dataDir == "" {
		dataDir = "/var/lib/maa-ezgui"
	}
	return Config{
		ListenAddr:     envOr("MAA_EZGUI_LISTEN", "0.0.0.0:8088"),
		DataDir:        dataDir,
		ComposeDir:     envOr("MAA_EZGUI_COMPOSE_DIR", "/srv/stacks/redroid"),
		ADBAddr:        envOr("MAA_EZGUI_ADB_ADDR", "127.0.0.1:5555"),
		ScreenUpstream: envOr("MAA_EZGUI_SCREEN_UPSTREAM", "http://127.0.0.1:8000"),
		MAABinary:      envOr("MAA_EZGUI_MAA_BIN", "/usr/local/bin/maa"),
		ControlSocket:  filepath.Join(dataDir, "control.sock"),
		Version:        "dev",
		Commit:         "local",
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func (c Config) DoctorConfig() doctor.Config {
	return doctor.Config{
		ListenAddr: c.ListenAddr, DataDir: c.DataDir, ComposeDir: c.ComposeDir,
		ADBAddr: c.ADBAddr, ScreenUpstream: c.ScreenUpstream, MAABinary: c.MAABinary,
	}
}

func (c Config) dbPath() string {
	return filepath.Join(c.DataDir, "panel.db")
}

func (c Config) attemptsDir() string {
	return filepath.Join(c.DataDir, "attempts")
}

func (c Config) bundleRoot() string {
	return filepath.Join(c.DataDir, "maa")
}

func (c Config) maaFilesDir() string {
	return filepath.Join(c.DataDir, "maa-files")
}

// Serve runs the long-lived control plane (HTTP + SSE + WS proxy + Coordinator + Unix control socket).
func Serve(ctx context.Context, cfg Config) error {
	ctx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	st, err := store.Open(cfg.dbPath())
	if err != nil {
		return err
	}
	defer st.Close()

	reg, err := task.LoadRegistry()
	if err != nil {
		return err
	}
	compiler := task.NewCompiler(reg)
	taskSvc := task.NewService(st, reg, compiler)
	if err := taskSvc.SeedDefaults(ctx); err != nil {
		return fmt.Errorf("seed defaults: %w", err)
	}

	sse := api.NewSSEHub(256)

	var dev domain.DeviceAdapter
	var exec domain.MAAExecutor
	if cfg.SimMode {
		dev = device.NewSimAdapter(device.SimConfig{
			BootDelay:   300 * time.Millisecond,
			LaunchDelay: 200 * time.Millisecond,
			ScreenDelay: 100 * time.Millisecond,
		})
		exec = maa.NewSimExecutor(maa.SimConfig{StepDelay: 1200 * time.Millisecond})
	} else {
		dev = device.NewRedroidAdapter(device.RedroidConfig{
			ComposeDir:     cfg.ComposeDir,
			ADBAddr:        cfg.ADBAddr,
			ScreenUpstream: cfg.ScreenUpstream,
		})
		exec = maa.NewCLIExecutor(maa.CLIConfig{
			BundleRoot:   cfg.bundleRoot(),
			SystemBinary: cfg.MAABinary,
			UserFilesDir: cfg.maaFilesDir(),
			ADBAddress:   cfg.ADBAddr,
		})
	}

	for _, sub := range []string{"infrast", "copilot", "tasks", "videos"} {
		_ = os.MkdirAll(filepath.Join(cfg.maaFilesDir(), sub), 0o750)
	}

	graceDur := 10 * time.Minute
	if rawSettings, sErr := st.GetSetting(ctx, "panel.settings"); sErr == nil && rawSettings != "" {
		var ps api.PanelSettings
		if json.Unmarshal([]byte(rawSettings), &ps) == nil && ps.GraceShutdownSec >= 30 {
			graceDur = time.Duration(ps.GraceShutdownSec) * time.Second
		}
	}

	scheduler := newScheduler(st, taskSvc, sse)
	collector := incident.NewCollector(st, dev, sse)
	coord := coordinator.New(coordinator.Config{
		Store: st,
		ExclusiveWindowChecker: func(ctx context.Context, now time.Time) (*domain.ExclusiveWindowInfo, error) {
			current, err := scheduler.active.Current(ctx, now)
			return current.ExclusiveWindow, err
		},
		Device:        dev,
		Executor:      exec,
		Compiler:      compiler,
		Publisher:     sse,
		Collector:     collector,
		AttemptsDir:   cfg.attemptsDir(),
		ADBAddress:    cfg.ADBAddr,
		GraceDuration: graceDur,
	})
	sse.SetOnClientCountChange(func(count int) {
		coord.SetPanelActive(count > 0)
	})
	var source update.Source = update.OfficialSource{
		PanelVersion: cfg.Version,
		HTTPSource:   update.HTTPSource{MAAURL: os.Getenv("MAA_EZGUI_MAA_MANIFEST"), APKURL: os.Getenv("MAA_EZGUI_APK_MANIFEST")},
		Store:        st,
	}
	if cfg.SimMode {
		source = &update.SimUpdateSource{}
	}
	updates := update.New(update.Config{
		PanelVersion: cfg.Version, SimMode: cfg.SimMode, Store: st, Tasks: taskSvc,
		Coordinator: coord, Device: dev, Publisher: sse, Collector: collector,
		DataDir: cfg.DataDir, ADBAddr: cfg.ADBAddr, SystemBinary: cfg.MAABinary,
		Source: source, CertSHA256: os.Getenv("MAA_EZGUI_APK_CERT_SHA256"),
	})
	if err := updates.Reconcile(ctx); err != nil {
		return fmt.Errorf("reconcile updates: %w", err)
	}
	if err := coord.Start(ctx); err != nil {
		return fmt.Errorf("start coordinator: %w", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = coord.Stop(stopCtx)
	}()

	monitorDone := make(chan struct{})
	go func() { defer close(monitorDone); collector.Monitor(ctx, cfg.DataDir) }()
	defer func() { cancelServe(); <-monitorDone }()
	updateDone := make(chan struct{})
	go func() { defer close(updateDone); updates.Run(ctx) }()
	defer func() { cancelServe(); <-updateDone }()

	// Local Unix control socket so manual `maa-ezgui enqueue` / `drain` can wake Coordinator.
	ctlServer, err := startControlSocket(cfg.ControlSocket, coord)
	if err != nil {
		slog.Warn("control socket unavailable", "path", cfg.ControlSocket, "err", err)
	} else {
		defer ctlServer.Close()
	}

	distFS, err := web.DistFS()
	if err != nil {
		return fmt.Errorf("embed web dist: %w", err)
	}

	_, port, _ := net.SplitHostPort(cfg.ListenAddr)
	var restart func()
	if !cfg.SimMode {
		restart = cancelServe
	}
	calendar := &prts.Client{Store: st, Offline: cfg.SimMode}
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			calendar.Events(ctx, time.Now(), 90, false, false)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	apiSrv, err := api.NewServer(api.ServerConfig{
		Doctor:         cfg.DoctorConfig(),
		SimMode:        cfg.SimMode,
		Updates:        updates,
		PRTS:           calendar,
		CookieSuffix:   port,
		OnRestart:      restart,
		Store:          st,
		Tasks:          taskSvc,
		Coordinator:    coord,
		Executor:       exec,
		SSE:            sse,
		ScreenUpstream: cfg.ScreenUpstream,
		AttemptsDir:    cfg.attemptsDir(),
		MAAFilesDir:    cfg.maaFilesDir(),
		StaticFS:       distFS,
		Version:        cfg.Version,
		Commit:         cfg.Commit,
		DisableAuth:    cfg.DisableAuth,
	})
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	scheduleDone := make(chan struct{})
	go func() {
		defer close(scheduleDone)
		scheduler.run(ctx, time.Now, coord.TriggerDrain)
	}()
	defer func() { cancelServe(); <-scheduleDone }()

	errCh := make(chan error, 1)
	go func() {
		slog.Info("maa-EZGUI listening", "addr", cfg.ListenAddr, "sim", cfg.SimMode, "dataDir", cfg.DataDir)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		sse.CloseAll()
		shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

// Both the panel and manual enqueue must pick the same authority.
// Only a never-applied sequence may fall back to legacy schedules.
type scheduler struct {
	st     *store.Store
	active *sequence.Engine
	legacy *schedule.Expander
}

func newScheduler(st *store.Store, tasks *task.Service, pub domain.EventPublisher) scheduler {
	return scheduler{st: st, active: sequence.NewEngine(st, tasks, pub), legacy: schedule.NewExpander(st, tasks, pub)}
}

func (s scheduler) expand(ctx context.Context, now time.Time) (int, error) {
	seq, err := s.st.GetActiveSequence(ctx)
	if err != nil {
		return 0, err
	}
	if seq.Revision > 1 || len(seq.Blocks) > 0 {
		return s.active.ExpandActiveSequence(ctx, now)
	}
	return s.legacy.ExpandAll(ctx, now)
}

// Check immediately on startup. Anchor the next wakeup to the minute we
// checked, so a slow expansion crossing a boundary catches up immediately.
func (s scheduler) run(ctx context.Context, now func() time.Time, drain func(context.Context) error) {
	for ctx.Err() == nil {
		checked := now()
		if _, err := s.expand(ctx, checked); err != nil && ctx.Err() == nil {
			slog.Error("schedule expansion failed", "err", err)
		}
		if err := drain(ctx); err != nil && ctx.Err() == nil {
			slog.Error("schedule drain failed", "err", err)
		}
		timer := time.NewTimer(nextMinute(checked).Sub(now()))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func nextMinute(t time.Time) time.Time {
	return t.Truncate(time.Minute).Add(time.Minute)
}

// Enqueue expands all enabled schedules into SQLite and nudges the running daemon (if present).
func Enqueue(ctx context.Context, cfg Config) error {
	st, err := store.Open(cfg.dbPath())
	if err != nil {
		return err
	}
	defer st.Close()

	reg, err := task.LoadRegistry()
	if err != nil {
		return err
	}
	taskSvc := task.NewService(st, reg, task.NewCompiler(reg))
	n, err := newScheduler(st, taskSvc, nil).expand(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	slog.Info("schedule expansion complete", "inserted", n)
	if n > 0 {
		_ = pingControlSocket(cfg.ControlSocket, "/drain")
	}
	return nil
}

// Drain asks the running daemon to immediately evaluate queued work.
func Drain(ctx context.Context, cfg Config) error {
	return pingControlSocket(cfg.ControlSocket, "/drain")
}

// Reconcile runs a one-shot state inspection / database integrity check.
func Reconcile(ctx context.Context, cfg Config) error {
	st, err := store.OpenForBackup(cfg.dbPath())
	if err != nil {
		return err
	}
	defer st.Close()
	ds, err := st.GetDeviceState(ctx)
	if err != nil {
		return err
	}
	slog.Info("reconcile ok", "deviceState", ds.DeviceState, "operation", ds.Operation, "stateVersion", ds.StateVersion)
	return nil
}

func startControlSocket(sockPath string, coord domain.CoordinatorService) (*http.Server, error) {
	if sockPath == "" {
		return nil, errors.New("empty socket path")
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(sockPath, 0o660)

	mux := http.NewServeMux()
	var mu sync.Mutex
	var release func()
	var timer *time.Timer
	resume := func() {
		mu.Lock()
		defer mu.Unlock()
		if release != nil {
			release()
			release = nil
		}
	}
	mux.HandleFunc("POST /resume", func(w http.ResponseWriter, r *http.Request) { resume() })
	mux.HandleFunc("POST /quiesce", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if release != nil {
			w.WriteHeader(409)
			return
		}
		fn, err := coord.AcquireUpdateSlot(r.Context(), "deployment")
		if err != nil {
			w.WriteHeader(409)
			return
		}
		release = fn
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(10*time.Minute, resume)
	})
	mux.HandleFunc("POST /drain", func(w http.ResponseWriter, r *http.Request) {
		if err := coord.TriggerDrain(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = srv.Serve(ln)
	}()
	return srv, nil
}

func pingControlSocket(sockPath, path string) error {
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: tr,
	}
	resp, err := client.Post("http://unix"+path, "application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 409 {
		return store.ErrConflict
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("control socket %s returned %d", path, resp.StatusCode)
	}
	return nil
}

func Backup(ctx context.Context, cfg Config, dest string) error {
	if dest == "" {
		return errors.New("backup requires --dest")
	}
	if _, err := os.Stat(cfg.dbPath()); err != nil {
		return err
	}
	st, err := store.OpenForBackup(cfg.dbPath())
	if err != nil {
		return err
	}
	defer st.Close()
	return st.BackupOnline(ctx, dest)
}

func WaitIdle(ctx context.Context, cfg Config) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := pingControlSocket(cfg.ControlSocket, "/quiesce"); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrConflict) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
func Resume(ctx context.Context, cfg Config) error {
	return pingControlSocket(cfg.ControlSocket, "/resume")
}
