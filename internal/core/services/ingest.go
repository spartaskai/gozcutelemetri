// Package services holds the use cases of the server. They depend on ports only.
package services

import (
	"context"
	"fmt"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

// maxClockLead is how far a record may be in the future: clocks differ a little.
const maxClockLead = 10 * time.Minute

// Ingest takes batches from agents.
type Ingest struct {
	Store ports.BatchStore
	// MaxAge is the age from which records are refused. It equals the retention of minute buckets:
	// older records would be deleted at once.
	MaxAge time.Duration
	Now    func() time.Time
}

// Accept stores a batch exactly once, however often it is delivered.
func (s *Ingest) Accept(ctx context.Context, agentID int64, b *domain.Batch) error {
	if err := b.Validate(); err != nil {
		return err
	}
	now := s.Now().UTC()
	rollup := domain.BuildRollup(b, domain.Window{Oldest: now.Add(-s.MaxAge), Newest: now.Add(maxClockLead)})
	contact := ports.Contact{At: now, ClockOffset: b.SentAt.Sub(now), Report: b.Report}
	if _, err := s.Store.SaveBatch(ctx, agentID, b.Stream, b.Seq, rollup, contact); err != nil {
		return fmt.Errorf("store batch %d of agent %d: %w", b.Seq, agentID, err)
	}
	return nil
}
