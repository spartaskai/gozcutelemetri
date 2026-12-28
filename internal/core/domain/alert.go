package domain

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// AlertRule names what an alert is about. Receivers decide by it, so a name never changes. Except for
// RuleTest they are the names in the settings.
type AlertRule string

const (
	RuleClientErrors AlertRule = "client_errors"
	RuleServerErrors AlertRule = "server_errors"
	RuleDiskPercent  AlertRule = "disk_percent"
	RuleNoData       AlertRule = "no_data"
	RuleTest         AlertRule = "test"
)

// Limits of the lists in one alert. The clients of the monitored servers write most of the texts.
const (
	MaxAlertClients = 10
	MaxAlertURLs    = 5 // per client, or of the server
)

// Alert is what a receiver gets. ID to Details are always filled in, the others only for their rule.
type Alert struct {
	// ID is the same when an alert is sent again.
	ID     string    `json:"id"`
	Rule   AlertRule `json:"rule"`
	Server string    `json:"server"`
	At     time.Time `json:"at"`
	// Summary is one line and Details several, for receivers that only show texts.
	Summary string `json:"summary"`
	Details string `json:"details"`

	// Clients holds the first ones of ClientsTotal.
	Clients      []AlertClient `json:"clients,omitempty"`
	ClientsTotal int           `json:"clients_total,omitempty"`
	Failures     *Failures     `json:"failures,omitempty"`
	Disk         string        `json:"disk,omitempty"`
	UsedPercent  float64       `json:"used_percent,omitempty"`
	LastSeen     *time.Time    `json:"last_seen,omitempty"`
}

// AlertClient is a client that got too many errors.
type AlertClient struct {
	Address string `json:"address"`
	Failures
}

// Failures adds up failed requests of one log.
type Failures struct {
	Log      string          `json:"log"`
	Requests int64           `json:"requests"`
	First    time.Time       `json:"first"`
	Last     time.Time       `json:"last"`
	Statuses []FailureStatus `json:"statuses"` // the most frequent one first
	URLs     []FailureURL    `json:"urls"`     // the most frequent ones; not every request has a known URL
}

type FailureStatus struct {
	Status   int   `json:"status"`
	Requests int64 `json:"requests"`
}

type FailureURL struct {
	Method   string `json:"method"`
	Host     string `json:"host"`
	Path     string `json:"path"`
	Requests int64  `json:"requests"`
}

// Failure is a number of equal failed requests. Method, Host and Path are empty when they are not known.
type Failure struct {
	Log                string
	Status             int
	Method, Host, Path string
	Requests           int64
	First, Last        time.Time
}

// SumFailures adds up the log with the most failures. A proxy and the program behind it both log a
// request, so the sum of all logs would count it twice.
func SumFailures(list []Failure) Failures {
	type url struct{ method, host, path string }
	logs := map[string]*Failures{}
	statuses, urls := map[string]map[int]int64{}, map[string]map[url]int64{}
	for _, f := range list {
		sum := logs[f.Log]
		if sum == nil {
			sum = &Failures{Log: f.Log, First: f.First, Last: f.Last}
			logs[f.Log], statuses[f.Log], urls[f.Log] = sum, map[int]int64{}, map[url]int64{}
		}
		sum.Requests += f.Requests
		if f.First.Before(sum.First) {
			sum.First = f.First
		}
		if f.Last.After(sum.Last) {
			sum.Last = f.Last
		}
		statuses[f.Log][f.Status] += f.Requests
		if f.Path != "" {
			urls[f.Log][url{f.Method, f.Host, f.Path}] += f.Requests
		}
	}
	var most Failures
	for _, sum := range logs {
		if sum.Requests > most.Requests || (sum.Requests == most.Requests && sum.Log < most.Log) {
			most = *sum
		}
	}
	most.Statuses, most.URLs = []FailureStatus{}, []FailureURL{}
	for status, n := range statuses[most.Log] {
		most.Statuses = append(most.Statuses, FailureStatus{Status: status, Requests: n})
	}
	slices.SortFunc(most.Statuses, func(a, b FailureStatus) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Status, b.Status))
	})
	for u, n := range urls[most.Log] {
		most.URLs = append(most.URLs, FailureURL{Method: u.method, Host: u.host, Path: u.path, Requests: n})
	}
	slices.SortFunc(most.URLs, func(a, b FailureURL) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Method, b.Method))
	})
	most.URLs = most.URLs[:min(len(most.URLs), MaxAlertURLs)]
	return most
}

// ClientErrorsAlert reports clients that got too many errors. Total counts those that are not in the list.
func ClientErrorsAlert(server string, clients []AlertClient, total int) Alert {
	a := Alert{Rule: RuleClientErrors, Server: server, Clients: clients, ClientsTotal: total}
	var lines []string
	statuses := []FailureStatus{}
	for _, c := range clients {
		lines = append(lines, c.Address+": "+c.period())
		lines = append(lines, c.lines()...)
		statuses = append(statuses, c.Statuses...)
	}
	if more := total - len(clients); more > 0 {
		lines = append(lines, count(int64(more), "more client"))
	}
	if total == 1 {
		a.Summary = fmt.Sprintf("%s got %s (%s) on %s", clients[0].Address, count(clients[0].Requests, "error"), codes(statuses), server)
	} else {
		a.Summary = fmt.Sprintf("%d clients got many errors (%s) on %s", total, codes(statuses), server)
	}
	a.Details = strings.Join(lines, "\n")
	return a
}

// ServerErrorsAlert reports that requests fail because of the server.
func ServerErrorsAlert(server string, f Failures) Alert {
	return Alert{Rule: RuleServerErrors, Server: server, Failures: &f,
		Summary: fmt.Sprintf("%s failed (%s) on %s", count(f.Requests, "request"), codes(f.Statuses), server),
		Details: strings.Join(append([]string{f.period()}, f.lines()...), "\n")}
}

func DiskAlert(server, disk string, usedPercent float64) Alert {
	summary := fmt.Sprintf("Disk %s is %.0f%% full on %s", disk, usedPercent, server)
	return Alert{Rule: RuleDiskPercent, Server: server, Disk: disk, UsedPercent: math.Round(10*usedPercent) / 10,
		Summary: summary, Details: summary}
}

func NoDataAlert(server string, lastSeen time.Time) Alert {
	summary := fmt.Sprintf("No data from %s since %s", server, clock(lastSeen))
	return Alert{Rule: RuleNoData, Server: server, LastSeen: &lastSeen, Summary: summary, Details: summary}
}

// SampleAlert shows an operator that alerts arrive.
func SampleAlert() Alert {
	const summary = "Test alert: the webhook works"
	return Alert{Rule: RuleTest, Server: "test", Summary: summary, Details: summary}
}

func clock(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

func count(n int64, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (f *Failures) period() string {
	return fmt.Sprintf("%s from %s to %s", count(f.Requests, "error"), clock(f.First), clock(f.Last))
}

func (f *Failures) lines() []string {
	var lines []string
	for _, s := range f.Statuses {
		lines = append(lines, fmt.Sprintf("  %d: %d", s.Status, s.Requests))
	}
	for _, u := range f.URLs {
		lines = append(lines, fmt.Sprintf("  %s: %d", strings.TrimSpace(u.Method+" "+u.Host+u.Path), u.Requests))
	}
	return lines
}

// codes lists the different statuses in ascending order.
func codes(statuses []FailureStatus) string {
	var list []int
	for _, s := range statuses {
		list = append(list, s.Status)
	}
	slices.Sort(list)
	var texts []string
	for _, status := range slices.Compact(list) {
		texts = append(texts, strconv.Itoa(status))
	}
	return strings.Join(texts, ", ")
}
