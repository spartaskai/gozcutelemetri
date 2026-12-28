package ports

import (
	"context"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// Agent is a monitored server as the store knows it.
type Agent struct {
	ID   int64
	Name string
	// The fields below are empty until the first batch arrives.
	LastSeenAt     time.Time
	NewestRecordAt time.Time
	// ClockOffset is the agent's clock minus the server's clock at the last contact.
	ClockOffset time.Duration
	Report      domain.AgentReport
	// OutOfRange counts records refused because of their time, SeriesRefused samples refused because
	// the agent has too many different metrics.
	OutOfRange    int64
	SeriesRefused int64
}

// AgentKey is what is stored of an agent's key: the public part and a hash of the secret.
type AgentKey struct {
	ID   string
	Hash []byte
}

// Contact is what one delivery says about the agent.
type Contact struct {
	At          time.Time
	ClockOffset time.Duration
	Report      domain.AgentReport
}

// AgentStore keeps the monitored servers and their keys.
type AgentStore interface {
	// CreateAgent returns domain.ErrConflict when the name is taken.
	CreateAgent(ctx context.Context, name string, key AgentKey, at time.Time) error
	// ReplaceAgentKey returns domain.ErrNotFound for an unknown name.
	ReplaceAgentKey(ctx context.Context, name string, key AgentKey) error
	// AgentByKey returns the agent and the stored hash, or domain.ErrNotFound.
	AgentByKey(ctx context.Context, keyID string) (agentID int64, hash []byte, err error)
	ListAgents(ctx context.Context) ([]Agent, error)
}

// BatchStore adds batches to the totals.
type BatchStore interface {
	// SaveBatch stores the rollup and marks (agent, stream, seq) as done in one transaction. A batch
	// that is already done changes only the contact; stored is false then.
	SaveBatch(ctx context.Context, agentID int64, stream string, seq uint64, r domain.Rollup, c Contact) (stored bool, err error)
}

// Span selects stored buckets of width Step and adds them up to points of width Point.
type Span struct {
	From, To time.Time
	Step     time.Duration
	Point    time.Duration
}

type HTTPPoint struct {
	At       time.Time
	Class    domain.StatusClass
	Requests int64
}

type LatencyPoint struct {
	At       time.Time
	Bound    int
	Requests int64
}

type MetricPoint struct {
	At    time.Time
	Name  domain.MetricName
	Label string
	Value float64
}

// URL is what a request asked for.
type URL struct {
	Method string
	Host   string
	Path   string
}

// ErrorFilter selects failed requests. An empty field selects everything.
type ErrorFilter struct {
	Since  time.Time
	Source string
	Class  domain.StatusClass
	Client string
	URL    URL // selected as a whole, by its path
	Limit  int // items in the answer
}

// ErrorCount says how often and when requests failed.
type ErrorCount struct {
	Requests    int64
	Statuses    []StatusCount // the most frequent one first
	First, Last time.Time
}

type StatusCount struct {
	Status   int
	Requests int64
}

// ErrorClient is one client that got errors. Its address is empty when the log does not contain it, and
// for Others: the clients that came when there was no room for more.
type ErrorClient struct {
	ErrorCount
	Address string
	Others  bool
	// URLs is the number of different known URLs; there are more of them when MoreURLs is set.
	URLs     int64
	MoreURLs bool
}

// ErrorClients holds the clients with the most errors. Total counts those beyond the limit too.
type ErrorClients struct {
	Items []ErrorClient
	Total int64
}

// ErrorURL is one URL that failed. It is empty when the log does not contain it, and for Others: the
// URLs that were asked for when there was no room for more.
type ErrorURL struct {
	ErrorCount
	URL
	Others bool
	// Clients is the number of different known clients; there are more of them when MoreClients is set.
	Clients     int64
	MoreClients bool
}

// ErrorURLs holds the URLs with the most errors. Total counts those beyond the limit too.
type ErrorURLs struct {
	Items []ErrorURL
	Total int64
}

// ReportStore answers the questions of the panel. An empty source means all sources.
type ReportStore interface {
	HTTPPoints(ctx context.Context, agentID int64, source string, s Span) ([]HTTPPoint, error)
	LatencyPoints(ctx context.Context, agentID int64, source string, s Span) ([]LatencyPoint, error)
	// MetricPoints returns averages per point.
	MetricPoints(ctx context.Context, agentID int64, s Span) ([]MetricPoint, error)
	// LatestMetrics returns the newest sample of each metric measured since the given time.
	LatestMetrics(ctx context.Context, agentID int64, since time.Time) ([]MetricPoint, error)
	ErrorClients(ctx context.Context, agentID int64, f ErrorFilter) (ErrorClients, error)
	ErrorURLs(ctx context.Context, agentID int64, f ErrorFilter) (ErrorURLs, error)
	RefusedAlerts(ctx context.Context) (RefusedAlerts, error)
}

// RefusedAlerts are the waiting alerts that the receiver did not take at least once.
type RefusedAlerts struct {
	Count int64
	// Oldest is the zero time when there are none.
	Oldest time.Time
}

// AccessStore keeps the panel password and its sessions.
type AccessStore interface {
	// PasswordHash returns domain.ErrNotFound when no password was set.
	PasswordHash(ctx context.Context) (string, error)
	// SetPasswordHash also ends every session.
	SetPasswordHash(ctx context.Context, hash string) error
	CreateSession(ctx context.Context, tokenHash []byte, expiresAt time.Time) error
	SessionValid(ctx context.Context, tokenHash []byte, now time.Time) (bool, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
}

// RetentionStore removes old data and gives the space back.
type RetentionStore interface {
	// DeleteBefore removes buckets of width step that start before the given time.
	DeleteBefore(ctx context.Context, step time.Duration, before time.Time) error
	// DeleteUnused removes sessions and streams that ended, and metrics without any data.
	DeleteUnused(ctx context.Context, now, streamsBefore time.Time) error
	// OldestBucket returns the zero time when there is none.
	OldestBucket(ctx context.Context, step time.Duration) (time.Time, error)
	// DeleteErrorsBefore and OldestError do the same for the errors by client and URL.
	DeleteErrorsBefore(ctx context.Context, before time.Time) error
	OldestError(ctx context.Context) (time.Time, error)
	// Shrink returns free pages to the file system and reports the size that is left.
	Shrink(ctx context.Context) (bytes int64, err error)
}
