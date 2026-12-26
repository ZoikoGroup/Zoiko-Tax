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
	Old, New   string
	CheckedAt  time.Time
	CheckedBy  id.UserID
	IntakeKey  string
	IntakeHash canonical.Digest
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
	Suspended   bool
	LastCheckAt time.Time
	LastOutcome Outcome
	LastGoodAt  time.Time
}

// StateAt is a source's state at a moment. It fails closed: with no good check,
// with no limit, or with a good check that claims to be from the future, the
// state is Unknown and never Healthy.
func (h History) StateAt(l Limit, now time.Time) State {
	if h.Suspended {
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
