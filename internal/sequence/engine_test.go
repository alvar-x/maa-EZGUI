package sequence

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

func testEngine(t *testing.T) *Engine {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	return NewEngine(st, svc, nil)
}

func single(id, clock string, mode domain.RepeatMode) domain.SequenceBlock {
	return domain.SequenceBlock{Kind: domain.SeqBlockSingle, RefID: "task-bili-daily", ID: id, LocalTime: clock, RepeatMode: mode}
}

func TestSequentialPreviewExpansionAndRemoval(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 5, 7, 45, 0, 0, time.UTC)
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{
		single("a", "08:00", domain.RepeatOnceRemove),
		single("b", "08:01", domain.RepeatOnce),
		single("c", "08:02", domain.RepeatLoop),
		single("d", "08:03", domain.RepeatOnce),
	}}
	draft, err := e.Preview(ctx, seq, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(draft.Timeline) != 9 || seq.Blocks[0].Status != "" {
		t.Fatalf("draft: %+v", draft)
	}
	for i, point := range draft.Timeline {
		if point.BlockID != []string{"a", "b", "c"}[min(i, 2)] || i > 0 && point.ScheduledAt <= draft.Timeline[i-1].ScheduledAt {
			t.Fatalf("unexpected order: %+v", draft.Timeline)
		}
	}
	applied, err := e.Apply(ctx, seq, 1, now)
	if err != nil || applied.Sequence.Revision != 2 || applied.ExclusiveWindow.BlockID != "a" {
		t.Fatalf("apply: %+v %v", applied, err)
	}
	if _, err := e.Apply(ctx, seq, 1, now); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.Add(16*time.Minute+time.Second)); err != nil || n != 2 {
		t.Fatalf("first expansion: %d %v", n, err)
	}
	after, err := e.st.GetActiveSequence(ctx)
	if err != nil || len(after.Blocks) != 3 || after.Blocks[0].ID != "b" || after.Blocks[0].Status != "completed" || after.Blocks[1].Status != "active" || after.Blocks[2].Status != "pending" {
		t.Fatalf("handoff: %+v %v", after, err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("loop: %d %v", n, err)
	}
	if _, err := e.st.DB().Exec("UPDATE active_sequence SET last_expanded_at=?", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("replay: %d %v", n, err)
	}
	var count int
	if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM run WHERE origin='schedule' AND schedule_id IS NULL AND entry_path LIKE 'seq:%/%' AND snapshot_hash!=''`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("queued: %d %v", count, err)
	}
}

func TestSequenceAtomicRollback(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{single("first", "08:00", domain.RepeatOnceRemove), single("second", "09:00", domain.RepeatLoop)}}
	if _, err := e.Apply(ctx, seq, 1, now); err != nil {
		t.Fatal(err)
	}
	before, err := e.st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`CREATE TRIGGER fail_later BEFORE INSERT ON run WHEN NEW.entry_path LIKE 'seq:second/%' BEGIN SELECT RAISE(ABORT,'forced failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ExpandActiveSequence(ctx, now.Add(3*time.Hour)); err == nil {
		t.Fatal("expected rollback")
	}
	after, err := e.st.GetActiveSequence(ctx)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("cursor/blocks changed: %+v %v", after, err)
	}
	if n, err := e.st.CountQueuedRuns(ctx); err != nil || n != 0 {
		t.Fatalf("partial commit: %d %v", n, err)
	}
	seq.Blocks[1].ID = seq.Blocks[0].ID
	if _, err := e.st.SaveActiveSequence(ctx, seq, before.Revision); err == nil {
		t.Fatal("expected duplicate block error")
	}
	after, err = e.st.GetActiveSequence(ctx)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("failed replacement changed sequence: %+v %v", after, err)
	}
}

func TestWeeklyHybridAndDailyBaton(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	mon := 1
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	w, err := e.tasks.SavePlan(ctx, domain.Plan{Kind: domain.PlanWeekly, Name: "hybrid", Entries: []domain.PlanEntry{{
		Weekday: &mon, DailyPlanID: "plan-daily-default", Override: &domain.PlanEntryOverride{InsertedTasks: []domain.InsertedTaskSlot{{TaskID: "task-bili-daily", LocalTime: "08:00"}}},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{
		{Kind: domain.SeqBlockWeekly, RefID: w.Plan.ID, RepeatMode: domain.RepeatOnce},
		{Kind: domain.SeqBlockDaily, RefID: "plan-daily-default", RepeatMode: domain.RepeatOnceRemove},
		single("last", "13:00", domain.RepeatLoop),
	}}
	applied, err := e.Apply(ctx, seq, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Timeline) != 4 || applied.Timeline[2].LocalTime != "08:00" || applied.Sequence.Blocks[0].ColorRatio != 0.25 || applied.ExclusiveWindow.EndsAt != now.AddDate(0, 0, 7).UnixMilli() {
		t.Fatalf("preview: %+v", applied)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.AddDate(0, 0, 7).Add(22*time.Hour)); err != nil || n != 7 {
		t.Fatalf("weekly + daily: %d %v", n, err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.AddDate(0, 0, 8).Add(14*time.Hour)); err != nil || n != 1 {
		t.Fatalf("next loop: %d %v", n, err)
	}
	after, err := e.st.GetActiveSequence(ctx)
	if err != nil || len(after.Blocks) != 2 || after.Blocks[1].ID != "last" {
		t.Fatalf("after: %+v %v", after, err)
	}
}

func TestDateInstanceAndBlockLimit(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	instance := store.DateScheduleInstance{ID: "date", Name: "date", StartDate: "2026-01-02", EndDate: "2026-01-03", Entries: []domain.DateScheduleEntry{{TaskID: "task-bili-daily", LocalTime: "08:00"}}}
	if err := e.st.SaveDateScheduleInstance(ctx, &instance); err != nil {
		t.Fatal(err)
	}
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{{Kind: domain.SeqBlockDateSchedule, RefID: "date", RepeatMode: domain.RepeatOnceRemove}, single("tail", "09:00", domain.RepeatLoop)}}
	e.MaxBlocks = 1
	if _, err := e.Preview(ctx, seq, now); err == nil {
		t.Fatal("limit ignored")
	}
	e.MaxBlocks = 2
	p, err := e.Apply(ctx, seq, 1, now)
	if err != nil || p.ExclusiveWindow != nil || len(p.Timeline) != 6 || p.Timeline[2].Date != "2026-01-04" {
		t.Fatalf("preview: %+v %v", p, err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.AddDate(0, 0, 3)); err != nil || n != 2 {
		t.Fatalf("expand: %d %v", n, err)
	}
	d, err := e.st.GetDateScheduleInstance(ctx, "date")
	if err != nil || !d.Consumed {
		t.Fatalf("instance: %+v %v", d, err)
	}
}

func TestApplyUsesServerCompletionOnlyForUnchangedBlocks(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)
	b := single("one", "08:00", domain.RepeatOnce)
	b.Status = "completed"
	draft := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{b}}
	preview, err := e.Preview(ctx, draft, now)
	if err != nil || len(preview.Timeline) != 1 || draft.Blocks[0].Status != "completed" {
		t.Fatalf("untrusted preview or mutated input: %+v %v", preview, err)
	}
	applied, err := e.Apply(ctx, draft, 1, now)
	if err != nil || len(applied.Timeline) != 1 || applied.Sequence.Blocks[0].Status != "active" {
		t.Fatalf("forged status suppressed new block: %+v %v", applied, err)
	}
	now = now.Add(2 * time.Hour)
	if n, err := e.ExpandActiveSequence(ctx, now); err != nil || n != 1 {
		t.Fatalf("first expansion: %d %v", n, err)
	}
	saved, err := e.st.GetActiveSequence(ctx)
	if err != nil || saved.Blocks[0].Status != "completed" {
		t.Fatalf("missing completion: %+v %v", saved, err)
	}
	saved.Blocks[0].Status = "pending"
	unchanged, err := e.Apply(ctx, saved, saved.Revision, now)
	if err != nil || len(unchanged.Timeline) != 0 || unchanged.Sequence.Blocks[0].Status != "completed" {
		t.Fatalf("unchanged completion lost: %+v %v", unchanged, err)
	}
	edited := unchanged.Sequence
	edited.Blocks[0].LocalTime = "10:00"
	res, err := e.Apply(ctx, edited, edited.Revision, now)
	if err != nil || len(res.Timeline) != 1 || res.Timeline[0].LocalTime != "10:00" || res.Sequence.Blocks[0].Status != "active" {
		t.Fatalf("edited block suppressed: %+v %v", res, err)
	}
	edited.Blocks[0].RefID = "missing"
	if _, err := e.Apply(ctx, edited, res.Sequence.Revision, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("forged status skipped reference validation: %v", err)
	}
}

func TestDateCompletionConsumesInstance(t *testing.T) {
	for _, mode := range []domain.RepeatMode{domain.RepeatOnce, domain.RepeatOnceRemove} {
		for _, when := range []string{"tick", "expired"} {
			t.Run(string(mode)+"/"+when, func(t *testing.T) {
				e := testEngine(t)
				ctx := t.Context()
				d := store.DateScheduleInstance{ID: "date", Name: "date", StartDate: "2026-01-01", EndDate: "2026-01-01", Entries: []domain.DateScheduleEntry{{TaskID: "task-bili-daily", LocalTime: "08:00"}}}
				if err := e.st.SaveDateScheduleInstance(ctx, &d); err != nil {
					t.Fatal(err)
				}
				start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
				end := start.AddDate(0, 0, 1)
				if when == "expired" {
					start = end
				}
				seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{{Kind: domain.SeqBlockDateSchedule, RefID: d.ID, RepeatMode: mode}}}
				if _, err := e.Apply(ctx, seq, 1, start); err != nil {
					t.Fatal(err)
				}
				if when == "tick" {
					before, err := e.st.GetDateScheduleInstance(ctx, d.ID)
					if err != nil || before.Consumed {
						t.Fatalf("premature consumption: %+v %v", before, err)
					}
					if n, err := e.ExpandActiveSequence(ctx, end); err != nil || n != 1 {
						t.Fatalf("expansion: %d %v", n, err)
					}
				}
				got, err := e.st.GetDateScheduleInstance(ctx, d.ID)
				if err != nil || !got.Consumed {
					t.Fatalf("missing consumption: %+v %v", got, err)
				}
				// A later refresh of the same instance must not make it runnable again.
				if err := e.st.SaveDateScheduleInstance(ctx, &d); err != nil {
					t.Fatal(err)
				}
				got, err = e.st.GetDateScheduleInstance(ctx, d.ID)
				if err != nil || !got.Consumed {
					t.Fatalf("refresh cleared consumption: %+v %v", got, err)
				}
				saved, err := e.st.GetActiveSequence(ctx)
				if err != nil || (mode == domain.RepeatOnceRemove && len(saved.Blocks) != 0) ||
					(mode == domain.RepeatOnce && (len(saved.Blocks) != 1 || saved.Blocks[0].Status != "completed")) {
					t.Fatalf("unexpected lifecycle: %+v %v", saved, err)
				}
			})
		}
	}
}

func TestExplicitRelay(t *testing.T) {
	for _, mode := range []domain.RepeatMode{domain.RepeatLoop, domain.RepeatOnce, domain.RepeatOnceRemove} {
		t.Run(string(mode), func(t *testing.T) {
			e := testEngine(t)
			ctx := t.Context()
			now := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC)
			seq := domain.ActiveSequence{Timezone: "UTC", RepeatMode: mode, Blocks: []domain.SequenceBlock{single("a", "08:00", domain.RepeatLoop), single("b", "09:00", domain.RepeatOnceRemove)}}
			got, err := e.Apply(ctx, seq, 1, now)
			count := 2
			if mode == domain.RepeatLoop {
				count = 14
			}
			if err != nil || len(got.Timeline) != count {
				t.Fatalf("%+v %v", got, err)
			}
			for i, want := range []int{1, 1, 0} {
				if i == 2 && mode == domain.RepeatLoop {
					want = 4
				}
				if n, err := e.ExpandActiveSequence(ctx, now.Add([]time.Duration{90 * time.Minute, 3 * time.Hour, 51 * time.Hour}[i])); err != nil || n != want {
					t.Fatalf("tick %d: %d %v", i, n, err)
				}
			}
			saved, err := e.st.GetActiveSequence(ctx)
			if err != nil || mode == domain.RepeatOnceRemove && len(saved.Blocks) != 0 || mode == domain.RepeatOnce && saved.Blocks[1].Status != "completed" || mode == domain.RepeatLoop && saved.Blocks[0].Status != "active" {
				t.Fatalf("%+v %v", saved, err)
			}
		})
	}
}

func TestCalendarOverridesConflictAndConsumption(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	mon, tue := 1, 2
	weekly, err := e.tasks.SavePlan(ctx, domain.Plan{Name: "week", Kind: domain.PlanWeekly, Entries: []domain.PlanEntry{
		{Weekday: &mon, DailyPlanID: "plan-daily-default"}, {Weekday: &tue, TaskID: "task-bili-daily", LocalTime: "06:00"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	daily, err := e.st.GetPlan(ctx, weekly.Plan.Entries[0].DailyPlanID)
	if err != nil {
		t.Fatal(err)
	}
	date := now.Format(time.DateOnly)
	ov := domain.PlanEntryOverride{TimeOverrides: map[string]string{daily.Entries[0].ID: "05:00"}, InsertedTasks: []domain.InsertedTaskSlot{{TaskID: "task-bili-daily", LocalTime: "13:00"}}}
	d := domain.DateScheduleInstance{StartDate: date, EndDate: "2026-01-07", Entries: []domain.DateScheduleEntry{
		{Date: date, Kind: "weekly", WeeklyPlanID: weekly.Plan.ID, DayOverrides: map[string]domain.PlanEntryOverride{date: ov}, RemovedDates: []string{"2026-01-06"}},
		{Date: "2026-01-07", Kind: "single", TaskID: "task-bili-daily", LocalTime: "05:00"},
	}}
	conflict := d
	conflict.Entries = append(conflict.Entries, domain.DateScheduleEntry{Date: date, Kind: "single", TaskID: "task-bili-daily", LocalTime: "05:00"})
	if _, err := e.CreateDateSchedule(ctx, conflict, now); err == nil || !strings.Contains(err.Error(), "建议") {
		t.Fatal(err)
	}
	d, err = e.CreateDateSchedule(ctx, d, now)
	if err != nil || d.Name != "日期排班" {
		t.Fatal(d, err)
	}
	block := domain.SequenceBlock{Kind: "date_schedule", ID: "calendar", RefID: d.ID}
	seq := domain.ActiveSequence{Timezone: "UTC", RepeatMode: "loop", Blocks: []domain.SequenceBlock{block, single("after", "09:00", "loop")}}
	result, err := e.Apply(ctx, seq, 1, now)
	if err != nil || result.Timeline[0].LocalTime != "05:00" || result.Timeline[4].Date != "2026-01-07" || result.Timeline[5].Date != "2026-01-08" {
		t.Fatal(result, err)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.Add(83*time.Hour)); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	saved, err := e.st.GetActiveSequence(ctx)
	if err != nil || len(saved.Blocks) != 1 || saved.Blocks[0].ID != "after" {
		t.Fatal(saved, err)
	}
	if _, err := e.Apply(ctx, seq, saved.Revision, now.Add(84*time.Hour)); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
}

func TestDateScheduleImmediateConsumptionDuringSiblingBlock(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	d, err := e.CreateDateSchedule(ctx, domain.DateScheduleInstance{
		Name:      "one-day",
		StartDate: "2026-02-01",
		EndDate:   "2026-02-01",
		Entries:   []domain.DateScheduleEntry{{ID: "e1", Date: "2026-02-01", Kind: domain.SeqBlockSingle, TaskID: "task-bili-daily", LocalTime: "08:00"}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	seq := domain.ActiveSequence{
		Timezone:   "UTC",
		RepeatMode: domain.RepeatLoop,
		Blocks: []domain.SequenceBlock{
			{ID: "cal", Kind: domain.SeqBlockDateSchedule, RefID: d.ID},
			{ID: "after", Kind: domain.SeqBlockDaily, RefID: "plan-daily-default"},
		},
	}
	applied, err := e.Apply(ctx, seq, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	// Advance past cal (2026-02-01) into mid-day of sibling block (2026-02-02 10:00) before full cycle finishes.
	if _, err := e.ExpandActiveSequence(ctx, now.Add(34*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.GetDateScheduleInstance(ctx, d.ID)
	if err != nil || !got.Consumed {
		t.Fatalf("expected date_schedule consumed immediately after its window ended: %+v %v", got, err)
	}
	// Removing cal then attempting to re-add it must fail with ErrDateScheduleConflict.
	saved, err := e.st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	removeOnly := saved
	removeOnly.Blocks = []domain.SequenceBlock{applied.Sequence.Blocks[1]}
	res, err := e.Apply(ctx, removeOnly, saved.Revision, now.Add(35*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	readd := res.Sequence
	readd.Blocks = append(readd.Blocks, domain.SequenceBlock{ID: "cal2", Kind: domain.SeqBlockDateSchedule, RefID: d.ID})
	if _, err := e.Apply(ctx, readd, res.Sequence.Revision, now.Add(36*time.Hour)); !errors.Is(err, ErrDateScheduleConflict) {
		t.Fatalf("expected ErrDateScheduleConflict on reusing consumed date schedule, got %v", err)
	}
}

func TestExtendedCalendarWeeklyDays(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	sun, mon, tue := 0, 1, 2
	const taskID = "task-bili-daily"
	weekly, err := e.tasks.SavePlan(ctx, domain.Plan{Name: "weekly", Kind: domain.PlanWeekly, Entries: []domain.PlanEntry{
		{Weekday: &sun, TaskID: taskID, LocalTime: "07:00"},
		{Weekday: &mon, TaskID: taskID, LocalTime: "08:00"},
		{Weekday: &tue, TaskID: taskID, LocalTime: "09:00"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	daily, err := e.tasks.SavePlan(ctx, domain.Plan{Name: "extra day", Kind: domain.PlanDaily, Entries: []domain.PlanEntry{
		{TaskID: taskID, LocalTime: "10:00"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	extra := []domain.InsertedTaskSlot{{ID: "extra", TaskID: taskID, LocalTime: "12:00"}}
	overrides := map[string]domain.PlanEntryOverride{
		"2026-01-06": {ReplaceBase: true, DailyPlanID: daily.Plan.ID, TimeOverrides: map[string]string{daily.Plan.Entries[0].ID: "10:30"}, InsertedTasks: extra},
		"2026-01-07": {SourceWeekday: &tue},
		"2026-01-11": {ReplaceBase: true, InsertedTasks: extra},
		"2026-01-12": {SourceWeekday: &sun, InsertedTasks: extra},
		"2026-01-13": {SourceWeekday: &mon, DailyPlanID: daily.Plan.ID},
		"2026-01-14": {SourceWeekday: &tue},
	}
	d := domain.DateScheduleInstance{StartDate: "2026-01-05", EndDate: "2026-01-14", Entries: []domain.DateScheduleEntry{{
		Date: "2026-01-05", EndDate: "2026-01-14", Kind: domain.SeqBlockWeekly, WeeklyPlanID: weekly.Plan.ID, DayOverrides: overrides,
	}}}
	for _, wd := range []int{-1, 7} {
		overrides[d.StartDate] = domain.PlanEntryOverride{SourceWeekday: &wd}
		if _, err := e.CreateDateSchedule(ctx, d, now); err == nil || !strings.Contains(err.Error(), "来源星期") {
			t.Fatalf("source weekday %d: %v", wd, err)
		}
	}
	overrides[d.StartDate] = domain.PlanEntryOverride{DailyPlanID: weekly.Plan.ID}
	if _, err := e.CreateDateSchedule(ctx, d, now); err == nil || !strings.Contains(err.Error(), "日计划") {
		t.Fatalf("weekly reference accepted as daily: %v", err)
	}
	overrides[d.StartDate] = domain.PlanEntryOverride{DailyPlanID: "missing"}
	if _, err := e.CreateDateSchedule(ctx, d, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing daily plan: %v", err)
	}
	delete(overrides, d.StartDate)
	d, err = e.CreateDateSchedule(ctx, d, now)
	if err != nil {
		t.Fatal(err)
	}
	seq := domain.ActiveSequence{Timezone: "UTC", RepeatMode: domain.RepeatOnce, Blocks: []domain.SequenceBlock{
		{ID: "cal", Kind: domain.SeqBlockDateSchedule, RefID: d.ID},
	}}
	check := func(result Result, err error, want []string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, point := range result.Timeline {
			got = append(got, point.Date+" "+point.LocalTime)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("timeline = %v, want %v", got, want)
		}
	}
	// The sequence preview is a rolling seven-day window, even for longer schedules.
	first := []string{"2026-01-05 08:00", "2026-01-06 10:30", "2026-01-06 12:00", "2026-01-07 09:00", "2026-01-11 12:00"}
	tail := []string{"2026-01-12 07:00", "2026-01-12 12:00", "2026-01-13 08:00", "2026-01-13 10:00", "2026-01-14 09:00"}
	draft, err := e.Draft(ctx, seq, now)
	check(draft, err, first)
	applied, err := e.Apply(ctx, seq, 1, now)
	check(applied, err, first)
	later, err := e.Draft(ctx, seq, now.AddDate(0, 0, 7))
	check(later, err, tail)
	if n, err := e.ExpandActiveSequence(ctx, now.AddDate(0, 0, 10)); err != nil || n != len(first)+len(tail) {
		t.Fatalf("full expansion: %d %v", n, err)
	}
}

func TestDateScheduleReplaceBase(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	const monday, tuesday = "2026-01-05", "2026-01-06"
	daily, err := e.st.GetPlan(ctx, "plan-daily-default")
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, entry domain.DateScheduleEntry, end string, want []string) {
		t.Helper()
		d, err := e.CreateDateSchedule(ctx, domain.DateScheduleInstance{
			StartDate: monday, EndDate: end, Entries: []domain.DateScheduleEntry{entry},
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		result, err := e.Draft(ctx, domain.ActiveSequence{Timezone: "UTC", RepeatMode: domain.RepeatOnce, Blocks: []domain.SequenceBlock{
			{ID: "cal", Kind: domain.SeqBlockDateSchedule, RefID: d.ID},
		}}, now)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, point := range result.Timeline {
			got = append(got, point.Date+" "+point.LocalTime)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("timeline = %v, want %v", got, want)
		}
	}
	t.Run("daily subset leaves template intact", func(t *testing.T) {
		var kept []domain.InsertedTaskSlot
		for _, slot := range daily.Entries[1:] {
			kept = append(kept, domain.InsertedTaskSlot{ID: slot.ID, TaskID: slot.TaskID, LocalTime: slot.LocalTime})
		}
		check(t, domain.DateScheduleEntry{Date: monday, Kind: domain.SeqBlockDaily, DailyPlanID: daily.ID,
			DayOverrides: map[string]domain.PlanEntryOverride{monday: {ReplaceBase: true, InsertedTasks: kept}},
		}, monday, []string{monday + " 07:30", monday + " 19:30"})
		got, err := e.st.GetPlan(ctx, daily.ID)
		if err != nil || !reflect.DeepEqual(got, daily) {
			t.Fatalf("template changed: %+v, %v", got, err)
		}
	})
	t.Run("weekly rest day", func(t *testing.T) {
		mon, tue := 1, 2
		week, err := e.tasks.SavePlan(ctx, domain.Plan{Name: "week", Kind: domain.PlanWeekly, Entries: []domain.PlanEntry{
			{Weekday: &mon, DailyPlanID: daily.ID},
			{Weekday: &tue, TaskID: "task-bili-daily", LocalTime: "09:00"},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		check(t, domain.DateScheduleEntry{Date: monday, EndDate: tuesday, Kind: domain.SeqBlockWeekly, WeeklyPlanID: week.Plan.ID,
			DayOverrides: map[string]domain.PlanEntryOverride{monday: {ReplaceBase: true}},
		}, tuesday, []string{tuesday + " 09:00"})
	})
}

func TestSequenceBlockDailyOverridePreservesRemovedTweakedAndInsertedSlots(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	daily, err := e.st.GetPlan(ctx, "plan-daily-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	// Remove first slot (01:30), tweak second slot (07:30 -> 08:15), keep third (19:30), insert 12:00
	seq := domain.ActiveSequence{
		Timezone:   "UTC",
		RepeatMode: domain.RepeatOnce,
		Blocks: []domain.SequenceBlock{{
			ID:         "blk-mod-daily",
			Kind:       domain.SeqBlockDaily,
			RefID:      daily.ID,
			RepeatMode: domain.RepeatOnce,
			Override: &domain.PlanEntryOverride{
				RemovedSlotIDs: []string{daily.Entries[0].ID},
				TimeOverrides:  map[string]string{daily.Entries[1].ID: "08:15"},
				InsertedTasks:  []domain.InsertedTaskSlot{{ID: "ins-1", TaskID: "task-bili-daily", LocalTime: "12:00"}},
			},
		}},
	}
	res, err := e.Draft(ctx, seq, now)
	if err != nil {
		t.Fatalf("Draft failed: %v", err)
	}
	var got []string
	for _, pt := range res.Timeline {
		got = append(got, pt.LocalTime)
	}
	want := []string{"08:15", "12:00", "19:30"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("timeline = %v, want %v", got, want)
	}
}

func TestExclusiveDateSuppressedOccurrence(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d := store.DateScheduleInstance{ID: "date", Name: "date", StartDate: "2026-01-02", EndDate: "2026-01-03", Entries: []domain.DateScheduleEntry{{TaskID: "task-bili-daily", LocalTime: "08:00"}}}
	if err := e.st.SaveDateScheduleInstance(ctx, &d); err != nil {
		t.Fatal(err)
	}
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{single("prev", "07:00", domain.RepeatOnce), {ID: "date", Kind: domain.SeqBlockDateSchedule, RefID: d.ID, RepeatMode: domain.RepeatOnceRemove}}}
	if _, err := e.Apply(ctx, seq, 1, now); err != nil {
		t.Fatal(err)
	}
	tick := now.Add(33 * time.Hour)
	for _, want := range []int{1, 0} {
		if n, err := e.ExpandActiveSequence(ctx, tick); err != nil || n != want {
			t.Fatalf("%d %v", n, err)
		}
	}
	var count int
	if err := e.st.DB().QueryRow("SELECT count(*) FROM run WHERE status='expired' AND finished_at=? AND entry_path LIKE 'seq:prev/%'", tick.UnixMilli()).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestActiveWindowDoesNotRewindToStartDate(t *testing.T) {
	baton := time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC)
	for kind, days := range map[domain.SequenceBlockKind]int{domain.SeqBlockDaily: 1, domain.SeqBlockWeekly: 7} {
		block := domain.SequenceBlock{Kind: kind, RepeatMode: domain.RepeatOnce, Status: "active", StartDate: "2026-03-01"}
		start, end, err := window(block, []task.PlanSlot{{LocalTime: "12:00"}}, baton)
		if err != nil || !start.Equal(baton) || !end.Equal(midnight(baton).AddDate(0, 0, days)) {
			t.Errorf("%s: start %v end %v err %v", kind, start, end, err)
		}
	}
}
