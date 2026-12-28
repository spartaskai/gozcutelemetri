// Package accesslog turns the access log of any web server into request records.
package accesslog

import (
	"context"

	"github.com/spartaskai/gozcutelemetri/internal/collect/tail"
	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

// Parser reads one line. It returns false for a valid line that is not a request, and an error for a
// line it cannot read. Implementations must not keep the slice.
type Parser interface {
	Parse(line []byte) (domain.HTTPRequest, bool, error)
}

// Collector follows one access log.
type Collector struct {
	SourceName string
	SourceKind string
	Parser     Parser
	Tailer     *tail.Tailer
	// HideClients leaves out the client addresses.
	HideClients bool
}

func (c *Collector) Name() string { return c.SourceName }
func (c *Collector) Kind() string { return c.SourceKind }

// Run implements ports.Collector. A line that cannot be read is counted and passed over: returning an
// error would stop the reader at the same line forever.
func (c *Collector) Run(ctx context.Context, from *ports.Position, emit ports.Emit) error {
	return c.Tailer.Run(ctx, from, func(ctx context.Context, chunk tail.Chunk) error {
		e := ports.Emission{Next: &chunk.Next, Skipped: chunk.Skipped}
		for _, line := range chunk.Lines {
			request, ok, err := c.Parser.Parse(line)
			if err != nil {
				e.Skipped++
				continue
			}
			if ok {
				request.Source = c.SourceName
				request.Origin = c.origin(&request)
				e.Requests = append(e.Requests, request)
			}
		}
		return emit(ctx, e)
	})
}

// origin is the only place that decides what is said about a client: nothing unless it got an error.
func (c *Collector) origin(r *domain.HTTPRequest) domain.Origin {
	if !domain.IsError(r.Status) {
		return domain.Origin{}
	}
	origin := r.Origin
	if c.HideClients {
		origin.Client = ""
	}
	return origin
}
