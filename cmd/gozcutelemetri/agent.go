package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spartaskai/gozcutelemetri/internal/agent"
	"github.com/spartaskai/gozcutelemetri/internal/collect/accesslog"
	"github.com/spartaskai/gozcutelemetri/internal/collect/caddy"
	"github.com/spartaskai/gozcutelemetri/internal/collect/container"
	"github.com/spartaskai/gozcutelemetri/internal/collect/gin"
	"github.com/spartaskai/gozcutelemetri/internal/collect/host"
	"github.com/spartaskai/gozcutelemetri/internal/collect/nginx"
	"github.com/spartaskai/gozcutelemetri/internal/collect/sample"
	"github.com/spartaskai/gozcutelemetri/internal/collect/tail"
	"github.com/spartaskai/gozcutelemetri/internal/config"
	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/spool"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

func runAgent(ctx context.Context, c *config.Agent, log *slog.Logger) (err error) {
	key, err := c.Key()
	if err != nil {
		return err
	}
	client, err := transport.NewClient(c.Server.URL, key, c.Server.Fingerprint)
	if err != nil {
		return err
	}
	collectors, err := newCollectors(c, log)
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("read host name: %w", err)
	}
	queue, err := spool.Open(c.Spool.Dir, c.SpoolBytes())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, queue.Close()) }()
	log.Info("agent started", "server", c.Server.URL, "sources", len(collectors))
	return agent.New(version, domain.Truncate(hostname, domain.MaxLabelLength), collectors, queue, client, log).Run(ctx)
}

func newCollectors(c *config.Agent, log *slog.Logger) ([]ports.Collector, error) {
	var collectors []ports.Collector
	for _, l := range c.Logs {
		follower := &tail.Tailer{Path: l.Path, FromStart: l.FromStart, Log: log}
		if l.Container != "" {
			follower.Locate = func() (string, error) { return container.LogPath(c.Containers.DockerPath, l.Container) }
		}
		collectors = append(collectors, &accesslog.Collector{
			SourceName: l.Name, SourceKind: l.Type, Parser: parserFor(l), HideClients: !l.ReadsClientIP(), Tailer: follower,
		})
	}
	if c.Host.Enabled {
		disks := make([]host.Disk, 0, len(c.Host.Disks))
		for _, d := range c.Host.Disks {
			disks = append(disks, host.Disk(d))
		}
		reader, err := host.New(c.Host.ProcPath, disks)
		if err != nil {
			return nil, fmt.Errorf("host: %w", err)
		}
		collectors = append(collectors, &sample.Collector{
			SourceName: config.KindHost, SourceKind: config.KindHost, Interval: c.Host.Interval, Measure: reader.Measure})
	}
	if c.Containers.Enabled {
		reader, err := container.New(c.Containers.CgroupPath, c.Containers.DockerPath)
		if err != nil {
			return nil, fmt.Errorf("containers: %w", err)
		}
		collectors = append(collectors, &sample.Collector{
			SourceName: config.KindContainers, SourceKind: config.KindContainers, Interval: c.Containers.Interval, Measure: reader.Measure})
	}
	return collectors, nil
}

// parserFor relies on the checks of the configuration.
func parserFor(l config.Log) accesslog.Parser {
	switch {
	case l.Type == config.KindCaddy:
		return caddy.Parser{}
	case l.Type == config.KindGin:
		return &container.LogParser{Lines: gin.Parser{}}
	case l.Format == config.FormatJSON:
		return nginx.JSON{}
	default:
		return nginx.Combined{}
	}
}
