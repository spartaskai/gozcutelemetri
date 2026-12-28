package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
	"github.com/spartaskai/gozcutelemetri/internal/transport"
)

var silent = slog.New(slog.DiscardHandler)

type fakeIngest struct {
	err    error
	stored []*domain.Batch
}

func (f *fakeIngest) AuthenticateAgent(_ context.Context, key string) (int64, error) {
	if key != "good" {
		return 0, domain.ErrUnauthorized
	}
	return 7, nil
}

func (f *fakeIngest) Accept(_ context.Context, agent int64, b *domain.Batch) error {
	if f.err != nil {
		return f.err
	}
	if agent != 7 {
		return errors.New("wrong agent")
	}
	f.stored = append(f.stored, b)
	return nil
}

func zipped(t *testing.T, content []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestIngest(t *testing.T) {
	batch, err := json.Marshal(domain.Batch{Protocol: 1, Stream: "s", Seq: 1})
	if err != nil {
		t.Fatal(err)
	}
	good := zipped(t, batch)
	random := make([]byte, maxCompressed+1000)
	for i := range random {
		random[i] = byte(i * i >> 3)
	}
	for name, c := range map[string]struct {
		key, encoding string
		body          []byte
		fail          error
		status        int
	}{
		"stored":             {"Bearer good", "gzip", good, nil, 204},
		"wrong key":          {"Bearer bad", "gzip", good, nil, 401},
		"no key":             {"", "gzip", good, nil, 401},
		"not compressed":     {"Bearer good", "", batch, nil, 400},
		"not gzip":           {"Bearer good", "gzip", batch, nil, 400},
		"not JSON":           {"Bearer good", "gzip", zipped(t, []byte("hello")), nil, 400},
		"cut off":            {"Bearer good", "gzip", good[:len(good)-10], nil, 408},
		"decompression bomb": {"Bearer good", "gzip", zipped(t, make([]byte, 8*maxBatch)), nil, 413},
		"too large":          {"Bearer good", "gzip", append(good[:10:10], random...), nil, 0},
		"invalid":            {"Bearer good", "gzip", good, domain.ErrInvalid, 422},
		"store fails":        {"Bearer good", "gzip", good, errors.New("secret detail"), 500},
	} {
		f := &fakeIngest{err: c.fail}
		r := httptest.NewRequest(http.MethodPost, transport.IngestPath, bytes.NewReader(c.body))
		r.Header.Set("Authorization", c.key)
		r.Header.Set("Content-Encoding", c.encoding)
		w := httptest.NewRecorder()
		NewIngest(f, f, silent).ServeHTTP(w, r)
		if c.status == 0 { // refused, whatever the reason noticed first
			if w.Code < 400 {
				t.Errorf("%s: status %d", name, w.Code)
			}
		} else if w.Code != c.status {
			t.Errorf("%s: status %d, want %d", name, w.Code, c.status)
		}
		if (len(f.stored) == 1) != (c.status == 204) {
			t.Errorf("%s: %d batches stored", name, len(f.stored))
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: internal error sent to the client", name)
		}
	}
}

type fakePanel struct{ token string }

func (f *fakePanel) SignIn(_ context.Context, password string) (string, error) {
	if password != "right password" {
		return "", domain.ErrUnauthorized
	}
	f.token = "token"
	return f.token, nil
}
func (f *fakePanel) SignedIn(_ context.Context, token string) (bool, error) {
	return token != "" && token == f.token, nil
}
func (f *fakePanel) SignOut(context.Context, string) error { f.token = ""; return nil }
func (*fakePanel) Overview(context.Context) ([]services.ServerStatus, error) {
	return []services.ServerStatus{{Agent: ports.Agent{ID: 1, Name: "web-1"}, State: services.StateNew}}, nil
}
func (*fakePanel) RefusedAlerts(context.Context) (ports.RefusedAlerts, error) {
	return ports.RefusedAlerts{Count: 2, Oldest: time.Unix(60, 0).UTC()}, nil
}
func (*fakePanel) History(_ context.Context, _ int64, name, _ string) (*services.History, error) {
	if name != "1h" {
		return nil, domain.ErrInvalid
	}
	return &services.History{Times: []time.Time{time.Unix(60, 0)}, Point: time.Minute}, nil
}

func (*fakePanel) Errors(_ context.Context, _ int64, name string, f ports.ErrorFilter) (*services.Errors, error) {
	want := ports.ErrorFilter{Source: "web", Class: domain.ClassClientError, Client: "192.0.2.1", URL: ports.URL{Method: "GET", Host: "a.example", Path: "/x&y"}}
	if name != "1h" || f != want {
		return nil, domain.ErrInvalid
	}
	return &services.Errors{}, nil
}

func newTestPanel(files fs.FS, o PanelOptions) http.Handler {
	f := &fakePanel{}
	return NewPanel(f, f, files, o, silent)
}

type call struct {
	method, path, body string
	header             map[string]string
	cookie             *http.Cookie
}

func do(h http.Handler, c call) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
	for k, v := range c.header {
		r.Header.Set(k, v)
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPanelSession(t *testing.T) {
	h := newTestPanel(fstest.MapFS{}, PanelOptions{SecureCookie: true})
	const filtered = "&source=web&class=4&client=192.0.2.1&method=GET&host=a.example&path=%2Fx%26y"
	for _, path := range []string{"/api/session", "/api/servers", "/api/servers/1/metrics?range=1h", "/api/servers/1/errors?range=1h" + filtered} {
		if w := do(h, call{method: "GET", path: path}); w.Code != 401 || strings.Contains(w.Body.String(), "web-1") {
			t.Errorf("%s without a session: %d %s", path, w.Code, w.Body)
		}
	}
	if w := do(h, call{method: "POST", path: "/api/session", body: `{"password":"wrong"}`}); w.Code != 401 || len(w.Result().Cookies()) != 0 {
		t.Errorf("wrong password: %d", w.Code)
	}
	w := do(h, call{method: "POST", path: "/api/session", body: `{"password":"right password"}`})
	if w.Code != 204 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("sign-in: %d", w.Code)
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie is not protected: %s", cookie)
	}
	for path, status := range map[string]int{
		"/api/servers": 200, "/api/servers/1/metrics?range=1h": 200, "/api/servers/1/metrics?range=9h": 400,
		"/api/servers/x/metrics?range=1h": 404, "/api/unknown": 404,
		"/api/servers/1/errors?range=1h" + filtered: 200, "/api/servers/1/errors?range=9h" + filtered: 400,
		"/api/servers/1/errors?range=1h&class=2": 400, "/api/servers/x/errors?range=1h": 404,
	} {
		if w := do(h, call{method: "GET", path: path, cookie: cookie}); w.Code != status {
			t.Errorf("%s: %d, want %d", path, w.Code, status)
		}
	}
	if w := do(h, call{method: "GET", path: "/api/servers", cookie: cookie}); !strings.Contains(w.Body.String(), `"refused_alerts":{"count":2,"oldest_at":"1970-01-01T00:01:00Z"}`) {
		t.Errorf("refused alerts: got %s", w.Body)
	}
	crossSite := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}
	if w := do(h, call{method: "DELETE", path: "/api/session", cookie: cookie, header: crossSite}); w.Code != 403 {
		t.Errorf("request from another site: %d", w.Code)
	}
	if w := do(h, call{method: "DELETE", path: "/api/session", cookie: cookie}); w.Code != 204 {
		t.Errorf("sign-out: %d", w.Code)
	}
	if w := do(h, call{method: "GET", path: "/api/session", cookie: cookie}); w.Code != 401 {
		t.Errorf("after sign-out: %d", w.Code)
	}
}

func TestPasswordGuessingIsSlowedDownPerClient(t *testing.T) {
	const wrong, right = `{"password":"wrong"}`, `{"password":"right password"}`
	from := func(address string) map[string]string {
		return map[string]string{"X-Forwarded-For": "203.0.113.9, " + address}
	}
	h := newTestPanel(fstest.MapFS{}, PanelOptions{BehindProxy: true})
	for range maxFailures {
		if w := do(h, call{method: "POST", path: "/api/session", body: wrong, header: from("192.0.2.1")}); w.Code != 401 {
			t.Fatalf("got %d", w.Code)
		}
	}
	if w := do(h, call{method: "POST", path: "/api/session", body: right, header: from("192.0.2.1")}); w.Code != 429 {
		t.Errorf("the guessing client: %d", w.Code)
	}
	if w := do(h, call{method: "POST", path: "/api/session", body: right, header: from("192.0.2.2")}); w.Code != 204 {
		t.Errorf("another client: %d", w.Code)
	}

	direct := newTestPanel(fstest.MapFS{}, PanelOptions{})
	for i := range maxFailures {
		do(direct, call{method: "POST", path: "/api/session", body: wrong, header: from(string(rune('a' + i)))})
	}
	if w := do(direct, call{method: "POST", path: "/api/session", body: right, header: from("192.0.2.77")}); w.Code != 429 {
		t.Errorf("without a proxy, the client chose its own address: %d", w.Code)
	}
}

func TestTheLimiterForgets(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter()
	l.now = func() time.Time { return now }
	for range maxFailures {
		l.failed("a")
	}
	if l.allow("a") {
		t.Error("allowed after too many failures")
	}
	now = now.Add(failureWindow)
	if !l.allow("a") {
		t.Error("still blocked after the window")
	}
}

func TestPages(t *testing.T) {
	built := fstest.MapFS{"index.html": {Data: []byte("<title>panel</title>")}, "assets/app-1.js": {Data: []byte("run()")}, "logo.svg": {Data: []byte("<svg/>")}}
	h := newTestPanel(built, PanelOptions{})
	for path, want := range map[string]string{"/": "panel", "/metrics?server=1": "panel", "/assets/app-1.js": "run()", "/index.html": "panel", "/assets": "panel"} {
		w := do(h, call{method: "GET", path: path})
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: no content policy", path)
		}
		if cached := strings.Contains(w.Header().Get("Cache-Control"), "immutable"); cached != strings.HasSuffix(path, ".js") {
			t.Errorf("%s: cache header %q", path, w.Header().Get("Cache-Control"))
		}
	}
	if w := do(newTestPanel(fstest.MapFS{}, PanelOptions{}), call{method: "GET", path: "/"}); w.Code != 503 || !strings.Contains(w.Body.String(), "npm run build") {
		t.Errorf("without a build: %d %s", w.Code, w.Body)
	}
}

func TestHistoryShowsGapsAsNull(t *testing.T) {
	at := func(minute int64) time.Time { return time.Unix(minute*60, 0) }
	h := &services.History{
		Times: []time.Time{at(0), at(1), at(2), at(3), at(4)}, Point: time.Minute,
		HTTP:    []ports.HTTPPoint{{At: at(1), Class: 2, Requests: 60}, {At: at(3), Class: 2, Requests: 30}, {At: at(3), Class: 5, Requests: 6}},
		Latency: []ports.LatencyPoint{{At: at(3), Bound: 0, Requests: 10}},
		Metrics: []ports.MetricPoint{{At: at(0), Name: domain.HostDiskUsed, Label: "/", Value: 5}, {At: at(4), Name: domain.HostDiskUsed, Label: "/data", Value: 6}},
	}
	got, err := json.Marshal(historyView(h))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"times":[0,60,120,180,240],"point_seconds":60,` +
		`"requests":[{"class":2,"values":[null,1,null,0.5,0]},{"class":5,"values":[null,0,null,0.1,0]}],` +
		`"latency_p50_ms":[null,null,null,0.5,null],"latency_p95_ms":[null,null,null,0.95,null],` +
		`"metrics":[{"name":"host.disk.used","label":"/","values":[5,null,null,null,null]},{"name":"host.disk.used","label":"/data","values":[null,null,null,null,6]}]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestErrorsShowMissingTextsAsNull(t *testing.T) {
	at := time.Unix(60, 0).UTC()
	count := ports.ErrorCount{Requests: 3, Statuses: []ports.StatusCount{{Status: 404, Requests: 3}}, First: at, Last: at}
	got, err := json.Marshal(errorsView(&services.Errors{
		Clients: ports.ErrorClients{Total: 9, Items: []ports.ErrorClient{{ErrorCount: count, Address: "192.0.2.1", URLs: 2, MoreURLs: true}, {ErrorCount: count, Others: true}}},
		URLs:    ports.ErrorURLs{Total: 1, Items: []ports.ErrorURL{{ErrorCount: count}, {ErrorCount: count, URL: ports.URL{Path: "/x"}, Clients: 1}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	const shared = `{"requests":3,"statuses":[{"status":404,"requests":3}],"first_at":"1970-01-01T00:01:00Z","last_at":"1970-01-01T00:01:00Z",`
	want := `{"clients":{"total":9,"items":[` + shared + `"address":"192.0.2.1","others":false,"urls":2,"more_urls":true},` +
		shared + `"address":null,"others":true,"urls":null,"more_urls":false}]},` +
		`"urls":{"total":1,"items":[` + shared + `"url":null,"others":false,"clients":null,"more_clients":false},` +
		shared + `"url":{"method":"","host":"","path":"/x"},"others":false,"clients":1,"more_clients":false}]}}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A batch that is too large is refused and lost, and clients of the monitored server choose the paths.
func TestTheLargestBatchOfErrorsIsAccepted(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	text := func(characters string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = characters[random.IntN(len(characters))]
		}
		return string(b)
	}
	const printable = "!\"#$%&'()*+,-./0123456789:;<=>@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"
	for name, characters := range map[string]string{"random": printable, "escaped by JSON": `<>&"\`} {
		b := domain.Batch{Protocol: domain.ProtocolVersion, Stream: "s", Seq: 1}
		for range domain.MaxRequestsPerBatch {
			b.Requests = append(b.Requests, domain.HTTPRequest{Time: time.Unix(1, 1), Source: text(characters, domain.MaxNameLength), Status: 404,
				Origin: domain.NewOrigin("2001:db8:1111:2222:3333:4444:5555:6666", text(characters, 99), text(characters, 999), text(characters, 999))})
		}
		body, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Validate(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f := &fakeIngest{}
		w := do(NewIngest(f, f, silent), call{method: "POST", path: transport.IngestPath, body: string(zipped(t, body)),
			header: map[string]string{"Authorization": "Bearer good", "Content-Encoding": "gzip"}})
		if w.Code != 204 || len(f.stored) != 1 {
			t.Errorf("%s: %d bytes, %d", name, len(body), w.Code)
		}
		t.Logf("%s: %d bytes, %d compressed", name, len(body), len(zipped(t, body)))
	}
}
