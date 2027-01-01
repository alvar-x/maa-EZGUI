package coordinator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

const HeartbeatInterval = 10 * time.Second

type lease struct {
	info    domain.LeaseInfo
	request context.Context
	timer   Timer
	game    bool
	ready   chan openResult
}

type openResult struct {
	info domain.LeaseInfo
	err  error
}

func (coord *Coordinator) OpenGame(ctx context.Context, clientID string) (domain.LeaseInfo, error) {
	return coord.open(ctx, clientID, true)
}

func (coord *Coordinator) OpenScreen(ctx context.Context, clientID string) (domain.LeaseInfo, error) {
	return coord.open(ctx, clientID, false)
}

func failedBootState(err error) domain.DevicePowerState {
	if errors.Is(err, domain.ErrBootExited) {
		return domain.DeviceOff
	}
	return domain.DeviceFault
}

func (state *actor) markBooting() error {
	state.screen = false
	state.state.DeviceState = domain.DeviceBooting
	state.state.GraceUntil = nil
	return state.changed()
}

// Run probes and boot outside the actor. The opening flag fences shutdown and
// queued work while a cached ready state is being checked.
func (state *actor) ensureBooted(ctx context.Context, ready bool) (screenRunning bool, err error) {
	if ready {
		probe, err := state.Device.Probe(ctx)
		if err != nil {
			return false, err
		}
		if probeReady(probe) {
			return probe.ScreenRunning, nil
		}
		if err := state.owner.call(ctx, (*actor).markBooting); err != nil {
			return false, err
		}
	}
	return false, state.Device.BootAndWait(ctx)
}

// OpenVM boots the Android container (Redroid) and waits until ADB is ready,
// following the configured PowerPolicy without launching the game or requiring a screen lease.
func (coord *Coordinator) OpenVM(ctx context.Context) error {
	reply := make(chan error, 1)
	err := coord.call(ctx, func(state *actor) error {
		if state.state.Operation == domain.OpUpdating || state.state.DeviceState == domain.DeviceStopping || state.opening || state.state.DeviceState == domain.DeviceBooting || state.state.Operation == domain.OpPrelaunch || state.state.Operation == domain.OpRecovering {
			return store.ErrConflict
		}
		ready := state.state.DeviceState == domain.DeviceReady
		if !ready {
			if err := state.markBooting(); err != nil {
				return err
			}
		}
		state.opening = true
		state.workers.Go(func() {
			bootCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(state.ctx, cancel)
			defer stop()
			_, bootErr := state.ensureBooted(bootCtx, ready)
			state.post(func(current *actor) error {
				current.opening = false
				if bootErr == nil {
					bootErr = ctx.Err()
				}
				if bootErr != nil {
					current.state.DeviceState = failedBootState(bootErr)
					current.state.GraceUntil = nil
					current.recordDeviceIncident("device_boot", fmt.Sprintf("虚拟机启动失败: %v", bootErr), bootErr)
				} else {
					current.state.DeviceState = domain.DeviceReady
					current.syncGrace()
				}
				saveErr := current.changed()
				if bootErr != nil {
					reply <- bootErr
				} else {
					reply <- saveErr
				}
				current.openNext()
				if saveErr != nil {
					return saveErr
				}
				return current.drain()
			})
		})
		return nil
	})
	if err != nil {
		return err
	}
	select {
	case bootErr := <-reply:
		return bootErr
	case <-coord.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ShutdownVM cleanly shuts down Redroid on explicit user request, refusing if an MAA task or update is active.
func (coord *Coordinator) ShutdownVM(ctx context.Context) error {
	reply := make(chan error, 1)
	started := false
	err := coord.call(ctx, func(state *actor) error {
		if state.deviceOps > 0 || state.active != nil || state.state.Operation != domain.OpNone || state.opening || state.screenStopping || state.state.DeviceState == domain.DeviceBooting || state.state.DeviceState == domain.DeviceStopping {
			return store.ErrConflict
		}
		state.runKeepAlive = false
		// Release all screen leases cleanly before power-off
		for id, item := range state.leases {
			if item.ready != nil {
				select {
				case item.ready <- openResult{err: store.ErrConflict}:
				default:
				}
			}
			stopTimer(item.timer)
			delete(state.leases, id)
		}
		if state.state.DeviceState == domain.DeviceOff {
			state.state.GraceUntil = nil
			return state.changed()
		}
		state.state.GraceUntil = nil
		state.state.DeviceState = domain.DeviceStopping
		if err := state.changed(); err != nil {
			return err
		}
		state.leaseChanged()
		started = true
		state.workers.Go(func() {
			sdCtx, cancel := context.WithTimeout(state.ctx, 90*time.Second)
			defer cancel()
			sdErr := state.Device.Shutdown(sdCtx)
			state.post(func(current *actor) error {
				current.screen = false
				if sdErr != nil {
					current.state.DeviceState = domain.DeviceFault
					current.recordDeviceIncident("device_shutdown", fmt.Sprintf("虚拟机关闭失败: %v", sdErr), sdErr)
				} else {
					current.state.DeviceState = domain.DeviceOff
				}
				saveErr := current.changed()
				if sdErr != nil {
					reply <- sdErr
				} else {
					reply <- saveErr
				}
				return saveErr
			})
		})
		return nil
	})
	if err != nil || !started {
		return err
	}
	select {
	case sdErr := <-reply:
		return sdErr
	case <-coord.done:
		return errStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A device operation holds power until the adapter returns, even on request
// cancellation. Only controls that can interrupt gameplay also fence MAA.
func (coord *Coordinator) beginDeviceOp(ctx context.Context, disruptive bool) (func(), error) {
	err := coord.call(ctx, func(state *actor) error {
		if state.state.DeviceState != domain.DeviceReady || state.state.Operation == domain.OpUpdating ||
			(disruptive && state.state.Operation != domain.OpNone) {
			return store.ErrConflict
		}
		state.deviceOps++
		if disruptive {
			state.disruptiveOps++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() {
		report(coord.call(context.Background(), func(state *actor) error {
			return state.finishDeviceOp(disruptive)
		}))
	}, nil
}

func (state *actor) finishDeviceOp(disruptive bool) error {
	state.deviceOps--
	if disruptive {
		state.disruptiveOps--
		if state.disruptiveOps == 0 {
			report(state.drain())
		}
	}
	if state.shouldHoldPower() || state.state.DeviceState != domain.DeviceReady {
		return nil
	}
	// Keep the original deadline across short operations (e.g. volume
	// polling), and resume a timer that fired during a long transfer.
	deadline := state.state.GraceUntil
	if deadline == nil {
		state.syncGrace()
		return state.changed()
	}
	if *deadline <= state.now() {
		return state.shutdownCheck(state.state.StateVersion, *deadline)
	}
	if state.graceTimer == nil {
		state.armGraceTimer()
	}
	return nil
}

func (coord *Coordinator) GetVolume(ctx context.Context) (domain.VolumeState, error) {
	release, err := coord.beginDeviceOp(ctx, false)
	if err != nil {
		return domain.VolumeState{Level: 0, Max: 15, Muted: true}, nil
	}
	defer release()
	return coord.cfg.Device.GetVolume(ctx)
}

func (coord *Coordinator) AdjustVolume(ctx context.Context, action string, level *int) (domain.VolumeState, error) {
	release, err := coord.beginDeviceOp(ctx, false)
	if err != nil {
		return domain.VolumeState{}, err
	}
	defer release()
	return coord.cfg.Device.AdjustVolume(ctx, action, level)
}

func (coord *Coordinator) LaunchGameOnDevice(ctx context.Context) error {
	release, err := coord.beginDeviceOp(ctx, true)
	if err != nil {
		return err
	}
	defer release()
	return coord.cfg.Device.LaunchGame(ctx, "", "")
}

func (coord *Coordinator) SendKeyEvent(ctx context.Context, key string) error {
	release, err := coord.beginDeviceOp(ctx, true)
	if err != nil {
		return err
	}
	defer release()
	return coord.cfg.Device.SendKeyEvent(ctx, key)
}

func (coord *Coordinator) ListDeviceFiles(ctx context.Context, dir string) ([]domain.DeviceFileEntry, error) {
	release, err := coord.beginDeviceOp(ctx, false)
	if err != nil {
		return nil, err
	}
	defer release()
	return coord.cfg.Device.ListFiles(ctx, dir)
}

func (coord *Coordinator) PushDeviceFile(ctx context.Context, localPath, remotePath string) error {
	release, err := coord.beginDeviceOp(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	return coord.cfg.Device.PushFile(ctx, localPath, remotePath)
}

func (coord *Coordinator) PullDeviceFile(ctx context.Context, remotePath, localPath string) error {
	release, err := coord.beginDeviceOp(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	return coord.cfg.Device.PullFile(ctx, remotePath, localPath)
}

func (coord *Coordinator) open(ctx context.Context, clientID string, game bool) (domain.LeaseInfo, error) {
	reply := make(chan openResult, 1)
	err := coord.call(ctx, func(state *actor) error {
		if state.state.Operation == domain.OpUpdating || state.state.DeviceState == domain.DeviceStopping {
			return store.ErrConflict
		}
		id := uuid.NewString()
		item := &lease{
			info:    domain.LeaseInfo{LeaseID: id, ClientID: clientID, CreatedAt: state.now(), ScreenURL: "/screen-proxy/"},
			request: ctx, game: game, ready: reply,
		}
		state.leases[id] = item
		state.state.GraceUntil = nil
		if err := state.changed(); err != nil {
			delete(state.leases, id)
			return err
		}
		state.openNext()
		return nil
	})
	if err != nil {
		return domain.LeaseInfo{}, err
	}
	select {
	case result := <-reply:
		return result.info, result.err
	case <-coord.done:
		return domain.LeaseInfo{}, errStopped
	case <-ctx.Done():
		return domain.LeaseInfo{}, ctx.Err()
	}
}

func (state *actor) openNext() {
	if state.opening || state.screenStopping || state.state.Operation == domain.OpPrelaunch || state.state.Operation == domain.OpRecovering || state.state.DeviceState == domain.DeviceBooting {
		return
	}
	for _, item := range state.leases {
		if item.ready == nil {
			continue
		}
		state.opening = true
		ready := state.state.DeviceState == domain.DeviceReady
		if !ready {
			report(state.markBooting())
		}
		game, screen := item.game && state.active == nil, !state.screen
		state.workers.Go(func() {
			ctx, cancel := context.WithCancel(item.request)
			defer cancel()
			stop := context.AfterFunc(state.ctx, cancel)
			defer stop()
			screenRunning, err := state.ensureBooted(ctx, ready)
			booted := err == nil
			if err == nil && game {
				err = state.Device.LaunchGame(ctx, "", "")
			}
			if err == nil && (screen || !screenRunning) {
				err = state.Device.StartScreenServer(ctx)
			}
			state.post(func(current *actor) error {
				current.opening = false
				if err == nil {
					err = item.request.Err()
				}
				item.request = nil
				if booted {
					current.state.DeviceState = domain.DeviceReady
				} else {
					current.state.DeviceState = failedBootState(err)
				}
				if err != nil {
					if !booted {
						current.recordDeviceIncident("device_boot", fmt.Sprintf("虚拟机启动失败: %v", err), err)
					} else {
						current.recordDeviceIncident("device_screen", fmt.Sprintf("投屏或游戏启动失败: %v", err), err)
					}
					delete(current.leases, item.info.LeaseID)
					current.beginGrace()
				} else {
					current.screen = true
					item.info.GameStarted = game
					current.renew(item)
				}
				saveErr := current.changed()
				current.leaseChanged()
				if err != nil {
					item.ready <- openResult{err: err}
				} else {
					item.ready <- openResult{info: item.info, err: saveErr}
					item.ready = nil
				}
				current.openNext()
				if saveErr != nil {
					return saveErr
				}
				return current.drain()
			})
		})
		return
	}
}

func (state *actor) leaseChanged() {
	state.publish("lease.changed", map[string]any{"activeLeaseCount": len(state.leases), "graceUntil": state.state.GraceUntil})
}

func (state *actor) renew(item *lease) {
	stopTimer(item.timer)
	deadline := state.Clock.Now().Add(state.LeaseTTL).UnixMilli()
	item.info.ExpiresAt = deadline
	id := item.info.LeaseID
	item.timer = state.after(deadline, func(current *actor) error {
		if current.leases[id] != item || item.info.ExpiresAt != deadline {
			return nil
		}
		return current.release(id)
	})
}

func (state *actor) validLease(id string) *lease {
	item := state.leases[id]
	if item == nil || item.ready != nil {
		return nil
	}
	if item.info.ExpiresAt <= state.now() {
		report(state.release(id))
		return nil
	}
	return item
}

func (coord *Coordinator) HeartbeatLease(ctx context.Context, id string) (domain.LeaseInfo, error) {
	var info domain.LeaseInfo
	err := coord.call(ctx, func(state *actor) error {
		item := state.validLease(id)
		if item == nil {
			return store.ErrNotFound
		}
		state.renew(item)
		info = item.info
		return nil
	})
	return info, err
}

func (coord *Coordinator) ReleaseLease(ctx context.Context, id string) error {
	return coord.call(ctx, func(state *actor) error { return state.release(id) })
}

func (state *actor) release(id string) error {
	item := state.leases[id]
	if item == nil || item.ready != nil {
		return store.ErrNotFound
	}
	stopTimer(item.timer)
	delete(state.leases, id)
	state.syncGrace()
	if len(state.leases) == 0 && state.screen && !state.screenStopping && state.state.DeviceState == domain.DeviceReady {
		state.screen = false
		state.screenStopping = true
		state.workers.Go(func() {
			sdCtx, cancel := context.WithTimeout(state.ctx, 15*time.Second)
			defer cancel()
			report(state.Device.StopScreenServer(sdCtx))
			state.post(func(current *actor) error {
				current.screenStopping = false
				current.openNext()
				return nil
			})
		})
	}
	if err := state.changed(); err != nil {
		return err
	}
	state.leaseChanged()
	return state.drain()
}

func (state *actor) beginGrace() {
	state.syncGrace()
}

func (state *actor) syncGrace() {
	if state.state.DeviceState != domain.DeviceReady {
		state.state.GraceUntil = nil
		return
	}
	if state.shouldHoldPower() {
		state.state.GraceUntil = nil
		return
	}
	if state.state.GraceUntil == nil {
		deadline := state.Clock.Now().Add(state.GraceDuration).UnixMilli()
		state.state.GraceUntil = &deadline
	}
}

func (coord *Coordinator) SetKeepAlive(ctx context.Context, enabled bool) error {
	policy := domain.PowerPolicyScreenIdle10m
	if enabled {
		policy = domain.PowerPolicyAlwaysOn
	}
	return coord.SetPowerPolicy(ctx, policy)
}

func (coord *Coordinator) SetPowerPolicy(ctx context.Context, policy domain.PowerPolicy) error {
	switch policy {
	case domain.PowerPolicyScreenIdle10m, domain.PowerPolicyPanelActive, domain.PowerPolicyAlwaysOn:
	default:
		return store.ErrConflict
	}
	return coord.call(ctx, func(state *actor) error {
		cur := normalizePowerPolicy(state.state.PowerPolicy, state.state.KeepAlive)
		if cur == policy && !state.runKeepAlive {
			return nil
		}
		state.runKeepAlive = false
		state.state.PowerPolicy = policy
		state.state.KeepAlive = policy == domain.PowerPolicyAlwaysOn
		state.syncGrace()
		return state.changed()
	})
}

func (coord *Coordinator) SetPanelActive(active bool) {
	coord.initialPanelActive.Store(active)
	if !coord.started.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = coord.call(ctx, func(state *actor) error {
		if state.panelActive == active {
			return nil
		}
		state.panelActive = active
		if normalizePowerPolicy(state.state.PowerPolicy, state.state.KeepAlive) == domain.PowerPolicyPanelActive && state.state.DeviceState == domain.DeviceReady {
			state.syncGrace()
			return state.changed()
		}
		return nil
	})
}

func (coord *Coordinator) SetGraceDuration(d time.Duration) {
	if d < 30*time.Second {
		d = 30 * time.Second
	}
	if !coord.started.Load() {
		coord.cfg.GraceDuration = d
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = coord.call(ctx, func(state *actor) error {
			state.GraceDuration = d
			if state.state.GraceUntil != nil && !state.shouldHoldPower() && state.state.DeviceState == domain.DeviceReady {
				deadline := state.Clock.Now().Add(d).UnixMilli()
				state.state.GraceUntil = &deadline
				return state.changed()
			}
			return nil
		})
	}()
}

func (state *actor) shutdownCheck(version, deadline int64) error {
	record := state.state
	if version != record.StateVersion || record.GraceUntil == nil || deadline != *record.GraceUntil || state.now() < deadline || state.shouldHoldPower() || record.DeviceState != domain.DeviceReady || !state.caps.CanPowerControl {
		return nil
	}
	next, err := state.Store.NextEligibleRun(state.ctx, state.now(), true)
	if err != nil {
		return err
	}
	if next != nil {
		return state.drain()
	}
	state.state.DeviceState, state.state.GraceUntil = domain.DeviceStopping, nil
	if err := state.changed(); err != nil {
		return err
	}
	state.workers.Go(func() {
		ctx, cancel := context.WithTimeout(state.ctx, 90*time.Second)
		defer cancel()
		err := state.Device.Shutdown(ctx)
		state.post(func(current *actor) error {
			current.screen = false
			current.state.DeviceState = domain.DeviceOff
			if err != nil {
				current.state.DeviceState = domain.DeviceFault
				current.recordDeviceIncident("device_shutdown", fmt.Sprintf("空闲自动关机失败: %v", err), err)
				report(err)
			}
			if err := current.changed(); err != nil {
				return err
			}
			return current.drain()
		})
	})
	return nil
}

func (state *actor) recordDeviceIncident(category, summary string, cause error) {
	if state.Collector == nil || cause == nil || errors.Is(cause, context.Canceled) || state.ctx.Err() != nil {
		return
	}
	req := domain.IncidentCollectRequest{
		Category:   category,
		Severity:   "error",
		Summary:    summary,
		AttemptDir: filepath.Join(state.AttemptsDir, "_device"),
	}
	state.workers.Go(func() {
		ctx, cancel := context.WithTimeout(state.ctx, 10*time.Second)
		defer cancel()
		_, err := state.Collector.Collect(ctx, req)
		report(err)
	})
}
