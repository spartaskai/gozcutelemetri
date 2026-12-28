package services

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	retentionEvery = 10 * time.Minute
	// The newest data is never deleted to save space.
	keepMinutes = 24 * time.Hour
	keepErrors  = 24 * time.Hour
	keepHours   = 7 * 24 * time.Hour
	// Data deleted in one step when the database is too large.
	minuteSlice = 24 * time.Hour
	errorSlice  = 24 * time.Hour
	hourSlice   = 30 * 24 * time.Hour
)

// Retention deletes data that is too old, and the oldest data when the database is too large.
type Retention struct {
	Store     ports.RetentionStore
	MinuteAge time.Duration
	HourAge   time.Duration
	ErrorAge  time.Duration
	MaxBytes  int64
	Now       func() time.Time
	Log       *slog.Logger
}

// Run works until ctx ends.
func (s *Retention) Run(ctx context.Context) {
	ticker := time.NewTicker(retentionEvery)
	defer ticker.Stop()
	for {
		if err := s.Clean(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("cannot delete old data", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Clean applies the age limits, then the size limit.
func (s *Retention) Clean(ctx context.Context) error {
	now := s.Now().UTC()
	if err := s.Store.DeleteBefore(ctx, domain.StepMinute, now.Add(-s.MinuteAge)); err != nil {
		return fmt.Errorf("delete old minutes: %w", err)
	}
	if err := s.Store.DeleteBefore(ctx, domain.StepHour, now.Add(-s.HourAge)); err != nil {
		return fmt.Errorf("delete old hours: %w", err)
	}
	if err := s.Store.DeleteErrorsBefore(ctx, now.Add(-s.ErrorAge)); err != nil {
		return fmt.Errorf("delete old errors: %w", err)
	}
	// Records older than MinuteAge are refused, so the duplicate mark of a stream that has been
	// silent for longer protects nothing any more.
	if err := s.Store.DeleteUnused(ctx, now, now.Add(-s.MinuteAge)); err != nil {
		return fmt.Errorf("delete unused rows: %w", err)
	}
	return s.shrink(ctx, now)
}

// aged is one kind of data that can be deleted from its oldest end.
type aged struct {
	slice        time.Duration
	keepFrom     time.Time
	oldest       func(context.Context) (time.Time, error)
	deleteBefore func(context.Context, time.Time) error
}

func (s *Retention) buckets(step, slice time.Duration, keepFrom time.Time) aged {
	return aged{slice: slice, keepFrom: keepFrom,
		oldest:       func(ctx context.Context) (time.Time, error) { return s.Store.OldestBucket(ctx, step) },
		deleteBefore: func(ctx context.Context, before time.Time) error { return s.Store.DeleteBefore(ctx, step, before) }}
}

// shrink deletes minutes and errors from the older end first, and hours only when neither is left.
func (s *Retention) shrink(ctx context.Context, now time.Time) error {
	detail := []aged{
		s.buckets(domain.StepMinute, minuteSlice, now.Add(-keepMinutes)),
		{slice: errorSlice, keepFrom: now.Add(-keepErrors), oldest: s.Store.OldestError, deleteBefore: s.Store.DeleteErrorsBefore},
	}
	hours := []aged{s.buckets(domain.StepHour, hourSlice, now.Add(-keepHours))}
	for {
		size, err := s.Store.Shrink(ctx)
		if err != nil {
			return fmt.Errorf("shrink database: %w", err)
		}
		if size <= s.MaxBytes {
			return nil
		}
		deleted, err := deleteOldest(ctx, detail)
		if err == nil && !deleted {
			deleted, err = deleteOldest(ctx, hours)
		}
		if err != nil {
			return err
		}
		if !deleted {
			s.Log.Warn("the database is larger than its limit, but only recent data is left",
				"size_bytes", size, "limit_bytes", s.MaxBytes)
			return nil
		}
		s.Log.Info("deleted the oldest data to stay below the size limit", "size_bytes", size, "limit_bytes", s.MaxBytes)
	}
}

// deleteOldest removes one slice of the kind that has the oldest data, but nothing newer than its
// keepFrom. It returns false when there is nothing to delete.
func deleteOldest(ctx context.Context, kinds []aged) (bool, error) {
	var oldest time.Time
	var from aged
	for _, kind := range kinds {
		at, err := kind.oldest(ctx)
		if err != nil {
			return false, fmt.Errorf("find oldest data: %w", err)
		}
		if !at.IsZero() && at.Before(kind.keepFrom) && (oldest.IsZero() || at.Before(oldest)) {
			oldest, from = at, kind
		}
	}
	if oldest.IsZero() {
		return false, nil
	}
	before := oldest.Add(from.slice)
	if before.After(from.keepFrom) {
		before = from.keepFrom
	}
	if err := from.deleteBefore(ctx, before); err != nil {
		return false, fmt.Errorf("delete oldest data: %w", err)
	}
	return true, nil
}
