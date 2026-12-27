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
			&domain.HTTPRequest{Time: at, Status: 200, Bytes: 612}},
		"combined with escaped quotes": {Combined{}, `192.0.2.1 - bob [01/Mar/2026:12:00:00 +0000] "GET /\x22] \x22 500 1 HTTP/1.1" 404 0 "-" "a \x22 200 9"`,
			&domain.HTTPRequest{Time: at, Status: 404}},
		"combined, broken request": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "\x16\x03\x01" 400 157 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 400, Bytes: 157}},
		"combined, empty request": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "" 408 0 "-" "-"`,
			&domain.HTTPRequest{Time: at, Status: 408}},
		"combined, cut off":       {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET / HT`, nil},
		"combined, wrong status":  {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET /" ok 1 "-" "-"`, nil},
		"combined, negative size": {Combined{}, `192.0.2.1 - - [01/Mar/2026:12:00:00 +0000] "GET /" 200 -1 "-" "-"`, nil},
		"json": {JSON{}, `{"time":"2026-03-01T15:00:00+03:00","status":201,"bytes":9,"duration":0.120}`,
			&domain.HTTPRequest{Time: at, Status: 201, Bytes: 9}},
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
		if err != nil || !ok || !got.Time.Equal(c.want.Time) || got.Status != c.want.Status || got.Bytes != c.want.Bytes {
			t.Errorf("%s: got %+v, %t, %v", name, got, ok, err)
		}
		_, isJSON := c.parser.(JSON)
		if isJSON != (got.Duration != nil) {
			t.Errorf("%s: duration %v", name, got.Duration)
		}
	}
}
