package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

// Explicit snapshot POSTs are staged across requests. Only these drafts
// need a grace period. A parent claims its children in the same transaction
// that writes the references, so a rollback also restores their protection.
func draftUntil(ephemeral bool) int64 {
	if ephemeral {
		return time.Now().Add(time.Minute).UnixMilli()
	}
	return 0
}

// A writer lives for one save. Entry IDs are globally unique, so a single
// translation table covers a weekly plan, its nested days and replacement days.
type snapshotWriter struct {
	ctx                   context.Context
	tx                    *sql.Tx
	tasks, plans, entries map[string]string
	migrating             bool
}

func newSnapshotWriter(ctx context.Context, tx *sql.Tx) *snapshotWriter {
	return &snapshotWriter{ctx: ctx, tx: tx, tasks: map[string]string{}, plans: map[string]string{}, entries: map[string]string{}}
}

func (w *snapshotWriter) task(id *string) error {
	src := *id
	if src == "" {
		return nil
	}
	if dst, ok := w.tasks[src]; ok {
		*id = dst
		return nil
	}
	var ephemeral, staged bool
	err := w.tx.QueryRowContext(w.ctx, "SELECT ephemeral, draft_until>0 FROM single_task WHERE id=?", src).Scan(&ephemeral, &staged)
	if errors.Is(err, sql.ErrNoRows) {
		if w.migrating {
			return nil
		}
		return fmt.Errorf("task %q: %w", src, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if staged && !w.migrating {
		if _, err := w.tx.ExecContext(w.ctx, "UPDATE single_task SET draft_until=0 WHERE id=?", src); err != nil {
			return err
		}
	}
	if !ephemeral {
		dst := "task-" + uuid.NewString()
		_, err = w.tx.ExecContext(w.ctx, `INSERT INTO single_task
			(id,name,mode,revision,visual_json,source_path,source_content,archived,updated_at,default_local_time,ephemeral)
			SELECT ?,name,mode,revision,visual_json,source_path,source_content,archived,updated_at,default_local_time,1
			FROM single_task WHERE id=?`, dst, src)
		if err != nil {
			return err
		}
		*id = dst
	}
	w.tasks[src] = *id
	return nil
}

func (w *snapshotWriter) plan(id *string) error {
	src := *id
	if src == "" {
		return nil
	}
	if dst, ok := w.plans[src]; ok {
		if dst == "" {
			return fmt.Errorf("cyclic plan reference %q", src)
		}
		*id = dst
		return nil
	}
	var ephemeral, staged bool
	err := w.tx.QueryRowContext(w.ctx, "SELECT ephemeral, draft_until>0 FROM plan WHERE id=?", src).Scan(&ephemeral, &staged)
	if errors.Is(err, sql.ErrNoRows) {
		if w.migrating {
			return nil
		}
		return fmt.Errorf("plan %q: %w", src, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if ephemeral {
		if staged && !w.migrating {
			if _, err := w.tx.ExecContext(w.ctx, "UPDATE plan SET draft_until=0 WHERE id=?", src); err != nil {
				return err
			}
		}
		w.plans[src] = src
		return nil
	}
	w.plans[src] = "" // recursion guard
	dst := "plan-" + uuid.NewString()
	_, err = w.tx.ExecContext(w.ctx, `INSERT INTO plan(id,kind,name,revision,updated_at,ephemeral)
		SELECT ?,kind,name,revision,updated_at,1 FROM plan WHERE id=?`, dst, src)
	if err != nil {
		return err
	}
	entries, err := listPlanEntries(w.ctx, w.tx, src)
	if err != nil {
		return err
	}
	for i := range entries {
		e := &entries[i]
		old := e.ID
		e.ID = "entry-" + uuid.NewString()
		w.entries[old] = e.ID
		// The date editor derives a key for legacy extras without an explicit ID.
		if o := e.Override; o != nil {
			for j, slot := range slices.Concat(o.InsertedTasks, o.CompositeTasks) {
				if slot.ID == "" {
					suffix := fmt.Sprintf("-extra-%d", j)
					w.entries[old+suffix] = e.ID + suffix
				}
			}
		}
	}
	if err := w.detachEntries(entries); err != nil {
		return err
	}
	if err := insertPlanEntries(w.ctx, w.tx, dst, entries); err != nil {
		return err
	}
	w.plans[src], *id = dst, dst
	return nil
}

// Copy the mutable parts before rewriting IDs. Callers may retry a failed save
// or use the same override on more than one day.
func (w *snapshotWriter) detachOverride(o *domain.PlanEntryOverride) error {
	if err := w.plan(&o.DailyPlanID); err != nil {
		return err
	}
	o.InsertedTasks = slices.Clone(o.InsertedTasks)
	o.CompositeTasks = slices.Clone(o.CompositeTasks)
	for _, group := range [][]domain.InsertedTaskSlot{o.InsertedTasks, o.CompositeTasks} {
		for i := range group {
			if err := w.task(&group[i].TaskID); err != nil {
				return err
			}
		}
	}
	o.RemovedSlotIDs = slices.Clone(o.RemovedSlotIDs)
	for i, id := range o.RemovedSlotIDs {
		o.RemovedSlotIDs[i] = cmp.Or(w.entries[id], id)
	}
	if o.TimeOverrides != nil {
		times := make(map[string]string, len(o.TimeOverrides))
		for id, clock := range o.TimeOverrides {
			times[cmp.Or(w.entries[id], id)] = clock
		}
		o.TimeOverrides = times
	}
	return nil
}

func (w *snapshotWriter) detachEntries(entries []domain.PlanEntry) error {
	for i := range entries {
		e := &entries[i]
		if err := w.task(&e.TaskID); err != nil {
			return err
		}
		if err := w.plan(&e.DailyPlanID); err != nil {
			return err
		}
		if err := w.plan(&e.WeeklyPlanID); err != nil {
			return err
		}
		// Both levels of override can target the additional daily slots.
		e.DayOverrides = maps.Clone(e.DayOverrides)
		for day, o := range e.DayOverrides {
			if err := w.plan(&o.DailyPlanID); err != nil {
				return err
			}
			e.DayOverrides[day] = o
		}
		if e.Override != nil {
			o := *e.Override
			if err := w.detachOverride(&o); err != nil {
				return err
			}
			e.Override = &o
		}
		for day, o := range e.DayOverrides {
			if err := w.detachOverride(&o); err != nil {
				return err
			}
			e.DayOverrides[day] = o
		}
	}
	return nil
}

func (w *snapshotWriter) detachBlocks(blocks []domain.SequenceBlock) error {
	for i := range blocks {
		b := &blocks[i]
		switch b.Kind {
		case domain.SeqBlockSingle:
			if err := w.task(&b.RefID); err != nil {
				return err
			}
		case domain.SeqBlockDaily, domain.SeqBlockWeekly:
			if err := w.plan(&b.RefID); err != nil {
				return err
			}
		}
		if b.Override != nil {
			o := *b.Override
			if err := w.detachOverride(&o); err != nil {
				return err
			}
			b.Override = &o
		}
	}
	return nil
}

// Only live calendars own snapshots. Keep consumed records for replay rejection.
const liveDates = `SELECT id FROM date_schedule_instance WHERE consumed=0
	UNION SELECT ref_id FROM sequence_block WHERE kind='date_schedule'`

func pruneOrphanedEphemeralsTx(ctx context.Context, tx *sql.Tx) error {
	now := time.Now().UnixMilli()
	_, err := tx.ExecContext(ctx, `WITH RECURSIVE live(id) AS (
		SELECT id FROM plan WHERE ephemeral=0 OR draft_until>?
		UNION SELECT ref_id FROM sequence_block WHERE kind IN ('daily','weekly')
		UNION SELECT json_extract(override_json,'$.dailyPlanId') FROM sequence_block
		UNION SELECT j.value FROM date_schedule_instance d,json_tree(d.entries_json) j
			WHERE d.id IN (`+liveDates+`) AND j.key IN ('dailyPlanId','weeklyPlanId') AND j.type='text'
		UNION SELECT e.daily_plan_id FROM plan_entry e JOIN live ON e.plan_id=live.id
		UNION SELECT json_extract(e.override_json,'$.dailyPlanId') FROM plan_entry e JOIN live ON e.plan_id=live.id
	) DELETE FROM plan WHERE ephemeral=1 AND id NOT IN (SELECT id FROM live WHERE id IS NOT NULL)`, now)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM single_task WHERE ephemeral=1 AND draft_until<=? AND id NOT IN (
		SELECT task_id FROM plan_entry WHERE task_id IS NOT NULL
		UNION SELECT j.value FROM plan_entry e,json_tree(e.override_json) j WHERE j.key='taskId' AND j.type='text'
		UNION SELECT ref_id FROM sequence_block WHERE kind='single'
		UNION SELECT j.value FROM sequence_block b,json_tree(b.override_json) j WHERE j.key='taskId' AND j.type='text'
		UNION SELECT j.value FROM date_schedule_instance d,json_tree(d.entries_json) j
			WHERE d.id IN (`+liveDates+`) AND j.key='taskId' AND j.type='text'
	)`, now)
	return err
}

// Upgrade legacy rows in place without changing the source entry IDs, sequence
// revision, or expansion cursors. Include old ephemeral plans with shallow children.
func detachAllShallowReferencesTx(ctx context.Context, tx *sql.Tx) error {
	w := newSnapshotWriter(ctx, tx)
	// Old JSON could outlive a deleted Class, and consumed calendars can
	// legitimately have collected children. Preserve unavailable IDs while
	// upgrading all remaining references. New writes still reject missing IDs.
	w.migrating = true
	ids := func(query string) ([]string, error) {
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}
	changed := false
	plans, err := ids("SELECT id FROM plan ORDER BY kind")
	if err != nil {
		return err
	}
	for _, id := range plans {
		entries, err := listPlanEntries(ctx, tx, id)
		if err != nil {
			return err
		}
		before := slices.Clone(entries)
		if err := w.detachEntries(entries); err != nil {
			return err
		}
		for i, e := range entries {
			if reflect.DeepEqual(before[i], e) {
				continue
			}
			changed = true
			ov, err := marshalOverride(e.Override)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE plan_entry SET task_id=?,daily_plan_id=?,override_json=? WHERE id=?`, nullStr(e.TaskID), nullStr(e.DailyPlanID), ov, e.ID); err != nil {
				return err
			}
		}
	}
	dates, err := ids("SELECT id FROM date_schedule_instance WHERE consumed=0")
	if err != nil {
		return err
	}
	for _, id := range dates {
		d, err := ReadDateScheduleInstance(ctx, tx, id)
		if err != nil {
			return err
		}
		before := slices.Clone(d.Entries)
		if err := w.detachEntries(d.Entries); err != nil {
			return err
		}
		if !reflect.DeepEqual(before, d.Entries) {
			changed = true
			raw, err := json.Marshal(d.Entries)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE date_schedule_instance SET entries_json=? WHERE id=?", string(raw), id); err != nil {
				return err
			}
		}
	}
	seq, err := ReadActiveSequence(ctx, tx)
	if err != nil {
		return err
	}
	before := slices.Clone(seq.Blocks)
	if err := w.detachBlocks(seq.Blocks); err != nil {
		return err
	}
	if !reflect.DeepEqual(before, seq.Blocks) {
		changed = true
		if err := replaceBlocks(ctx, tx, seq.Blocks); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	return pruneOrphanedEphemeralsTx(ctx, tx)
}
