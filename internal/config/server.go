package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// PanelAccess says how people reach the panel when it has no certificate of its own.
type PanelAccess string

const (
	// AccessLoopback serves plain HTTP on this machine only; use an SSH tunnel from elsewhere.
	AccessLoopback PanelAccess = "loopback"
	// AccessHTTPSProxy trusts a web server in front of the panel to add HTTPS.
	AccessHTTPSProxy PanelAccess = "https_proxy"
	// AccessContainer is for a container whose port is published on the loopback address.
	AccessContainer PanelAccess = "container"
)

// Server is the configuration of the server.
type Server struct {
	DataDir string `yaml:"data_dir"`
	Ingest  struct {
		Listen   string `yaml:"listen"`
		CertFile string `yaml:"cert_file"`
		KeyFile  string `yaml:"key_file"`
	} `yaml:"ingest"`
	Panel struct {
		Listen   string      `yaml:"listen"`
		Access   PanelAccess `yaml:"access"`
		CertFile string      `yaml:"cert_file"`
		KeyFile  string      `yaml:"key_file"`
	} `yaml:"panel"`
	Retention struct {
		MinuteDays int   `yaml:"minute_days"`
		HourDays   int   `yaml:"hour_days"`
		ErrorDays  int   `yaml:"error_days"`
		MaxSizeMB  int64 `yaml:"max_size_mb"`
	} `yaml:"retention"`
}

const (
	day           = 24 * time.Hour
	minDatabaseMB = 50
	databaseName  = "gozcutelemetri.db"
)

// LoadServer reads and checks a server configuration. All problems are reported together.
func LoadServer(path string) (*Server, error) {
	c := &Server{DataDir: "/var/lib/gozcutelemetri"}
	c.Ingest.Listen = "127.0.0.1:8471"
	c.Panel.Listen, c.Panel.Access = "127.0.0.1:8470", AccessLoopback
	c.Retention.MinuteDays, c.Retention.HourDays, c.Retention.ErrorDays, c.Retention.MaxSizeMB = 30, 365, 30, 1024
	if err := load(path, c); err != nil {
		return nil, err
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("configuration %s:\n%w", path, err)
	}
	return c, nil
}

func (c *Server) check() error {
	problems := []error{
		checkListen("ingest.listen", c.Ingest.Listen),
		checkListen("panel.listen", c.Panel.Listen),
		checkPair("ingest", c.Ingest.CertFile, c.Ingest.KeyFile),
		checkPair("panel", c.Panel.CertFile, c.Panel.KeyFile),
	}
	if c.DataDir == "" {
		problems = append(problems, problem("data_dir is missing"))
	}
	switch c.Panel.Access {
	case AccessLoopback:
		if !isLoopback(c.Panel.Listen) && c.Panel.CertFile == "" {
			problems = append(problems, problem("panel.listen %s is reachable from other machines without HTTPS: "+
				"listen on 127.0.0.1, set panel.cert_file, or set panel.access", c.Panel.Listen))
		}
	case AccessHTTPSProxy, AccessContainer:
	default:
		problems = append(problems, problem("panel.access must be %s, %s or %s", AccessLoopback, AccessHTTPSProxy, AccessContainer))
	}
	if c.Retention.MinuteDays < 1 || c.Retention.HourDays < c.Retention.MinuteDays {
		problems = append(problems, problem("retention: minute_days must be at least 1 and hour_days not smaller"))
	}
	if c.Retention.ErrorDays < 1 {
		problems = append(problems, problem("retention.error_days must be at least 1"))
	}
	if c.Retention.MaxSizeMB < minDatabaseMB {
		problems = append(problems, problem("retention.max_size_mb must be at least %d", minDatabaseMB))
	}
	return errors.Join(problems...)
}

func (c *Server) DatabasePath() string     { return filepath.Join(c.DataDir, databaseName) }
func (c *Server) MinuteAge() time.Duration { return time.Duration(c.Retention.MinuteDays) * day }
func (c *Server) HourAge() time.Duration   { return time.Duration(c.Retention.HourDays) * day }
func (c *Server) ErrorAge() time.Duration  { return time.Duration(c.Retention.ErrorDays) * day }
func (c *Server) MaxBytes() int64          { return c.Retention.MaxSizeMB * megabyte }

// BrowserUsesHTTPS reports whether browsers reach the panel over HTTPS.
func (c *Server) BrowserUsesHTTPS() bool { return c.Panel.CertFile != "" || c.BehindProxy() }

func (c *Server) BehindProxy() bool { return c.Panel.Access == AccessHTTPSProxy }
