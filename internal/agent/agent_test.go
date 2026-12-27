package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/spool"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

// source hands over numbered requests; the status is the number, the position the count.
type source struct {
	count       int
	brokenUntil time.Time
}

func (*source) Name() string { return "web" }
func (*source) Kind() string { return "test" }

func (s *source) Run(ctx context.Context, from *ports.Position, emit ports.Emit) error {
	next := 0
	if from != nil {
		next = int(from.Offset)
	}
	for ; next < s.count; next++ {
		if next == s.count/2 && time.Now().Before(s.brokenUntil) {
			return errors.New("log is gone")
		}
		e := ports.Emission{Next: &ports.Position{Offset: int64(next + 1)},
			Requests: []domain.HTTPRequest{{Time: time.Now(), Source: "web", Status: next}}}
		if err := emit(ctx, e); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

// sampler emits one metric per second.
type sampler struct{}

func (sampler) Name() string { return "host" }
func (sampler) Kind() string { return "test" }

func (sampler) Run(ctx context.Context, _ *ports.Position, emit ports.Emit) error {
	for wait(ctx, time.Second) {
		if err := emit(ctx, ports.Emission{Metrics: []domain.MetricSample{{Time: time.Now(), Name: domain.HostLoad1, Value: 1}}}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// receiver is the server's side: answer decides what happens to each batch.
type receiver struct {
	down    atomic.Bool
	mu      sync.Mutex
	answer  func(b *domain.Batch) error
	batches []domain.Batch
}

func (r *receiver) Send(_ context.Context, b *domain.Batch) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down.Load() {
		return errors.New("connection refused")
	}
	if r.answer != nil {
		if err := r.answer(b); err != nil {
			return err
		}
	}
	r.batches = append(r.batches, *b)
	return nil
}

func (r *receiver) statuses() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	var got []int
	for _, b := range r.batches {
		for _, q := range b.Requests {
			got = append(got, q.Status)
		}
	}
	return got
}

func (r *receiver) all(t *testing.T) []domain.Batch {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.batches) == 0 {
		t.Fatal("nothing arrived")
	}
	return slices.Clone(r.batches)
}

func (r *receiver) last(t *testing.T) domain.Batch {
	t.Helper()
	batches := r.all(t)
	return batches[len(batches)-1]
}

func start(t *testing.T, dir string, size int64, to Sender, collectors ...ports.Collector) (stop func()) {
	t.Helper()
	s, err := spool.Open(dir, size)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- New("test", "host-1", collectors, s, to, slog.New(slog.DiscardHandler)).Run(ctx) }()
	return func() {
		cancel()
		if err := errors.Join(<-done, s.Close()); err != nil {
			t.Error(err)
		}
	}
}

func wantAll(t *testing.T, got []int, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("got %d records, want %d", len(got), n)
	}
	for i, status := range got {
		if status != i {
			t.Fatalf("record %d is number %d", i, status)
		}
	}
}

func after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestEveryRecordArrivesOnceThroughOutagesAndRestarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir, web := t.TempDir(), &source{count: 3000, brokenUntil: time.Now().Add(5 * time.Second)}
		server := &receiver{}
		server.down.Store(true)
		stop := start(t, dir, 1<<20, server, web)
		after(20 * time.Second)
		stop()
		if got := server.statuses(); len(got) != 0 {
			t.Fatalf("%d records arrived at a server that is down", len(got))
		}
		server.down.Store(false)
		stop = start(t, dir, 1<<20, server, web)
		after(time.Minute)
		stop()
		wantAll(t, server.statuses(), 3000)
	})
}

func TestAFailingSourceIsReportedAndRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &receiver{}
		web := &source{count: 10, brokenUntil: time.Now().Add(10 * time.Second)}
		stop := start(t, t.TempDir(), 1<<20, server, web, sampler{})
		defer stop()
		after(9 * time.Second)
		if s := server.last(t).Report.Sources[1]; s.State != domain.SourceError || s.Error != "log is gone" {
			t.Errorf("the failure is not reported: %+v", s)
		}
		after(time.Minute)
		for _, s := range server.last(t).Report.Sources {
			if s.State != domain.SourceOK || s.Error != "" {
				t.Errorf("source %s did not recover: %+v", s.Name, s)
			}
		}
		wantAll(t, server.statuses(), 10)
	})
}

func TestAnIdleAgentStillReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &receiver{}
		stop := start(t, t.TempDir(), 1<<20, server, &source{})
		defer stop()
		after(5 * time.Minute)
		if n := len(server.all(t)); n < 8 || n > 11 {
			t.Errorf("got %d heartbeats in five minutes", n)
		}
		if r := server.last(t).Report; r.Hostname != "host-1" || len(r.Sources) != 1 {
			t.Errorf("got report %+v", r)
		}
	})
}

func TestAFullSpoolDropsMetricsButNoRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &receiver{}
		server.down.Store(true)
		stop := start(t, t.TempDir(), 16<<10, server, &source{count: 20_000}, sampler{})
		defer stop()
		after(5 * time.Minute)
		server.down.Store(false)
		after(maxDelay) // the longest pause between two attempts
		if first := server.all(t)[0].Report; first.MetricsDropped == 0 || first.Sources[1].State != domain.SourceWaiting {
			t.Errorf("the full spool is not reported: %+v", first)
		}
		after(10 * time.Minute)
		wantAll(t, server.statuses(), 20_000)
		if s := server.last(t).Report.Sources[1]; s.State != domain.SourceOK {
			t.Errorf("source is still %s", s.State)
		}
	})
}

func TestARejectedOrDamagedBatchDoesNotBlockTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		s, err := spool.Open(dir, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 4 {
			if err := s.Append(spool.Records{Requests: []domain.HTTPRequest{{Source: "web", Status: i}}}, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "00000000000000000002.batch"), []byte("not a batch"), 0o600); err != nil {
			t.Fatal(err)
		}
		server := &receiver{answer: func(b *domain.Batch) error {
			if b.Seq == 3 {
				return transport.ErrRejected
			}
			return nil
		}}
		stop := start(t, dir, 1<<20, server)
		defer stop()
		after(time.Minute)
		if got := server.statuses(); len(got) != 2 || got[0] != 0 || got[1] != 3 {
			t.Errorf("got records %v, want [0 3]", got)
		}
		if n := server.last(t).Report.BatchesRejected; n != 2 {
			t.Errorf("%d lost batches are reported, want 2", n)
		}
	})
}

func TestABusyServerSetsThePace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []time.Time
		server := &receiver{}
		server.answer = func(*domain.Batch) error {
			attempts = append(attempts, time.Now())
			if len(attempts) == 1 {
				return &transport.BusyError{After: 17 * time.Second}
			}
			return nil
		}
		stop := start(t, t.TempDir(), 1<<20, server, &source{count: 1})
		after(time.Minute)
		stop()
		if len(attempts) < 2 || attempts[1].Sub(attempts[0]) != 17*time.Second {
			t.Errorf("attempts at %v", attempts)
		}
	})
}
