package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

func TestExpander_WeeklyInheritsDailyAndDeduplicates(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	taskSvc := task.NewService(st, reg, task.NewCompiler(reg))
	ctx := context.Background()
	if err := taskSvc.SeedDefaults(ctx); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	// Create a second SingleTask for Monday Annihilation
	annTask, err := taskSvc.CreateSingleTask(ctx, domain.SingleTask{
		ID:     "task-annihilation",
		Name:   "每周剿灭",
		Mode:   domain.TaskModeVisual,
		Visual: task.DefaultBilibiliDailyPayload(),
	})
	if err != nil {
		t.Fatalf("CreateSingleTask: %v", err)
	}

	loc, _ := time.LoadLocation("Asia/Shanghai")
	// Monday 2026-12-14 07:00 CST (before 07:30 daily entry and 08:00 weekly single-task entry)
	tBefore := time.Date(2026, 12, 14, 7, 0, 0, 0, loc)
	mon := int(time.Monday) // 1

	_, err = taskSvc.SavePlan(ctx, domain.Plan{
		ID:   "plan-weekly-mix",
		Kind: domain.PlanWeekly,
		Name: "周一混合周计划",
		Entries: []domain.PlanEntry{
			{ID: "we-daily", Weekday: &mon, DailyPlanID: "plan-daily-default"}, // inherits 01:30, 07:30, 19:30
			{ID: "we-ann", Weekday: &mon, TaskID: annTask.ID, LocalTime: "08:00"},
		},
	}, &domain.Schedule{
		ID:             "sched-weekly-mix",
		Enabled:        true,
		Timezone:       "Asia/Shanghai",
		CatchupSec:     7200,
		LastExpandedAt: tBefore.UTC().UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SavePlan: %v", err)
	}
	// Reset last_expanded_at to tBefore explicitly (SavePlan resets to time.Now()).
	if err := st.AdvanceScheduleExpandedAt(ctx, "sched-weekly-mix", tBefore.UTC().UnixMilli()); err != nil {
		t.Fatalf("AdvanceScheduleExpandedAt: %v", err)
	}

	exp := NewExpander(st, taskSvc, nil)

	// At 08:15 CST: should fire BOTH 07:30 (inherited from daily) AND 08:00 (direct weekly task) = 2 runs.
	// Note plan-daily-default's own schedule is disabled, so no duplicate daily firing!
	tCheck := time.Date(2026, 12, 14, 8, 15, 0, 0, loc)
	n1, err := exp.ExpandAll(ctx, tCheck)
	if err != nil {
		t.Fatalf("ExpandAll #1: %v", err)
	}
	if n1 != 2 {
		t.Fatalf("expected 2 runs (07:30 inherited daily + 08:00 direct weekly), got %d", n1)
	}

	// Rewind cursor artificially to simulate crash/concurrent timer -> UNIQUE index MUST prevent duplicates!
	_ = st.AdvanceScheduleExpandedAt(ctx, "sched-weekly-mix", tBefore.UTC().UnixMilli())
	n2, err := exp.ExpandAll(ctx, tCheck)
	if err != nil {
		t.Fatalf("ExpandAll #2: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("expected 0 duplicate runs on repeated expansion, got %d", n2)
	}
}

func TestWeeklyScheduleExpandsFrozenOverrides(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	mon := 1
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	_, err = svc.SavePlan(ctx, domain.Plan{Kind: "weekly", Name: "week", Entries: []domain.PlanEntry{
		{ID: "nested", Weekday: &mon, DailyPlanID: "plan-daily-default", Override: &domain.PlanEntryOverride{
			TimeOverrides:  map[string]string{"entry-daily-0730": "08:15"},
			RemovedSlotIDs: []string{"entry-daily-0130"},
			InsertedTasks:  []domain.InsertedTaskSlot{{ID: "added", TaskID: "task-bili-daily", LocalTime: "09:00"}},
		}},
	}}, &domain.Schedule{ID: "weekly", Enabled: true, Timezone: "UTC", CatchupSec: 12 * 3600})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePlan(ctx, "plan-daily-default"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteOrArchiveSingleTask(ctx, "task-bili-daily", false); err != nil {
		t.Fatal(err)
	}
	if err := st.AdvanceScheduleExpandedAt(ctx, "weekly", start.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if n, err := NewExpander(st, svc, nil).ExpandAll(ctx, start.Add(10*time.Hour)); err != nil || n != 2 {
		t.Fatalf("expanded %d runs: %v", n, err)
	}
	var first, last int64
	if err := st.DB().QueryRow("SELECT min(scheduled_at),max(scheduled_at) FROM run").Scan(&first, &last); err != nil || first != start.Add(495*time.Minute).UnixMilli() || last != start.Add(9*time.Hour).UnixMilli() {
		t.Fatalf("times %d/%d: %v", first, last, err)
	}
}
