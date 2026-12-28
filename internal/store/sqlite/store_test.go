package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

var noon = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "with space, quote ' & 100%", "test.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func newAgent(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	if err := s.CreateAgent(t.Context(), name, ports.AgentKey{ID: name + "-key", Hash: []byte(name)}, noon); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.AgentByKey(t.Context(), name+"-key")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func rollup(requests []domain.HTTPRequest, metrics []domain.MetricSample) domain.Rollup {
	return domain.BuildRollup(&domain.Batch{Requests: requests, Metrics: metrics},
		domain.Window{Oldest: noon.AddDate(-2, 0, 0), Newest: noon.AddDate(1, 0, 0)})
}

func save(t *testing.T, s *Store, agent int64, stream string, seq uint64, r domain.Rollup) bool {
	t.Helper()
	stored, err := s.SaveBatch(t.Context(), agent, stream, seq, r, ports.Contact{At: noon})
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func requestsAt(at time.Time, n int) []domain.HTTPRequest {
	d := 20 * time.Millisecond
	requests := make([]domain.HTTPRequest, n)
	for i := range requests {
		requests[i] = domain.HTTPRequest{Time: at, Source: "web", Status: 200, Bytes: 1, Duration: &d}
	}
	return requests
}

func wholeDay(step time.Duration) ports.Span {
	return ports.Span{From: noon.Add(-12 * time.Hour), To: noon.Add(12 * time.Hour), Step: step, Point: step}
}

func count(t *testing.T, s *Store, agent int64, step time.Duration) int64 {
	t.Helper()
	points, err := s.HTTPPoints(t.Context(), agent, "", wholeDay(step))
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, p := range points {
		n += p.Requests
	}
	return n
}

func TestABatchIsCountedOnce(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	r := rollup(requestsAt(noon, 3), []domain.MetricSample{{Time: noon, Name: domain.HostLoad1, Value: 2}})
	for i, want := range []struct {
		stream string
		seq    uint64
		stored bool
	}{{"a", 1, true}, {"a", 1, false}, {"a", 2, true}, {"a", 1, false}, {"b", 1, true}, {"a", 2, false}} {
		if got := save(t, s, agent, want.stream, want.seq, r); got != want.stored {
			t.Errorf("delivery %d: stored is %t", i, got)
		}
	}
	for _, step := range domain.Steps {
		if got := count(t, s, agent, step); got != 9 {
			t.Errorf("step %s: got %d requests, want 9", step, got)
		}
	}
	latency, err := s.LatencyPoints(t.Context(), agent, "web", wholeDay(domain.StepHour))
	if err != nil || len(latency) != 1 || latency[0].Requests != 9 || latency[0].Bound != 4 {
		t.Errorf("latency: got %+v, %v", latency, err)
	}
}

// Without the mark in the same transaction, a failure between both would lose or repeat the batch.
func TestAFailedBatchLeavesNoTrace(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	if _, err := s.write.Exec(`CREATE TRIGGER broken BEFORE INSERT ON metric_totals BEGIN SELECT RAISE(ABORT, 'disk trouble'); END`); err != nil {
		t.Fatal(err)
	}
	r := rollup(requestsAt(noon, 3), []domain.MetricSample{{Time: noon, Name: domain.HostLoad1, Value: 2}})
	if _, err := s.SaveBatch(t.Context(), agent, "a", 1, r, ports.Contact{At: noon}); err == nil {
		t.Fatal("no error")
	}
	if got := count(t, s, agent, domain.StepMinute); got != 0 {
		t.Errorf("%d requests of a failed batch were kept", got)
	}
	if _, err := s.write.Exec(`DROP TRIGGER broken`); err != nil {
		t.Fatal(err)
	}
	if !save(t, s, agent, "a", 1, r) {
		t.Error("the batch counts as stored after it had failed")
	}
}

func TestAgentsDoNotSeeEachOther(t *testing.T) {
	s, _ := newStore(t)
	one, two := newAgent(t, s, "one"), newAgent(t, s, "two")
	save(t, s, one, "a", 1, rollup(requestsAt(noon, 3), []domain.MetricSample{{Time: noon, Name: domain.HostLoad1, Value: 2}}))
	if got := count(t, s, two, domain.StepMinute); got != 0 {
		t.Errorf("agent two has %d requests of agent one", got)
	}
	latest, err := s.LatestMetrics(t.Context(), two, noon.Add(-time.Hour))
	if err != nil || len(latest) != 0 {
		t.Errorf("got %+v, %v", latest, err)
	}
	if !save(t, s, two, "a", 1, rollup(nil, nil)) {
		t.Error("the same stream name of another agent counts as a repeat")
	}
}

func TestPointsAddUpBucketsAndAverageMetrics(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	sample := func(offset time.Duration, v float64) domain.MetricSample {
		return domain.MetricSample{Time: noon.Add(offset), Name: domain.HostCPUUsage, Value: v}
	}
	save(t, s, agent, "a", 1, rollup(append(requestsAt(noon, 1), requestsAt(noon.Add(4*time.Minute), 2)...),
		[]domain.MetricSample{sample(10*time.Second, 10), sample(0, 40), sample(2*time.Minute, 70)}))
	save(t, s, agent, "a", 2, rollup(requestsAt(noon.Add(5*time.Minute), 4), []domain.MetricSample{sample(5*time.Minute, 5)}))
	span := ports.Span{From: noon, To: noon.Add(10 * time.Minute), Step: domain.StepMinute, Point: 5 * time.Minute}

	requests, err := s.HTTPPoints(t.Context(), agent, "web", span)
	if err != nil || len(requests) != 2 || requests[0].Requests != 3 || requests[1].Requests != 4 || !requests[1].At.Equal(noon.Add(5*time.Minute)) {
		t.Errorf("requests: got %+v, %v", requests, err)
	}
	if none, err := s.HTTPPoints(t.Context(), agent, "other", span); err != nil || len(none) != 0 {
		t.Errorf("other source: got %+v, %v", none, err)
	}
	metrics, err := s.MetricPoints(t.Context(), agent, span)
	if err != nil || len(metrics) != 2 || metrics[0].Value != 40 || metrics[1].Value != 5 {
		t.Errorf("metrics: got %+v, %v", metrics, err)
	}
	latest, err := s.LatestMetrics(t.Context(), agent, noon)
	if err != nil || len(latest) != 1 || latest[0].Value != 5 || !latest[0].At.Equal(noon.Add(5*time.Minute)) {
		t.Errorf("latest: got %+v, %v", latest, err)
	}
}

func TestALateSampleDoesNotReplaceANewerOne(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	for i, offset := range []time.Duration{30 * time.Second, 10 * time.Second} {
		save(t, s, agent, "a", uint64(i+1), rollup(nil, []domain.MetricSample{
			{Time: noon.Add(offset), Name: domain.HostLoad1, Value: offset.Seconds()}}))
	}
	latest, err := s.LatestMetrics(t.Context(), agent, noon)
	if err != nil || len(latest) != 1 || latest[0].Value != 30 {
		t.Errorf("got %+v, %v", latest, err)
	}
}

func TestTheNumberOfSeriesIsLimited(t *testing.T) {
	s, _ := newStore(t)
	agent := newAgent(t, s, "one")
	metrics := make([]domain.MetricSample, MaxSeriesPerAgent+5)
	for i := range metrics {
		metrics[i] = domain.MetricSample{Time: noon, Name: domain.ContainerMemoryUsed, Label: fmt.Sprint(i), Value: 1}
	}
	save(t, s, agent, "a", 1, rollup(nil, metrics))
	agents, err := s.ListAgents(t.Context())
	if err != nil || agents[0].SeriesRefused != 5 {
		t.Errorf("got %+v, %v", agents, err)
	}
}

func TestAgentsAndKeys(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	id := newAgent(t, s, "one")
	if err := s.CreateAgent(ctx, "one", ports.AgentKey{ID: "x", Hash: []byte("x")}, noon); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("a second agent with the same name: %v", err)
	}
	if err := s.ReplaceAgentKey(ctx, "nobody", ports.AgentKey{ID: "x", Hash: []byte("x")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("new key for an unknown agent: %v", err)
	}
	if err := s.ReplaceAgentKey(ctx, "one", ports.AgentKey{ID: "new", Hash: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AgentByKey(ctx, "one-key"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("the old key: %v", err)
	}
	agents, err := s.ListAgents(ctx)
	if err != nil || len(agents) != 1 || !agents[0].LastSeenAt.IsZero() || !agents[0].NewestRecordAt.IsZero() {
		t.Fatalf("got %+v, %v", agents, err)
	}
	report := domain.AgentReport{Hostname: "h", Sources: []domain.SourceStatus{{Name: "web", State: domain.SourceError, Error: "gone"}}}
	r := rollup(requestsAt(noon.Add(-time.Minute), 1), nil)
	r.OutOfRange = 2
	if _, err := s.SaveBatch(ctx, id, "a", 1, r, ports.Contact{At: noon, ClockOffset: -3 * time.Second, Report: report}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBatch(ctx, id, "a", 2, domain.Rollup{}, ports.Contact{At: noon.Add(time.Second), Report: report}); err != nil {
		t.Fatal(err)
	}
	if agents, err = s.ListAgents(ctx); err != nil {
		t.Fatal(err)
	}
	a := agents[0]
	if !a.LastSeenAt.Equal(noon.Add(time.Second)) || !a.NewestRecordAt.Equal(noon.Add(-time.Minute)) || a.OutOfRange != 2 ||
		a.Report.Sources[0].Error != "gone" {
		t.Errorf("got %+v", a)
	}
}

func TestSessionsEndWithTimeAndWithANewPassword(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	valid := func(token string, at time.Time) bool {
		ok, err := s.SessionValid(ctx, []byte(token), at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if _, err := s.PasswordHash(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("without a password: %v", err)
	}
	for _, token := range []string{"a", "b"} {
		if err := s.CreateSession(ctx, []byte(token), noon.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if !valid("a", noon) || valid("a", noon.Add(time.Hour)) || valid("c", noon) {
		t.Error("session validity is wrong")
	}
	if err := s.DeleteSession(ctx, []byte("a")); err != nil || valid("a", noon) || !valid("b", noon) {
		t.Errorf("signing out: %v", err)
	}
	if err := s.SetPasswordHash(ctx, "hash"); err != nil || valid("b", noon) {
		t.Errorf("a new password must end all sessions: %v", err)
	}
	if hash, err := s.PasswordHash(ctx); err != nil || hash != "hash" {
		t.Errorf("got %q, %v", hash, err)
	}
}

func TestDeletedDataMakesTheFileSmaller(t *testing.T) {
	s, path := newStore(t)
	ctx := t.Context()
	agent := newAgent(t, s, "one")
	const minutes = 1500
	for batch := range 4 {
		var metrics []domain.MetricSample
		for m := range minutes {
			for c := range 5 {
				metrics = append(metrics, domain.MetricSample{Time: noon.Add(time.Duration(m-minutes) * time.Minute),
					Name: domain.ContainerMemoryUsed, Label: fmt.Sprint(batch, "-", c), Value: 1})
			}
		}
		save(t, s, agent, "a", uint64(batch+1), rollup(requestsAt(noon.Add(-time.Duration(batch)*time.Hour), 1), metrics))
	}
	before, err := s.Shrink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldest, err := s.OldestBucket(ctx, domain.StepMinute)
	if err != nil || !oldest.Equal(noon.Add(-minutes*time.Minute)) {
		t.Fatalf("oldest: got %s, %v", oldest, err)
	}
	if err := s.DeleteBefore(ctx, domain.StepMinute, noon.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	size, err := s.Shrink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if size > before/2 || info.Size() != size {
		t.Errorf("%d bytes before, %d after, file has %d", before, size, info.Size())
	}
	if got := count(t, s, agent, domain.StepMinute); got != 1 {
		t.Errorf("%d requests left in minutes, want the 1 that is recent", got)
	}
	if got := count(t, s, agent, domain.StepHour); got != 4 {
		t.Errorf("%d requests left in hours, want all 4", got)
	}
}

func TestDeleteUnused(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	agent := newAgent(t, s, "one")
	save(t, s, agent, "a", 7, rollup(nil, []domain.MetricSample{{Time: noon, Name: domain.HostLoad1, Value: 1}}))
	rows := func(table string) (n int) {
		if err := s.read.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := s.DeleteUnused(ctx, noon, noon.Add(-time.Hour)); err != nil || rows("streams") != 1 || rows("series") != 1 {
		t.Fatalf("something in use was deleted: %v", err)
	}
	for _, step := range domain.Steps {
		if err := s.DeleteBefore(ctx, step, noon.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteUnused(ctx, noon, noon.Add(time.Hour)); err != nil || rows("streams") != 0 || rows("series") != 0 {
		t.Errorf("unused rows are left: %v", err)
	}
}

func TestReopeningKeepsDataAndRefusesAChangedMigration(t *testing.T) {
	s, path := newStore(t)
	newAgent(t, s, "one")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if agents, err := s.ListAgents(context.Background()); err != nil || len(agents) != 1 {
		t.Errorf("got %+v, %v", agents, err)
	}
	if _, err := s.write.Exec(`UPDATE schema_migrations SET checksum = 'other'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(t.Context(), path); err == nil {
		s.Close()
		t.Error("a changed migration was accepted")
	}
}
