// Package transport sends batches from the agent to the server.
package transport

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

const (
	// IngestPath is where the server takes batches.
	IngestPath = "/api/v1/batches"
	// FingerprintPrefix starts the fingerprint of a pinned certificate.
	FingerprintPrefix = "sha256:"

	requestTimeout = 30 * time.Second
	maxAnswer      = 4 << 10
)

// ErrRejected means the server will never accept this batch, so sending it again is pointless.
var ErrRejected = errors.New("batch rejected")

// BusyError asks the agent to wait before it sends again.
type BusyError struct{ After time.Duration }

func (e *BusyError) Error() string { return fmt.Sprintf("server is busy, retry after %s", e.After) }

// Client delivers batches over one kept-open connection.
type Client struct {
	endpoint string
	key      string
	http     *http.Client
}

// NewClient checks the settings. With a fingerprint only the certificate with that SHA-256 is
// accepted; without one the certificate must be trusted by the system.
func NewClient(serverURL, key, fingerprint string) (*Client, error) {
	base, err := url.Parse(serverURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, fmt.Errorf("server url %q must be an https address", serverURL)
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13}
	if fingerprint != "" {
		pinned, err := ParseFingerprint(fingerprint)
		if err != nil {
			return nil, err
		}
		pin(config, pinned)
	}
	return &Client{
		endpoint: base.JoinPath(IngestPath).String(),
		key:      key,
		http: &http.Client{
			Timeout:   requestTimeout,
			Transport: &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: true, Proxy: http.ProxyFromEnvironment},
			// A redirect would send the key to another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// ParseFingerprint reads "sha256:<64 hex digits>".
func ParseFingerprint(s string) ([]byte, error) {
	digits, ok := strings.CutPrefix(s, FingerprintPrefix)
	sum, err := hex.DecodeString(digits)
	if !ok || err != nil || len(sum) != sha256.Size {
		return nil, fmt.Errorf("certificate fingerprint must be %q and 64 hex digits", FingerprintPrefix)
	}
	return sum, nil
}

// Fingerprint returns the fingerprint of a certificate in DER form.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return FingerprintPrefix + hex.EncodeToString(sum[:])
}

// pin replaces the usual chain check by an exact comparison with one known certificate. The
// connection is refused in VerifyConnection, which runs on every handshake, resumed ones included.
func pin(config *tls.Config, want []byte) {
	config.InsecureSkipVerify = true
	config.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return errors.New("server sent no certificate")
		}
		got := sha256.Sum256(state.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(got[:], want) != 1 {
			return errors.New("server certificate does not match the configured fingerprint")
		}
		return nil
	}
}

// Send delivers one batch. It returns nil once the server has stored it, now or earlier.
func (c *Client) Send(ctx context.Context, b *domain.Batch) error {
	var body bytes.Buffer
	zipped := gzip.NewWriter(&body)
	if err := json.NewEncoder(zipped).Encode(b); err != nil {
		return fmt.Errorf("encode batch: %w", err)
	}
	if err := zipped.Close(); err != nil {
		return fmt.Errorf("compress batch: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, &body)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Encoding", "gzip")

	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("send batch: %w", err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("read answer: %w", err)
	}
	return result(response, strings.TrimSpace(string(answer)))
}

func result(response *http.Response, answer string) error {
	switch response.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return fmt.Errorf("%w: %s", ErrRejected, answer)
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds >= 0 {
			return &BusyError{After: time.Duration(seconds) * time.Second}
		}
	}
	return fmt.Errorf("server answered %s: %s", response.Status, answer)
}
