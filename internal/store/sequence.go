package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

func marshalOverride(o *domain.PlanEntryOverride) (any, error) {
	if o == nil {
		return nil, nil
	}
	b, err := json.Marshal(o)
	return string(b), err
}

func (s *Store) GetActiveSequence(ctx context.Context) (seq domain.ActiveSequence, err error) {
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		var readErr error
		seq, readErr = ReadActiveSequence(ctx, tx)
		return readErr
	})
	return
}

func ReadActiveSequence(ctx context.Context, tx *sql.Tx) (domain.ActiveSequence, error) {
	seq := domain.ActiveSequence{Blocks: []domain.SequenceBlock{}, RepeatMode: domain.RepeatLoop}
	err := tx.QueryRowContext(ctx, `SELECT revision,timezone,CASE WHEN legacy_repeat THEN '' ELSE repeat_mode END,last_expanded_at,updated_at FROM active_sequence WHERE id=1`).Scan(&seq.Revision, &seq.Timezone, &seq.RepeatMode, &seq.LastExpandedAt, &seq.UpdatedAt)
	if err != nil {
		return seq, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,position,kind,ref_id,name,repeat_mode,coalesce(start_date,''),coalesce(end_date,''),coalesce(local_time,''),weekday,status,override_json,color_ratio FROM sequence_block ORDER BY position,id`)
	if err != nil {
		return seq, err
	}
	defer rows.Close()
	for rows.Next() {
		var b domain.SequenceBlock
		var override sql.NullString
		if err := rows.Scan(&b.ID, &b.Position, &b.Kind, &b.RefID, &b.Name, &b.RepeatMode, &b.StartDate, &b.EndDate, &b.LocalTime, &b.Weekday, &b.Status, &override, &b.ColorRatio); err != nil {
			return seq, err
		}
		if override.Valid {
			if err := json.Unmarshal([]byte(override.String), &b.Override); err != nil {
				return seq, err
			}
		}
		seq.Blocks = append(seq.Blocks, b)
	}
	return seq, rows.Err()
}

func (s *Store) SaveActiveSequence(ctx context.Context, seq domain.ActiveSequence, expectedRevision int) (domain.ActiveSequence, error) {
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		return SaveActiveSequenceTx(ctx, tx, &seq, expectedRevision, time.Now().UnixMilli())
	})
	if err != nil {
		return domain.ActiveSequence{}, err
	}
	return seq, nil
}

// SaveActiveSequenceTx lets Apply validate and persist against one snapshot.
func SaveActiveSequenceTx(ctx context.Context, tx *sql.Tx, seq *domain.ActiveSequence, expectedRevision int, now int64) error {
	seq.Timezone = cmp.Or(seq.Timezone, "Asia/Shanghai")

	err := tx.QueryRowContext(ctx, `UPDATE active_sequence SET revision=revision+1,timezone=?,repeat_mode=?,legacy_repeat=?,last_expanded_at=?,updated_at=?
 WHERE id=1 AND (?<=0 OR revision=?) RETURNING revision`, seq.Timezone, cmp.Or(seq.RepeatMode, domain.RepeatLoop), seq.RepeatMode == "", now, now, expectedRevision, expectedRevision).Scan(&seq.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	seq.UpdatedAt, seq.LastExpandedAt = now, now
	seq.Blocks = slices.Clone(seq.Blocks)
	if seq.Blocks == nil {
		seq.Blocks = []domain.SequenceBlock{}
	}
	for i := range seq.Blocks {
		b := &seq.Blocks[i]
		if b.ID == "" {
			b.ID = "block-" + uuid.NewString()
		}
		b.Status = cmp.Or(b.Status, "pending")
		b.RepeatMode = cmp.Or(b.RepeatMode, domain.RepeatLoop)
	}
	return saveBlocks(ctx, tx, seq.Blocks)
}

// DetachSequenceBlocksTx lets Apply project the actual snapshot IDs in its
// returned timeline before it commits lifecycle changes.
func DetachSequenceBlocksTx(ctx context.Context, tx *sql.Tx, blocks []domain.SequenceBlock) error {
	return newSnapshotWriter(ctx, tx).detachBlocks(blocks)
}

func saveBlocks(ctx context.Context, tx *sql.Tx, blocks []domain.SequenceBlock) error {
	if err := DetachSequenceBlocksTx(ctx, tx, blocks); err != nil {
		return err
	}
	if err := replaceBlocks(ctx, tx, blocks); err != nil {
		return err
	}
	return pruneOrphanedEphemeralsTx(ctx, tx)
}

func replaceBlocks(ctx context.Context, tx *sql.Tx, blocks []domain.SequenceBlock) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM sequence_block"); err != nil {
		return err
	}
	for i := range blocks {
		b := &blocks[i]
		b.Position = i
		override, err := marshalOverride(b.Override)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sequence_block(id,position,kind,ref_id,name,repeat_mode,start_date,end_date,local_time,weekday,status,override_json,color_ratio)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, b.ID, i, b.Kind, b.RefID, b.Name, b.RepeatMode, nullStr(b.StartDate), nullStr(b.EndDate), nullStr(b.LocalTime), b.Weekday, b.Status, override, b.ColorRatio)
		if err != nil {
			return err
		}
	}
	return nil
}

// AdvanceSequence commits lifecycle changes and the expansion cursor with the queued runs.
// A cursor-only tick must not invalidate an editor's expected revision, and a stale revision
// never overwrites a concurrent Apply.
func AdvanceSequence(ctx context.Context, tx *sql.Tx, seq domain.ActiveSequence, now int64, changed bool) error {
	if changed {
		anchor := now
		if seq.RepeatMode != "" {
			anchor = seq.UpdatedAt
		}
		res, err := tx.ExecContext(ctx, `UPDATE active_sequence SET revision=revision+1,updated_at=? WHERE id=1 AND revision=?`, anchor, seq.Revision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrConflict
		}
		if err := saveBlocks(ctx, tx, slices.Clone(seq.Blocks)); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE active_sequence SET last_expanded_at=max(last_expanded_at,?) WHERE id=1 AND (? OR revision=?)`, now, changed, seq.Revision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// DateScheduleInstance stores a bounded calendar with optional weekday filters on its entries.
type DateScheduleInstance = domain.DateScheduleInstance

func (s *Store) SaveDateScheduleInstance(ctx context.Context, d *DateScheduleInstance) error {
	saved := *d
	if err := s.WithTx(ctx, func(tx *sql.Tx) error { return SaveDateScheduleTx(ctx, tx, &saved) }); err != nil {
		return err
	}
	*d = saved
	return nil
}

func SaveDateScheduleTx(ctx context.Context, tx *sql.Tx, d *DateScheduleInstance) error {
	// Consumed calendars are tombstones. A client retry may still carry IDs
	// that were collected when the completed block left the sequence.
	var consumed bool
	err := tx.QueryRowContext(ctx, "SELECT consumed FROM date_schedule_instance WHERE id=?", d.ID).Scan(&consumed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if consumed {
		existing, err := ReadDateScheduleInstance(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		*d = existing
		return pruneOrphanedEphemeralsTx(ctx, tx)
	}
	d.Entries = slices.Clone(d.Entries)
	if err := newSnapshotWriter(ctx, tx).detachEntries(d.Entries); err != nil {
		return err
	}
	entries, err := json.Marshal(d.Entries)
	if err != nil {
		return err
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = time.Now().UnixMilli()
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO date_schedule_instance(id,name,start_date,end_date,entries_json,consumed,created_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,start_date=excluded.start_date,end_date=excluded.end_date,entries_json=excluded.entries_json,consumed=excluded.consumed RETURNING created_at`, d.ID, d.Name, d.StartDate, d.EndDate, string(entries), d.Consumed, d.CreatedAt).Scan(&d.CreatedAt)
	if err != nil {
		return err
	}
	return pruneOrphanedEphemeralsTx(ctx, tx)
}

func (s *Store) GetDateScheduleInstance(ctx context.Context, id string) (DateScheduleInstance, error) {
	return ReadDateScheduleInstance(ctx, s.db, id)
}

func ReadDateScheduleInstance(ctx context.Context, q Queryer, id string) (DateScheduleInstance, error) {
	var d DateScheduleInstance
	var raw string
	err := q.QueryRowContext(ctx, `SELECT id,name,start_date,end_date,entries_json,consumed,created_at FROM date_schedule_instance WHERE id=?`, id).Scan(&d.ID, &d.Name, &d.StartDate, &d.EndDate, &raw, &d.Consumed, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	err = json.Unmarshal([]byte(raw), &d.Entries)
	return d, err
}
