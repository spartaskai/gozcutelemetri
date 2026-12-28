package sqlite

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

func TestFailingClients(t *testing.T) {
	s, _ := newStore(t)
	agent, other := newAgent(t, s, "one"), newAgent(t, s, "two")
	repeat := func(n int, q domain.HTTPRequest) []domain.HTTPRequest {
		return slices.Repeat([]domain.HTTPRequest{q}, n)
	}
	proxied := failed(noon, 401, "192.0.2.3", "/login")
	proxied.Source = "proxy"
	requests := slices.Concat(
		repeat(6, failed(noon, 401, "192.0.2.1", "/login")), repeat(6, failed(noon, 429, "192.0.2.1", "/login")),
		repeat(10, failed(noon, 401, "192.0.2.2", "/login")),
		repeat(9, failed(noon, 401, "192.0.2.3", "/login")), repeat(9, proxied), // the same requests in two logs
		repeat(50, failed(noon, 404, "192.0.2.4", "/x")),                      // another status
		repeat(50, failed(noon, 401, "", "/login")),                           // nobody to name
		repeat(50, failed(noon.Add(-11*time.Minute), 401, "192.0.2.5", "/x")), // too old
	)
	// This client fills its rows, so most of its requests have no URL. They count.
	for i := range MaxErrorRowsPerClient + 20 {
		requests = append(requests, failed(noon, 401, "192.0.2.6", fmt.Sprint("/", i)))
	}
	save(t, s, agent, "a", 1, rollup(requests, nil))
	save(t, s, other, "a", 1, rollup(repeat(50, failed(noon, 401, "192.0.2.7", "/login")), nil))

	f := ports.FailureFilter{Statuses: []int{401, 429}, Since: noon.Add(-10 * time.Minute)}
	clients, err := s.FailingClients(t.Context(), agent, f, 10)
	if err != nil || !slices.Equal(clients, []string{"192.0.2.6", "192.0.2.1", "192.0.2.2"}) {
		t.Errorf("got %v, %v", clients, err)
	}
	f.Client = "192.0.2.6"
	failures, err := s.Failures(t.Context(), agent, f)
	if sum := domain.SumFailures(failures); err != nil || sum.Requests != MaxErrorRowsPerClient+20 {
		t.Errorf("got %+v, %v", sum, err)
	}
}

func TestServerErrorsAreCountedPerLog(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	at := func(at time.Time, log string) domain.HTTPRequest {
		return domain.HTTPRequest{Time: at, Source: log, Status: 502}
	}
	save(t, s, agent, "a", 1, rollup([]domain.HTTPRequest{at(noon, "proxy"), at(noon, "proxy"), at(noon, "api"),
		at(noon.Add(-6*time.Minute), "proxy"), failed(noon, 404, "", "/x")}, nil))
	if n, err := s.ServerErrors(t.Context(), agent, noon.Add(-5*time.Minute)); err != nil || n != 2 {
		t.Errorf("got %d, %v", n, err)
	}
	if n, err := s.ServerErrors(t.Context(), agent, noon.Add(time.Hour)); err != nil || n != 0 {
		t.Errorf("without errors: got %d, %v", n, err)
	}
}

func TestEventsAndWaitingAlerts(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	ctx := t.Context()
	update := func(at time.Time, id string, subjects ...string) {
		t.Helper()
		u := ports.EventUpdate{Rule: domain.RuleClientErrors, At: at, Subjects: subjects, EndsAt: at.Add(time.Hour)}
		if id != "" {
			u.Alert, u.Reported = &domain.Alert{ID: id}, subjects[:1]
		}
		if err := s.UpdateEvents(ctx, agent, u); err != nil {
			t.Fatal(err)
		}
	}
	update(noon, "first", "a", "b")
	update(noon.Add(time.Minute), "", "a")
	update(noon.Add(2*time.Minute), "second", "c")
	events, err := s.Events(ctx, agent)
	if err != nil || len(events) != 3 || !events[0].OpenedAt.Equal(noon) || !events[0].ReportedAt.Equal(noon) || !events[1].ReportedAt.IsZero() {
		t.Errorf("got %+v, %v", events, err)
	}
	// The same id again must leave no trace: neither the alert nor its event.
	if err := s.UpdateEvents(ctx, agent, ports.EventUpdate{Rule: domain.RuleNoData, At: noon, Subjects: []string{""}, Alert: &domain.Alert{ID: "first"}}); err == nil {
		t.Error("an id was used twice")
	}
	if err := s.DeleteEndedEvents(ctx, noon.Add(time.Hour+30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if events, err = s.Events(ctx, agent); err != nil || len(events) != 2 || events[0].Subject != "a" || events[1].Subject != "c" {
		t.Errorf("after an hour: got %+v, %v", events, err)
	}

	next := func(want string) {
		t.Helper()
		if a, err := s.NextAlert(ctx); err != nil || a.ID != want {
			t.Fatalf("next alert: got %+v, %v, want %s", a, err, want)
		}
	}
	next("first")
	if err := s.AlertFailed(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	next("second") // one that is refused does not hold up the others
	if r, err := s.RefusedAlerts(ctx); err != nil || r.Count != 1 || !r.Oldest.Equal(noon) {
		t.Errorf("refused: got %+v, %v", r, err)
	}
	if err := s.DeleteAlert(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	next("first")
	if n, err := s.DeleteAlertsBefore(ctx, noon); err != nil || n != 0 {
		t.Errorf("deleted %d, %v", n, err)
	}
	if n, err := s.DeleteAlertsBefore(ctx, noon.Add(time.Second)); err != nil || n != 1 {
		t.Errorf("deleted %d, %v", n, err)
	}
	if _, err := s.NextAlert(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("nothing waits: %v", err)
	}
	if r, err := s.RefusedAlerts(ctx); err != nil || r.Count != 0 || !r.Oldest.IsZero() {
		t.Errorf("nothing is refused: got %+v, %v", r, err)
	}
	update(noon, "third", "d")
	if err := s.ForgetAlerts(ctx); err != nil {
		t.Fatal(err)
	}
	if events, err := s.Events(ctx, agent); err != nil || len(events) != 0 {
		t.Errorf("forgotten events: got %+v, %v", events, err)
	}
	if _, err := s.NextAlert(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("forgotten alerts: %v", err)
	}
}
