// Package caddy reads the JSON access log of the Caddy web server in its default field formats.
package caddy

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// accessLogger is the name of Caddy's access loggers; named ones are below it ("...access.log0").
// Other loggers may write to the same file, and error entries repeat the request.
const accessLogger = "http.log.access"

var errIncomplete = errors.New("access entry without time or status")

type entry struct {
	Logger   string   `json:"logger"`
	Time     *float64 `json:"ts"`       // seconds
	Duration *float64 `json:"duration"` // seconds
	Status   *int     `json:"status"`
	Size     int64    `json:"size"`
	Request  struct {
		RemoteIP string `json:"remote_ip"`
		// ClientIP is the visitor's address when Caddy trusts a proxy in front of it.
		ClientIP string `json:"client_ip"`
		Method   string `json:"method"`
		Host     string `json:"host"`
		URI      string `json:"uri"`
	} `json:"request"`
}

// Parser implements accesslog.Parser.
type Parser struct{}

func (Parser) Parse(line []byte) (domain.HTTPRequest, bool, error) {
	var e entry
	if err := json.Unmarshal(line, &e); err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse caddy entry: %w", err)
	}
	if e.Logger != accessLogger && !strings.HasPrefix(e.Logger, accessLogger+".") {
		return domain.HTTPRequest{}, false, nil
	}
	if e.Time == nil || e.Status == nil {
		return domain.HTTPRequest{}, false, errIncomplete
	}
	request := domain.HTTPRequest{Time: unixTime(*e.Time), Status: *e.Status, Bytes: max(e.Size, 0),
		Origin: domain.NewOrigin(cmp.Or(e.Request.ClientIP, e.Request.RemoteIP), e.Request.Method, e.Request.Host, e.Request.URI)}
	if e.Duration != nil && *e.Duration >= 0 {
		d := time.Duration(*e.Duration * float64(time.Second))
		request.Duration = &d
	}
	return request, true, nil
}

func unixTime(seconds float64) time.Time {
	whole, fraction := math.Modf(seconds)
	return time.Unix(int64(whole), int64(fraction*float64(time.Second))).UTC()
}
