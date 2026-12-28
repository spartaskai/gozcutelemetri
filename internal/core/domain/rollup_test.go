package domain

import (
	"testing"
	"time"
)

var noon = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func anyTime() Window {
	return Window{Oldest: noon.Add(-24 * time.Hour), Newest: noon.Add(24 * time.Hour)}
}

func duration(d time.Duration) *time.Duration { return &d }

func TestRequestsAreCountedInTheMinuteAndHourTheyHappened(t *testing.T) {
	b := &Batch{Requests: []HTTPRequest{
		{Time: noon.Add(59 * time.Second), Source: "web", Status: 200, Bytes: 10},
		{Time: noon.Add(60 * time.Second), Source: "web", Status: 204, Bytes: 5},
		{Time: noon.Add(61 * time.Second), Source: "web", Status: 503, Bytes: 1},
		{Time: noon.Add(-time.Second), Source: "web", Status: 200, Bytes: 7},
	}}
	r := BuildRollup(b, anyTime())
	for _, c := range []struct {
		step     time.Duration
		start    time.Time
		class    StatusClass
		requests int64
		bytes    int64
	}{
		{StepMinute, noon, 2, 1, 10},
		{StepMinute, noon.Add(time.Minute), 2, 1, 5},
		{StepMinute, noon.Add(time.Minute), ClassServerError, 1, 1},
		{StepMinute, noon.Add(-time.Minute), 2, 1, 7},
		{StepHour, noon, 2, 2, 15},
		{StepHour, noon, ClassServerError, 1, 1},
		{StepHour, noon.Add(-time.Hour), 2, 1, 7},
	} {
		got := r.HTTP[HTTPKey{Bucket{c.step, c.start}, "web", c.class}]
		if got.Requests != c.requests || got.Bytes != c.bytes {
			t.Errorf("%s from %s class %d: got %+v, want %d requests and %d bytes",
				c.step, c.start.Format(time.TimeOnly), c.class, got, c.requests, c.bytes)
		}
	}
	if len(r.HTTP) != 7 {
		t.Errorf("got %d totals, want 7", len(r.HTTP))
	}
}

func TestErrorsAreCountedByClientAndURL(t *testing.T) {
	origin := Origin{Client: "192.0.2.1", Method: "GET", Path: "/x"}
	b := &Batch{Requests: []HTTPRequest{
		{Time: noon.Add(9 * time.Minute), Source: "web", Status: 404, Origin: origin},
		{Time: noon, Source: "web", Status: 404, Origin: origin},
		{Time: noon, Source: "web", Status: 401, Origin: origin},
		{Time: noon, Source: "web", Status: 503},
		{Time: noon.Add(10 * time.Minute), Source: "web", Status: 404, Origin: origin},
		{Time: noon, Source: "web", Status: 200, Origin: origin},
		{Time: noon.AddDate(0, 0, -2), Source: "web", Status: 404, Origin: origin},
	}}
	got := BuildRollup(b, anyTime()).Errors
	want := ErrorTotals{Requests: 2, First: noon, Last: noon.Add(9 * time.Minute)}
	if totals := got[ErrorKey{noon, "web", 404, origin}]; totals != want {
		t.Errorf("got %+v, want %+v", totals, want)
	}
	if totals := got[ErrorKey{noon, "web", 503, Origin{}}]; totals.Requests != 1 {
		t.Errorf("an error of unknown origin: got %+v", totals)
	}
	if len(got) != 4 {
		t.Errorf("got %d totals, want 4: %+v", len(got), got)
	}
}

func TestAMissingDurationIsNotCountedAsFast(t *testing.T) {
	b := &Batch{Requests: []HTTPRequest{
		{Time: noon, Source: "web", Status: 200},
		{Time: noon, Source: "web", Status: 200, Duration: duration(0)},
		{Time: noon, Source: "web", Status: 200, Duration: duration(time.Millisecond)},
		{Time: noon, Source: "web", Status: 200, Duration: duration(time.Hour)},
	}}
	r := BuildRollup(b, anyTime())
	minute := Bucket{StepMinute, noon}
	if got := r.Latency[LatencyKey{minute, "web", 0}]; got != 2 {
		t.Errorf("fastest bucket has %d requests, want 2", got)
	}
	if got := r.Latency[LatencyKey{minute, "web", len(LatencyBounds)}]; got != 1 {
		t.Errorf("overflow bucket has %d requests, want 1", got)
	}
	if len(r.Latency) != 4 { // two buckets in two steps
		t.Errorf("got %d latency counts, want 4", len(r.Latency))
	}
}

func TestRecordsOutsideTheWindowAreCountedNotStored(t *testing.T) {
	w := Window{Oldest: noon.Add(-time.Hour), Newest: noon}
	b := &Batch{
		Requests: []HTTPRequest{
			{Time: w.Oldest, Source: "web", Status: 200},
			{Time: w.Oldest.Add(-1), Source: "web", Status: 200},
			{Time: w.Newest.Add(1), Source: "web", Status: 200},
		},
		Metrics: []MetricSample{{Time: noon.AddDate(1, 0, 0), Name: HostLoad1, Value: 1}},
	}
	r := BuildRollup(b, w)
	if r.OutOfRange != 3 {
		t.Errorf("out of range: got %d, want 3", r.OutOfRange)
	}
	if !r.NewestRecord.Equal(w.Oldest) {
		t.Errorf("newest record: got %s, want %s", r.NewestRecord, w.Oldest)
	}
	if len(r.Metrics) != 0 {
		t.Errorf("a metric from the future was accepted")
	}
}

func TestMetricTotalsKeepTheNewestValueWhateverTheOrder(t *testing.T) {
	b := &Batch{Metrics: []MetricSample{
		{Time: noon.Add(20 * time.Second), Name: HostLoad1, Value: 3},
		{Time: noon.Add(10 * time.Second), Name: HostLoad1, Value: 1},
	}}
	got := BuildRollup(b, anyTime()).Metrics[MetricKey{Bucket{StepMinute, noon}, HostLoad1, ""}]
	want := MetricTotals{Count: 2, Sum: 4, Last: 3, LastAt: noon.Add(20 * time.Second)}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestClassOf(t *testing.T) {
	for status, want := range map[int]StatusClass{0: 0, 99: 0, 101: 1, 200: 2, 304: 3, 499: 4, 599: 5, 600: 0, -200: 0} {
		if got := ClassOf(status); got != want {
			t.Errorf("status %d: got class %d, want %d", status, got, want)
		}
	}
}

func TestQuantile(t *testing.T) {
	counts := func(set map[int]int64) []int64 {
		c := make([]int64, len(LatencyBounds)+1)
		for i, n := range set {
			c[i] = n
		}
		return c
	}
	for _, c := range []struct {
		name   string
		counts []int64
		q      float64
		want   time.Duration
		ok     bool
	}{
		{"nothing counted", counts(nil), 0.95, 0, false},
		{"spread inside one bucket", counts(map[int]int64{6: 10}), 0.5, 75 * time.Millisecond, true},
		{"end of a bucket", counts(map[int]int64{0: 95, 8: 5}), 0.95, time.Millisecond, true},
		{"just past the end of a bucket", counts(map[int]int64{0: 90, 8: 10}), 0.95, 375 * time.Millisecond, true},
		{"slower than the last bound", counts(map[int]int64{13: 3}), 0.95, 10 * time.Second, true},
	} {
		got, ok := Quantile(c.counts, c.q)
		if ok != c.ok || (got-c.want).Abs() > time.Microsecond {
			t.Errorf("%s: got %s, %t; want %s, %t", c.name, got, ok, c.want, c.ok)
		}
	}
}
