package sequence

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestSnapshotsSurviveChangesAndDeletionThroughExecution(t *testing.T) {
	e := testEngine(t)
	ctx := t.Context()
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	const monday, tuesday, wednesday = "2026-01-05", "2026-01-06", "2026-01-07"
	const taskID = "task-bili-daily"
	readPlan := func(id string) domain.Plan {
		t.Helper()
		p, err := e.st.GetPlan(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	daily := readPlan("plan-daily-default")
	base := daily.Entries
	if base[0].TaskID == taskID || base[1].TaskID != base[0].TaskID || base[2].TaskID != base[0].TaskID {
		t.Fatalf("seed did not share one frozen task: %+v", base)
	}
	classes, err := e.st.ListSingleTasks(ctx, true)
	if err != nil || len(classes) != 1 || classes[0].RefPlanCount != 0 {
		t.Fatalf("classes: %+v %v", classes, err)
	}
	mon := 1
	dayEdit := func(clock string) *domain.PlanEntryOverride {
		return &domain.PlanEntryOverride{TimeOverrides: map[string]string{base[1].ID: clock}, RemovedSlotIDs: []string{base[0].ID}}
	}
	weeklyEdit := dayEdit("08:15")
	weeklyEdit.InsertedTasks = []domain.InsertedTaskSlot{{TaskID: taskID, LocalTime: "12:00"}}
	week, err := e.tasks.SavePlan(ctx, domain.Plan{Name: "week", Kind: "weekly", Entries: []domain.PlanEntry{
		{ID: "inherit", Weekday: &mon, DailyPlanID: daily.ID, Override: weeklyEdit},
		{ID: "direct", Weekday: &mon, TaskID: taskID, LocalTime: "09:00", Override: &domain.PlanEntryOverride{CompositeTasks: []domain.InsertedTaskSlot{{ID: "extra", TaskID: taskID, LocalTime: "16:00"}}}},
		{ID: "remove", Weekday: &mon, TaskID: taskID, LocalTime: "18:00"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	nested := readPlan(week.Plan.Entries[0].DailyPlanID)
	o := week.Plan.Entries[0].Override
	if !nested.Ephemeral || nested.Entries[0].ID == base[0].ID || o.TimeOverrides[nested.Entries[1].ID] != "08:15" || o.RemovedSlotIDs[0] != nested.Entries[0].ID || weeklyEdit.RemovedSlotIDs[0] != base[0].ID {
		t.Fatalf("weekly rewrite or input alias: %+v %+v", nested, o)
	}
	replacement := dayEdit("08:45")
	replacement.DailyPlanID = daily.ID
	replacement.ReplaceBase = true
	calendar, err := e.CreateDateSchedule(ctx, domain.DateScheduleInstance{StartDate: monday, EndDate: wednesday, Entries: []domain.DateScheduleEntry{
		{Date: monday, EndDate: tuesday, Kind: "weekly", WeeklyPlanID: week.Plan.ID,
			Override: &domain.PlanEntryOverride{TimeOverrides: map[string]string{"direct": "09:10"}, RemovedSlotIDs: []string{"remove"}},
			DayOverrides: map[string]domain.PlanEntryOverride{
				monday:  {TimeOverrides: map[string]string{"inherit-extra-0": "12:05"}, RemovedSlotIDs: []string{"extra"}},
				tuesday: *replacement,
			}},
		{Date: wednesday, Kind: "daily", DailyPlanID: daily.ID, Override: dayEdit("07:50")},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	frozenWeek := readPlan(calendar.Entries[0].WeeklyPlanID)
	frozenDay := readPlan(calendar.Entries[1].DailyPlanID)
	if !frozenWeek.Ephemeral || !frozenDay.Ephemeral || calendar.Entries[0].DayOverrides[tuesday].DailyPlanID != frozenDay.ID ||
		calendar.Entries[0].Override.TimeOverrides[frozenWeek.Entries[1].ID] != "09:10" || calendar.Entries[0].Override.RemovedSlotIDs[0] != frozenWeek.Entries[2].ID {
		t.Fatalf("calendar did not return remapped IDs: %+v", calendar)
	}
	seq := domain.ActiveSequence{RepeatMode: "once", Timezone: "UTC", Blocks: []domain.SequenceBlock{
		{ID: "date", Kind: "date_schedule", RefID: calendar.ID},
		{ID: "single", Kind: "single", RefID: taskID, LocalTime: "00:15"},
		{ID: "day", Kind: "daily", RefID: daily.ID, Override: dayEdit("08:05")},
		{ID: "week", Kind: "weekly", RefID: week.Plan.ID, Override: &domain.PlanEntryOverride{
			TimeOverrides: map[string]string{"direct": "09:55"}, RemovedSlotIDs: []string{"remove", nested.Entries[2].ID},
		}},
	}}
	applied, err := e.Apply(ctx, seq, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	var clocks []string
	for _, pt := range applied.Timeline {
		clocks = append(clocks, pt.LocalTime)
		if pt.TaskID == taskID {
			t.Fatal("Apply exposed a mutable task in the timeline")
		}
	}
	want := []string{"08:15", "09:10", "12:05", "19:30", "08:45", "19:30", "07:50", "19:30", "00:15", "08:05", "19:30"}
	if !slices.Equal(clocks, want) {
		t.Fatalf("times %v, want %v", clocks, want)
	}
	blocks := applied.Sequence.Blocks
	w := readPlan(blocks[3].RefID)
	if !w.Ephemeral || blocks[3].Override.TimeOverrides[w.Entries[1].ID] != "09:55" || blocks[3].Override.RemovedSlotIDs[0] != w.Entries[2].ID {
		t.Fatal(blocks[3])
	}
	unchanged := func() {
		t.Helper()
		current, err := e.Current(ctx, now)
		if err != nil || !reflect.DeepEqual(current, applied) {
			t.Fatalf("projection changed: %+v %v", current, err)
		}
		d, err := e.st.GetDateScheduleInstance(ctx, calendar.ID)
		if err != nil || !reflect.DeepEqual(d, calendar) || !reflect.DeepEqual(readPlan(frozenWeek.ID), frozenWeek) || !reflect.DeepEqual(readPlan(frozenDay.ID), frozenDay) || !reflect.DeepEqual(readPlan(nested.ID), nested) {
			t.Fatalf("calendar or descendants changed: %+v %v", d, err)
		}
	}
	unchanged()
	edited := classes[0]
	edited.Name = "changed task"
	edited.Visual.Steps[0].Enabled = false
	if _, err := e.tasks.UpdateSingleTask(ctx, edited); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteOrArchiveSingleTask(ctx, taskID, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(readPlan(daily.ID), daily) {
		t.Fatal("single edit changed daily plan")
	}
	unchanged()
	for _, p := range []domain.Plan{daily, week.Plan} {
		p.Name = "changed " + p.Name
		p.Entries = []domain.PlanEntry{{TaskID: base[0].TaskID, LocalTime: "23:00"}}
		if p.Kind == "weekly" {
			p.Entries[0].Weekday = &mon
		}
		if _, err := e.tasks.SavePlan(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
		unchanged()
		if err := e.st.DeletePlan(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		if p.Kind == "daily" && !reflect.DeepEqual(readPlan(week.Plan.ID), week.Plan) {
			t.Fatal("daily edit changed week")
		}
		unchanged()
	}
	if err := e.tasks.SeedDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.GetSingleTask(ctx, taskID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("class resurrected: %v", err)
	}
	next, err := e.Current(ctx, now.AddDate(0, 0, 7))
	if err != nil {
		t.Fatal(err)
	}
	clocks = nil
	for _, pt := range next.Timeline {
		clocks = append(clocks, pt.LocalTime)
	}
	if !slices.Equal(clocks, []string{"08:15", "09:55", "12:00", "16:00"}) {
		t.Fatalf("weekly block times %v", clocks)
	}
	if n, err := e.ExpandActiveSequence(ctx, now.AddDate(0, 0, 12)); err != nil || n != len(want)+4 {
		t.Fatalf("runs: %d %v", n, err)
	}
	saved, err := e.st.GetActiveSequence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(ctx, domain.ActiveSequence{}, saved.Revision, now.AddDate(0, 0, 13)); err != nil {
		t.Fatal(err)
	}
	var tasks, plans, runs int
	err = e.st.DB().QueryRow("SELECT (SELECT count(*) FROM single_task),(SELECT count(*) FROM plan),(SELECT count(*) FROM run WHERE json_extract(snapshot_json,'$.taskName')=?)", applied.Timeline[0].TaskName).Scan(&tasks, &plans, &runs)
	if err != nil || tasks != 0 || plans != 0 || runs != len(want)+4 {
		t.Fatalf("after GC tasks=%d plans=%d runs=%d: %v", tasks, plans, runs, err)
	}
}
