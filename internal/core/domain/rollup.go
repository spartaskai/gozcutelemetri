package domain

import "time"

// Steps are the bucket widths kept by the store. Every record is added to all of them at once, so a
// batch that arrives late still lands in the right minute and the right hour.
const (
	StepMinute = 60 * time.Second
	StepHour   = 3600 * time.Second
)

var Steps = []time.Duration{StepMinute, StepHour}

// StepErrors is the bucket width of the errors by client and URL.
const StepErrors = 10 * time.Minute

// StatusClass groups HTTP statuses: 1 to 5 for 1xx to 5xx, 0 for anything else.
type StatusClass int

const (
	ClassOther       StatusClass = 0
	ClassClientError StatusClass = 4
	ClassServerError StatusClass = 5
)

// ClassOf returns the class of an HTTP status code.
func ClassOf(status int) StatusClass {
	if status < 100 || status > 599 {
		return ClassOther
	}
	return StatusClass(status / 100)
}

// LatencyBounds are the upper bounds of the latency histogram. One more bucket holds everything
// slower than the last bound. Changing them would mix old and new counts, so they are fixed.
var LatencyBounds = []time.Duration{
	time.Millisecond, 2500 * time.Microsecond, 5 * time.Millisecond, 10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond,
	100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second,
	2500 * time.Millisecond, 5 * time.Second, 10 * time.Second,
}

func latencyBucket(d time.Duration) int {
	for i, bound := range LatencyBounds {
		if d <= bound {
			return i
		}
	}
	return len(LatencyBounds)
}

// Bucket is one time slot: its width and its start.
type Bucket struct {
	Step  time.Duration
	Start time.Time
}

type HTTPKey struct {
	Bucket
	Source string
	Class  StatusClass
}

type HTTPTotals struct {
	Requests int64
	Bytes    int64
}

type LatencyKey struct {
	Bucket
	Source string
	Bound  int // index into LatencyBounds, or len(LatencyBounds) for slower requests
}

type MetricKey struct {
	Bucket
	Name  MetricName
	Label string
}

type MetricTotals struct {
	Count  int64
	Sum    float64
	Last   float64
	LastAt time.Time
}

// ErrorKey is one kind of failed request within a bucket of width StepErrors.
type ErrorKey struct {
	Start  time.Time
	Source string
	Status int
	Origin
}

type ErrorTotals struct {
	Requests    int64
	First, Last time.Time
}

// Rollup is a batch reduced to what is stored: totals to add to each time bucket.
type Rollup struct {
	HTTP    map[HTTPKey]HTTPTotals
	Latency map[LatencyKey]int64
	Errors  map[ErrorKey]ErrorTotals
	Metrics map[MetricKey]MetricTotals
	// OutOfRange counts records whose own time is outside the accepted window.
	OutOfRange int64
	// NewestRecord is the latest accepted record time, zero when there is none.
	NewestRecord time.Time
}

// Window is the range of record times a server accepts.
type Window struct {
	Oldest time.Time
	Newest time.Time
}

func (w Window) contains(t time.Time) bool {
	return !t.Before(w.Oldest) && !t.After(w.Newest)
}

// BuildRollup adds up a batch. Records are placed by their own time, never by arrival.
func BuildRollup(b *Batch, w Window) Rollup {
	r := Rollup{
		HTTP:    map[HTTPKey]HTTPTotals{},
		Latency: map[LatencyKey]int64{},
		Errors:  map[ErrorKey]ErrorTotals{},
		Metrics: map[MetricKey]MetricTotals{},
	}
	for i := range b.Requests {
		if r.accept(b.Requests[i].Time, w) {
			r.addRequest(&b.Requests[i])
		}
	}
	for i := range b.Metrics {
		if r.accept(b.Metrics[i].Time, w) {
			r.addMetric(&b.Metrics[i])
		}
	}
	return r
}

func (r *Rollup) accept(t time.Time, w Window) bool {
	if !w.contains(t) {
		r.OutOfRange++
		return false
	}
	if t.After(r.NewestRecord) {
		r.NewestRecord = t
	}
	return true
}

func (r *Rollup) addRequest(q *HTTPRequest) {
	for _, step := range Steps {
		bucket := BucketAt(q.Time, step)
		key := HTTPKey{Bucket: bucket, Source: q.Source, Class: ClassOf(q.Status)}
		totals := r.HTTP[key]
		totals.Requests++
		totals.Bytes += q.Bytes
		r.HTTP[key] = totals
		if q.Duration != nil {
			r.Latency[LatencyKey{Bucket: bucket, Source: q.Source, Bound: latencyBucket(*q.Duration)}]++
		}
	}
	if IsError(q.Status) {
		r.addError(q)
	}
}

func (r *Rollup) addError(q *HTTPRequest) {
	key := ErrorKey{Start: BucketAt(q.Time, StepErrors).Start, Source: q.Source, Status: q.Status, Origin: q.Origin}
	totals := r.Errors[key]
	if totals.Requests == 0 || q.Time.Before(totals.First) {
		totals.First = q.Time
	}
	if q.Time.After(totals.Last) {
		totals.Last = q.Time
	}
	totals.Requests++
	r.Errors[key] = totals
}

func (r *Rollup) addMetric(m *MetricSample) {
	for _, step := range Steps {
		key := MetricKey{Bucket: BucketAt(m.Time, step), Name: m.Name, Label: m.Label}
		totals := r.Metrics[key]
		totals.Count++
		totals.Sum += m.Value
		if !m.Time.Before(totals.LastAt) {
			totals.Last, totals.LastAt = m.Value, m.Time
		}
		r.Metrics[key] = totals
	}
}

// BucketAt returns the bucket of the given width that contains t.
func BucketAt(t time.Time, step time.Duration) Bucket {
	seconds := int64(step / time.Second)
	unix := t.Unix()
	return Bucket{Step: step, Start: time.Unix(unix-unix%seconds, 0).UTC()}
}

// Quantile estimates the q-quantile (0 to 1) from histogram counts, one per latency bucket. It
// returns false when nothing was counted. Within a bucket the values are assumed to be spread
// evenly; the bucket above the last bound reports that bound, which is then a lower limit.
func Quantile(counts []int64, q float64) (time.Duration, bool) {
	var total int64
	for _, c := range counts {
		total += c
	}
	if total == 0 {
		return 0, false
	}
	rank := q * float64(total)
	var seen int64
	for i, c := range counts {
		if c == 0 || float64(seen+c) < rank {
			seen += c
			continue
		}
		if i >= len(LatencyBounds) {
			break
		}
		lower := time.Duration(0)
		if i > 0 {
			lower = LatencyBounds[i-1]
		}
		share := (rank - float64(seen)) / float64(c)
		return lower + time.Duration(share*float64(LatencyBounds[i]-lower)), true
	}
	return LatencyBounds[len(LatencyBounds)-1], true
}
