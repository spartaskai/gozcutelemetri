// Package domain holds the types and rules shared by the agent and the server. It uses the standard
// library only and does no I/O.
package domain

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// ProtocolVersion is raised when an older server would read a batch wrongly.
const ProtocolVersion = 1

// Limits of one batch. The agent never exceeds them; the server refuses a batch that does.
const (
	MaxRequestsPerBatch = 1000
	MaxMetricsPerBatch  = 5000
	MaxSourcesPerBatch  = 100
	MaxNameLength       = 64
	MaxLabelLength      = 200
	MaxErrorLength      = 300
)

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("already exists")
	ErrUnauthorized = errors.New("unauthorized")
	ErrInvalid      = errors.New("invalid")
)

// HTTPRequest is one finished request, whatever proxy logged it. It carries only what the server uses.
type HTTPRequest struct {
	Time   time.Time `json:"t"`
	Source string    `json:"src"`
	Status int       `json:"st"`
	Bytes  int64     `json:"by"`
	// Duration is nil when the log format does not contain it. It is never reported as zero then.
	Duration *time.Duration `json:"du,omitempty"`
	// Origin leaves the monitored server only for requests that were answered with an error.
	Origin Origin `json:"or,omitzero"`
}

// MetricName identifies a measurement; the unit is part of its definition.
type MetricName string

const (
	HostCPUUsage        MetricName = "host.cpu.usage"        // percent of all cores
	HostLoad1           MetricName = "host.load1"            // runnable tasks, one-minute average
	HostMemoryUsed      MetricName = "host.memory.used"      // bytes, without reclaimable cache
	HostMemoryTotal     MetricName = "host.memory.total"     // bytes
	HostDiskUsed        MetricName = "host.disk.used"        // bytes, label: mount point
	HostDiskTotal       MetricName = "host.disk.total"       // bytes usable by programs, label: mount point
	HostNetworkReceive  MetricName = "host.network.receive"  // bytes per second, label: interface
	HostNetworkTransmit MetricName = "host.network.transmit" // bytes per second, label: interface
	ContainerCPUUsage   MetricName = "container.cpu.usage"   // percent of one core, label: container
	ContainerMemoryUsed MetricName = "container.memory.used" // bytes, without reclaimable cache, label: container
)

// MetricSample is one measured value.
type MetricSample struct {
	Time  time.Time  `json:"t"`
	Name  MetricName `json:"n"`
	Label string     `json:"l,omitempty"`
	Value float64    `json:"v"`
}

// SourceState says how a reader is doing.
type SourceState string

const (
	SourceOK      SourceState = "ok"
	SourceWaiting SourceState = "waiting" // the spool is full; the reader continues when there is room
	SourceError   SourceState = "error"
)

// SourceStatus is the health of one reader when a batch is sent.
type SourceStatus struct {
	Name  string      `json:"name"`
	Kind  string      `json:"kind"`
	State SourceState `json:"state"`
	Error string      `json:"error,omitempty"`
	// Skipped counts lines that could not be read since the agent started.
	Skipped uint64 `json:"skipped"`
}

// AgentReport describes the agent itself. The counters start at zero with the agent.
type AgentReport struct {
	Version         string         `json:"version"`
	Hostname        string         `json:"hostname"`
	StartedAt       time.Time      `json:"started_at"`
	MetricsDropped  uint64         `json:"metrics_dropped"`
	BatchesRejected uint64         `json:"batches_rejected"`
	Sources         []SourceStatus `json:"sources"`
}

// Batch is the unit of delivery. Stream and Seq identify it: Seq grows by one within a stream, and a
// new stream starts when the agent's spool is created. SentAt and Report are filled in at sending time, so
// they describe the agent now even when the records had to wait.
type Batch struct {
	Protocol int            `json:"protocol"`
	Stream   string         `json:"stream"`
	Seq      uint64         `json:"seq"`
	SentAt   time.Time      `json:"sent_at"`
	Report   AgentReport    `json:"report"`
	Requests []HTTPRequest  `json:"requests,omitempty"`
	Metrics  []MetricSample `json:"metrics,omitempty"`
}

// Validate checks the shape and the limits of a batch received from the network.
func (b *Batch) Validate() error {
	switch {
	case b.Protocol != ProtocolVersion:
		return fmt.Errorf("%w: protocol %d, this server reads %d", ErrInvalid, b.Protocol, ProtocolVersion)
	case b.Stream == "" || len(b.Stream) > MaxNameLength:
		return fmt.Errorf("%w: stream", ErrInvalid)
	case b.Seq == 0 || b.Seq > math.MaxInt64:
		return fmt.Errorf("%w: sequence number", ErrInvalid)
	case len(b.Requests) > MaxRequestsPerBatch:
		return fmt.Errorf("%w: more than %d requests", ErrInvalid, MaxRequestsPerBatch)
	case len(b.Metrics) > MaxMetricsPerBatch:
		return fmt.Errorf("%w: more than %d metrics", ErrInvalid, MaxMetricsPerBatch)
	}
	if err := b.Report.validate(); err != nil {
		return err
	}
	for i := range b.Requests {
		if err := b.Requests[i].validate(); err != nil {
			return fmt.Errorf("request %d: %w", i, err)
		}
	}
	for i := range b.Metrics {
		if err := b.Metrics[i].validate(); err != nil {
			return fmt.Errorf("metric %d: %w", i, err)
		}
	}
	return nil
}

func (r *AgentReport) validate() error {
	if len(r.Version) > MaxNameLength || len(r.Hostname) > MaxLabelLength || len(r.Sources) > MaxSourcesPerBatch {
		return fmt.Errorf("%w: agent report", ErrInvalid)
	}
	for _, s := range r.Sources {
		if s.Name == "" || len(s.Name) > MaxNameLength || len(s.Kind) > MaxNameLength || len(s.Error) > MaxErrorLength {
			return fmt.Errorf("%w: source status", ErrInvalid)
		}
		switch s.State {
		case SourceOK, SourceWaiting, SourceError:
		default:
			return fmt.Errorf("%w: source state", ErrInvalid)
		}
	}
	return nil
}

func (r *HTTPRequest) validate() error {
	if r.Source == "" || len(r.Source) > MaxNameLength {
		return fmt.Errorf("%w: source", ErrInvalid)
	}
	if r.Bytes < 0 || (r.Duration != nil && *r.Duration < 0) {
		return fmt.Errorf("%w: negative value", ErrInvalid)
	}
	if !r.Origin.valid() {
		return fmt.Errorf("%w: origin", ErrInvalid)
	}
	return nil
}

func (m *MetricSample) validate() error {
	if m.Name == "" || len(m.Name) > MaxNameLength || len(m.Label) > MaxLabelLength {
		return fmt.Errorf("%w: metric name or label", ErrInvalid)
	}
	if math.IsNaN(m.Value) || math.IsInf(m.Value, 0) {
		return fmt.Errorf("%w: metric value", ErrInvalid)
	}
	return nil
}

// Truncate shortens s to at most n bytes without cutting a character in half.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut]
}
