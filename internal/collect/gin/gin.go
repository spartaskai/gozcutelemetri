// Package gin reads the request lines that the logger of the Gin web framework writes, without colors.
package gin

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// prefix begins a request line. Other lines belong to the program.
const prefix = "[GIN] "

var errFormat = errors.New("line is not in Gin's log format")

// Parser implements container.LineParser for
//
//	[GIN] 2026/01/02 - 15:04:05 | 404 |      1.2ms |       192.0.2.1 | GET      "/path"
//
// The format has no host name and no size.
type Parser struct{}

// Parse uses the time at which the line was written: the time inside it has no time zone.
func (Parser) Parse(line string, written time.Time) (domain.HTTPRequest, bool, error) {
	rest, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return domain.HTTPRequest{}, false, nil
	}
	// The method comes from the client and may contain the separator, so it stays with the rest.
	fields := strings.SplitN(rest, "|", 5)
	if len(fields) < 5 {
		return domain.HTTPRequest{}, false, errFormat
	}
	for i, f := range fields {
		fields[i] = strings.TrimSpace(f)
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse gin status: %w", err)
	}
	duration, err := time.ParseDuration(fields[2])
	if err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse gin latency: %w", err)
	}
	method, quoted, _ := strings.Cut(fields[4], " ")
	path, ok := unquote(strings.TrimSpace(quoted))
	if !ok {
		return domain.HTTPRequest{}, false, errFormat
	}
	request := domain.HTTPRequest{Time: written.UTC(), Status: status, Origin: domain.NewOrigin(fields[3], method, "", path)}
	if duration >= 0 { // it is negative when the clock was set back
		request.Duration = &duration
	}
	return request, true, nil
}

// unquote also accepts a text without its end, because a very long line is cut.
func unquote(s string) (string, bool) {
	if text, err := strconv.Unquote(s); err == nil {
		return text, true
	}
	return strings.CutPrefix(s, `"`)
}
