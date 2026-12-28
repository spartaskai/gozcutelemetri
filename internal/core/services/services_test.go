package services

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/store/sqlite"
)

var noon = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// clock is a time that tests move by hand.
type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func newStore(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAgentKeys(t *testing.T) {
	s := newStore(t)
	access := NewAccess(s, s, time.Now)
	ctx := t.Context()
	key, err := access.AddAgent(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	id, err := access.AuthenticateAgent(ctx, key)
	if err != nil || id == 0 {
		t.Fatalf("got %d, %v", id, err)
	}
	other, err := access.AddAgent(ctx, "web-2")
	if err != nil {
		t.Fatal(err)
	}
	mixed := strings.Join([]string{"gzt", strings.Split(key, "_")[1], strings.Split(other, "_")[2]}, "_")
	for _, wrong := range []string{"", "gzt", "gzt__", key + "0", key[1:], mixed, "gzt_0000000000000000_" + strings.Split(key, "_")[2]} {
		if _, err := access.AuthenticateAgent(ctx, wrong); !errors.Is(err, domain.ErrUnauthorized) {
			t.Errorf("key %q: %v", wrong, err)
		}
	}
	replaced, err := access.ReplaceKey(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := access.AuthenticateAgent(ctx, key); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("the old key still works: %v", err)
	}
	if same, err := access.AuthenticateAgent(ctx, replaced); err != nil || same != id {
		t.Errorf("new key: got %d, %v", same, err)
	}
	for _, name := range []string{"", " web", "web ", strings.Repeat("x", domain.MaxNameLength+1)} {
		if _, err := access.AddAgent(ctx, name); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("name %q: %v", name, err)
		}
	}
}

func TestPasswordAndSessions(t *testing.T) {
	s, c := newStore(t), &clock{noon}
	access := NewAccess(s, s, c.now)
	ctx := t.Context()
	const password = "correct horse battery"
	if _, err := access.SignIn(ctx, password); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("without a password: %v", err)
	}
	for _, bad := range []string{"", "short", strings.Repeat("x", maxPassword+1)} {
		if err := access.SetPassword(ctx, bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("password of %d characters: %v", len(bad), err)
		}
	}
	if err := access.SetPassword(ctx, password); err != nil {
		t.Fatal(err)
	}
	if stored, err := s.PasswordHash(ctx); err != nil || strings.Contains(stored, password) {
		t.Errorf("stored form: %q, %v", stored, err)
	}
	for _, wrong := range []string{"", password + " ", strings.ToUpper(password)} {
		if _, err := access.SignIn(ctx, wrong); !errors.Is(err, domain.ErrUnauthorized) {
			t.Errorf("wrong password: %v", err)
		}
	}
	token, err := access.SignIn(ctx, password)
	if err != nil {
		t.Fatal(err)
	}
	signedIn := func(token string) bool {
		ok, err := access.SignedIn(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !signedIn(token) || signedIn("") || signedIn(token+"0") {
		t.Error("session check is wrong")
	}
	c.at = noon.Add(SessionLength)
	if signedIn(token) {
		t.Error("the session did not end")
	}
	c.at = noon
	if err := access.SignOut(ctx, token); err != nil || signedIn(token) {
		t.Errorf("signing out: %v", err)
	}
}

func TestIngestPlacesRecordsByTheirOwnTime(t *testing.T) {
	s, c := newStore(t), &clock{noon}
	ctx := t.Context()
	key, err := NewAccess(s, s, c.now).AddAgent(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewAccess(s, s, c.now).AuthenticateAgent(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	ingest := &Ingest{Store: s, MaxAge: 24 * time.Hour, Now: c.now}
	b := &domain.Batch{Protocol: 1, Stream: "s", Seq: 1, SentAt: noon.Add(5 * time.Second), Requests: []domain.HTTPRequest{
		{Time: noon.Add(-23 * time.Hour), Source: "web", Status: 200},
		{Time: noon.Add(-25 * time.Hour), Source: "web", Status: 200},
		{Time: noon.Add(maxClockLead + time.Second), Source: "web", Status: 200},
	}}
	for range 2 {
		if err := ingest.Accept(ctx, id, b); err != nil {
			t.Fatal(err)
		}
	}
	points, err := s.HTTPPoints(ctx, id, "", ports.Span{From: noon.Add(-48 * time.Hour), To: noon.Add(time.Hour), Step: domain.StepMinute, Point: time.Minute})
	if err != nil || len(points) != 1 || points[0].Requests != 1 || !points[0].At.Equal(noon.Add(-23*time.Hour)) {
		t.Errorf("got %+v, %v", points, err)
	}
	agents, err := s.ListAgents(ctx)
	if err != nil || agents[0].OutOfRange != 2 || agents[0].ClockOffset != 5*time.Second {
		t.Errorf("got %+v, %v", agents, err)
	}
	b.Protocol = 2
	if err := ingest.Accept(ctx, id, b); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("other protocol: %v", err)
	}
}

// disk is a store that only knows how old its data is and how much space a day takes.
type disk struct {
	oldest map[time.Duration]time.Time
	perDay map[time.Duration]int64
	now    time.Time
}

func (d *disk) DeleteBefore(_ context.Context, step time.Duration, before time.Time) error {
	if d.oldest[step].Before(before) {
		d.oldest[step] = before
	}
	return nil
}
func (d *disk) DeleteErrorsBefore(ctx context.Context, before time.Time) error {
	return d.DeleteBefore(ctx, domain.StepErrors, before)
}
func (d *disk) OldestError(ctx context.Context) (time.Time, error) {
	return d.OldestBucket(ctx, domain.StepErrors)
}
func (d *disk) DeleteUnused(context.Context, time.Time, time.Time) error { return nil }
func (d *disk) OldestBucket(_ context.Context, step time.Duration) (time.Time, error) {
	return d.oldest[step], nil
}
func (d *disk) Shrink(context.Context) (int64, error) {
	var size int64
	for step, oldest := range d.oldest {
		size += int64(d.now.Sub(oldest).Hours() / 24 * float64(d.perDay[step]))
	}
	return size, nil
}

func TestRetention(t *testing.T) {
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		limit                              int64
		minutesKept, errorsKept, hoursKept time.Duration
	}{
		"only the age limits":              {1 << 40, 30 * day, 40 * day, 365 * day},
		"the oldest errors go first":       {365 + 30*100 + 35*1000, 30 * day, 35 * day, 365 * day},
		"minutes and errors go together":   {365 + 10*1100, 10 * day, 10 * day, 365 * day},
		"then hours":                       {1100 + 200, day, day, 185 * day},
		"recent data stays over the limit": {1, day, day, 7 * day},
	} {
		d := &disk{now: noon,
			oldest: map[time.Duration]time.Time{domain.StepMinute: noon.Add(-60 * day), domain.StepErrors: noon.Add(-60 * day), domain.StepHour: noon.Add(-800 * day)},
			perDay: map[time.Duration]int64{domain.StepMinute: 100, domain.StepErrors: 1000, domain.StepHour: 1}}
		r := &Retention{Store: d, MinuteAge: 30 * day, HourAge: 365 * day, ErrorAge: 40 * day, MaxBytes: c.limit,
			Now: func() time.Time { return noon }, Log: slog.New(slog.DiscardHandler)}
		if err := r.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
		if minutes, hours := noon.Sub(d.oldest[domain.StepMinute]), noon.Sub(d.oldest[domain.StepHour]); minutes != c.minutesKept || hours != c.hoursKept {
			t.Errorf("%s: kept %s of minutes and %s of hours, want %s and %s", name, minutes, hours, c.minutesKept, c.hoursKept)
		}
		if kept := noon.Sub(d.oldest[domain.StepErrors]); kept != c.errorsKept {
			t.Errorf("%s: kept %s of errors, want %s", name, kept, c.errorsKept)
		}
	}
}

func TestOverview(t *testing.T) {
	s, c := newStore(t), &clock{noon}
	ctx := t.Context()
	access := NewAccess(s, s, c.now)
	ingest := &Ingest{Store: s, MaxAge: 24 * time.Hour, Now: c.now}
	send := func(name string, at time.Time, state domain.SourceState, requests []domain.HTTPRequest, metrics ...domain.MetricSample) {
		t.Helper()
		key, err := access.AddAgent(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		id, err := access.AuthenticateAgent(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		c.at = at
		b := &domain.Batch{Protocol: 1, Stream: "s", Seq: 1, SentAt: at, Requests: requests, Metrics: metrics,
			Report: domain.AgentReport{Sources: []domain.SourceStatus{{Name: "web", Kind: "caddy", State: state}}}}
		if err := ingest.Accept(ctx, id, b); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := access.AddAgent(ctx, "a-new"); err != nil {
		t.Fatal(err)
	}
	slow := 80 * time.Millisecond
	finished := noon.Add(-time.Minute)
	send("b-online", noon.Add(20*time.Second), domain.SourceOK, []domain.HTTPRequest{
		{Time: finished, Source: "web", Status: 200, Duration: &slow}, {Time: finished, Source: "web", Status: 500, Duration: &slow},
		{Time: noon.Add(time.Second), Source: "web", Status: 200}, // this minute is not over
	}, domain.MetricSample{Time: noon, Name: domain.HostLoad1, Value: 2})
	send("c-problem", noon.Add(20*time.Second), domain.SourceError, nil)
	send("d-silent", noon.Add(-2*time.Minute), domain.SourceOK, nil, domain.MetricSample{Time: noon.Add(-2 * time.Minute), Name: domain.HostLoad1, Value: 9})
	c.at = noon.Add(20 * time.Second)

	reports := &Reports{Agents: s, Store: s, Now: c.now, LogKinds: []string{"caddy"}}
	servers, err := reports.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, server := range servers {
		order = append(order, server.Name+" "+string(server.State))
	}
	if got := strings.Join(order, ", "); got != "d-silent offline, c-problem online, a-new new, b-online online" {
		t.Errorf("order: %s", got)
	}
	if servers[0].Latest != nil || servers[0].Traffic != nil {
		t.Error("an offline server shows old values as current")
	}
	if len(servers[0].Logs) != 1 || len(servers[2].Logs) != 0 {
		t.Errorf("logs: offline server %v, new server %v", servers[0].Logs, servers[2].Logs)
	}
	traffic := servers[3].Traffic
	if traffic == nil || traffic.Requests != 2 || traffic.ServerErrors != 1 || traffic.P95 == nil {
		t.Errorf("traffic: got %+v", traffic)
	}
	if len(servers[3].Latest) != 1 {
		t.Errorf("latest: got %+v", servers[3].Latest)
	}
}

func TestEveryRangeIsAlignedAndEndsWithTheLastFinishedPoint(t *testing.T) {
	s := newStore(t)
	now := noon.Add(17*time.Minute + 31*time.Second)
	reports := &Reports{Agents: s, Store: s, Now: func() time.Time { return now }}
	for name, r := range Ranges {
		h, err := reports.History(t.Context(), 1, name, "")
		if err != nil {
			t.Fatal(err)
		}
		if want := int(r.Length / r.Point); len(h.Times) != want {
			t.Errorf("%s: %d points, want %d", name, len(h.Times), want)
		}
		end := h.Times[len(h.Times)-1].Add(r.Point)
		if end.After(now) || !end.Add(r.Point).After(now) || end.Unix()%int64(r.Point.Seconds()) != 0 {
			t.Errorf("%s: last point ends at %s", name, end)
		}
	}
	if _, err := reports.History(t.Context(), 1, "2h", ""); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unknown range: %v", err)
	}
	if _, err := reports.Errors(t.Context(), 1, "2h", ports.ErrorFilter{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("errors, unknown range: %v", err)
	}
}
