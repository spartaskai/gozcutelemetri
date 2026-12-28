package caddy

import (
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// line is an entry as Caddy 2 writes it, shortened to the parts that matter and one that does not.
const line = `{"level":"info","ts":1772366400.25,"logger":"http.log.access","msg":"handled request","request":{"remote_ip":"192.0.2.1","method":"GET","uri":"/a"},"bytes_read":0,"duration":0.0125,"size":512,"status":404}`

func TestParse(t *testing.T) {
	r, ok, err := Parser{}.Parse([]byte(line))
	if err != nil || !ok {
		t.Fatalf("got %t, %v", ok, err)
	}
	if want := time.Date(2026, 3, 1, 12, 0, 0, 250_000_000, time.UTC); !r.Time.Equal(want) {
		t.Errorf("time: got %s, want %s", r.Time, want)
	}
	if r.Status != 404 || r.Bytes != 512 {
		t.Errorf("got %+v", r)
	}
	if r.Duration == nil || *r.Duration != 12500*time.Microsecond {
		t.Errorf("duration: got %v", r.Duration)
	}
	if want := (domain.Origin{Client: "192.0.2.1", Method: "GET", Path: "/a"}); r.Origin != want {
		t.Errorf("origin: got %+v, want %+v", r.Origin, want)
	}
}

func TestTheVisitorBehindATrustedProxyIsTheClient(t *testing.T) {
	r, ok, err := Parser{}.Parse([]byte(`{"logger":"http.log.access","ts":1,"status":401,"request":{"remote_ip":"192.0.2.1","client_ip":"198.51.100.7",` +
		`"method":"POST","host":"www.example.com","uri":"/login?next=%2F"}}`))
	if want := (domain.Origin{Client: "198.51.100.7", Method: "POST", Host: "www.example.com", Path: "/login"}); err != nil || !ok || r.Origin != want {
		t.Errorf("got %+v, %t, %v, want %+v", r.Origin, ok, err, want)
	}
}

func TestParseOtherLines(t *testing.T) {
	for name, c := range map[string]struct {
		line   string
		ok     bool
		failed bool
	}{
		"named access logger": {`{"logger":"http.log.access.log0","ts":1,"status":200}`, true, false},
		"error entry":         {`{"logger":"http.log.error","ts":1,"status":502}`, false, false},
		"similar name":        {`{"logger":"http.log.accessory","ts":1,"status":200}`, false, false},
		"start message":       {`{"level":"info","ts":1,"msg":"serving"}`, false, false},
		"no status":           {`{"logger":"http.log.access","ts":1}`, false, true},
		"text time":           {`{"logger":"http.log.access","ts":"2026-03-01","status":200}`, false, true},
		"not JSON":            {`GET / 200`, false, true},
		"cut off":             {line[:80], false, true},
	} {
		r, ok, err := Parser{}.Parse([]byte(c.line))
		if ok != c.ok || (err != nil) != c.failed {
			t.Errorf("%s: got %t, %v", name, ok, err)
		}
		if ok && r.Duration != nil {
			t.Errorf("%s: a missing duration became %s", name, *r.Duration)
		}
	}
}
