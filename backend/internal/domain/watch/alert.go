package watch

import (
	"errors"
	"slices"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
)

// AlertStatus is where an alert stands.
type AlertStatus string

// The statuses. An alert closes once, and stays closed.
const (
	AlertOpen AlertStatus = "OPEN"
	// AlertChangeRecorded is an alert closed by a recorded regulatory change.
	AlertChangeRecorded AlertStatus = "CHANGE_RECORDED"
	// AlertDismissed is an alert closed with a reason and no change.
	AlertDismissed AlertStatus = "DISMISSED"
)

// AlertEventKind is what happened to an alert.
type AlertEventKind string

// The events. Opened is always the first.
const (
	AlertOpened AlertEventKind = "OPENED"
	// AlertChecked is a later check of the source while the alert was open.
	AlertChecked AlertEventKind = "CHECKED"
	// AlertRecorded and AlertDismissal close it.
	AlertRecorded  AlertEventKind = "CHANGE_RECORDED"
	AlertDismissal AlertEventKind = "DISMISSED"
)

// AlertEvent is one entry of an alert's history.
type AlertEvent struct {
	Seq  int
	Kind AlertEventKind
	// Check is the check that opened the alert or was made while it was open.
	Check id.WatchCheckID
	// Change is the regulatory change recorded from it.
	Change id.RegulatoryChangeID
	Reason string
	At     time.Time
	By     id.UserID
}

// Alert asks a person to look at a source. A source has at most one open alert:
// what later checks find is added to it.
type Alert struct {
	ID       id.WatchAlertID
	TenantID id.TenantID
	Pack     string
	Source   string
	Status   AlertStatus
	History  []AlertEvent
}

// Version is how many events the alert has. Whoever closes it names the version
// they read, so nobody closes an alert on a check they have not seen.
func (a Alert) Version() int { return len(a.History) }

// OpenedAt is when the alert was raised.
func (a Alert) OpenedAt() time.Time {
	if len(a.History) == 0 {
		return time.Time{}
	}
	return a.History[0].At
}

// Differing is the last check that read a page with other words than the saved
// copy, from the checks the alert's history names. Only that page can be recorded
// as a change.
func (a Alert) Differing(checks map[id.WatchCheckID]Check) (Check, bool) {
	return a.last(checks, func(c Check) bool { return c.Outcome == PossibleChange })
}

// Replacement is the check whose page may become the saved copy when the alert
// closes: the last one that read the page at all, and only when what it read
// differs. A failed check is passed over and never used. When the page was last
// read as it was saved, there is nothing to replace.
func (a Alert) Replacement(checks map[id.WatchCheckID]Check) (Check, bool) {
	c, ok := a.last(checks, func(c Check) bool { return c.Outcome.Good() })
	return c, ok && c.Outcome == PossibleChange
}

func (a Alert) last(checks map[id.WatchCheckID]Check, is func(Check) bool) (Check, bool) {
	for _, e := range slices.Backward(a.History) {
		if c, ok := checks[e.Check]; ok && !e.Check.IsZero() && is(c) {
			return c, true
		}
	}
	return Check{}, false
}

// Closing is the event that closed the alert, and false while it is open.
func (a Alert) Closing() (AlertEvent, bool) {
	if a.Status == AlertOpen || len(a.History) == 0 {
		return AlertEvent{}, false
	}
	return a.History[len(a.History)-1], true
}

var errHistory = errors.New("watch: an alert's history is not one this code writes")

// FoldAlert rebuilds an alert from its history, refusing one that could not
// have happened.
func FoldAlert(a Alert, events []AlertEvent) (Alert, error) {
	if len(events) == 0 {
		return Alert{}, errHistory
	}
	a.Status = AlertOpen
	for i, e := range events {
		if e.Seq != i+1 || (e.Kind == AlertOpened) != (i == 0) || a.Status != AlertOpen {
			return Alert{}, errHistory
		}
		seen := e.Kind == AlertOpened || e.Kind == AlertChecked
		if seen == e.Check.IsZero() || (e.Kind == AlertRecorded) == e.Change.IsZero() || (e.Kind == AlertDismissal && e.Reason == "") {
			return Alert{}, errHistory
		}
		switch e.Kind {
		case AlertOpened, AlertChecked:
		case AlertRecorded:
			a.Status = AlertChangeRecorded
		case AlertDismissal:
			a.Status = AlertDismissed
		default:
			return Alert{}, errHistory
		}
	}
	a.History = slices.Clone(events)
	return a, nil
}
