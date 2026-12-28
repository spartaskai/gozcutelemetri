package nginx

import (
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

type parser interface {
	Parse([]byte) (domain.HTTPRequest, bool, error)
}

func TestParse(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		parser parser
		line   string
		want   *domain.HTTPRequest
	}{
		"combined": {Combined{}, `192.0.2.1 - - [01/Mar/2026:15:00:00 +0300] "GET /a HTTP/1.1" 200 612 "-" "curl/8"`,
			&domain.HTTPRequest{Time: at, Status: 200, Bytes: 612, Origin: domain.Origin{Client: "192.0.2.1", Method: "GET", Path: "/a"}}},
		"combined with escaped quotes": {Combined{}, `192.0.2.1 - bob [01/Mar/2026:12:00:00 +0000] "GET /\x22] \x22 500 1 HTTP/1.1" 404 0 "-" "a \x22 200 9"`,
			&domain.HTTPRequest{Time: at, Status: 404, Origin: domain.Origin{Client: "192.0.2.1", Path: `GET%20/\x22]%20\x22%20500%201%20HTTP/1.1`}}},
		"combined, bracket in the user name": {Combined{}, `192.0.2.1 - a [b] [c [01/Mar/2026:12:00:00 +0000] "GET /a?b HTTP/1.1" 401 0 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 401, Origin: domain.Origin{Client: "192.0.2.1", Method: "GET", Path: "/a"}}},
		"combined, broken request": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "\x16\x03\x01" 400 157 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 400, Bytes: 157, Origin: domain.Origin{Client: "192.0.2.1", Path: `\x16\x03\x01`}}},
		"combined, empty request": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "" 408 0 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 408, Origin: domain.Origin{Client: "192.0.2.1"}}},
		"combined, socket": {Combined{}, `unix: - - [01/Mar/2026:12:00:00 +0000] "GET / HTTP/1.1" 502 0 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 502, Origin: domain.Origin{Method: "GET", Path: "/"}}},
		"combined, cut off":       {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET / HT`, nil},
		"combined, wrong status":  {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET /" ok 1 "-" "-"`, nil},
		"combined, negative size": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET /" 200 -1 "-" "-"`, nil},
		"json": {JSON{}, `{"time":"2026-03-01T15:00:00+03:00","status":201,"bytes":9,"duration":0.120}`,
			&domain.HTTPRequest{Time: at, Status: 201, Bytes: 9}},
		"json with client and URL": {JSON{}, `{"time":"2026-03-01T15:00:00+03:00","status":404,"bytes":9,"duration":0.120,` +
			`"client":"2001:db8::1","method":"GET","host":"www.example.com","uri":"/a?b=c"}`,
			&domain.HTTPRequest{Time: at, Status: 404, Bytes: 9,
				Origin: domain.Origin{Client: "2001:db8::1", Method: "GET", Host: "www.example.com", Path: "/a"}}},
		"json without status": {JSON{}, `{"time":"2026-03-01T15:00:00+03:00"}`, nil},
		"json, cut off":       {JSON{}, `{"time":"2026-03-01T15`, nil},
	} {
		got, ok, err := c.parser.Parse([]byte(c.line))
		if c.want == nil {
			if err == nil {
				t.Errorf("%s: no error", name)
			}
			continue
		}
		if err != nil || !ok || !got.Time.Equal(c.want.Time) || got.Status != c.want.Status || got.Bytes != c.want.Bytes || got.Origin != c.want.Origin {
			t.Errorf("%s: got %+v, %t, %v", name, got, ok, err)
		}
		_, isJSON := c.parser.(JSON)
		if isJSON != (got.Duration != nil) {
			t.Errorf("%s: duration %v", name, got.Duration)
		}
	}
}
