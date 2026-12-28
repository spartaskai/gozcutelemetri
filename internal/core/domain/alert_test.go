package domain

import (
	"strings"
	"testing"
	"time"
)

func TestSumFailuresCountsARequestOnce(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	login := func(log string, status int, n int64, first time.Duration) Failure {
		return Failure{Log: log, Status: status, Method: "POST", Host: "www.example.com", Path: "/login", Requests: n,
			First: at.Add(first), Last: at.Add(first + time.Minute)}
	}
	sum := SumFailures([]Failure{
		login("proxy", 401, 10, 0), login("api", 401, 10, 0),
		login("api", 429, 24, 2*time.Minute), {Log: "api", Status: 401, Requests: 3, First: at.Add(-time.Minute), Last: at},
	})
	if sum.Log != "api" || sum.Requests != 37 || !sum.First.Equal(at.Add(-time.Minute)) || !sum.Last.Equal(at.Add(3*time.Minute)) {
		t.Errorf("got %+v", sum)
	}
	if len(sum.Statuses) != 2 || sum.Statuses[0] != (FailureStatus{429, 24}) || sum.Statuses[1] != (FailureStatus{401, 13}) {
		t.Errorf("statuses: got %+v", sum.Statuses)
	}
	if len(sum.URLs) != 1 || sum.URLs[0].Requests != 34 {
		t.Errorf("URLs: got %+v", sum.URLs)
	}

	a := ClientErrorsAlert("web-1", []AlertClient{{Address: "192.0.2.1", Failures: sum}}, 1)
	if a.Summary != "192.0.2.1 got 37 errors (401, 429) on web-1" {
		t.Errorf("summary: %s", a.Summary)
	}
	if want := "192.0.2.1: 37 errors from 2026-03-01 11:59 UTC to 2026-03-01 12:03 UTC\n  429: 24\n  401: 13\n" +
		"  POST www.example.com/login: 34"; a.Details != want {
		t.Errorf("details: %s", a.Details)
	}
	a = ClientErrorsAlert("web-1", []AlertClient{{Address: "192.0.2.1", Failures: sum}, {Address: "192.0.2.2", Failures: sum}}, 3)
	if a.Summary != "3 clients got many errors (401, 429) on web-1" || !strings.HasSuffix(a.Details, "\n1 more client") {
		t.Errorf("several clients: %s\n%s", a.Summary, a.Details)
	}
}

func TestDiskAlert(t *testing.T) {
	if a := DiskAlert("web-1", "/data", 91.2499); a.UsedPercent != 91.2 || a.Summary != "Disk /data is 91% full on web-1" {
		t.Errorf("got %+v", a)
	}
}

func TestSumFailuresLimitsTheURLs(t *testing.T) {
	var list []Failure
	for i := range MaxAlertURLs + 3 {
		list = append(list, Failure{Log: "web", Status: 500, Path: "/" + strings.Repeat("x", i), Requests: int64(i + 1)})
	}
	sum := SumFailures(list)
	if len(sum.URLs) != MaxAlertURLs || sum.URLs[0].Requests != MaxAlertURLs+3 {
		t.Errorf("got %+v", sum.URLs)
	}
	if empty := SumFailures(nil); empty.URLs == nil || empty.Statuses == nil || empty.Requests != 0 {
		t.Errorf("nothing: got %+v", empty)
	}
}
