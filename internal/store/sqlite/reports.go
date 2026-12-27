package sqlite

import (
	"context"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

func (s *Store) HTTPPoints(ctx context.Context, agentID int64, source string, span ports.Span) ([]ports.HTTPPoint, error) {
	point := seconds(span.Point)
	rows, err := s.read.QueryContext(ctx, `SELECT start - start % ? AS at, class, SUM(requests) FROM http_totals
		WHERE agent_id = ? AND step = ? AND (? = '' OR source = ?) AND start >= ? AND start < ?
		GROUP BY at, class ORDER BY at, class`,
		point, agentID, seconds(span.Step), source, source, span.From.Unix(), span.To.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []ports.HTTPPoint
	for rows.Next() {
		var at int64
		var p ports.HTTPPoint
		if err := rows.Scan(&at, &p.Class, &p.Requests); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		points = append(points, p)
	}
	return points, rows.Err()
}

func (s *Store) LatencyPoints(ctx context.Context, agentID int64, source string, span ports.Span) ([]ports.LatencyPoint, error) {
	point := seconds(span.Point)
	rows, err := s.read.QueryContext(ctx, `SELECT start - start % ? AS at, bound, SUM(requests) FROM latency_counts
		WHERE agent_id = ? AND step = ? AND (? = '' OR source = ?) AND start >= ? AND start < ?
			AND bound BETWEEN 0 AND ?
		GROUP BY at, bound ORDER BY at, bound`,
		point, agentID, seconds(span.Step), source, source, span.From.Unix(), span.To.Unix(), len(domain.LatencyBounds))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []ports.LatencyPoint
	for rows.Next() {
		var at int64
		var p ports.LatencyPoint
		if err := rows.Scan(&at, &p.Bound, &p.Requests); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		points = append(points, p)
	}
	return points, rows.Err()
}

func (s *Store) MetricPoints(ctx context.Context, agentID int64, span ports.Span) ([]ports.MetricPoint, error) {
	return s.metricPoints(ctx, `SELECT (m.start - m.start % ?) * 1000 AS at, s.name, s.label, SUM(m.total) / SUM(m.samples)
		FROM series s JOIN metric_totals m ON m.series_id = s.id
		WHERE s.agent_id = ? AND m.step = ? AND m.start >= ? AND m.start < ?
		GROUP BY s.id, at ORDER BY s.name, s.label, at`,
		seconds(span.Point), agentID, seconds(span.Step), span.From.Unix(), span.To.Unix())
}

func (s *Store) LatestMetrics(ctx context.Context, agentID int64, since time.Time) ([]ports.MetricPoint, error) {
	// SQLite takes the other columns of a MAX() query from the row that holds the maximum.
	return s.metricPoints(ctx, `SELECT MAX(m.last_ms), s.name, s.label, m.last
		FROM series s JOIN metric_totals m ON m.series_id = s.id
		WHERE s.agent_id = ? AND m.step = ? AND m.start >= ? AND m.last_ms >= ?
		GROUP BY s.id ORDER BY s.name, s.label`,
		agentID, seconds(domain.StepMinute), domain.BucketAt(since, domain.StepMinute).Start.Unix(), since.UnixMilli())
}

func (s *Store) metricPoints(ctx context.Context, query string, args ...any) ([]ports.MetricPoint, error) {
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []ports.MetricPoint
	for rows.Next() {
		var at int64
		var p ports.MetricPoint
		if err := rows.Scan(&at, &p.Name, &p.Label, &p.Value); err != nil {
			return nil, err
		}
		p.At = time.UnixMilli(at).UTC()
		points = append(points, p)
	}
	return points, rows.Err()
}
