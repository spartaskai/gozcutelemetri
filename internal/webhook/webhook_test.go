package webhook

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSend(t *testing.T) {
	var got *http.Request
	var body string
	status, answer := http.StatusOK, `{"instances":["1"]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		got, body = r, string(content)
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	defer server.Close()
	s := New(server.URL+"/hooks/secret-path", "X-Webhook-Token", "secret-token")

	text, err := s.Send(t.Context(), "id-1", []byte(`{"id":"id-1"}`))
	if err != nil || text != `200 OK {"instances":["1"]}` {
		t.Errorf("got %q, %v", text, err)
	}
	if got.Method != http.MethodPost || got.URL.Path != "/hooks/secret-path" || body != `{"id":"id-1"}` ||
		got.Header.Get("X-Webhook-Token") != "secret-token" || got.Header.Get("Idempotency-Key") != "id-1" || got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("got %s %s %q %v", got.Method, got.URL, body, got.Header)
	}

	answer = strings.Repeat("x", 10*maxAnswer)
	for _, status = range []int{301, 302, 307, 308, 400, 401, 404, 409, 429, 500, 503} {
		_, err := s.Send(t.Context(), "id-1", nil)
		if err == nil || len(err.Error()) > 2*maxAnswer || strings.Contains(err.Error(), "secret") {
			t.Errorf("status %d: %v", status, err)
		}
		if got.URL.Path != "/hooks/secret-path" {
			t.Errorf("status %d: the redirect was followed", status)
		}
	}

	if _, err := New(server.URL, "", "").Send(t.Context(), "id-1", nil); err == nil || got.Header.Get("X-Webhook-Token") != "" {
		t.Errorf("without a token: %v, %v", got.Header, err)
	}
	server.Close()
	if _, err := s.Send(t.Context(), "id-1", nil); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("nobody listens: %v", err)
	}
}
