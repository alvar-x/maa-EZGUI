package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

type occurrence struct {
	entryPath   string
	taskID      string
	scheduledAt time.Time
}

type queuedEvent struct {
	runID      string
	scheduleID string
	taskName   string
	origin     domain.RunOrigin
}

// Expander expands enabled Daily/Weekly schedules into deduplicated queued Runs in SQLite.
type Expander struct {
	store *store.Store
	tasks *task.Service
	pub   domain.EventPublisher
}

func NewExpander(st *store.Store, tasks *task.Service, pub domain.EventPublisher) *Expander {
	return &Expander{store: st, tasks: tasks, pub: pub}
}

// ExpandAll evaluates all enabled root schedules for slots in (max(lastExpandedAt, now-catchup), now]
// inside atomic per-schedule transactions so failed expansions never advance the cursor or lose work.
func (e *Expander) ExpandAll(ctx context.Context, now time.Time) (int, error) {
	nowUTC := now.UTC()
	nowMs := nowUTC.UnixMilli()

	_, _ = e.store.ExpireOverdueRuns(ctx, nowMs)

	schedules, err := e.store.ListEnabledSchedules(ctx)
	if err != nil {
		return 0, err
	}

	insertedTotal := 0
	var errs []error
	for _, sc := range schedules {
		n, events, err := e.expandOneTx(ctx, sc.ID, nowUTC)
		if err != nil {
			errs = append(errs, fmt.Errorf("expand schedule %s: %w", sc.ID, err))
			continue
		}
		insertedTotal += n
		// Publish SSE events only AFTER transaction commits cleanly.
		if e.pub != nil {
			for _, ev := range events {
				e.pub.Publish("run.queued", map[string]any{
					"runId":      ev.runID,
					"scheduleId": ev.scheduleID,
					"taskName":   ev.taskName,
					"origin":     ev.origin,
				})
			}
		}
	}
	return insertedTotal, errors.Join(errs...)
}

func (e *Expander) expandOneTx(ctx context.Context, scheduleID string, nowUTC time.Time) (int, []queuedEvent, error) {
	nowMs := nowUTC.UnixMilli()
	var inserted int
	var events []queuedEvent

	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		sc, err := loadScheduleTx(ctx, tx, scheduleID)
		if errors.Is(err, sql.ErrNoRows) || !sc.Enabled {
			return nil
		}
		if err != nil {
			return err
		}

		loc, err := time.LoadLocation(sc.Timezone)
		if err != nil {
			return fmt.Errorf("invalid timezone %q: %w", sc.Timezone, err)
		}

		plan, err := store.ReadPlan(ctx, tx, sc.PlanID)
		if err != nil {
			return err
		}

		catchup := time.Duration(sc.CatchupSec) * time.Second
		if catchup <= 0 {
			catchup = 2 * time.Hour
		}

		windowStart := nowUTC.Add(-catchup)
		if sc.LastExpandedAt > 0 {
			lastExp := time.UnixMilli(sc.LastExpandedAt).UTC()
			if lastExp.After(windowStart) {
				windowStart = lastExp
			}
		}
		if !windowStart.Before(nowUTC) {
			return nil
		}

		occs, err := collectOccurrencesTx(ctx, tx, plan, loc, windowStart, nowUTC)
		if err != nil {
			return err
		}

		for _, occ := range occs {
			t, err := loadSingleTaskTx(ctx, tx, occ.taskID)
			if errors.Is(err, sql.ErrNoRows) {
				// Referenced task missing — treat as operational error rather than silently advancing cursor.
				return fmt.Errorf("referenced task %q not found", occ.taskID)
			}
			if err != nil {
				return err
			}
			if t.Archived {
				// Intentionally archived tasks are skipped safely.
				continue
			}

			_, snapJSON, snapHash, err := e.tasks.FreezeTask(t)
			if err != nil {
				return fmt.Errorf("compile task %q: %w", t.ID, err)
			}
			schedMs := occ.scheduledAt.UTC().UnixMilli()
			expMs := occ.scheduledAt.UTC().Add(catchup).UnixMilli()
			if expMs <= nowMs {
				continue
			}
			runID := "run-" + uuid.NewString()[:8]
			res, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO run(
					id, origin, schedule_id, entry_path, scheduled_at, expires_at,
					snapshot_json, snapshot_hash, status, available_at, created_at
				) VALUES (?, 'schedule', ?, ?, ?, ?, ?, ?, 'queued', ?, ?)
			`, runID, sc.ID, occ.entryPath, schedMs, expMs, snapJSON, snapHash, nowMs, nowMs)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				inserted++
				events = append(events, queuedEvent{
					runID:      runID,
					scheduleID: sc.ID,
					taskName:   t.Name,
					origin:     domain.OriginSchedule,
				})
			}
		}

		// Monotonically advance cursor inside the same transaction (never regress if concurrent edit moved it forward).
		_, err = tx.ExecContext(ctx, `
			UPDATE schedule SET last_expanded_at = MAX(last_expanded_at, ?) WHERE id = ?
		`, nowMs, sc.ID)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return inserted, events, nil
}

func loadScheduleTx(ctx context.Context, tx *sql.Tx, id string) (domain.Schedule, error) {
	var sc domain.Schedule
	var enabled int
	err := tx.QueryRowContext(ctx, `
		SELECT id, plan_id, enabled, timezone, catchup_sec, last_expanded_at, revision
		FROM schedule WHERE id = ?
	`, id).Scan(&sc.ID, &sc.PlanID, &enabled, &sc.Timezone, &sc.CatchupSec, &sc.LastExpandedAt, &sc.Revision)
	sc.Enabled = enabled != 0
	return sc, err
}

func loadSingleTaskTx(ctx context.Context, tx *sql.Tx, id string) (domain.SingleTask, error) {
	var t domain.SingleTask
	var visualJSON, sourcePath, sourceContent sql.NullString
	var archived int
	err := tx.QueryRowContext(ctx, `
		SELECT id, name, mode, revision, visual_json, source_path, source_content, archived, updated_at
		FROM single_task WHERE id = ?
	`, id).Scan(&t.ID, &t.Name, &t.Mode, &t.Revision, &visualJSON, &sourcePath, &sourceContent, &archived, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	t.Archived = archived != 0
	t.SourcePath = sourcePath.String
	t.SourceContent = sourceContent.String
	if visualJSON.Valid && visualJSON.String != "" {
		var v domain.VisualTaskPayload
		if err := json.Unmarshal([]byte(visualJSON.String), &v); err != nil {
			return t, err
		}
		t.Visual = &v
	}
	return t, nil
}

func collectOccurrencesTx(ctx context.Context, tx *sql.Tx, plan domain.Plan, loc *time.Location, windowStartUTC, nowUTC time.Time) ([]occurrence, error) {
	startLocal := windowStartUTC.In(loc)
	endLocal := nowUTC.In(loc)

	// Iterate calendar dates explicitly by (year, month, day) to stay resilient across DST transitions.
	sy, sm, sd := startLocal.Date()
	ey, em, ed := endLocal.Date()
	endDate := time.Date(ey, em, ed, 0, 0, 0, 0, time.UTC)

	slots, err := task.ResolvePlanSlots(ctx, tx, plan)
	if err != nil {
		return nil, err
	}

	var out []occurrence
	for cur := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC); !cur.After(endDate); cur = cur.AddDate(0, 0, 1) {
		y, m, d := cur.Date()
		for _, s := range slots {
			if s.Weekday != nil && *s.Weekday != int(cur.Weekday()) {
				continue
			}
			slot, ok := buildLocalSlot(y, m, d, s.LocalTime, loc)
			if !ok || !slot.After(windowStartUTC) || slot.After(nowUTC) {
				continue
			}
			path := string(plan.Kind) + ":" + s.EntryID
			if s.Inserted {
				path = "weekly:" + s.ParentEntryID + "/extra:" + s.EntryID
			} else if s.ParentEntryID != "" {
				path = "weekly:" + s.ParentEntryID + "/daily:" + s.EntryID
			}
			out = append(out, occurrence{entryPath: path, taskID: s.TaskID, scheduledAt: slot.UTC()})
		}
	}
	return out, nil
}

// buildLocalSlot constructs a wall-clock occurrence and skips nonexistent DST gap times cleanly.
func buildLocalSlot(year int, month time.Month, day int, hhmm string, loc *time.Location) (time.Time, bool) {
	parts := strings.Split(hhmm, ":")
	if len(parts) != 2 {
		return time.Time{}, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return time.Time{}, false
	}
	slot := time.Date(year, month, day, h, m, 0, 0, loc)
	// Round-trip verify wall-clock components to skip nonexistent DST spring-forward times.
	if slot.Year() != year || slot.Month() != month || slot.Day() != day || slot.Hour() != h || slot.Minute() != m {
		return time.Time{}, false
	}
	return slot, true
}
