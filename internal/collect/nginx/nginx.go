// Package nginx reads nginx access logs in the predefined "combined" format and in the JSON format
// described in the README, which adds the request time.
package nginx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

const combinedTime = "02/Jan/2006:15:04:05 -0700"

var errFormat = errors.New("line is not in the configured nginx format")

// Combined implements accesslog.Parser for
//
//	$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent"
//
// The format has no request time, so the duration is always missing.
type Combined struct{}

func (Combined) Parse(line []byte) (domain.HTTPRequest, bool, error) {
	open := bytes.Index(line, []byte(" ["))
	if open < 0 {
		return domain.HTTPRequest{}, false, errFormat
	}
	stamp, rest, ok := bytes.Cut(line[open+2:], []byte(`] "`))
	if !ok {
		return domain.HTTPRequest{}, false, errFormat
	}
	at, err := time.Parse(combinedTime, string(stamp))
	if err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse nginx time: %w", err)
	}
	// nginx writes a quote inside a value as \x22, so the next quote ends the request line.
	_, rest, ok = bytes.Cut(rest, []byte(`" `))
	if !ok {
		return domain.HTTPRequest{}, false, errFormat
	}
	fields := bytes.SplitN(rest, []byte(" "), 3)
	if len(fields) < 3 {
		return domain.HTTPRequest{}, false, errFormat
	}
	status, err := strconv.Atoi(string(fields[0]))
	if err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse nginx status: %w", err)
	}
	size, err := strconv.ParseInt(string(fields[1]), 10, 64)
	if err != nil || size < 0 {
		return domain.HTTPRequest{}, false, errFormat
	}
	return domain.HTTPRequest{Time: at.UTC(), Status: status, Bytes: size}, true, nil
}

// JSON implements accesslog.Parser for a log_format with these fields:
//
//	{"time":"$time_iso8601","status":$status,"bytes":$body_bytes_sent,"duration":$request_time}
type JSON struct{}

func (JSON) Parse(line []byte) (domain.HTTPRequest, bool, error) {
	var e struct {
		Time     *time.Time `json:"time"`
		Status   *int       `json:"status"`
		Bytes    int64      `json:"bytes"`
		Duration *float64   `json:"duration"` // seconds
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return domain.HTTPRequest{}, false, fmt.Errorf("parse nginx entry: %w", err)
	}
	if e.Time == nil || e.Status == nil || e.Bytes < 0 {
		return domain.HTTPRequest{}, false, errFormat
	}
	request := domain.HTTPRequest{Time: e.Time.UTC(), Status: *e.Status, Bytes: e.Bytes}
	if e.Duration != nil && *e.Duration >= 0 {
		d := time.Duration(*e.Duration * float64(time.Second))
		request.Duration = &d
	}
	return request, true, nil
}
