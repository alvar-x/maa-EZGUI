package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

type testClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*queuedTimer
}

type queuedTimer struct {
	when time.Time
	fire func()
}

func (*queuedTimer) Stop() bool { return false }

func (clock *testClock) Now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

func (clock *testClock) AfterFunc(delay time.Duration, fn func()) Timer {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	timer := &queuedTimer{clock.now.Add(delay), fn}
	clock.timers = append(clock.timers, timer)
	return timer
}

func (clock *testClock) advance(delay time.Duration) {
	clock.mu.Lock()
	clock.now = clock.now.Add(delay)
	var due []*queuedTimer
	clock.timers = slices.DeleteFunc(clock.timers, func(timer *queuedTimer) bool {
		if timer.when.After(clock.now) {
			return false
		}
		due = append(due, timer)
		return true
	})
	clock.mu.Unlock()
	for _, timer := range due {
		timer.fire()
	}
}

type target struct {
	*device.SimAdapter
	boots, stops, launches, collections atomic.Int32
	prelaunchPackage                    atomic.Value
	stoppedBeforeEvidence               atomic.Bool
	bootErr                             error
	lastCategory                        atomic.Value
}

func (dev *target) BootAndWait(ctx context.Context) error {
	dev.boots.Add(1)
	if dev.bootErr != nil {
		return dev.bootErr
	}
	return dev.SimAdapter.BootAndWait(ctx)
}

func (dev *target) Shutdown(ctx context.Context) error {
	if dev.collections.Load() == 0 {
		dev.stoppedBeforeEvidence.Store(true)
	}
	dev.stops.Add(1)
	return dev.SimAdapter.Shutdown(ctx)
}

func (dev *target) LaunchGame(ctx context.Context, pkg, act string) error {
	dev.launches.Add(1)
	return dev.SimAdapter.LaunchGame(ctx, pkg, act)
}

func (dev *target) PrelaunchGame(ctx context.Context, pkg, act string, tries int) (domain.PrelaunchResult, error) {
	dev.prelaunchPackage.Store(pkg)
	return dev.SimAdapter.PrelaunchGame(ctx, pkg, act, tries)
}

func (dev *target) Collect(ctx context.Context, request domain.IncidentCollectRequest) (*domain.Incident, error) {
	dev.lastCategory.Store(request.Category)
	dev.collections.Add(1)
	return &domain.Incident{AttemptID: request.AttemptID, EvidencePath: request.AttemptDir + "/evidence"}, nil
}

type events struct {
	mu    sync.Mutex
	kinds []string
}

func (log *events) Publish(kind string, payload any) {
	log.mu.Lock()
	defer log.mu.Unlock()
	log.kinds = append(log.kinds, kind)
}

type fixture struct {
	*Coordinator
	clock  *testClock
	db     *store.Store
	device *target
	events *events
}

func must(test *testing.T, err error) {
	test.Helper()
	if err != nil {
		test.Fatal(err)
	}
}

func setup(test *testing.T, dev device.SimConfig, executor maa.SimConfig, before func(*store.Store)) *fixture {
	test.Helper()
	db, err := store.Open(":memory:")
	must(test, err)
	test.Cleanup(func() { must(test, db.Close()) })
	if before != nil {
		before(db)
	}
	clock := &testClock{now: time.Unix(1_800_000_000, 0)}
	adapter := &target{SimAdapter: device.NewSimAdapter(dev)}
	log := &events{}
	coord := New(Config{Clock: clock, Store: db, Device: adapter, Executor: maa.NewSimExecutor(executor), AttemptsDir: test.TempDir(), Collector: adapter, Publisher: log})
	must(test, coord.Start(test.Context()))
	test.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		must(test, coord.Stop(ctx))
	})
	return &fixture{coord, clock, db, adapter, log}
}

func (fixture *fixture) snapshot(test *testing.T) domain.OverviewSnapshot {
	test.Helper()
	snapshot, err := fixture.Snapshot(test.Context())
	must(test, err)
	return snapshot
}

func (fixture *fixture) until(test *testing.T, ok func(domain.OverviewSnapshot) bool) domain.OverviewSnapshot {
	test.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		snapshot := fixture.snapshot(test)
		if ok(snapshot) {
			return snapshot
		}
		if time.Now().After(deadline) {
			test.Fatalf("timed out: %+v", snapshot)
		}
		time.Sleep(time.Millisecond)
	}
}

func (fixture *fixture) queue(test *testing.T, id string, origin domain.RunOrigin, expires *int64) {
	test.Helper()
	snapshot, err := json.Marshal(domain.RunSnapshot{TaskName: "daily", Compiled: &domain.CompiledTask{NeedsGameStart: true, Steps: []domain.CompiledStep{{Ordinal: 1, StepInstanceID: "one", MAAType: "Fight"}, {Ordinal: 2, StepInstanceID: "two", MAAType: "Fight"}}}})
	must(test, err)
	fixture.queueSnapshot(test, id, origin, expires, string(snapshot))
}

func (fixture *fixture) queueSnapshot(test *testing.T, id string, origin domain.RunOrigin, expires *int64, snapshot string) {
	test.Helper()
	now := fixture.clock.Now().UnixMilli()
	inserted, err := fixture.db.InsertRun(test.Context(), domain.Run{ID: id, Origin: origin, Status: domain.RunQueued, SnapshotJSON: snapshot, AvailableAt: now, CreatedAt: now, ExpiresAt: expires})
	must(test, err)
	if !inserted {
		test.Fatal("not queued")
	}
	must(test, fixture.TriggerDrain(test.Context()))
}

func (fixture *fixture) waitRun(test *testing.T, id string, status domain.RunStatus) domain.RunSummary {
	test.Helper()
	var result domain.RunSummary
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool {
		for _, run := range snapshot.RecentRuns {
			if run.ID == id && run.Status == status && run.LatestAttempt != nil {
				result = run
				return true
			}
		}
		return false
	})
	return result
}

func TestReconnectAt299SecondsRejectsDispatchedShutdown(test *testing.T) {
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{}, nil)
	ctx := test.Context()
	first, err := fixture.OpenGame(ctx, "tab")
	must(test, err)
	if !first.GameStarted || first.ScreenURL != "/screen-proxy/" {
		test.Fatal(first)
	}
	must(test, fixture.ReleaseLease(ctx, first.LeaseID))
	released := fixture.snapshot(test)
	if released.GraceRemainingSec != 600 {
		test.Fatal(released)
	}
	fixture.clock.advance(599 * time.Second)
	second, err := fixture.OpenScreen(ctx, "other")
	must(test, err)
	fixture.clock.advance(time.Second)
	snapshot := fixture.snapshot(test)
	if fixture.device.stops.Load() != 0 || fixture.device.launches.Load() != 1 || snapshot.Device.DeviceState != domain.DeviceReady || snapshot.Device.StateVersion <= released.Device.StateVersion || snapshot.Device.GraceUntil != nil {
		test.Fatal(snapshot)
	}
	must(test, fixture.ReleaseLease(ctx, second.LeaseID))
	fixture.clock.advance(600 * time.Second)
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool { return snapshot.Device.DeviceState == domain.DeviceOff })
	if fixture.device.stops.Load() != 1 {
		test.Fatal("expected one fenced shutdown")
	}
}

func TestDeferralManualPriorityAndImmediateDrain(test *testing.T) {
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{}, nil)
	screen, err := fixture.OpenScreen(test.Context(), "tab")
	must(test, err)
	fixture.queue(test, "schedule", domain.OriginSchedule, nil)
	for _, origin := range []domain.RunOrigin{domain.OriginManual, domain.OriginOverviewEphemeral} {
		fixture.queue(test, string(origin), origin, nil)
		fixture.waitRun(test, string(origin), domain.RunSucceeded)
	}
	snapshot := fixture.snapshot(test)
	count, err := fixture.db.CountAttemptsByRun(test.Context(), "schedule")
	must(test, err)
	if count != 0 || snapshot.QueuedCount != 1 || snapshot.ActiveLeaseCount != 1 {
		test.Fatal(snapshot)
	}
	must(test, fixture.ReleaseLease(test.Context(), screen.LeaseID))
	run := fixture.waitRun(test, "schedule", domain.RunSucceeded)
	if run.CompletedSteps != 2 || run.LatestAttempt.AttemptNo != 1 {
		test.Fatal(run)
	}
	fixture.events.mu.Lock()
	defer fixture.events.mu.Unlock()
	for _, kind := range []string{"device.state_changed", "lease.changed", "run.started", "run.step_updated", "attempt.log_line", "run.finished"} {
		if !slices.Contains(fixture.events.kinds, kind) {
			test.Errorf("missing %s", kind)
		}
	}
}

func TestCancelTakeoverRetainsLease(test *testing.T) {
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{StepDelay: time.Hour}, nil)
	fixture.queue(test, "active", domain.OriginManual, nil)
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool {
		return snapshot.LiveProgress != nil && snapshot.LiveProgress.Status == domain.StepRunning
	})
	screen, err := fixture.OpenScreen(test.Context(), "watch")
	must(test, err)
	must(test, fixture.CancelActiveRun(test.Context(), screen.LeaseID))
	run := fixture.waitRun(test, "active", domain.RunCancelled)
	if run.LatestAttempt.Status != domain.AttemptCancelled || run.Steps[0].Status != domain.StepStopped {
		test.Fatal(run)
	}
	_, err = fixture.HeartbeatLease(test.Context(), screen.LeaseID)
	must(test, err)
	snapshot := fixture.snapshot(test)
	if snapshot.ActiveLeaseCount != 1 || snapshot.Device.DeviceState != domain.DeviceReady || snapshot.Device.Operation != domain.OpNone {
		test.Fatal(snapshot)
	}
	var count int
	must(test, fixture.db.DB().QueryRow(`SELECT count(*) FROM intervention WHERE attempt_id=? AND ordinal=1`, run.LatestAttempt.ID).Scan(&count))
	if count != 1 {
		test.Fatal(count)
	}
}

func TestMidRunFailureCollectsBeforeShutdownWithoutReplay(test *testing.T) {
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{FailOrdinal: 2}, nil)
	fixture.queue(test, "crash", domain.OriginSchedule, nil)
	run := fixture.waitRun(test, "crash", domain.RunFailed)
	if run.CompletedSteps != 1 || run.Steps[1].Status != domain.StepFailed || run.LatestAttempt.EvidencePath == "" || fixture.device.collections.Load() != 1 {
		test.Fatal(run)
	}
	fixture.clock.advance(601 * time.Second)
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool { return snapshot.Device.DeviceState == domain.DeviceOff })
	must(test, fixture.TriggerDrain(test.Context()))
	count, err := fixture.db.CountAttemptsByRun(test.Context(), "crash")
	must(test, err)
	if count != 1 || fixture.device.stoppedBeforeEvidence.Load() {
		test.Fatal("unsafe restart or shutdown")
	}
}

func TestPrelaunchBackoffBoundedByExpiry(test *testing.T) {
	fixture := setup(test, device.SimConfig{PrelaunchError: errors.New("native crash")}, maa.SimConfig{}, nil)
	expires := fixture.clock.Now().Add(150 * time.Second).UnixMilli()
	fixture.queue(test, "retry", domain.OriginSchedule, &expires)
	fixture.waitRun(test, "retry", domain.RunQueued)
	fixture.clock.advance(29 * time.Second)
	must(test, fixture.TriggerDrain(test.Context()))
	if run := fixture.waitRun(test, "retry", domain.RunQueued); run.LatestAttempt.AttemptNo != 1 {
		test.Fatal(run)
	}
	fixture.clock.advance(time.Second)
	if run := fixture.waitRun(test, "retry", domain.RunFailed); run.LatestAttempt.AttemptNo != 2 {
		test.Fatal(run)
	}
}

func TestRetryLimitAndRunnableQueueBeatsShutdown(test *testing.T) {
	fixture := setup(test, device.SimConfig{PrelaunchError: errors.New("native crash")}, maa.SimConfig{}, nil)
	fixture.queue(test, "retry", domain.OriginSchedule, nil)
	for index, delay := range []time.Duration{30 * time.Second, 120 * time.Second, 300 * time.Second} {
		run := fixture.waitRun(test, "retry", domain.RunQueued)
		if run.LatestAttempt.AttemptNo != index+1 {
			test.Fatal(run)
		}
		fixture.clock.advance(delay)
	}
	run := fixture.waitRun(test, "retry", domain.RunFailed)
	if run.LatestAttempt.AttemptNo != 4 || fixture.device.stops.Load() != 0 {
		test.Fatal(run)
	}
}

func TestAbandonedOpenDoesNotLeaveLease(test *testing.T) {
	fixture := setup(test, device.SimConfig{ScreenDelay: time.Hour}, maa.SimConfig{}, nil)
	ctx, cancel := context.WithCancel(test.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := fixture.OpenScreen(ctx, "gone")
		result <- err
	}()
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool { return snapshot.ActiveLeaseCount == 1 })
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		test.Fatal(err)
	}
	fixture.until(test, func(snapshot domain.OverviewSnapshot) bool { return snapshot.ActiveLeaseCount == 0 })
}

func TestLeaseExpiryHeartbeatAndUpdateSlot(test *testing.T) {
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{}, nil)
	ctx := test.Context()
	release, err := fixture.AcquireUpdateSlot(ctx, "update")
	must(test, err)
	if _, err := fixture.OpenScreen(ctx, "blocked"); !errors.Is(err, store.ErrConflict) {
		test.Fatal(err)
	}
	release()
	release()
	item, err := fixture.OpenScreen(ctx, "watch")
	must(test, err)
	fixture.queue(test, "waiting", domain.OriginSchedule, nil)
	fixture.clock.advance(10 * time.Second)
	_, err = fixture.HeartbeatLease(ctx, item.LeaseID)
	must(test, err)
	fixture.clock.advance(25 * time.Second)
	if fixture.snapshot(test).ActiveLeaseCount != 1 {
		test.Fatal("stale lease timer")
	}
	fixture.clock.advance(10 * time.Second)
	fixture.waitRun(test, "waiting", domain.RunSucceeded)
	must(test, fixture.SetKeepAlive(ctx, true))
	fixture.clock.advance(5 * time.Minute)
	if fixture.snapshot(test).Device.DeviceState != domain.DeviceReady {
		test.Fatal("ignored keep alive")
	}
}

func TestReconcileOrphanBeforeAcceptingWork(test *testing.T) {
	ctx := test.Context()
	fixture := setup(test, device.SimConfig{InitialProbe: domain.DeviceProbe{ContainerRunning: true}}, maa.SimConfig{}, func(db *store.Store) {
		_, err := db.InsertRun(ctx, domain.Run{ID: "orphan", Origin: domain.OriginManual, Status: domain.RunRunning, SnapshotJSON: "{}"})
		must(test, err)
		must(test, db.CreateAttempt(ctx, domain.Attempt{ID: "old", RunID: "orphan", AttemptNo: 1, Status: domain.AttemptRunning}))
		must(test, db.UpsertStepResult(ctx, domain.StepResult{AttemptID: "old", Ordinal: 1, Status: domain.StepRunning, Confidence: domain.ConfidenceHigh}))
	})
	run := fixture.waitRun(test, "orphan", domain.RunFailed)
	if run.LatestAttempt.Status != domain.AttemptInterrupted || run.Steps[0].Status != domain.StepUnknown || fixture.snapshot(test).Device.DeviceState != domain.DeviceReady {
		test.Fatal(run)
	}
}

func TestOpenVMBootsWithoutLaunchingGame(test *testing.T) {
	ctx := test.Context()
	fixture := setup(test, device.SimConfig{}, maa.SimConfig{}, nil)
	must(test, fixture.OpenVM(ctx))
	snap := fixture.snapshot(test)
	if snap.Device.DeviceState != domain.DeviceReady || snap.Device.PowerPolicy != domain.PowerPolicyScreenIdle10m || snap.GraceRemainingSec != 600 || snap.ActiveLeaseCount != 0 {
		test.Fatalf("unexpected snapshot after OpenVM: %+v", snap)
	}
	// Switching policy to always_on cancels grace countdown
	must(test, fixture.SetPowerPolicy(ctx, domain.PowerPolicyAlwaysOn))
	snap = fixture.snapshot(test)
	if !snap.Device.KeepAlive || snap.Device.GraceUntil != nil || snap.GraceRemainingSec != 0 {
		test.Fatalf("expected always_on to clear grace countdown: %+v", snap)
	}
	// Switching to panel_active keeps VM online while panel is connected, and starts countdown when disconnected
	fixture.SetPanelActive(true)
	must(test, fixture.SetPowerPolicy(ctx, domain.PowerPolicyPanelActive))
	fixture.until(test, func(s domain.OverviewSnapshot) bool {
		return s.Device.PowerPolicy == domain.PowerPolicyPanelActive && s.Device.GraceUntil == nil
	})
	fixture.SetPanelActive(false)
	fixture.until(test, func(s domain.OverviewSnapshot) bool { return s.Device.GraceUntil != nil && s.GraceRemainingSec > 0 })
	// Navigation keys & standalone game launch work while device is ready
	must(test, fixture.SendKeyEvent(ctx, "back"))
	must(test, fixture.SendKeyEvent(ctx, "home"))
	must(test, fixture.LaunchGameOnDevice(ctx))
	if fixture.device.launches.Load() != 1 {
		test.Fatalf("expected LaunchGameOnDevice to call LaunchGame once, got %d", fixture.device.launches.Load())
	}
	// Calling OpenVM again when already ready is idempotent and succeeds.
	must(test, fixture.OpenVM(ctx))
	// Explicit ShutdownVM cleanly powers off the VM while preserving chosen PowerPolicy.
	must(test, fixture.ShutdownVM(ctx))
	snap = fixture.snapshot(test)
	if snap.Device.DeviceState != domain.DeviceOff || snap.Device.PowerPolicy != domain.PowerPolicyPanelActive {
		test.Fatalf("expected DeviceOff preserving panel_active after ShutdownVM, got %+v", snap.Device)
	}
}

func TestExclusiveDateQueue(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	must(t, err)
	defer db.Close()
	coord := New(Config{Store: db, AttemptsDir: t.TempDir(), Device: device.NewSimAdapter(device.SimConfig{}), Executor: maa.NewSimExecutor(maa.SimConfig{}), ExclusiveWindowChecker: func(context.Context, time.Time) (*domain.ExclusiveWindowInfo, error) {
		return &domain.ExclusiveWindowInfo{Active: true, Kind: "date_schedule", BlockID: "d_1"}, nil
	}})
	must(t, coord.Start(ctx))
	defer coord.Stop(context.Background())
	lease, err := coord.OpenGame(ctx, "play")
	must(t, err)
	for id, path := range map[string]string{"match": "seq:d_1/t", "other": "seq:dX1/t", "legacy": "daily/x"} {
		_, err := db.InsertRun(ctx, domain.Run{ID: id, Origin: domain.OriginSchedule, EntryPath: path, Status: domain.RunQueued, SnapshotJSON: `{"compiled":{"steps":[]}}`})
		must(t, err)
	}
	must(t, coord.TriggerDrain(ctx))
	for _, id := range []string{"other", "legacy"} {
		r, err := db.GetRun(ctx, id)
		must(t, err)
		if r.Status != domain.RunExpired {
			t.Fatal(r)
		}
	}
	must(t, coord.ReleaseLease(ctx, lease.LeaseID))
	(&fixture{Coordinator: coord, db: db}).waitRun(t, "match", domain.RunSucceeded)
}

func TestCancelWithExpiredLeaseStillStopsRun(t *testing.T) {
	f := setup(t, device.SimConfig{}, maa.SimConfig{StepDelay: time.Hour}, nil)
	f.queue(t, "active", domain.OriginManual, nil)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		return s.LiveProgress != nil && s.LiveProgress.Status == domain.StepRunning
	})
	must(t, f.CancelActiveRun(t.Context(), "expired"))
	f.waitRun(t, "active", domain.RunCancelled)
}

func TestShutdownRejectsScreenStopAndReleasesQueuedOpen(t *testing.T) {
	f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
	ctx := t.Context()
	must(t, f.OpenVM(ctx))
	ready := make(chan openResult, 1)
	must(t, f.call(ctx, func(state *actor) error {
		state.screenStopping = true
		state.leases["waiting"] = &lease{ready: ready}
		return nil
	}))
	if err := f.ShutdownVM(ctx); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("shutdown during screen stop: %v", err)
	}
	must(t, f.call(ctx, func(state *actor) error {
		state.screenStopping = false
		return nil
	}))
	must(t, f.ShutdownVM(ctx))
	select {
	case result := <-ready:
		if !errors.Is(result.err, store.ErrConflict) {
			t.Fatal(result)
		}
	default:
		t.Fatal("shutdown stranded the pending open")
	}
}

func TestOpenVMFailureRecordsIncident(t *testing.T) {
	f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
	f.device.bootErr = errors.New("redroid DNS: context deadline exceeded")
	if err := f.OpenVM(t.Context()); err == nil {
		t.Fatal("expected OpenVM to fail")
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.device.collections.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if f.device.collections.Load() == 0 {
		t.Fatal("expected boot failure to record a device incident")
	}
	if cat, _ := f.device.lastCategory.Load().(string); cat != "device_boot" {
		t.Fatalf("expected device_boot incident category, got %q", cat)
	}
	if snap := f.snapshot(t); snap.Device.DeviceState != domain.DeviceFault {
		t.Fatalf("expected DeviceFault, got %s", snap.Device.DeviceState)
	}
}

func TestExtensionBootPrelaunchAndIdleShutdown(t *testing.T) {
	f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
	reg, err := task.LoadRegistry()
	must(t, err)
	svc := task.NewService(f.db, reg, task.NewCompiler(reg))
	_, snapshot, _, err := svc.FreezeEphemeral("Depot", domain.VisualTaskPayload{
		SchemaVersion: 2, PostAction: domain.PostRelease,
		Steps: []domain.StepInstance{
			{ID: "ext-StartUp", DefinitionID: "StartUp", Enabled: true, Params: map[string]any{"client_type": "Official", "start_game_enabled": true}},
			{ID: "ext-Depot", DefinitionID: "Depot", Enabled: true},
		},
	})
	must(t, err)
	run := func(id string, boots int32) {
		t.Helper()
		f.queueSnapshot(t, id, domain.OriginOverviewEphemeral, nil, snapshot)
		result := f.waitRun(t, id, domain.RunSucceeded)
		if result.CompletedSteps != 2 || result.Steps[1].TaskType != "Depot" || result.LatestAttempt.AttemptNo != 1 {
			t.Fatal(result)
		}
		if got := f.device.boots.Load(); got != boots || f.device.prelaunchPackage.Load() != "com.hypergryph.arknights" {
			t.Fatalf("boots=%d package=%v", got, f.device.prelaunchPackage.Load())
		}
	}
	run("cold", 1)
	run("warm", 1)
	// Simulate loss of the container while the coordinator still reports ready.
	must(t, f.device.SimAdapter.Shutdown(t.Context()))
	run("stale", 2)
	if snap := f.snapshot(t); snap.ActiveLeaseCount != 0 || snap.GraceRemainingSec != 600 || snap.Device.KeepAlive {
		t.Fatal(snap)
	}
	f.clock.advance(600 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool { return s.Device.DeviceState == domain.DeviceOff })
	if f.device.stops.Load() != 1 {
		t.Fatal("expected a single idle shutdown")
	}
}

func TestOpenReprobesStaleReady(t *testing.T) {
	ctx := t.Context()
	f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
	must(t, f.OpenVM(ctx))
	must(t, f.device.SimAdapter.Shutdown(ctx))
	must(t, f.OpenVM(ctx))
	if got := f.device.boots.Load(); got != 2 {
		t.Errorf("OpenVM boot count %d", got)
	}
	must(t, f.device.SimAdapter.Shutdown(ctx))
	_, err := f.OpenScreen(ctx, "watch")
	must(t, err)
	if got := f.device.boots.Load(); got != 3 {
		t.Fatalf("OpenScreen boot count %d", got)
	}
}

func TestRunningRejectsDisruptiveControls(t *testing.T) {
	f := setup(t, device.SimConfig{}, maa.SimConfig{StepDelay: time.Hour}, nil)
	f.queue(t, "active", domain.OriginManual, nil)
	f.until(t, func(s domain.OverviewSnapshot) bool { return s.Device.Operation == domain.OpRunning })
	if err := f.SendKeyEvent(t.Context(), "home"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("home: %v", err)
	}
	if err := f.LaunchGameOnDevice(t.Context()); !errors.Is(err, store.ErrConflict) {
		t.Errorf("launch: %v", err)
	}
	if _, err := f.AdjustVolume(t.Context(), "up", nil); err != nil {
		t.Fatal(err)
	}
}

type monitoredTarget struct {
	*target
	upload         chan struct{}
	probes         atomic.Int32
	disconnected   atomic.Bool
	failFirstProbe bool
}

func (dev *monitoredTarget) Capabilities(ctx context.Context) domain.Capabilities {
	caps := dev.target.Capabilities(ctx)
	caps.TargetKind = "redroid"
	return caps
}

func (dev *monitoredTarget) Probe(ctx context.Context) (domain.DeviceProbe, error) {
	if dev.probes.Add(1) == 1 && dev.failFirstProbe {
		return domain.DeviceProbe{ContainerRunning: true}, errors.New("Docker unavailable")
	}
	probe, err := dev.target.Probe(ctx)
	if dev.disconnected.Load() {
		probe.ADBConnected = false
	}
	return probe, err
}

func (dev *monitoredTarget) PushFile(ctx context.Context, local, remote string) error {
	close(dev.upload)
	<-ctx.Done()
	return ctx.Err()
}

func setupMonitored(t *testing.T) (*fixture, *monitoredTarget) {
	t.Helper()
	db, err := store.Open(":memory:")
	must(t, err)
	t.Cleanup(func() { must(t, db.Close()) })
	clock := &testClock{now: time.Unix(1_800_000_000, 0)}
	dev := &monitoredTarget{target: &target{SimAdapter: device.NewSimAdapter(device.SimConfig{})}, upload: make(chan struct{})}
	coord := New(Config{Device: dev, Store: db, Clock: clock, AttemptsDir: t.TempDir(), Executor: maa.NewSimExecutor(maa.SimConfig{})})
	must(t, coord.Start(t.Context()))
	t.Cleanup(func() { must(t, coord.Stop(context.Background())) })
	must(t, coord.OpenVM(t.Context()))
	return &fixture{Coordinator: coord, db: db, device: dev.target, clock: clock}, dev
}

func TestInitialProbeFailureRecovers(t *testing.T) {
	db, err := store.Open(":memory:")
	must(t, err)
	defer db.Close()
	clock := &testClock{now: time.Unix(1_800_000_000, 0)}
	dev := &monitoredTarget{target: &target{SimAdapter: device.NewSimAdapter(device.SimConfig{})}, failFirstProbe: true}
	coord := New(Config{Device: dev, Store: db, Clock: clock, Executor: maa.NewSimExecutor(maa.SimConfig{})})
	must(t, coord.Start(t.Context()))
	defer func() { must(t, coord.Stop(context.Background())) }()
	f := &fixture{Coordinator: coord}
	if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceOff || s.Device.Operation != domain.OpNone || dev.boots.Load() != 0 {
		t.Fatal(s.Device)
	}
	must(t, dev.SimAdapter.BootAndWait(t.Context()))
	clock.advance(10 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		return s.Device.DeviceState == domain.DeviceReady && s.Device.GraceUntil != nil
	})
}

func TestHealthProbeDetectsExternalStop(t *testing.T) {
	f, dev := setupMonitored(t)
	must(t, dev.SimAdapter.Shutdown(t.Context()))
	f.clock.advance(10 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		return s.Device.DeviceState == domain.DeviceOff && s.Device.GraceUntil == nil
	})
	must(t, f.OpenVM(t.Context()))
	if f.snapshot(t).Device.DeviceState != domain.DeviceReady {
		t.Fatal("did not recover")
	}
}

func TestUploadFencesShutdown(t *testing.T) {
	f, dev := setupMonitored(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.PushDeviceFile(ctx, "upload", "/sdcard/upload") }()
	select {
	case <-dev.upload:
	case <-time.After(time.Second):
		t.Fatal("upload did not start")
	}
	probes := dev.probes.Load()
	f.clock.advance(10 * time.Minute)
	if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceReady || dev.probes.Load() != probes {
		t.Fatalf("probe or idle shutdown during upload: %+v", s.Device)
	}
	if err := f.ShutdownVM(t.Context()); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("shutdown during upload: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.clock.advance(10 * time.Minute)
	f.until(t, func(s domain.OverviewSnapshot) bool { return s.Device.DeviceState == domain.DeviceOff })
}

func TestHealthProbeDetectsADBDisconnect(t *testing.T) {
	f, dev := setupMonitored(t)
	dev.disconnected.Store(true)
	f.clock.advance(10 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		return s.Device.DeviceState == domain.DeviceFault && s.Device.GraceUntil == nil
	})
	dev.disconnected.Store(false)
	must(t, f.OpenVM(t.Context()))
	if f.snapshot(t).Device.DeviceState != domain.DeviceReady || dev.boots.Load() != 2 {
		t.Fatal("did not recover disconnected device")
	}
}

func TestEarlyExitClearsStateAndAllowsRetry(t *testing.T) {
	for _, action := range []string{"screen", "vm", "apk"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			code := 129
			cfg := device.SimConfig{BootExitCode: &code, BootDelay: time.Hour}
			if action == "apk" {
				cfg.InitialProbe = domain.DeviceProbe{ContainerRunning: true, ADBConnected: true, BootCompleted: true}
			}
			f := setup(t, cfg, maa.SimConfig{}, nil)
			var err error
			switch action {
			case "vm":
				err = f.OpenVM(ctx)
			case "screen":
				_, err = f.OpenScreen(ctx, "tab")
			case "apk":
				m := update.New(update.Config{Store: f.db, DataDir: t.TempDir(), Source: &update.SimUpdateSource{}, Coordinator: f, Device: f.device})
				err = m.Apply(ctx, "apk", true)
			}
			if !errors.Is(err, domain.ErrBootExited) || !strings.Contains(err.Error(), "退出码 129") {
				t.Fatal(err)
			}
			if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceOff || s.Device.Operation != domain.OpNone || s.Device.GraceUntil != nil || s.ActiveLeaseCount != 0 {
				t.Fatalf("stuck after exit: %+v", s)
			}
			f.device.SimAdapter = device.NewSimAdapter(device.SimConfig{BootDelay: 20 * time.Millisecond})
			_, err = f.OpenScreen(ctx, "retry")
			must(t, err)
			if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceReady || s.ActiveLeaseCount != 1 {
				t.Fatal(s)
			}
		})
	}
}

func (f *fixture) restartCoordinator(t *testing.T) {
	t.Helper()
	must(t, f.Stop(t.Context()))
	restarted := New(f.cfg)
	must(t, restarted.Start(t.Context()))
	t.Cleanup(func() { must(t, restarted.Stop(context.Background())) })
	f.Coordinator = restarted
}

func TestRunKeepAliveIsTransient(t *testing.T) {
	for _, action := range []string{"shutdown", "restart", "release", "same policy", "external stop", "fault"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			f, dev := setupMonitored(t)
			f.queueSnapshot(t, "hold", domain.OriginManual, nil, `{"compiled":{"postAction":"keep_alive","steps":[]}}`)
			f.waitRun(t, "hold", domain.RunSucceeded)
			stored, err := f.db.GetDeviceState(ctx)
			must(t, err)
			if stored.PowerPolicy != domain.PowerPolicyScreenIdle10m || stored.KeepAlive || stored.GraceUntil != nil {
				t.Fatalf("unexpected stored state after keep_alive: %+v", stored)
			}
			if action == "release" {
				f.clock.advance(11 * time.Minute)
			}
			if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceReady || s.Device.GraceUntil != nil || dev.stops.Load() != 0 {
				t.Fatalf("expected transient hold: %+v", s.Device)
			}
			switch action {
			case "restart":
				f.restartCoordinator(t)
			case "shutdown":
				must(t, f.ShutdownVM(ctx))
				must(t, f.OpenVM(ctx))
			case "release":
				f.queueSnapshot(t, "next", domain.OriginSchedule, nil, `{"compiled":{"postAction":"release","steps":[]}}`)
				f.waitRun(t, "next", domain.RunSucceeded)
			case "same policy":
				must(t, f.SetPowerPolicy(ctx, domain.PowerPolicyScreenIdle10m))
			case "external stop", "fault":
				want := domain.DeviceOff
				if action == "fault" {
					dev.disconnected.Store(true)
					want = domain.DeviceFault
				} else {
					must(t, dev.SimAdapter.Shutdown(ctx))
				}
				f.clock.advance(10 * time.Second)
				f.until(t, func(s domain.OverviewSnapshot) bool { return s.Device.DeviceState == want })
				dev.disconnected.Store(false)
				must(t, f.OpenVM(ctx))
			}
			if s := f.snapshot(t); s.GraceRemainingSec != 600 || s.Device.KeepAlive || s.Device.PowerPolicy != domain.PowerPolicyScreenIdle10m {
				t.Fatalf("expected idle countdown: %+v", s.Device)
			}
			f.clock.advance(10 * time.Minute)
			f.until(t, func(s domain.OverviewSnapshot) bool { return s.Device.DeviceState == domain.DeviceOff })
		})
	}
}

func TestExplicitAlwaysOnSurvivesShutdown(t *testing.T) {
	ctx := t.Context()
	f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
	must(t, f.OpenVM(ctx))
	must(t, f.SetPowerPolicy(ctx, domain.PowerPolicyAlwaysOn))
	must(t, f.ShutdownVM(ctx))
	stored, err := f.db.GetDeviceState(ctx)
	must(t, err)
	if stored.DeviceState != domain.DeviceOff || stored.PowerPolicy != domain.PowerPolicyAlwaysOn || !stored.KeepAlive {
		t.Fatalf("expected persistent always_on: %+v", stored)
	}
	f.restartCoordinator(t)
	must(t, f.OpenVM(ctx))
	if s := f.snapshot(t); s.Device.GraceUntil != nil || !s.Device.KeepAlive || s.Device.PowerPolicy != domain.PowerPolicyAlwaysOn {
		t.Fatalf("expected always_on after boot: %+v", s.Device)
	}
}

func TestInitialBootFailureRecoversAfterMultipleProbes(t *testing.T) {
	db, err := store.Open(":memory:")
	must(t, err)
	defer db.Close()
	clock := &testClock{now: time.Unix(1_800_000_000, 0)}
	dev := &monitoredTarget{target: &target{
		SimAdapter: device.NewSimAdapter(device.SimConfig{InitialProbe: domain.DeviceProbe{ContainerRunning: true}}),
		bootErr:    errors.New("boot timed out"),
	}}
	coord := New(Config{Device: dev, Store: db, Clock: clock, AttemptsDir: t.TempDir(), Executor: maa.NewSimExecutor(maa.SimConfig{})})
	must(t, coord.Start(t.Context()))
	defer func() { must(t, coord.Stop(context.Background())) }()
	f := &fixture{Coordinator: coord}
	if s := f.snapshot(t); s.Device.DeviceState != domain.DeviceFault || s.Device.GraceUntil != nil || dev.boots.Load() != 1 {
		t.Fatal(s.Device)
	}
	clock.advance(10 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		var rescheduled bool
		must(t, coord.call(t.Context(), func(state *actor) error {
			rescheduled = !state.probing && state.healthTimer != nil
			return nil
		}))
		return dev.probes.Load() >= 2 && rescheduled && s.Device.DeviceState == domain.DeviceFault
	})
	must(t, dev.SimAdapter.BootAndWait(t.Context()))
	clock.advance(10 * time.Second)
	f.until(t, func(s domain.OverviewSnapshot) bool {
		return s.Device.DeviceState == domain.DeviceReady && s.Device.GraceUntil != nil
	})
}

func TestRunWriteFailureReleasesOperation(t *testing.T) {
	for _, tc := range []struct {
		name, trigger string
		want          domain.RunStatus
	}{
		{"start", "device_state WHEN NEW.operation='prelaunch'", domain.RunFailed},
		{"executeAttempt", "attempt WHEN NEW.status='running'", domain.RunFailed},
		{"executeState", "device_state WHEN NEW.operation IN ('running','recovering')", domain.RunFailed},
		{"terminal", "attempt WHEN NEW.status='succeeded'", domain.RunFailed},
		{"completeState", "device_state WHEN NEW.operation='none'", domain.RunSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, device.SimConfig{}, maa.SimConfig{}, nil)
			ctx := t.Context()
			// Wait until the initial drain is complete before inserting the run.
			f.snapshot(t)
			_, err := f.db.DB().Exec("CREATE TRIGGER fault BEFORE UPDATE ON " + tc.trigger + " BEGIN SELECT RAISE(ABORT,'write failure'); END")
			must(t, err)
			_, err = f.db.InsertRun(ctx, domain.Run{ID: "first", Status: domain.RunQueued, Origin: domain.OriginManual, SnapshotJSON: `{"compiled":{"toml":"[[tasks]]"}}`})
			must(t, err)
			if err := f.TriggerDrain(ctx); (err != nil) != (tc.name == "start") {
				t.Fatalf("drain error: %v", err)
			}
			f.waitRun(t, "first", tc.want)
			s := f.snapshot(t)
			if s.LiveProgress != nil || s.Device.Operation != domain.OpNone || s.Device.OperationID != "" || s.Device.ActiveAttemptID != "" || s.Device.DeviceState == domain.DeviceBooting {
				t.Fatal(s.Device, s.LiveProgress)
			}
			_, err = f.db.DB().Exec("DROP TRIGGER fault")
			must(t, err)
			f.queue(t, "second", domain.OriginManual, nil)
			f.waitRun(t, "second", domain.RunSucceeded)
		})
	}
}
