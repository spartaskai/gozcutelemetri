package httpapi

import (
	"slices"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
)

// The types below are the panel API. web/src/api.ts holds the same contract. A missing value is null.

type serversView struct {
	// Now is the server's clock, so that ages do not depend on the clock of the browser.
	Now     time.Time    `json:"now"`
	Servers []serverView `json:"servers"`
	// RefusedAlerts is nil when the receiver of alerts takes them.
	RefusedAlerts *refusedAlertsView `json:"refused_alerts"`
}

type refusedAlertsView struct {
	Count    int64     `json:"count"`
	OldestAt time.Time `json:"oldest_at"`
}

type serverView struct {
	ID              int64                 `json:"id"`
	Name            string                `json:"name"`
	State           services.ServerState  `json:"state"`
	Hostname        string                `json:"hostname"`
	Version         string                `json:"version"`
	LastSeenAt      *time.Time            `json:"last_seen_at"`
	NewestRecordAt  *time.Time            `json:"newest_record_at"`
	ClockOffsetMS   int64                 `json:"clock_offset_ms"`
	MetricsDropped  uint64                `json:"metrics_dropped"`
	BatchesRejected uint64                `json:"batches_rejected"`
	OutOfRange      int64                 `json:"out_of_range"`
	SeriesRefused   int64                 `json:"series_refused"`
	Sources         []domain.SourceStatus `json:"sources"`
	// Logs are the names of the sources that produce requests.
	Logs       []string        `json:"logs"`
	Traffic    *trafficView    `json:"traffic"`
	CPU        *float64        `json:"cpu"`
	Load1      *float64        `json:"load1"`
	Memory     *usageView      `json:"memory"`
	Disks      []usageView     `json:"disks"`
	Containers []containerView `json:"containers"`
}

type trafficView struct {
	RequestsPerSecond float64 `json:"requests_per_second"`
	// ServerErrorShare is nil in a minute without requests.
	ServerErrorShare *float64 `json:"server_error_share"`
	P95MS            *float64 `json:"p95_ms"`
}

type usageView struct {
	Label string  `json:"label"`
	Used  float64 `json:"used"`
	Total float64 `json:"total"`
}

type containerView struct {
	Name   string   `json:"name"`
	CPU    *float64 `json:"cpu"`
	Memory *float64 `json:"memory"`
}

func serverList(servers []services.ServerStatus, refused ports.RefusedAlerts, now time.Time) serversView {
	view := serversView{Now: now, Servers: make([]serverView, 0, len(servers))}
	if refused.Count > 0 {
		view.RefusedAlerts = &refusedAlertsView{Count: refused.Count, OldestAt: refused.Oldest}
	}
	for i := range servers {
		view.Servers = append(view.Servers, serverItem(&servers[i]))
	}
	return view
}

func serverItem(s *services.ServerStatus) serverView {
	v := serverView{
		ID: s.ID, Name: s.Name, State: s.State, Hostname: s.Report.Hostname, Version: s.Report.Version,
		LastSeenAt: optionalTime(s.LastSeenAt), NewestRecordAt: optionalTime(s.NewestRecordAt),
		ClockOffsetMS: s.ClockOffset.Milliseconds(), MetricsDropped: s.Report.MetricsDropped,
		BatchesRejected: s.Report.BatchesRejected, OutOfRange: s.OutOfRange, SeriesRefused: s.SeriesRefused,
		Sources: s.Report.Sources, Logs: s.Logs, Traffic: trafficItem(s.Traffic), Disks: []usageView{}, Containers: []containerView{},
	}
	if v.Sources == nil {
		v.Sources = []domain.SourceStatus{}
	}
	if v.Logs == nil {
		v.Logs = []string{}
	}
	latest := newestValues(s.Latest)
	v.CPU, v.Load1 = latest.value(domain.HostCPUUsage, ""), latest.value(domain.HostLoad1, "")
	v.Memory = latest.usage(domain.HostMemoryUsed, domain.HostMemoryTotal, "")
	for _, p := range s.Latest { // sorted by name and label
		switch p.Name {
		case domain.HostDiskUsed:
			if u := latest.usage(domain.HostDiskUsed, domain.HostDiskTotal, p.Label); u != nil {
				v.Disks = append(v.Disks, *u)
			}
		case domain.ContainerMemoryUsed:
			v.Containers = append(v.Containers, containerView{Name: p.Label, Memory: &p.Value,
				CPU: latest.value(domain.ContainerCPUUsage, p.Label)})
		}
	}
	return v
}

func trafficItem(t *services.Traffic) *trafficView {
	if t == nil {
		return nil
	}
	v := &trafficView{RequestsPerSecond: float64(t.Requests) / domain.StepMinute.Seconds()}
	if t.Requests > 0 {
		share := float64(t.ServerErrors) / float64(t.Requests)
		v.ServerErrorShare = &share
	}
	if t.P95 != nil {
		ms := milliseconds(*t.P95)
		v.P95MS = &ms
	}
	return v
}

type metricID struct {
	name  domain.MetricName
	label string
}

type values map[metricID]float64

func newestValues(points []ports.MetricPoint) values {
	v := make(values, len(points))
	for _, p := range points {
		v[metricID{p.Name, p.Label}] = p.Value
	}
	return v
}

func (v values) value(name domain.MetricName, label string) *float64 {
	if value, ok := v[metricID{name, label}]; ok {
		return &value
	}
	return nil
}

func (v values) usage(used, total domain.MetricName, label string) *usageView {
	u, t := v.value(used, label), v.value(total, label)
	if u == nil || t == nil {
		return nil
	}
	return &usageView{Label: label, Used: *u, Total: *t}
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

type historyJSON struct {
	// Times are the starts of the points in Unix seconds. Every other list has the same length.
	Times        []int64          `json:"times"`
	PointSeconds int64            `json:"point_seconds"`
	Requests     []requestsSeries `json:"requests"`
	LatencyP50   []*float64       `json:"latency_p50_ms"`
	LatencyP95   []*float64       `json:"latency_p95_ms"`
	Metrics      []metricSeries   `json:"metrics"`
}

// requestsSeries holds requests per second of one status class. A point without any request is zero
// when the agent delivered measurements for it, and null when nothing shows that the agent was there.
type requestsSeries struct {
	Class  domain.StatusClass `json:"class"`
	Values []*float64         `json:"values"`
}

type metricSeries struct {
	Name   domain.MetricName `json:"name"`
	Label  string            `json:"label"`
	Values []*float64        `json:"values"`
}

func historyView(h *services.History) historyJSON {
	v := historyJSON{
		Times: make([]int64, len(h.Times)), PointSeconds: int64(h.Point.Seconds()),
		Requests: []requestsSeries{}, Metrics: []metricSeries{},
	}
	index := make(map[int64]int, len(h.Times))
	for i, t := range h.Times {
		v.Times[i] = t.Unix()
		index[t.Unix()] = i
	}
	v.Requests = requestViews(h, index)
	v.LatencyP50, v.LatencyP95 = latencyViews(h, index)
	for _, p := range h.Metrics { // sorted by name and label
		n := len(v.Metrics)
		if n == 0 || v.Metrics[n-1].Name != p.Name || v.Metrics[n-1].Label != p.Label {
			v.Metrics = append(v.Metrics, metricSeries{Name: p.Name, Label: p.Label, Values: make([]*float64, len(h.Times))})
			n++
		}
		if i, ok := index[p.At.Unix()]; ok {
			v.Metrics[n-1].Values[i] = &p.Value
		}
	}
	return v
}

func requestViews(h *services.History, index map[int64]int) []requestsSeries {
	byClass := map[domain.StatusClass][]*float64{}
	active := make([]bool, len(h.Times))
	first := len(h.Times)
	for _, p := range h.HTTP { // sorted by time
		i, ok := index[p.At.Unix()]
		if !ok {
			continue
		}
		first = min(first, i)
		if byClass[p.Class] == nil {
			byClass[p.Class] = make([]*float64, len(h.Times))
		}
		perSecond := float64(p.Requests) / h.Point.Seconds()
		byClass[p.Class][i], active[i] = &perSecond, true
	}
	// Before the first request the log may not have been configured, so nothing is claimed there.
	for _, p := range h.Metrics {
		if i, ok := index[p.At.Unix()]; ok && i > first {
			active[i] = true
		}
	}
	series := make([]requestsSeries, 0, len(byClass))
	for class, points := range byClass {
		for i := range points {
			if points[i] == nil && active[i] {
				points[i] = new(float64)
			}
		}
		series = append(series, requestsSeries{Class: class, Values: points})
	}
	slices.SortFunc(series, func(a, b requestsSeries) int { return int(a.Class - b.Class) })
	return series
}

func latencyViews(h *services.History, index map[int64]int) (p50, p95 []*float64) {
	counts := make([][]int64, len(h.Times))
	for _, p := range h.Latency {
		i, ok := index[p.At.Unix()]
		if !ok {
			continue
		}
		if counts[i] == nil {
			counts[i] = make([]int64, len(domain.LatencyBounds)+1)
		}
		counts[i][p.Bound] += p.Requests
	}
	p50, p95 = make([]*float64, len(h.Times)), make([]*float64, len(h.Times))
	for i, c := range counts {
		if d, ok := domain.Quantile(c, 0.5); ok {
			ms := milliseconds(d)
			p50[i] = &ms
		}
		if d, ok := domain.Quantile(c, 0.95); ok {
			ms := milliseconds(d)
			p95[i] = &ms
		}
	}
	return p50, p95
}

type errorsJSON struct {
	Clients errorClientsView `json:"clients"`
	URLs    errorURLsView    `json:"urls"`
}

// The lists hold the items with the most errors; Total counts the others too.
type errorClientsView struct {
	Total int64             `json:"total"`
	Items []errorClientView `json:"items"`
}

type errorURLsView struct {
	Total int64          `json:"total"`
	Items []errorURLView `json:"items"`
}

type errorCountView struct {
	Requests int64        `json:"requests"`
	Statuses []statusView `json:"statuses"` // the most frequent one first
	FirstAt  time.Time    `json:"first_at"`
	LastAt   time.Time    `json:"last_at"`
}

type statusView struct {
	Status   int   `json:"status"`
	Requests int64 `json:"requests"`
}

type errorClientView struct {
	errorCountView
	// Address is null when the log does not contain it, and for Others: clients over the limit.
	Address *string `json:"address"`
	Others  bool    `json:"others"`
	// URLs is null when the log does not contain them.
	URLs     *int64 `json:"urls"`
	MoreURLs bool   `json:"more_urls"`
}

type errorURLView struct {
	errorCountView
	// URL is null when the log does not contain it, and for Others: URLs over the limit.
	URL    *urlView `json:"url"`
	Others bool     `json:"others"`
	// Clients is null when the log does not contain them.
	Clients     *int64 `json:"clients"`
	MoreClients bool   `json:"more_clients"`
}

type urlView struct {
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
}

func errorsView(e *services.Errors) errorsJSON {
	v := errorsJSON{
		Clients: errorClientsView{Total: e.Clients.Total, Items: make([]errorClientView, 0, len(e.Clients.Items))},
		URLs:    errorURLsView{Total: e.URLs.Total, Items: make([]errorURLView, 0, len(e.URLs.Items))},
	}
	for _, c := range e.Clients.Items {
		item := errorClientView{errorCountView: errorCountItem(c.ErrorCount), Others: c.Others, URLs: known(c.URLs), MoreURLs: c.MoreURLs}
		if c.Address != "" {
			item.Address = &c.Address
		}
		v.Clients.Items = append(v.Clients.Items, item)
	}
	for _, u := range e.URLs.Items {
		item := errorURLView{errorCountView: errorCountItem(u.ErrorCount), Others: u.Others, Clients: known(u.Clients), MoreClients: u.MoreClients}
		if u.Path != "" {
			item.URL = &urlView{Method: u.Method, Host: u.Host, Path: u.Path}
		}
		v.URLs.Items = append(v.URLs.Items, item)
	}
	return v
}

// known returns nil for zero: every request has a client and a URL, so none means that none is known.
func known(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return &n
}

func errorCountItem(c ports.ErrorCount) errorCountView {
	v := errorCountView{Requests: c.Requests, Statuses: make([]statusView, 0, len(c.Statuses)), FirstAt: c.First, LastAt: c.Last}
	for _, s := range c.Statuses {
		v.Statuses = append(v.Statuses, statusView(s))
	}
	return v
}
