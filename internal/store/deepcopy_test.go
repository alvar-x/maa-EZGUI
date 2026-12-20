package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

func TestOpenDetachesLegacyGraphOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	_, err := s.DB().Exec(`
	INSERT INTO single_task(id,name,mode,source_path,source_content,updated_at,default_local_time)
		VALUES('task','original','source','source.toml','payload',10,'05:00');
	INSERT INTO plan(id,kind,name,updated_at) VALUES('day','daily','d',10),('week','weekly','w',11);
	INSERT INTO plan_entry(id,plan_id,position,task_id,local_time) VALUES('a','day',0,'task','07:00'),('b','day',1,'task','08:00');
	INSERT INTO plan_entry(id,plan_id,position,daily_plan_id,weekday,override_json)
		VALUES('w','week',0,'day',1,'{"timeOverrides":{"a":"07:30"},"removedSlotIds":["b"],"insertedTasks":[{"taskId":"task","localTime":"09:00"}]}');
	INSERT INTO plan_entry(id,plan_id,position,task_id,weekday,local_time) VALUES('direct','week',1,'task',1,'10:00');
	INSERT INTO date_schedule_instance(id,name,start_date,end_date,created_at,entries_json) VALUES('date','temp','2026-01-05','2026-01-05',10,
		'[{"kind":"weekly","weeklyPlanId":"week","date":"2026-01-05","override":{"timeOverrides":{"direct":"10:05"},"removedSlotIds":["b"]},"dayOverrides":{"2026-01-05":{"dailyPlanId":"day","timeOverrides":{"a":"07:45"},"removedSlotIds":["direct"],"compositeTasks":[{"taskId":"task","localTime":"11:00"}]}}}]');
	INSERT INTO sequence_block(id,position,kind,ref_id,name,override_json) VALUES
		('block',0,'weekly','week','week','{"timeOverrides":{"a":"07:50"},"removedSlotIds":["direct"]}'),
		('single',1,'single','task','single','{"dailyPlanId":"day","compositeTasks":[{"taskId":"task","localTime":"12:00"}]}');
	UPDATE active_sequence SET revision=8,updated_at=99,last_expanded_at=123;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	var previous []any
	for i := range 2 {
		s = open()
		seq, err := s.GetActiveSequence(ctx)
		if err != nil || len(seq.Blocks) != 2 || seq.Revision != 8 || seq.UpdatedAt != 99 || seq.LastExpandedAt != 123 {
			t.Fatal(seq, err)
		}
		week, err := s.GetPlan(ctx, seq.Blocks[0].RefID)
		if err != nil || !week.Ephemeral || week.Entries[1].ID == "direct" {
			t.Fatal(week, err)
		}
		day, err := s.GetPlan(ctx, week.Entries[0].DailyPlanID)
		if err != nil || !day.Ephemeral || day.Entries[0].ID == "a" || day.Entries[1].ID == "b" {
			t.Fatal(day, err)
		}
		task, err := s.GetSingleTask(ctx, seq.Blocks[1].RefID)
		if err != nil || !task.Ephemeral || task.DefaultLocalTime != "05:00" || task.SourceContent != "payload" || task.SourcePath != "source.toml" {
			t.Fatal(task, err)
		}
		a, b, direct := day.Entries[0].ID, day.Entries[1].ID, week.Entries[1].ID
		o := week.Entries[0].Override
		if o.TimeOverrides[a] != "07:30" || o.RemovedSlotIDs[0] != b || o.InsertedTasks[0].TaskID != task.ID || seq.Blocks[0].Override.TimeOverrides[a] != "07:50" || seq.Blocks[0].Override.RemovedSlotIDs[0] != direct || seq.Blocks[1].Override.DailyPlanID != day.ID || seq.Blocks[1].Override.CompositeTasks[0].TaskID != task.ID {
			t.Fatal(o, seq)
		}
		d, err := s.GetDateScheduleInstance(ctx, "date")
		if err != nil {
			t.Fatal(err)
		}
		e := d.Entries[0]
		local := e.DayOverrides["2026-01-05"]
		if e.WeeklyPlanID != week.ID || e.Override.TimeOverrides[direct] != "10:05" || e.Override.RemovedSlotIDs[0] != b || local.DailyPlanID != day.ID || local.TimeOverrides[a] != "07:45" || local.RemovedSlotIDs[0] != direct || local.CompositeTasks[0].TaskID != task.ID {
			t.Fatal(e)
		}
		all, err := s.ListSingleTasks(ctx, true, true)
		if err != nil || len(all) != 2 {
			t.Fatal(all, err)
		}
		for _, x := range all {
			if !x.Ephemeral && x.RefPlanCount != 0 {
				t.Fatal(x)
			}
		}
		plans, err := s.ListPlansWithSchedules(ctx, true)
		if err != nil || len(plans) != 4 {
			t.Fatal(plans, err)
		}
		current := []any{seq, d, all, plans}
		if i > 0 && !reflect.DeepEqual(previous, current) {
			t.Fatal("second Open changed the detached graph")
		}
		previous = current
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSnapshotOwnershipAndRollback(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	save := func(p domain.Plan) domain.Plan {
		t.Helper()
		got, err := s.UpsertPlan(ctx, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got.Plan
	}
	count := func(wantPlans, wantTasks int) {
		t.Helper()
		var plans, tasks int
		err := s.DB().QueryRow("SELECT (SELECT count(*) FROM plan WHERE ephemeral=1),(SELECT count(*) FROM single_task WHERE ephemeral=1)").Scan(&plans, &tasks)
		if err != nil || plans != wantPlans || tasks != wantTasks {
			t.Fatalf("snapshots: plans=%d tasks=%d, want %d/%d: %v", plans, tasks, wantPlans, wantTasks, err)
		}
	}
	day := save(domain.Plan{ID: "day", Kind: "daily", Name: "day", Entries: []domain.PlanEntry{{ID: "slot", TaskID: "task", LocalTime: "08:00"}}})
	oldID := day.Entries[0].TaskID
	second := save(domain.Plan{ID: "second", Kind: "daily", Name: "second", Entries: []domain.PlanEntry{{ID: "other", TaskID: oldID, LocalTime: "11:00"}}})
	day.Entries[0].TaskID = "task"
	day = save(day)
	count(0, 2)
	if err := s.DeletePlan(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	count(0, 1)
	if _, err := s.GetSingleTask(ctx, oldID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// An invalid later override must roll back clones and replacement of the parent.
	bad := day
	bad.Entries = []domain.PlanEntry{{ID: "new", TaskID: "task", Override: &domain.PlanEntryOverride{InsertedTasks: []domain.InsertedTaskSlot{{TaskID: "missing"}}}}}
	if _, err := s.UpsertPlan(ctx, bad, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	got, err := s.GetPlan(ctx, day.ID)
	if err != nil || !reflect.DeepEqual(got, day) {
		t.Fatal(got, err)
	}
	count(0, 1)
	d := DateScheduleInstance{ID: "date", Entries: []domain.DateScheduleEntry{{Kind: "daily", DailyPlanID: day.ID, Override: &domain.PlanEntryOverride{CompositeTasks: []domain.InsertedTaskSlot{{TaskID: "task", LocalTime: "13:00"}}}}}}
	if err := s.SaveDateScheduleInstance(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePlan(ctx, day.ID); err != nil {
		t.Fatal(err)
	}
	count(1, 2)
	persisted, err := s.GetDateScheduleInstance(ctx, d.ID)
	if err != nil || !reflect.DeepEqual(persisted, d) {
		t.Fatal("date response differs from storage", persisted, d, err)
	}
	frozen, err := s.GetPlan(ctx, d.Entries[0].DailyPlanID)
	if err != nil {
		t.Fatal(err)
	}
	frozen.Ephemeral = false
	if _, err := s.UpsertPlan(ctx, frozen, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("unfroze plan: %v", err)
	}
	single, err := s.GetSingleTask(ctx, frozen.Entries[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	single.Ephemeral = false
	single.Name = "changed"
	if _, err := s.UpdateSingleTask(ctx, single); !errors.Is(err, ErrConflict) {
		t.Fatalf("unfroze task: %v", err)
	}
	seq, err := s.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{{Kind: "date_schedule", RefID: d.ID}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	d.Consumed = true
	if err := s.SaveDateScheduleInstance(ctx, &d); err != nil {
		t.Fatal(err)
	}
	count(1, 2) // A consumed calendar still on the sequence remains a root.
	seq.Blocks = nil
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return AdvanceSequence(ctx, tx, seq, seq.LastExpandedAt+1, true) }); err != nil {
		t.Fatal(err)
	}
	count(0, 0)
}

func TestDraftSnapshotsSurviveUnrelatedGCAndExpire(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	prune := func() {
		t.Helper()
		if err := s.WithTx(ctx, func(tx *sql.Tx) error { return pruneOrphanedEphemeralsTx(ctx, tx) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"child", "abandoned"} {
		if err := s.CreateSingleTask(ctx, domain.SingleTask{ID: id, Mode: domain.TaskModeSource, SourcePath: "draft.toml", Ephemeral: true}); err != nil {
			t.Fatal(err)
		}
	}
	prune()
	day := domain.Plan{ID: "draft", Kind: domain.PlanDaily, Ephemeral: true,
		Entries: []domain.PlanEntry{{ID: "slot", TaskID: "child", LocalTime: "08:00"}}}
	if _, err := s.UpsertPlan(ctx, day, nil); err != nil {
		t.Fatal(err)
	}
	// A failed parent save must not claim the draft.
	bad := domain.ActiveSequence{Blocks: []domain.SequenceBlock{
		{Kind: domain.SeqBlockDaily, RefID: day.ID}, {Kind: domain.SeqBlockSingle, RefID: "missing"},
	}}
	if _, err := s.SaveActiveSequence(ctx, bad, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	prune()
	if _, err := s.GetSingleTask(ctx, "child"); err != nil {
		t.Fatal(err)
	}
	bad.Blocks = bad.Blocks[:1]
	seq, err := s.SaveActiveSequence(ctx, bad, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveActiveSequence(ctx, domain.ActiveSequence{}, seq.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPlan(ctx, day.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detached plan: %v", err)
	}
	if _, err := s.GetSingleTask(ctx, "child"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detached task: %v", err)
	}
	if _, err := s.GetSingleTask(ctx, "abandoned"); err != nil {
		t.Fatal(err)
	}
	day.Entries[0].TaskID = "task"
	if _, err := s.UpsertPlan(ctx, day, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec("UPDATE plan SET draft_until=1 WHERE ephemeral=1; UPDATE single_task SET draft_until=1 WHERE ephemeral=1"); err != nil {
		t.Fatal(err)
	}
	prune()
	var remaining int
	if err := s.DB().QueryRow("SELECT (SELECT count(*) FROM plan WHERE ephemeral=1)+(SELECT count(*) FROM single_task WHERE ephemeral=1)").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expired drafts and children: %d, %v", remaining, err)
	}
}

func TestLegacyMixedExtraKeysRemapIndependently(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	slot := domain.InsertedTaskSlot{TaskID: "task", LocalTime: "09:00"}
	week := domain.Plan{ID: "week", Kind: domain.PlanWeekly, Entries: []domain.PlanEntry{
		{ID: "base", TaskID: "task", Override: &domain.PlanEntryOverride{
			InsertedTasks: []domain.InsertedTaskSlot{slot}, CompositeTasks: []domain.InsertedTaskSlot{slot},
		}},
	}}
	if _, err := s.UpsertPlan(ctx, week, nil); err != nil {
		t.Fatal(err)
	}
	seq, err := s.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{{
		Kind: domain.SeqBlockWeekly, RefID: week.ID, Override: &domain.PlanEntryOverride{
			RemovedSlotIDs: []string{"base-extra-0"}, TimeOverrides: map[string]string{"base-extra-1": "10:00"},
		},
	}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	block := seq.Blocks[0]
	frozen, err := s.GetPlan(ctx, block.RefID)
	if err != nil {
		t.Fatal(err)
	}
	id := frozen.Entries[0].ID
	if block.Override.RemovedSlotIDs[0] != id+"-extra-0" || block.Override.TimeOverrides[id+"-extra-1"] != "10:00" {
		t.Fatal(block.Override)
	}
}

func TestBackupSourceRejectsWritesAndCanExport(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "source.db")
	live, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	readOnly, err := OpenForBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	if err := readOnly.SetSetting(ctx, "forbidden", "1"); err == nil {
		t.Fatal("backup connection wrote to the source")
	}
	if err := readOnly.BackupOnline(ctx, filepath.Join(t.TempDir(), "backup.db")); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateBackupAndLiteralPaths(t *testing.T) {
	for _, name := range []string{"plain.db", "db #1?mode=ro"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			live, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer live.Close()
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			reader, err := OpenForBackup(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if err := reader.SetSetting(t.Context(), "write", "1"); err == nil {
				t.Fatal("source writable")
			}
			dest := filepath.Join(t.TempDir(), "back'up #1?.db")
			if err := reader.BackupOnline(t.Context(), dest); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0600 || info.Size() == 0 {
				t.Fatalf("backup %v", info)
			}
			if err := reader.BackupOnline(t.Context(), dest); err == nil {
				t.Fatal("overwrote backup")
			}
		})
	}
}
