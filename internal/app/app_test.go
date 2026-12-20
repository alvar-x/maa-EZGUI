package app

import (
	"context"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

func TestSchedulerLastOnceRemoveDoesNotResumeLegacy(t *testing.T) {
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
	s := newScheduler(st, svc, nil)
	start := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)
	legacy, err := st.GetScheduleByPlan(ctx, "plan-daily-default")
	if err != nil {
		t.Fatal(err)
	}
	legacy.Enabled, legacy.Timezone, legacy.LastExpandedAt = true, "UTC", start.UnixMilli()
	if _, err := st.UpdateSchedule(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	// A pristine installation still runs the legacy 07:30 slot.
	if n, err := s.expand(ctx, start.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("legacy expansion: %d %v", n, err)
	}
	seq := domain.ActiveSequence{Timezone: "UTC", Blocks: []domain.SequenceBlock{{
		Kind: domain.SeqBlockSingle, RefID: "task-bili-daily", LocalTime: "09:00", RepeatMode: domain.RepeatOnceRemove,
	}}}
	if _, err := s.active.Apply(ctx, seq, 1, start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.expand(ctx, start.Add(3*time.Hour)); err != nil || n != 1 {
		t.Fatalf("sequence expansion: %d %v", n, err)
	}
	after, err := st.GetActiveSequence(ctx)
	if err != nil || len(after.Blocks) != 0 || after.Revision <= 1 {
		t.Fatalf("last block not removed: %+v %v", after, err)
	}
	if n, err := s.expand(ctx, start.Add(13*time.Hour)); err != nil || n != 0 {
		t.Fatalf("legacy 19:30 slot resumed after removal: %d %v", n, err)
	}
}

func TestOnlineBackup(t *testing.T) {
	cfg := Config{DataDir: t.TempDir()}
	ctx := t.Context()
	st, err := store.Open(cfg.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSetting(ctx, "sentinel", "1"); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, cfg, cfg.dbPath()); err == nil {
		t.Fatal("allowed overwrite of live database")
	}
	dest := cfg.DataDir + "/snapshot.db"
	if err := Backup(ctx, cfg, dest); err != nil {
		t.Fatal(err)
	}
	backup, err := store.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	if v, err := backup.GetSetting(ctx, "sentinel"); err != nil || v != "1" {
		t.Fatal(v, err)
	}
}

func TestSchedulerRestartAcrossMidnight(t *testing.T) {
	path := t.TempDir() + "/panel.db"
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	open := func() (scheduler, *task.Service) {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		svc := task.NewService(st, reg, task.NewCompiler(reg))
		return newScheduler(st, svc, nil), svc
	}
	s, svc := open()
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Shanghai local time is 23:59:43. Both midnight slots fall during downtime.
	start := time.Date(2026, 1, 1, 15, 59, 43, 0, time.UTC)
	seq := domain.ActiveSequence{Timezone: "Asia/Shanghai", RepeatMode: domain.RepeatLoop, Blocks: []domain.SequenceBlock{{
		ID: "night", Kind: domain.SeqBlockSingle, RefID: "task-bili-daily", LocalTime: "00:00",
	}}}
	if _, err := s.active.Apply(t.Context(), seq, 1, start); err != nil {
		t.Fatal(err)
	}
	if err := s.st.Close(); err != nil {
		t.Fatal(err)
	}
	midnight := start.Add(17 * time.Second)
	if !nextMinute(start).Equal(midnight) || !nextMinute(midnight).Equal(midnight.Add(time.Minute)) {
		t.Fatal("scheduler is not aligned to wall-clock minutes")
	}
	for _, at := range []time.Time{midnight.Add(24*time.Hour + 13*time.Second), midnight.Add(25 * time.Hour)} {
		s, _ := open()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		drains := 0
		s.run(ctx, func() time.Time { return at }, func(context.Context) error {
			drains++
			cancel()
			return nil
		})
		cancel()
		var count int
		var first, last int64
		err := s.st.DB().QueryRow("SELECT COUNT(*),MIN(scheduled_at),MAX(scheduled_at) FROM run WHERE origin='schedule' AND status='queued'").Scan(&count, &first, &last)
		if err != nil || drains != 1 || count != 2 || first != midnight.UnixMilli() || last != midnight.Add(24*time.Hour).UnixMilli() {
			t.Fatalf("restart %v: drains=%d count=%d slots=%d..%d err=%v", at, drains, count, first, last, err)
		}
		if err := s.st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
