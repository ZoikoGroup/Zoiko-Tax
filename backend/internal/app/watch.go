package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/registration"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

// Source watch. What is watched comes from content/watch/<pack>.json, read once
// at startup; what the checks found is the tenant's own.
//
// The service writes its own tables, and records a regulatory change through that
// service. It holds no decision, rule or content writer, so nothing here changes a
// tax result. The person who looked supplies the page; a SourceWatcher
// (watch_automatic.go) reads it for the cell and records it here in the same way.
//
// OPERATOR, ANALYST and AUDITOR read it and OPERATOR and ANALYST record a check,
// as with the regulatory change feed it leads to. ANALYST pauses a source.

// SourceWatchService serves the watched sources, their checks and their alerts.
type SourceWatchService struct {
	list    watch.List
	store   port.SourceWatchRepository
	changes *RegulatoryChangeService
	tx      port.TxManager
	clock   clock.Clock
	ids     idgen.Generator
	auto    AutomaticWatch
	outage  outage
}

// NewSourceWatchService wires the service. A zero list is a cell that watches
// nothing.
func NewSourceWatchService(list watch.List, store port.SourceWatchRepository, changes *RegulatoryChangeService, tx port.TxManager,
	clk clock.Clock, ids idgen.Generator) *SourceWatchService {
	return &SourceWatchService{list: list, store: store, changes: changes, tx: tx, clock: clk, ids: ids}
}

func (s *SourceWatchService) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

// WatchedSource is a source with its state now.
type WatchedSource struct {
	watch.Source
	Limit   watch.Limit
	History watch.History
	State   watch.State
	// Overdue is a source without a good check for longer than its limit.
	Overdue bool
	// OpenAlert is the source's open alert, zero for none.
	OpenAlert id.WatchAlertID
	// NextCheck is when the cell reads it next, zero when it does not.
	NextCheck time.Time
}

// WatchView is a pack's watched sources at a moment.
type WatchView struct {
	Pack string
	// Approved is false while the list's limits and priorities are
	// placeholders, and Note says so.
	Approved bool
	Note     string
	At       time.Time
	Sources  []WatchedSource
	// Automatic reports whether the cell checks these sources itself.
	Automatic bool
	// TrialEvery is how often a trial looks at every source, zero for no trial.
	TrialEvery time.Duration
	// UnreachableSince is since when this cell has reached no website, zero while it
	// does. Until it does again it checks no source.
	UnreachableSince time.Time
	// Official reports whether the cell reads the official pages themselves, and
	// not the samples of a test website.
	Official bool
}

// Sources lists the watched sources with their states, in the list's order.
func (s *SourceWatchService) Sources(ctx context.Context) (WatchView, error) {
	sc, err := requireRoleOrSystem(ctx, regChangeReaders...)
	if err != nil {
		return WatchView{}, err
	}
	out := WatchView{Pack: s.list.Pack, Approved: s.list.Approved, Note: s.list.Note, At: s.now()}
	if len(s.list.Sources) == 0 {
		return out, nil
	}
	if out.Automatic = s.auto.covers(sc.Tenant()); out.Automatic {
		out.TrialEvery, out.UnreachableSince, out.Official = s.auto.TrialEvery, s.outage.began(), s.auto.Official
	}
	histories, err := s.histories(ctx, s.list.Sources...)
	if err != nil {
		return WatchView{}, err
	}
	open, err := s.store.OpenAlerts(ctx, s.list.Pack)
	if err != nil {
		return WatchView{}, err
	}
	alerts := make(map[string]id.WatchAlertID, len(open))
	for _, a := range open {
		alerts[a.Source] = a.ID
	}
	for _, src := range s.list.Sources {
		h, limit := histories[src.ID], s.list.Limits[src.Priority]
		w := WatchedSource{Source: src, Limit: limit, History: h, State: h.StateAt(limit, out.At),
			Overdue: h.Overdue(limit, out.At), OpenAlert: alerts[src.ID]}
		if next, reads := h.NextCheck(limit, s.auto.early()); out.Automatic && reads {
			// One that is due already is read on the next pass, so about now.
			if w.NextCheck = next; next.Before(out.At) {
				w.NextCheck = out.At
			}
		}
		out.Sources = append(out.Sources, w)
	}
	return out, nil
}

func (s *SourceWatchService) histories(ctx context.Context, sources ...watch.Source) (map[string]watch.History, error) {
	urls := make(map[string]string, len(sources))
	for _, src := range sources {
		urls[src.ID] = src.URL
	}
	return s.store.Histories(ctx, s.list.Pack, urls)
}

// ---------------------------------------------------------------------------
// checks
// ---------------------------------------------------------------------------

// Found is what a person met when they looked at a source.
type Found string

// What a person can meet.
const (
	// FoundPage is a page, supplied with the check.
	FoundPage Found = "PAGE"
	// FoundNothing is a server that said the page is not there.
	FoundNothing Found = "NOT_THERE"
	// FoundFailure is anything else that is not the page: no answer, an error,
	// a page that would not open. It is a failed check.
	FoundFailure Found = "COULD_NOT_READ"
)

// WatchPageLimit is the largest page or PDF a check takes, in bytes: 2.5 MB,
// whoever read it.
const WatchPageLimit = sourcewatch.MaxBytes

// sampleMark is written on the sample pages made for testing. Until Legal agrees
// that copies of official pages may be kept, a person may upload no other page. The
// one exception is a cell set to read the official pages (AutomaticWatch.Official),
// which keeps what it read, for the tenants it reads for. Its other tenants go on
// with samples.
const sampleMark = "SAMPLE. Written by Zoiko for testing."

func isSample(page []byte) bool { return bytes.Contains(page, []byte(sampleMark)) }

// CheckInput is one look at a source.
type CheckInput struct {
	IntakeKey string
	Source    string
	Found     Found
	// Page is the page as found, for FoundPage only.
	Page []byte
}

// CheckView is a check with the alert it raised or was added to.
type CheckView struct {
	watch.Check
	// Alert is nil when the check belongs to none.
	Alert *AlertView
}

func (in CheckInput) capture() (sourcewatch.Capture, error) {
	switch in.Found {
	case FoundPage:
		switch {
		case len(in.Page) == 0:
			return sourcewatch.Capture{}, errs.Invalid("page", errs.ReasonInvalidValue, "The page is empty. Nothing was recorded.")
		case len(in.Page) > WatchPageLimit:
			return sourcewatch.Capture{}, errs.Invalid("page", errs.ReasonInvalidValue, "The page is larger than 2.5 MB. Nothing was recorded.")
		case !isSample(in.Page):
			return sourcewatch.Capture{}, errs.Invalid("page", errs.ReasonInvalidValue,
				"Only the sample pages written for testing are accepted. Copies of official pages may not be kept until Legal agrees. Nothing was recorded.")
		}
		return sourcewatch.Capture{Status: http.StatusOK, Body: in.Page}, nil
	case FoundNothing, FoundFailure:
		if len(in.Page) != 0 {
			return sourcewatch.Capture{}, errs.Invalid("page", errs.ReasonInvalidValue, "A page is given only when one was found. Nothing was recorded.")
		}
		if in.Found == FoundNothing {
			return sourcewatch.Capture{Status: http.StatusNotFound}, nil
		}
		return sourcewatch.Capture{}, nil
	}
	return sourcewatch.Capture{}, errs.Invalid("found", errs.ReasonInvalidValue, "That is not something a check can find.")
}

// RecordCheck compares what a person found with the source's saved copy, records
// the outcome and raises an alert when a person has to look. created is false when
// the Idempotency-Key already recorded this request.
//
// The first page read in full becomes the saved copy. No later check replaces it:
// that takes a closed alert.
func (s *SourceWatchService) RecordCheck(ctx context.Context, in CheckInput) (CheckView, bool, error) {
	sc, err := requirePerson(ctx, regChangeRecorders...)
	if err != nil {
		return CheckView{}, false, err
	}
	key := strings.TrimSpace(in.IntakeKey)
	if err := checkIntakeKey(key); err != nil {
		return CheckView{}, false, err
	}
	if strings.HasPrefix(key, automaticKey) {
		return CheckView{}, false, errs.Invalid("Idempotency-Key", errs.ReasonInvalidValue,
			"An Idempotency-Key that starts with automatic/ is kept for the checks the system makes. Nothing was recorded.")
	}
	src, err := s.source(in.Source)
	if err != nil {
		return CheckView{}, false, err
	}
	if in.Found == FoundPage && s.auto.Official && s.auto.covers(sc.Tenant()) {
		return CheckView{}, false, errs.Invalid("page", errs.ReasonInvalidValue,
			"The system reads the official pages itself here, so no page is uploaded: a sample page must not mix with them. Nothing was recorded.")
	}
	latest, err := in.capture()
	if err != nil {
		return CheckView{}, false, err
	}
	c, err := s.newCheck(sc, src, key, string(in.Found), latest.Body)
	if err != nil {
		return CheckView{}, false, err
	}

	var created bool
	err = s.inTx(ctx, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, "intake/"+key); err != nil {
			return err
		}
		if prior, found, err := s.store.CheckByIntakeKey(ctx, key); err != nil {
			return err
		} else if found {
			if !prior.IntakeHash.Equal(c.IntakeHash) {
				return keyReuse()
			}
			c = prior
			return nil
		}
		// One check of a source at a time, so that two cannot both be its first
		// copy or both open an alert.
		if err := s.store.Lock(ctx, "source/"+c.Pack+"/"+c.Source); err != nil {
			return err
		}
		created = true
		_, err := s.check(ctx, &c, latest, src, false)
		return err
	})
	if err != nil {
		return CheckView{}, false, err
	}
	v, err := s.checkView(ctx, c)
	return v, created, err
}

// newCheck is a check before it is compared. Its subject is the person who
// looked, and nobody for the cell.
func (s *SourceWatchService) newCheck(sc security.Context, src watch.Source, key, found string, page []byte) (watch.Check, error) {
	c := watch.Check{TenantID: sc.Tenant(), Pack: s.list.Pack, Source: src.ID, URL: src.URL, CheckedBy: sc.Subject(), IntakeKey: key}
	if len(page) > 0 {
		sum := sha256.Sum256(page)
		c.ReceivedSHA256 = hex.EncodeToString(sum[:])
	}
	var err error
	if c.IntakeHash, err = canonical.Sum(canonical.Object(
		canonical.F("pack", canonical.String(c.Pack)),
		canonical.F("source", canonical.String(c.Source)),
		canonical.F("found", canonical.String(found)),
		canonical.F("page", canonical.OptString(c.ReceivedSHA256)),
	)); err != nil {
		return watch.Check{}, internal(err, "The check could not be hashed.")
	}
	return c, nil
}

// check compares, and writes the check with the copy or alert that follows. With
// onlyNews it writes nothing, and returns false, when the last check found the
// same.
func (s *SourceWatchService) check(ctx context.Context, c *watch.Check, latest sourcewatch.Capture, src watch.Source, onlyNews bool) (bool, error) {
	_, saved, hasCopy, err := s.store.Copy(ctx, c.Pack, c.Source)
	if err != nil {
		return false, err
	}
	if hasCopy && latest.Problem == "" && latest.Status == http.StatusOK && isSample(saved) != isSample(latest.Body) {
		latest.Problem = "one of the saved copy and this page is a sample written for testing and the other is not, so they were not compared"
	}
	format := sourcewatch.Format(src.Format)
	var got sourcewatch.Result
	if hasCopy {
		got = sourcewatch.Compare(saved, latest, format, src.MustContain)
	} else {
		got = sourcewatch.First(latest, format, src.MustContain)
	}
	if c.ID, err = idgen.WatchCheckID(s.ids); err != nil {
		return false, internal(err, "The check could not be recorded.")
	}
	c.Outcome, c.Reason, c.CheckedAt = watch.Outcome(got.Outcome), got.Reason, s.now()
	// The last check is the latest by time, and the servers' clocks differ a
	// little. Without this a failed check could sort before an earlier good one,
	// and the source would still read as healthy.
	last, err := s.store.Checks(ctx, c.Pack, c.Source, 1)
	if err != nil {
		return false, err
	}
	if onlyNews && len(last) > 0 && c.SaysTheSameAs(last[0]) {
		return false, nil
	}
	if len(last) > 0 && !c.CheckedAt.After(last[0].CheckedAt) {
		c.CheckedAt = last[0].CheckedAt.Add(time.Microsecond)
	}
	if c.Outcome == watch.PossibleChange {
		c.Old, c.New = shorten(got.Old), shorten(got.New)
	}
	var page []byte
	if c.Outcome.KeepsPage() {
		c.PageSHA256, page = c.ReceivedSHA256, latest.Body
	}
	if err := s.store.SaveCheck(ctx, *c, page); err != nil {
		return false, err
	}
	if c.Outcome == watch.FirstCopy {
		if err := s.store.SaveCopy(ctx, watch.Copy{Pack: c.Pack, Source: c.Source, Seq: 1, SHA256: c.PageSHA256,
			SavedAt: c.CheckedAt, SavedBy: c.CheckedBy}); err != nil {
			return false, err
		}
	}
	return true, s.alert(ctx, *c)
}

// alert raises an alert on a check that needs one, or adds the check to the
// source's open alert.
func (s *SourceWatchService) alert(ctx context.Context, c watch.Check) error {
	// An open alert is told of every later check, whatever it found, so that
	// nobody closes it on less than was known. Only a person closes it: a page
	// that went back to what it was does not.
	e := watch.AlertEvent{Seq: 1, Kind: watch.AlertOpened, Check: c.ID, At: c.CheckedAt, By: c.CheckedBy}
	open, isOpen, err := s.store.OpenAlert(ctx, c.Pack, c.Source)
	if err != nil {
		return err
	}
	if isOpen {
		e.Seq, e.Kind = open.Version()+1, watch.AlertChecked
		return s.store.AppendAlertEvent(ctx, open.ID, e)
	}
	if !c.Outcome.RaisesAlert() {
		return nil
	}
	aid, err := idgen.WatchAlertID(s.ids)
	if err != nil {
		return internal(err, "The alert could not be raised.")
	}
	return s.store.CreateAlert(ctx, watch.Alert{ID: aid, TenantID: c.TenantID, Pack: c.Pack, Source: c.Source}, e)
}

// shownLimit is how much of a difference is kept with a check, in characters. The
// page itself is kept whole.
const shownLimit = 8000

func shorten(text string) string {
	const note = " … (shortened)"
	r := []rune(text)
	if len(r) <= shownLimit {
		return text
	}
	return string(r[:shownLimit-len([]rune(note))]) + note
}

func (s *SourceWatchService) source(sourceID string) (watch.Source, error) {
	src, ok := s.list.Source(sourceID)
	if !ok {
		return watch.Source{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "No such source is watched.")
	}
	return src, nil
}

func (s *SourceWatchService) inTx(ctx context.Context, fn func(context.Context) error) error {
	tx, txCtx, err := s.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(txCtx) }()
	if err := fn(txCtx); err != nil {
		return err
	}
	return tx.Commit(txCtx)
}

// checkView adds the alert a check belongs to.
func (s *SourceWatchService) checkView(ctx context.Context, c watch.Check) (CheckView, error) {
	alerts, err := s.store.Alerts(ctx, c.Pack, regChangeListCap)
	if err != nil {
		return CheckView{}, err
	}
	for _, a := range alerts {
		for _, e := range a.History {
			if e.Check == c.ID {
				vs, err := s.alertViews(ctx, a)
				if err != nil {
					return CheckView{}, err
				}
				return CheckView{Check: c, Alert: &vs[0]}, nil
			}
		}
	}
	return CheckView{Check: c}, nil
}

// Checks lists a source's checks, newest first.
func (s *SourceWatchService) Checks(ctx context.Context, sourceID string, limit int) ([]watch.Check, error) {
	if _, err := requireRoleOrSystem(ctx, regChangeReaders...); err != nil {
		return nil, err
	}
	src, err := s.source(sourceID)
	if err != nil {
		return nil, err
	}
	return s.store.Checks(ctx, s.list.Pack, src.ID, limit)
}

// ---------------------------------------------------------------------------
// pausing a source
// ---------------------------------------------------------------------------

// maxReason is the longest reason a person gives, in characters.
const maxReason = 2000

func reasonGiven(reason, missing string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", errs.Invalid("reason", errs.ReasonMissingField, missing+" Nothing was recorded.")
	}
	if utf8.RuneCountInString(reason) > maxReason {
		return "", errs.Invalid("reason", errs.ReasonInvalidValue, "A reason is at most 2000 characters. Nothing was recorded.")
	}
	return reason, nil
}

// SuspensionInput pauses a source or resumes it.
type SuspensionInput struct {
	Suspended bool
	Reason    string
	// Version is how many times the source had been paused or resumed when the
	// person decided.
	Version int
}

// Suspend pauses a source, so that the cell does not read it and it is not
// overdue, or resumes it. A pause closes no alert. changed is false when the same
// request had already been recorded.
func (s *SourceWatchService) Suspend(ctx context.Context, sourceID string, in SuspensionInput) (WatchedSource, bool, error) {
	sc, err := requirePerson(ctx, regChangeSpecialists...)
	if err != nil {
		return WatchedSource{}, false, err
	}
	reason, err := reasonGiven(in.Reason, "A source is paused or resumed with a reason.")
	if err != nil {
		return WatchedSource{}, false, err
	}
	src, err := s.source(sourceID)
	if err != nil {
		return WatchedSource{}, false, err
	}
	var changed bool
	err = s.inTx(ctx, func(ctx context.Context) error {
		// The lock a check takes: once a pause is recorded, no check the cell
		// had under way is.
		if err := s.store.Lock(ctx, "source/"+s.list.Pack+"/"+src.ID); err != nil {
			return err
		}
		history, err := s.store.Suspensions(ctx, s.list.Pack, src.ID)
		if err != nil {
			return err
		}
		var last watch.Suspension
		if len(history) > 0 {
			last = history[len(history)-1]
		}
		if last.Seq == in.Version+1 && last.By == sc.Subject() && last.Suspended == in.Suspended && last.Reason == reason {
			return nil
		}
		if last.Seq != in.Version || last.Suspended == in.Suspended {
			now := "in use"
			if last.Suspended {
				now = "paused"
			}
			return errs.New(errs.CategoryConflict, registration.ReasonVersionConflict, "This source is already "+now+
				", or someone paused or resumed it after you read it. Nothing was recorded.")
		}
		changed = true
		return s.store.AppendSuspension(ctx, watch.Suspension{Pack: s.list.Pack, Source: src.ID, Seq: last.Seq + 1,
			Suspended: in.Suspended, Reason: reason, At: s.now(), By: sc.Subject()})
	})
	if err != nil {
		return WatchedSource{}, false, err
	}
	v, err := s.Sources(ctx)
	if err != nil {
		return WatchedSource{}, false, err
	}
	i := slices.IndexFunc(v.Sources, func(w WatchedSource) bool { return w.ID == src.ID })
	return v.Sources[i], changed, nil
}

// ---------------------------------------------------------------------------
// alerts
// ---------------------------------------------------------------------------

// AlertView is an alert with the checks its history names.
type AlertView struct {
	watch.Alert
	Checks map[id.WatchCheckID]watch.Check
	// Differing is the check a recorded change would cite, and Replacement the one
	// whose page may become the saved copy, while the alert is open. Nil for none.
	Differing   *watch.Check
	Replacement *watch.Check
	// CopyReplaced reports whether closing it replaced the saved copy.
	CopyReplaced bool
}

// Alerts lists the pack's alerts, the open ones first, each kind newest first.
func (s *SourceWatchService) Alerts(ctx context.Context, limit int) ([]AlertView, error) {
	if _, err := requireRoleOrSystem(ctx, regChangeReaders...); err != nil {
		return nil, err
	}
	if len(s.list.Sources) == 0 {
		return []AlertView{}, nil
	}
	got, err := s.store.Alerts(ctx, s.list.Pack, limit)
	if err != nil {
		return nil, err
	}
	return s.alertViews(ctx, got...)
}

// Alert reads one alert.
func (s *SourceWatchService) Alert(ctx context.Context, alertID id.WatchAlertID) (AlertView, error) {
	if _, err := requireRoleOrSystem(ctx, regChangeReaders...); err != nil {
		return AlertView{}, err
	}
	a, err := s.store.Alert(ctx, alertID)
	if err != nil {
		return AlertView{}, err
	}
	vs, err := s.alertViews(ctx, a)
	if err != nil {
		return AlertView{}, err
	}
	return vs[0], nil
}

func (s *SourceWatchService) alertViews(ctx context.Context, alerts ...watch.Alert) ([]AlertView, error) {
	var named []id.WatchCheckID
	for _, a := range alerts {
		for _, e := range a.History {
			if !e.Check.IsZero() {
				named = append(named, e.Check)
			}
		}
	}
	checks := map[id.WatchCheckID]watch.Check{}
	if len(named) > 0 {
		var err error
		if checks, err = s.store.ChecksByID(ctx, named); err != nil {
			return nil, err
		}
	}
	// An alert whose check cannot be read is not shown as if it had none.
	for _, c := range named {
		if _, ok := checks[c]; !ok {
			return nil, internal(nil, "An alert names a check that is not recorded.")
		}
	}
	ids := make([]id.WatchAlertID, len(alerts))
	for i, a := range alerts {
		ids[i] = a.ID
	}
	copies := map[id.WatchAlertID]watch.Copy{}
	if len(ids) > 0 {
		var err error
		if copies, err = s.store.CopiesByAlert(ctx, ids); err != nil {
			return nil, err
		}
	}
	out := make([]AlertView, len(alerts))
	for i, a := range alerts {
		out[i] = AlertView{Alert: a, Checks: checks}
		_, out[i].CopyReplaced = copies[a.ID]
		if a.Status != watch.AlertOpen {
			continue
		}
		// A change names the authority and citation, which only the list has.
		if c, ok := a.Differing(checks); ok {
			if _, watched := s.list.Source(a.Source); watched {
				out[i].Differing = &c
			}
		}
		if c, ok := a.Replacement(checks); ok {
			out[i].Replacement = &c
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// closing an alert
// ---------------------------------------------------------------------------

// AlertClosing is what both ways of closing an alert say.
type AlertClosing struct {
	// Version is the alert's version the person read.
	Version int
	// ReplaceCopy makes the last page read the saved copy.
	ReplaceCopy bool
}

// AlertChangeInput is the change a person records from an alert: what the alert
// does not know. Nothing is filled in for them.
type AlertChangeInput struct {
	AlertClosing
	IntakeKey       string
	Kind            regchange.Kind
	Title           string
	Summary         string
	Edition         string
	PublishedOn     time.Time
	EffectiveFrom   time.Time
	ServiceFamilies []string
	TaxTypes        []string
}

// RecordAlertChange records a regulatory change from an open alert and closes the
// alert with it, both or neither. The change is the regulatory change service's,
// under its rules: detected by MONITOR, with the alert as its reference and the
// digest of the last page that differs. closed is false when the same request had
// already closed the alert.
func (s *SourceWatchService) RecordAlertChange(ctx context.Context, alertID id.WatchAlertID, in AlertChangeInput) (AlertView, bool, error) {
	if _, err := requirePerson(ctx, regChangeRecorders...); err != nil {
		return AlertView{}, false, err
	}
	return s.closeAlert(ctx, alertID, in.AlertClosing, func(ctx context.Context, v AlertView) (watch.AlertEvent, error) {
		page, ok := v.Alert.Differing(v.Checks)
		if !ok {
			return watch.AlertEvent{}, errs.Invalid("alertId", errs.ReasonInvalidValue,
				"No check in this alert read a page that differs from the saved copy, so there is no change to record. Nothing was recorded.")
		}
		src, err := s.source(v.Source)
		if err != nil {
			return watch.AlertEvent{}, err
		}
		found := firstSeen(v, page.PageSHA256)
		if in.PublishedOn.After(found) {
			return watch.AlertEvent{}, errs.Invalid("publishedOn", errs.ReasonInvalidValue, "The page was read on "+
				found.Format(time.DateOnly)+", so what it shows was not published after that day. Nothing was recorded.")
		}
		c, err := s.changes.newChange(ctx, ChangeInput{
			IntakeKey: in.IntakeKey, Jurisdiction: src.Jurisdiction, Kind: in.Kind, Title: in.Title, Summary: in.Summary,
			Source: regchange.Source{Authority: src.Authority, Citation: src.Citation, URL: page.URL, Edition: in.Edition,
				DocumentSHA256: page.PageSHA256},
			PublishedOn: in.PublishedOn, EffectiveFrom: in.EffectiveFrom, DiscoveredAt: found,
			DetectedBy: regchange.DetectedByMonitor, MonitorRef: v.ID.String(),
			ServiceFamilies: in.ServiceFamilies, TaxTypes: in.TaxTypes,
		})
		if err != nil {
			return watch.AlertEvent{}, err
		}
		recorded, _, err := s.changes.record(ctx, c)
		return watch.AlertEvent{Kind: watch.AlertRecorded, Change: recorded.ID}, err
	})
}

// firstSeen is when the alert's checks first met a page.
func firstSeen(v AlertView, sha256 string) time.Time {
	for _, e := range v.History {
		if c := v.Checks[e.Check]; c.PageSHA256 == sha256 {
			return c.CheckedAt
		}
	}
	return time.Time{}
}

// DismissAlert closes an open alert with a reason and no change. closed is false
// when the same request had already closed it.
func (s *SourceWatchService) DismissAlert(ctx context.Context, alertID id.WatchAlertID, reason string, in AlertClosing) (AlertView, bool, error) {
	if _, err := requirePerson(ctx, regChangeSpecialists...); err != nil {
		return AlertView{}, false, err
	}
	reason, err := reasonGiven(reason, "An alert is dismissed with a reason.")
	if err != nil {
		return AlertView{}, false, err
	}
	return s.closeAlert(ctx, alertID, in, func(context.Context, AlertView) (watch.AlertEvent, error) {
		return watch.AlertEvent{Kind: watch.AlertDismissal, Reason: reason}, nil
	})
}

// closeAlert closes an alert with the event closing gives, and replaces the saved
// copy when asked, in one transaction: a failure anywhere records nothing.
//
// A retry finds the alert closed. It is the same request when the same person
// closed it at the version named, in the same way, and then the closed alert is
// returned; anything else is refused.
func (s *SourceWatchService) closeAlert(ctx context.Context, alertID id.WatchAlertID, in AlertClosing,
	closing func(context.Context, AlertView) (watch.AlertEvent, error)) (AlertView, bool, error) {
	sc, err := requirePerson(ctx, regChangeRecorders...)
	if err != nil {
		return AlertView{}, false, err
	}
	var closed bool
	err = s.inTx(ctx, func(ctx context.Context) error {
		a, err := s.store.Alert(ctx, alertID)
		if err != nil {
			return err
		}
		// No check of the source can be added while it is decided on.
		if err := s.store.Lock(ctx, "source/"+a.Pack+"/"+a.Source); err != nil {
			return err
		}
		v, err := s.Alert(ctx, alertID)
		if err != nil {
			return err
		}
		last, isClosed := v.Closing()
		if isClosed && (last.By != sc.Subject() || last.Seq != in.Version+1) {
			return errs.New(errs.CategoryConflict, registration.ReasonVersionConflict, "This alert is already closed. Nothing was recorded.")
		}
		if !isClosed && v.Version() != in.Version {
			return errs.New(errs.CategoryConflict, registration.ReasonVersionConflict,
				"A check came in after you read this alert. Nothing was recorded. Read the alert again before you close it.")
		}
		e, err := closing(ctx, v)
		if err != nil {
			return err
		}
		if isClosed {
			if e.Kind != last.Kind || e.Change != last.Change || e.Reason != last.Reason || in.ReplaceCopy != v.CopyReplaced {
				return errs.New(errs.CategoryConflict, registration.ReasonVersionConflict, "This alert is already closed in another way. Nothing was recorded.")
			}
			return nil
		}
		e.Seq, e.At, e.By = v.Version()+1, s.now(), sc.Subject()
		if err := s.store.AppendAlertEvent(ctx, a.ID, e); err != nil {
			return err
		}
		closed = true
		if !in.ReplaceCopy {
			return nil
		}
		return s.replaceCopy(ctx, v, e)
	})
	if err != nil {
		return AlertView{}, false, err
	}
	v, err := s.Alert(ctx, alertID)
	return v, closed, err
}

func (s *SourceWatchService) replaceCopy(ctx context.Context, v AlertView, closed watch.AlertEvent) error {
	page, ok := v.Alert.Replacement(v.Checks)
	saved, _, has, err := s.store.Copy(ctx, v.Pack, v.Source)
	if err != nil {
		return err
	}
	if !ok || !has || page.PageSHA256 == saved.SHA256 {
		return errs.Invalid("replaceSavedCopy", errs.ReasonInvalidValue,
			"The last page that was read does not differ from the saved copy, so there is nothing to replace it with. Nothing was recorded.")
	}
	return s.store.SaveCopy(ctx, watch.Copy{Pack: v.Pack, Source: v.Source, Seq: saved.Seq + 1, SHA256: page.PageSHA256,
		Alert: v.ID, SavedAt: closed.At, SavedBy: closed.By})
}
