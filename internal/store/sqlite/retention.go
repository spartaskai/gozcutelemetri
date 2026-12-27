package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// DeleteBefore uses one short transaction per agent and per series: arriving batches do not have to
// wait long, and every statement is a range of the primary key.
func (s *Store) DeleteBefore(ctx context.Context, step time.Duration, before time.Time) error {
	agents, err := s.ids(ctx, `SELECT id FROM agents`)
	if err != nil {
		return fmt.Errorf("list agents: %w", err)
	}
	series, err := s.ids(ctx, `SELECT id FROM series`)
	if err != nil {
		return fmt.Errorf("list series: %w", err)
	}
	for _, part := range []struct {
		statement string
		ids       []int64
	}{
		{`DELETE FROM http_totals WHERE agent_id = ? AND step = ? AND start < ?`, agents},
		{`DELETE FROM latency_counts WHERE agent_id = ? AND step = ? AND start < ?`, agents},
		{`DELETE FROM metric_totals WHERE series_id = ? AND step = ? AND start < ?`, series},
	} {
		for _, id := range part.ids {
			if _, err := s.write.ExecContext(ctx, part.statement, id, seconds(step), before.Unix()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) ids(ctx context.Context, query string) ([]int64, error) {
	rows, err := s.read.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) DeleteUnused(ctx context.Context, now, streamsBefore time.Time) error {
	if _, err := s.write.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
		return fmt.Errorf("sessions: %w", err)
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM streams WHERE used_at < ?`, streamsBefore.Unix()); err != nil {
		return fmt.Errorf("streams: %w", err)
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM series
		WHERE NOT EXISTS (SELECT 1 FROM metric_totals WHERE series_id = series.id)`); err != nil {
		return fmt.Errorf("series: %w", err)
	}
	return nil
}

func (s *Store) OldestBucket(ctx context.Context, step time.Duration) (time.Time, error) {
	var oldest sql.NullInt64
	err := s.read.QueryRowContext(ctx, `SELECT MIN(start) FROM (
		SELECT (SELECT MIN(start) FROM http_totals WHERE agent_id = agents.id AND step = ?1) AS start FROM agents
		UNION ALL SELECT (SELECT MIN(start) FROM metric_totals WHERE series_id = series.id AND step = ?1) FROM series)`,
		seconds(step)).Scan(&oldest)
	if err != nil || !oldest.Valid {
		return time.Time{}, err
	}
	return time.Unix(oldest.Int64, 0).UTC(), nil
}

func (s *Store) Shrink(ctx context.Context) (int64, error) {
	// The pages are freed while the rows of this statement are read.
	rows, err := s.write.QueryContext(ctx, `PRAGMA incremental_vacuum`)
	if err != nil {
		return 0, fmt.Errorf("free pages: %w", err)
	}
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("free pages: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("free pages: %w", err)
	}
	// Moves the changes from the write-ahead log into the file and empties the log.
	var busy, logged, moved int64
	if err := s.write.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved); err != nil {
		return 0, fmt.Errorf("checkpoint: %w", err)
	}
	var pages, pageSize int64
	if err := s.write.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, fmt.Errorf("count pages: %w", err)
	}
	if err := s.write.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, fmt.Errorf("read page size: %w", err)
	}
	return pages * pageSize, nil
}
