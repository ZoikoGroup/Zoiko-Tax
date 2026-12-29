package watch

import (
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
)

// Outcome is what a check of a source found.
type Outcome string

// The outcomes. All but FirstCopy are the comparison's own
// (internal/sourcewatch).
const (
	// FirstCopy is the first page read for a source. It is kept to compare
	// later checks with; there was nothing to compare it with.
	FirstCopy      Outcome = "FIRST_COPY"
	Unchanged      Outcome = "UNCHANGED"
	LayoutOnly     Outcome = "LAYOUT_ONLY"
	PossibleChange Outcome = "POSSIBLE_CHANGE"
	Removed        Outcome = "REMOVED"
	CheckFailed    Outcome = "CHECK_FAILED"
)

// Outcomes is every outcome.
var Outcomes = []Outcome{FirstCopy, Unchanged, LayoutOnly, PossibleChange, Removed, CheckFailed}

// Good reports whether the page was found and read in full, whatever it said.
// Only a good check moves a source's last good check. An outcome this code
// does not know is not good.
func (o Outcome) Good() bool {
	return o == FirstCopy || o == Unchanged || o == LayoutOnly || o == PossibleChange
}

// RaisesAlert reports whether a person has to look. An outcome this code does
// not know does.
func (o Outcome) RaisesAlert() bool { return o != FirstCopy && o != Unchanged && o != LayoutOnly }

// KeepsPage reports whether the page itself is kept with the check: the first
// copy, and a page that may have changed, which an alert is closed on.
func (o Outcome) KeepsPage() bool { return o == FirstCopy || o == PossibleChange }

// Reading is what the cell met when it read a source itself.
type Reading struct {
	// Problem says why the page was not read in full, and is empty when it was.
	// A reading with a problem is a failed check, whatever else it holds.
	Problem string
	// Status is the HTTP status, and Body the whole page of a 200.
	Status int
	Body   []byte
}

// Check is one look at a source. It is never altered.
type Check struct {
	ID       id.WatchCheckID
	TenantID id.TenantID
	Pack     string
	Source   string
	// URL is the source's address when it was checked. A check of an address
	// since replaced says nothing about the new one.
	URL     string
	Outcome Outcome
	Reason  string
	// ReceivedSHA256 is the SHA-256 of what the person supplied, empty for
	// nothing. PageSHA256 names the page kept, when one is.
	ReceivedSHA256 string
	PageSHA256     string
	// Old and New are the content around the difference of a possible change.
	Old, New  string
	CheckedAt time.Time
	// CheckedBy is the person who looked, zero when the cell did.
	CheckedBy  id.UserID
	IntakeKey  string
	IntakeHash canonical.Digest
}

// SaysTheSameAs reports whether a check would tell a reader nothing that an
// earlier check of the source did not: the same page of the same address with the
// same finding, or the same failure. A page that is still its own first copy says
// the same.
func (c Check) SaysTheSameAs(earlier Check) bool {
	if c.Source != earlier.Source || c.URL != earlier.URL || c.ReceivedSHA256 != earlier.ReceivedSHA256 {
		return false
	}
	return c.Outcome == earlier.Outcome && c.Reason == earlier.Reason || c.Outcome == Unchanged && earlier.Outcome == FirstCopy
}

// Copy is the saved page later checks are compared with. Each source has a
// numbered series of them and the last one counts.
type Copy struct {
	Pack   string
	Source string
	Seq    int
	SHA256 string
	// Alert is the closed alert the copy was accepted on, zero for the first.
	Alert   id.WatchAlertID
	SavedAt time.Time
	// SavedBy is zero for a first copy the cell read.
	SavedBy id.UserID
}

// State is how far a source can be relied on to be current.
type State string

// The states.
const (
	// Healthy is a source last looked at in time, and read.
	Healthy State = "HEALTHY"
	// Degraded is a source whose last check failed or whose next is overdue,
	// and which was read recently enough.
	Degraded State = "DEGRADED"
	// Stale is a source not read for longer than its limit and grace.
	Stale State = "STALE"
	// Unknown is a source never read.
	Unknown State = "UNKNOWN"
	// Suspended is a source a person has taken out of use.
	Suspended State = "SUSPENDED"
)

// History is what the state of a source is read from.
type History struct {
	// Suspension is the last time a person paused or resumed the source, zero
	// for never.
	Suspension  Suspension
	LastCheckAt time.Time
	LastOutcome Outcome
	LastGoodAt  time.Time
}

// StateAt is a source's state at a moment. It fails closed: with no good check,
// with no limit, or with a good check that claims to be from the future, the
// state is Unknown and never Healthy.
func (h History) StateAt(l Limit, now time.Time) State {
	if h.Suspension.Suspended {
		return Suspended
	}
	if h.LastGoodAt.IsZero() || h.LastGoodAt.After(now) || l.Every <= 0 {
		return Unknown
	}
	age := now.Sub(h.LastGoodAt)
	if age > l.Every+l.Grace {
		return Stale
	}
	if age > l.Every || !h.LastOutcome.Good() {
		return Degraded
	}
	return Healthy
}

// Overdue reports whether the source has gone longer than its limit without a
// good check. A failed check does not count as one, and a source never read is
// overdue. A suspended source is not: a person said not to check it.
func (h History) Overdue(l Limit, now time.Time) bool {
	return !h.Suspension.Suspended &&
		(h.LastGoodAt.IsZero() || h.LastGoodAt.After(now) || l.Every <= 0 || now.Sub(h.LastGoodAt) > l.Every)
}

// longestRetry is the longest a failed check waits to be tried again.
const longestRetry = 24 * time.Hour

// NextCheck is when the cell reads the source itself, and false when it does
// not. A source never checked is read at once, which is the zero time. After a
// good check the next is early before the limit, so that a source read on time
// is never overdue. After a failed one it is half the limit, at most a day: soon
// enough to matter, and not a site that is down asked again and again.
func (h History) NextCheck(l Limit, early time.Duration) (time.Time, bool) {
	switch {
	case h.Suspension.Suspended || l.Every <= 0:
		return time.Time{}, false
	case h.LastCheckAt.IsZero():
		return time.Time{}, true
	case !h.LastOutcome.Good():
		return h.LastCheckAt.Add(min(l.Every/2, longestRetry)), true
	}
	return h.LastCheckAt.Add(l.Every - min(early, l.Every/4)), true
}

// Suspension is a person taking a source out of use, or putting it back.
type Suspension struct {
	Pack      string
	Source    string
	Seq       int
	Suspended bool
	Reason    string
	At        time.Time
	By        id.UserID
}
