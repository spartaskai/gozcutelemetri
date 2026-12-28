// Package server puts the server together and runs it.
package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/spartaskai/gozcutelemetri/internal/config"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
	"github.com/spartaskai/gozcutelemetri/internal/httpapi"
	"github.com/spartaskai/gozcutelemetri/internal/store/sqlite"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
	"github.com/spartaskai/gozcutelemetri/web"
)

const (
	headerTimeout  = 10 * time.Second
	readTimeout    = 30 * time.Second
	writeTimeout   = 30 * time.Second
	idleTimeout    = 2 * time.Minute
	maxHeaderBytes = 16 << 10
	stopTimeout    = 10 * time.Second
)

// IngestCertificate returns the certificate that agents see and its fingerprint.
func IngestCertificate(c *config.Server) (tls.Certificate, string, error) {
	var cert tls.Certificate
	var err error
	if c.Ingest.CertFile != "" {
		if cert, err = tls.LoadX509KeyPair(c.Ingest.CertFile, c.Ingest.KeyFile); err != nil {
			err = fmt.Errorf("load ingest certificate: %w", err)
		}
	} else {
		cert, err = ownCertificate(c.DataDir)
	}
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return cert, transport.Fingerprint(cert.Certificate[0]), nil
}

// Run serves agents and the panel until ctx ends.
func Run(ctx context.Context, c *config.Server, log *slog.Logger) (err error) {
	store, err := sqlite.Open(ctx, c.DatabasePath())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	cert, fingerprint, err := IngestCertificate(c)
	if err != nil {
		return err
	}
	files, err := web.Files()
	if err != nil {
		return fmt.Errorf("open panel files: %w", err)
	}
	access := services.NewAccess(store, store, time.Now)
	ingest := &services.Ingest{Store: store, MaxAge: c.MinuteAge(), Now: time.Now}
	reports := &services.Reports{Agents: store, Store: store, Now: time.Now, LogKinds: config.LogKinds}
	retention := &services.Retention{Store: store, MinuteAge: c.MinuteAge(), HourAge: c.HourAge(),
		ErrorAge: c.ErrorAge(), MaxBytes: c.MaxBytes(), Now: time.Now, Log: log}

	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { retention.Run(ctx); return nil })
	group.Go(func() error {
		return serve(ctx, "ingest", c.Ingest.Listen, httpapi.NewIngest(access, ingest, log),
			&tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}, log)
	})
	group.Go(func() error {
		var config *tls.Config
		if c.Panel.CertFile != "" {
			panelCert, err := tls.LoadX509KeyPair(c.Panel.CertFile, c.Panel.KeyFile)
			if err != nil {
				return fmt.Errorf("load panel certificate: %w", err)
			}
			config = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{panelCert}}
		}
		options := httpapi.PanelOptions{SecureCookie: c.BrowserUsesHTTPS(), BehindProxy: c.BehindProxy()}
		return serve(ctx, "panel", c.Panel.Listen, httpapi.NewPanel(access, reports, files, options, log), config, log)
	})
	log.Info("server started", "ingest", c.Ingest.Listen, "panel", c.Panel.Listen, "fingerprint", fingerprint)
	return group.Wait()
}

// serve runs one listener and lets open requests finish when ctx ends.
func serve(ctx context.Context, name, address string, handler http.Handler, config *tls.Config, log *slog.Logger) error {
	server := &http.Server{
		Handler: handler, TLSConfig: config, MaxHeaderBytes: maxHeaderBytes,
		ReadHeaderTimeout: headerTimeout, ReadTimeout: readTimeout, WriteTimeout: writeTimeout, IdleTimeout: idleTimeout,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
		defer cancel()
		stopped <- server.Shutdown(stop)
	}()
	if config != nil {
		err = server.ServeTLS(listener, "", "")
	} else {
		err = server.Serve(listener)
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("%s: %w", name, err)
	}
	return <-stopped
}
