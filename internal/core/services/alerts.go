package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	alertsEvery = time.Minute
	// eventQuiet is how long errors and disks must be fine before the same trouble is a new event. A
	// server that sent data again is fine at once: when it stops the next time, someone has to know.
	eventQuiet = time.Hour
	// clientAlertPause is the time between two alerts about clients. An attack from many addresses would
	// otherwise send one every minute. Clients found in between are in the next alert.
	clientAlertPause = 10 * time.Minute

	// The pause after a failed delivery doubles from first to last.
	firstRetry = time.Minute
	lastRetry  = 15 * time.Minute
	// alertAge is the age at which an alert is given up. Its addresses are not kept for longer.
	alertAge = 24 * time.Hour
)

// AlertRules are the limits from which something is reported. Zero switches a rule off.
type AlertRules struct {
	ClientErrors struct {
		Statuses []int
		Count    int64
		Within   time.Duration
	}
	ServerErrors struct {
		Count  int64
		Within time.Duration
	}
	DiskPercent int
	NoData      time.Duration
}

// Alerts watches the stored data and tells a receiver when a rule applies.
type Alerts struct {
	Agents  ports.AgentStore
	Reports ports.ReportStore
	Store   ports.AlertStore
	Sender  ports.AlertSender
	Rules   AlertRules
	Now     func() time.Time
	Log     *slog.Logger
	// Started is when the server started. No agent could report before.
	Started time.Time

	failures int
	retryAt  time.Time
}

// Run works until ctx ends.
func (s *Alerts) Run(ctx context.Context) {
	ticker := time.NewTicker(alertsEvery)
	defer ticker.Stop()
	for {
		if err := s.Check(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("cannot check the alert rules", "error", err)
		}
		if err := s.Deliver(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("cannot deliver alerts", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Check applies every rule to every server once and stores the alerts.
func (s *Alerts) Check(ctx context.Context) error {
	agents, err := s.Agents.ListAgents(ctx)
	if err != nil {
		return fmt.Errorf("list servers: %w", err)
	}
	now := s.Now().UTC()
	var problems []error
	for _, agent := range agents {
		if err := s.checkAgent(ctx, agent, now); err != nil {
			problems = append(problems, fmt.Errorf("server %s: %w", agent.Name, err))
		}
	}
	if len(problems) == 0 { // an event whose check failed is perhaps not over
		if err := s.Store.DeleteEndedEvents(ctx, now); err != nil {
			problems = append(problems, fmt.Errorf("delete ended events: %w", err))
		}
	}
	return errors.Join(problems...)
}

func (s *Alerts) checkAgent(ctx context.Context, agent ports.Agent, now time.Time) error {
	events, err := s.Store.Events(ctx, agent.ID)
	if err != nil {
		return fmt.Errorf("read events: %w", err)
	}
	known := map[domain.AlertRule][]ports.Event{}
	for _, e := range events {
		known[e.Rule] = append(known[e.Rule], e)
	}
	var problems []error
	for _, rule := range []struct {
		name  domain.AlertRule
		check func(context.Context, ports.Agent, []ports.Event, time.Time) error
	}{
		{domain.RuleClientErrors, s.clientErrors},
		{domain.RuleServerErrors, s.serverErrors},
		{domain.RuleDiskPercent, s.disks},
		{domain.RuleNoData, s.noData},
	} {
		if err := rule.check(ctx, agent, known[rule.name], now); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", rule.name, err))
		}
	}
	return errors.Join(problems...)
}

func (s *Alerts) clientErrors(ctx context.Context, agent ports.Agent, known []ports.Event, now time.Time) error {
	rule := s.Rules.ClientErrors
	if rule.Count == 0 {
		return nil
	}
	filter := ports.FailureFilter{Statuses: rule.Statuses, Since: now.Add(-rule.Within)}
	failing, err := s.Store.FailingClients(ctx, agent.ID, filter, rule.Count)
	if err != nil {
		return fmt.Errorf("find clients: %w", err)
	}
	unreported, opened, lastAlert := slices.Clone(failing), map[string]time.Time{}, time.Time{}
	for _, e := range known {
		opened[e.Subject] = e.OpenedAt
		if e.ReportedAt.After(lastAlert) {
			lastAlert = e.ReportedAt
		}
		i := slices.Index(unreported, e.Subject)
		switch {
		case !e.ReportedAt.IsZero() && i >= 0:
			unreported = slices.Delete(unreported, i, i+1)
		case e.ReportedAt.IsZero() && i < 0:
			unreported = append(unreported, e.Subject)
		}
	}
	update := ports.EventUpdate{Rule: domain.RuleClientErrors, At: now, Subjects: failing, EndsAt: now.Add(eventQuiet)}
	if len(unreported) > 0 && now.Sub(lastAlert) >= clientAlertPause {
		var clients []domain.AlertClient
		for _, address := range unreported[:min(len(unreported), domain.MaxAlertClients)] {
			filter.Client, filter.Since = address, now.Add(-rule.Within)
			if at, ok := opened[address]; ok {
				filter.Since = at.Add(-rule.Within)
			}
			failures, err := s.Store.Failures(ctx, agent.ID, filter)
			if err != nil {
				return fmt.Errorf("read errors of a client: %w", err)
			}
			clients = append(clients, domain.AlertClient{Address: address, Failures: domain.SumFailures(failures)})
		}
		alert := domain.ClientErrorsAlert(agent.Name, clients, len(unreported))
		update.Alert, update.Reported = &alert, unreported
	}
	return s.save(ctx, agent, update)
}

// serverErrorStatuses are all statuses of domain.ClassServerError.
var serverErrorStatuses = func() (list []int) {
	for status := 500; domain.ClassOf(status) == domain.ClassServerError; status++ {
		list = append(list, status)
	}
	return list
}()

func (s *Alerts) serverErrors(ctx context.Context, agent ports.Agent, known []ports.Event, now time.Time) error {
	rule := s.Rules.ServerErrors
	if rule.Count == 0 {
		return nil
	}
	since := domain.BucketAt(now.Add(-rule.Within), domain.StepMinute).Start
	n, err := s.Store.ServerErrors(ctx, agent.ID, since)
	if err != nil {
		return fmt.Errorf("count errors: %w", err)
	}
	if n < rule.Count {
		return nil
	}
	update := ports.EventUpdate{Rule: domain.RuleServerErrors, At: now, Subjects: []string{""}, EndsAt: now.Add(eventQuiet)}
	if len(known) == 0 {
		failures, err := s.Store.Failures(ctx, agent.ID, ports.FailureFilter{Statuses: serverErrorStatuses, Since: since})
		if err != nil {
			return fmt.Errorf("read errors: %w", err)
		}
		alert := domain.ServerErrorsAlert(agent.Name, domain.SumFailures(failures))
		update.Alert, update.Reported = &alert, update.Subjects
	}
	return s.save(ctx, agent, update)
}

func (s *Alerts) disks(ctx context.Context, agent ports.Agent, known []ports.Event, now time.Time) error {
	if s.Rules.DiskPercent == 0 {
		return nil
	}
	metrics, err := s.Reports.LatestMetrics(ctx, agent.ID, now.Add(-latestWithin))
	if err != nil {
		return fmt.Errorf("read disks: %w", err)
	}
	used, total := map[string]float64{}, map[string]float64{}
	for _, m := range metrics {
		switch m.Name {
		case domain.HostDiskUsed:
			used[m.Label] = m.Value
		case domain.HostDiskTotal:
			total[m.Label] = m.Value
		}
	}
	for disk, size := range total {
		value, measured := used[disk]
		if !measured || size <= 0 {
			continue
		}
		percent := 100 * value / size
		if percent < float64(s.Rules.DiskPercent) {
			continue
		}
		update := ports.EventUpdate{Rule: domain.RuleDiskPercent, At: now, Subjects: []string{disk}, EndsAt: now.Add(eventQuiet)}
		if !slices.ContainsFunc(known, func(e ports.Event) bool { return e.Subject == disk }) {
			alert := domain.DiskAlert(agent.Name, disk, percent)
			update.Alert, update.Reported = &alert, update.Subjects
		}
		if err := s.save(ctx, agent, update); err != nil {
			return err
		}
	}
	return nil
}

func (s *Alerts) noData(ctx context.Context, agent ports.Agent, known []ports.Event, now time.Time) error {
	if s.Rules.NoData == 0 || agent.LastSeenAt.IsZero() || now.Sub(agent.LastSeenAt) < s.Rules.NoData {
		return nil
	}
	update := ports.EventUpdate{Rule: domain.RuleNoData, At: now, Subjects: []string{""}, EndsAt: now}
	if len(known) == 0 {
		if now.Sub(s.Started) < s.Rules.NoData {
			return nil // the server itself was away
		}
		alert := domain.NoDataAlert(agent.Name, agent.LastSeenAt)
		update.Alert, update.Reported = &alert, update.Subjects
	}
	return s.save(ctx, agent, update)
}

func (s *Alerts) save(ctx context.Context, agent ports.Agent, u ports.EventUpdate) error {
	if len(u.Subjects) == 0 && u.Alert == nil {
		return nil
	}
	if u.Alert != nil {
		u.Alert.ID, u.Alert.At = rand.Text(), u.At
	}
	if err := s.Store.UpdateEvents(ctx, agent.ID, u); err != nil {
		return fmt.Errorf("save events: %w", err)
	}
	if u.Alert != nil {
		s.Log.Info("alert", "rule", u.Rule, "server", agent.Name)
	}
	return nil
}

// Deliver sends the waiting alerts. It stops at the first failure and pauses then: the receiver may be
// one of the monitored programs, and must not get a request per alert while it is in trouble.
func (s *Alerts) Deliver(ctx context.Context) error {
	now := s.Now().UTC()
	given, err := s.Store.DeleteAlertsBefore(ctx, now.Add(-alertAge))
	if err != nil {
		return fmt.Errorf("delete old alerts: %w", err)
	}
	if given > 0 {
		s.Log.Error("gave up alerts that could not be delivered", "alerts", given, "after", alertAge)
	}
	if now.Before(s.retryAt) {
		return nil
	}
	for {
		alert, err := s.Store.NextAlert(ctx)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read next alert: %w", err)
		}
		if _, err := s.Sender.Send(ctx, alert.ID, alert.Body); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			pause := min(firstRetry<<min(s.failures, 10), lastRetry)
			s.failures++
			s.retryAt = now.Add(pause)
			s.Log.Warn("cannot deliver an alert", "error", err, "retry_after", pause)
			if err := s.Store.AlertFailed(ctx, alert.ID); err != nil {
				return fmt.Errorf("count the attempt: %w", err)
			}
			return nil
		}
		s.failures, s.retryAt = 0, time.Time{}
		if err := s.Store.DeleteAlert(ctx, alert.ID); err != nil {
			return fmt.Errorf("delete a delivered alert: %w", err)
		}
	}
}

// SendSample sends one alert at once and returns what the receiver answered.
func SendSample(ctx context.Context, sender ports.AlertSender, now time.Time) (string, error) {
	alert := domain.SampleAlert()
	alert.ID, alert.At = rand.Text(), now.UTC()
	body, err := json.Marshal(alert)
	if err != nil {
		return "", fmt.Errorf("encode alert: %w", err)
	}
	return sender.Send(ctx, alert.ID, body)
}
