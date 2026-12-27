// Package agent runs the readers of one host and delivers what they read. The order is always the
// same: read, write to the spool, send, and delete only after the server has stored the batch.
package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/spool"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

const (
	firstDelay = time.Second
	maxDelay   = 30 * time.Second
	// inboxSize is the number of emissions held in memory between the readers and the spool.
	inboxSize = 8
)

// Sender delivers one batch to the server.
type Sender interface {
	Send(ctx context.Context, b *domain.Batch) error
}

// Agent connects readers, spool and sender.
type Agent struct {
	collectors []ports.Collector
	spool      *spool.Spool
	sender     Sender
	board      *board
	inbox      chan emission
	log        *slog.Logger
}

type emission struct {
	source string
	ports.Emission
}

func New(version, hostname string, collectors []ports.Collector, s *spool.Spool, sender Sender, log *slog.Logger) *Agent {
	return &Agent{
		collectors: collectors, spool: s, sender: sender, log: log,
		board: newBoard(version, hostname), inbox: make(chan emission, inboxSize),
	}
}

// Run works until ctx ends. A failing reader or an unreachable server never stops the others.
func (a *Agent) Run(ctx context.Context) error {
	group, ctx := errgroup.WithContext(ctx)
	for _, c := range a.collectors {
		a.board.add(c.Name(), c.Kind())
		group.Go(func() error { a.collect(ctx, c); return nil })
	}
	group.Go(func() error { a.fillSpool(ctx); return nil })
	group.Go(func() error { a.deliver(ctx); return nil })
	return group.Wait()
}

// collect keeps one reader running, starting it again after an error where it stopped.
func (a *Agent) collect(ctx context.Context, c ports.Collector) {
	from := a.spool.Position(c.Name())
	delay := firstDelay
	for {
		err := c.Run(ctx, from, func(ctx context.Context, e ports.Emission) error {
			if err := a.emit(ctx, c.Name(), e); err != nil {
				return err
			}
			if e.Next != nil {
				from = e.Next
			}
			a.board.worked(c.Name(), e.Skipped, e.Next != nil)
			delay = firstDelay
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("reader stopped")
		}
		a.board.failed(c.Name(), err)
		a.log.Warn("source failed", "source", c.Name(), "error", err, "retry_in", delay)
		if !wait(ctx, delay) {
			return
		}
		delay = min(2*delay, maxDelay)
	}
}

func (a *Agent) emit(ctx context.Context, source string, e ports.Emission) error {
	item := emission{source: source, Emission: e}
	if e.Next == nil {
		select {
		case a.inbox <- item:
		default:
			a.board.metricsDropped.Add(uint64(len(e.Metrics)))
		}
		return nil
	}
	select {
	case a.inbox <- item:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// deliver sends the batches in order and removes each one when the server has it.
func (a *Agent) deliver(ctx context.Context) {
	delay := firstDelay
	for ctx.Err() == nil {
		sent, err := a.sendOldest(ctx)
		if err == nil {
			delay = firstDelay
			if !sent {
				select {
				case <-ctx.Done():
				case <-a.spool.Added:
				}
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		pause := delay/2 + rand.N(delay/2) // agents must not all return at once after an outage
		if busy, ok := errors.AsType[*transport.BusyError](err); ok {
			pause = min(max(busy.After, firstDelay), maxDelay)
		}
		a.log.Warn("batch not delivered", "error", err, "retry_in", pause.Round(time.Millisecond))
		if !wait(ctx, pause) {
			return
		}
		delay = min(2*delay, maxDelay)
	}
}

func (a *Agent) sendOldest(ctx context.Context) (bool, error) {
	batch, ok, err := a.spool.Oldest()
	if err != nil {
		return false, a.dropUnreadable(err)
	}
	if !ok {
		return false, nil
	}
	batch.SentAt, batch.Report = time.Now().UTC(), a.board.report()
	err = a.sender.Send(ctx, &batch)
	if errors.Is(err, transport.ErrRejected) { // keeping it would block everything behind it
		a.board.batchesRejected.Add(1)
		a.log.Error("server rejected a batch; it is dropped", "seq", batch.Seq, "error", err)
		err = nil
	}
	if err != nil {
		return false, err
	}
	return true, a.spool.Remove(batch.Seq)
}

// dropUnreadable removes a batch file that was damaged on disk, so that later ones still go out.
func (a *Agent) dropUnreadable(cause error) error {
	seq, ok := a.spool.OldestSeq()
	if !ok {
		return cause
	}
	a.board.batchesRejected.Add(1)
	a.log.Error("batch in the spool cannot be read; it is dropped", "seq", seq, "error", cause)
	return a.spool.Remove(seq)
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
