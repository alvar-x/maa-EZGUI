package coordinator

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestAttemptRetention(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	must(t, err)
	defer db.Close()
	base := t.TempDir()
	now := time.Now().Truncate(time.Second)
	old := now.Add(-31 * 24 * time.Hour)
	makeDir := func(when time.Time) string {
		id := uuid.NewString()
		path := filepath.Join(base, id)
		must(t, os.Mkdir(path, 0700))
		must(t, os.Chtimes(path, when, when))
		return id
	}
	active, unresolved, evidence, recognition := makeDir(old), makeDir(old), makeDir(old), makeDir(old)
	expired, resolved, attemptEvidence := makeDir(old), makeDir(old), makeDir(old)
	for _, id := range []string{unresolved, recognition, resolved} {
		_, err := db.InsertRun(ctx, domain.Run{ID: id, Origin: domain.OriginManual, Status: domain.RunSucceeded})
		must(t, err)
		attempt := domain.Attempt{ID: id, RunID: id, Status: domain.AttemptSucceeded}
		if id == unresolved {
			attempt.EvidencePath = filepath.Join(attemptEvidence, "evidence")
		}
		must(t, db.CreateAttempt(ctx, attempt))
	}
	must(t, db.UpsertStepResult(ctx, domain.StepResult{AttemptID: recognition, TaskType: "Depot", Ordinal: 1, Status: domain.StepSucceeded, Confidence: domain.ConfidenceHigh}))
	must(t, db.InsertIncident(ctx, domain.Incident{ID: "open", AttemptID: unresolved, EvidencePath: filepath.Join(base, evidence, "evidence", "open")}))
	stamp := now.UnixMilli()
	must(t, db.InsertIncident(ctx, domain.Incident{ID: "done", AttemptID: resolved, ResolvedAt: &stamp}))
	other := filepath.Join(base, "maa-files")
	must(t, os.Mkdir(other, 0700))
	must(t, os.Chtimes(other, old, old))
	link := uuid.NewString()
	must(t, os.Symlink(other, filepath.Join(base, link)))
	state := &actor{Config: Config{Store: db, AttemptsDir: base, Clock: &testClock{now: now}}, ctx: ctx, active: &execution{attempt: domain.Attempt{ID: active}}}
	state.scheduleCleanup()
	state.workers.Wait()
	assertExists := func(id string, want bool) {
		t.Helper()
		_, err := os.Lstat(filepath.Join(base, id))
		if want && err != nil || !want && !os.IsNotExist(err) {
			t.Fatalf("%s want exists=%v, stat: %v", id, want, err)
		}
	}
	assertExists(expired, false)
	assertExists(resolved, false)
	for _, id := range []string{active, unresolved, evidence, attemptEvidence, recognition, link, "maa-files"} {
		assertExists(id, true)
	}

	var recent []string
	for i := 0; i < 101; i++ {
		recent = append(recent, makeDir(now.Add(-time.Duration(i)*time.Hour)))
	}
	state.Clock = &testClock{now: now.Add(24 * time.Hour)}
	state.scheduleCleanup()
	state.workers.Wait()
	for i, id := range recent {
		assertExists(id, i < 100)
	}
	for _, id := range []string{active, unresolved, evidence, attemptEvidence, recognition, link, "maa-files"} {
		assertExists(id, true)
	}
}
