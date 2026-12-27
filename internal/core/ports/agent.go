// Package ports holds the interfaces between the core and its adapters.
package ports

import (
	"context"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// Position is how far a reader got in its log. The file is recognised by its content, not by its
// name: Head is a hash of the first HeadLen bytes already read, so a renamed, copied or compressed
// log is still the same file.
type Position struct {
	Offset  int64  `json:"offset"`
	Head    string `json:"head,omitempty"`
	HeadLen int    `json:"head_len,omitempty"`
}

// Emission is what a reader hands over in one step.
type Emission struct {
	Requests []domain.HTTPRequest
	Metrics  []domain.MetricSample
	// Next is the position after Requests; nil for readers that sample instead of reading a file.
	Next *Position
	// Skipped is the number of unreadable lines passed over in this step.
	Skipped uint64
}

// Emit takes an emission. For a reader with a position it waits while there is no room; samples are
// dropped and counted instead, because the next sample replaces them.
type Emit func(ctx context.Context, e Emission) error

// Collector reads one source until ctx ends. It starts after from, or by its own rule when from is
// nil. A returned error is shown as the state of the source and the collector is started again.
type Collector interface {
	Name() string
	Kind() string
	Run(ctx context.Context, from *Position, emit Emit) error
}
