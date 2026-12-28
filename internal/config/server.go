package config

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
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
	Alerts Alerts `yaml:"alerts"`
}

// Alerts says when to report something and to whom. Without a webhook nothing is reported.
type Alerts struct {
	Webhook struct {
		URL       string `yaml:"url"`
		Header    string `yaml:"header"`
		TokenFile string `yaml:"token_file"`
	} `yaml:"webhook"`
	Rules struct {
		ClientErrors struct {
			Statuses []int         `yaml:"statuses"`
			Count    int64         `yaml:"count"`
			Within   time.Duration `yaml:"within"`
		} `yaml:"client_errors"`
		ServerErrors struct {
			Count  int64         `yaml:"count"`
			Within time.Duration `yaml:"within"`
		} `yaml:"server_errors"`
		DiskPercent int           `yaml:"disk_percent"`
		NoData      time.Duration `yaml:"no_data"`
	} `yaml:"rules"`
}

const (
	day           = 24 * time.Hour
	minDatabaseMB = 50
	databaseName  = "gozcutelemetri.db"

	// An agent that has nothing to send still reports twice a minute.
	minNoData = 2 * time.Minute
)

// LoadServer reads and checks a server configuration. All problems are reported together.
func LoadServer(path string) (*Server, error) {
	c := &Server{DataDir: "/var/lib/gozcutelemetri"}
	c.Ingest.Listen = "127.0.0.1:8471"
	c.Panel.Listen, c.Panel.Access = "127.0.0.1:8470", AccessLoopback
	c.Retention.MinuteDays, c.Retention.HourDays, c.Retention.ErrorDays, c.Retention.MaxSizeMB = 30, 365, 30, 1024
	rules := &c.Alerts.Rules
	// 429 belongs to 401: many programs answer it after a few wrong passwords.
	rules.ClientErrors.Statuses, rules.ClientErrors.Count, rules.ClientErrors.Within = []int{401, 429}, 20, 10*time.Minute
	rules.ServerErrors.Count, rules.ServerErrors.Within = 10, 5*time.Minute
	rules.DiskPercent, rules.NoData = 90, 5*time.Minute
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
	return errors.Join(append(problems, c.Alerts.check()...)...)
}

// headerName leaves out what no receiver asks for but a typing mistake contains.
var headerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func (a *Alerts) check() []error {
	var problems []error
	if a.Webhook.URL != "" {
		// The address can be a secret, so it is not in the message.
		if u, err := url.Parse(a.Webhook.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			problems = append(problems, problem("alerts.webhook.url must be an http or https address"))
		}
	}
	if (a.Webhook.Header == "") != (a.Webhook.TokenFile == "") {
		problems = append(problems, problem("alerts.webhook.header and alerts.webhook.token_file belong together"))
	}
	if a.Webhook.Header != "" && !headerName.MatchString(a.Webhook.Header) {
		problems = append(problems, problem("alerts.webhook.header must be the name of a header, for example X-Webhook-Token"))
	}
	clients, servers := &a.Rules.ClientErrors, &a.Rules.ServerErrors
	if clients.Count < 0 || servers.Count < 0 {
		problems = append(problems, problem("alerts.rules: a count must not be negative"))
	}
	if len(clients.Statuses) == 0 {
		problems = append(problems, problem("alerts.rules.client_errors.statuses is empty"))
	}
	for _, status := range clients.Statuses {
		if status < 400 || status > 599 {
			problems = append(problems, problem("alerts.rules.client_errors.statuses: %d is not an error", status))
		}
	}
	if !wholeSteps(clients.Within, domain.StepErrors) {
		problems = append(problems, problem("alerts.rules.client_errors.within must be a multiple of 10m, up to 24h"))
	}
	if !wholeSteps(servers.Within, domain.StepMinute) {
		problems = append(problems, problem("alerts.rules.server_errors.within must be a multiple of 1m, up to 24h"))
	}
	if a.Rules.DiskPercent < 0 || a.Rules.DiskPercent > 100 {
		problems = append(problems, problem("alerts.rules.disk_percent must be 0 to 100"))
	}
	if a.Rules.NoData != 0 && a.Rules.NoData < minNoData {
		problems = append(problems, problem("alerts.rules.no_data must be 0s or at least %s", minNoData))
	}
	return problems
}

// wholeSteps reports whether stored buckets of width step can answer for a time. The newest 24 hours are
// never deleted to save space.
func wholeSteps(d, step time.Duration) bool { return d >= step && d <= day && d%step == 0 }

// Token reads the token for the webhook. It is empty when none is configured.
func (a *Alerts) Token() (string, error) {
	if a.Webhook.TokenFile == "" {
		return "", nil
	}
	return readSecret("alerts.webhook.token_file", a.Webhook.TokenFile)
}

func (c *Server) DatabasePath() string     { return filepath.Join(c.DataDir, databaseName) }
func (c *Server) MinuteAge() time.Duration { return time.Duration(c.Retention.MinuteDays) * day }
func (c *Server) HourAge() time.Duration   { return time.Duration(c.Retention.HourDays) * day }
func (c *Server) ErrorAge() time.Duration  { return time.Duration(c.Retention.ErrorDays) * day }
func (c *Server) MaxBytes() int64          { return c.Retention.MaxSizeMB * megabyte }

// BrowserUsesHTTPS reports whether browsers reach the panel over HTTPS.
func (c *Server) BrowserUsesHTTPS() bool { return c.Panel.CertFile != "" || c.BehindProxy() }

func (c *Server) BehindProxy() bool { return c.Panel.Access == AccessHTTPSProxy }
