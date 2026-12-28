package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	// TrialEvery replaces every limit and its grace, so that a trial does not
	// take days. Zero keeps the watch list's own.
	TrialEvery time.Duration
}

func (a AutomaticWatch) covers(t id.TenantID) bool { return slices.Contains(a.Tenants, t) }

// early is how long before its limit a source is read: time for one missed look.
func (a AutomaticWatch) early() time.Duration { return 2 * a.Poll }

// WithAutomatic tells the service what a SourceWatcher checks for it.
func (s *SourceWatchService) WithAutomatic(a AutomaticWatch) *SourceWatchService {
	s.auto = a
	return s
}

func (s *SourceWatchService) limit(t id.TenantID, src watch.Source) watch.Limit {
	if s.auto.TrialEvery > 0 && s.auto.covers(t) {
		return watch.Limit{Every: s.auto.TrialEvery, Grace: s.auto.TrialEvery}
	}
	return s.list.Limits[src.Priority]
}

// SourceWatcher checks the sources that are due.
type SourceWatcher struct {
	watch   *SourceWatchService
	tenants port.TenantRepository
	reader  port.SourceReader
	cell    string
}

// NewSourceWatcher wires the watcher for the tenants the service was given
// (WithAutomatic).
func NewSourceWatcher(svc *SourceWatchService, tenants port.TenantRepository, reader port.SourceReader, cell string) *SourceWatcher {
	return &SourceWatcher{watch: svc, tenants: tenants, reader: reader, cell: cell}
}

// WatchPass is what one pass did: how many checks ended in each outcome.
type WatchPass map[watch.Outcome]int

// Work checks every source that is due, once. A tenant that is not active here is
// passed over. What goes wrong with one source is reported and does not stop the
// others; it stays due, and overdue once its limit passes.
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
		due, err := w.watch.due(tctx, w.watch.list.Sources...)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, src := range due {
			if ctx.Err() != nil {
				return pass, ctx.Err()
			}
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

// due returns the ones of these sources the cell reads now.
func (s *SourceWatchService) due(ctx context.Context, sources ...watch.Source) ([]watch.Source, error) {
	tenant, _ := security.MustTenant(ctx)
	histories, err := s.histories(ctx, sources...)
	if err != nil {
		return nil, err
	}
	var out []watch.Source
	for _, src := range sources {
		if at, reads := histories[src.ID].NextCheck(s.limit(tenant, src), s.auto.early()); reads && !at.After(s.now()) {
			out = append(out, src)
		}
	}
	return out, nil
}

// checkItself reads one source and records the check. checked is false when there
// was nothing to do after all.
//
// The transaction is held while the page is read, under a lock only this method
// takes, so two servers do not read one source at once; the one that comes second
// finds the lock taken, or the check already made. If this server dies, its
// connection and the lock go with it. People's checks are not held up: their lock
// is taken only once the page is here. If a person checked or paused the source
// meanwhile it is no longer due, and theirs stands.
func (s *SourceWatchService) checkItself(ctx context.Context, src watch.Source, reader port.SourceReader) (watch.Check, bool, error) {
	sc, err := requireRoleOrSystem(ctx)
	if err != nil {
		return watch.Check{}, false, err
	}
	var (
		c       watch.Check
		checked bool
	)
	err = s.inTx(ctx, func(ctx context.Context) error {
		if free, err := s.store.TryLock(ctx, "automatic/"+s.list.Pack+"/"+src.ID); err != nil || !free {
			return err
		}
		if due, err := s.due(ctx, src); err != nil || len(due) == 0 {
			return err
		}
		latest := captured(reader.Read(ctx, src.ID))
		if err := ctx.Err(); err != nil {
			// The cell is stopping. The page was not read because of that, which
			// says nothing about the source.
			return err
		}
		if err := s.store.Lock(ctx, "source/"+s.list.Pack+"/"+src.ID); err != nil {
			return err
		}
		if due, err := s.due(ctx, src); err != nil || len(due) == 0 {
			return err
		}
		key, err := idgen.WatchCheckID(s.ids)
		if err != nil {
			return internal(err, "The check could not be recorded.")
		}
		if c, err = s.newCheck(sc, src, automaticKey+key.String(), "AUTOMATIC", latest.Body); err != nil {
			return err
		}
		checked = true
		return s.check(ctx, &c, latest, src.MustContain)
	})
	return c, checked && err == nil, err
}

// captured is a reading as the comparison takes it. What a person may not upload
// the cell does not keep either: a page that is too large, or not one of the
// samples, is a failed check.
func captured(r watch.Reading) sourcewatch.Capture {
	c := sourcewatch.Capture{Problem: r.Problem, Status: r.Status, Body: r.Body}
	if c.Problem == "" && c.Status == http.StatusOK {
		switch {
		case len(c.Body) > WatchPageLimit:
			c.Problem = "the page is larger than 700,000 bytes"
		case !bytes.Contains(c.Body, []byte(sampleMark)):
			c.Problem = "the page is not one of the sample pages written for testing"
		}
	}
	return c
}
