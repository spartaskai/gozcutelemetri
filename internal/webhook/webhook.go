// Package webhook delivers alerts to an address of the operator.
package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	requestTimeout = 10 * time.Second
	maxAnswer      = 300
	// idHeader lets the receiver recognize an alert that is sent again.
	idHeader = "Idempotency-Key"
)

// Sender posts alerts as JSON. The address of a webhook can be a secret, so no error contains it.
type Sender struct {
	url, header, token string
	http               *http.Client
}

// New returns a sender for an address that config has checked. An empty header sends no token.
func New(url, header, token string) *Sender {
	return &Sender{url: url, header: header, token: token, http: &http.Client{
		Timeout: requestTimeout,
		// A redirect would hand the token and the alert to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Send returns nil when the receiver answered with 2xx. The answer is the beginning of its text.
func (s *Sender) Send(ctx context.Context, id string, body []byte) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", withoutURL(err))
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "gozcutelemetri")
	request.Header.Set(idHeader, id)
	if s.header != "" {
		request.Header.Set(s.header, s.token)
	}
	response, err := s.http.Do(request)
	if err != nil {
		return "", fmt.Errorf("send: %w", withoutURL(err))
	}
	defer response.Body.Close()
	text, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return "", fmt.Errorf("read answer: %w", err)
	}
	answer := strings.TrimSpace(response.Status + " " + strings.TrimSpace(string(text)))
	switch response.StatusCode / 100 {
	case 2:
		return answer, nil
	case 3:
		return "", fmt.Errorf("the receiver answered %s; redirects are not followed", response.Status)
	default:
		return "", fmt.Errorf("the receiver answered %s", answer)
	}
}

func withoutURL(err error) error {
	if failure, ok := errors.AsType[*url.Error](err); ok {
		return failure.Err
	}
	return err
}
