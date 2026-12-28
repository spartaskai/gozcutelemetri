package sqlite

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

func failed(at time.Time, status int, client, path string) domain.HTTPRequest {
	return domain.HTTPRequest{Time: at, Source: "web", Status: status,
		Origin: domain.Origin{Client: client, Method: "GET", Host: "www.example.com", Path: path}}
}

func everything() ports.ErrorFilter {
	return ports.ErrorFilter{Since: noon.AddDate(0, 0, -30), Limit: 1000}
}

func readErrors(t *testing.T, s *Store, agent int64, f ports.ErrorFilter) (ports.ErrorClients, ports.ErrorURLs) {
	t.Helper()
	clients, err := s.ErrorClients(t.Context(), agent, f)
	if err != nil {
		t.Fatal(err)
	}
	urls, err := s.ErrorURLs(t.Context(), agent, f)
	if err != nil {
		t.Fatal(err)
	}
	return clients, urls
}

func TestErrorsByClientAndURL(t *testing.T) {
	s, _ := newStore(t)
	agent, other := newAgent(t, s, "one"), newAgent(t, s, "two")
	const a, b = "192.0.2.1", "192.0.2.2"
	r := rollup([]domain.HTTPRequest{
		failed(noon, 404, a, "/x"), failed(noon.Add(time.Minute), 404, a, "/x"), failed(noon.Add(time.Hour), 401, a, "/login"),
		failed(noon.Add(2*time.Hour), 502, b, "/x"), failed(noon, 200, b, "/fine"),
		{Time: noon, Source: "old", Status: 500},
	}, nil)
	for range 2 { // the second delivery is a repeat
		save(t, s, agent, "a", 1, r)
	}
	save(t, s, other, "a", 1, rollup([]domain.HTTPRequest{failed(noon, 404, a, "/other")}, nil))

	clients, urls := readErrors(t, s, agent, everything())
	if clients.Total != 3 || urls.Total != 3 || len(clients.Items) != 3 || len(urls.Items) != 3 {
		t.Fatalf("got %+v and %+v", clients, urls)
	}
	first := clients.Items[0]
	if first.Address != a || first.Requests != 3 || first.URLs != 2 || first.MoreURLs || first.Others ||
		!first.First.Equal(noon) || !first.Last.Equal(noon.Add(time.Hour)) ||
		!slices.Equal(first.Statuses, []ports.StatusCount{{Status: 404, Requests: 2}, {Status: 401, Requests: 1}}) {
		t.Errorf("client: got %+v", first)
	}
	if u := urls.Items[0]; u.URL != (ports.URL{Method: "GET", Host: "www.example.com", Path: "/x"}) || u.Requests != 3 || u.Clients != 2 {
		t.Errorf("URL: got %+v", u)
	}
	if !slices.ContainsFunc(clients.Items, func(c ports.ErrorClient) bool { return c.Address == "" && !c.Others && c.Requests == 1 && c.URLs == 0 }) {
		t.Errorf("a request without an address is missing: %+v", clients.Items)
	}

	for name, c := range map[string]struct {
		change        func(*ports.ErrorFilter)
		clients, urls int64
	}{
		"client":         {func(f *ports.ErrorFilter) { f.Client = a }, 1, 2},
		"URL":            {func(f *ports.ErrorFilter) { f.URL = urls.Items[0].URL }, 2, 1},
		"another method": {func(f *ports.ErrorFilter) { f.URL = ports.URL{Method: "POST", Host: "www.example.com", Path: "/x"} }, 0, 0},
		"server errors":  {func(f *ports.ErrorFilter) { f.Class = domain.ClassServerError }, 2, 2},
		"source":         {func(f *ports.ErrorFilter) { f.Source = "old" }, 1, 1},
		"since":          {func(f *ports.ErrorFilter) { f.Since = noon.Add(2 * time.Hour) }, 1, 1},
		"limit":          {func(f *ports.ErrorFilter) { f.Limit = 1 }, 3, 3},
	} {
		f := everything()
		c.change(&f)
		if clients, urls := readErrors(t, s, agent, f); clients.Total != c.clients || urls.Total != c.urls || len(clients.Items) > f.Limit {
			t.Errorf("%s: got %+v and %+v", name, clients, urls)
		}
	}
}

// One scanner may not hide the others, a crowd may not fill the disk, and no request may be lost.
func TestErrorsOverTheLimitsAreCounted(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	const scanner, crowd = 250, 1200
	var requests []domain.HTTPRequest
	for i := range scanner {
		requests = append(requests, failed(noon, 404, "192.0.2.1", fmt.Sprint("/", i)))
	}
	save(t, s, agent, "a", 1, rollup(requests, nil))
	save(t, s, agent, "a", 2, rollup(requests, nil)) // the same paths again
	save(t, s, agent, "a", 3, rollup([]domain.HTTPRequest{failed(noon, 404, "192.0.2.2", "/quiet")}, nil))

	clients, urls := readErrors(t, s, agent, everything())
	top := clients.Items[0]
	if clients.Total != 2 || top.Requests != 2*scanner || top.URLs != MaxErrorRowsPerClient || !top.MoreURLs {
		t.Errorf("scanner: got %+v", clients)
	}
	if u := urls.Items[0]; !u.Others || u.Path != "" || u.Requests != 2*(scanner-MaxErrorRowsPerClient) || u.Clients != 1 || u.MoreClients {
		t.Errorf("other URLs: got %+v", u)
	}

	requests = nil
	for i := range crowd {
		requests = append(requests, failed(noon, 404, fmt.Sprintf("198.51.%d.%d", i/250, i%250), "/"))
	}
	save(t, s, agent, "a", 4, rollup(requests, nil))
	save(t, s, agent, "a", 5, rollup([]domain.HTTPRequest{failed(noon, 404, "192.0.2.2", "/late")}, nil))
	var rows, total int64
	if err := s.read.QueryRow(`SELECT COUNT(*), SUM(requests) FROM error_totals`).Scan(&rows, &total); err != nil {
		t.Fatal(err)
	}
	if rows > MaxErrorRows+3 || total != 2*scanner+crowd+2 {
		t.Errorf("%d rows with %d requests, want %d requests", rows, total, 2*scanner+crowd+2)
	}
	f := everything()
	f.Limit = 2
	clients, urls = readErrors(t, s, agent, f)
	if c := clients.Items[1]; !c.Others || c.Address != "" || c.Requests != crowd-(MaxErrorRows-MaxErrorRowsPerClient-1) {
		t.Errorf("other clients: got %+v", c)
	}
	if u := urls.Items[0]; u.Path != "/" || u.Clients != MaxErrorRows-MaxErrorRowsPerClient-1 {
		t.Errorf("URL of the crowd: got %+v", u)
	}
	if u := urls.Items[1]; !u.Others || !u.MoreClients || u.Requests != 2*scanner+crowd+2-101-899-100 {
		t.Errorf("other URLs of the crowd: got %+v", u)
	}
	f.Client = "192.0.2.2" // it was there before the bucket was full, so it keeps its name
	if clients, _ = readErrors(t, s, agent, f); clients.Total != 1 || clients.Items[0].Requests != 2 || !clients.Items[0].MoreURLs {
		t.Errorf("quiet client: got %+v", clients)
	}
}

// The combined format of nginx has no host, and a broken request line has no method. An empty text in
// the chosen URL is a part of it, not "any".
func TestURLWithoutHostIsSelectedAlone(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	bare := failed(noon, 403, "192.0.2.1", "/x")
	bare.Origin.Host, bare.Origin.Method = "", ""
	save(t, s, agent, "a", 1, rollup([]domain.HTTPRequest{bare, failed(noon, 403, "192.0.2.2", "/x"), failed(noon, 403, "192.0.2.2", "/x")}, nil))
	f := everything()
	f.URL = ports.URL{Path: "/x"}
	clients, urls := readErrors(t, s, agent, f)
	if clients.Total != 1 || clients.Items[0].Address != "192.0.2.1" || urls.Total != 1 || urls.Items[0].URL != f.URL || urls.Items[0].Requests != 1 {
		t.Errorf("got %+v and %+v", clients, urls)
	}
}

// Without a directory of its own, a query that needs a temporary file fails where only the data
// directory is writable.
func TestTemporaryFilesAreInTheDataDirectory(t *testing.T) {
	s, path := newStore(t)
	var dir string
	if err := s.read.QueryRow(`PRAGMA temp_store_directory`).Scan(&dir); err != nil || dir != filepath.Dir(path) {
		t.Errorf("got %q, %v, want %q", dir, err, filepath.Dir(path))
	}
}

func TestOldErrorsAreDeleted(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	if oldest, err := s.OldestError(ctx); err != nil || !oldest.IsZero() {
		t.Errorf("empty: got %s, %v", oldest, err)
	}
	agent := newAgent(t, s, "one")
	save(t, s, agent, "a", 1, rollup([]domain.HTTPRequest{failed(noon, 404, "192.0.2.1", "/"), failed(noon.Add(time.Hour), 404, "192.0.2.2", "/")}, nil))
	if oldest, err := s.OldestError(ctx); err != nil || !oldest.Equal(noon) {
		t.Errorf("oldest: got %s, %v", oldest, err)
	}
	if err := s.DeleteErrorsBefore(ctx, noon.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if clients, _ := readErrors(t, s, agent, everything()); clients.Total != 1 || clients.Items[0].Address != "192.0.2.2" {
		t.Errorf("got %+v", clients)
	}
}
