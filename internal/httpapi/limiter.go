package httpapi

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxFailures   = 10
	failureWindow = 5 * time.Minute
	// maxClients bounds the memory. When it is reached, new clients have to wait.
	maxClients = 10_000
)

// limiter slows down guessing of the panel password, per client address.
type limiter struct {
	mu       sync.Mutex
	failures map[string]*failures
	now      func() time.Time
}

type failures struct {
	count int
	since time.Time
}

func newLimiter() *limiter { return &limiter{failures: map[string]*failures{}, now: time.Now} }

func (l *limiter) allow(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[client]
	if ok && l.now().Sub(f.since) >= failureWindow {
		delete(l.failures, client)
		ok = false
	}
	if ok {
		return f.count < maxFailures
	}
	if len(l.failures) >= maxClients {
		l.forgetOld()
	}
	return len(l.failures) < maxClients
}

func (l *limiter) forgetOld() {
	for client, f := range l.failures {
		if l.now().Sub(f.since) >= failureWindow {
			delete(l.failures, client)
		}
	}
}

func (l *limiter) failed(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f, ok := l.failures[client]; ok {
		f.count++
		return
	}
	l.failures[client] = &failures{count: 1, since: l.now()}
}

func clientAddress(r *http.Request, behindProxy bool) string {
	if behindProxy {
		entries := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if last := strings.TrimSpace(entries[len(entries)-1]); last != "" {
			return last
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
