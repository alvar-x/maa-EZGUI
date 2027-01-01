// Package sequence projects and expands one ordered queue of calendar blocks.
package sequence

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

const DefaultMaxBlocks = 6

var ErrDateScheduleConflict = fmt.Errorf("日期排班冲突: %w", store.ErrConflict)

type Engine struct {
	st        *store.Store
	tasks     *task.Service
	pub       domain.EventPublisher
	MaxBlocks int
}

func NewEngine(st *store.Store, tasks *task.Service, pub domain.EventPublisher) *Engine {
	return &Engine{st: st, tasks: tasks, pub: pub, MaxBlocks: DefaultMaxBlocks}
}

type Result struct {
	domain.SequencePreview
	ExclusiveWindow *domain.ExclusiveWindowInfo `json:"exclusiveWindow,omitempty"`
}

func (e *Engine) Preview(ctx context.Context, seq domain.ActiveSequence, now time.Time) (domain.SequencePreview, error) {
	result, err := e.Draft(ctx, seq, now)
	return result.SequencePreview, err
}

func (e *Engine) Draft(ctx context.Context, seq domain.ActiveSequence, now time.Time) (Result, error) {
	return e.preview(ctx, seq, now, false, nil)
}

func (e *Engine) Current(ctx context.Context, now time.Time) (Result, error) {
	return e.preview(ctx, domain.ActiveSequence{}, now, true, nil)
}

// ActiveTasks resolves the entire applied sequence, including calendar
// overrides outside the preview window, without advancing its cursor.
func (e *Engine) ActiveTasks(ctx context.Context) ([]domain.SingleTask, error) {
	var tasks []domain.SingleTask
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		seq, err := store.ReadActiveSequence(ctx, tx)
		if err != nil {
			return err
		}
		p := newProjection(ctx, tx)
		for _, block := range seq.Blocks {
			if block.Status == "completed" {
				continue
			}
			if _, err := p.resolve(&block); err != nil {
				return err
			}
		}
		for _, id := range slices.Sorted(maps.Keys(p.tasks)) {
			tasks = append(tasks, p.tasks[id])
		}
		return nil
	})
	return tasks, err
}

func (e *Engine) Apply(ctx context.Context, seq domain.ActiveSequence, expectedRevision int, now time.Time) (Result, error) {
	return e.preview(ctx, seq, now, false, &expectedRevision)
}

func (e *Engine) preview(ctx context.Context, seq domain.ActiveSequence, now time.Time, current bool, expected *int) (Result, error) {
	var result Result
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		saved, err := store.ReadActiveSequence(ctx, tx)
		if err != nil {
			return err
		}
		if current {
			seq = saved
		} else if expected != nil && *expected != saved.Revision {
			return store.ErrConflict
		}
		seq.MaxBlocks = cmp.Or(e.MaxBlocks, DefaultMaxBlocks)
		// Lowering the setting does not truncate or disable an already applied queue.
		if !current {
			if len(seq.Blocks) > seq.MaxBlocks {
				return fmt.Errorf("生效任务序列最多允许 %d 个任务块", seq.MaxBlocks)
			}
			if err := validateDateRefs(ctx, tx, seq, saved); err != nil {
				return err
			}
			prepareDraft(&seq, saved, now)
			if expected != nil {
				if err := store.DetachSequenceBlocksTx(ctx, tx, seq.Blocks); err != nil {
					return err
				}
			}
		}
		p := newProjection(ctx, tx)
		if err := p.project(seq, now, now, now.AddDate(0, 0, 7), 0); err != nil {
			return err
		}
		result = p.result
		if expected != nil {
			if err := p.finishBlocks(ctx, tx, &result.Sequence); err != nil {
				return err
			}
			// If Apply removes a previously saved date_schedule block that already started/expired, consume it immediately.
			for _, old := range saved.Blocks {
				if old.Kind != domain.SeqBlockDateSchedule {
					continue
				}
				stillPresent := slices.ContainsFunc(result.Sequence.Blocks, func(cur domain.SequenceBlock) bool {
					return cur.Kind == domain.SeqBlockDateSchedule && cur.RefID == old.RefID
				})
				if !stillPresent && (old.Status == "completed" || old.Status == "active") {
					if _, err := tx.ExecContext(ctx, "UPDATE date_schedule_instance SET consumed=1 WHERE id=? AND consumed=0", old.RefID); err != nil {
						return err
					}
				}
			}
			return store.SaveActiveSequenceTx(ctx, tx, &result.Sequence, *expected, now.UnixMilli())
		}
		return nil
	})
	return result, err
}

// Never take cursors or lifecycle state from a client. Reordering the queue
// or changing derived fields does not replay an otherwise unchanged one-shot.
func prepareDraft(seq *domain.ActiveSequence, saved domain.ActiveSequence, now time.Time) {
	seq.UpdatedAt = now.UnixMilli()
	seq.LastExpandedAt = seq.UpdatedAt
	seq.Timezone = cmp.Or(seq.Timezone, "Asia/Shanghai")
	if seq.RepeatMode == "" && !slices.ContainsFunc(seq.Blocks, func(b domain.SequenceBlock) bool { return b.RepeatMode != "" && b.RepeatMode != domain.RepeatLoop }) {
		seq.RepeatMode = domain.RepeatLoop
	}
	seq.Blocks = slices.Clone(seq.Blocks)
	slices.SortStableFunc(seq.Blocks, func(a, b domain.SequenceBlock) int { return cmp.Compare(a.Position, b.Position) })
	completed := make(map[string]domain.SequenceBlock)
	if seq.Timezone == saved.Timezone {
		for _, old := range saved.Blocks {
			if old.Status == "completed" && (saved.RepeatMode == domain.RepeatOnce || saved.RepeatMode == "" && old.RepeatMode == domain.RepeatOnce) {
				completed[old.ID] = old
			}
		}
	}

	for i, b := range seq.Blocks {
		seq.Blocks[i].Status = "pending"
		if old, ok := completed[b.ID]; ok {
			b.Position, b.Status, b.ColorRatio = old.Position, old.Status, old.ColorRatio
			b.Name = cmp.Or(b.Name, old.Name)
			if reflect.DeepEqual(b, old) {
				seq.Blocks[i] = old
			}
		}
	}
}

// Commit completion alongside the sequence, even when a date was already over
// at Apply time or an older snapshot contains a completed but unconsumed block.
func (p *projection) finishBlocks(ctx context.Context, tx *sql.Tx, seq *domain.ActiveSequence) error {
	seen := map[string]bool{}
	for _, id := range p.consumed {
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.ExecContext(ctx, "UPDATE date_schedule_instance SET consumed=1 WHERE id=?", id); err != nil {
			return err
		}
	}
	kept := seq.Blocks[:0]
	for _, b := range seq.Blocks {
		if b.Status == "completed" {
			if b.Kind == domain.SeqBlockDateSchedule && !seen[b.RefID] {
				seen[b.RefID] = true
				if _, err := tx.ExecContext(ctx, "UPDATE date_schedule_instance SET consumed=1 WHERE id=? AND consumed=0", b.RefID); err != nil {
					return err
				}
			}
			if seq.RepeatMode == "" && b.RepeatMode == domain.RepeatOnceRemove {
				continue
			}
		}
		b.Position = len(kept)
		kept = append(kept, b)
	}
	seq.Blocks = kept
	return nil
}

type projection struct {
	ctx      context.Context
	tx       *sql.Tx
	tasks    map[string]domain.SingleTask
	dates    map[string]map[string][]task.PlanSlot
	consumed []string
	result   Result
}

func newProjection(ctx context.Context, tx *sql.Tx) *projection {
	return &projection{ctx: ctx, tx: tx, tasks: make(map[string]domain.SingleTask), dates: make(map[string]map[string][]task.PlanSlot)}
}

func (p *projection) loadTask(id string) (domain.SingleTask, error) {
	if t, ok := p.tasks[id]; ok {
		return t, nil
	}
	t, err := store.ReadSingleTask(p.ctx, p.tx, id)
	if err != nil {
		return t, fmt.Errorf("任务 %q: %w", id, err)
	}
	p.tasks[id] = t
	return t, nil
}

func (p *projection) resolve(b *domain.SequenceBlock) ([]task.PlanSlot, error) {
	var slots []task.PlanSlot
	switch b.Kind {
	case domain.SeqBlockSingle:
		t, err := p.loadTask(b.RefID)
		if err != nil {
			return nil, err
		}
		b.Name = cmp.Or(b.Name, t.Name)
		slots = []task.PlanSlot{{TaskID: t.ID, LocalTime: cmp.Or(b.LocalTime, t.DefaultLocalTime), Weekday: b.Weekday}}
	case domain.SeqBlockDaily, domain.SeqBlockWeekly:
		plan, err := store.ReadPlan(p.ctx, p.tx, b.RefID)
		if err != nil {
			return nil, err
		}
		if string(plan.Kind) != string(b.Kind) {
			return nil, fmt.Errorf("计划类型不匹配")
		}
		b.Name = cmp.Or(b.Name, plan.Name)
		slots, err = task.ResolvePlanSlots(p.ctx, p.tx, plan)
		if err != nil {
			return nil, err
		}
	case domain.SeqBlockDateSchedule:
		d, err := store.ReadDateScheduleInstance(p.ctx, p.tx, b.RefID)
		if err != nil {
			return nil, err
		}
		b.Name, b.StartDate, b.EndDate = cmp.Or(b.Name, d.Name), d.StartDate, d.EndDate
		if d.Consumed {
			b.Status = "completed"
			return nil, nil
		}
		days, err := p.calendar(d)
		p.dates[b.ID] = days
		return nil, err
	default:
		return nil, fmt.Errorf("无效任务块类型 %q", b.Kind)
	}
	if o := b.Override; o != nil {
		b.Name = cmp.Or(o.DisplayName, b.Name)
		if len(o.RemovedSlotIDs) > 0 {
			slots = slices.DeleteFunc(slots, func(s task.PlanSlot) bool {
				return slices.Contains(o.RemovedSlotIDs, s.EntryID)
			})
		}
		if len(o.TimeOverrides) > 0 {
			for i := range slots {
				if ov := o.TimeOverrides[slots[i].EntryID]; ov != "" {
					slots[i].LocalTime = ov
				}
			}
		}
		if len(o.TrimmedWeekdays) > 0 {
			for _, wd := range o.TrimmedWeekdays {
				if wd < 0 || wd > 6 {
					return nil, fmt.Errorf("weekday must be 0..6")
				}
			}
			slots = slices.DeleteFunc(slots, func(s task.PlanSlot) bool { return s.Weekday != nil && !slices.Contains(o.TrimmedWeekdays, *s.Weekday) })
		}
		for _, group := range [][]domain.InsertedTaskSlot{o.InsertedTasks, o.CompositeTasks} {
			for _, extra := range group {
				slots = append(slots, task.PlanSlot{TaskID: extra.TaskID, LocalTime: extra.LocalTime, Weekday: b.Weekday, Inserted: true})
			}
		}
	}
	if len(slots) == 0 {
		return nil, fmt.Errorf("任务块不能为空")
	}
	if err := task.ValidateSlots(slots); err != nil {
		return nil, err
	}
	inserted := 0
	for _, s := range slots {
		if _, err := p.loadTask(s.TaskID); err != nil {
			return nil, err
		}
		if s.Inserted {
			inserted++
		}
	}
	b.ColorRatio = float64(inserted) / float64(len(slots))
	slices.SortFunc(slots, func(a, b task.PlanSlot) int { return cmp.Compare(a.LocalTime, b.LocalTime) })
	return slots, nil
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// All windows are half-open. A single hands off immediately after its last task,
// a daily or weekly plan at local midnight, and an unbounded loop never hands off.
func window(b domain.SequenceBlock, slots []task.PlanSlot, baton time.Time) (time.Time, time.Time, error) {
	start := baton
	day := midnight(baton)
	var end time.Time
	if b.StartDate != "" {
		d, err := time.ParseInLocation(time.DateOnly, b.StartDate, baton.Location())
		if err != nil {
			return start, end, err
		}
		if d.After(day) {
			day = d
		}
		if d.After(start) {
			start = d
		}
	}
	if b.EndDate != "" {
		d, err := time.ParseInLocation(time.DateOnly, b.EndDate, baton.Location())
		if err != nil {
			return start, end, err
		}
		if b.StartDate != "" && b.StartDate > b.EndDate {
			return start, end, fmt.Errorf("结束日期不能早于开始日期")
		}
		end = d.AddDate(0, 0, 1)
	}
	if b.RepeatMode == domain.RepeatLoop || b.Kind == domain.SeqBlockDateSchedule {
		return start, end, nil
	}
	var cycleEnd time.Time
	switch b.Kind {
	case domain.SeqBlockSingle:
		// A weekday filter or a missing DST wall time may push the first slot to next week.
		for i := 0; i <= 14 && cycleEnd.IsZero(); i++ {
			d := day.AddDate(0, 0, i)
			for _, s := range slots {
				if at, ok := slotTime(d, s); ok && !at.Before(start) {
					cycleEnd = at.Add(time.Millisecond)
				}
			}
		}
		if cycleEnd.IsZero() {
			return start, end, fmt.Errorf("没有可用的执行时间")
		}
	case domain.SeqBlockDaily:
		if b.StartDate == "" {
			if last, ok := slotTime(day, slots[len(slots)-1]); ok && last.Before(start) {
				day = day.AddDate(0, 0, 1)
			}
		}
		cycleEnd = day.AddDate(0, 0, 1)
	case domain.SeqBlockWeekly:
		cycleEnd = day.AddDate(0, 0, 7)
	}
	if end.IsZero() || cycleEnd.Before(end) {
		end = cycleEnd
	}
	return start, end, nil
}

func slotTime(day time.Time, s task.PlanSlot) (time.Time, bool) {
	if s.Weekday != nil && int(day.Weekday()) != *s.Weekday {
		return time.Time{}, false
	}
	clock, _ := time.Parse("15:04", s.LocalTime)
	at := time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, day.Location())
	return at, at.Hour() == clock.Hour() && at.Minute() == clock.Minute() && at.Day() == day.Day()
}

func (p *projection) project(seq domain.ActiveSequence, now, from, until time.Time, limit int) error {
	seq.Timezone = cmp.Or(seq.Timezone, "Asia/Shanghai")
	loc, err := time.LoadLocation(seq.Timezone)
	if err != nil {
		return err
	}
	now, from, until = now.In(loc), from.In(loc), until.In(loc)
	baton := time.UnixMilli(seq.UpdatedAt).In(loc)
	if seq.UpdatedAt == 0 {
		baton = from
	}
	p.result.Timeline = []domain.TimelinePoint{}
	if seq.RepeatMode != "" {
		return p.relay(seq, baton, now, from, until, limit)
	}
	blocks := seq.Blocks
	seq.Blocks = make([]domain.SequenceBlock, 0, len(blocks))
	seen := map[string]bool{}
	for i, b := range blocks {
		if b.ID == "" {
			b.ID = "block-" + uuid.NewString()
		}
		if seen[b.ID] {
			return fmt.Errorf("任务块 ID 重复：%s", b.ID)
		}
		seen[b.ID] = true
		b.Position = i
		b.RepeatMode = cmp.Or(b.RepeatMode, domain.RepeatLoop)
		if b.RepeatMode != domain.RepeatLoop && b.RepeatMode != domain.RepeatOnce && b.RepeatMode != domain.RepeatOnceRemove {
			return fmt.Errorf("无效重复模式 %q", b.RepeatMode)
		}
		if b.Status == "completed" && b.RepeatMode == domain.RepeatOnce {
			seq.Blocks = append(seq.Blocks, b)
			continue
		}
		slots, err := p.resolve(&b)
		if err != nil {
			return fmt.Errorf("任务块 %d: %w", i+1, err)
		}
		if b.Status == "completed" && b.Kind == domain.SeqBlockDateSchedule {
			seq.Blocks = append(seq.Blocks, b)
			continue
		}
		if baton.IsZero() {
			b.Status = "pending"
			seq.Blocks = append(seq.Blocks, b)
			continue
		}
		start, end, err := window(b, slots, baton)
		if err != nil {
			return err
		}
		b.Status = "pending"
		if !end.IsZero() && !end.After(now) {
			b.Status = "completed"
		} else if !start.After(now) {
			b.Status = "active"
			// Keep the cycle anchored when a delayed tick reaches this block after
			// its final task. A later cursor update must not shift the day/week.
			if b.RepeatMode != domain.RepeatLoop && b.StartDate == "" {
				switch b.Kind {
				case domain.SeqBlockWeekly:
					b.StartDate = start.Format(time.DateOnly)
				case domain.SeqBlockDaily:
					b.StartDate = end.AddDate(0, 0, -1).Format(time.DateOnly)
				}
			}
			info := &domain.ExclusiveWindowInfo{Active: true, BlockID: b.ID, BlockName: b.Name, Kind: string(b.Kind)}
			if !end.IsZero() {
				info.EndsAt = end.UnixMilli()
			}
			p.result.ExclusiveWindow = info
		}
		seq.Blocks = append(seq.Blocks, b)
		if start.Before(from) {
			start = from
		}
		stop := until
		if !end.IsZero() && end.Before(stop) {
			stop = end
		}
		p.appendPoints(b, slots, start, stop, limit)
		if end.IsZero() || end.After(baton) {
			baton = end
		}
	}
	p.result.Sequence = seq
	return nil
}

func (p *projection) appendPoints(b domain.SequenceBlock, slots []task.PlanSlot, from, until time.Time, limit int) {
	for day := midnight(from); day.Before(until); day = day.AddDate(0, 0, 1) {
		if b.Kind == domain.SeqBlockDateSchedule {
			slots = p.dates[b.ID][day.Format(time.DateOnly)]
		}
		for _, s := range slots {
			if limit > 0 && len(p.result.Timeline) >= limit {
				return
			}
			at, ok := slotTime(day, s)
			t := p.tasks[s.TaskID]
			if !ok || at.Before(from) || !at.Before(until) || t.Archived {
				continue
			}
			p.result.Timeline = append(p.result.Timeline, domain.TimelinePoint{
				BlockID: b.ID, BlockName: b.Name, Kind: b.Kind, RepeatMode: b.RepeatMode,
				TaskID: t.ID, TaskName: t.Name, Date: day.Format(time.DateOnly), LocalTime: s.LocalTime, ScheduledAt: at.UnixMilli(),
			})
		}
	}
}

// ExpandActiveSequence uses the same calendar windows as Preview. The full
// (cursor, now] interval is processed, even if it spans several handoffs.
func (e *Engine) ExpandActiveSequence(ctx context.Context, now time.Time) (int, error) {
	var events []map[string]any
	var changed bool
	err := e.st.WithTx(ctx, func(tx *sql.Tx) error {
		seq, err := store.ReadActiveSequence(ctx, tx)
		if err != nil {
			return err
		}
		if len(seq.Blocks) == 0 || seq.LastExpandedAt >= now.UnixMilli() {
			return nil
		}
		p := newProjection(ctx, tx)
		from := time.UnixMilli(seq.LastExpandedAt + 1)
		until := time.UnixMilli(now.UnixMilli() + 1)
		if err := p.project(seq, now, from, until, 0); err != nil {
			return err
		}
		for _, point := range p.result.Timeline {
			status := domain.RunQueued
			var finished any
			if w := p.result.ExclusiveWindow; w != nil && w.Active && w.Kind == "date_schedule" && point.BlockID != w.BlockID {
				// Record suppressed points just like queued runs expired by the coordinator.
				// The unique occurrence key also prevents duplicate warnings on replay.
				status, finished = domain.RunExpired, now.UnixMilli()
			}
			_, raw, hash, err := e.tasks.FreezeTask(p.tasks[point.TaskID])
			if err != nil {
				if status == domain.RunQueued {
					return err
				}
				// A suppressed, invalid task must not block the active calendar.
				raw = "{}"
			}
			id := "run-" + uuid.NewString()
			path := "seq:" + point.BlockID + "/" + point.TaskID
			res, err := tx.ExecContext(ctx, `INSERT INTO run(id,origin,schedule_id,entry_path,scheduled_at,snapshot_json,snapshot_hash,status,available_at,created_at,finished_at)
 VALUES(?,'schedule',NULL,?,?,?,?,?,?,?,?)
 ON CONFLICT(entry_path,scheduled_at) WHERE origin='schedule' AND schedule_id IS NULL AND entry_path IS NOT NULL AND scheduled_at IS NOT NULL DO NOTHING`,
				id, path, point.ScheduledAt, raw, hash, status, now.UnixMilli(), now.UnixMilli(), finished)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 && status == domain.RunQueued {
				events = append(events, map[string]any{"runId": id, "origin": domain.OriginSchedule, "taskName": point.TaskName, "blockId": point.BlockID})
			}
		}
		next := p.result.Sequence
		if err := p.finishBlocks(ctx, tx, &next); err != nil {
			return err
		}
		changed = seq.UpdatedAt != next.UpdatedAt || !slices.EqualFunc(seq.Blocks, next.Blocks, func(a, b domain.SequenceBlock) bool {
			return a.Status == b.Status && a.StartDate == b.StartDate
		})
		return store.AdvanceSequence(ctx, tx, next, now.UnixMilli(), changed)
	})
	if err != nil {
		return 0, err
	}
	if e.pub != nil {
		for _, event := range events {
			e.pub.Publish("run.queued", event)
		}
		if changed {
			e.pub.Publish("sequence.changed", map[string]any{"reason": "handoff"})
		}
	}
	return len(events), nil
}

func validateDateRefs(ctx context.Context, tx *sql.Tx, seq, saved domain.ActiveSequence) error {
	seen := map[string]bool{}
	for _, b := range seq.Blocks {
		if strings.ContainsAny(b.ID, "/\x00") {
			return fmt.Errorf("无效任务块 ID")
		}
		if b.Kind != domain.SeqBlockDateSchedule {
			continue
		}
		if seen[b.RefID] {
			return fmt.Errorf("日期排班重复: %w", ErrDateScheduleConflict)
		}
		seen[b.RefID] = true
		d, err := store.ReadDateScheduleInstance(ctx, tx, b.RefID)
		if err != nil {
			return err
		}
		if d.Consumed && !slices.ContainsFunc(saved.Blocks, func(old domain.SequenceBlock) bool { return old.Kind == b.Kind && old.RefID == b.RefID }) {
			return fmt.Errorf("日期排班已使用: %w", ErrDateScheduleConflict)
		}
	}
	return nil
}

// relay commits only the cycle containing now. Later cycles are preview-only.
func (p *projection) relay(seq domain.ActiveSequence, baton, now, from, until time.Time, limit int) error {
	if seq.RepeatMode != domain.RepeatLoop && seq.RepeatMode != domain.RepeatOnce && seq.RepeatMode != domain.RepeatOnceRemove {
		return fmt.Errorf("无效重复模式")
	}
	slots := map[string][]task.PlanSlot{}
	blocks := slices.Clone(seq.Blocks)
	for i := range blocks {
		b := &blocks[i]
		if b.ID == "" {
			b.ID = "block-" + uuid.NewString()
		}
		if _, ok := slots[b.ID]; ok {
			return fmt.Errorf("任务块 ID 重复")
		}
		b.RepeatMode = seq.RepeatMode
		var err error
		slots[b.ID], err = p.resolve(b)
		if err != nil {
			return err
		}
	}
	p.result.Sequence = seq
	for len(blocks) > 0 {
		anchor := baton
		completed := true
		resume := anchor
		for i := range blocks {
			b := &blocks[i]
			b.Position = i
			if b.Status == "completed" && (b.Kind == domain.SeqBlockDateSchedule && b.EndDate < anchor.Format(time.DateOnly) || seq.RepeatMode == domain.RepeatOnce) {
				continue
			}
			bounded := *b
			bounded.Status = "pending"
			bounded.RepeatMode = domain.RepeatOnce
			if bounded.Kind != domain.SeqBlockDateSchedule {
				bounded.StartDate = ""
				bounded.EndDate = ""
			}
			cycleSlots := slots[b.ID]
			if b.Kind == domain.SeqBlockSingle {
				// Only the first eligible slot receives the baton, even for a composite.
				next := 0
				for i, s := range cycleSlots {
					if at, ok := slotTime(midnight(baton), s); ok && !at.Before(baton) {
						next = i
						break
					}
				}
				cycleSlots = cycleSlots[next : next+1]
			}
			start, end, err := window(bounded, cycleSlots, baton)
			if err != nil {
				return err
			}
			if b.Kind == domain.SeqBlockDaily {
				end = midnight(start).AddDate(0, 0, 1)
			}
			if b.Kind == domain.SeqBlockWeekly && b.Override != nil && len(b.Override.TrimmedWeekdays) > 0 {
				for n := 6; n >= 0; n-- {
					if slices.Contains(b.Override.TrimmedWeekdays, int(start.AddDate(0, 0, n).Weekday())) {
						end = midnight(start).AddDate(0, 0, n+1)
						break
					}
				}
			}
			b.Status = "completed"
			if end.After(now) {
				completed = false
				b.Status = "pending"
				if !start.After(now) {
					b.Status = "active"
					p.result.ExclusiveWindow = &domain.ExclusiveWindowInfo{Active: true, Kind: string(b.Kind), BlockName: b.Name, BlockID: b.ID, EndsAt: end.UnixMilli()}
				}
			} else if !anchor.After(now) && b.Kind == domain.SeqBlockDateSchedule {
				// Consume an expired date_schedule immediately even when sibling blocks are still pending/active.
				p.consumed = append(p.consumed, b.RefID)
			}
			if start.Before(from) {
				start = from
			}
			stop := end
			if stop.After(until) {
				stop = until
			}
			if start.Before(stop) {
				p.appendPoints(*b, cycleSlots, start, stop, limit)
			}
			if end.After(baton) {
				baton = end
			}
			if completed && seq.RepeatMode == domain.RepeatOnce {
				resume = baton
			}
		}
		if !anchor.After(now) {
			seq.UpdatedAt = resume.UnixMilli()
			seq.Blocks = slices.Clone(blocks)
			if completed {
				for _, b := range blocks {
					if b.Kind == domain.SeqBlockDateSchedule {
						p.consumed = append(p.consumed, b.RefID)
					}
				}
				if seq.RepeatMode != domain.RepeatOnce {
					seq.Blocks = []domain.SequenceBlock{}
				}
			}
			p.result.Sequence = seq
		}
		if seq.RepeatMode != domain.RepeatLoop || !baton.Before(until) && !completed {
			break
		}
		blocks = slices.DeleteFunc(blocks, func(b domain.SequenceBlock) bool { return b.Kind == domain.SeqBlockDateSchedule })
		if len(blocks) > 0 && !baton.After(anchor) {
			return fmt.Errorf("序列没有可执行的周期")
		}
	}
	return nil
}

func (e *Engine) CreateDateSchedule(ctx context.Context, d domain.DateScheduleInstance, now time.Time) (domain.DateScheduleInstance, error) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return d, err
	}
	if d.EndDate > now.In(loc).AddDate(0, 0, 90).Format(time.DateOnly) {
		return d, fmt.Errorf("结束日期不能超过今天后 90 天")
	}
	d.Name = cmp.Or(strings.TrimSpace(d.Name), "日期排班")
	d.ID = "dsched-" + uuid.NewString()
	d.Consumed = false
	d.CreatedAt = now.UnixMilli()
	err = e.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := newProjection(ctx, tx).calendar(d); err != nil {
			return err
		}
		return store.SaveDateScheduleTx(ctx, tx, &d)
	})
	return d, err
}

func (p *projection) calendar(d domain.DateScheduleInstance) (map[string][]task.PlanSlot, error) {
	first, err := time.Parse(time.DateOnly, d.StartDate)
	last, e := time.Parse(time.DateOnly, d.EndDate)
	if err != nil || e != nil || last.Before(first) || last.After(first.AddDate(0, 0, 90)) {
		return nil, fmt.Errorf("日期排班范围无效，最多 90 天")
	}
	days := map[string][]task.PlanSlot{}
	// Repeated daily inserts share resolved slots, never the per-date edits.
	dailySlots := make(map[string][]task.PlanSlot)
	for _, entry := range d.Entries {
		start, end := first, last
		kind := entry.Kind
		if entry.Date == "" {
			kind = domain.SeqBlockSingle
		} else {
			start, err = time.Parse(time.DateOnly, entry.Date)
			if err != nil || start.Before(first) || start.After(last) {
				return nil, fmt.Errorf("排班日期无效")
			}
			end = start
			if kind == domain.SeqBlockWeekly {
				end = start.AddDate(0, 0, 6)
				if end.After(last) {
					end = last
				}
				if entry.EndDate != "" {
					end, err = time.Parse(time.DateOnly, entry.EndDate)
					if err != nil || end.Before(start) || end.After(last) {
						return nil, fmt.Errorf("周排班结束日期无效")
					}
				}
			}
		}
		if (kind != domain.SeqBlockSingle && entry.TaskID != "") || (kind != domain.SeqBlockDaily && entry.DailyPlanID != "") || (kind != domain.SeqBlockWeekly && entry.WeeklyPlanID != "") {
			return nil, fmt.Errorf("每条排班只能引用一个相应类型的任务或计划")
		}
		for _, removed := range entry.RemovedDates {
			date, err := time.Parse(time.DateOnly, removed)
			if err != nil || date.Before(start) || date.After(end) {
				return nil, fmt.Errorf("移除日期无效")
			}
		}
		var base []task.PlanSlot
		switch kind {
		case domain.SeqBlockSingle:
			base = []task.PlanSlot{{EntryID: entry.ID, TaskID: entry.TaskID, LocalTime: entry.LocalTime}}
			if entry.Date == "" {
				base[0].Weekday = entry.Weekday
			}
			if err := task.ValidateSlots(base); err != nil {
				return nil, err
			}
		case domain.SeqBlockDaily, domain.SeqBlockWeekly:
			ref := entry.DailyPlanID
			if kind == domain.SeqBlockWeekly {
				ref = entry.WeeklyPlanID
			}
			plan, err := store.ReadPlan(p.ctx, p.tx, ref)
			if err != nil {
				return nil, err
			}
			if string(plan.Kind) != string(kind) {
				return nil, fmt.Errorf("计划类型不匹配")
			}
			base, err = task.ResolvePlanSlots(p.ctx, p.tx, plan)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("排班类型无效")
		}
		for _, s := range base {
			if _, err := p.loadTask(s.TaskID); err != nil {
				return nil, err
			}
		}
		check := func(o *domain.PlanEntryOverride) error {
			if o == nil {
				return nil
			}
			if wd := o.SourceWeekday; wd != nil && (*wd < 0 || *wd > 6) {
				return fmt.Errorf("来源星期无效，应为 0 至 6")
			}
			if id := o.DailyPlanID; id != "" && dailySlots[id] == nil {
				plan, err := store.ReadPlan(p.ctx, p.tx, id)
				if err != nil {
					return err
				}
				if plan.Kind != domain.PlanDaily {
					return fmt.Errorf("单日覆盖只能引用日计划")
				}
				slots, err := task.ResolvePlanSlots(p.ctx, p.tx, plan)
				if err != nil {
					return err
				}
				for i := range slots {
					if _, err := p.loadTask(slots[i].TaskID); err != nil {
						return err
					}
					slots[i].Weekday = nil
				}
				dailySlots[id] = slots
			}
			for _, clock := range o.TimeOverrides {
				if at, err := time.Parse("15:04", clock); err != nil || at.Format("15:04") != clock {
					return fmt.Errorf("时间格式应为 HH:MM")
				}
			}
			for _, wd := range o.TrimmedWeekdays {
				if wd < 0 || wd > 6 {
					return fmt.Errorf("星期无效")
				}
			}
			for _, group := range [][]domain.InsertedTaskSlot{o.InsertedTasks, o.CompositeTasks} {
				for _, s := range group {
					if _, err := p.loadTask(s.TaskID); err != nil {
						return err
					}
					if err := task.ValidateSlots([]task.PlanSlot{{TaskID: s.TaskID, LocalTime: s.LocalTime}}); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := check(entry.Override); err != nil {
			return nil, err
		}
		for date, o := range entry.DayOverrides {
			day, err := time.Parse(time.DateOnly, date)
			if err != nil || day.Before(start) || day.After(end) {
				return nil, fmt.Errorf("单日覆盖日期无效")
			}
			if err := check(&o); err != nil {
				return nil, err
			}
		}
		for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
			date, wd := day.Format(time.DateOnly), int(day.Weekday())
			if slices.Contains(entry.RemovedDates, date) {
				continue
			}
			local := entry.DayOverrides[date]
			var slots []task.PlanSlot
			if !local.ReplaceBase {
				targetWd := wd
				if local.SourceWeekday != nil {
					targetWd = *local.SourceWeekday
				}
				for _, s := range base {
					if s.Weekday == nil || *s.Weekday == targetWd {
						s.Weekday = nil
						slots = append(slots, s)
					}
				}
			}
			slots = append(slots, dailySlots[local.DailyPlanID]...)
			for _, o := range []*domain.PlanEntryOverride{entry.Override, &local} {
				if o == nil {
					continue
				}
				if len(o.TrimmedWeekdays) > 0 && !slices.Contains(o.TrimmedWeekdays, wd) {
					slots = nil
					break
				}
				if len(o.RemovedSlotIDs) > 0 {
					slots = slices.DeleteFunc(slots, func(s task.PlanSlot) bool { return slices.Contains(o.RemovedSlotIDs, s.EntryID) })
				}
				for i, s := range slots {
					if v, ok := o.TimeOverrides[s.EntryID]; ok {
						slots[i].LocalTime = v
					}
				}
				for _, group := range [][]domain.InsertedTaskSlot{o.InsertedTasks, o.CompositeTasks} {
					for _, s := range group {
						slots = append(slots, task.PlanSlot{EntryID: s.ID, TaskID: s.TaskID, LocalTime: s.LocalTime, Inserted: true})
					}
				}
			}
			if len(slots) > 0 {
				days[date] = append(days[date], slots...)
			}
		}
	}
	if len(days) == 0 {
		return nil, fmt.Errorf("至少需要一条有效排班项")
	}
	for cur := first; !cur.After(last); cur = cur.AddDate(0, 0, 1) {
		day := cur.Format(time.DateOnly)
		slots := days[day]
		if err := task.ValidateSlots(slots); err != nil {
			return nil, fmt.Errorf("%s: %w", day, err)
		}
		slices.SortFunc(slots, func(a, b task.PlanSlot) int { return cmp.Compare(a.LocalTime, b.LocalTime) })
	}
	return days, nil
}
