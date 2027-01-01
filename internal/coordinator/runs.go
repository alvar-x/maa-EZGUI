package coordinator

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

type execution struct {
	run        domain.Run
	attempt    domain.Attempt
	request    domain.ExecutionRequest
	progress   domain.LiveStepProgress
	steps      map[int]domain.StepResult
	stepFailed bool
	ctx        context.Context
	cancel     context.CancelFunc
}

func (state *actor) drain() error {
	if state.ExclusiveWindowChecker != nil {
		window, err := state.ExclusiveWindowChecker(state.ctx, state.Clock.Now())
		if err != nil {
			return err
		}
		if window != nil && window.Active && window.Kind == "date_schedule" {
			prefix := "seq:" + window.BlockID + "/"
			if _, err := state.Store.DB().ExecContext(state.ctx, `UPDATE run SET status='expired',finished_at=?
            WHERE origin='schedule' AND status='queued' AND instr(coalesce(entry_path,''),?)!=1`, state.now(), prefix); err != nil {
				return err
			}
		}
	}
	if state.state.Operation != domain.OpNone || state.disruptiveOps > 0 || state.opening || state.state.DeviceState == domain.DeviceStopping {
		return nil
	}
	stopTimer(state.queueTimer)
	now := state.now()
	if _, err := state.Store.ExpireOverdueRuns(state.ctx, now); err != nil {
		return err
	}
	for {
		run, err := state.Store.NextEligibleRun(state.ctx, now, len(state.leases) == 0)
		if err != nil {
			return err
		}
		if run == nil {
			var wake sql.NullInt64
			if err := state.Store.DB().QueryRowContext(state.ctx, `SELECT min(deadline) FROM (
    SELECT available_at AS deadline FROM run WHERE status='queued' AND available_at>?
    UNION ALL SELECT expires_at FROM run WHERE status='queued' AND expires_at>?)`, now, now).Scan(&wake); err != nil {
				return err
			}
			if wake.Valid {
				state.queueTimer = state.after(wake.Int64, (*actor).drain)
			}
			return nil
		}
		var snapshot domain.RunSnapshot
		err = json.Unmarshal([]byte(run.SnapshotJSON), &snapshot)
		if err == nil && snapshot.Compiled == nil && state.Compiler != nil {
			var task domain.CompiledTask
			task, err = state.Compiler.CompileSnapshot(snapshot)
			snapshot.Compiled = &task
		}
		if err == nil && snapshot.Compiled != nil {
			return state.startRun(*run, snapshot)
		}
		if err := state.Store.UpdateRunStatus(state.ctx, run.ID, domain.RunFailed, nil, &now); err != nil {
			return err
		}
		state.publish("run.finished", map[string]any{"runId": run.ID, "status": domain.RunFailed, "failureClass": "compile"})
	}
}

// An empty package selects the adapter's configured Bilibili client. Only
// forward known packages, never an arbitrary value from a task parameter.
func startupPackage(visual *domain.VisualTaskPayload) string {
	if visual == nil {
		return ""
	}
	for _, step := range visual.Steps {
		if !step.Enabled || step.DefinitionID != "StartUp" {
			continue
		}
		client, _ := step.Params["client_type"].(string)
		switch client {
		case "Official":
			return "com.hypergryph.arknights"
		case "txwy":
			return "com.txwy.and.arknights"
		case "YoStarEN", "YoStarJP", "YoStarKR":
			return "com." + client + ".Arknights"
		}
		break
	}
	return ""
}

func (state *actor) startRun(run domain.Run, snapshot domain.RunSnapshot) error {
	count, err := state.Store.CountAttemptsByRun(state.ctx, run.ID)
	if err != nil {
		return err
	}
	bundle, setupErr := state.Executor.ActiveBundleID(state.ctx)
	attempt := domain.Attempt{
		ID: uuid.NewString(), RunID: run.ID, AttemptNo: count + 1, BundleID: bundle,
		OperationID: uuid.NewString(), Phase: "prelaunch", Status: domain.AttemptPreparing, StartedAt: state.now(),
	}
	request := domain.ExecutionRequest{
		AttemptID: attempt.ID, RunID: run.ID, Compiled: *snapshot.Compiled, BundleID: bundle,
		ADBAddress: state.ADBAddress, AttemptDir: filepath.Join(state.AttemptsDir, attempt.ID),
	}
	if setupErr == nil {
		setupErr = os.MkdirAll(request.AttemptDir, 0700)
	}
	progress := domain.LiveStepProgress{
		AttemptID: attempt.ID, RunID: run.ID, TaskName: snapshot.TaskName, TotalSteps: len(request.Compiled.Steps),
		StartedAt: attempt.StartedAt, Status: domain.StepPending, Confidence: domain.ConfidenceHigh,
	}
	if progress.TotalSteps == 0 {
		progress.Confidence = domain.ConfidenceDegraded
	}
	active := &execution{run: run, attempt: attempt, request: request, progress: progress, steps: make(map[int]domain.StepResult)}
	if err := state.Store.WithTx(state.ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(state.ctx, `UPDATE run SET status='running' WHERE id=? AND status='queued'`, run.ID)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return store.ErrConflict
		}
		if _, err := tx.ExecContext(state.ctx, `INSERT INTO attempt(id,run_id,attempt_no,bundle_id,operation_id,phase,status,started_at) VALUES (?,?,?,?,?,?,?,?)`, attempt.ID, run.ID, attempt.AttemptNo, bundle, attempt.OperationID, attempt.Phase, attempt.Status, attempt.StartedAt); err != nil {
			return err
		}
		for _, step := range request.Compiled.Steps {
			row := domain.StepResult{AttemptID: attempt.ID, Ordinal: step.Ordinal, StepInstanceID: step.StepInstanceID, DisplayName: step.DisplayName, TaskType: step.MAAType, Status: domain.StepPending, Confidence: domain.ConfidenceHigh}
			if _, err := tx.ExecContext(state.ctx, `INSERT INTO step_result(attempt_id,ordinal,step_instance_id,task_type,display_name,status,confidence) VALUES (?,?,?,?,?,?,?)`, row.AttemptID, row.Ordinal, row.StepInstanceID, row.TaskType, row.DisplayName, row.Status, row.Confidence); err != nil {
				return err
			}
			active.steps[row.Ordinal] = row
		}
		return nil
	}); err != nil {
		return err
	}
	active.ctx, active.cancel = context.WithCancel(state.ctx)
	previousPower, previousHold, previousProbe := state.state.DeviceState, state.runKeepAlive, state.retryInitialProbe
	state.active = active
	state.runKeepAlive = false
	state.state.Operation, state.state.OperationID, state.state.ActiveAttemptID = domain.OpPrelaunch, attempt.OperationID, attempt.ID
	state.state.GraceUntil = nil
	boot := setupErr == nil && state.state.DeviceState != domain.DeviceReady
	if boot {
		state.state.DeviceState = domain.DeviceBooting
	}
	if err := state.changed(); err != nil {
		active.cancel()
		attempt.Status, attempt.FailureClass = domain.AttemptFailed, "persistence"
		if terminalErr := state.terminal(attempt, domain.RunFailed, nil); terminalErr != nil {
			report(terminalErr)
			now := state.now()
			attempt.FinishedAt = &now
			report(state.Store.UpdateAttempt(state.ctx, attempt))
			report(state.Store.UpdateRunStatus(state.ctx, attempt.RunID, domain.RunFailed, nil, &now))
		}
		state.active = nil
		state.clearOperation()
		state.state.DeviceState, state.runKeepAlive, state.retryInitialProbe = previousPower, previousHold, previousProbe
		state.syncGrace()
		report(state.changed())
		return err
	}
	state.publish("run.started", map[string]any{"runId": run.ID, "attemptId": attempt.ID, "taskName": snapshot.TaskName})
	if setupErr != nil {
		return state.finish(domain.ExecutionOutcome{FailureClass: "setup"}, setupErr)
	}
	manual := len(state.leases) > 0
	state.workers.Go(func() {
		var err error
		if !boot {
			// A ready record can outlive the container or its ADB connection.
			var probe domain.DeviceProbe
			probe, err = state.Device.Probe(active.ctx)
			boot = !probeReady(probe)
		}
		if err == nil && boot {
			err = state.Device.BootAndWait(active.ctx)
		}
		booted := err == nil
		if err == nil && request.Compiled.NeedsGameStart {
			pkg := startupPackage(snapshot.Visual)
			if manual {
				err = state.Device.LaunchGame(active.ctx, pkg, "")
			} else {
				_, err = state.Device.PrelaunchGame(active.ctx, pkg, "", 5)
			}
		}
		state.post(func(current *actor) error {
			if booted {
				current.state.DeviceState = domain.DeviceReady
			} else {
				current.state.DeviceState = failedBootState(err)
				current.state.GraceUntil = nil
			}
			if err != nil || active.ctx.Err() != nil {
				return current.finish(domain.ExecutionOutcome{FailureClass: "prelaunch"}, err)
			}
			return current.execute()
		})
	})
	return nil
}

func (state *actor) execute() error {
	active := state.active
	active.attempt.Phase, active.attempt.Status = "running", domain.AttemptRunning
	if err := state.Store.UpdateAttempt(state.ctx, active.attempt); err != nil {
		return state.finish(domain.ExecutionOutcome{FailureClass: "persistence"}, err)
	}
	state.state.Operation = domain.OpRunning
	if err := state.changed(); err != nil {
		return state.finish(domain.ExecutionOutcome{FailureClass: "persistence"}, err)
	}
	state.openNext()
	state.workers.Go(func() {
		trigger := depotCaptureTrigger(active.request)
		var captures sync.WaitGroup
		counts := make(map[string]int)
		startCapture := sync.OnceFunc(func() {
			captures.Go(func() {
				maps.Copy(counts, captureDepotHUD(active.ctx, state.Device, active.request.AttemptDir))
			})
		})
		outcome, err := state.Executor.Run(active.ctx, active.request, func(event domain.StepEvent) {
			if trigger != nil && trigger(event) {
				// Keep draining the CLI pipes while adb captures the frame.
				startCapture()
			}
			state.post(func(current *actor) error {
				if current.active != active {
					return nil
				}
				return current.step(event)
			})
		})
		captures.Wait()
		// Keep the operation active until the final Depot page has been
		// scanned and any HUD retry has finished. Never tap or swipe after
		// a later step, failed run or cancellation.
		steps := active.request.Compiled.Steps
		if trigger != nil && steps[len(steps)-1].MAAType == "Depot" && executionSucceeded(outcome, err) {
			dir := active.request.AttemptDir
			width := capturePermits(active.ctx, state.Device, state.Executor, dir, counts)
			recoverDepotHUD(active.ctx, state.Device, dir, width, counts)
		}
		saveDepotCounts(active.request.AttemptDir, counts)
		state.post(func(current *actor) error { return current.finish(outcome, err) })
	})
	return nil
}

func (state *actor) step(event domain.StepEvent) error {
	active := state.active
	progress := &active.progress
	if event.Confidence == domain.ConfidenceDegraded && progress.Confidence != domain.ConfidenceDegraded {
		progress.Confidence = domain.ConfidenceDegraded
		state.publish("run.step_updated", *progress)
	}
	if event.Kind == domain.StepEventLogLine {
		state.publish("attempt.log_line", map[string]any{"attemptId": progress.AttemptID, "runId": progress.RunID, "line": event.Line, "timestamp": event.Timestamp})
		return nil
	}
	row, ok := active.steps[event.Ordinal]
	if !ok || (event.TaskType != "" && row.TaskType != event.TaskType) {
		progress.Confidence = domain.ConfidenceDegraded
		return nil
	}
	now := state.now()
	switch event.Kind {
	case domain.StepEventStart:
		row.Status, row.StartedAt = domain.StepRunning, &now
	case domain.StepEventCompleted:
		row.Status = domain.StepSucceeded
	case domain.StepEventError:
		row.Status = domain.StepFailed
		active.stepFailed = true
	case domain.StepEventStopped:
		row.Status = domain.StepStopped
		active.stepFailed = true
	default:
		return nil
	}
	if event.Kind != domain.StepEventStart {
		row.FinishedAt = &now
	}
	row.Confidence = progress.Confidence
	active.steps[event.Ordinal] = row
	progress.Ordinal, progress.TaskType, progress.DisplayName, progress.Status = row.Ordinal, row.TaskType, row.DisplayName, row.Status
	if row.StartedAt != nil {
		progress.StartedAt = *row.StartedAt
	}
	if err := state.Store.UpsertStepResult(state.ctx, row); err != nil {
		return err
	}
	state.publish("run.step_updated", row)
	return nil
}

func (coord *Coordinator) RecordIntervention(ctx context.Context, kind string) error {
	return coord.call(ctx, func(state *actor) error { return state.record(kind) })
}

func (state *actor) record(kind string) error {
	event := domain.Intervention{ID: uuid.NewString(), Kind: kind, OccurredAt: state.now()}
	if state.active != nil {
		event.AttemptID = state.active.attempt.ID
		if ordinal := state.active.progress.Ordinal; ordinal > 0 {
			event.Ordinal = &ordinal
		}
	}
	return state.Store.InsertIntervention(state.ctx, event)
}

func (coord *Coordinator) CancelActiveRun(ctx context.Context, retainLeaseID string) error {
	return coord.call(ctx, func(state *actor) error {
		if state.active == nil || state.state.Operation == domain.OpRecovering {
			return store.ErrConflict
		}
		if retainLeaseID != "" {
			if item := state.validLease(retainLeaseID); item != nil {
				state.renew(item)
			}
		}
		if state.state.Operation == domain.OpCancelling {
			return nil
		}
		if err := state.record("cancel_takeover"); err != nil {
			return err
		}
		state.state.Operation = domain.OpCancelling
		state.active.attempt.Status = domain.AttemptCancelling
		state.active.cancel()
		return errors.Join(state.Store.UpdateAttempt(state.ctx, state.active.attempt), state.changed())
	})
}

func executionSucceeded(outcome domain.ExecutionOutcome, err error) bool {
	return err == nil && outcome.ExitCode == 0 && outcome.ErrorCnt == 0 && outcome.FailureClass == ""
}

func (state *actor) finish(outcome domain.ExecutionOutcome, runErr error) error {
	active := state.active
	attempt := &active.attempt
	active.cancel()
	prelaunch := attempt.Phase == "prelaunch"
	if !prelaunch {
		attempt.ExitCode = &outcome.ExitCode
	}
	status := domain.RunSucceeded
	attempt.Status = domain.AttemptSucceeded
	var retry *int64
	if state.state.Operation == domain.OpCancelling {
		status, attempt.Status = domain.RunCancelled, domain.AttemptCancelled
	} else if active.stepFailed || !executionSucceeded(outcome, runErr) {
		status, attempt.Status = domain.RunFailed, domain.AttemptFailed
		attempt.FailureClass = cmp.Or(outcome.FailureClass, "execution")
		backoff := [...]time.Duration{30 * time.Second, 120 * time.Second, 300 * time.Second}
		if prelaunch && attempt.AttemptNo <= len(backoff) {
			next := state.Clock.Now().Add(backoff[attempt.AttemptNo-1]).UnixMilli()
			if active.run.ExpiresAt == nil || next < *active.run.ExpiresAt {
				status, retry = domain.RunQueued, &next
			}
		}
		if !prelaunch && outcome.ExitCode < 0 {
			attempt.Status = domain.AttemptInterrupted
		}
		if state.Collector != nil {
			state.state.Operation = domain.OpRecovering
			report(state.changed())
			summary := fmt.Sprintf("MAA %s (exit %d)", attempt.FailureClass, outcome.ExitCode)
			if runErr != nil {
				summary = runErr.Error()
			}
			request := state.incident(*attempt, summary)
			state.workers.Go(func() {
				evidence := state.collect(request)
				state.post(func(current *actor) error {
					attempt.EvidencePath = evidence
					return current.complete(status, retry)
				})
			})
			return nil
		}
	}
	return state.complete(status, retry)
}

func (state *actor) incident(attempt domain.Attempt, summary string) domain.IncidentCollectRequest {
	return domain.IncidentCollectRequest{AttemptID: attempt.ID, RunID: attempt.RunID, Category: attempt.FailureClass, Summary: summary, Severity: "error", AttemptDir: filepath.Join(state.AttemptsDir, attempt.ID)}
}

func (state *actor) collect(request domain.IncidentCollectRequest) string {
	ctx, cancel := context.WithTimeout(state.ctx, 15*time.Second)
	defer cancel()
	incident, err := state.Collector.Collect(ctx, request)
	report(err)
	if incident != nil {
		return incident.EvidencePath
	}
	return ""
}

func (state *actor) complete(status domain.RunStatus, retry *int64) error {
	attempt := state.active.attempt
	terminalErr := state.terminal(attempt, status, retry)
	if terminalErr != nil {
		// A rolled-back transaction leaves idx_single_active occupied.
		now := state.now()
		attempt.Status, attempt.FailureClass, attempt.FinishedAt = domain.AttemptFailed, "persistence", &now
		report(state.Store.UpdateAttempt(state.ctx, attempt))
		report(state.Store.UpdateRunStatus(state.ctx, attempt.RunID, domain.RunFailed, nil, &now))
	}
	state.runKeepAlive = terminalErr == nil && status == domain.RunSucceeded && state.active.request.Compiled.PostAction == domain.PostKeepAlive
	state.active = nil
	state.clearOperation()
	if state.state.GraceUntil == nil {
		state.beginGrace()
	}
	changeErr := state.changed()
	state.scheduleCleanup()
	if terminalErr == nil {
		event := "run.finished"
		if retry != nil {
			event = "run.queued"
		}
		state.publish(event, map[string]any{"attemptId": attempt.ID, "runId": attempt.RunID, "status": status, "availableAt": retry})
	}
	state.openNext()
	return errors.Join(terminalErr, changeErr, state.drain())
}

func (state *actor) terminal(attempt domain.Attempt, status domain.RunStatus, retry *int64) error {
	now := state.now()
	stepStatus := domain.StepUnknown
	if status == domain.RunCancelled {
		stepStatus = domain.StepStopped
	}
	return state.Store.WithTx(state.ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(state.ctx, `UPDATE step_result SET status=?, confidence='degraded',finished_at=? WHERE attempt_id=? AND status IN ('pending','running')`, stepStatus, now, attempt.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(state.ctx, `UPDATE attempt SET status=?,finished_at=?,exit_code=?,failure_class=NULLIF(?,''),evidence_path=NULLIF(?,'') WHERE id=?`, attempt.Status, now, attempt.ExitCode, attempt.FailureClass, attempt.EvidencePath, attempt.ID); err != nil {
			return err
		}
		finished := &now
		if retry != nil {
			finished = nil
		}
		_, err := tx.ExecContext(state.ctx, `UPDATE run SET status=?,available_at=COALESCE(?,available_at),finished_at=? WHERE id=?`, status, retry, finished, attempt.RunID)
		return err
	})
}

func (state *actor) interruptOrphan() error {
	orphan, err := state.Store.GetActiveAttempt(state.ctx)
	if err != nil {
		return err
	}
	if orphan != nil {
		orphan.Status, orphan.FailureClass = domain.AttemptInterrupted, "interrupted"
		if state.Collector != nil {
			orphan.EvidencePath = state.collect(state.incident(*orphan, "interrupted active attempt"))
		}
		if err := state.terminal(*orphan, domain.RunFailed, nil); err != nil {
			return err
		}
	}
	_, err = state.Store.DB().ExecContext(state.ctx, `UPDATE run SET status='failed',finished_at=? WHERE status='running'`, state.now())
	return err
}
