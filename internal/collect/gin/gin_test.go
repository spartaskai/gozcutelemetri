package gin

import (
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

var written = time.Date(2026, 3, 1, 12, 0, 0, 5, time.UTC)

func TestParse(t *testing.T) {
	const start = "[GIN] 2026/03/01 - 15:00:00 "
	for line, want := range map[string]struct {
		status   int
		duration time.Duration
		origin   domain.Origin
	}{
		start + `| 404 |      1.25ms |       192.0.2.1 | GET      "/wp-login.php?token=secret"`: {
			404, 1250 * time.Microsecond, domain.Origin{Client: "192.0.2.1", Method: "GET", Path: "/wp-login.php"}},
		start + `| 200 |        12µs |     2001:db8::1 | POST     "/a b/\u00fc/\"|x"`: {
			200, 12 * time.Microsecond, domain.Origin{Client: "2001:db8::1", Method: "POST", Path: `/a%20b/%C3%BC/"|x`}},
		start + `| 405 |      1m3.5s |                 | A|B     "/x"`: {
			405, 63500 * time.Millisecond, domain.Origin{Method: "A|B", Path: "/x"}},
		start + `| 414 |          0s |       192.0.2.1 | GET      "/cut\"`: {
			414, 0, domain.Origin{Client: "192.0.2.1", Method: "GET", Path: `/cut\"`}},
	} {
		got, ok, err := Parser{}.Parse(line, written)
		if err != nil || !ok {
			t.Errorf("%s: got %t, %v", line, ok, err)
			continue
		}
		if !got.Time.Equal(written) || got.Status != want.status || got.Duration == nil || *got.Duration != want.duration || got.Origin != want.origin {
			t.Errorf("%s: got %+v", line, got)
		}
	}
}

func TestLinesOfTheProgramAreNotRequests(t *testing.T) {
	for _, line := range []string{"", "server started", "[GIN-debug] GET /a --> main.a (3 handlers)", ` "[GIN] 2026/03/01 | 404 |`} {
		if _, ok, err := (Parser{}).Parse(line, written); ok || err != nil {
			t.Errorf("%q: got %t, %v", line, ok, err)
		}
	}
}

func TestABrokenRequestLineIsAnError(t *testing.T) {
	const start = "[GIN] 2026/03/01 - 15:00:00 "
	for _, line := range []string{
		start, start + "| 404 | 1ms | 192.0.2.1", start + `| x | 1ms | 192.0.2.1 | GET "/"`,
		start + `| 404 | fast | 192.0.2.1 | GET "/"`, start + `| 404 | 1ms | 192.0.2.1 | GET /`, start + `| 404 | 1ms | 192.0.2.1 | GET`,
	} {
		if _, ok, err := (Parser{}).Parse(line, written); ok || err == nil {
			t.Errorf("%q: got %t, %v", line, ok, err)
		}
	}
}
