package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

// Automatic source watch. The cell reads each watched source when it is due and
// records what it found as a person's check is recorded: compared with the same
// saved copy, under the same rules, raising the same alerts. It names nobody as
// the checker, and only a person closes what it raises.

// automaticKey starts the intake key of every check the cell makes, and of no
// other (migration 000046).
const automaticKey = "automatic/"

// AutomaticWatch is which tenants' sources the cell checks itself, and how often.
// The zero value checks nothing.
type AutomaticWatch struct {
	Tenants []id.TenantID
	// Poll is how often the cell looks for a source that is due.
	Poll time.Duration
	// TrialEvery is how often, during a trial, the cell looks at a source that is
	// not due, so that a trial does not take days. A look is recorded only when it
	// finds something the last check did not, so a trial does not fill the
	// database. Every limit stays the watch list's own. Zero is no trial.
	TrialEvery time.Duration
	// Official is true when the cell reads the official pages themselves, and false
	// when it reads the samples of a test website. A tenant's saved copies are of
	// one kind or the other (SourceWatcher.Ready).
	Official bool
}

func (a AutomaticWatch) covers(t id.TenantID) bool { return slices.Contains(a.Tenants, t) }

// officialGap is the least time between two reads of one official page, whatever
// became of the first: a check that was read and could not be recorded leaves the
// page due, and its site must not be asked again on every pass. It is no longer
// than the shortest wait NextCheck gives, so it holds up no check that is planned.
const officialGap = 12 * time.Hour

// early is how long before its limit a source is read: time for one missed look.
func (a AutomaticWatch) early() time.Duration { return 2 * a.Poll }

// WithAutomatic tells the service what a SourceWatcher checks for it.
func (s *SourceWatchService) WithAutomatic(a AutomaticWatch) *SourceWatchService {
	s.auto = a
	return s
}

// SourceWatcher checks the sources that are due.
type SourceWatcher struct {
	watch   *SourceWatchService
	tenants port.TenantRepository
	reader  port.SourceReader
	cell    string
	// looked is when each source was last read by this watcher.
	looked map[look]time.Time
}

// outage is since when no website could be reached: the test website, or any
// official one. The watcher records it and the listing reads it. Every server runs
// its own watcher, so each server knows this by itself and nothing is stored.
type outage struct {
	mu    sync.Mutex
	since time.Time
}

func (o *outage) began() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.since
}

func (o *outage) record(answered bool, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if answered {
		o.since = time.Time{}
	} else if o.since.IsZero() {
		o.since = at
	}
}

type look struct {
	tenant id.TenantID
	source string
}

// NewSourceWatcher wires the watcher for the tenants the service was given
// (WithAutomatic).
func NewSourceWatcher(svc *SourceWatchService, tenants port.TenantRepository, reader port.SourceReader, cell string) *SourceWatcher {
	return &SourceWatcher{watch: svc, tenants: tenants, reader: reader, cell: cell, looked: map[look]time.Time{}}
}

// Ready refuses a tenant whose saved copies are of the other kind than the cell
// reads: a sample page and an official one are never compared, and one tenant does
// not hold both.
func (w *SourceWatcher) Ready(ctx context.Context) error {
	s := w.watch
	for _, tenant := range s.auto.Tenants {
		tctx := security.Into(ctx, security.System(tenant))
		for _, src := range s.list.Sources {
			_, saved, has, err := s.store.Copy(tctx, s.list.Pack, src.ID)
			if err != nil {
				return err
			}
			if has && isSample(saved) == s.auto.Official {
				holds, reads := "an official page", "sample pages"
				if s.auto.Official {
					holds, reads = "a sample page", "official pages"
				}
				return fmt.Errorf("tenant %s holds %s as the saved copy of %s, and this cell is set to read %s; use another tenant or database",
					tenant, holds, src.ID, reads)
			}
		}
	}
	return nil
}

// WatchPass is what one pass did: how many checks ended in each outcome.
type WatchPass map[watch.Outcome]int

// Work checks every source that is due, once, and during a trial looks at the
// others. A tenant that is not active here is passed over. When the test website
// itself does not answer, or no official one can be looked up, nothing is checked,
// because that says nothing about any source; the listing says since when, and it
// is tried on every pass until it works. What goes wrong with one source is
// reported and does not stop the others; it stays due, and overdue once its limit
// passes.
func (w *SourceWatcher) Work(ctx context.Context) (WatchPass, error) {
	pass, problems := WatchPass{}, []error(nil)
	for _, tenant := range w.watch.auto.Tenants {
		t, err := w.tenants.ByID(ctx, tenant)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if t.Status != identity.TenantActive || security.CheckResidency(t.HomeCell, w.cell) != nil {
			continue
		}
		tctx := security.Into(ctx, security.System(tenant))
		wanted, err := w.wanted(tctx, tenant)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if len(wanted) == 0 && w.watch.outage.began().IsZero() {
			continue
		}
		err = w.reader.Reachable(ctx)
		if ctx.Err() != nil {
			// The cell is stopping, which says nothing about the website.
			return pass, ctx.Err()
		}
		w.watch.outage.record(err == nil, w.watch.now())
		if err != nil {
			problems = append(problems, fmt.Errorf("no website could be reached, so no source was checked: %w", err))
			continue
		}
		for _, src := range wanted {
			if ctx.Err() != nil {
				return pass, ctx.Err()
			}
			w.looked[look{tenant, src.ID}] = w.watch.now()
			c, checked, err := w.watch.checkItself(tctx, src, w.reader)
			if err != nil {
				problems = append(problems, fmt.Errorf("source %s: %w", src.ID, err))
			} else if checked {
				pass[c.Outcome]++
			}
		}
	}
	return pass, errors.Join(problems...)
}

// wanted returns the sources to read on this pass: the ones that are due, and
// during a trial the ones not looked at for a while.
func (w *SourceWatcher) wanted(ctx context.Context, tenant id.TenantID) ([]watch.Source, error) {
	s := w.watch
	histories, err := s.histories(ctx, s.list.Sources...)
	if err != nil {
		return nil, err
	}
	var out []watch.Source
	for _, src := range s.list.Sources {
		due, reads := s.due(histories[src.ID], src)
		since := s.now().Sub(w.looked[look{tenant, src.ID}])
		if s.auto.Official && since < officialGap {
			continue
		}
		trial := s.auto.TrialEvery > 0 && since >= s.auto.TrialEvery
		if reads && (due || trial) {
			out = append(out, src)
		}
	}
	return out, nil
}

// due reports whether a source with this history is due, and whether the cell
// reads it at all.
func (s *SourceWatchService) due(h watch.History, src watch.Source) (due, reads bool) {
	at, reads := h.NextCheck(s.list.Limits[src.Priority], s.auto.early())
	return reads && !at.After(s.now()), reads
}

// dueNow is due with the history as it is now. Outside a trial a source that is
// not due is not read.
func (s *SourceWatchService) dueNow(ctx context.Context, src watch.Source) (due, reads bool, err error) {
	histories, err := s.histories(ctx, src)
	if err != nil {
		return false, false, err
	}
	due, reads = s.due(histories[src.ID], src)
	return due, reads && (due || s.auto.TrialEvery > 0), nil
}

// checkItself reads one source and records the check. checked is false when there
// was nothing to do after all, or a trial's look found nothing new.
//
// The transaction is held while the page is read, under a lock only this method
// takes, so two servers do not read one source at once; the one that comes second
// finds the lock taken, or the check already made. If this server dies, its
// connection and the lock go with it. People's checks are not held up: their lock
// is taken only once the page is here. If a person checked or paused the source
// meanwhile it is no longer due, and theirs stands.
//
// An official page is read before the transaction: the pauses its site is due are
// longer than the database lets a transaction wait. Only one server may read the
// official sites at a time, so the caller of Work holds a lock for the whole pass
// (postgres.Store.Alone).
func (s *SourceWatchService) checkItself(ctx context.Context, src watch.Source, reader port.SourceReader) (watch.Check, bool, error) {
	sc, err := requireRoleOrSystem(ctx)
	if err != nil {
		return watch.Check{}, false, err
	}
	var (
		c       watch.Check
		checked bool
		latest  sourcewatch.Capture
	)
	read := func(ctx context.Context) (bool, error) {
		if _, reads, err := s.dueNow(ctx, src); err != nil || !reads {
			return false, err
		}
		latest = captured(reader.Read(ctx, src.ID, src.Format), s.auto.Official)
		// When the cell is stopping, the page was not read because of that, which
		// says nothing about the source.
		return ctx.Err() == nil, ctx.Err()
	}
	if s.auto.Official {
		if ok, err := read(ctx); err != nil || !ok {
			return watch.Check{}, false, err
		}
	}
	err = s.inTx(ctx, func(ctx context.Context) error {
		if free, err := s.store.TryLock(ctx, "automatic/"+s.list.Pack+"/"+src.ID); err != nil || !free {
			return err
		}
		if !s.auto.Official {
			if ok, err := read(ctx); err != nil || !ok {
				return err
			}
		}
		if err := s.store.Lock(ctx, "source/"+s.list.Pack+"/"+src.ID); err != nil {
			return err
		}
		due, reads, err := s.dueNow(ctx, src)
		if err != nil || !reads {
			return err
		}
		key, err := idgen.WatchCheckID(s.ids)
		if err != nil {
			return internal(err, "The check could not be recorded.")
		}
		if c, err = s.newCheck(sc, src, automaticKey+key.String(), "AUTOMATIC", latest.Body); err != nil {
			return err
		}
		// A source that is due is recorded whatever is found: that is what says it
		// was read in time.
		checked, err = s.check(ctx, &c, latest, src, !due)
		return err
	})
	return c, checked && err == nil, err
}

// captured is a reading as the comparison takes it. A page that is too large is a
// failed check, and so is one that is not of the kind the cell reads: a sample, or
// an official page.
func captured(r watch.Reading, official bool) sourcewatch.Capture {
	c := sourcewatch.Capture{Problem: r.Problem, Status: r.Status, Body: r.Body}
	if c.Problem == "" && c.Status == http.StatusOK {
		switch {
		case len(c.Body) > WatchPageLimit:
			c.Problem = "the page is larger than 2.5 MB"
		case official && isSample(c.Body):
			c.Problem = "the page is one of the sample pages written for testing, not an official page"
		case !official && !isSample(c.Body):
			c.Problem = "the page is not one of the sample pages written for testing"
		}
	}
	return c
}
