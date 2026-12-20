package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

var hhmmPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Service manages OOP SingleTasks, DailyPlans, WeeklyPlans, snapshots, and initial seeding.
type Service struct {
	store    *store.Store
	reg      *Registry
	compiler *Compiler
}

func NewService(st *store.Store, reg *Registry, compiler *Compiler) *Service {
	return &Service{store: st, reg: reg, compiler: compiler}
}

func (s *Service) Registry() *Registry {
	return s.reg
}

func (s *Service) Compiler() *Compiler {
	return s.compiler
}

// SeedDefaults creates the initial Bilibili Daily SingleTask & DailyPlan (disabled by default until cutover)
// when the database has no tasks yet.
func (s *Service) SeedDefaults(ctx context.Context) error {
	existing, err := s.store.ListSingleTasks(ctx, true, true)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}
	now := time.Now().UTC().UnixMilli()
	defaultTask := domain.SingleTask{
		ID:        "task-bili-daily",
		Name:      "B 服标准日常（一键长草）",
		Mode:      domain.TaskModeVisual,
		Revision:  1,
		Visual:    DefaultBilibiliDailyPayload(),
		UpdatedAt: now,
	}
	if err := s.reg.ValidateVisualPayload(defaultTask.Visual); err != nil {
		return err
	}
	if err := s.store.CreateSingleTask(ctx, defaultTask); err != nil {
		return err
	}

	dailyPlan := domain.Plan{
		ID:        "plan-daily-default",
		Kind:      domain.PlanDaily,
		Name:      "每日长草计划（早/晚/凌晨）",
		Revision:  1,
		UpdatedAt: now,
		Entries: []domain.PlanEntry{
			{ID: "entry-daily-0130", PlanID: "plan-daily-default", Position: 0, TaskID: defaultTask.ID, LocalTime: "01:30"},
			{ID: "entry-daily-0730", PlanID: "plan-daily-default", Position: 1, TaskID: defaultTask.ID, LocalTime: "07:30"},
			{ID: "entry-daily-1930", PlanID: "plan-daily-default", Position: 2, TaskID: defaultTask.ID, LocalTime: "19:30"},
		},
	}
	sched := &domain.Schedule{
		ID:             "sched-daily-default",
		PlanID:         dailyPlan.ID,
		Enabled:        false, // Disabled by default so shadow mode never clashes with the legacy timer.
		Timezone:       "Asia/Shanghai",
		CatchupSec:     7200,
		LastExpandedAt: now,
	}
	_, err = s.store.UpsertPlan(ctx, dailyPlan, sched)
	return err
}

func (s *Service) CreateSingleTask(ctx context.Context, req domain.SingleTask) (domain.SingleTask, error) {
	if req.ID == "" {
		req.ID = "task-" + uuid.NewString()[:8]
	}
	req.Revision = 1
	req.UpdatedAt = time.Now().UTC().UnixMilli()
	if req.Mode == "" {
		req.Mode = domain.TaskModeVisual
	}
	if err := s.validateSingleTask(&req); err != nil {
		return domain.SingleTask{}, err
	}
	if err := s.store.CreateSingleTask(ctx, req); err != nil {
		return domain.SingleTask{}, err
	}
	return s.store.GetSingleTask(ctx, req.ID)
}

func (s *Service) UpdateSingleTask(ctx context.Context, req domain.SingleTask) (domain.SingleTask, error) {
	req.UpdatedAt = time.Now().UTC().UnixMilli()
	if err := s.validateSingleTask(&req); err != nil {
		return domain.SingleTask{}, err
	}
	return s.store.UpdateSingleTask(ctx, req)
}

func (s *Service) validateSingleTask(t *domain.SingleTask) error {
	if strings.IndexFunc(t.Name, unicode.IsControl) >= 0 || strings.ContainsAny(t.Name, `/\:*?"<>|`) {
		return fmt.Errorf("任务名不能包含控制字符或路径分隔符")
	}
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || t.Name == "新任务" {
		if !t.Ephemeral {
			return fmt.Errorf("请填写有效任务名，不能留空或使用「新任务」")
		}
		t.Name = "单次任务"
	}
	if t.DefaultLocalTime == "" {
		t.DefaultLocalTime = "00:00"
	}
	if !hhmmPattern.MatchString(t.DefaultLocalTime) {
		return fmt.Errorf("默认时间格式应为 HH:MM")
	}
	switch t.Mode {
	case domain.TaskModeVisual:
		t.SourcePath = ""
		t.SourceContent = ""
		if err := s.reg.ValidateVisualPayload(t.Visual); err != nil {
			return err
		}
		_, err := s.compiler.CompileVisual(*t.Visual)
		return err
	case domain.TaskModeSource:
		t.Visual = nil
		if strings.TrimSpace(t.SourcePath) == "" {
			t.SourcePath = fmt.Sprintf("source-tasks/%s.toml", t.ID)
		}
		if strings.TrimSpace(t.SourceContent) == "" {
			return fmt.Errorf("sourceContent is required for source-mode task")
		}
		return nil
	default:
		return fmt.Errorf("invalid task mode %q", t.Mode)
	}
}

func (s *Service) CopySourceToVisual(ctx context.Context, sourceTaskID string) (domain.SingleTask, error) {
	src, err := s.store.GetSingleTask(ctx, sourceTaskID)
	if err != nil {
		return domain.SingleTask{}, err
	}
	if src.Mode != domain.TaskModeSource {
		return domain.SingleTask{}, fmt.Errorf("task %q is not a source-mode task", sourceTaskID)
	}
	visual, err := s.compiler.ParseRawTOMLToVisual(src.SourceContent)
	if err != nil {
		return domain.SingleTask{}, err
	}
	return s.CreateSingleTask(ctx, domain.SingleTask{
		Name:   src.Name + "（可视化副本）",
		Mode:   domain.TaskModeVisual,
		Visual: visual,
	})
}

// SavePlan enforces OOP constrained composition rules:
// - DailyPlan entries MUST reference SingleTasks only, with HH:MM localTime and nil weekday.
// - WeeklyPlan entries MUST have weekday 0..6, and reference EITHER:
//   - a DailyPlan (inherits daily plan's internal times; localTime MUST be empty), OR
//   - a SingleTask (MUST specify HH:MM localTime).
//
// Circular references are structurally impossible.
func (s *Service) SavePlan(ctx context.Context, p domain.Plan, sched *domain.Schedule) (domain.PlanWithSchedule, error) {
	name := strings.TrimSpace(p.Name)
	if p.Ephemeral && (name == "" || name == "新任务") {
		p.Name = "日任务"
		if p.Kind == domain.PlanWeekly {
			p.Name = "周任务"
		}
	} else if name == "" {
		return domain.PlanWithSchedule{}, fmt.Errorf("plan name is required")
	} else {
		p.Name = name
	}
	if p.ID == "" {
		p.ID = fmt.Sprintf("plan-%s-%s", p.Kind, uuid.NewString()[:8])
	}
	now := time.Now().UTC().UnixMilli()
	p.UpdatedAt = now

	if p.Kind != domain.PlanDaily && p.Kind != domain.PlanWeekly {
		return domain.PlanWithSchedule{}, fmt.Errorf("invalid plan kind %q", p.Kind)
	}

	p.Entries = slices.Clone(p.Entries)
	for i := range p.Entries {
		e := &p.Entries[i]
		if e.ID == "" {
			e.ID = "entry-" + uuid.NewString()
		}
		e.PlanID = p.ID
		e.Position = i
	}

	if sched != nil {
		if sched.ID == "" {
			sched.ID = "sched-" + uuid.NewString()[:8]
		}
		sched.PlanID = p.ID
		if sched.Timezone == "" {
			sched.Timezone = "Asia/Shanghai"
		}
		if _, err := time.LoadLocation(sched.Timezone); err != nil {
			return domain.PlanWithSchedule{}, fmt.Errorf("invalid timezone %q: %w", sched.Timezone, err)
		}
		if sched.CatchupSec <= 0 {
			sched.CatchupSec = 7200
		}
		// Reset expansion cursor to effective edit time so structural edits never generate retrospective runs.
		sched.LastExpandedAt = now
	}

	var saved domain.PlanWithSchedule
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		// Snapshot creation also checks every task ID, including JSON-only slots.
		if _, err := ResolvePlanSlots(ctx, tx, p); err != nil {
			return err
		}
		var err error
		saved, err = store.UpsertPlanTx(ctx, tx, p, sched)
		return err
	})
	return saved, err
}

// NewDefault8StepPayload returns an independent editable copy for Overview and new tasks.
func NewDefault8StepPayload() *domain.VisualTaskPayload {
	return DefaultBilibiliDailyPayload()
}

// PlanSlot is one effective task occurrence before a calendar date is assigned.
type PlanSlot struct {
	EntryID, ParentEntryID, TaskID, LocalTime string
	Weekday                                   *int
	Inserted                                  bool
}

// ResolvePlanSlots flattens exactly one layer of daily references. The scheduler and
// editor must see the same inherited times and instance-local additions.
func ResolvePlanSlots(ctx context.Context, q store.Queryer, p domain.Plan) ([]PlanSlot, error) {
	if len(p.Entries) == 0 {
		return nil, fmt.Errorf("计划至少需要一个任务")
	}
	var slots []PlanSlot
	for i, e := range p.Entries {
		if (e.TaskID == "") == (e.DailyPlanID == "") {
			return nil, fmt.Errorf("entry[%d]: must reference exactly one of taskId or dailyPlanId", i)
		}
		if p.Kind == domain.PlanDaily && (e.DailyPlanID != "" || e.Weekday != nil) {
			return nil, fmt.Errorf("entry[%d]: daily plan requires a single task without weekday", i)
		}
		if p.Kind == domain.PlanWeekly && (e.Weekday == nil || *e.Weekday < 0 || *e.Weekday > 6) {
			return nil, fmt.Errorf("entry[%d]: weekly plan entry requires weekday 0..6", i)
		}
		if e.DailyPlanID != "" {
			if e.DailyPlanID == p.ID || e.LocalTime != "" {
				return nil, fmt.Errorf("entry[%d]: invalid daily plan reference or time override", i)
			}
			ref, err := store.ReadPlan(ctx, q, e.DailyPlanID)
			if err != nil {
				return nil, err
			}
			if ref.Kind != domain.PlanDaily {
				return nil, fmt.Errorf("entry[%d]: only daily plans may be nested", i)
			}
			for _, child := range ref.Entries {
				if child.TaskID == "" || child.DailyPlanID != "" {
					return nil, fmt.Errorf("日计划不能嵌套日计划")
				}
				if e.Override != nil && slices.Contains(e.Override.RemovedSlotIDs, child.ID) {
					continue
				}
				slotTime := child.LocalTime
				if e.Override != nil && len(e.Override.TimeOverrides) > 0 {
					if ov := strings.TrimSpace(e.Override.TimeOverrides[child.ID]); ov != "" {
						slotTime = ov
					}
				}
				slots = append(slots, PlanSlot{EntryID: child.ID, ParentEntryID: e.ID, TaskID: child.TaskID, LocalTime: slotTime, Weekday: e.Weekday})
			}
		} else {
			slots = append(slots, PlanSlot{EntryID: e.ID, TaskID: e.TaskID, LocalTime: e.LocalTime, Weekday: e.Weekday})
		}
		if o := e.Override; o != nil {
			if len(o.InsertedTasks) > 0 && (p.Kind != domain.PlanWeekly || e.DailyPlanID == "") || len(o.CompositeTasks) > 0 && (p.Kind != domain.PlanWeekly || e.TaskID == "") {
				return nil, fmt.Errorf("entry[%d]: inserted tasks require a weekly daily-plan reference and composite tasks require a weekly single-task reference", i)
			}
			for j, extra := range slices.Concat(o.InsertedTasks, o.CompositeTasks) {
				id := extra.ID
				if id == "" {
					id = fmt.Sprintf("%s-extra-%d", e.ID, j)
				}
				slots = append(slots, PlanSlot{EntryID: id, ParentEntryID: e.ID, TaskID: extra.TaskID, LocalTime: extra.LocalTime, Weekday: e.Weekday, Inserted: true})
			}
		}
	}
	if len(slots) == 0 {
		return nil, fmt.Errorf("计划至少需要一个有效任务时段")
	}
	return slots, ValidateSlots(slots)
}

// ValidateSlots collects the whole day before suggesting a free time, including
// entries appearing after the collision. Prefer the later slot for equal distances.
func ValidateSlots(slots []PlanSlot) error {
	var days [7]map[string]int
	for _, s := range slots {
		if s.TaskID == "" || !hhmmPattern.MatchString(s.LocalTime) {
			return fmt.Errorf("任务与时间不能为空，时间格式应为 HH:MM (%q)", s.LocalTime)
		}
		if s.Weekday != nil && (*s.Weekday < 0 || *s.Weekday > 6) {
			return fmt.Errorf("weekday must be 0..6")
		}
		for day := range days {
			if s.Weekday != nil && *s.Weekday != day {
				continue
			}
			if days[day] == nil {
				days[day] = map[string]int{}
			}
			days[day][s.LocalTime]++
		}
	}
	for day, times := range days {
		for _, s := range slots {
			if times[s.LocalTime] < 2 {
				continue
			}
			at, _ := time.Parse("15:04", s.LocalTime)
			prefix := ""
			if s.Weekday != nil {
				prefix = "周" + string([]rune("日一二三四五六")[day]) + " "
			}
			for delta := 1; delta <= 720; delta++ {
				for _, offset := range []int{delta, -delta} {
					candidate := at.Add(time.Duration(offset) * time.Minute)
					clock := candidate.Format("15:04")
					if candidate.Minute()%5 == 0 && times[clock] == 0 {
						return fmt.Errorf("%s时间冲突：%s 已被占用，建议调整为 %s", prefix, s.LocalTime, clock)
					}
				}
			}
			return fmt.Errorf("%s时间冲突：%s 已被占用，已无空闲的 5 分钟时段", prefix, s.LocalTime)
		}
	}
	return nil
}

// FreezeTask builds an immutable RunSnapshot + SHA-256 hash from a stored SingleTask.
func (s *Service) FreezeTask(t domain.SingleTask) (domain.RunSnapshot, string, string, error) {
	snap := domain.RunSnapshot{
		TaskID:        t.ID,
		TaskName:      t.Name,
		TaskRevision:  t.Revision,
		Mode:          t.Mode,
		SchemaVersion: s.reg.SchemaVersion(),
		Visual:        t.Visual,
		RawTOML:       t.SourceContent,
	}
	compiled, err := s.compiler.CompileSnapshot(snap)
	if err != nil {
		return snap, "", "", err
	}
	snap.Compiled = &compiled
	b, err := json.Marshal(snap)
	if err != nil {
		return snap, "", "", err
	}
	sum := sha256.Sum256(b)
	return snap, string(b), hex.EncodeToString(sum[:]), nil
}

// FreezeEphemeral builds an immutable RunSnapshot for an Overview "一键长草" temporary run
// without modifying any stored template.
func (s *Service) FreezeEphemeral(name string, payload domain.VisualTaskPayload) (domain.RunSnapshot, string, string, error) {
	if strings.TrimSpace(name) == "" {
		name = "首页临时一键长草"
	}
	if err := s.reg.ValidateVisualPayload(&payload); err != nil {
		return domain.RunSnapshot{}, "", "", err
	}
	snap := domain.RunSnapshot{
		TaskName:      name,
		TaskRevision:  0,
		Mode:          domain.TaskModeVisual,
		SchemaVersion: payload.SchemaVersion,
		Visual:        &payload,
	}
	compiled, err := s.compiler.CompileVisual(payload)
	if err != nil {
		return domain.RunSnapshot{}, "", "", err
	}
	snap.Compiled = &compiled
	b, err := json.Marshal(snap)
	if err != nil {
		return domain.RunSnapshot{}, "", "", err
	}
	sum := sha256.Sum256(b)
	return snap, string(b), hex.EncodeToString(sum[:]), nil
}

func (s *Service) EnqueueEphemeralRun(ctx context.Context, name string, payload domain.VisualTaskPayload, requestKey string) (domain.Run, error) {
	_, snapJSON, snapHash, err := s.FreezeEphemeral(name, payload)
	if err != nil {
		return domain.Run{}, err
	}
	return s.insertImmediateRun(ctx, domain.OriginOverviewEphemeral, snapJSON, snapHash, requestKey)
}

func (s *Service) EnqueueManualRun(ctx context.Context, taskID string, requestKey string) (domain.Run, error) {
	t, err := s.store.GetSingleTask(ctx, taskID)
	if err != nil {
		return domain.Run{}, err
	}
	_, snapJSON, snapHash, err := s.FreezeTask(t)
	if err != nil {
		return domain.Run{}, err
	}
	return s.insertImmediateRun(ctx, domain.OriginManual, snapJSON, snapHash, requestKey)
}

func (s *Service) insertImmediateRun(ctx context.Context, origin domain.RunOrigin, snapJSON, snapHash, requestKey string) (domain.Run, error) {
	now := time.Now().UTC().UnixMilli()
	if requestKey == "" {
		requestKey = uuid.NewString()
	}
	run := domain.Run{
		ID:           "run-" + uuid.NewString()[:8],
		Origin:       origin,
		RequestKey:   requestKey,
		SnapshotJSON: snapJSON,
		SnapshotHash: snapHash,
		Status:       domain.RunQueued,
		AvailableAt:  now,
		CreatedAt:    now,
	}
	inserted, err := s.store.InsertRun(ctx, run)
	if err != nil {
		return domain.Run{}, err
	}
	if !inserted {
		return domain.Run{}, store.ErrConflict
	}
	return run, nil
}
