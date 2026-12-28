package app_test

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

// watchList is the first three sources of the watch list, which are web pages.
func watchList(t *testing.T) watch.List {
	t.Helper()
	l := wholeWatchList(t)
	l.Sources = l.Sources[:3]
	return l
}

func wholeWatchList(t *testing.T) watch.List {
	t.Helper()
	raw, err := os.ReadFile("../../../content/watch/global-telecom.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := watch.ParseList(raw)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// fixedHistories answers Histories and nothing else.
type fixedHistories struct {
	port.SourceWatchRepository
	of  map[string]watch.History
	err error
}

func (f fixedHistories) OpenAlerts(context.Context, string) ([]watch.Alert, error) { return nil, f.err }

func (f fixedHistories) Histories(context.Context, string, map[string]string) (map[string]watch.History, error) {
	return f.of, f.err
}

func TestSourcesShowTheirStateAndThatTheListIsAPlaceholder(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	store := fixedHistories{of: map[string]watch.History{
		"us-ny-tax-186-e":   {LastCheckAt: now, LastOutcome: watch.Unchanged, LastGoodAt: now},
		"us-fl-stat-203-01": {LastCheckAt: now, LastOutcome: watch.CheckFailed, LastGoodAt: now.AddDate(0, 0, -2)},
	}}
	svc := app.NewSourceWatchService(watchList(t), store, nil, noTx{}, &settableClock{t: now}, &idgen.Sequential{})
	as := func(roles ...security.Role) context.Context {
		return security.Into(context.Background(), security.New(id.NewTenantID(uuid.New()), id.NewUserID(uuid.New()),
			id.NewSessionID(uuid.New()), roles, now))
	}
	v, err := svc.Sources(as(security.RoleAuditor))
	if err != nil {
		t.Fatal(err)
	}
	if v.Approved || v.Note == "" {
		t.Error("the view does not say the list is a placeholder")
	}
	want := map[string]watch.State{"us-ny-tax-186-e": watch.Healthy, "us-fl-stat-203-01": watch.Degraded, "us-ca-reg-1585": watch.Unknown}
	if len(v.Sources) != len(want) {
		t.Fatalf("%d sources", len(v.Sources))
	}
	for _, s := range v.Sources {
		if s.State != want[s.ID] {
			t.Errorf("%s = %s, want %s", s.ID, s.State, want[s.ID])
		}
	}
	if _, err := svc.Sources(as(security.RoleAdmin)); errs.CategoryOf(err) != errs.CategoryPolicy {
		t.Errorf("an ADMIN with no fiscal role read the sources: %v", err)
	}

	// A store that cannot be read is an error, never a list of healthy sources.
	down := errs.New(errs.CategoryUnavailable, errs.ReasonDatabaseUnavailable, "down")
	if v, err := app.NewSourceWatchService(watchList(t), fixedHistories{err: down}, nil, noTx{}, &settableClock{t: now}, &idgen.Sequential{}).
		Sources(as(security.RoleAnalyst)); err == nil || len(v.Sources) != 0 {
		t.Errorf("sources = %v, err = %v", v.Sources, err)
	}
	// A cell with no list watches nothing, and says so by listing nothing.
	if v, err := app.NewSourceWatchService(watch.List{}, nil, nil, noTx{}, &settableClock{t: now}, &idgen.Sequential{}).Sources(as(security.RoleAnalyst)); err != nil || len(v.Sources) != 0 {
		t.Errorf("sources = %v, err = %v", v.Sources, err)
	}
}

// memWatch is the source watch tables in memory.
type memWatch struct {
	port.SourceWatchRepository
	checks []watch.Check
	copies map[string][]watch.Copy
	pages  map[string][]byte
	alerts []watch.Alert
	pauses []watch.Suspension
	// busy is a source another server is reading.
	busy bool
}

func newMemWatch() *memWatch {
	return &memWatch{copies: map[string][]watch.Copy{}, pages: map[string][]byte{}}
}

func (m *memWatch) Lock(context.Context, string) error { return nil }

func (m *memWatch) TryLock(context.Context, string) (bool, error) { return !m.busy, nil }

func (m *memWatch) Suspensions(_ context.Context, _, source string) ([]watch.Suspension, error) {
	return slices.DeleteFunc(slices.Clone(m.pauses), func(s watch.Suspension) bool { return s.Source != source }), nil
}

func (m *memWatch) AppendSuspension(_ context.Context, s watch.Suspension) error {
	m.pauses = append(m.pauses, s)
	return nil
}

func (m *memWatch) Histories(_ context.Context, _ string, urls map[string]string) (map[string]watch.History, error) {
	out := map[string]watch.History{}
	for _, c := range m.checks {
		if urls[c.Source] != c.URL {
			continue
		}
		h := out[c.Source]
		h.LastCheckAt, h.LastOutcome = c.CheckedAt, c.Outcome
		if c.Outcome.Good() {
			h.LastGoodAt = c.CheckedAt
		}
		out[c.Source] = h
	}
	for _, s := range m.pauses {
		h := out[s.Source]
		h.Suspension = s
		out[s.Source] = h
	}
	return out, nil
}

func (m *memWatch) SaveCheck(_ context.Context, c watch.Check, page []byte) error {
	m.checks = append(m.checks, c)
	if c.Outcome.KeepsPage() {
		m.pages[c.PageSHA256] = page
	} else if len(page) > 0 {
		panic("a page was kept that should not be")
	}
	return nil
}

func (m *memWatch) CheckByIntakeKey(_ context.Context, key string) (watch.Check, bool, error) {
	i := slices.IndexFunc(m.checks, func(c watch.Check) bool { return c.IntakeKey == key })
	if i < 0 {
		return watch.Check{}, false, nil
	}
	return m.checks[i], true, nil
}

func (m *memWatch) ChecksByID(_ context.Context, ids []id.WatchCheckID) (map[id.WatchCheckID]watch.Check, error) {
	out := map[id.WatchCheckID]watch.Check{}
	for _, c := range m.checks {
		if slices.Contains(ids, c.ID) {
			out[c.ID] = c
		}
	}
	return out, nil
}

func (m *memWatch) Checks(_ context.Context, _, source string, _ int) ([]watch.Check, error) {
	var out []watch.Check
	for _, c := range slices.Backward(m.checks) {
		if c.Source == source {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memWatch) Copy(_ context.Context, _, source string) (watch.Copy, []byte, bool, error) {
	all := m.copies[source]
	if len(all) == 0 {
		return watch.Copy{}, nil, false, nil
	}
	c := all[len(all)-1]
	return c, m.pages[c.SHA256], true, nil
}

func (m *memWatch) SaveCopy(_ context.Context, c watch.Copy) error {
	m.copies[c.Source] = append(m.copies[c.Source], c)
	return nil
}

func (m *memWatch) CopiesByAlert(_ context.Context, ids []id.WatchAlertID) (map[id.WatchAlertID]watch.Copy, error) {
	out := map[id.WatchAlertID]watch.Copy{}
	for _, all := range m.copies {
		for _, c := range all {
			if !c.Alert.IsZero() && slices.Contains(ids, c.Alert) {
				out[c.Alert] = c
			}
		}
	}
	return out, nil
}

func (m *memWatch) CreateAlert(_ context.Context, a watch.Alert, opened watch.AlertEvent) error {
	a, err := watch.FoldAlert(a, []watch.AlertEvent{opened})
	m.alerts = append(m.alerts, a)
	return err
}

func (m *memWatch) AppendAlertEvent(_ context.Context, alertID id.WatchAlertID, e watch.AlertEvent) error {
	for i, a := range m.alerts {
		if a.ID == alertID {
			got, err := watch.FoldAlert(a, append(slices.Clone(a.History), e))
			m.alerts[i] = got
			return err
		}
	}
	return errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "No such source alert.")
}

func (m *memWatch) Alert(_ context.Context, alertID id.WatchAlertID) (watch.Alert, error) {
	for _, a := range m.alerts {
		if a.ID == alertID {
			return a, nil
		}
	}
	return watch.Alert{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "No such source alert.")
}

func (m *memWatch) OpenAlerts(context.Context, string) ([]watch.Alert, error) {
	return slices.DeleteFunc(slices.Clone(m.alerts), func(a watch.Alert) bool { return a.Status != watch.AlertOpen }), nil
}

func (m *memWatch) OpenAlert(ctx context.Context, pack, source string) (watch.Alert, bool, error) {
	open, err := m.OpenAlerts(ctx, pack)
	i := slices.IndexFunc(open, func(a watch.Alert) bool { return a.Source == source })
	if i < 0 {
		return watch.Alert{}, false, err
	}
	return open[i], true, err
}

func (m *memWatch) Alerts(context.Context, string, int) ([]watch.Alert, error) {
	return slices.Clone(m.alerts), nil
}

func samplePage(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../sourcewatch/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type watchBench struct {
	t     *testing.T
	svc   *app.SourceWatchService
	store *memWatch
	clock *settableClock
	ctx   context.Context
	keys  int
	// changes records into regs.
	changes *app.RegulatoryChangeService
	regs    *memRegChanges
}

func newWatchBench(t *testing.T) *watchBench {
	t.Helper()
	b := &watchBench{t: t, store: newMemWatch(), clock: &settableClock{t: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}}
	b.regs = &memRegChanges{}
	b.changes = app.NewRegulatoryChangeService(b.regs, nil, nil, nil, noTx{}, b.clock, &idgen.Sequential{})
	b.svc = app.NewSourceWatchService(watchList(t), b.store, b.changes, noTx{}, b.clock, &idgen.Sequential{})
	b.ctx = b.as(security.RoleOperator)
	return b
}

func (b *watchBench) as(roles ...security.Role) context.Context {
	return security.Into(context.Background(), security.New(id.NewTenantID(uuid.New()), id.NewUserID(uuid.New()),
		id.NewSessionID(uuid.New()), roles, b.clock.t))
}

const watchedNY = "us-ny-tax-186-e"

// look records a check an hour after the last one.
func (b *watchBench) look(found app.Found, page []byte) app.CheckView {
	b.t.Helper()
	b.keys++
	b.clock.t = b.clock.t.Add(time.Hour)
	v, created, err := b.svc.RecordCheck(b.ctx, app.CheckInput{IntakeKey: "k" + strings.Repeat("i", b.keys), Source: watchedNY, Found: found, Page: page})
	if err != nil || !created {
		b.t.Fatalf("record: created = %v, err = %v", created, err)
	}
	return v
}

func (b *watchBench) ny() app.WatchedSource {
	b.t.Helper()
	v, err := b.svc.Sources(b.ctx)
	if err != nil {
		b.t.Fatal(err)
	}
	return v.Sources[0]
}

func TestTheFirstPageIsSavedAndLaterOnesAreComparedWithIt(t *testing.T) {
	b, page := newWatchBench(t), samplePage(t, "ny-186-e.sample.html")
	first := b.look(app.FoundPage, page)
	if first.Outcome != watch.FirstCopy || first.Alert != nil {
		t.Fatalf("first = %s, alert %v", first.Outcome, first.Alert)
	}
	if v := b.look(app.FoundPage, page); v.Outcome != watch.Unchanged || v.Alert != nil {
		t.Fatalf("same page = %s, alert %v", v.Outcome, v.Alert)
	}
	if v := b.look(app.FoundPage, []byte(strings.ReplaceAll(string(page), "\n", "\r\n"))); v.Outcome != watch.LayoutOnly || v.Alert != nil {
		t.Fatalf("same words = %s, alert %v", v.Outcome, v.Alert)
	}

	changed := []byte(strings.Replace(string(page), "2.9%", "3.1%", 1))
	v := b.look(app.FoundPage, changed)
	if v.Outcome != watch.PossibleChange || v.Alert == nil || v.Alert.Status != watch.AlertOpen {
		t.Fatalf("changed page = %s, alert %+v", v.Outcome, v.Alert)
	}
	if !strings.Contains(v.Old, "2.9%") || !strings.Contains(v.New, "3.1%") {
		t.Errorf("shown as %q -> %q", v.Old, v.New)
	}
	if s := b.ny(); s.OpenAlert != v.Alert.ID {
		t.Errorf("the source shows alert %v", s.OpenAlert)
	}

	// The saved copy is still the first page: the same change is found again, and
	// is added to the one open alert.
	again := b.look(app.FoundPage, changed)
	if again.Outcome != watch.PossibleChange || again.Alert == nil || again.Alert.ID != v.Alert.ID || again.Alert.Version() != 2 {
		t.Fatalf("again = %s, alert %+v", again.Outcome, again.Alert)
	}
	// The page going back does not close the alert.
	back := b.look(app.FoundPage, page)
	if back.Outcome != watch.Unchanged || back.Alert == nil || back.Alert.Status != watch.AlertOpen || back.Alert.Version() != 3 {
		t.Fatalf("back = %s, alert %+v", back.Outcome, back.Alert)
	}
	if n := len(b.store.copies[watchedNY]); n != 1 {
		t.Errorf("%d saved copies, want the first only", n)
	}
	if len(b.store.alerts) != 1 {
		t.Errorf("%d alerts, want 1", len(b.store.alerts))
	}
	got, err := b.svc.Alert(b.as(security.RoleAuditor), v.Alert.ID)
	if err != nil || len(got.Checks) != 3 {
		t.Fatalf("alert reads %d checks, %v", len(got.Checks), err)
	}
}

// Whatever goes wrong, a check says so: it raises an alert, saves no copy, and
// the last good check stays where it was.
func TestAFailedCheckIsNeverNoChange(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	for name, tc := range map[string]struct {
		found app.Found
		page  []byte
		want  watch.Outcome
	}{
		"could not be read":                {app.FoundFailure, nil, watch.CheckFailed},
		"not there":                        {app.FoundNothing, nil, watch.Removed},
		"cut off half way":                 {app.FoundPage, page[:len(page)/2], watch.CheckFailed},
		"cut off just before the end":      {app.FoundPage, page[:len(page)-10], watch.CheckFailed},
		"a sign-in page":                   {app.FoundPage, samplePage(t, "sign-in.sample.html"), watch.CheckFailed},
		"another source's page":            {app.FoundPage, samplePage(t, "fl-203-01.sample.html"), watch.CheckFailed},
		"a page with no structure to read": {app.FoundPage, []byte("SAMPLE. Written by Zoiko for testing. 186-e"), watch.CheckFailed},
	} {
		t.Run(name, func(t *testing.T) {
			for _, saved := range []bool{false, true} {
				b := newWatchBench(t)
				var good time.Time
				state := watch.Unknown
				if saved {
					good, state = b.look(app.FoundPage, page).CheckedAt, watch.Degraded
				}
				v := b.look(tc.found, tc.page)
				if v.Outcome != tc.want || v.Reason == "" || v.Alert == nil {
					t.Fatalf("saved copy %v: %s (%q), alert %v", saved, v.Outcome, v.Reason, v.Alert)
				}
				s := b.ny()
				if s.State != state || !s.History.LastGoodAt.Equal(good) || s.History.LastOutcome != tc.want {
					t.Errorf("saved copy %v: state %s, last good %v, last outcome %s", saved, s.State, s.History.LastGoodAt, s.History.LastOutcome)
				}
				if want := map[bool]int{false: 0, true: 1}[saved]; len(b.store.copies[watchedNY]) != want || len(b.store.pages) != want {
					t.Errorf("saved copy %v: %d copies and %d pages", saved, len(b.store.copies[watchedNY]), len(b.store.pages))
				}
			}
		})
	}
}

// Two servers' clocks differ: a failed check made on the one that is behind is
// still the last check, so the source does not go on reading as healthy.
func TestAFailedCheckIsLastEvenWhenTheClockIsBehind(t *testing.T) {
	b := newWatchBench(t)
	good := b.look(app.FoundPage, samplePage(t, "ny-186-e.sample.html"))
	b.clock.t = b.clock.t.Add(-time.Hour - 2*time.Second) // look moves it on an hour
	failed := b.look(app.FoundFailure, nil)
	if !failed.CheckedAt.After(good.CheckedAt) {
		t.Errorf("the failed check is timed %v, before the good one at %v", failed.CheckedAt, good.CheckedAt)
	}
}

func TestAFirstPageAfterAFailureIsSavedAndTheAlertStaysOpen(t *testing.T) {
	b := newWatchBench(t)
	failed := b.look(app.FoundFailure, nil)
	v := b.look(app.FoundPage, samplePage(t, "ny-186-e.sample.html"))
	if v.Outcome != watch.FirstCopy || v.Alert == nil || v.Alert.ID != failed.Alert.ID || v.Alert.Status != watch.AlertOpen {
		t.Fatalf("%s, alert %+v", v.Outcome, v.Alert)
	}
	if s := b.ny(); s.State != watch.Healthy || s.OpenAlert.IsZero() {
		t.Errorf("state %s, open alert %v", s.State, s.OpenAlert)
	}
}

func TestRecordCheckRefusesAndRecordsNothing(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	b := newWatchBench(t)
	real := []byte(strings.ReplaceAll(string(page), "SAMPLE", "Official"))
	big := append(slices.Clone(page), make([]byte, app.WatchPageLimit)...)
	good := app.CheckInput{IntakeKey: "k", Source: watchedNY, Found: app.FoundPage, Page: page}
	with := func(f func(*app.CheckInput)) app.CheckInput { in := good; f(&in); return in }
	for name, tc := range map[string]struct {
		ctx  context.Context
		in   app.CheckInput
		want errs.Category
	}{
		"an auditor":             {b.as(security.RoleAuditor), good, errs.CategoryPolicy},
		"an administrator":       {b.as(security.RoleAdmin), good, errs.CategoryPolicy},
		"nobody":                 {context.Background(), good, errs.CategoryPolicy},
		"no key":                 {b.ctx, with(func(in *app.CheckInput) { in.IntakeKey = " " }), errs.CategoryValidation},
		"an unwatched source":    {b.ctx, with(func(in *app.CheckInput) { in.Source = "us-tx-1" }), errs.CategoryNotFound},
		"an empty page":          {b.ctx, with(func(in *app.CheckInput) { in.Page = nil }), errs.CategoryValidation},
		"a page that is no page": {b.ctx, with(func(in *app.CheckInput) { in.Found = app.FoundNothing }), errs.CategoryValidation},
		"an unknown finding":     {b.ctx, with(func(in *app.CheckInput) { in.Found = "UNCHANGED" }), errs.CategoryValidation},
		"a page not a sample":    {b.ctx, with(func(in *app.CheckInput) { in.Page = real }), errs.CategoryValidation},
		"a page too large":       {b.ctx, with(func(in *app.CheckInput) { in.Page = big }), errs.CategoryValidation},
	} {
		if _, _, err := b.svc.RecordCheck(tc.ctx, tc.in); errs.CategoryOf(err) != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(b.store.checks)+len(b.store.alerts)+len(b.store.pages) != 0 {
		t.Error("a refused check left something behind")
	}
	for name, err := range map[string]error{
		"checks of an unwatched source": func() error { _, err := b.svc.Checks(b.ctx, "us-tx-1", 1); return err }(),
		"checks as an administrator":    func() error { _, err := b.svc.Checks(b.as(security.RoleAdmin), watchedNY, 1); return err }(),
		"alerts as an administrator":    func() error { _, err := b.svc.Alerts(b.as(security.RoleAdmin), 1); return err }(),
		"an alert as an administrator":  func() error { _, err := b.svc.Alert(b.as(security.RoleAdmin), id.WatchAlertID{}); return err }(),
	} {
		if err == nil {
			t.Errorf("%s were read", name)
		}
	}
}

func TestACheckIsRecordedOncePerKey(t *testing.T) {
	b := newWatchBench(t)
	in := app.CheckInput{IntakeKey: "same", Source: watchedNY, Found: app.FoundFailure}
	first, created, err := b.svc.RecordCheck(b.ctx, in)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	second, created, err := b.svc.RecordCheck(b.ctx, in)
	if err != nil || created || second.ID != first.ID || second.Alert == nil || second.Alert.Version() != 1 {
		t.Fatalf("a retry: created %v, %+v, %v", created, second, err)
	}
	in.Found = app.FoundNothing
	if _, _, err := b.svc.RecordCheck(b.ctx, in); errs.CategoryOf(err) != errs.CategoryConflict {
		t.Errorf("a key used for another request: %v", err)
	}
}

func TestAVeryLongDifferenceIsShortenedAndSaysSo(t *testing.T) {
	b, page := newWatchBench(t), string(samplePage(t, "ny-186-e.sample.html"))
	b.look(app.FoundPage, []byte(page))
	v := b.look(app.FoundPage, []byte(strings.Replace(page, "2.9%", strings.Repeat("é", 9000), 1)))
	if n := len([]rune(v.New)); n != 8000 || !strings.HasSuffix(v.New, "(shortened)") {
		t.Errorf("%d characters, ending %q", n, v.New[len(v.New)-20:])
	}
}

// The comparison and the record of it name the outcomes alike, and agree on which
// ones a person has to look at.
func TestOutcomesMeanTheSameInBothPackages(t *testing.T) {
	compared := map[sourcewatch.Outcome]bool{sourcewatch.FirstCopy: true, sourcewatch.Unchanged: true, sourcewatch.LayoutOnly: true,
		sourcewatch.PossibleChange: true, sourcewatch.Removed: true, sourcewatch.CheckFailed: true}
	if len(compared) != len(watch.Outcomes) {
		t.Fatalf("%d outcomes against %d", len(compared), len(watch.Outcomes))
	}
	for o := range maps.Keys(compared) {
		if !slices.Contains(watch.Outcomes, watch.Outcome(o)) || o.NeedsReview() != watch.Outcome(o).RaisesAlert() {
			t.Errorf("%s differs", o)
		}
	}
}

// ---------------------------------------------------------------------------
// closing an alert
// ---------------------------------------------------------------------------

func (b *watchBench) changedPage() []byte {
	return []byte(strings.Replace(string(samplePage(b.t, "ny-186-e.sample.html")), "2.9%", "3.1%", 1))
}

// raise saves a first copy and raises an alert with the changed page.
func (b *watchBench) raise() app.CheckView {
	b.look(app.FoundPage, samplePage(b.t, "ny-186-e.sample.html"))
	return b.look(app.FoundPage, b.changedPage())
}

func (b *watchBench) rateChange(version int, replace bool) app.AlertChangeInput {
	return app.AlertChangeInput{AlertClosing: app.AlertClosing{Version: version, ReplaceCopy: replace}, IntakeKey: "close",
		Kind: regchange.KindRateChange, Title: "SAMPLE rate change", Edition: "SAMPLE-2026-12",
		PublishedOn: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), EffectiveFrom: time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)}
}

func TestAnAlertIsClosedByTheChangeRecordedFromIt(t *testing.T) {
	b := newWatchBench(t)
	raised := b.raise()
	failed := b.look(app.FoundFailure, nil)
	// The failed check after it takes nothing away: the page that was read is
	// still the one to record and to save.
	if a := failed.Alert; a.Differing == nil || a.Differing.ID != raised.ID || a.Replacement == nil || a.Replacement.ID != raised.ID {
		t.Fatalf("after a failed check: differing %v, replacement %v", a.Differing, a.Replacement)
	}
	v, closed, err := b.svc.RecordAlertChange(b.ctx, raised.Alert.ID, b.rateChange(2, true))
	if err != nil || !closed || v.Status != watch.AlertChangeRecorded || !v.CopyReplaced || v.Differing != nil || v.Replacement != nil {
		t.Fatalf("closed = %v, %+v, %v", closed, v, err)
	}
	if len(b.regs.changes) != 1 {
		t.Fatalf("%d changes", len(b.regs.changes))
	}
	src, c := watchList(t).Sources[0], b.regs.changes[0]
	if last, _ := v.Closing(); last.Change != c.ID {
		t.Errorf("the alert names change %v, not %v", last.Change, c.ID)
	}
	if c.DetectedBy != regchange.DetectedByMonitor || c.MonitorRef != raised.Alert.ID.String() || c.Jurisdiction != src.Jurisdiction ||
		c.Source.Authority != src.Authority || c.Source.Citation != src.Citation || c.Source.URL != src.URL ||
		c.Source.DocumentSHA256 != raised.PageSHA256 || c.Source.Edition != "SAMPLE-2026-12" || !c.DiscoveredAt.Equal(raised.CheckedAt) {
		t.Errorf("recorded %+v", c)
	}
	if _, body, _, _ := b.store.Copy(b.ctx, "", watchedNY); string(body) != string(b.changedPage()) {
		t.Error("the saved copy is not the last page that was read")
	}
	// The same request again is the same result; another is refused.
	if again, closed, err := b.svc.RecordAlertChange(b.ctx, raised.Alert.ID, b.rateChange(2, true)); err != nil || closed || again.Version() != 3 {
		t.Errorf("a retry: closed %v, %v", closed, err)
	}
	if _, _, err := b.svc.RecordAlertChange(b.ctx, raised.Alert.ID, b.rateChange(2, false)); errs.CategoryOf(err) != errs.CategoryConflict {
		t.Errorf("a retry that says otherwise about the copy: %v", err)
	}
	if len(b.regs.changes) != 1 || len(b.store.copies[watchedNY]) != 2 {
		t.Errorf("%d changes, %d copies", len(b.regs.changes), len(b.store.copies[watchedNY]))
	}
	// The next check is compared with the new copy.
	if next := b.look(app.FoundPage, b.changedPage()); next.Outcome != watch.Unchanged || next.Alert != nil {
		t.Errorf("next check = %s, alert %v", next.Outcome, next.Alert)
	}
}

func TestDismissingAnAlertLeavesTheCopyUnlessAsked(t *testing.T) {
	for _, replace := range []bool{false, true} {
		b := newWatchBench(t)
		raised := b.raise()
		analyst := b.as(security.RoleAnalyst)
		in := app.AlertClosing{Version: 1, ReplaceCopy: replace}
		v, closed, err := b.svc.DismissAlert(analyst, raised.Alert.ID, "  wording only ", in)
		if err != nil || !closed || v.Status != watch.AlertDismissed || v.CopyReplaced != replace {
			t.Fatalf("replace %v: closed %v, %+v, %v", replace, closed, v, err)
		}
		if last, _ := v.Closing(); last.Reason != "wording only" {
			t.Errorf("reason %q", last.Reason)
		}
		if want := map[bool]int{false: 1, true: 2}[replace]; len(b.store.copies[watchedNY]) != want {
			t.Errorf("replace %v: %d copies", replace, len(b.store.copies[watchedNY]))
		}
		if len(b.regs.changes) != 0 {
			t.Error("a dismissal recorded a change")
		}
		if _, closed, err := b.svc.DismissAlert(analyst, raised.Alert.ID, "wording only", in); err != nil || closed {
			t.Errorf("a retry: closed %v, %v", closed, err)
		}
		for name, err := range map[string]error{
			"another reason": func() error { _, _, err := b.svc.DismissAlert(analyst, raised.Alert.ID, "other", in); return err }(),
			"another person": func() error {
				_, _, err := b.svc.DismissAlert(b.as(security.RoleAnalyst), raised.Alert.ID, "wording only", in)
				return err
			}(),
		} {
			if errs.CategoryOf(err) != errs.CategoryConflict {
				t.Errorf("%s: %v", name, err)
			}
		}
		// Left as it was, the same page raises a new alert.
		if next := b.look(app.FoundPage, b.changedPage()); (next.Alert == nil) != replace {
			t.Errorf("replace %v: next check = %s, alert %v", replace, next.Outcome, next.Alert)
		}
	}
}

// What an alert offers depends on what its checks read, and never on a failed one.
func TestWhatAnAlertOffers(t *testing.T) {
	page := func(b *watchBench) []byte { return samplePage(b.t, "ny-186-e.sample.html") }
	for name, tc := range map[string]struct {
		checks            func(*watchBench) app.CheckView
		differs, replaces bool
	}{
		"only failed": {checks: func(b *watchBench) app.CheckView { return b.look(app.FoundFailure, nil) }},
		"only failed, with a copy": {checks: func(b *watchBench) app.CheckView {
			b.look(app.FoundPage, page(b))
			return b.look(app.FoundNothing, nil)
		}},
		"failed, then a first copy": {checks: func(b *watchBench) app.CheckView {
			b.look(app.FoundFailure, nil)
			return b.look(app.FoundPage, page(b))
		}},
		"changed": {checks: func(b *watchBench) app.CheckView { return b.raise() }, differs: true, replaces: true},
		"changed, then back as it was": {checks: func(b *watchBench) app.CheckView {
			b.raise()
			return b.look(app.FoundPage, page(b))
		}, differs: true},
		"changed, back in another layout, then failed": {checks: func(b *watchBench) app.CheckView {
			b.raise()
			b.look(app.FoundPage, []byte(strings.ReplaceAll(string(page(b)), "\n", "\r\n")))
			return b.look(app.FoundFailure, nil)
		}, differs: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newWatchBench(t)
			a := tc.checks(b).Alert
			if (a.Differing != nil) != tc.differs || (a.Replacement != nil) != tc.replaces {
				t.Fatalf("differing %v, replacement %v", a.Differing, a.Replacement)
			}
			if !tc.differs {
				if _, _, err := b.svc.RecordAlertChange(b.ctx, a.ID, b.rateChange(a.Version(), false)); errs.CategoryOf(err) != errs.CategoryValidation {
					t.Errorf("a change with no page that differs: %v", err)
				}
			}
			copies := len(b.store.copies[watchedNY])
			if !tc.replaces {
				if _, _, err := b.svc.DismissAlert(b.as(security.RoleAnalyst), a.ID, "x", app.AlertClosing{Version: a.Version(), ReplaceCopy: true}); errs.CategoryOf(err) != errs.CategoryValidation {
					t.Errorf("a copy with nothing to replace it: %v", err)
				}
			}
			if len(b.store.copies[watchedNY]) != copies || len(b.regs.changes) != 0 {
				t.Error("a refused closing saved a copy or a change")
			}
		})
	}
}

func TestClosingIsRefused(t *testing.T) {
	b := newWatchBench(t)
	a := b.raise().Alert
	b.look(app.FoundFailure, nil) // a check the person has not read
	analyst := b.as(security.RoleAnalyst)
	record := func(ctx context.Context, f func(*app.AlertChangeInput)) error {
		in := b.rateChange(2, false)
		f(&in)
		_, _, err := b.svc.RecordAlertChange(ctx, a.ID, in)
		return err
	}
	dismiss := func(ctx context.Context, version int, reason string) error {
		_, _, err := b.svc.DismissAlert(ctx, a.ID, reason, app.AlertClosing{Version: version})
		return err
	}
	same := func(*app.AlertChangeInput) {}
	for name, tc := range map[string]struct {
		err  error
		want errs.Category
	}{
		"record on an old version":      {record(b.ctx, func(in *app.AlertChangeInput) { in.Version = 1 }), errs.CategoryConflict},
		"dismiss on an old version":     {dismiss(analyst, 1, "x"), errs.CategoryConflict},
		"record as an auditor":          {record(b.as(security.RoleAuditor), same), errs.CategoryPolicy},
		"dismiss as an operator":        {dismiss(b.ctx, 2, "x"), errs.CategoryPolicy},
		"dismiss as an auditor":         {dismiss(b.as(security.RoleAuditor), 2, "x"), errs.CategoryPolicy},
		"no reason":                     {dismiss(analyst, 2, " \n"), errs.CategoryValidation},
		"too long a reason":             {dismiss(analyst, 2, strings.Repeat("é", 2001)), errs.CategoryValidation},
		"no key":                        {record(b.ctx, func(in *app.AlertChangeInput) { in.IntakeKey = "" }), errs.CategoryValidation},
		"no kind":                       {record(b.ctx, func(in *app.AlertChangeInput) { in.Kind = "" }), errs.CategoryValidation},
		"no title":                      {record(b.ctx, func(in *app.AlertChangeInput) { in.Title = " " }), errs.CategoryValidation},
		"no edition":                    {record(b.ctx, func(in *app.AlertChangeInput) { in.Edition = "" }), errs.CategoryValidation},
		"no publication date":           {record(b.ctx, func(in *app.AlertChangeInput) { in.PublishedOn = time.Time{} }), errs.CategoryValidation},
		"no effective date":             {record(b.ctx, func(in *app.AlertChangeInput) { in.EffectiveFrom = time.Time{} }), errs.CategoryValidation},
		"published after it was read":   {record(b.ctx, func(in *app.AlertChangeInput) { in.PublishedOn = b.clock.t.AddDate(0, 0, 1) }), errs.CategoryValidation},
		"backdated and not retroactive": {record(b.ctx, func(in *app.AlertChangeInput) { in.Kind = regchange.KindBackdatedRule }), errs.CategoryValidation},
		"an alert there is none of": {func() error {
			_, _, err := b.svc.DismissAlert(analyst, id.WatchAlertID{}, "x", app.AlertClosing{Version: 1})
			return err
		}(), errs.CategoryNotFound},
	} {
		if errs.CategoryOf(tc.err) != tc.want {
			t.Errorf("%s: %v", name, tc.err)
		}
	}
	got, err := b.svc.Alert(b.ctx, a.ID)
	if err != nil || got.Status != watch.AlertOpen || got.Version() != 2 || len(b.regs.changes) != 0 || len(b.store.copies[watchedNY]) != 1 {
		t.Errorf("a refusal left something behind: %+v, %d changes, %v", got.Alert, len(b.regs.changes), err)
	}
}

const watchedUtah = "us-ut-code-59-12-103" // a PDF

// A PDF that differs is a possible change with no words shown, and closing the
// alert on it works as for a page.
func TestAPDFSourceIsCheckedAsAFile(t *testing.T) {
	b, file := newWatchBench(t), samplePage(t, "ut-59-12-103.sample.pdf")
	b.svc = app.NewSourceWatchService(wholeWatchList(t), b.store, b.changes, noTx{}, b.clock, &idgen.Sequential{})
	b.ctx = b.as(security.RoleAnalyst)
	check := func(key string, page []byte) app.CheckView {
		t.Helper()
		b.clock.t = b.clock.t.Add(time.Hour)
		v, _, err := b.svc.RecordCheck(b.ctx, app.CheckInput{IntakeKey: key, Source: watchedUtah, Found: app.FoundPage, Page: page})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := check("1", file); v.Outcome != watch.FirstCopy {
		t.Fatalf("first = %s (%s)", v.Outcome, v.Reason)
	}
	if v := check("2", file); v.Outcome != watch.Unchanged || v.Alert != nil {
		t.Fatalf("same = %s (%s)", v.Outcome, v.Reason)
	}
	for key, bad := range map[string][]byte{"cut": file[:len(file)-40], "page": samplePage(t, "ny-186-e.sample.html")} {
		if v := check(key, bad); v.Outcome != watch.CheckFailed || v.Alert == nil {
			t.Fatalf("%s = %s", key, v.Outcome)
		}
	}
	v := check("3", append(slices.Clone(file), '\n'))
	if v.Outcome != watch.PossibleChange || v.Old+v.New != "" || !strings.Contains(v.Reason, "a person must open it") {
		t.Fatalf("changed = %+v", v.Check)
	}
	if done, _, err := b.svc.DismissAlert(b.ctx, v.Alert.ID, "sample", app.AlertClosing{Version: v.Alert.Version(), ReplaceCopy: true}); err != nil || !done.CopyReplaced {
		t.Fatalf("closed = %+v, %v", done.Status, err)
	}
}

// A sample of exactly the largest size is taken, by a person and by the cell.
func TestAPageOfTheLargestSizeIsTaken(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	head, tail, _ := strings.Cut(string(page), "</body>")
	big := []byte(head + strings.Repeat("x", app.WatchPageLimit-len(page)) + "</body>" + tail)
	if len(big) != 2<<20 {
		t.Fatalf("%d bytes", len(big))
	}
	if v := newWatchBench(t).look(app.FoundPage, big); v.Outcome != watch.FirstCopy {
		t.Errorf("by a person: %s (%s)", v.Outcome, v.Reason)
	}
	a := newAutoBench(t, big)
	a.work()
	if c := a.nyChecks()[0]; c.Outcome != watch.FirstCopy {
		t.Errorf("by the cell: %s (%s)", c.Outcome, c.Reason)
	}
}
