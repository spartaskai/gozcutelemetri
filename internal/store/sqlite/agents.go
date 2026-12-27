package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

func (s *Store) CreateAgent(ctx context.Context, name string, key ports.AgentKey, at time.Time) error {
	_, err := s.write.ExecContext(ctx, `INSERT INTO agents (name, key_id, key_hash, created_at) VALUES (?, ?, ?, ?)`,
		name, key.ID, key.Hash, at.Unix())
	if isUniqueViolation(err) {
		return domain.ErrConflict
	}
	return err
}

func (s *Store) ReplaceAgentKey(ctx context.Context, name string, key ports.AgentKey) error {
	result, err := s.write.ExecContext(ctx, `UPDATE agents SET key_id = ?, key_hash = ? WHERE name = ?`, key.ID, key.Hash, name)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed == 0 {
		return domain.ErrNotFound
	}
	return err
}

func (s *Store) AgentByKey(ctx context.Context, keyID string) (id int64, hash []byte, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT id, key_hash FROM agents WHERE key_id = ?`, keyID).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, domain.ErrNotFound
	}
	return id, hash, err
}

func (s *Store) ListAgents(ctx context.Context) ([]ports.Agent, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, name, last_seen_ms, newest_record_ms, clock_offset_ms,
		out_of_range, series_refused, report FROM agents ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var agents []ports.Agent
	for rows.Next() {
		var a ports.Agent
		var seen, newest sql.NullInt64
		var offset int64
		var report string
		if err := rows.Scan(&a.ID, &a.Name, &seen, &newest, &offset, &a.OutOfRange, &a.SeriesRefused, &report); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(report), &a.Report); err != nil {
			return nil, fmt.Errorf("report of %s: %w", a.Name, err)
		}
		a.LastSeenAt, a.NewestRecordAt = fromMillis(seen), fromMillis(newest)
		a.ClockOffset = time.Duration(offset) * time.Millisecond
		agents = append(agents, a)
	}
	return agents, rows.Err()
}

func (s *Store) PasswordHash(ctx context.Context) (hash string, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT hash FROM panel_password WHERE id = 1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	return hash, err
}

func (s *Store) SetPasswordHash(ctx context.Context, hash string) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO panel_password (id, hash) VALUES (1, ?)
		ON CONFLICT (id) DO UPDATE SET hash = excluded.hash`, hash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateSession(ctx context.Context, tokenHash []byte, expiresAt time.Time) error {
	_, err := s.write.ExecContext(ctx, `INSERT INTO sessions (token_hash, expires_at) VALUES (?, ?)`, tokenHash, expiresAt.Unix())
	return err
}

func (s *Store) SessionValid(ctx context.Context, tokenHash []byte, now time.Time) (valid bool, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = ? AND expires_at > ?)`,
		tokenHash, now.Unix()).Scan(&valid)
	return valid, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}
