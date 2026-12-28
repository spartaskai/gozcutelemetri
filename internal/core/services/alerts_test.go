package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/store/sqlite"
)

// receiver remembers what it got. While down it refuses everything.
type receiver struct {
	down   bool
	calls  int
	ids    []string
	alerts []domain.Alert
}

func (r *receiver) Send(_ context.Context, id string, body []byte) (string, error) {
	r.calls++
	if r.down {
		return "", errors.New("down")
	}
	var a domain.Alert
	if err := json.Unmarshal(body, &a); err != nil {
		return "", err
	}
	r.ids, r.alerts = append(r.ids, id), append(r.alerts, a)
	return "200 OK", nil
}

// take returns the summaries of the alerts since the last call.
func (r *receiver) take() string {
	var texts []string
	for _, a := range r.alerts {
		texts = append(texts, a.Summary)
	}
	r.alerts = nil
	return strings.Join(texts, "; ")
}

type watch struct {
	*testing.T
	clock
	receiver
	store  *sqlite.Store
	alerts *Alerts
	agent  int64
	seq    uint64
}

func newWatch(t *testing.T) *watch {
	w := &watch{T: t, clock: clock{noon}, store: newStore(t)}
	access := NewAccess(w.store, w.store, w.now)
	key, err := access.AddAgent(t.Context(), "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if w.agent, err = access.AuthenticateAgent(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	w.alerts = w.restarted()
	return w
}

// restarted returns what a server that starts now works with.
func (w *watch) restarted() *Alerts {
	a := &Alerts{Agents: w.store, Reports: w.store, Store: w.store, Sender: &w.receiver, Now: w.now,
		Log: slog.New(slog.DiscardHandler), Started: w.at}
	a.Rules.ClientErrors.Statuses, a.Rules.ClientErrors.Count, a.Rules.ClientErrors.Within = []int{401, 429}, 20, 10*time.Minute
	a.Rules.ServerErrors.Count, a.Rules.ServerErrors.Within = 10, 5*time.Minute
	a.Rules.DiskPercent, a.Rules.NoData = 90, 5*time.Minute
	return a
}

// send stores what an agent measured now.
func (w *watch) send(requests []domain.HTTPRequest, metrics ...domain.MetricSample) {
	w.Helper()
	w.seq++
	ingest := &Ingest{Store: w.store, MaxAge: 24 * time.Hour, Now: w.now}
	if err := ingest.Accept(w.Context(), w.agent, &domain.Batch{Protocol: 1, Stream: "s", Seq: w.seq, SentAt: w.at,
		Requests: requests, Metrics: metrics}); err != nil {
		w.Fatal(err)
	}
}

func (w *watch) answers(status, n int, client string) []domain.HTTPRequest {
	return slices.Repeat([]domain.HTTPRequest{{Time: w.at, Source: "api", Status: status,
		Origin: domain.Origin{Client: client, Method: "POST", Path: "/login"}}}, n)
}

func (w *watch) disk(percent float64) []domain.MetricSample {
	return []domain.MetricSample{{Time: w.at, Name: domain.HostDiskUsed, Label: "/", Value: percent},
		{Time: w.at, Name: domain.HostDiskTotal, Label: "/", Value: 100}}
}

// pass runs one round and compares the summaries of the alerts that arrive.
func (w *watch) pass(want string) {
	w.Helper()
	if err := w.alerts.Check(w.Context()); err != nil {
		w.Fatal(err)
	}
	if err := w.alerts.Deliver(w.Context()); err != nil {
		w.Fatal(err)
	}
	if got := w.take(); got != want {
		w.Errorf("%s: got %q, want %q", w.at.Format(time.TimeOnly), got, want)
	}
}

func (w *watch) later(d time.Duration) { w.at = w.at.Add(d) }

// A program that answers 429 after ten wrong passwords never answers 401 twenty times.
func TestGuessedPasswordsAreReportedOncePerAttack(t *testing.T) {
	w := newWatch(t)
	const attacker = "198.51.100.7"
	w.send(slices.Concat(w.answers(401, 10, attacker), w.answers(429, 9, attacker), w.answers(401, 19, "192.0.2.1"), w.answers(404, 50, "192.0.2.2")))
	w.pass("")
	w.later(time.Minute)
	w.send(w.answers(429, 5, attacker))
	w.pass("198.51.100.7 got 24 errors (401, 429) on web-1")
	for range 90 { // it goes on for longer than an event needs to end
		w.later(time.Minute)
		w.send(w.answers(429, 5, attacker))
		w.pass("")
	}
	for range 75 {
		w.later(time.Minute)
		w.send(nil)
		w.pass("")
	}
	w.send(w.answers(401, 20, attacker))
	w.pass("198.51.100.7 got 20 errors (401) on web-1")
}

func TestAnAttackFromManyClientsIsNotAFloodOfAlerts(t *testing.T) {
	w := newWatch(t)
	client := func(i int) string { return fmt.Sprintf("198.51.100.%d", i) }
	var first []domain.HTTPRequest
	for i := range 25 {
		first = append(first, w.answers(401, 20+i, client(i))...)
	}
	w.send(first)
	if err := w.alerts.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.alerts.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(w.receiver.alerts) != 1 {
		t.Fatalf("got %d alerts", len(w.receiver.alerts))
	}
	a := w.receiver.alerts[0]
	if a.ClientsTotal != 25 || len(a.Clients) != domain.MaxAlertClients || a.Clients[0].Address != client(24) || a.Clients[0].Requests != 44 {
		t.Errorf("got %+v", a)
	}
	w.take()
	for i := range 9 { // one more client every minute; each is quiet afterwards
		w.later(time.Minute)
		w.send(w.answers(401, 20, client(100+i)))
		w.pass("")
	}
	w.later(time.Minute)
	w.pass("9 clients got many errors (401) on web-1")
	w.later(20 * time.Minute)
	w.send(nil)
	w.pass("")
}

func TestServerErrorsAreReported(t *testing.T) {
	w := newWatch(t)
	w.send(w.answers(502, 9, "192.0.2.1"))
	w.pass("")
	w.later(4 * time.Minute)
	w.send(w.answers(500, 1, "192.0.2.2"))
	if err := w.alerts.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.alerts.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(w.receiver.alerts) != 1 || w.receiver.alerts[0].Failures == nil || w.receiver.alerts[0].Failures.URLs[0].Path != "/login" {
		t.Fatalf("got %+v", w.receiver.alerts)
	}
	if got := w.take(); got != "10 requests failed (500, 502) on web-1" {
		t.Errorf("got %s", got)
	}
	w.later(time.Minute)
	w.send(nil)
	w.pass("")
}

func TestAFullDiskIsReportedOnce(t *testing.T) {
	w := newWatch(t)
	for _, step := range []struct {
		used float64
		want string
	}{{89.9, ""}, {90, "Disk / is 90% full on web-1"}, {95, ""}, {89, ""}, {91, ""}} {
		w.send(nil, w.disk(step.used)...)
		w.pass(step.want)
		w.later(time.Minute)
	}
}

func TestSilentServers(t *testing.T) {
	w := newWatch(t)
	w.later(time.Hour)
	w.pass("") // never heard of
	w.send(nil)
	w.later(4 * time.Minute)
	w.pass("")
	w.later(time.Minute)
	w.pass("No data from web-1 since 2026-03-01 13:00 UTC")
	w.later(time.Minute)
	w.alerts = w.restarted()
	for range 10 { // a restart of the server is not a new event
		w.pass("")
		w.later(time.Minute)
	}
	w.send(nil)
	w.pass("")
	w.later(5 * time.Minute)
	w.pass("No data from web-1 since 2026-03-01 13:16 UTC")

	w.later(time.Minute)
	w.send(nil)
	w.pass("")
	w.later(3 * time.Hour) // now the server itself was away
	w.alerts = w.restarted()
	w.pass("")
	w.later(4 * time.Minute)
	w.pass("")
	w.later(time.Minute)
	w.pass("No data from web-1 since 2026-03-01 13:22 UTC")
}

func TestAlertsWaitForTheReceiver(t *testing.T) {
	w := newWatch(t)
	w.down = true
	w.send(w.answers(500, 10, "192.0.2.1"), w.disk(99)...)
	w.pass("")
	if w.calls != 1 {
		t.Errorf("%d requests to a receiver that is down, want 1", w.calls)
	}
	for range 59 {
		w.later(time.Minute)
		w.send(nil, w.disk(99)...)
		w.pass("")
	}
	if w.calls != 7 { // after 0, 1, 3, 7, 15, 30 and 45 minutes
		t.Errorf("%d requests in an hour", w.calls)
	}
	w.alerts, w.down = w.restarted(), false
	if err := w.alerts.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(w.receiver.alerts) != 2 || w.ids[0] == w.ids[1] || w.ids[0] != w.receiver.alerts[0].ID {
		t.Errorf("got %v", w.ids)
	}
	w.take()
	w.pass("")

	w.down = true
	w.later(2 * time.Hour)
	w.send(nil, w.disk(99)...)
	w.pass("")
	w.down = false
	w.later(alertAge + time.Minute)
	w.send(nil)
	w.pass("") // too old to be news
}

func TestRulesCanBeSwitchedOff(t *testing.T) {
	w := newWatch(t)
	w.alerts.Rules = AlertRules{}
	w.send(slices.Concat(w.answers(500, 100, "192.0.2.1"), w.answers(401, 100, "192.0.2.1")), w.disk(100)...)
	w.pass("")
	w.later(time.Hour)
	w.pass("")
}

func TestTheSampleAlert(t *testing.T) {
	r := &receiver{}
	for range 2 {
		if answer, err := SendSample(t.Context(), r, noon); err != nil || answer != "200 OK" {
			t.Errorf("got %q, %v", answer, err)
		}
	}
	if r.alerts[0].Rule != domain.RuleTest || r.ids[0] == r.ids[1] || r.ids[0] != r.alerts[0].ID {
		t.Errorf("got %+v, ids %v", r.alerts, r.ids)
	}
}
