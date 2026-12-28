package services

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	// offlineAfter allows for two missed heartbeats.
	offlineAfter = 90 * time.Second
	// settle is how long a minute may still receive records after it ended.
	settle = 10 * time.Second
	// latestWithin is the age up to which a sample is shown as the current value.
	latestWithin = 3 * time.Minute
	// errorItems is the length of the lists of clients and URLs.
	errorItems = 100
)

// ServerState says whether a monitored server is reporting.
type ServerState string

const (
	StateOnline  ServerState = "online"
	StateOffline ServerState = "offline"
	StateNew     ServerState = "new" // registered, never heard of
)

// Traffic is one finished minute of requests. Quantiles are nil without durations.
type Traffic struct {
	Requests     int64
	ServerErrors int64
	P95          *time.Duration
}

// ServerStatus is one monitored server with its current values.
type ServerStatus struct {
	ports.Agent
	State   ServerState
	Logs    []string // names of the sources that produce requests
	Traffic *Traffic // nil when the server is not online or has no access log
	Latest  []ports.MetricPoint
}

// Reports answers the panel.
type Reports struct {
	Agents ports.AgentStore
	Store  ports.ReportStore
	Now    func() time.Time
	// LogKinds are the source kinds that produce requests.
	LogKinds []string
}

// Overview returns every server, those that need attention first.
func (s *Reports) Overview(ctx context.Context) ([]ServerStatus, error) {
	agents, err := s.Agents.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	now := s.Now().UTC()
	servers := make([]ServerStatus, 0, len(agents))
	for _, a := range agents {
		status := ServerStatus{Agent: a, State: stateOf(a, now), Logs: s.logs(a.Report)}
		if status.State == StateOnline {
			if status.Latest, err = s.Store.LatestMetrics(ctx, a.ID, now.Add(-latestWithin)); err != nil {
				return nil, fmt.Errorf("latest metrics of %s: %w", a.Name, err)
			}
			if len(status.Logs) > 0 {
				if status.Traffic, err = s.lastMinute(ctx, a.ID, now); err != nil {
					return nil, fmt.Errorf("traffic of %s: %w", a.Name, err)
				}
			}
		}
		servers = append(servers, status)
	}
	slices.SortStableFunc(servers, func(a, b ServerStatus) int {
		if d := urgency(b) - urgency(a); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return servers, nil
}

// RefusedAlerts tells whether the receiver of alerts has trouble.
func (s *Reports) RefusedAlerts(ctx context.Context) (ports.RefusedAlerts, error) {
	refused, err := s.Store.RefusedAlerts(ctx)
	if err != nil {
		return refused, fmt.Errorf("count refused alerts: %w", err)
	}
	return refused, nil
}

func stateOf(a ports.Agent, now time.Time) ServerState {
	switch {
	case a.LastSeenAt.IsZero():
		return StateNew
	case now.Sub(a.LastSeenAt) > offlineAfter:
		return StateOffline
	default:
		return StateOnline
	}
}

func urgency(s ServerStatus) int {
	if s.State == StateOffline {
		return 2
	}
	for _, source := range s.Report.Sources {
		if source.State != domain.SourceOK {
			return 1
		}
	}
	return 0
}

func (s *Reports) logs(r domain.AgentReport) []string {
	names := []string{}
	for _, source := range r.Sources {
		if slices.Contains(s.LogKinds, source.Kind) {
			names = append(names, source.Name)
		}
	}
	return names
}

func (s *Reports) lastMinute(ctx context.Context, agentID int64, now time.Time) (*Traffic, error) {
	start := domain.BucketAt(now.Add(-domain.StepMinute-settle), domain.StepMinute).Start
	span := ports.Span{From: start, To: start.Add(domain.StepMinute), Step: domain.StepMinute, Point: domain.StepMinute}
	points, err := s.Store.HTTPPoints(ctx, agentID, "", span)
	if err != nil {
		return nil, err
	}
	latency, err := s.Store.LatencyPoints(ctx, agentID, "", span)
	if err != nil {
		return nil, err
	}
	traffic := &Traffic{}
	for _, p := range points {
		traffic.Requests += p.Requests
		if p.Class == domain.ClassServerError {
			traffic.ServerErrors += p.Requests
		}
	}
	counts := make([]int64, len(domain.LatencyBounds)+1)
	for _, p := range latency {
		counts[p.Bound] += p.Requests
	}
	if p95, ok := domain.Quantile(counts, 0.95); ok {
		traffic.P95 = &p95
	}
	return traffic, nil
}

// Range is a time range the panel offers, with the resolution that suits it.
type Range struct {
	Length time.Duration
	Step   time.Duration
	Point  time.Duration
}

// Ranges maps the names used in the API to their resolution: at most 360 points each.
var Ranges = map[string]Range{
	"1h":  {Length: time.Hour, Step: domain.StepMinute, Point: time.Minute},
	"6h":  {Length: 6 * time.Hour, Step: domain.StepMinute, Point: time.Minute},
	"24h": {Length: 24 * time.Hour, Step: domain.StepMinute, Point: 5 * time.Minute},
	"7d":  {Length: 7 * 24 * time.Hour, Step: domain.StepHour, Point: time.Hour},
	"30d": {Length: 30 * 24 * time.Hour, Step: domain.StepHour, Point: 3 * time.Hour},
}

// History is everything the metrics page shows for one server and range.
type History struct {
	Times   []time.Time
	Point   time.Duration
	HTTP    []ports.HTTPPoint
	Latency []ports.LatencyPoint
	Metrics []ports.MetricPoint
}

// History returns domain.ErrInvalid for an unknown range.
func (s *Reports) History(ctx context.Context, agentID int64, rangeName, source string) (*History, error) {
	r, ok := Ranges[rangeName]
	if !ok {
		return nil, fmt.Errorf("%w: unknown time range", domain.ErrInvalid)
	}
	// The point that is still filling up would look like a drop, so the range ends before it.
	end := domain.BucketAt(s.Now().Add(-settle), r.Point).Start
	span := ports.Span{From: end.Add(-r.Length), To: end, Step: r.Step, Point: r.Point}
	h := &History{Point: r.Point}
	for t := span.From; t.Before(span.To); t = t.Add(r.Point) {
		h.Times = append(h.Times, t)
	}
	var err error
	if h.HTTP, err = s.Store.HTTPPoints(ctx, agentID, source, span); err != nil {
		return nil, fmt.Errorf("read requests: %w", err)
	}
	if h.Latency, err = s.Store.LatencyPoints(ctx, agentID, source, span); err != nil {
		return nil, fmt.Errorf("read latency: %w", err)
	}
	if h.Metrics, err = s.Store.MetricPoints(ctx, agentID, span); err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	return h, nil
}

// Errors is everything the errors page shows for one server and range.
type Errors struct {
	Clients ports.ErrorClients
	URLs    ports.ErrorURLs
}

// Errors returns who got errors and for what. It returns domain.ErrInvalid for an unknown range. Since
// and Limit of the filter are set here.
func (s *Reports) Errors(ctx context.Context, agentID int64, rangeName string, f ports.ErrorFilter) (*Errors, error) {
	r, ok := Ranges[rangeName]
	if !ok {
		return nil, fmt.Errorf("%w: unknown time range", domain.ErrInvalid)
	}
	f.Since, f.Limit = domain.BucketAt(s.Now().Add(-r.Length), domain.StepErrors).Start, errorItems
	var e Errors
	var err error
	if e.Clients, err = s.Store.ErrorClients(ctx, agentID, f); err != nil {
		return nil, fmt.Errorf("read clients with errors: %w", err)
	}
	if e.URLs, err = s.Store.ErrorURLs(ctx, agentID, f); err != nil {
		return nil, fmt.Errorf("read URLs with errors: %w", err)
	}
	return &e, nil
}
