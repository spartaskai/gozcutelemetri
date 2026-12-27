package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// readmeBlock returns the YAML block of the README that starts with the given comment.
func readmeBlock(t *testing.T, title string) string {
	t.Helper()
	content, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(content), "\r\n", "\n"), "```yaml\n# "+title+"\n")
	if !ok {
		t.Fatalf("README has no block %q", title)
	}
	block, _, _ := strings.Cut(rest, "```")
	return block
}

func TestTheReadmeListsTheDefaults(t *testing.T) {
	documented, err := LoadAgent(file(t, readmeBlock(t, "agent.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	minimal, err := LoadAgent(file(t, "server: {url: 'https://127.0.0.1:8471', key_file: /etc/gozcutelemetri/agent.key}\nlogs: []"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(documented, minimal) {
		t.Errorf("agent: README has %+v, the defaults are %+v", documented, minimal)
	}
	server, err := LoadServer(file(t, readmeBlock(t, "server.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	if defaults, err := LoadServer(file(t, "")); err != nil || !reflect.DeepEqual(server, defaults) {
		t.Errorf("server: README has %+v, the defaults are %+v, %v", server, defaults, err)
	}
}

func TestTheShippedFilesAreValid(t *testing.T) {
	if _, err := LoadAgent("../../deploy/agent.yaml"); err != nil {
		t.Error(err)
	}
	if _, err := LoadServer("../../deploy/server.yaml"); err != nil {
		t.Error(err)
	}
}
