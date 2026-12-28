package container

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// entrySize is the length at which Docker cuts a line into several entries.
const entrySize = 16 << 10

// LogPath finds the log of a container by its name. A container that is created again, for example by
// an update, keeps its name and gets a new log. The error is fs.ErrNotExist when there is no such
// container, or no log of it yet.
func LogPath(dockerDir, name string) (string, error) {
	entries, err := os.ReadDir(dockerDir)
	if err != nil {
		return "", fmt.Errorf("read Docker's container directory: %w", err)
	}
	var failures []error
	for _, e := range entries {
		id := e.Name()
		if !isID(id) {
			continue
		}
		found, err := readName(dockerDir, id)
		if err != nil && !errors.Is(err, fs.ErrNotExist) { // a container may be removed since the listing
			failures = append(failures, err)
		}
		if err == nil && found == name {
			path := filepath.Join(dockerDir, id, id+"-json.log")
			if _, err := os.Stat(path); err != nil {
				return "", fmt.Errorf("container %q has no log of Docker's json-file driver: %w", name, err)
			}
			return path, nil
		}
	}
	if len(failures) > 0 {
		return "", errors.Join(failures...)
	}
	return "", fmt.Errorf("container %q: %w", name, fs.ErrNotExist)
}

// LineParser reads one line that a program wrote at the given time. The results are those of
// accesslog.Parser.
type LineParser interface {
	Parse(line string, written time.Time) (domain.HTTPRequest, bool, error)
}

// LogParser implements accesslog.Parser for the log that Docker's json-file driver keeps of a
// container's output. It is for one log only.
type LogParser struct {
	Lines LineParser
	// cut holds the streams, stdout and stderr, whose last entry goes on in the next one.
	cut map[string]bool
}

func (p *LogParser) Parse(entry []byte) (domain.HTTPRequest, bool, error) {
	var e struct {
		Log    string    `json:"log"`
		Stream string    `json:"stream"`
		Time   time.Time `json:"time"`
	}
	if err := json.Unmarshal(entry, &e); err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse container log: %w", err)
	}
	continued := p.cut[e.Stream]
	if p.cut == nil {
		p.cut = map[string]bool{}
	}
	p.cut[e.Stream] = len(e.Log) >= entrySize && !strings.HasSuffix(e.Log, "\n")
	if continued {
		// A client chooses what stands here in a long address. It could look like a request of its own.
		return domain.HTTPRequest{}, false, nil
	}
	return p.Lines.Parse(strings.TrimRight(e.Log, "\r\n"), e.Time)
}
