package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func file(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimalAgent = "server: {url: 'https://x', key_file: /k}\n"

func TestAgentDefaults(t *testing.T) {
	c, err := LoadAgent(file(t, minimalAgent+"logs: [{name: web, type: nginx, path: /var/log/nginx/access.log}]"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Host.Enabled || c.Host.Interval != 10*time.Second || c.Containers.Enabled || c.SpoolBytes() != 256<<20 || c.Logs[0].Format != FormatCombined {
		t.Errorf("got %+v", c)
	}
}

func TestAgentProblems(t *testing.T) {
	log := func(fields string) string { return minimalAgent + "logs: [{" + fields + "}]" }
	for content, want := range map[string]string{
		"":                                                    "server.url",
		"server: {url: 'https://x'}":                          "server.key_file",
		minimalAgent + "hosts: {}":                            "hosts",
		minimalAgent + "host: {enabled: false}":               "nothing to read",
		minimalAgent + "host: {interval: 1ms}":                "host.interval",
		minimalAgent + "host: {disks: [{path: /}]}":           "host.disks[0]",
		minimalAgent + "spool: {max_size_mb: 1}":              "max_size_mb",
		log("name: web, type: caddy"):                         "path",
		log("name: web, type: caddy, path: a.log"):            "absolute",
		log("name: web, type: apache, path: /a"):              "type",
		log("name: web, type: nginx, format: x, path: /a"):    "format",
		log("name: web, type: caddy, format: json, path: /a"): "format",
		log("name: web, type: gin, path: /a"):                 "container",
		log("name: web, type: gin, container: a, path: /a"):   "no path",
		log("name: web, type: caddy, container: a"):           "only for type gin",
		log("name: host, type: caddy, path: /a"):              "already used",
		log("type: caddy, path: /a"):                          "name",
	} {
		if _, err := LoadAgent(file(t, content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want a word about %q", content, err, want)
		}
	}
}

func TestThePanelIsNotOpenedToOthersByAccident(t *testing.T) {
	for panel, ok := range map[string]bool{
		"{}":                                          true,
		"{listen: '[::1]:80'}":                        true,
		"{listen: 'localhost:80'}":                    true,
		"{listen: '0.0.0.0:80'}":                      false,
		"{listen: ':80'}":                             false,
		"{listen: '192.0.2.1:80'}":                    false,
		"{listen: ':80', access: container}":          true,
		"{listen: ':80', access: https_proxy}":        true,
		"{listen: ':80', access: anything}":           false,
		"{listen: ':443', cert_file: a}":              false,
		"{listen: ':443', cert_file: a, key_file: b}": true,
		"{listen: '80'}":                              false,
	} {
		if _, err := LoadServer(file(t, "panel: "+panel)); (err == nil) != ok {
			t.Errorf("%s: %v", panel, err)
		}
	}
}

func TestServerProblems(t *testing.T) {
	for _, content := range []string{"data_dir: ''", "retention: {minute_days: 0}", "retention: {minute_days: 40, hour_days: 30}",
		"retention: {max_size_mb: 1}", "ingest: {listen: x}", "ingest: {key_file: k}", "unknown: 1"} {
		if _, err := LoadServer(file(t, content)); err == nil {
			t.Errorf("%q was accepted", content)
		}
	}
	if _, err := LoadServer(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("a missing file was accepted")
	}
}
