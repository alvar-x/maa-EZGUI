package task

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestCompiler_RemainingSanityAndDuplicateSteps(t *testing.T) {
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	comp := NewCompiler(reg)

	payload := domain.VisualTaskPayload{
		SchemaVersion: 1,
		PostAction:    domain.PostCloseGame,
		Steps: []domain.StepInstance{
			{ID: "s1", DefinitionID: "StartUp", Enabled: true, Params: map[string]any{"client_type": "Bilibili"}},
			{ID: "s2", DefinitionID: "Fight", Label: "刷主关卡", Enabled: true, Params: map[string]any{"stage": "CE-6", "times": 3, "medicine": 1}},
			{ID: "s3", DefinitionID: "RemainingSanity", Label: "清剩余理智", Enabled: true, Params: map[string]any{"stage": "1-7"}},
			{ID: "s4", DefinitionID: "Roguelike", Enabled: false, Params: map[string]any{}},
		},
	}

	compiled, err := comp.CompileVisual(payload)
	if err != nil {
		t.Fatalf("CompileVisual: %v", err)
	}
	// StartUp + Fight + RemainingSanity(->Fight) + auto CloseDown = 4 steps (disabled Roguelike omitted)
	if len(compiled.Steps) != 4 {
		t.Fatalf("expected 4 compiled steps, got %d: %+v", len(compiled.Steps), compiled.Steps)
	}
	if compiled.Steps[1].MAAType != "Fight" || compiled.Steps[2].MAAType != "Fight" {
		t.Fatalf("expected two sequential Fight steps, got %+v", compiled.Steps)
	}
	if compiled.Steps[1].StepInstanceID == compiled.Steps[2].StepInstanceID {
		t.Fatalf("duplicate Fight steps must keep distinct StepInstanceIDs")
	}
	if !strings.Contains(compiled.TOML, `stage = '1-7'`) && !strings.Contains(compiled.TOML, `stage = "1-7"`) {
		t.Fatalf("expected RemainingSanity stage in compiled TOML:\n%s", compiled.TOML)
	}
	if compiled.Steps[3].MAAType != "CloseDown" {
		t.Fatalf("expected auto-appended CloseDown for PostCloseGame, got %+v", compiled.Steps[3])
	}
}

func TestPlanConstraints_NoCircularOrInvalidOverrides(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	svc := NewService(st, reg, NewCompiler(reg))
	ctx := context.Background()
	if err := svc.SeedDefaults(ctx); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	mon := 1
	// Valid weekly plan mixing a DailyPlan (no localTime) + a SingleTask (with localTime)
	_, err = svc.SavePlan(ctx, domain.Plan{
		ID:   "plan-weekly-1",
		Kind: domain.PlanWeekly,
		Name: "周一剿灭+日任务",
		Entries: []domain.PlanEntry{
			{ID: "w1", Weekday: &mon, DailyPlanID: "plan-daily-default"},
			{ID: "w2", Weekday: &mon, TaskID: "task-bili-daily", LocalTime: "12:00"},
		},
	}, &domain.Schedule{ID: "sched-w1", Enabled: true, Timezone: "Asia/Shanghai", CatchupSec: 7200})
	if err != nil {
		t.Fatalf("expected valid mixed weekly plan, got: %v", err)
	}

	// Invalid: Weekly referencing Daily with overriding localTime must be rejected
	_, err = svc.SavePlan(ctx, domain.Plan{
		ID:   "plan-weekly-bad",
		Kind: domain.PlanWeekly,
		Name: "bad",
		Entries: []domain.PlanEntry{
			{ID: "wb1", Weekday: &mon, DailyPlanID: "plan-daily-default", LocalTime: "08:00"},
		},
	}, nil)
	if err == nil {
		t.Fatalf("expected error when weekly daily-ref overrides localTime")
	}

	// Invalid: Daily referencing another Daily must be rejected
	_, err = svc.SavePlan(ctx, domain.Plan{
		ID:   "plan-daily-bad",
		Kind: domain.PlanDaily,
		Name: "bad daily",
		Entries: []domain.PlanEntry{
			{ID: "db1", DailyPlanID: "plan-daily-default", LocalTime: "09:00"},
		},
	}, nil)
	if err == nil {
		t.Fatalf("expected error when daily plan references another daily plan")
	}
}

func seededService(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, reg, NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestSingleTaskNameAndDefaultTime(t *testing.T) {
	svc := seededService(t)
	ctx := t.Context()
	draft := domain.SingleTask{Name: "  Daily  ", Visual: NewDefault8StepPayload()}
	first, err := svc.CreateSingleTask(ctx, draft)
	if err != nil || first.Name != "Daily" || first.DefaultLocalTime != "00:00" {
		t.Fatalf("create: %+v %v", first, err)
	}
	for _, name := range []string{"", "   ", " 新任务 ", "a/b", "a\\b", "foo:bar", "a*b", "a?b", "a\"b", "a<b", "a>b", "a|b", "a\nb", "a\x7fb"} {
		draft.Name = name
		if _, err := svc.CreateSingleTask(ctx, draft); err == nil {
			t.Errorf("created invalid name %q", name)
		}
		edit := first
		edit.Name = name
		if _, err := svc.UpdateSingleTask(ctx, edit); err == nil {
			t.Errorf("updated invalid name %q", name)
		}
	}
	draft.Name = " DaILy "
	if _, err := svc.CreateSingleTask(ctx, draft); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "任务名「DaILy」已存在，请更换名称") {
		t.Fatalf("duplicate: %v", err)
	}
	first.DefaultLocalTime = "07:05"
	edited, err := svc.UpdateSingleTask(ctx, first)
	if err != nil || edited.DefaultLocalTime != "07:05" {
		t.Fatalf("edit: %+v %v", edited, err)
	}
	edited.DefaultLocalTime = "7:05"
	if _, err := svc.UpdateSingleTask(ctx, edited); err == nil {
		t.Fatal("accepted malformed time")
	}
	edited.DefaultLocalTime = "00:00"
	edited.Name = "B 服标准日常（一键长草）"
	if _, err := svc.UpdateSingleTask(ctx, edited); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
}

func TestEffectivePlanTimeConflicts(t *testing.T) {
	svc := seededService(t)
	ctx := t.Context()
	const id = "task-bili-daily"
	daily := domain.Plan{Kind: domain.PlanDaily, Name: "daily"}
	if _, err := svc.SavePlan(ctx, daily, nil); err == nil {
		t.Fatal("saved empty plan")
	}
	conflict := func(p domain.Plan, suggestion string) {
		t.Helper()
		_, err := svc.SavePlan(ctx, p, nil)
		if err == nil || !strings.Contains(err.Error(), "时间冲突：08:00 已被占用，建议调整为 "+suggestion) {
			t.Fatalf("unexpected conflict: %v", err)
		}
	}
	daily.Entries = []domain.PlanEntry{{TaskID: id, LocalTime: "08:00"}, {TaskID: id, LocalTime: "08:00"}}
	conflict(daily, "08:05")
	daily.Entries = append(daily.Entries, domain.PlanEntry{TaskID: id, LocalTime: "08:05"})
	conflict(daily, "07:55")
	daily.Entries = daily.Entries[:1]
	dp, err := svc.SavePlan(ctx, daily, nil)
	if err != nil {
		t.Fatal(err)
	}
	mon, tue := 1, 2
	inserted := &domain.PlanEntryOverride{InsertedTasks: []domain.InsertedTaskSlot{{TaskID: id, LocalTime: "08:00"}}}
	weekly := domain.Plan{Kind: domain.PlanWeekly, Name: "weekly", Entries: []domain.PlanEntry{{Weekday: &mon, DailyPlanID: dp.Plan.ID, Override: inserted}}}
	conflict(weekly, "08:05")
	inserted.InsertedTasks[0].LocalTime = "09:00"
	weekly.Entries = append(weekly.Entries, domain.PlanEntry{Weekday: &mon, TaskID: id, LocalTime: "08:00"})
	conflict(weekly, "08:05")
	weekly.Entries[1].LocalTime = "10:00"
	composite := &domain.PlanEntryOverride{CompositeTasks: []domain.InsertedTaskSlot{{TaskID: id, LocalTime: "08:00"}}}
	weekly.Entries[1].Override = composite
	conflict(weekly, "08:05")
	weekly.Entries[1].Weekday = &tue
	saved, err := svc.SavePlan(ctx, weekly, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.store.GetPlan(ctx, saved.Plan.ID)
	if err != nil || !reflect.DeepEqual(got, saved.Plan) || got.Entries[0].DailyPlanID == dp.Plan.ID ||
		got.Entries[0].Override.InsertedTasks[0].TaskID == id || got.Entries[1].Override.CompositeTasks[0].TaskID != got.Entries[1].TaskID {
		t.Fatalf("snapshot overrides did not round trip: %+v %v", got, err)
	}

	// Removing a built-in daily slot on one weekly instance only affects that weekday, never the daily template or other weekdays.
	dpAfter, err := svc.store.GetPlan(ctx, dp.Plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	removedSlotID := dpAfter.Entries[0].ID
	weeklyWithRemoved := domain.Plan{
		Kind: domain.PlanWeekly,
		Name: "weekly-per-instance-remove",
		Entries: []domain.PlanEntry{
			{
				Weekday:     &mon,
				DailyPlanID: dp.Plan.ID,
				Override: &domain.PlanEntryOverride{
					RemovedSlotIDs: []string{removedSlotID},
					InsertedTasks:  []domain.InsertedTaskSlot{{ID: "ins-mon", TaskID: id, LocalTime: "08:00"}}, // would collide if 08:00 wasn't removed
				},
			},
			{
				Weekday:     &tue,
				DailyPlanID: dp.Plan.ID, // untouched template on Tuesday
			},
		},
	}
	savedRemoved, err := svc.SavePlan(ctx, weeklyWithRemoved, nil)
	if err != nil {
		t.Fatalf("expected per-instance slot removal to allow reusing 08:00 without mutating template: %v", err)
	}
	resolved, err := ResolvePlanSlots(ctx, svc.store.DB(), savedRemoved.Plan)
	if err != nil {
		t.Fatalf("ResolvePlanSlots: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 1 inserted Monday slot + 1 intact Tuesday template slot, got %+v", resolved)
	}
	dpVerify, err := svc.store.GetPlan(ctx, dp.Plan.ID)
	if err != nil || len(dpVerify.Entries) != 1 || dpVerify.Entries[0].LocalTime != "08:00" {
		t.Fatalf("daily template must stay untouched: %+v %v", dpVerify, err)
	}
}

func TestSavePlanNeverAdvancesSequenceCursor(t *testing.T) {
	svc := seededService(t)
	ctx := t.Context()
	day, err := svc.store.GetPlan(ctx, "plan-daily-default")
	if err != nil {
		t.Fatal(err)
	}
	mon := 1
	week, err := svc.SavePlan(ctx, domain.Plan{Kind: domain.PlanWeekly, Name: "week", Entries: []domain.PlanEntry{
		{DailyPlanID: day.ID, Weekday: &mon},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := svc.store.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{
		{Kind: domain.SeqBlockWeekly, RefID: week.Plan.ID},
	}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.SavePlan(ctx, domain.Plan{Kind: domain.PlanDaily, Name: "other", Entries: []domain.PlanEntry{
		{TaskID: "task-bili-daily", LocalTime: "04:00"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		plan   domain.Plan
		cursor int64
	}{
		{"direct", week.Plan, 1},
		{"nested", day, 1},
		{"unrelated", other.Plan, 1},
		{"monotonic", day, 1 << 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.store.DB().Exec("UPDATE active_sequence SET last_expanded_at=?", tc.cursor); err != nil {
				t.Fatal(err)
			}
			if tc.plan.Kind == domain.PlanDaily {
				tc.plan.Entries[0].LocalTime = "00:01"
			} else {
				tue := 2
				tc.plan.Entries[0].Weekday = &tue
			}
			_, err := svc.SavePlan(ctx, tc.plan, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.cursor
			got, err := svc.store.GetActiveSequence(ctx)
			if err != nil || got.LastExpandedAt != want || got.Revision != seq.Revision || got.UpdatedAt != seq.UpdatedAt {
				t.Fatalf("cursor want %d without changing anchor or revision, got %+v %v", want, got, err)
			}
		})
	}
}

func TestSequenceSnapshotsAllowClassDeletionAndArchiving(t *testing.T) {
	svc := seededService(t)
	ctx := t.Context()
	st := svc.store
	for _, id := range []string{"single", "extra", "date-entry", "weekly-extra"} {
		if _, err := svc.CreateSingleTask(ctx, domain.SingleTask{ID: id, Name: id, Visual: NewDefault8StepPayload()}); err != nil {
			t.Fatal(err)
		}
	}
	mon := 1
	weekly, err := svc.SavePlan(ctx, domain.Plan{Name: "week", Kind: domain.PlanWeekly, Entries: []domain.PlanEntry{{
		DailyPlanID: "plan-daily-default", Weekday: &mon, Override: &domain.PlanEntryOverride{
			InsertedTasks: []domain.InsertedTaskSlot{{TaskID: "weekly-extra", LocalTime: "11:00"}},
		},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDateScheduleInstance(ctx, &store.DateScheduleInstance{ID: "date", Entries: []domain.PlanEntry{{TaskID: "date-entry", LocalTime: "08:00"}}}); err != nil {
		t.Fatal(err)
	}
	seq, err := st.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{
		{Kind: domain.SeqBlockSingle, RefID: "single", Override: &domain.PlanEntryOverride{
			CompositeTasks: []domain.InsertedTaskSlot{{TaskID: "extra", LocalTime: "10:00"}},
		}},
		{Kind: domain.SeqBlockWeekly, RefID: weekly.Plan.ID},
		{Kind: domain.SeqBlockDateSchedule, RefID: "date"},
	}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"single", "extra", "date-entry", "weekly-extra", "task-bili-daily"} {
		for _, archive := range []bool{true, false} {
			if err := st.DeleteOrArchiveSingleTask(ctx, id, archive); err != nil {
				t.Fatalf("task %s archive=%t: %v", id, archive, err)
			}
		}
	}
	for _, id := range []string{"plan-daily-default", weekly.Plan.ID} {
		if err := st.DeletePlan(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.GetActiveSequence(ctx)
	if err != nil || !reflect.DeepEqual(got, seq) {
		t.Fatalf("sequence changed: %+v %v", got, err)
	}
	if err := st.DeletePlan(ctx, seq.Blocks[1].RefID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("deleted snapshot: %v", err)
	}
	for _, archive := range []bool{true, false} {
		if err := st.DeleteOrArchiveSingleTask(ctx, seq.Blocks[0].RefID, archive); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("modified snapshot: %v", err)
		}
	}
}

func TestLatestMAASchemasAndCompilerSemantics(t *testing.T) {
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	defs := reg.List()
	if len(defs) != 17 {
		t.Fatalf("expected 17 official MAA step definitions, got %d", len(defs))
	}

	// Verify every schema validates cleanly with its declared defaults
	var allSteps []domain.StepInstance
	for _, def := range defs {
		params := map[string]any{}
		for _, f := range def.Fields {
			if f.Default != nil {
				params[f.Key] = f.Default
			}
		}
		allSteps = append(allSteps, domain.StepInstance{
			ID:           "st-" + def.ID,
			DefinitionID: def.ID,
			Enabled:      true,
			Params:       params,
		})
	}
	if err := reg.ValidateVisualPayload(&domain.VisualTaskPayload{
		SchemaVersion: 3,
		PostAction:    domain.PostRelease,
		Steps:         allSteps,
	}); err != nil {
		t.Fatalf("default payload across all 17 schemas failed validation: %v", err)
	}

	comp := NewCompiler(reg)

	// Verify visibleWhen filtering, omitIfEmpty, boolMap encoding, and CloseDown client_type inheritance
	payload := domain.VisualTaskPayload{
		SchemaVersion: 3,
		PostAction:    domain.PostRelease,
		Steps: []domain.StepInstance{
			{
				ID:           "s-start",
				DefinitionID: "StartUp",
				Enabled:      true,
				Params:       map[string]any{"client_type": "Official", "account_name": "138****1234"},
			},
			{
				ID:           "s-infra",
				DefinitionID: "Infrast",
				Enabled:      true,
				Params:       map[string]any{"mode": 10000, "filename": "normal.json", "plan_index": 2, "drones": "Money"},
			},
			{
				ID:           "s-rl",
				DefinitionID: "Roguelike",
				Enabled:      true,
				Params: map[string]any{
					"theme":                       "JieGarden",
					"mode":                        4,
					"difficulty":                  15,
					"collectible_mode_start_list": []any{"hot_water", "ticket"},
					"use_foldartal":               true, // Sami-only -> must be omitted for JieGarden
				},
			},
			{
				ID:           "s-recl",
				DefinitionID: "Reclamation",
				Enabled:      true,
				Params:       map[string]any{"theme": "Tales", "mode": 1, "num_craft_batches": 8},
			},
			{
				ID:           "s-cop",
				DefinitionID: "Copilot",
				Enabled:      true,
				Params:       map[string]any{"filename": "stage_1_7.json", "formation": true, "loop_times": 3},
			},
			{
				ID:           "s-sss",
				DefinitionID: "SSSCopilot",
				Enabled:      true,
				Params:       map[string]any{"filename": "sss.json", "loop_times": 2},
			},
			{
				ID:           "s-paradox",
				DefinitionID: "ParadoxCopilot",
				Enabled:      true,
				Params:       map[string]any{"list": []any{"a.json", "b.json"}},
			},
			{
				ID:           "s-depot",
				DefinitionID: "Depot",
				Enabled:      true,
				Params:       map[string]any{},
			},
			{
				ID:           "s-oper",
				DefinitionID: "OperBox",
				Enabled:      true,
				Params:       map[string]any{},
			},
			{
				ID:           "s-custom",
				DefinitionID: "Custom",
				Enabled:      true,
				Params:       map[string]any{"task_names": []any{"MyCustomEntry"}},
			},
			{
				ID:           "s-video",
				DefinitionID: "VideoRecognition",
				Enabled:      true,
				Params:       map[string]any{"filename": "/tmp/run.mp4"},
			},
			{
				ID:           "s-close",
				DefinitionID: "CloseDown",
				Enabled:      true,
				Params:       map[string]any{"client_type": ""},
			},
		},
	}

	compiled, err := comp.CompileVisual(payload)
	if err != nil {
		t.Fatalf("CompileVisual: %v", err)
	}
	if len(compiled.Steps) != 12 {
		t.Fatalf("expected 12 compiled steps, got %d", len(compiled.Steps))
	}

	// Infrast mode 10000: includes filename & plan_index, omits drones (visibleWhen mode 0/20000)
	if !strings.Contains(compiled.TOML, "filename = 'normal.json'") && !strings.Contains(compiled.TOML, `filename = "normal.json"`) {
		t.Fatalf("expected Infrast custom filename in TOML:\n%s", compiled.TOML)
	}
	if strings.Contains(compiled.TOML, "drones =") {
		t.Fatalf("expected drones to be omitted in Infrast mode 10000:\n%s", compiled.TOML)
	}

	// Roguelike JieGarden mode 4: encodes boolMap and omits Sami-only fields
	if !strings.Contains(compiled.TOML, "hot_water = true") || !strings.Contains(compiled.TOML, "ticket = true") {
		t.Fatalf("expected collectible_mode_start_list boolMap in TOML:\n%s", compiled.TOML)
	}
	if strings.Contains(compiled.TOML, "use_foldartal") || strings.Contains(compiled.TOML, "expected_collapsal_paradigms") {
		t.Fatalf("expected Sami-only fields to be omitted for JieGarden:\n%s", compiled.TOML)
	}

	// Explicit CloseDown with empty client_type must inherit StartUp's Official client_type
	last := compiled.Steps[len(compiled.Steps)-1]
	if last.MAAType != "CloseDown" {
		t.Fatalf("expected last step CloseDown, got %s", last.MAAType)
	}
	if strings.Count(compiled.TOML, "Official") < 2 {
		t.Fatalf("expected CloseDown to inherit Official client_type in TOML:\n%s", compiled.TOML)
	}

	// ParseRawTOMLToVisual round-trips boolMap back to []string cleanly
	parsed, err := comp.ParseRawTOMLToVisual(compiled.TOML)
	if err != nil {
		t.Fatalf("ParseRawTOMLToVisual: %v", err)
	}
	var rlStep *domain.StepInstance
	for i := range parsed.Steps {
		if parsed.Steps[i].DefinitionID == "Roguelike" {
			rlStep = &parsed.Steps[i]
			break
		}
	}
	if rlStep == nil {
		t.Fatalf("expected Roguelike step after ParseRawTOMLToVisual")
	}
	gotList, ok := rlStep.Params["collectible_mode_start_list"].([]string)
	if !ok || len(gotList) != 2 {
		t.Fatalf("expected decoded boolMap slice of len 2, got %#v", rlStep.Params["collectible_mode_start_list"])
	}
}

func TestPlanNameUniquenessPerKind(t *testing.T) {
	svc := seededService(t)
	ctx := t.Context()

	first, err := svc.SavePlan(ctx, domain.Plan{
		Kind: domain.PlanDaily,
		Name: "AlphaPlan",
		Entries: []domain.PlanEntry{
			{TaskID: "task-bili-daily", LocalTime: "08:00"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create first daily plan: %v", err)
	}

	// Creating another non-ephemeral daily plan with the same name (case-insensitive) must conflict.
	if _, err := svc.SavePlan(ctx, domain.Plan{
		Kind: domain.PlanDaily,
		Name: "  alphaplan ",
		Entries: []domain.PlanEntry{
			{TaskID: "task-bili-daily", LocalTime: "09:00"},
		},
	}, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate daily plan name, got %v", err)
	}

	// Updating the matching class by ID overwrites cleanly.
	updated, err := svc.SavePlan(ctx, domain.Plan{
		ID:   first.Plan.ID,
		Kind: domain.PlanDaily,
		Name: "AlphaPlan",
		Entries: []domain.PlanEntry{
			{TaskID: "task-bili-daily", LocalTime: "10:00"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("overwrite existing daily plan by ID: %v", err)
	}
	if updated.Plan.ID != first.Plan.ID || len(updated.Plan.Entries) != 1 || updated.Plan.Entries[0].LocalTime != "10:00" {
		t.Fatalf("unexpected updated plan: %+v", updated.Plan)
	}

	// Ephemeral snapshot and different kind (weekly) may share the name without conflict.
	if _, err := svc.SavePlan(ctx, domain.Plan{
		Kind:      domain.PlanDaily,
		Name:      "AlphaPlan",
		Ephemeral: true,
		Entries:   []domain.PlanEntry{{TaskID: "task-bili-daily", LocalTime: "11:00"}},
	}, nil); err != nil {
		t.Fatalf("ephemeral plan should not conflict: %v", err)
	}
	mon := 1
	if _, err := svc.SavePlan(ctx, domain.Plan{
		Kind:    domain.PlanWeekly,
		Name:    "AlphaPlan",
		Entries: []domain.PlanEntry{{DailyPlanID: first.Plan.ID, Weekday: &mon}},
	}, nil); err != nil {
		t.Fatalf("weekly plan with same name as daily plan should not conflict: %v", err)
	}
}

func TestCompileExtensionStartAndRelease(t *testing.T) {
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	compiler := NewCompiler(reg)
	payload := domain.VisualTaskPayload{
		SchemaVersion: 2, PostAction: domain.PostRelease,
		Steps: []domain.StepInstance{
			{ID: "ext-StartUp", DefinitionID: "StartUp", Enabled: true, Params: map[string]any{"client_type": "Official", "start_game_enabled": true}},
			{ID: "ext-Depot", DefinitionID: "Depot", Enabled: true},
		},
	}
	got, err := compiler.CompileVisual(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !got.NeedsGameStart || got.PostAction != domain.PostRelease || len(got.Steps) != 2 ||
		got.Steps[0].MAAType != "StartUp" || got.Steps[1].MAAType != "Depot" ||
		!strings.Contains(got.TOML, "Official") || !strings.Contains(got.TOML, "start_game_enabled = true") {
		t.Fatalf("unexpected compiled extension: %+v", got)
	}
	payload.Steps = payload.Steps[1:]
	got, err = compiler.CompileVisual(payload)
	if err != nil || got.NeedsGameStart || got.PostAction != domain.PostRelease || len(got.Steps) != 1 {
		t.Fatalf("unexpected extension without StartUp: %+v, %v", got, err)
	}
}

func TestRecruitOmittedIntegerDefaults(t *testing.T) {
	reg, err := LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{}
	payload := domain.VisualTaskPayload{SchemaVersion: 1, Steps: []domain.StepInstance{
		{ID: "recruit", DefinitionID: "Recruit", Enabled: true, Params: params},
	}}
	compiled, err := NewCompiler(reg).CompileVisual(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateVisualPayload(&payload); err != nil {
		t.Fatal(err)
	}
	if params["extra_tags_mode"] != int64(0) || !strings.Contains(compiled.TOML, "extra_tags_mode = 0\n") {
		t.Fatalf("default type %T, TOML:\n%s", params["extra_tags_mode"], compiled.TOML)
	}
}
