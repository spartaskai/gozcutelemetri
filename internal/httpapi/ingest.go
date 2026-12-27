// Package httpapi serves the two listeners of the server: one takes batches from agents, the other
// serves the panel.
package httpapi

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

const (
	maxCompressed = 1 << 20
	maxBatch      = 8 << 20 // decompressed; a full batch is far smaller
	// maxParallel bounds the memory used by batches that are being read.
	maxParallel      = 8
	busyRetrySeconds = "2"
)

// AgentAuthenticator returns the agent a key belongs to, or domain.ErrUnauthorized.
type AgentAuthenticator interface {
	AuthenticateAgent(ctx context.Context, key string) (int64, error)
}

// BatchAccepter stores a batch exactly once.
type BatchAccepter interface {
	Accept(ctx context.Context, agentID int64, b *domain.Batch) error
}

// Ingest is the handler for agents.
type Ingest struct {
	agents  AgentAuthenticator
	batches BatchAccepter
	log     *slog.Logger
	slots   chan struct{}
}

func NewIngest(agents AgentAuthenticator, batches BatchAccepter, log *slog.Logger) http.Handler {
	h := &Ingest{agents: agents, batches: batches, log: log, slots: make(chan struct{}, maxParallel)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+transport.IngestPath, h.accept)
	return mux
}

func (h *Ingest) accept(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "agent key is missing", http.StatusUnauthorized)
		return
	}
	agentID, err := h.agents.AuthenticateAgent(r.Context(), key)
	if errors.Is(err, domain.ErrUnauthorized) {
		http.Error(w, "agent key is not valid", http.StatusUnauthorized)
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.Header().Set("Retry-After", busyRetrySeconds)
		http.Error(w, "too many batches at once", http.StatusServiceUnavailable)
		return
	}
	batch, status, err := readBatch(w, r)
	if err != nil {
		h.log.Warn("batch refused", "agent", agentID, "error", err)
		http.Error(w, "batch cannot be read", status)
		return
	}
	err = h.batches.Accept(r.Context(), agentID, batch)
	switch {
	case errors.Is(err, domain.ErrInvalid):
		h.log.Warn("batch refused", "agent", agentID, "error", err)
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	case err != nil:
		h.fail(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// readBatch limits the body before and after decompression. A connection that breaks is not the
// batch's fault: it gets a status that makes the agent try again.
func readBatch(w http.ResponseWriter, r *http.Request) (*domain.Batch, int, error) {
	if r.Header.Get("Content-Encoding") != "gzip" {
		return nil, http.StatusBadRequest, errors.New("body is not gzip")
	}
	unzipped, err := gzip.NewReader(http.MaxBytesReader(w, r.Body, maxCompressed))
	if err != nil {
		return nil, readStatus(err), fmt.Errorf("open body: %w", err)
	}
	content, err := io.ReadAll(io.LimitReader(unzipped, maxBatch+1))
	if err != nil {
		return nil, readStatus(err), fmt.Errorf("read body: %w", err)
	}
	if len(content) > maxBatch {
		return nil, http.StatusRequestEntityTooLarge, errors.New("body is too large")
	}
	var batch domain.Batch
	if err := json.Unmarshal(content, &batch); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("decode body: %w", err)
	}
	return &batch, 0, nil
}

func readStatus(err error) int {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge
	}
	if errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) {
		return http.StatusBadRequest
	}
	return http.StatusRequestTimeout
}

func (h *Ingest) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // the agent hung up and will send the batch again
	}
	h.log.Error("batch not stored", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
