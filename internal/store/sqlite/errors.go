package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

// Limits of the rows that one agent can fill in one bucket. A scanner asks for thousands of paths. It
// must neither fill the disk nor hide the others, so what is over the limits is only counted.
const (
	MaxErrorRows          = 1000
	MaxErrorRowsPerClient = 100
)

func addErrors(ctx context.Context, tx *sql.Tx, agentID int64, totals map[domain.ErrorKey]domain.ErrorTotals) error {
	if len(totals) == 0 {
		return nil
	}
	known, err := tx.PrepareContext(ctx, `SELECT EXISTS (SELECT 1 FROM error_totals WHERE agent_id = ? AND start = ?
		AND client = ? AND folded = 0 AND source = ? AND status = ? AND method = ? AND host = ? AND path = ?)`)
	if err != nil {
		return err
	}
	defer known.Close()
	add, err := tx.PrepareContext(ctx, `INSERT INTO error_totals
			(agent_id, start, client, folded, source, status, method, host, path, requests, first_ms, last_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, start, client, folded, source, status, method, host, path) DO UPDATE SET
			requests = requests + excluded.requests,
			first_ms = MIN(first_ms, excluded.first_ms), last_ms = MAX(last_ms, excluded.last_ms)`)
	if err != nil {
		return err
	}
	defer add.Close()
	room := newErrorRoom(tx, agentID)
	for k, t := range totals {
		var exists, folded bool
		start := k.Start.Unix()
		if err := known.QueryRowContext(ctx, agentID, start, k.Client, k.Source, k.Status, k.Method, k.Host, k.Path).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if k.Origin, folded, err = room.take(ctx, start, k.Origin); err != nil {
				return err
			}
		}
		if _, err := add.ExecContext(ctx, agentID, start, k.Client, folded, k.Source, k.Status, k.Method, k.Host, k.Path,
			t.Requests, t.First.UnixMilli(), t.Last.UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

type errorClient struct {
	start  int64
	client string
}

// errorRoom counts the rows of the buckets that a batch adds to.
type errorRoom struct {
	tx       *sql.Tx
	agentID  int64
	byBucket map[int64]int
	byClient map[errorClient]int
}

func newErrorRoom(tx *sql.Tx, agentID int64) *errorRoom {
	return &errorRoom{tx: tx, agentID: agentID, byBucket: map[int64]int{}, byClient: map[errorClient]int{}}
}

// take reserves a new row and returns what may be written to it. Requests of unknown clients share the
// limit of the bucket only: they are not one client.
func (r *errorRoom) take(ctx context.Context, start int64, o domain.Origin) (kept domain.Origin, folded bool, err error) {
	rows, ok := r.byBucket[start]
	if !ok {
		if err := r.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM error_totals WHERE agent_id = ? AND start = ? AND folded = 0`,
			r.agentID, start).Scan(&rows); err != nil {
			return o, false, fmt.Errorf("count rows: %w", err)
		}
	}
	key := errorClient{start, o.Client}
	ofClient, ok := r.byClient[key]
	if !ok {
		if err := r.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM error_totals WHERE agent_id = ? AND start = ? AND client = ? AND folded = 0`,
			r.agentID, start, o.Client).Scan(&ofClient); err != nil {
			return o, false, fmt.Errorf("count rows of a client: %w", err)
		}
	}
	switch {
	case o.Client != "" && ofClient >= MaxErrorRowsPerClient, rows >= MaxErrorRows && ofClient > 0:
		kept, folded = domain.Origin{Client: o.Client}, true
	case rows >= MaxErrorRows:
		folded = true
	default:
		kept = o
		rows++
		ofClient++
	}
	r.byBucket[start], r.byClient[key] = rows, ofClient
	return kept, folded, nil
}

// errorFilter is the condition of an ErrorFilter. A client or a URL leaves out the rows that do not say
// which one they belong to.
const errorFilter = ` agent_id = ?1 AND start >= ?2 AND (?3 = '' OR source = ?3) AND (?4 = 0 OR status / 100 = ?4)
	AND (?5 = '' OR client = ?5) AND (?6 = '' OR (path = ?6 AND host = ?7 AND method = ?8 AND folded = 0)) `

// Both queries first find the items with the most errors and then count what belongs to those only,
// because a month can have a million rows.
const (
	errorClients = `WITH
		by_status AS (
			SELECT client, folded AND client = '' AS others, status, SUM(requests) AS requests, MAX(folded) AS more,
				MIN(first_ms) AS first_ms, MAX(last_ms) AS last_ms
			FROM error_totals WHERE` + errorFilter + `GROUP BY 1, 2, 3),
		top (address, others, requests, statuses, more, first_ms, last_ms, total) AS MATERIALIZED (
			SELECT client, others, SUM(requests), json_group_array(json_array(status, requests)), MAX(more), MIN(first_ms), MAX(last_ms),
				COUNT(*) OVER ()
			FROM by_status GROUP BY 1, 2 ORDER BY 3 DESC, 7 DESC, 1 LIMIT ?9),
		urls AS (
			SELECT address, others, COUNT(*) AS n FROM (
				SELECT DISTINCT address, others, path, host, method
				FROM error_totals CROSS JOIN top ON address = client AND NOT others
				WHERE` + errorFilter + `AND folded = 0 AND path <> '')
			GROUP BY 1, 2)
		SELECT address, others, requests, statuses, COALESCE(n, 0), more, first_ms, last_ms, total
		FROM top LEFT JOIN urls USING (address, others) ORDER BY requests DESC, last_ms DESC, address`

	errorURLs = `WITH
		by_status AS (
			SELECT path, host, method, folded, status, SUM(requests) AS requests, MAX(folded AND client = '') AS more,
				MIN(first_ms) AS first_ms, MAX(last_ms) AS last_ms
			FROM error_totals WHERE` + errorFilter + `GROUP BY 1, 2, 3, 4, 5),
		top (p, h, m, others, requests, statuses, more, first_ms, last_ms, total) AS MATERIALIZED (
			SELECT path, host, method, folded, SUM(requests), json_group_array(json_array(status, requests)), MAX(more), MIN(first_ms), MAX(last_ms),
				COUNT(*) OVER ()
			FROM by_status GROUP BY 1, 2, 3, 4 ORDER BY 5 DESC, 9 DESC, 1, 2, 3 LIMIT ?9),
		clients AS (
			SELECT p, h, m, others, COUNT(DISTINCT client) AS n
			FROM error_totals CROSS JOIN top ON p = path AND h = host AND m = method AND others = folded
			WHERE` + errorFilter + `AND client <> ''
			GROUP BY 1, 2, 3, 4)
		SELECT m, h, p, others, requests, statuses, COALESCE(n, 0), more, first_ms, last_ms, total
		FROM top LEFT JOIN clients USING (p, h, m, others) ORDER BY requests DESC, last_ms DESC, p, h, m`
)

func (s *Store) queryErrors(ctx context.Context, query string, agentID int64, f ports.ErrorFilter) (*sql.Rows, error) {
	return s.read.QueryContext(ctx, query, agentID, f.Since.Unix(), f.Source, int(f.Class), f.Client, f.URL.Path, f.URL.Host, f.URL.Method, f.Limit)
}

func (s *Store) ErrorClients(ctx context.Context, agentID int64, f ports.ErrorFilter) (list ports.ErrorClients, err error) {
	rows, err := s.queryErrors(ctx, errorClients, agentID, f)
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		var c ports.ErrorClient
		var statuses string
		var first, last int64
		if err := rows.Scan(&c.Address, &c.Others, &c.Requests, &statuses, &c.URLs, &c.MoreURLs, &first, &last, &list.Total); err != nil {
			return list, err
		}
		if c.ErrorCount, err = errorCount(c.Requests, statuses, first, last); err != nil {
			return list, err
		}
		list.Items = append(list.Items, c)
	}
	return list, rows.Err()
}

func (s *Store) ErrorURLs(ctx context.Context, agentID int64, f ports.ErrorFilter) (list ports.ErrorURLs, err error) {
	rows, err := s.queryErrors(ctx, errorURLs, agentID, f)
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		var u ports.ErrorURL
		var statuses string
		var first, last int64
		if err := rows.Scan(&u.Method, &u.Host, &u.Path, &u.Others, &u.Requests, &statuses, &u.Clients, &u.MoreClients,
			&first, &last, &list.Total); err != nil {
			return list, err
		}
		if u.ErrorCount, err = errorCount(u.Requests, statuses, first, last); err != nil {
			return list, err
		}
		list.Items = append(list.Items, u)
	}
	return list, rows.Err()
}

func errorCount(requests int64, statuses string, first, last int64) (ports.ErrorCount, error) {
	c := ports.ErrorCount{Requests: requests, First: time.UnixMilli(first).UTC(), Last: time.UnixMilli(last).UTC()}
	var pairs [][2]int64
	if err := json.Unmarshal([]byte(statuses), &pairs); err != nil {
		return c, fmt.Errorf("read statuses: %w", err)
	}
	for _, p := range pairs {
		c.Statuses = append(c.Statuses, ports.StatusCount{Status: int(p[0]), Requests: p[1]})
	}
	slices.SortFunc(c.Statuses, func(a, b ports.StatusCount) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Status, b.Status))
	})
	return c, nil
}

func (s *Store) DeleteErrorsBefore(ctx context.Context, before time.Time) error {
	agents, err := s.ids(ctx, `SELECT id FROM agents`)
	if err != nil {
		return fmt.Errorf("list agents: %w", err)
	}
	for _, id := range agents {
		if _, err := s.write.ExecContext(ctx, `DELETE FROM error_totals WHERE agent_id = ? AND start < ?`, id, before.Unix()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) OldestError(ctx context.Context) (time.Time, error) {
	var oldest sql.NullInt64
	err := s.read.QueryRowContext(ctx, `SELECT MIN(start) FROM (
		SELECT (SELECT MIN(start) FROM error_totals WHERE agent_id = agents.id) AS start FROM agents)`).Scan(&oldest)
	if err != nil || !oldest.Valid {
		return time.Time{}, err
	}
	return time.Unix(oldest.Int64, 0).UTC(), nil
}
