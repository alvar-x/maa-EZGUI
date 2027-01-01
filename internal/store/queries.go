package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

// ---- Device State ----

func (s *Store) GetDeviceState(ctx context.Context) (domain.DeviceStateRecord, error) {
	var rec domain.DeviceStateRecord
	var opID, actID sql.NullString
	var grace, reconn sql.NullInt64
	var keepAlive int
	err := s.db.QueryRowContext(ctx, `
		SELECT state_version, device_state, operation, operation_id, active_attempt_id,
		       keep_alive, grace_until, reconnect_until, updated_at
		FROM device_state WHERE id = 1
	`).Scan(
		&rec.StateVersion, &rec.DeviceState, &rec.Operation, &opID, &actID,
		&keepAlive, &grace, &reconn, &rec.UpdatedAt,
	)
	if err != nil {
		return rec, err
	}
	rec.OperationID = opID.String
	rec.ActiveAttemptID = actID.String
	rec.KeepAlive = keepAlive != 0
	if rawPolicy, pErr := s.GetSetting(ctx, "device.power_policy"); pErr == nil {
		switch domain.PowerPolicy(rawPolicy) {
		case domain.PowerPolicyScreenIdle10m, domain.PowerPolicyPanelActive, domain.PowerPolicyAlwaysOn:
			rec.PowerPolicy = domain.PowerPolicy(rawPolicy)
		}
	}
	if rec.PowerPolicy == "" {
		if rec.KeepAlive {
			rec.PowerPolicy = domain.PowerPolicyAlwaysOn
		} else {
			rec.PowerPolicy = domain.PowerPolicyScreenIdle10m
		}
	}
	rec.KeepAlive = rec.PowerPolicy == domain.PowerPolicyAlwaysOn
	if grace.Valid {
		v := grace.Int64
		rec.GraceUntil = &v
	}
	if reconn.Valid {
		v := reconn.Int64
		rec.ReconnectUntil = &v
	}
	return rec, nil
}

func (s *Store) SaveDeviceState(ctx context.Context, rec domain.DeviceStateRecord) error {
	policy := rec.PowerPolicy
	switch policy {
	case domain.PowerPolicyScreenIdle10m, domain.PowerPolicyPanelActive, domain.PowerPolicyAlwaysOn:
	default:
		if rec.KeepAlive {
			policy = domain.PowerPolicyAlwaysOn
		} else {
			policy = domain.PowerPolicyScreenIdle10m
		}
	}
	keep := 0
	if policy == domain.PowerPolicyAlwaysOn || rec.KeepAlive {
		keep = 1
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE device_state
		SET state_version = ?, device_state = ?, operation = ?, operation_id = ?,
		    active_attempt_id = ?, keep_alive = ?, grace_until = ?, reconnect_until = ?, updated_at = ?
		WHERE id = 1
	`,
		rec.StateVersion, rec.DeviceState, rec.Operation, nullStr(rec.OperationID),
		nullStr(rec.ActiveAttemptID), keep, nullInt64(rec.GraceUntil), nullInt64(rec.ReconnectUntil), rec.UpdatedAt,
	)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, "device.power_policy", string(policy))
}

// ---- Single Tasks ----

func (s *Store) ListSingleTasks(ctx context.Context, includeArchived bool, includeEphemeral ...bool) ([]domain.SingleTask, error) {
	query := `
		SELECT t.id, t.name, t.mode, t.revision, t.visual_json, t.source_path, t.source_content,
		       t.archived, t.updated_at, t.default_local_time, t.ephemeral,
		       (SELECT COUNT(DISTINCT pe.plan_id) FROM plan_entry pe WHERE pe.task_id = t.id)
		FROM single_task t WHERE (? OR t.ephemeral = 0)
	`
	if !includeArchived {
		query += ` AND t.archived = 0`
	}
	query += ` ORDER BY t.updated_at DESC, t.id ASC`

	rows, err := s.db.QueryContext(ctx, query, len(includeEphemeral) > 0 && includeEphemeral[0])
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.SingleTask
	for rows.Next() {
		t, err := scanSingleTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetSingleTask(ctx context.Context, id string) (domain.SingleTask, error) {
	return ReadSingleTask(ctx, s.db, id)
}

func ReadSingleTask(ctx context.Context, q Queryer, id string) (domain.SingleTask, error) {
	row := q.QueryRowContext(ctx, `
		SELECT t.id, t.name, t.mode, t.revision, t.visual_json, t.source_path, t.source_content,
		       t.archived, t.updated_at, t.default_local_time, t.ephemeral,
		       (SELECT COUNT(DISTINCT pe.plan_id) FROM plan_entry pe WHERE pe.task_id = t.id)
		FROM single_task t WHERE t.id = ?
	`, id)
	t, err := scanSingleTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// Queryer allows the scheduler to read templates from the same transaction as the cursor.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) SingleTaskNameExists(ctx context.Context, name, excludeID string) (bool, error) {
	return singleTaskNameExists(ctx, s.db, name, excludeID)
}

func singleTaskNameExists(ctx context.Context, q Queryer, name, excludeID string) (bool, error) {
	// SQLite NOCASE handles ASCII only.
	rows, err := q.QueryContext(ctx, "SELECT name FROM single_task WHERE ephemeral = 0 AND id <> ?", excludeID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	name = strings.TrimSpace(name)
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			return false, err
		}
		if strings.EqualFold(strings.TrimSpace(existing), name) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) CreateSingleTask(ctx context.Context, t domain.SingleTask) error {
	return s.writeSingleTask(ctx, t, false)
}

func (s *Store) UpdateSingleTask(ctx context.Context, t domain.SingleTask) (domain.SingleTask, error) {
	if err := s.writeSingleTask(ctx, t, true); err != nil {
		return t, err
	}
	return s.GetSingleTask(ctx, t.ID)
}

func (s *Store) writeSingleTask(ctx context.Context, t domain.SingleTask, update bool) error {
	var visual, sourcePath, sourceContent any
	var excludeID string
	if update {
		excludeID = t.ID
	}
	if t.Mode == domain.TaskModeVisual {
		b, err := json.Marshal(t.Visual)
		if err != nil {
			return err
		}
		visual = string(b)
	} else {
		sourcePath, sourceContent = t.SourcePath, t.SourceContent
	}
	t.DefaultLocalTime = cmp.Or(t.DefaultLocalTime, "00:00")
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if update {
			if t.Ephemeral {
				return fmt.Errorf("%w: immutable snapshot", ErrConflict)
			}
			if err := requireClass(ctx, tx, "SELECT ephemeral FROM single_task WHERE id=?", t.ID); err != nil {
				return err
			}
		}
		if !t.Ephemeral {
			exists, err := singleTaskNameExists(ctx, tx, t.Name, excludeID)
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("任务名「%s」已存在，请更换名称 (%w)", t.Name, ErrConflict)
			}
		}
		if update {
			res, err := tx.ExecContext(ctx, `UPDATE single_task SET name=?,mode=?,revision=revision+1,visual_json=?,
 source_path=?,source_content=?,archived=?,updated_at=?,default_local_time=? WHERE id=?`,
				t.Name, t.Mode, visual, sourcePath, sourceContent, t.Archived, t.UpdatedAt, t.DefaultLocalTime, t.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrNotFound
			}
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO single_task(id,name,mode,revision,visual_json,source_path,source_content,archived,updated_at,default_local_time,ephemeral,draft_until)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.Name, t.Mode, t.Revision, visual, sourcePath, sourceContent, t.Archived, t.UpdatedAt, t.DefaultLocalTime, t.Ephemeral, draftUntil(t.Ephemeral))
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	})
}

// Only garbage collection may delete an immutable snapshot. This also
// protects references stored in JSON, which SQLite foreign keys cannot see.
func requireClass(ctx context.Context, tx *sql.Tx, query, id string) error {
	var ephemeral bool
	err := tx.QueryRowContext(ctx, query, id).Scan(&ephemeral)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if ephemeral {
		return fmt.Errorf("%w: immutable snapshot", ErrConflict)
	}
	return nil
}

func (s *Store) DeleteOrArchiveSingleTask(ctx context.Context, id string, archiveOnly bool) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := requireClass(ctx, tx, "SELECT ephemeral FROM single_task WHERE id=?", id); err != nil {
			return err
		}
		if archiveOnly {
			_, err := tx.ExecContext(ctx, "UPDATE single_task SET archived=1, updated_at=? WHERE id=?", time.Now().UnixMilli(), id)
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM single_task WHERE id=?", id)
		return err
	})
}

// ---- Plans & Schedules ----

func (s *Store) ListPlansWithSchedules(ctx context.Context, includeEphemeral ...bool) ([]domain.PlanWithSchedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, name, revision, updated_at, ephemeral FROM plan WHERE (? OR ephemeral = 0) ORDER BY kind ASC, name ASC`, len(includeEphemeral) > 0 && includeEphemeral[0])
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var plans []domain.Plan
	for rows.Next() {
		var p domain.Plan
		if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &p.Revision, &p.UpdatedAt, &p.Ephemeral); err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]domain.PlanWithSchedule, 0, len(plans))
	for _, p := range plans {
		entries, err := listPlanEntries(ctx, s.db, p.ID)
		if err != nil {
			return nil, err
		}
		p.Entries = entries
		sched, err := s.GetScheduleByPlan(ctx, p.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		var schedPtr *domain.Schedule
		if err == nil {
			sc := sched
			schedPtr = &sc
		}
		out = append(out, domain.PlanWithSchedule{Plan: p, Schedule: schedPtr})
	}
	return out, nil
}

func (s *Store) GetPlan(ctx context.Context, id string) (domain.Plan, error) {
	return ReadPlan(ctx, s.db, id)
}

func ReadPlan(ctx context.Context, q Queryer, id string) (domain.Plan, error) {
	var p domain.Plan
	err := q.QueryRowContext(ctx, `SELECT id, kind, name, revision, updated_at, ephemeral FROM plan WHERE id = ?`, id).
		Scan(&p.ID, &p.Kind, &p.Name, &p.Revision, &p.UpdatedAt, &p.Ephemeral)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	entries, err := listPlanEntries(ctx, q, p.ID)
	if err != nil {
		return p, err
	}
	p.Entries = entries
	return p, nil
}

func listPlanEntries(ctx context.Context, q Queryer, planID string) ([]domain.PlanEntry, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, plan_id, position, task_id, daily_plan_id, weekday, local_time, override_json
		FROM plan_entry WHERE plan_id = ? ORDER BY position ASC, id ASC
	`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]domain.PlanEntry, 0)
	for rows.Next() {
		var e domain.PlanEntry
		var taskID, dailyID, localTime, override sql.NullString
		var weekday sql.NullInt64
		if err := rows.Scan(&e.ID, &e.PlanID, &e.Position, &taskID, &dailyID, &weekday, &localTime, &override); err != nil {
			return nil, err
		}
		if override.Valid {
			if err := json.Unmarshal([]byte(override.String), &e.Override); err != nil {
				return nil, err
			}
		}
		e.TaskID = taskID.String
		e.DailyPlanID = dailyID.String
		e.LocalTime = localTime.String
		if weekday.Valid {
			w := int(weekday.Int64)
			e.Weekday = &w
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func planNameExists(ctx context.Context, q Queryer, kind domain.PlanKind, name, excludeID string) (bool, error) {
	rows, err := q.QueryContext(ctx, "SELECT name FROM plan WHERE ephemeral = 0 AND kind = ? AND id <> ?", kind, excludeID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	name = strings.TrimSpace(name)
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			return false, err
		}
		if strings.EqualFold(strings.TrimSpace(existing), name) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) UpsertPlan(ctx context.Context, p domain.Plan, sched *domain.Schedule) (domain.PlanWithSchedule, error) {
	var saved domain.PlanWithSchedule
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		saved, err = UpsertPlanTx(ctx, tx, p, sched)
		return err
	})
	return saved, err
}

// UpsertPlanTx lets the service validate and snapshot the same versions of
// the source plans, and returns the rows from this write even under contention.
func UpsertPlanTx(ctx context.Context, tx *sql.Tx, p domain.Plan, sched *domain.Schedule) (domain.PlanWithSchedule, error) {
	var saved domain.PlanWithSchedule
	if err := writePlanTx(ctx, tx, p, sched); err != nil {
		return saved, err
	}
	plan, err := ReadPlan(ctx, tx, p.ID)
	if err != nil {
		return saved, err
	}
	saved.Plan = plan
	sc, err := readScheduleByPlan(ctx, tx, p.ID)
	if errors.Is(err, ErrNotFound) {
		return saved, nil
	}
	if err != nil {
		return saved, err
	}
	saved.Schedule = &sc
	return saved, nil
}

func writePlanTx(ctx context.Context, tx *sql.Tx, p domain.Plan, sched *domain.Schedule) error {
	if !p.Ephemeral {
		exists, err := planNameExists(ctx, tx, p.Kind, p.Name, p.ID)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("计划名「%s」已存在，请更换名称 (%w)", p.Name, ErrConflict)
		}
	}
	var ephemeral bool
	err := tx.QueryRowContext(ctx, `SELECT ephemeral FROM plan WHERE id = ?`, p.ID).Scan(&ephemeral)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plan(id, kind, name, revision, updated_at, ephemeral, draft_until) VALUES (?, ?, ?, 1, ?, ?, ?)`,
			p.ID, p.Kind, p.Name, p.UpdatedAt, p.Ephemeral, draftUntil(p.Ephemeral)); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		if ephemeral || p.Ephemeral {
			return fmt.Errorf("%w: immutable snapshot", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE plan SET kind = ?, name = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
			p.Kind, p.Name, p.UpdatedAt, p.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM plan_entry WHERE plan_id = ?`, p.ID); err != nil {
			return err
		}
	}

	p.Entries = slices.Clone(p.Entries)
	if err := newSnapshotWriter(ctx, tx).detachEntries(p.Entries); err != nil {
		return err
	}
	if err := insertPlanEntries(ctx, tx, p.ID, p.Entries); err != nil {
		return err
	}

	if sched != nil {
		en := 0
		if sched.Enabled {
			en = 1
		}
		_, err := tx.ExecContext(ctx, `
				INSERT INTO schedule(id, plan_id, enabled, timezone, catchup_sec, last_expanded_at, revision)
				VALUES (?, ?, ?, ?, ?, ?, 1)
				ON CONFLICT(plan_id) DO UPDATE SET
					enabled = excluded.enabled,
					timezone = excluded.timezone,
					catchup_sec = excluded.catchup_sec,
					last_expanded_at = excluded.last_expanded_at,
					revision = schedule.revision + 1
			`, sched.ID, p.ID, en, sched.Timezone, sched.CatchupSec, sched.LastExpandedAt)
		if err != nil {
			return err
		}
	}
	// An explicit snapshot POST stages an editor draft. It cannot replace
	// anything, and its parent (and sibling drafts) are still in flight.
	if p.Ephemeral {
		return nil
	}
	return pruneOrphanedEphemeralsTx(ctx, tx)
}

func insertPlanEntries(ctx context.Context, tx *sql.Tx, planID string, entries []domain.PlanEntry) error {
	for i, e := range entries {
		if e.Position < 0 {
			e.Position = i
		}
		override, err := marshalOverride(e.Override)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plan_entry(id,plan_id,position,task_id,daily_plan_id,weekday,local_time,override_json)
			VALUES(?,?,?,?,?,?,?,?)`, e.ID, planID, e.Position, nullStr(e.TaskID), nullStr(e.DailyPlanID), e.Weekday, nullStr(e.LocalTime), override); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeletePlan(ctx context.Context, id string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := requireClass(ctx, tx, "SELECT ephemeral FROM plan WHERE id=?", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM plan WHERE id=?", id); err != nil {
			return err
		}
		return pruneOrphanedEphemeralsTx(ctx, tx)
	})
}

func (s *Store) GetScheduleByPlan(ctx context.Context, planID string) (domain.Schedule, error) {
	return readScheduleByPlan(ctx, s.db, planID)
}

func readScheduleByPlan(ctx context.Context, q Queryer, planID string) (domain.Schedule, error) {
	var sc domain.Schedule
	var enabled int
	err := q.QueryRowContext(ctx, `
		SELECT id, plan_id, enabled, timezone, catchup_sec, last_expanded_at, revision
		FROM schedule WHERE plan_id = ?
	`, planID).Scan(&sc.ID, &sc.PlanID, &enabled, &sc.Timezone, &sc.CatchupSec, &sc.LastExpandedAt, &sc.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return sc, ErrNotFound
	}
	sc.Enabled = enabled != 0
	return sc, err
}

func (s *Store) GetSchedule(ctx context.Context, id string) (domain.Schedule, error) {
	var sc domain.Schedule
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, plan_id, enabled, timezone, catchup_sec, last_expanded_at, revision
		FROM schedule WHERE id = ?
	`, id).Scan(&sc.ID, &sc.PlanID, &enabled, &sc.Timezone, &sc.CatchupSec, &sc.LastExpandedAt, &sc.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return sc, ErrNotFound
	}
	sc.Enabled = enabled != 0
	return sc, err
}

func (s *Store) ListEnabledSchedules(ctx context.Context) ([]domain.Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, plan_id, enabled, timezone, catchup_sec, last_expanded_at, revision
		FROM schedule WHERE enabled = 1 ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Schedule
	for rows.Next() {
		var sc domain.Schedule
		var enabled int
		if err := rows.Scan(&sc.ID, &sc.PlanID, &enabled, &sc.Timezone, &sc.CatchupSec, &sc.LastExpandedAt, &sc.Revision); err != nil {
			return nil, err
		}
		sc.Enabled = enabled != 0
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSchedule(ctx context.Context, sc domain.Schedule) (domain.Schedule, error) {
	en := 0
	if sc.Enabled {
		en = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE schedule
		SET enabled = ?, timezone = ?, catchup_sec = ?, last_expanded_at = ?, revision = revision + 1
		WHERE id = ?
	`, en, sc.Timezone, sc.CatchupSec, sc.LastExpandedAt, sc.ID)
	if err != nil {
		return sc, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sc, ErrNotFound
	}
	return s.GetSchedule(ctx, sc.ID)
}

func (s *Store) AdvanceScheduleExpandedAt(ctx context.Context, id string, ts int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE schedule SET last_expanded_at = ? WHERE id = ?`, ts, id)
	return err
}

// ---- Runs, Attempts, StepResults & Interventions ----

func (s *Store) InsertRun(ctx context.Context, r domain.Run) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO run(
			id, origin, schedule_id, entry_path, scheduled_at, expires_at,
			request_key, snapshot_json, snapshot_hash, status, available_at, created_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		r.ID, r.Origin, nullStr(r.ScheduleID), nullStr(r.EntryPath), nullInt64(r.ScheduledAt), nullInt64(r.ExpiresAt),
		nullStr(r.RequestKey), r.SnapshotJSON, r.SnapshotHash, r.Status, r.AvailableAt, r.CreatedAt, nullInt64(r.FinishedAt),
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) GetRun(ctx context.Context, id string) (domain.Run, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, origin, schedule_id, entry_path, scheduled_at, expires_at,
		       request_key, snapshot_json, snapshot_hash, status, available_at, created_at, finished_at
		FROM run WHERE id = ?
	`, id)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *Store) ExpireOverdueRuns(ctx context.Context, nowMs int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE run SET status = 'expired', finished_at = ?
		WHERE status = 'queued' AND expires_at IS NOT NULL AND expires_at <= ?
	`, nowMs, nowMs)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) CountQueuedRuns(ctx context.Context) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run WHERE status = 'queued'`).Scan(&cnt)
	return cnt, err
}

func (s *Store) QueuedSnapshots(ctx context.Context) ([]domain.RunSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT snapshot_json FROM run WHERE status='queued' ORDER BY available_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RunSnapshot
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var snap domain.RunSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}

// NextEligibleRun selects the next queued run ready to execute.
// If allowScheduled is false (e.g., manual screen lease active), only explicit manual/overview runs are eligible.
func (s *Store) NextEligibleRun(ctx context.Context, nowMs int64, allowScheduled bool) (*domain.Run, error) {
	query := `
		SELECT id, origin, schedule_id, entry_path, scheduled_at, expires_at,
		       request_key, snapshot_json, snapshot_hash, status, available_at, created_at, finished_at
		FROM run
		WHERE status = 'queued' AND available_at <= ?
		  AND (expires_at IS NULL OR expires_at > ?)
	`
	if !allowScheduled {
		query += ` AND origin IN ('manual', 'overview_ephemeral')`
	}
	query += `
		ORDER BY
			CASE WHEN origin IN ('manual', 'overview_ephemeral') THEN 0 ELSE 1 END ASC,
			COALESCE(expires_at, 9223372036854775807) ASC,
			COALESCE(scheduled_at, created_at) ASC,
			id ASC
		LIMIT 1
	`
	row := s.db.QueryRowContext(ctx, query, nowMs, nowMs)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) UpdateRunStatus(ctx context.Context, id string, status domain.RunStatus, availableAt *int64, finishedAt *int64) error {
	if availableAt != nil {
		_, err := s.db.ExecContext(ctx, `UPDATE run SET status = ?, available_at = ?, finished_at = ? WHERE id = ?`,
			status, *availableAt, nullInt64(finishedAt), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE run SET status = ?, finished_at = ? WHERE id = ?`,
		status, nullInt64(finishedAt), id)
	return err
}

func (s *Store) ListRecentRuns(ctx context.Context, limit int) ([]domain.RunSummary, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, origin, snapshot_json, status, created_at, finished_at
		FROM run ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.RunSummary
	for rows.Next() {
		var rs domain.RunSummary
		var snapJSON string
		var fin sql.NullInt64
		if err := rows.Scan(&rs.ID, &rs.Origin, &snapJSON, &rs.Status, &rs.CreatedAt, &fin); err != nil {
			return nil, err
		}
		if fin.Valid {
			v := fin.Int64
			rs.FinishedAt = &v
			rs.DurationSec = (v - rs.CreatedAt) / 1000
		}
		var snap domain.RunSnapshot
		if err := json.Unmarshal([]byte(snapJSON), &snap); err == nil {
			rs.TaskName = snap.TaskName
			if snap.Compiled != nil {
				rs.TotalSteps = len(snap.Compiled.Steps)
			}
		}
		if rs.TaskName == "" {
			rs.TaskName = "未命名任务"
		}
		out = append(out, rs)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		att, err := s.GetLatestAttemptByRun(ctx, out[i].ID)
		if err == nil {
			a := att
			out[i].LatestAttempt = &a
			steps, _ := s.ListStepResults(ctx, att.ID)
			out[i].Steps = steps
			if len(steps) > 0 && out[i].TotalSteps == 0 {
				out[i].TotalSteps = len(steps)
			}
			for _, st := range steps {
				if st.Status == domain.StepSucceeded {
					out[i].CompletedSteps++
				}
			}
			var incID string
			if err := s.db.QueryRowContext(ctx, `SELECT id FROM incident WHERE attempt_id = ? ORDER BY created_at DESC LIMIT 1`, att.ID).Scan(&incID); err == nil {
				out[i].IncidentID = incID
			}
		}
	}
	return out, nil
}

func (s *Store) CreateAttempt(ctx context.Context, a domain.Attempt) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO attempt(id, run_id, attempt_no, bundle_id, operation_id, phase, status, started_at, finished_at, exit_code, failure_class, evidence_path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.RunID, a.AttemptNo, a.BundleID, a.OperationID, a.Phase, a.Status, a.StartedAt,
		nullInt64(a.FinishedAt), nullInt(a.ExitCode), nullStr(a.FailureClass), nullStr(a.EvidencePath))
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateAttempt(ctx context.Context, a domain.Attempt) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE attempt
		SET phase = ?, status = ?, finished_at = ?, exit_code = ?, failure_class = ?, evidence_path = ?
		WHERE id = ?
	`, a.Phase, a.Status, nullInt64(a.FinishedAt), nullInt(a.ExitCode), nullStr(a.FailureClass), nullStr(a.EvidencePath), a.ID)
	return err
}

func (s *Store) CountAttemptsByRun(ctx context.Context, runID string) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM attempt WHERE run_id = ?`, runID).Scan(&cnt)
	return cnt, err
}

func (s *Store) GetLatestAttemptByRun(ctx context.Context, runID string) (domain.Attempt, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, attempt_no, bundle_id, operation_id, phase, status,
		       started_at, finished_at, exit_code, failure_class, evidence_path
		FROM attempt WHERE run_id = ? ORDER BY attempt_no DESC LIMIT 1
	`, runID)
	a, err := scanAttempt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Store) GetActiveAttempt(ctx context.Context) (*domain.Attempt, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, attempt_no, bundle_id, operation_id, phase, status,
		       started_at, finished_at, exit_code, failure_class, evidence_path
		FROM attempt WHERE status IN ('preparing', 'running', 'cancelling') LIMIT 1
	`)
	a, err := scanAttempt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) UpsertStepResult(ctx context.Context, st domain.StepResult) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO step_result(attempt_id, ordinal, step_instance_id, task_type, display_name, status, confidence, started_at, finished_at, result_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(attempt_id, ordinal) DO UPDATE SET
			status = excluded.status,
			confidence = excluded.confidence,
			started_at = COALESCE(step_result.started_at, excluded.started_at),
			finished_at = excluded.finished_at,
			result_json = excluded.result_json
	`, st.AttemptID, st.Ordinal, st.StepInstanceID, st.TaskType, st.DisplayName, st.Status, st.Confidence,
		nullInt64(st.StartedAt), nullInt64(st.FinishedAt), nullStr(st.ResultJSON))
	return err
}

func (s *Store) ListStepResults(ctx context.Context, attemptID string) ([]domain.StepResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT attempt_id, ordinal, step_instance_id, task_type, display_name, status, confidence, started_at, finished_at, result_json
		FROM step_result WHERE attempt_id = ? ORDER BY ordinal ASC
	`, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.StepResult
	for rows.Next() {
		var st domain.StepResult
		var sAt, fAt sql.NullInt64
		var resJSON sql.NullString
		if err := rows.Scan(&st.AttemptID, &st.Ordinal, &st.StepInstanceID, &st.TaskType, &st.DisplayName,
			&st.Status, &st.Confidence, &sAt, &fAt, &resJSON); err != nil {
			return nil, err
		}
		if sAt.Valid {
			v := sAt.Int64
			st.StartedAt = &v
		}
		if fAt.Valid {
			v := fAt.Int64
			st.FinishedAt = &v
		}
		st.ResultJSON = resJSON.String
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) InsertIntervention(ctx context.Context, iv domain.Intervention) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO intervention(id, attempt_id, ordinal, kind, occurred_at)
		VALUES (?, ?, ?, ?, ?)
	`, iv.ID, nullStr(iv.AttemptID), nullInt(iv.Ordinal), iv.Kind, iv.OccurredAt)
	return err
}

// ---- Incidents ----

func (s *Store) InsertIncident(ctx context.Context, inc domain.Incident) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO incident(id, attempt_id, update_id, category, severity, summary, evidence_path, created_at, resolved_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, inc.ID, nullStr(inc.AttemptID), nullStr(inc.UpdateID), inc.Category, inc.Severity, inc.Summary,
		nullStr(inc.EvidencePath), inc.CreatedAt, nullInt64(inc.ResolvedAt))
	return err
}

func (s *Store) ListIncidents(ctx context.Context, limit int, onlyOpen bool) ([]domain.Incident, error) {
	if limit <= 0 {
		limit = 50
	}
	q := `SELECT id, attempt_id, update_id, category, severity, summary, evidence_path, created_at, resolved_at FROM incident`
	if onlyOpen {
		q += ` WHERE resolved_at IS NULL`
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Incident
	for rows.Next() {
		var inc domain.Incident
		var attID, updID, evPath sql.NullString
		var resAt sql.NullInt64
		if err := rows.Scan(&inc.ID, &attID, &updID, &inc.Category, &inc.Severity, &inc.Summary, &evPath, &inc.CreatedAt, &resAt); err != nil {
			return nil, err
		}
		inc.AttemptID = attID.String
		inc.UpdateID = updID.String
		inc.EvidencePath = evPath.String
		if resAt.Valid {
			v := resAt.Int64
			inc.ResolvedAt = &v
		}
		out = append(out, inc)
	}
	return out, rows.Err()
}

func (s *Store) ResolveIncident(ctx context.Context, id string, resolvedAt int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE incident SET resolved_at = ? WHERE id = ?`, resolvedAt, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Settings & Sessions ----

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM setting WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return val, err
}

func (s *Store) SetSetting(ctx context.Context, key, valueJSON string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO setting(key, value_json, revision) VALUES (?, ?, 1)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, revision = setting.revision + 1
	`, key, valueJSON)
	return err
}

// InsertSettingIfAbsent atomically inserts a setting only if it does not yet exist (prevents TOCTOU races).
func (s *Store) InsertSettingIfAbsent(ctx context.Context, key, valueJSON string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO setting(key, value_json, revision) VALUES (?, ?, 1)`, key, valueJSON)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// RotateSettingAndRevokeSessions atomically updates a setting (e.g. password hash) and revokes all active sessions.
func (s *Store) RotateSettingAndRevokeSessions(ctx context.Context, key, valueJSON string, nowMs int64) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO setting(key, value_json, revision) VALUES (?, ?, 1)
			ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, revision = setting.revision + 1
		`, key, valueJSON); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE session SET revoked_at = ? WHERE revoked_at IS NULL`, nowMs)
		return err
	})
}

func (s *Store) CreateSession(ctx context.Context, tokenHash string, createdAt, expiresAt int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO session(token_hash, created_at, expires_at) VALUES (?, ?, ?)`,
		tokenHash, createdAt, expiresAt)
	return err
}

func (s *Store) ValidateSession(ctx context.Context, tokenHash string, nowMs int64) (bool, error) {
	var exp int64
	var rev sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT expires_at, revoked_at FROM session WHERE token_hash = ?`, tokenHash).Scan(&exp, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if rev.Valid || exp <= nowMs {
		return false, nil
	}
	return true, nil
}

func (s *Store) RevokeSession(ctx context.Context, tokenHash string, nowMs int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE session SET revoked_at = ? WHERE token_hash = ?`, nowMs, tokenHash)
	return err
}

func (s *Store) RevokeAllSessions(ctx context.Context, nowMs int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE session SET revoked_at = ? WHERE revoked_at IS NULL`, nowMs)
	return err
}

// ---- Helpers ----

type scanner interface {
	Scan(dest ...any) error
}

func scanSingleTask(sc scanner) (domain.SingleTask, error) {
	var t domain.SingleTask
	var visualJSON, sourcePath, sourceContent sql.NullString
	var archived int
	if err := sc.Scan(&t.ID, &t.Name, &t.Mode, &t.Revision, &visualJSON, &sourcePath, &sourceContent, &archived, &t.UpdatedAt, &t.DefaultLocalTime, &t.Ephemeral, &t.RefPlanCount); err != nil {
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

func scanRun(sc scanner) (domain.Run, error) {
	var r domain.Run
	var schedID, entryPath, reqKey sql.NullString
	var schedAt, expAt, finAt sql.NullInt64
	if err := sc.Scan(&r.ID, &r.Origin, &schedID, &entryPath, &schedAt, &expAt, &reqKey,
		&r.SnapshotJSON, &r.SnapshotHash, &r.Status, &r.AvailableAt, &r.CreatedAt, &finAt); err != nil {
		return r, err
	}
	r.ScheduleID = schedID.String
	r.EntryPath = entryPath.String
	r.RequestKey = reqKey.String
	if schedAt.Valid {
		v := schedAt.Int64
		r.ScheduledAt = &v
	}
	if expAt.Valid {
		v := expAt.Int64
		r.ExpiresAt = &v
	}
	if finAt.Valid {
		v := finAt.Int64
		r.FinishedAt = &v
	}
	return r, nil
}

func scanAttempt(sc scanner) (domain.Attempt, error) {
	var a domain.Attempt
	var finAt sql.NullInt64
	var exitCode sql.NullInt64
	var failClass, evPath sql.NullString
	if err := sc.Scan(&a.ID, &a.RunID, &a.AttemptNo, &a.BundleID, &a.OperationID, &a.Phase, &a.Status,
		&a.StartedAt, &finAt, &exitCode, &failClass, &evPath); err != nil {
		return a, err
	}
	if finAt.Valid {
		v := finAt.Int64
		a.FinishedAt = &v
	}
	if exitCode.Valid {
		v := int(exitCode.Int64)
		a.ExitCode = &v
	}
	a.FailureClass = failClass.String
	a.EvidencePath = evPath.String
	return a, nil
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func nullInt(p *int) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*p), Valid: true}
}

func (s *Store) GetIncident(ctx context.Context, id string) (domain.Incident, error) {
	var v domain.Incident
	err := s.db.QueryRowContext(ctx, `SELECT id,coalesce(attempt_id,''),coalesce(update_id,''),category,severity,summary,coalesce(evidence_path,''),created_at,resolved_at FROM incident WHERE id=?`, id).Scan(&v.ID, &v.AttemptID, &v.UpdateID, &v.Category, &v.Severity, &v.Summary, &v.EvidencePath, &v.CreatedAt, &v.ResolvedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

func (s *Store) GetAttempt(ctx context.Context, id string) (domain.Attempt, error) {
	v, err := scanAttempt(s.db.QueryRowContext(ctx, `SELECT id,run_id,attempt_no,bundle_id,operation_id,phase,status,started_at,finished_at,exit_code,failure_class,evidence_path FROM attempt WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

func (s *Store) ListInterventions(ctx context.Context, id string) ([]domain.Intervention, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,attempt_id,ordinal,kind,occurred_at FROM intervention WHERE attempt_id=? ORDER BY occurred_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Intervention{}
	for rows.Next() {
		var v domain.Intervention
		if err := rows.Scan(&v.ID, &v.AttemptID, &v.Ordinal, &v.Kind, &v.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// HasSucceededRun includes runs older than the overview's recent history.
func (s *Store) HasSucceededRun(ctx context.Context) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM run WHERE status = 'succeeded')").Scan(&found)
	return found, err
}

// PatchSetting atomically merges a JSON object so concurrent partial updates don't clobber one another.
func (s *Store) PatchSetting(ctx context.Context, key, patch string) error {
	_, err := s.db.ExecContext(ctx, `
        INSERT INTO setting(key, value_json, revision) VALUES (?, ?, 1)
        ON CONFLICT(key) DO UPDATE SET value_json = json_patch(setting.value_json, excluded.value_json),
            revision = setting.revision + 1`, key, patch)
	return err
}
