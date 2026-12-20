package store

import (
	"context"
	"database/sql"
	"errors"
)

type UpdateCandidate struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Version      string `json:"version"`
	IdentityHash string `json:"identityHash"`
	FirstSeenAt  int64  `json:"firstSeenAt"`
	EligibleAt   int64  `json:"eligibleAt"`
	Status       string `json:"status"`
	Error        string `json:"error"`
	UpdatedAt    int64  `json:"updatedAt"`
	PreviousID   string `json:"-"`
	Manifest     string `json:"-"`
}

func (s *Store) SaveUpdate(ctx context.Context, c UpdateCandidate) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO update_candidate(id,kind,identity_hash,manifest_json,first_seen_at,eligible_at,status,previous_id,error,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET manifest_json=excluded.manifest_json,status=excluded.status,previous_id=excluded.previous_id,error=excluded.error,updated_at=excluded.updated_at`,
		c.ID, c.Kind, c.IdentityHash, c.Manifest, c.FirstSeenAt, c.EligibleAt, c.Status, c.PreviousID, c.Error, c.UpdatedAt)
	return err
}

const candidateFields = `SELECT id,kind,identity_hash,manifest_json,json_extract(manifest_json,'$.version'),first_seen_at,eligible_at,status,coalesce(previous_id,''),coalesce(error,''),updated_at FROM update_candidate `

func scanCandidate(row scanner) (UpdateCandidate, error) {
	var c UpdateCandidate
	err := row.Scan(&c.ID, &c.Kind, &c.IdentityHash, &c.Manifest, &c.Version, &c.FirstSeenAt, &c.EligibleAt, &c.Status, &c.PreviousID, &c.Error, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}
func (s *Store) UpdateByID(ctx context.Context, id string) (UpdateCandidate, error) {
	return scanCandidate(s.db.QueryRowContext(ctx, candidateFields+"WHERE id=?", id))
}
func (s *Store) UpdateByHash(ctx context.Context, kind, hash string) (UpdateCandidate, error) {
	return scanCandidate(s.db.QueryRowContext(ctx, candidateFields+"WHERE kind=? AND identity_hash=?", kind, hash))
}
func (s *Store) LatestUpdate(ctx context.Context, kind string) (UpdateCandidate, error) {
	return scanCandidate(s.db.QueryRowContext(ctx, candidateFields+"WHERE kind=? ORDER BY updated_at DESC,rowid DESC LIMIT 1", kind))
}
func (s *Store) UpdateHistory(ctx context.Context) ([]UpdateCandidate, error) {
	rows, err := s.db.QueryContext(ctx, candidateFields+"WHERE status IN ('active','failed','rolled_back') ORDER BY updated_at DESC,rowid DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UpdateCandidate{}
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
