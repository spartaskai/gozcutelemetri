package agent

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// board collects the health of the readers for the report that goes out with every batch.
type board struct {
	version   string
	hostname  string
	startedAt time.Time

	metricsDropped  atomic.Uint64
	batchesRejected atomic.Uint64
	waiting         atomic.Bool // the spool is full

	mu      sync.Mutex
	sources map[string]*domain.SourceStatus
	reads   map[string]bool // sources that wait for the spool instead of dropping
}

func newBoard(version, hostname string) *board {
	return &board{
		version: version, hostname: hostname, startedAt: time.Now().UTC(),
		sources: map[string]*domain.SourceStatus{}, reads: map[string]bool{},
	}
}

func (b *board) add(name, kind string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sources[name] = &domain.SourceStatus{Name: name, Kind: kind, State: domain.SourceOK}
}

func (b *board) worked(name string, skipped uint64, reads bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sources[name]
	s.State, s.Error = domain.SourceOK, ""
	s.Skipped += skipped
	b.reads[name] = reads
}

func (b *board) failed(name string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sources[name]
	s.State, s.Error = domain.SourceError, domain.Truncate(err.Error(), domain.MaxErrorLength)
}

func (b *board) report() domain.AgentReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := domain.AgentReport{
		Version: b.version, Hostname: b.hostname, StartedAt: b.startedAt,
		MetricsDropped: b.metricsDropped.Load(), BatchesRejected: b.batchesRejected.Load(),
		Sources: make([]domain.SourceStatus, 0, len(b.sources)),
	}
	for name, s := range b.sources {
		status := *s
		if status.State == domain.SourceOK && b.reads[name] && b.waiting.Load() {
			status.State = domain.SourceWaiting
		}
		r.Sources = append(r.Sources, status)
	}
	slices.SortFunc(r.Sources, func(a, b domain.SourceStatus) int { return strings.Compare(a.Name, b.Name) })
	return r
}
