package port

import (
	"context"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
)

// SourceWatchRepository stores what a tenant's checks of the watched sources
// found. It is append-only.
type SourceWatchRepository interface {
	// Lock serializes the tenant's writes to one key for the rest of the
	// transaction: a source, or an intake key.
	Lock(ctx context.Context, key string) error
	// TryLock is Lock without waiting: false when another transaction holds it.
	TryLock(ctx context.Context, key string) (bool, error)

	// Histories returns, for each source of a pack, what its state is read
	// from. urls maps each source id to its address now: checks of an earlier
	// address do not count. A source never checked is absent.
	Histories(ctx context.Context, pack string, urls map[string]string) (map[string]watch.History, error)

	// SaveCheck writes a check and, when it keeps its page, the page.
	SaveCheck(ctx context.Context, c watch.Check, page []byte) error
	// Check returns one check.
	Check(ctx context.Context, checkID id.WatchCheckID) (watch.Check, error)
	// CheckByIntakeKey returns the check recorded under an Idempotency-Key,
	// and false when there is none.
	CheckByIntakeKey(ctx context.Context, key string) (watch.Check, bool, error)
	// ChecksByID returns the checks with these ids; one there is none of is
	// absent.
	ChecksByID(ctx context.Context, checkIDs []id.WatchCheckID) (map[id.WatchCheckID]watch.Check, error)
	// Checks returns a source's most recent checks, newest first.
	Checks(ctx context.Context, pack, source string, limit int) ([]watch.Check, error)

	// Copy returns the source's current saved copy and its page, and false
	// when none is saved.
	Copy(ctx context.Context, pack, source string) (watch.Copy, []byte, bool, error)
	// SaveCopy writes the source's next saved copy. Its page is already kept.
	SaveCopy(ctx context.Context, c watch.Copy) error

	// CopiesByAlert returns the saved copies these closed alerts gave; an alert
	// that gave none is absent.
	CopiesByAlert(ctx context.Context, alertIDs []id.WatchAlertID) (map[id.WatchAlertID]watch.Copy, error)

	// CreateAlert writes an alert and its opening event.
	CreateAlert(ctx context.Context, a watch.Alert, opened watch.AlertEvent) error
	// AppendAlertEvent writes an alert's next event.
	AppendAlertEvent(ctx context.Context, alertID id.WatchAlertID, e watch.AlertEvent) error
	// Alert returns one alert, folded.
	Alert(ctx context.Context, alertID id.WatchAlertID) (watch.Alert, error)
	// OpenAlert returns the source's open alert, and false when it has none.
	OpenAlert(ctx context.Context, pack, source string) (watch.Alert, bool, error)
	// OpenAlerts returns the pack's open alerts, newest first.
	OpenAlerts(ctx context.Context, pack string) ([]watch.Alert, error)
	// Alerts returns a pack's most recent alerts, newest first.
	Alerts(ctx context.Context, pack string, limit int) ([]watch.Alert, error)

	// Suspensions returns a source's suspension history, in order.
	Suspensions(ctx context.Context, pack, source string) ([]watch.Suspension, error)
	// AppendSuspension writes a source's next suspension event.
	AppendSuspension(ctx context.Context, s watch.Suspension) error
}

// SourceReader reads a watched source's page for the cell. It is given the
// source's id and never an address: it may contact only what it was built for, the
// test site or the official pages on the watch list.
type SourceReader interface {
	// Read reads one source, which is a file of this format. Whatever goes wrong
	// is the reading's problem.
	Read(ctx context.Context, source string, format watch.Format) watch.Reading
	// Reachable reports whether anything can be read at all now, whatever that says
	// about any one source: the test site answers, or this machine is online.
	Reachable(ctx context.Context) error
}
