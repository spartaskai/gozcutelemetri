// Package config reads and checks the configuration files. It is the only place that does.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

const megabyte = 1 << 20

// load reads a file into target, which already holds the defaults. Unknown names are errors, because
// a misspelled setting would otherwise be ignored in silence.
func load(path string, target any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read configuration: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("configuration %s: %w", path, err)
	}
	return nil
}

func problem(format string, args ...any) error { return fmt.Errorf(format, args...) }

func checkListen(name, address string) error {
	if _, _, err := net.SplitHostPort(address); err != nil {
		return problem("%s must be host:port, for example 127.0.0.1:8470", name)
	}
	return nil
}

func isLoopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func checkPair(name, cert, key string) error {
	if (cert == "") != (key == "") {
		return problem("%s.cert_file and %s.key_file belong together", name, name)
	}
	return nil
}

// Kinds of sources. They also appear in the reports of the agent.
const (
	KindCaddy      = "caddy"
	KindNginx      = "nginx"
	KindGin        = "gin"
	KindHost       = "host"
	KindContainers = "containers"

	FormatCombined = "combined"
	FormatJSON     = "json"
)

// LogKinds are the kinds that produce requests.
var LogKinds = []string{KindCaddy, KindNginx, KindGin}

// Agent is the configuration of the agent.
type Agent struct {
	Server struct {
		URL         string `yaml:"url"`
		KeyFile     string `yaml:"key_file"`
		Fingerprint string `yaml:"fingerprint"`
	} `yaml:"server"`
	Spool struct {
		Dir       string `yaml:"dir"`
		MaxSizeMB int64  `yaml:"max_size_mb"`
	} `yaml:"spool"`
	Logs []Log `yaml:"logs"`
	Host struct {
		Enabled  bool          `yaml:"enabled"`
		Interval time.Duration `yaml:"interval"`
		Disks    []Disk        `yaml:"disks"`
		ProcPath string        `yaml:"proc_path"`
	} `yaml:"host"`
	Containers struct {
		Enabled    bool          `yaml:"enabled"`
		Interval   time.Duration `yaml:"interval"`
		CgroupPath string        `yaml:"cgroup_path"`
		DockerPath string        `yaml:"docker_path"`
	} `yaml:"containers"`
}

// Disk is a file system to measure: any path on it, and the name to show for it.
type Disk struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

// Log is one access log.
type Log struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	Format string `yaml:"format"`
	Path   string `yaml:"path"`
	// Container is the name of the container whose output is the log.
	Container string `yaml:"container"`
	FromStart bool   `yaml:"from_start"`
	// ClientIP is nil when the setting is not in the file; see ReadsClientIP.
	ClientIP *bool `yaml:"client_ip"`
}

// ReadsClientIP reports whether the addresses of clients that got an error are sent to the server.
func (l Log) ReadsClientIP() bool { return l.ClientIP == nil || *l.ClientIP }

const (
	minSpoolMB  = 10
	minInterval = time.Second
)

// LoadAgent reads and checks an agent configuration. All problems are reported together.
func LoadAgent(path string) (*Agent, error) {
	c := &Agent{}
	c.Spool.Dir, c.Spool.MaxSizeMB = "/var/lib/gozcutelemetri/spool", 256
	c.Host.Enabled, c.Host.Interval, c.Host.ProcPath = true, 10*time.Second, "/proc"
	c.Host.Disks = []Disk{{Name: "/", Path: "/"}}
	c.Containers.Interval = 10 * time.Second
	c.Containers.CgroupPath, c.Containers.DockerPath = "/sys/fs/cgroup", "/var/lib/docker/containers"
	if err := load(path, c); err != nil {
		return nil, err
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("configuration %s:\n%w", path, err)
	}
	return c, nil
}

func (c *Agent) check() error {
	var problems []error
	if c.Server.URL == "" {
		problems = append(problems, problem("server.url is missing"))
	}
	if c.Server.KeyFile == "" {
		problems = append(problems, problem("server.key_file is missing"))
	}
	if c.Spool.Dir == "" || c.Spool.MaxSizeMB < minSpoolMB {
		problems = append(problems, problem("spool needs a dir and a max_size_mb of at least %d", minSpoolMB))
	}
	if c.Host.Enabled && c.Host.Interval < minInterval {
		problems = append(problems, problem("host.interval must be at least %s", minInterval))
	}
	for i, d := range c.Host.Disks {
		if d.Name == "" || len(d.Name) > domain.MaxLabelLength || d.Path == "" {
			problems = append(problems, problem("host.disks[%d] needs a name and a path", i))
		}
	}
	if c.Containers.Enabled && c.Containers.Interval < minInterval {
		problems = append(problems, problem("containers.interval must be at least %s", minInterval))
	}
	if len(c.Logs) == 0 && !c.Host.Enabled && !c.Containers.Enabled {
		problems = append(problems, problem("nothing to read: configure logs, host or containers"))
	}
	names := map[string]bool{KindHost: true, KindContainers: true}
	for i := range c.Logs {
		if err := c.Logs[i].check(names); err != nil {
			problems = append(problems, fmt.Errorf("logs[%d]: %w", i, err))
		}
	}
	return errors.Join(problems...)
}

func (l *Log) check(names map[string]bool) error {
	if l.Name == "" || len(l.Name) > domain.MaxNameLength {
		return problem("name must have 1 to %d characters", domain.MaxNameLength)
	}
	if names[l.Name] {
		return problem("name %q is already used", l.Name)
	}
	names[l.Name] = true
	if l.Format != "" && l.Type != KindNginx {
		return problem("format is only for type %s", KindNginx)
	}
	if l.Type == KindGin {
		if l.Container == "" || l.Path != "" {
			return problem("type %s needs a container and no path", KindGin)
		}
		return nil
	}
	if l.Container != "" {
		return problem("container is only for type %s", KindGin)
	}
	if !filepath.IsAbs(l.Path) && !strings.HasPrefix(l.Path, "/") {
		return problem("path must be absolute")
	}
	switch l.Type {
	case KindCaddy:
	case KindNginx:
		if l.Format == "" {
			l.Format = FormatCombined
		}
		if l.Format != FormatCombined && l.Format != FormatJSON {
			return problem("format must be %s or %s", FormatCombined, FormatJSON)
		}
	default:
		return problem("type must be %s", strings.Join(LogKinds, ", "))
	}
	return nil
}

// SpoolBytes is the size limit of the spool.
func (c *Agent) SpoolBytes() int64 { return c.Spool.MaxSizeMB * megabyte }

// Key reads the agent's key.
func (c *Agent) Key() (string, error) { return readSecret("server.key_file", c.Server.KeyFile) }

// readSecret reads a file that contains one line. The setting is only for the messages.
func readSecret(setting, path string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", setting, err)
	}
	secret := strings.TrimSpace(string(content))
	if secret == "" {
		return "", fmt.Errorf("%s %s is empty", setting, path)
	}
	if strings.ContainsFunc(secret, func(r rune) bool { return r < ' ' || r > '~' }) {
		return "", fmt.Errorf("%s %s must contain one line of plain characters", setting, path)
	}
	return secret, nil
}
