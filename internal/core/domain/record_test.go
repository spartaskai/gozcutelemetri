package domain

import (
	"errors"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidateRefusesWhatTheAgentNeverSends(t *testing.T) {
	valid := func() *Batch {
		return &Batch{Protocol: ProtocolVersion, Stream: "s", Seq: 1,
			Report:   AgentReport{Sources: []SourceStatus{{Name: "web", Kind: "caddy", State: SourceOK}}},
			Requests: []HTTPRequest{{Time: noon, Source: "web", Status: 200}},
			Metrics:  []MetricSample{{Time: noon, Name: HostLoad1, Value: 1}}}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("a valid batch was refused: %v", err)
	}
	for name, spoil := range map[string]func(*Batch){
		"other protocol":         func(b *Batch) { b.Protocol++ },
		"no stream":              func(b *Batch) { b.Stream = "" },
		"no sequence number":     func(b *Batch) { b.Seq = 0 },
		"sequence too large":     func(b *Batch) { b.Seq = math.MaxUint64 },
		"too many requests":      func(b *Batch) { b.Requests = make([]HTTPRequest, MaxRequestsPerBatch+1) },
		"too many metrics":       func(b *Batch) { b.Metrics = make([]MetricSample, MaxMetricsPerBatch+1) },
		"unknown state":          func(b *Batch) { b.Report.Sources[0].State = "fine" },
		"long error":             func(b *Batch) { b.Report.Sources[0].Error = strings.Repeat("x", MaxErrorLength+1) },
		"request without source": func(b *Batch) { b.Requests[0].Source = "" },
		"negative size":          func(b *Batch) { b.Requests[0].Bytes = -1 },
		"negative duration":      func(b *Batch) { b.Requests[0].Duration = duration(-1) },
		"long client":            func(b *Batch) { b.Requests[0].Origin.Client = strings.Repeat("1", MaxClientLength+1) },
		"long path":              func(b *Batch) { b.Requests[0].Origin.Path = strings.Repeat("x", MaxPathLength+1) },
		"infinite value":         func(b *Batch) { b.Metrics[0].Value = math.Inf(1) },
		"long label":             func(b *Batch) { b.Metrics[0].Label = strings.Repeat("x", MaxLabelLength+1) },
	} {
		b := valid()
		spoil(b)
		if err := b.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

func TestTruncateKeepsCharactersWhole(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 100} {
		got := Truncate("a€b€", n)
		if len(got) > n || !utf8.ValidString(got) {
			t.Errorf("limit %d: got %q", n, got)
		}
	}
}
