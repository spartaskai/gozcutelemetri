package ports

import (
	"context"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// Event is something that an alert rule found and that is not over yet.
type Event struct {
	Rule domain.AlertRule
	// Subject is the client or the disk. It is empty when a rule has one event per server.
	Subject  string
	OpenedAt time.Time
	// ReportedAt is zero until an alert contains the event.
	ReportedAt time.Time
}

// EventUpdate is what one check of a rule found on one server.
type EventUpdate struct {
	Rule domain.AlertRule
	At   time.Time
	// Subjects are the events that go on or begin. They are over when EndsAt has passed without another
	// update.
	Subjects []string
	EndsAt   time.Time
	// Alert is nil when there is nothing to report. Reported are the subjects it contains.
	Alert    *domain.Alert
	Reported []string
}

// FailureFilter selects failed requests that ended at Since or later. An empty client selects all.
type FailureFilter struct {
	Client   string
	Statuses []int
	Since    time.Time
}

// WaitingAlert is an alert that was not delivered yet.
type WaitingAlert struct {
	ID   string
	Body []byte
}

// AlertStore answers the alert rules, and keeps their events and the alerts that wait for the receiver.
type AlertStore interface {
	// FailingClients returns the known clients with at least count matching requests in one log, those
	// with the most first.
	FailingClients(ctx context.Context, agentID int64, f FailureFilter, count int64) ([]string, error)
	Failures(ctx context.Context, agentID int64, f FailureFilter) ([]domain.Failure, error)
	// ServerErrors returns the number of 5xx answers in the log that has the most.
	ServerErrors(ctx context.Context, agentID int64, since time.Time) (int64, error)

	Events(ctx context.Context, agentID int64) ([]Event, error)
	// UpdateEvents stores the events and the alert in one transaction.
	UpdateEvents(ctx context.Context, agentID int64, u EventUpdate) error
	DeleteEndedEvents(ctx context.Context, now time.Time) error

	// NextAlert returns the alert that was tried least, the oldest one first, or domain.ErrNotFound.
	NextAlert(ctx context.Context) (*WaitingAlert, error)
	AlertFailed(ctx context.Context, id string) error
	DeleteAlert(ctx context.Context, id string) error
	// DeleteAlertsBefore returns how many alerts it gave up.
	DeleteAlertsBefore(ctx context.Context, before time.Time) (int64, error)
}

// AlertSender delivers alerts. The receiver can recognize a repeated one by its id. The answer is the
// receiver's own text.
type AlertSender interface {
	Send(ctx context.Context, id string, body []byte) (answer string, err error)
}
