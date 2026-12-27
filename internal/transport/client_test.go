package transport

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

func TestOnlyThePinnedCertificateIsAccepted(t *testing.T) {
	var calls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/base"+IngestPath || r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("got %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	server.Config.ErrorLog = nil
	right := Fingerprint(server.Certificate().Raw)
	wrong := FingerprintPrefix + strings.Repeat("ab", 32)
	for name, c := range map[string]struct {
		fingerprint string
		ok          bool
	}{"right": {right, true}, "wrong": {wrong, false}, "none, unknown issuer": {"", false}} {
		calls = 0
		client, err := NewClient(server.URL+"/base", "key", c.fingerprint)
		if err != nil {
			t.Fatal(err)
		}
		err = client.Send(t.Context(), &domain.Batch{})
		if (err == nil) != c.ok || (calls == 1) != c.ok {
			t.Errorf("%s: %d requests, %v", name, calls, err)
		}
	}
}

func TestAnswers(t *testing.T) {
	status, retry := 0, ""
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			t.Error("the client followed a redirect with its key")
		}
		w.Header().Set("Location", "/elsewhere")
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "key", Fingerprint(server.Certificate().Raw))
	if err != nil {
		t.Fatal(err)
	}
	send := func(s int, r string) error {
		status, retry = s, r
		return client.Send(t.Context(), &domain.Batch{})
	}
	if err := send(204, ""); err != nil {
		t.Errorf("204: %v", err)
	}
	for _, s := range []int{400, 413, 422} {
		if err := send(s, ""); !errors.Is(err, ErrRejected) {
			t.Errorf("%d: %v", s, err)
		}
	}
	for _, s := range []int{200, 307, 401, 404, 408, 500, 502, 503} {
		_, busy := errors.AsType[*BusyError](send(s, ""))
		if err := send(s, ""); err == nil || errors.Is(err, ErrRejected) || busy {
			t.Errorf("%d must be tried again: %v", s, err)
		}
	}
	for _, s := range []int{429, 503} {
		if busy, ok := errors.AsType[*BusyError](send(s, "7")); !ok || busy.After != 7*time.Second {
			t.Errorf("%d with Retry-After: %v", s, busy)
		}
	}
}

func TestSettingsAreChecked(t *testing.T) {
	for _, c := range [][2]string{{"http://host", ""}, {"host:8471", ""}, {"", ""}, {"https://", ""}, {"https://host", "abc"}, {"https://host", "sha256:12"}} {
		if _, err := NewClient(c[0], "key", c[1]); err == nil {
			t.Errorf("%q with fingerprint %q was accepted", c[0], c[1])
		}
	}
}
