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

// SaveBatch implements ports.BatchStore. The duplicate mark and the totals are in one transaction:
// totals are added up, so storing a batch twice would count it twice.
func (s *Store) SaveBatch(ctx context.Context, agentID int64, stream string, seq uint64, r domain.Rollup, c ports.Contact) (bool, error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	fresh, err := markDone(ctx, tx, agentID, stream, seq, c.At)
	if err != nil {
		return false, err
	}
	var refused int64
	if fresh {
		if refused, err = addTotals(ctx, tx, agentID, r); err != nil {
			return false, err
		}
	} else {
		r = domain.Rollup{} // nothing of it counts again
	}
	if err := saveContact(ctx, tx, agentID, r, refused, c); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return fresh, nil
}

// markDone returns false when the stream is already at seq or further. Batches of a stream arrive in
// order, so one number per stream is enough.
func markDone(ctx context.Context, tx *sql.Tx, agentID int64, stream string, seq uint64, at time.Time) (bool, error) {
	var last int64
	err := tx.QueryRowContext(ctx, `SELECT last_seq FROM streams WHERE agent_id = ? AND stream = ?`, agentID, stream).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read stream: %w", err)
	}
	if err == nil && int64(seq) <= last {
		return false, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO streams (agent_id, stream, last_seq, used_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (agent_id, stream) DO UPDATE SET last_seq = excluded.last_seq, used_at = excluded.used_at`,
		agentID, stream, int64(seq), at.Unix())
	if err != nil {
		return false, fmt.Errorf("mark batch: %w", err)
	}
	return true, nil
}

func addTotals(ctx context.Context, tx *sql.Tx, agentID int64, r domain.Rollup) (refused int64, err error) {
	if err := addHTTP(ctx, tx, agentID, r.HTTP); err != nil {
		return 0, fmt.Errorf("add requests: %w", err)
	}
	if err := addLatency(ctx, tx, agentID, r.Latency); err != nil {
		return 0, fmt.Errorf("add latency: %w", err)
	}
	if err := addErrors(ctx, tx, agentID, r.Errors); err != nil {
		return 0, fmt.Errorf("add errors: %w", err)
	}
	if refused, err = addMetrics(ctx, tx, agentID, r.Metrics); err != nil {
		return 0, fmt.Errorf("add metrics: %w", err)
	}
	return refused, nil
}

func addHTTP(ctx context.Context, tx *sql.Tx, agentID int64, totals map[domain.HTTPKey]domain.HTTPTotals) error {
	if len(totals) == 0 {
		return nil
	}
	add, err := tx.PrepareContext(ctx, `INSERT INTO http_totals (agent_id, step, source, start, class, requests, bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, step, start, source, class) DO UPDATE SET
			requests = requests + excluded.requests, bytes = bytes + excluded.bytes`)
	if err != nil {
		return err
	}
	defer add.Close()
	for k, t := range totals {
		if _, err := add.ExecContext(ctx, agentID, seconds(k.Step), k.Source, k.Start.Unix(), int(k.Class), t.Requests, t.Bytes); err != nil {
			return err
		}
	}
	return nil
}

func addLatency(ctx context.Context, tx *sql.Tx, agentID int64, counts map[domain.LatencyKey]int64) error {
	if len(counts) == 0 {
		return nil
	}
	add, err := tx.PrepareContext(ctx, `INSERT INTO latency_counts (agent_id, step, source, start, bound, requests)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, step, start, source, bound) DO UPDATE SET requests = requests + excluded.requests`)
	if err != nil {
		return err
	}
	defer add.Close()
	for k, n := range counts {
		if _, err := add.ExecContext(ctx, agentID, seconds(k.Step), k.Source, k.Start.Unix(), k.Bound, n); err != nil {
			return err
		}
	}
	return nil
}

func addMetrics(ctx context.Context, tx *sql.Tx, agentID int64, totals map[domain.MetricKey]domain.MetricTotals) (refused int64, err error) {
	if len(totals) == 0 {
		return 0, nil
	}
	ids, err := newSeriesIDs(ctx, tx, agentID)
	if err != nil {
		return 0, err
	}
	add, err := tx.PrepareContext(ctx, `INSERT INTO metric_totals (series_id, step, start, samples, total, last, last_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (series_id, step, start) DO UPDATE SET
			samples = samples + excluded.samples, total = total + excluded.total,
			last = CASE WHEN excluded.last_ms >= last_ms THEN excluded.last ELSE last END,
			last_ms = MAX(last_ms, excluded.last_ms)`)
	if err != nil {
		return 0, err
	}
	defer add.Close()
	for k, t := range totals {
		id, ok, err := ids.get(ctx, k.Name, k.Label)
		if err != nil {
			return 0, err
		}
		if !ok {
			if k.Step == domain.StepMinute { // every sample is in the hour totals too; count it once
				refused += t.Count
			}
			continue
		}
		if _, err := add.ExecContext(ctx, id, seconds(k.Step), k.Start.Unix(), t.Count, t.Sum, t.Last, t.LastAt.UnixMilli()); err != nil {
			return 0, err
		}
	}
	return refused, nil
}

type seriesKey struct {
	name  domain.MetricName
	label string
}

// seriesIDs finds or creates the series of one agent, up to MaxSeriesPerAgent.
type seriesIDs struct {
	tx      *sql.Tx
	agentID int64
	known   map[seriesKey]int64
}

func newSeriesIDs(ctx context.Context, tx *sql.Tx, agentID int64) (*seriesIDs, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, label FROM series WHERE agent_id = ?`, agentID)
	if err != nil {
		return nil, fmt.Errorf("list series: %w", err)
	}
	defer rows.Close()
	s := &seriesIDs{tx: tx, agentID: agentID, known: map[seriesKey]int64{}}
	for rows.Next() {
		var id int64
		var k seriesKey
		if err := rows.Scan(&id, &k.name, &k.label); err != nil {
			return nil, fmt.Errorf("read series: %w", err)
		}
		s.known[k] = id
	}
	return s, rows.Err()
}

func (s *seriesIDs) get(ctx context.Context, name domain.MetricName, label string) (id int64, ok bool, err error) {
	k := seriesKey{name, label}
	if id, ok := s.known[k]; ok {
		return id, true, nil
	}
	if len(s.known) >= MaxSeriesPerAgent {
		return 0, false, nil
	}
	err = s.tx.QueryRowContext(ctx, `INSERT INTO series (agent_id, name, label) VALUES (?, ?, ?) RETURNING id`,
		s.agentID, name, label).Scan(&id)
	if err != nil {
		return 0, false, fmt.Errorf("create series: %w", err)
	}
	s.known[k] = id
	return id, true, nil
}

func saveContact(ctx context.Context, tx *sql.Tx, agentID int64, r domain.Rollup, refused int64, c ports.Contact) error {
	report, err := json.Marshal(c.Report)
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE agents SET last_seen_ms = ?, clock_offset_ms = ?, report = ?,
			newest_record_ms = NULLIF(MAX(COALESCE(newest_record_ms, 0), COALESCE(?, 0)), 0),
			out_of_range = out_of_range + ?, series_refused = series_refused + ?
		WHERE id = ?`,
		c.At.UnixMilli(), c.ClockOffset.Milliseconds(), string(report), toMillis(r.NewestRecord), r.OutOfRange, refused, agentID)
	if err != nil {
		return fmt.Errorf("save contact: %w", err)
	}
	return nil
}
