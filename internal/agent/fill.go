package agent

import (
	"context"
	"errors"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/spool"
)

const (
	flushEvery = 2 * time.Second
	// flushAt is the number of requests that are written without waiting for the timer. One emission
	// more still fits into a batch.
	flushAt = domain.MaxRequestsPerBatch / 2
	// heartbeat is the longest time without a batch; an empty one shows that the agent is alive.
	heartbeat = 30 * time.Second
	// fullPause is how often a full spool is tried again without a signal.
	fullPause = 5 * time.Second
)

// pending is what was read but not yet written to the spool. Losing it is harmless: the positions
// are lost with it, so the lines are read again.
type pending struct {
	records   spool.Records
	positions map[string]ports.Position
}

func (p *pending) add(e emission) {
	p.records.Requests = append(p.records.Requests, e.Requests...)
	p.records.Metrics = append(p.records.Metrics, e.Metrics...)
	if e.Next != nil {
		if p.positions == nil {
			p.positions = map[string]ports.Position{}
		}
		p.positions[e.source] = *e.Next
	}
}

func (p *pending) empty() bool { return len(p.records.Requests) == 0 && len(p.records.Metrics) == 0 }

func (p *pending) fits(e emission) bool {
	return len(p.records.Requests)+len(e.Requests) <= domain.MaxRequestsPerBatch &&
		len(p.records.Metrics)+len(e.Metrics) <= domain.MaxMetricsPerBatch
}

// fillSpool groups emissions into batches.
func (a *Agent) fillSpool(ctx context.Context) {
	ticker := time.NewTicker(flushEvery)
	defer ticker.Stop()
	var p pending
	lastBatch := time.Now()
	flush := func() {
		if a.store(ctx, &p) {
			lastBatch = time.Now()
		}
		p = pending{}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-a.inbox:
			if !p.fits(e) {
				flush()
			}
			p.add(e)
			if len(p.records.Requests) >= flushAt {
				flush()
			}
		case <-ticker.C:
			if !p.empty() || time.Since(lastBatch) >= heartbeat {
				flush()
			} else if len(p.positions) > 0 {
				a.savePositions(p.positions)
				p = pending{}
			}
		}
	}
}

// store writes p to the spool and waits while there is no room for requests. Metrics give way first.
// It returns false when nothing was written.
func (a *Agent) store(ctx context.Context, p *pending) bool {
	defer a.board.waiting.Store(false)
	for {
		err := a.spool.Append(p.records, p.positions)
		if err == nil {
			return true
		}
		if errors.Is(err, spool.ErrFull) {
			a.board.metricsDropped.Add(uint64(len(p.records.Metrics)))
			p.records.Metrics = nil
			if len(p.records.Requests) == 0 {
				a.savePositions(p.positions)
				return false
			}
			a.board.waiting.Store(true)
		} else {
			a.log.Error("cannot write to the spool", "error", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-a.spool.Freed:
		case <-time.After(fullPause):
		}
	}
}

func (a *Agent) savePositions(positions map[string]ports.Position) {
	if len(positions) == 0 {
		return
	}
	if err := a.spool.SavePositions(positions); err != nil {
		// The lines are read again after a restart; they contained no records.
		a.log.Error("cannot save positions", "error", err)
	}
}
