package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/config"
	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
	"github.com/spartaskai/gozcutelemetri/internal/store/sqlite"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// The whole server with a real agent connection: certificate, key, storage and shutdown.
func TestRun(t *testing.T) {
	c := &config.Server{DataDir: filepath.Join(t.TempDir(), "data")}
	c.Ingest.Listen, c.Panel.Listen = freeAddress(t), freeAddress(t)
	c.Retention.MinuteDays, c.Retention.HourDays, c.Retention.MaxSizeMB = 30, 365, 100
	_, fingerprint, err := IngestCertificate(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, again, err := IngestCertificate(c); err != nil || again != fingerprint {
		t.Fatalf("the certificate changed: %v", err)
	}
	store, err := sqlite.Open(t.Context(), c.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key, err := services.NewAccess(store, store, time.Now).AddAgent(t.Context(), "web-1")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c, slog.New(slog.DiscardHandler)) }()

	client, err := transport.NewClient("https://"+c.Ingest.Listen, key, fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	batch := &domain.Batch{Protocol: 1, Stream: "s", Seq: 1, SentAt: time.Now(),
		Requests: []domain.HTTPRequest{{Time: time.Now(), Source: "web", Status: 200}}}
	for attempt := 0; ; attempt++ {
		if err = client.Send(t.Context(), batch); err == nil {
			break
		}
		if attempt == 50 {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	response, err := http.Get("http://" + c.Panel.Listen + "/api/servers")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("panel without a session: %s", response.Status)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("shutdown: %v", err)
	}
	if agents, err := store.ListAgents(t.Context()); err != nil || agents[0].NewestRecordAt.IsZero() {
		t.Errorf("got %+v, %v", agents, err)
	}
}
