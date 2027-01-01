package coordinator

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

// Snapshot the directory names on the actor before another attempt can start.
// Stat and removal run off the actor, at most once per day.
func (state *actor) scheduleCleanup() {
	now := state.Clock.Now()
	if now.Before(state.nextCleanup) {
		return
	}
	state.nextCleanup = now.Add(24 * time.Hour)
	root, err := os.OpenRoot(state.AttemptsDir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		report(err)
		return
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		root.Close()
		report(err)
		return
	}
	activeID := state.state.ActiveAttemptID
	if state.active != nil {
		activeID = state.active.attempt.ID
	}
	state.workers.Go(func() {
		defer root.Close()
		report(cleanupAttempts(state.ctx, state.Store, root, entries, activeID, now))
	})
}

func cleanupAttempts(ctx context.Context, db *store.Store, root *os.Root, entries []fs.DirEntry, activeID string, now time.Time) error {
	var dirs []fs.FileInfo
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 36 || uuid.Validate(entry.Name()) != nil {
			continue
		}
		info, err := root.Lstat(entry.Name())
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs = append(dirs, info)
		}
	}
	// ReadDir is name-sorted, so equal modification times have a stable order.
	slices.SortStableFunc(dirs, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	cutoff := now.Add(-30 * 24 * time.Hour)
	if len(dirs) <= 100 && (len(dirs) == 0 || !dirs[len(dirs)-1].ModTime().Before(cutoff)) {
		return nil
	}

	// Recognition is read from logs. Keep the latest successful attempt for
	// each recognition type, even when it predates the retention window.
	rows, err := db.DB().QueryContext(ctx, `SELECT coalesce(attempt_id,''),coalesce(evidence_path,'')
		FROM incident WHERE resolved_at IS NULL
		UNION ALL SELECT a.id,a.evidence_path FROM attempt a JOIN incident i ON i.attempt_id=a.id
			WHERE i.resolved_at IS NULL AND a.evidence_path IS NOT NULL
		UNION ALL SELECT id,'' FROM (
			SELECT a.id,row_number() OVER (PARTITION BY s.task_type ORDER BY a.finished_at DESC,a.id DESC) AS n
			FROM attempt a JOIN step_result s ON s.attempt_id=a.id
			WHERE a.status='succeeded' AND s.task_type IN ('Depot','OperBox','Recruit')
		) WHERE n=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	keep := map[string]bool{activeID: true}
	for rows.Next() {
		var id, evidence string
		if err := rows.Scan(&id, &evidence); err != nil {
			return err
		}
		keep[id] = true
		if rel, err := filepath.Rel(root.Name(), evidence); err == nil && filepath.IsLocal(rel) {
			evidence = rel
		}
		if filepath.IsLocal(evidence) {
			id, _, _ := strings.Cut(filepath.Clean(evidence), string(filepath.Separator))
			keep[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, dir := range dirs {
		if keep[dir.Name()] || (i < 100 && !dir.ModTime().Before(cutoff)) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := root.RemoveAll(dir.Name()); err != nil {
			return err
		}
	}
	return nil
}
