package files

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PG stores file bodies in Postgres (table `files`, migration 008_files.sql).
type PG struct{ pool *pgxpool.Pool }

var _ Store = (*PG)(nil)

// NewPG returns a Postgres-backed store.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

func (s *PG) Put(ctx context.Context, f File, data []byte) (File, error) {
	f, err := prepare(f, len(data))
	if err != nil {
		return File{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return File{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialise a user's uploads so the quota check cannot be raced.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "files:"+f.UserID); err != nil {
		return File{}, err
	}
	var used int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(size),0) FROM files WHERE user_id = $1`, f.UserID).Scan(&used); err != nil {
		return File{}, err
	}
	if used+f.Size > MaxUserBytes {
		return File{}, ErrQuota
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO files (id, user_id, name, mime, size, task_id, thread_id, created_at, data)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		f.ID, f.UserID, f.Name, f.Mime, f.Size, f.TaskID, f.ThreadID, f.CreatedAt, data); err != nil {
		return File{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return File{}, err
	}
	return f, nil
}

func (s *PG) Get(ctx context.Context, userID, id string) (File, []byte, error) {
	var f File
	var data []byte
	var created time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, name, mime, size, task_id, thread_id, created_at, data FROM files WHERE user_id = $1 AND id = $2`,
		userID, id).Scan(&f.ID, &f.UserID, &f.Name, &f.Mime, &f.Size, &f.TaskID, &f.ThreadID, &created, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return File{}, nil, ErrNotFound
	}
	if err != nil {
		return File{}, nil, err
	}
	f.CreatedAt = created.UTC()
	return f, data, nil
}

func (s *PG) List(ctx context.Context, userID, threadID string) ([]File, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, name, mime, size, task_id, thread_id, created_at FROM files
		 WHERE user_id = $1 AND ($2 = '' OR thread_id = $2) ORDER BY created_at DESC, id LIMIT 1000`, userID, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []File{}
	for rows.Next() {
		var f File
		var created time.Time
		if err := rows.Scan(&f.ID, &f.UserID, &f.Name, &f.Mime, &f.Size, &f.TaskID, &f.ThreadID, &created); err != nil {
			return nil, err
		}
		f.CreatedAt = created.UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PG) Delete(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM files WHERE user_id = $1 AND id = $2`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUser removes every file the user owns.
func (s *PG) DeleteUser(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM files WHERE user_id = $1`, userID)
	return err
}
