package coordinator

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

type Timer interface{ Stop() bool }
type Clock interface {
	Now() time.Time
	AfterFunc(time.Duration, func()) Timer
}

type realClock struct{}

func (realClock) Now() time.Time                                 { return time.Now() }
func (realClock) AfterFunc(delay time.Duration, fn func()) Timer { return time.AfterFunc(delay, fn) }

type Config struct {
	ExclusiveWindowChecker  func(context.Context, time.Time) (*domain.ExclusiveWindowInfo, error)
	Store                   *store.Store
	Device                  domain.DeviceAdapter
	Executor                domain.MAAExecutor
	Compiler                domain.TaskCompiler
	Publisher               domain.EventPublisher
	Collector               domain.IncidentCollector
	AttemptsDir, ADBAddress string
	GraceDuration, LeaseTTL time.Duration
	HealthInterval          time.Duration
	Clock                   Clock
}

type Coordinator struct {
	cfg                Config
	started            atomic.Bool
	initialPanelActive atomic.Bool
	commands           chan func(*actor)
	ready, stop, done  chan struct{}
	stopOnce           sync.Once
}

type actor struct {
	Config
	owner                               *Coordinator
	ctx                                 context.Context
	workers                             sync.WaitGroup
	state                               domain.DeviceStateRecord
	caps                                domain.Capabilities
	leases                              map[string]*lease
	opening, screen                     bool
	screenStopping                      bool
	panelActive                         bool
	runKeepAlive                        bool // Runtime only, independent of the persisted power policy.
	graceTimer, queueTimer, healthTimer Timer
	probing, retryInitialProbe          bool
	deviceOps, disruptiveOps            int
	active                              *execution
	nextCleanup                         time.Time
}

var _ domain.CoordinatorService = (*Coordinator)(nil)
var errStopped = errors.New("coordinator not running")

func New(cfg Config) *Coordinator {
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	if cfg.HealthInterval <= 0 {
		cfg.HealthInterval = 10 * time.Second
	}
	cfg.LeaseTTL = cmp.Or(cfg.LeaseTTL, 35*time.Second)
	cfg.GraceDuration = cmp.Or(cfg.GraceDuration, 10*time.Minute)
	cfg.AttemptsDir = cmp.Or(cfg.AttemptsDir, filepath.Join(os.TempDir(), "maa-ezgui", "attempts"))
	return &Coordinator{cfg: cfg, commands: make(chan func(*actor)), ready: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
}

func (coord *Coordinator) Start(ctx context.Context) error {
	if !coord.started.CompareAndSwap(false, true) {
		return store.ErrConflict
	}
	lifetime, cancel := context.WithCancel(ctx)
	state := &actor{Config: coord.cfg, owner: coord, ctx: lifetime, leases: make(map[string]*lease), panelActive: coord.initialPanelActive.Load()}
	if err := state.reconcile(); err != nil {
		cancel()
		close(coord.done)
		return err
	}
	go func() {
		defer close(coord.done)
		defer func() {
			cancel()
			stopTimer(state.graceTimer)
			stopTimer(state.queueTimer)
			stopTimer(state.healthTimer)
			for _, item := range state.leases {
				stopTimer(item.timer)
			}
			state.workers.Wait()
			if state.active != nil {
				cleanup, finish := context.WithTimeout(context.Background(), 15*time.Second)
				defer finish()
				final := &actor{Config: state.Config, ctx: cleanup, state: state.state}
				final.state.GraceUntil = nil
				report(final.interruptOrphan())
				final.clearOperation()
				report(final.changed())
			}
		}()
		close(coord.ready)
		state.scheduleCleanup()
		report(state.drain())
		for {
			select {
			case <-coord.stop:
				return
			case <-lifetime.Done():
				return
			case command := <-coord.commands:
				command(state)
			}
		}
	}()
	return nil
}

func (coord *Coordinator) Stop(ctx context.Context) error {
	if !coord.started.Load() {
		return nil
	}
	coord.stopOnce.Do(func() { close(coord.stop) })
	select {
	case <-coord.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (coord *Coordinator) call(ctx context.Context, fn func(*actor) error) error {
	if !coord.started.Load() {
		return errStopped
	}
	select {
	case <-coord.ready:
	case <-coord.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	reply := make(chan error, 1)
	select {
	case <-coord.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	case coord.commands <- func(state *actor) { reply <- fn(state) }:
		return <-reply
	}
}

func report(err error) {
	if err != nil {
		slog.Error("coordinator", "error", err)
	}
}

func (state *actor) post(fn func(*actor) error) {
	select {
	case <-state.ctx.Done():
	case state.owner.commands <- func(current *actor) { report(fn(current)) }:
	}
}

func (state *actor) after(deadline int64, fn func(*actor) error) Timer {
	delay := time.UnixMilli(deadline).Sub(state.Clock.Now())
	return state.Clock.AfterFunc(delay, func() { state.post(fn) })
}

func stopTimer(timer Timer) {
	if timer != nil {
		timer.Stop()
	}
}

func (state *actor) now() int64 { return state.Clock.Now().UnixMilli() }

func (state *actor) publish(kind string, payload any) {
	if state.Publisher != nil {
		state.Publisher.Publish(kind, payload)
	}
}

func normalizePowerPolicy(policy domain.PowerPolicy, keepAlive bool) domain.PowerPolicy {
	switch policy {
	case domain.PowerPolicyScreenIdle10m, domain.PowerPolicyPanelActive, domain.PowerPolicyAlwaysOn:
		return policy
	default:
		if keepAlive {
			return domain.PowerPolicyAlwaysOn
		}
		return domain.PowerPolicyScreenIdle10m
	}
}

func (state *actor) shouldHoldPower() bool {
	policy := normalizePowerPolicy(state.state.PowerPolicy, state.state.KeepAlive)
	if state.runKeepAlive || policy == domain.PowerPolicyAlwaysOn {
		return true
	}
	if policy == domain.PowerPolicyPanelActive && state.panelActive {
		return true
	}
	if len(state.leases) > 0 {
		return true
	}
	if state.opening || state.deviceOps > 0 || state.active != nil || state.state.Operation != domain.OpNone {
		return true
	}
	return false
}

func (state *actor) changed() error {
	if state.state.DeviceState == domain.DeviceOff || state.state.DeviceState == domain.DeviceFault {
		state.runKeepAlive = false
	} else {
		state.retryInitialProbe = false
	}
	state.state.PowerPolicy = normalizePowerPolicy(state.state.PowerPolicy, state.state.KeepAlive)
	state.state.KeepAlive = state.state.PowerPolicy == domain.PowerPolicyAlwaysOn
	state.state.StateVersion++
	state.state.UpdatedAt = state.now()
	stopTimer(state.graceTimer)
	state.graceTimer = nil
	if err := state.Store.SaveDeviceState(state.ctx, state.state); err != nil {
		return err
	}
	state.publish("device.state_changed", state.state)
	state.scheduleHealthCheck()
	state.armGraceTimer()
	return nil
}

func (state *actor) armGraceTimer() {
	if state.state.GraceUntil != nil && !state.shouldHoldPower() && state.state.DeviceState == domain.DeviceReady && state.caps.CanPowerControl {
		version, deadline := state.state.StateVersion, *state.state.GraceUntil
		state.graceTimer = state.after(deadline, func(current *actor) error { return current.shutdownCheck(version, deadline) })
	}
}

func probeReady(probe domain.DeviceProbe) bool {
	return probe.ContainerRunning && probe.ADBConnected && probe.BootCompleted
}

func (state *actor) needsHealthCheck() bool {
	return state.state.DeviceState == domain.DeviceReady || state.retryInitialProbe
}

func (state *actor) canProbe() bool {
	return state.needsHealthCheck() && state.state.Operation == domain.OpNone &&
		!state.opening && !state.screenStopping && state.deviceOps == 0
}

func (state *actor) scheduleHealthCheck() {
	if (state.caps.TargetKind == "sim" && !state.retryInitialProbe) || state.healthTimer != nil || state.probing ||
		!state.needsHealthCheck() || state.state.Operation != domain.OpNone {
		return
	}
	state.healthTimer = state.Clock.AfterFunc(state.HealthInterval, func() { state.post((*actor).checkHealth) })
}

func (state *actor) checkHealth() error {
	state.healthTimer = nil
	if !state.canProbe() {
		state.scheduleHealthCheck()
		return nil
	}
	state.probing = true
	version := state.state.StateVersion
	state.workers.Go(func() {
		ctx, cancel := context.WithTimeout(state.ctx, 5*time.Second)
		defer cancel()
		probe, err := state.Device.Probe(ctx)
		state.post(func(current *actor) error {
			current.probing = false
			defer current.scheduleHealthCheck()
			// Discard results from before a newer operation or state change.
			if version != current.state.StateVersion || !current.canProbe() {
				return nil
			}
			if err != nil {
				return err
			}
			if probeReady(probe) {
				if current.state.DeviceState != domain.DeviceReady {
					current.state.DeviceState = domain.DeviceReady
					current.screen = probe.ScreenRunning
					current.syncGrace()
					return current.changed()
				}
				if !probe.ScreenRunning {
					current.screen = false
				}
				return nil
			}
			current.screen = false
			if !probe.ContainerRunning {
				current.retryInitialProbe = false
			} else if current.state.DeviceState == domain.DeviceFault {
				return nil
			}
			current.state.DeviceState = domain.DeviceOff
			if probe.ContainerRunning {
				// Allow explicit shutdown of a running but disconnected VM.
				current.state.DeviceState = domain.DeviceFault
			}
			current.state.GraceUntil = nil
			return current.changed()
		})
	})
	return nil
}

func (state *actor) clearOperation() {
	state.state.Operation, state.state.OperationID, state.state.ActiveAttemptID = domain.OpNone, "", ""
}

func (state *actor) reconcile() error {
	if state.Store == nil || state.Device == nil || state.Executor == nil {
		return errors.New("coordinator requires store, device and executor")
	}
	record, err := state.Store.GetDeviceState(state.ctx)
	if err != nil {
		return err
	}
	state.state = record
	state.caps = state.Device.Capabilities(state.ctx)
	probe, err := state.Device.Probe(state.ctx)
	if err != nil {
		if state.ctx.Err() != nil {
			return state.ctx.Err()
		}
		slog.Warn("initial device probe failed, retrying in background", "error", err)
		state.retryInitialProbe = true
		probe = domain.DeviceProbe{}
	}
	if err := state.interruptOrphan(); err != nil {
		return err
	}
	state.clearOperation()
	state.screen = probe.ScreenRunning
	state.state.ReconnectUntil = nil
	state.state.DeviceState = domain.DeviceOff
	if probe.ContainerRunning {
		if !probe.ADBConnected || !probe.BootCompleted {
			if err := state.Device.BootAndWait(state.ctx); err != nil {
				if state.ctx.Err() != nil {
					return state.ctx.Err()
				}
				slog.Warn("initial device boot failed, retrying probe in background", "error", err)
				state.state.DeviceState = domain.DeviceFault
				state.state.GraceUntil = nil
				state.retryInitialProbe = true
				return state.changed()
			}
		}
		state.state.DeviceState = domain.DeviceReady
		state.syncGrace()
	} else {
		state.state.GraceUntil = nil
	}
	return state.changed()
}

func (coord *Coordinator) Snapshot(ctx context.Context) (domain.OverviewSnapshot, error) {
	var result domain.OverviewSnapshot
	err := coord.call(ctx, func(state *actor) error {
		result.Device = state.state
		result.Device.PowerPolicy = normalizePowerPolicy(result.Device.PowerPolicy, result.Device.KeepAlive)
		result.Device.KeepAlive = result.Device.PowerPolicy == domain.PowerPolicyAlwaysOn
		result.Capabilities = state.caps
		result.ServerTime = state.now()
		result.ActiveLeaseCount = len(state.leases)
		if until := result.Device.GraceUntil; until != nil && !state.shouldHoldPower() && result.Device.DeviceState == domain.DeviceReady {
			deadline := *until
			result.Device.GraceUntil = &deadline
			result.GraceRemainingSec = int(max(0, (deadline-result.ServerTime+999)/1000))
		} else {
			result.Device.GraceUntil = nil
			result.GraceRemainingSec = 0
		}
		var err error
		if state.active != nil {
			progress := state.active.progress
			progress.ElapsedSec = max(0, (result.ServerTime-progress.StartedAt)/1000)
			progress.Steps, err = state.Store.ListStepResults(ctx, progress.AttemptID)
			if err != nil {
				return err
			}
			result.LiveProgress = &progress
		}
		result.QueuedCount, err = state.Store.CountQueuedRuns(ctx)
		if err != nil {
			return err
		}
		result.RecentRuns, err = state.Store.ListRecentRuns(ctx, 10)
		return err
	})
	return result, err
}

func (coord *Coordinator) TriggerDrain(ctx context.Context) error {
	return coord.call(ctx, (*actor).drain)
}

func (coord *Coordinator) AcquireUpdateSlot(ctx context.Context, reason string) (func(), error) {
	id := uuid.NewString()
	err := coord.call(ctx, func(state *actor) error {
		if state.deviceOps > 0 || state.opening || state.state.Operation != domain.OpNone || len(state.leases) > 0 || state.state.DeviceState == domain.DeviceStopping {
			return store.ErrConflict
		}
		state.state.Operation, state.state.OperationID = domain.OpUpdating, id
		if err := state.changed(); err != nil {
			state.clearOperation()
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		var power domain.DevicePowerState
		if reason == "apk" {
			probeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			probe, err := coord.cfg.Device.Probe(probeCtx)
			cancel()
			switch {
			case err != nil:
				power = domain.DeviceFault
			case !probe.ContainerRunning:
				power = domain.DeviceOff
			case probeReady(probe):
				power = domain.DeviceReady
			default:
				power = domain.DeviceFault
			}
		}
		report(coord.call(context.Background(), func(state *actor) error {
			if state.state.OperationID != id {
				return nil
			}
			state.clearOperation()
			if reason == "apk" {
				state.state.DeviceState = power
				if power != domain.DeviceReady {
					state.screen = false
				}
				state.syncGrace()
			}
			if err := state.changed(); err != nil {
				return err
			}
			return state.drain()
		}))
	}), nil
}
