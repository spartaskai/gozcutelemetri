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
	keepHours   = 7 * 24 * time.Hour
	// Data deleted in one step when the database is too large.
	minuteSlice = 24 * time.Hour
	hourSlice   = 30 * 24 * time.Hour
)

// Retention deletes data that is too old, and the oldest data when the database is too large.
type Retention struct {
	Store     ports.RetentionStore
	MinuteAge time.Duration
	HourAge   time.Duration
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
	// Records older than MinuteAge are refused, so the duplicate mark of a stream that has been
	// silent for longer protects nothing any more.
	if err := s.Store.DeleteUnused(ctx, now, now.Add(-s.MinuteAge)); err != nil {
		return fmt.Errorf("delete unused rows: %w", err)
	}
	return s.shrink(ctx, now)
}

func (s *Retention) shrink(ctx context.Context, now time.Time) error {
	for {
		size, err := s.Store.Shrink(ctx)
		if err != nil {
			return fmt.Errorf("shrink database: %w", err)
		}
		if size <= s.MaxBytes {
			return nil
		}
		deleted, err := s.deleteSlice(ctx, domain.StepMinute, minuteSlice, now.Add(-keepMinutes))
		if err == nil && !deleted {
			deleted, err = s.deleteSlice(ctx, domain.StepHour, hourSlice, now.Add(-keepHours))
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

// deleteSlice removes the oldest slice of one bucket width, but nothing newer than keepFrom.
func (s *Retention) deleteSlice(ctx context.Context, step, slice time.Duration, keepFrom time.Time) (bool, error) {
	oldest, err := s.Store.OldestBucket(ctx, step)
	if err != nil {
		return false, fmt.Errorf("find oldest data: %w", err)
	}
	if oldest.IsZero() || !oldest.Before(keepFrom) {
		return false, nil
	}
	before := oldest.Add(slice)
	if before.After(keepFrom) {
		before = keepFrom
	}
	if err := s.Store.DeleteBefore(ctx, step, before); err != nil {
		return false, fmt.Errorf("delete oldest data: %w", err)
	}
	return true, nil
}
