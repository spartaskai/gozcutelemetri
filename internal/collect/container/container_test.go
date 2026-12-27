package container

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

var noon = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

type host struct{ cgroups, docker string }

func newHost(t *testing.T) host {
	t.Helper()
	h := host{filepath.Join(t.TempDir(), "cgroup"), filepath.Join(t.TempDir(), "containers")}
	write(t, filepath.Join(h.cgroups, "cgroup.controllers"), "cpu memory")
	if err := os.Mkdir(h.docker, 0o700); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h host) set(t *testing.T, group, id, config, cpu string) {
	t.Helper()
	dir := filepath.Join(h.cgroups, group)
	write(t, filepath.Join(dir, "memory.current"), "1000\n")
	write(t, filepath.Join(dir, "memory.stat"), "anon 600\ninactive_file 300\nactive_file 100\n")
	write(t, filepath.Join(dir, "cpu.stat"), "usage_usec "+cpu+"\nuser_usec 1\n")
	if config != "" {
		write(t, filepath.Join(h.docker, id, "config.v2.json"), config)
	}
}

func TestMeasure(t *testing.T) {
	h := newHost(t)
	systemd, cgroupfs := strings.Repeat("a", idLength), strings.Repeat("b", idLength)
	set := func(cpu string) {
		h.set(t, "system.slice/docker-"+systemd+".scope", systemd, `{"Name":"/web","Config":{"Env":["PASSWORD=x"]}}`, cpu)
		h.set(t, "docker/"+cgroupfs, cgroupfs, `{"Name":""}`, cpu)
		h.set(t, "system.slice/ssh.service", "ssh", "", cpu)
		h.set(t, "docker/buildkit", "buildkit", "", cpu)
	}
	set("1000000")
	r, err := New(h.cgroups, h.docker)
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.Measure(noon)
	if err != nil || len(first) != 2 {
		t.Fatalf("first round: got %+v, %v", first, err)
	}
	set("6000000")
	second, err := r.Measure(noon.Add(10 * time.Second))
	if err != nil || len(second) != 4 {
		t.Fatalf("second round: got %+v, %v", second, err)
	}
	got := map[string]float64{}
	for _, m := range second {
		got[string(m.Name)+" "+m.Label] = m.Value
	}
	for name, want := range map[string]float64{
		string(domain.ContainerMemoryUsed) + " web": 700, string(domain.ContainerCPUUsage) + " web": 50,
		string(domain.ContainerMemoryUsed) + " bbbbbbbbbbbb": 700, string(domain.ContainerCPUUsage) + " bbbbbbbbbbbb": 50,
	} {
		if got[name] != want {
			t.Errorf("%s: got %v, want %v", name, got[name], want)
		}
	}
}

func TestADamagedDescriptionIsNotShown(t *testing.T) {
	h := newHost(t)
	id := strings.Repeat("a", idLength)
	h.set(t, "docker/"+id, id, `{"Name":"/web","Config":{"Env":["PASSWORD=hunter2"`, "1")
	r, err := New(h.cgroups, h.docker)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Measure(noon)
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}

func TestWrongPathsAreErrors(t *testing.T) {
	h := newHost(t)
	if _, err := New(t.TempDir(), h.docker); err == nil {
		t.Error("a directory without cgroups was accepted")
	}
	if _, err := New(h.cgroups, filepath.Join(h.docker, "missing")); err == nil {
		t.Error("a missing container directory was accepted")
	}
}
