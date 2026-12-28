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

func TestAlertSettings(t *testing.T) {
	const hook = "webhook: {url: 'https://example.com/hooks/x'}"
	c, err := LoadServer(file(t, "alerts: {"+hook+", rules: {client_errors: {count: 5}, server_errors: {count: 0}, no_data: 0s}}"))
	if err != nil {
		t.Fatal(err)
	}
	rules := c.Alerts.Rules
	if rules.ClientErrors.Count != 5 || len(rules.ClientErrors.Statuses) != 2 || rules.ClientErrors.Within != 10*time.Minute ||
		rules.ServerErrors.Count != 0 || rules.NoData != 0 || rules.DiskPercent != 90 {
		t.Errorf("a changed rule must leave the other defaults alone: got %+v", rules)
	}
	for _, content := range []string{"webhook: {url: 'example.com/hooks/x'}", "webhook: {url: 'ftp://example.com'}", "webhook: {url: 'https://'}",
		"webhook: {header: X-Token}", "webhook: {token_file: /t}", "webhook: {header: 'X-Token: abc', token_file: /t}",
		"rules: {client_errors: {statuses: []}}", "rules: {client_errors: {statuses: [200]}}", "rules: {client_errors: {count: -1}}",
		"rules: {client_errors: {within: 5m}}", "rules: {client_errors: {within: 15m}}", "rules: {client_errors: {within: 48h}}",
		"rules: {server_errors: {within: 30s}}", "rules: {server_errors: {within: 0s}}", "rules: {disk_percent: 101}", "rules: {no_data: 1m}"} {
		if _, err := LoadServer(file(t, "alerts: {"+content+"}")); err == nil {
			t.Errorf("%q was accepted", content)
		}
	}
	const secret = "https://example.com:port/hooks/s3cret"
	if _, err := LoadServer(file(t, "alerts: {webhook: {url: '"+secret+"'}}")); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the message must not contain the address: %v", err)
	}
}

func TestTheTokenOfTheWebhook(t *testing.T) {
	for content, want := range map[string]string{"abc123\n": "abc123", "Bearer abc\r\n": "Bearer abc", "": "", "\n": "", "one\ntwo": "", "\ufeffabc": ""} {
		var a Alerts
		a.Webhook.TokenFile = file(t, content)
		token, err := a.Token()
		if token != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q, %v", content, token, err)
		}
	}
	var a Alerts
	if token, err := a.Token(); token != "" || err != nil {
		t.Errorf("without a file: got %q, %v", token, err)
	}
	a.Webhook.TokenFile = filepath.Join(t.TempDir(), "missing")
	if _, err := a.Token(); err == nil || !strings.Contains(err.Error(), "alerts.webhook.token_file") {
		t.Errorf("a missing file: %v", err)
	}
}
