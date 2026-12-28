// Package container measures Docker containers from the kernel's control groups (cgroup v2) and reads
// their logs. It does not talk to Docker: access to its socket would give the agent control over the host.
package container

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/collect/sample"
	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

const (
	idLength      = 64
	shortIDLength = 12
	// maxContainers bounds the samples of one round.
	maxContainers = 200
	microseconds  = 1e6
)

// Reader measures the running containers.
type Reader struct {
	cgroups   string
	dockerDir string
	cpu       sample.Rate
}

// New checks that cgroups is a cgroup v2 file system. dockerDir is Docker's "containers" directory;
// the names come from there.
func New(cgroups, dockerDir string) (*Reader, error) {
	if _, err := os.Stat(filepath.Join(cgroups, "cgroup.controllers")); err != nil {
		return nil, fmt.Errorf("%s is not a cgroup v2 file system: %w", cgroups, err)
	}
	// Without this check a wrong path would look like a host without containers.
	if _, err := os.ReadDir(dockerDir); err != nil {
		return nil, fmt.Errorf("read Docker's container directory: %w", err)
	}
	return &Reader{cgroups: cgroups, dockerDir: dockerDir}, nil
}

// Measure implements sample.Measure. A container that ends during the round is left out.
func (r *Reader) Measure(now time.Time) ([]domain.MetricSample, error) {
	groups, err := r.find()
	if err != nil {
		return nil, err
	}
	r.cpu.Begin()
	var samples []domain.MetricSample
	var failures []error
	for _, g := range groups {
		values, err := r.measure(g, now)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		samples = append(samples, values...)
		failures = append(failures, err)
	}
	return samples, errors.Join(failures...)
}

type group struct{ id, dir string }

// find knows where Docker puts containers with its two cgroup drivers, systemd and cgroupfs.
func (r *Reader) find() ([]group, error) {
	var groups []group
	for _, layout := range []struct{ parent, prefix, suffix string }{
		{"system.slice", "docker-", ".scope"},
		{"docker", "", ""},
	} {
		parent := filepath.Join(r.cgroups, layout.parent)
		entries, err := os.ReadDir(parent)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list containers: %w", err)
		}
		for _, e := range entries {
			name, hasPrefix := strings.CutPrefix(e.Name(), layout.prefix)
			id, hasSuffix := strings.CutSuffix(name, layout.suffix)
			if e.IsDir() && hasPrefix && hasSuffix && isID(id) {
				groups = append(groups, group{id: id, dir: filepath.Join(parent, e.Name())})
			}
		}
	}
	if len(groups) > maxContainers {
		slices.SortFunc(groups, func(a, b group) int { return strings.Compare(a.id, b.id) })
		return groups[:maxContainers], nil
	}
	return groups, nil
}

func isID(s string) bool {
	return len(s) == idLength && strings.Trim(s, "0123456789abcdef") == ""
}

func (r *Reader) measure(g group, now time.Time) ([]domain.MetricSample, error) {
	name, err := r.name(g.id)
	if err != nil {
		return nil, err
	}
	memory, err := memoryUsed(g.dir)
	if err != nil {
		return nil, fmt.Errorf("memory of container %s: %w", name, err)
	}
	usage, err := field(filepath.Join(g.dir, "cpu.stat"), "usage_usec")
	if err != nil {
		return nil, fmt.Errorf("cpu of container %s: %w", name, err)
	}
	samples := []domain.MetricSample{{Time: now, Name: domain.ContainerMemoryUsed, Label: name, Value: memory}}
	if rate, ok := r.cpu.Per(g.id, usage/microseconds, now); ok {
		samples = append(samples, domain.MetricSample{Time: now, Name: domain.ContainerCPUUsage, Label: name, Value: 100 * rate})
	}
	return samples, nil
}

// name returns the label of a container.
func (r *Reader) name(id string) (string, error) {
	name, err := readName(r.dockerDir, id)
	if err != nil {
		return "", err
	}
	if name == "" {
		return id[:shortIDLength], nil
	}
	return domain.Truncate(name, domain.MaxLabelLength), nil
}

// readName reads only the name from Docker's description of a container. The same file holds the
// container's environment variables, so its content must never be passed on or logged.
func readName(dockerDir, id string) (string, error) {
	file, err := os.Open(filepath.Join(dockerDir, id, "config.v2.json"))
	if err != nil {
		return "", fmt.Errorf("read name of container %s: %w", id[:shortIDLength], err)
	}
	defer file.Close()
	var config struct{ Name string }
	if err := json.NewDecoder(file).Decode(&config); err != nil {
		return "", fmt.Errorf("read name of container %s: the description is not valid JSON", id[:shortIDLength])
	}
	return strings.TrimPrefix(config.Name, "/"), nil
}

// memoryUsed counts like "docker stats": without file cache that the kernel can drop.
func memoryUsed(dir string) (float64, error) {
	content, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return 0, err
	}
	current, err := strconv.ParseFloat(strings.TrimSpace(string(content)), 64)
	if err != nil {
		return 0, err
	}
	cache, err := field(filepath.Join(dir, "memory.stat"), "inactive_file")
	if err != nil {
		return 0, err
	}
	return max(current-cache, 0), nil
}

// field reads one value from a file of "name value" lines.
func field(path, name string) (float64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if key, value, ok := strings.Cut(lines.Text(), " "); ok && key == name {
			return strconv.ParseFloat(value, 64)
		}
	}
	if err := lines.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("%s has no %s", filepath.Base(path), name)
}
