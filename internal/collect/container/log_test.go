package container

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

func TestLogPathFollowsTheName(t *testing.T) {
	docker := newHost(t).docker
	first, second := strings.Repeat("a", idLength), strings.Repeat("b", idLength)
	describe := func(id, name string) { write(t, filepath.Join(docker, id, "config.v2.json"), `{"Name":"/`+name+`"}`) }
	describe(strings.Repeat("c", idLength), "app-api-10")
	if err := os.Mkdir(filepath.Join(docker, strings.Repeat("d", idLength)), 0o700); err != nil { // being removed
		t.Fatal(err)
	}
	if _, err := LogPath(docker, "app-api-1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without the container: got %v", err)
	}
	for _, id := range []string{first, second} {
		describe(id, "app-api-1")
		if _, err := LogPath(docker, "app-api-1"); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "json-file") {
			t.Errorf("without a log: got %v", err)
		}
		log := filepath.Join(docker, id, id+"-json.log")
		write(t, log, "")
		if path, err := LogPath(docker, "app-api-1"); err != nil || path != log {
			t.Errorf("got %s, %v", path, err)
		}
		if err := os.RemoveAll(filepath.Join(docker, id)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(docker, first, "config.v2.json"), "SECRET=x")
	if _, err := LogPath(docker, "app-api-1"); err == nil || errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("a description that cannot be read: got %v", err)
	}
}

type lines []string

func (l *lines) Parse(line string, written time.Time) (domain.HTTPRequest, bool, error) {
	*l = append(*l, line)
	return domain.HTTPRequest{Time: written}, true, nil
}

func TestTheRestOfACutLineIsNotALine(t *testing.T) {
	var got lines
	p := &LogParser{Lines: &got}
	long := "a" + strings.Repeat("x", entrySize-1)
	for _, e := range []struct {
		stream, log string
		want        bool
	}{
		{"stdout", "one\n", true}, {"stdout", long, true}, {"stderr", "other\r\n", true}, {"stdout", long, false}, {"stdout", "end\n", false},
		{"stdout", "two\n", true}, {"stdout", "last words", true}, {"stdout", "after a restart\n", true},
	} {
		entry, err := json.Marshal(map[string]any{"log": e.log, "stream": e.stream, "time": noon})
		if err != nil {
			t.Fatal(err)
		}
		request, ok, err := p.Parse(entry)
		if err != nil || ok != e.want || (ok && !request.Time.Equal(noon)) {
			t.Errorf("%.20q: got %+v, %t, %v", e.log, request, ok, err)
		}
	}
	if want := []string{"one", long, "other", "two", "last words", "after a restart"}; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %d lines", len(got))
	}
	if _, _, err := p.Parse([]byte("not JSON")); err == nil {
		t.Error("a broken entry was accepted")
	}
}
