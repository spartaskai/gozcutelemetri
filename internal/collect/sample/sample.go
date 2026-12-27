// Package sample runs readers that measure at a fixed interval.
package sample

import (
	"context"
	"errors"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

// Measure returns the current values. It may return values together with an error when only a part
// could be read.
type Measure func(now time.Time) ([]domain.MetricSample, error)

// Collector measures every Interval.
type Collector struct {
	SourceName string
	SourceKind string
	Interval   time.Duration
	Measure    Measure
}

func (c *Collector) Name() string { return c.SourceName }
func (c *Collector) Kind() string { return c.SourceKind }

// Run implements ports.Collector. A failed measurement ends it, so that the failure is shown and the
// next try happens with a growing delay; the values that could be read are still handed over.
func (c *Collector) Run(ctx context.Context, _ *ports.Position, emit ports.Emit) error {
	ticker := time.NewTicker(c.Interval)
	defer ticker.Stop()
	for {
		metrics, err := c.Measure(time.Now().UTC())
		if len(metrics) > 0 {
			err = errors.Join(err, emit(ctx, ports.Emission{Metrics: metrics}))
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Rate turns growing counters into a change per second. The zero value is ready to use.
type Rate struct {
	previous map[string]reading
	current  map[string]reading
}

type reading struct {
	at    time.Time
	value float64
}

// Begin starts a round of readings. Counters that are not read in a round are forgotten.
func (r *Rate) Begin() {
	r.previous, r.current = r.current, map[string]reading{}
}

// Per returns the growth per second since the last round. It returns false for the first reading and
// when the counter started again from zero.
func (r *Rate) Per(name string, value float64, at time.Time) (float64, bool) {
	r.current[name] = reading{at: at, value: value}
	before, ok := r.previous[name]
	elapsed := at.Sub(before.at).Seconds()
	if !ok || elapsed <= 0 || value < before.value {
		return 0, false
	}
	return (value - before.value) / elapsed, true
}
