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

// failureFilter is the condition of a ports.FailureFilter.
const failureFilter = ` agent_id = ?1 AND start >= ?2 AND last_ms >= ?3 AND (?4 = '' OR client = ?4)
	AND status IN (SELECT value FROM json_each(?5)) `

func (s *Store) queryFailures(ctx context.Context, query string, agentID int64, f ports.FailureFilter, more ...any) (*sql.Rows, error) {
	statuses, err := json.Marshal(f.Statuses)
	if err != nil {
		return nil, fmt.Errorf("encode statuses: %w", err)
	}
	args := []any{agentID, domain.BucketAt(f.Since, domain.StepErrors).Start.Unix(), f.Since.UnixMilli(), f.Client, string(statuses)}
	return s.read.QueryContext(ctx, query, append(args, more...)...)
}

func (s *Store) FailingClients(ctx context.Context, agentID int64, f ports.FailureFilter, count int64) ([]string, error) {
	rows, err := s.queryFailures(ctx, `SELECT client FROM (
			SELECT client, SUM(requests) AS requests FROM error_totals
			WHERE client <> '' AND`+failureFilter+`GROUP BY client, source)
		GROUP BY client HAVING MAX(requests) >= ?6 ORDER BY MAX(requests) DESC, client`, agentID, f, count)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var clients []string
	for rows.Next() {
		var client string
		if err := rows.Scan(&client); err != nil {
			return nil, err
		}
		clients = append(clients, client)
	}
	return clients, rows.Err()
}

func (s *Store) Failures(ctx context.Context, agentID int64, f ports.FailureFilter) ([]domain.Failure, error) {
	rows, err := s.queryFailures(ctx, `SELECT source, status, method, host, path, SUM(requests), MIN(first_ms), MAX(last_ms)
		FROM error_totals WHERE`+failureFilter+`GROUP BY 1, 2, 3, 4, 5`, agentID, f)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []domain.Failure
	for rows.Next() {
		var f domain.Failure
		var first, last int64
		if err := rows.Scan(&f.Log, &f.Status, &f.Method, &f.Host, &f.Path, &f.Requests, &first, &last); err != nil {
			return nil, err
		}
		f.First, f.Last = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
		list = append(list, f)
	}
	return list, rows.Err()
}

func (s *Store) ServerErrors(ctx context.Context, agentID int64, since time.Time) (n int64, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT COALESCE(MAX(requests), 0) FROM (
		SELECT SUM(requests) AS requests FROM http_totals
		WHERE agent_id = ? AND step = ? AND start >= ? AND class = ? GROUP BY source)`,
		agentID, seconds(domain.StepMinute), domain.BucketAt(since, domain.StepMinute).Start.Unix(), int(domain.ClassServerError)).Scan(&n)
	return n, err
}

func (s *Store) Events(ctx context.Context, agentID int64) ([]ports.Event, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT rule, subject, opened_at, reported_at FROM alert_events
		WHERE agent_id = ? ORDER BY rule, opened_at, subject`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []ports.Event
	for rows.Next() {
		var e ports.Event
		var opened int64
		var reported sql.NullInt64
		if err := rows.Scan(&e.Rule, &e.Subject, &opened, &reported); err != nil {
			return nil, err
		}
		e.OpenedAt = time.Unix(opened, 0).UTC()
		if reported.Valid {
			e.ReportedAt = time.Unix(reported.Int64, 0).UTC()
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *Store) UpdateEvents(ctx context.Context, agentID int64, u ports.EventUpdate) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	keep, err := tx.PrepareContext(ctx, `INSERT INTO alert_events (agent_id, rule, subject, opened_at, ends_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, rule, subject) DO UPDATE SET ends_at = excluded.ends_at`)
	if err != nil {
		return err
	}
	defer keep.Close()
	for _, subject := range u.Subjects {
		if _, err := keep.ExecContext(ctx, agentID, u.Rule, subject, u.At.Unix(), u.EndsAt.Unix()); err != nil {
			return fmt.Errorf("save event: %w", err)
		}
	}
	if u.Alert != nil {
		if err := addAlert(ctx, tx, agentID, u); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func addAlert(ctx context.Context, tx *sql.Tx, agentID int64, u ports.EventUpdate) error {
	body, err := json.Marshal(u.Alert)
	if err != nil {
		return fmt.Errorf("encode alert: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO alerts (id, created_at, body) VALUES (?, ?, ?)`,
		u.Alert.ID, u.At.Unix(), string(body)); err != nil {
		return fmt.Errorf("save alert: %w", err)
	}
	report, err := tx.PrepareContext(ctx, `UPDATE alert_events SET reported_at = ? WHERE agent_id = ? AND rule = ? AND subject = ?`)
	if err != nil {
		return err
	}
	defer report.Close()
	for _, subject := range u.Reported {
		if _, err := report.ExecContext(ctx, u.At.Unix(), agentID, u.Rule, subject); err != nil {
			return fmt.Errorf("mark event: %w", err)
		}
	}
	return nil
}

func (s *Store) DeleteEndedEvents(ctx context.Context, now time.Time) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM alert_events WHERE ends_at < ?`, now.Unix())
	return err
}

func (s *Store) NextAlert(ctx context.Context) (*ports.WaitingAlert, error) {
	var a ports.WaitingAlert
	err := s.read.QueryRowContext(ctx, `SELECT id, body FROM alerts ORDER BY attempts, created_at, id LIMIT 1`).Scan(&a.ID, &a.Body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) AlertFailed(ctx context.Context, id string) error {
	_, err := s.write.ExecContext(ctx, `UPDATE alerts SET attempts = attempts + 1 WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteAlert(ctx context.Context, id string) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM alerts WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteAlertsBefore(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.write.ExecContext(ctx, `DELETE FROM alerts WHERE created_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) RefusedAlerts(ctx context.Context) (r ports.RefusedAlerts, err error) {
	var oldest sql.NullInt64
	err = s.read.QueryRowContext(ctx, `SELECT COUNT(*), MIN(created_at) FROM alerts WHERE attempts > 0`).Scan(&r.Count, &oldest)
	if err == nil && oldest.Valid {
		r.Oldest = time.Unix(oldest.Int64, 0).UTC()
	}
	return r, err
}

// ForgetAlerts deletes every event and waiting alert. They contain addresses of clients, and nothing
// else removes them while alerts are switched off.
func (s *Store) ForgetAlerts(ctx context.Context) error {
	if _, err := s.write.ExecContext(ctx, `DELETE FROM alerts`); err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM alert_events`); err != nil {
		return fmt.Errorf("events: %w", err)
	}
	return nil
}
