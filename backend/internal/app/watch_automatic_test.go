package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// fakeSite serves the New York page, and says the others are not there unless
// told otherwise.
type fakeSite struct {
	ny    watch.Reading
	reads []string
	// during runs while the New York page is being read.
	during func()
	// down is why the whole site does not answer, nil when it does.
	down error
}

func (f *fakeSite) Reachable(context.Context) error { return f.down }

func (f *fakeSite) Read(_ context.Context, source string, _ watch.Format) watch.Reading {
	f.reads = append(f.reads, source)
	if source != watchedNY {
		return watch.Reading{Status: 404}
	}
	if f.during != nil {
		f.during()
	}
	return f.ny
}

type oneTenant struct {
	port.TenantRepository
	t   identity.Tenant
	err error
}

func (o oneTenant) ByID(context.Context, id.TenantID) (identity.Tenant, error) { return o.t, o.err }

type autoBench struct {
	*watchBench
	site   *fakeSite
	tenant identity.Tenant
	poll   time.Duration
}

func newAutoBench(t *testing.T, page []byte) *autoBench {
	b := &autoBench{watchBench: newWatchBench(t), poll: time.Minute, site: &fakeSite{ny: watch.Reading{Status: 200, Body: page}}}
	b.ctx = b.as(security.RoleAnalyst)
	sc, _ := security.From(b.ctx)
	b.tenant = identity.Tenant{ID: sc.Tenant(), Status: identity.TenantActive, HomeCell: "here"}
	b.svc.WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}, Poll: b.poll})
	return b
}

func (b *autoBench) work() app.WatchPass {
	b.t.Helper()
	pass, err := app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here").Work(context.Background())
	if err != nil {
		b.t.Fatal(err)
	}
	return pass
}

// nyChecks are the New York source's checks, newest first.
func (b *autoBench) nyChecks() []watch.Check {
	b.t.Helper()
	got, err := b.svc.Checks(b.ctx, watchedNY, 0)
	if err != nil {
		b.t.Fatal(err)
	}
	return got
}

func TestTheCellChecksOnScheduleAsAPersonWould(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	b := newAutoBench(t, page)
	if pass := b.work(); pass[watch.FirstCopy] != 1 || pass[watch.Removed] != 2 {
		t.Fatalf("first pass = %v", pass)
	}
	first := b.nyChecks()[0]
	if !first.CheckedBy.IsZero() || !strings.HasPrefix(first.IntakeKey, "automatic/") || !b.store.copies[watchedNY][0].SavedBy.IsZero() {
		t.Fatalf("the first check = %+v", first)
	}
	next := b.ny().NextCheck
	if want := first.CheckedAt.Add(7*24*time.Hour - 2*b.poll); !next.Equal(want) {
		t.Fatalf("next check at %v, want %v", next, want)
	}
	// Nothing is read before it is due.
	b.site.reads, b.clock.t = nil, next.Add(-time.Second)
	b.work()
	if slices.Contains(b.site.reads, watchedNY) {
		t.Fatal("the source was read before it was due")
	}
	// The law changes, and the next check raises an alert nobody is named on.
	b.site.ny.Body, b.clock.t = b.changedPage(), next
	if pass := b.work(); pass[watch.PossibleChange] != 1 {
		t.Fatalf("after the change = %v", pass)
	}
	s := b.ny()
	if s.OpenAlert.IsZero() || s.Overdue || s.State != watch.Healthy {
		t.Fatalf("the source = %+v", s)
	}
	a, err := b.svc.Alert(b.ctx, s.OpenAlert)
	if err != nil || !a.History[0].By.IsZero() || a.Differing == nil || !strings.Contains(a.Differing.New, "3.1%") {
		t.Fatalf("alert = %+v, %v", a, err)
	}
	// A person closes it as any other.
	if v, _, err := b.svc.RecordAlertChange(b.ctx, a.ID, b.rateChange(1, true)); err != nil || v.Status != watch.AlertChangeRecorded {
		t.Fatalf("closed = %+v, %v", v.Status, err)
	}
	b.clock.t = b.ny().NextCheck
	if pass := b.work(); pass[watch.Unchanged] != 1 {
		t.Fatalf("after closing = %v", pass)
	}
}

// Whatever goes wrong with the site, the check says it failed, an alert is raised
// and the last good check stays where it was.
func TestAnAutomaticCheckThatFailsIsNeverNoChange(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	for name, bad := range map[string]watch.Reading{
		"a problem":                   {Problem: "the website was too slow to answer"},
		"a problem with a good page":  {Problem: "the page stopped before its end", Status: 200, Body: page},
		"a redirect status":           {Status: 302, Body: page},
		"nothing at all":              {},
		"an empty page":               {Status: 200},
		"a page that is too large":    {Status: 200, Body: append(slices.Clone(page), make([]byte, app.WatchPageLimit)...)},
		"a page that is not a sample": {Status: 200, Body: []byte(strings.Replace(string(page), "Written by Zoiko", "Written", 1))},
		"a sign-in page":              {Status: 200, Body: samplePage(t, "sign-in.sample.html")},
	} {
		t.Run(name, func(t *testing.T) {
			b := newAutoBench(t, page)
			b.work()
			good := b.nyChecks()[0].CheckedAt
			b.site.ny, b.clock.t = bad, b.ny().NextCheck
			b.work()
			c, s := b.nyChecks()[0], b.ny()
			if c.Outcome != watch.CheckFailed || c.Reason == "" || s.OpenAlert.IsZero() || s.State != watch.Degraded ||
				!s.History.LastGoodAt.Equal(good) || len(b.store.copies[watchedNY]) != 1 {
				t.Fatalf("check %s (%s), source %+v", c.Outcome, c.Reason, s)
			}
			// It is tried again after a while, not at once, and is overdue once
			// the limit passes with no good check.
			if want := c.CheckedAt.Add(24 * time.Hour); !s.NextCheck.Equal(want) {
				t.Errorf("tried again at %v, want %v", s.NextCheck, want)
			}
			b.clock.t = good.Add(7*24*time.Hour + time.Second)
			if !b.ny().Overdue {
				t.Error("a source that keeps failing is not overdue")
			}
		})
	}
}

func TestTheCellReadsNothingItWasNotAskedTo(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	for name, change := range map[string]func(*autoBench){
		"off":                          func(b *autoBench) { b.svc.WithAutomatic(app.AutomaticWatch{}) },
		"a tenant that is suspended":   func(b *autoBench) { b.tenant.Status = identity.TenantSuspended },
		"a tenant of another cell":     func(b *autoBench) { b.tenant.HomeCell = "there" },
		"another server is reading it": func(b *autoBench) { b.store.busy = true },
	} {
		b := newAutoBench(t, page)
		change(b)
		if pass := b.work(); len(pass) != 0 || len(b.site.reads) != 0 || len(b.store.checks) != 0 {
			t.Errorf("%s: %v, read %v", name, pass, b.site.reads)
		}
	}
	b := newAutoBench(t, page)
	b.svc.WithAutomatic(app.AutomaticWatch{})
	if v, err := b.svc.Sources(b.ctx); err != nil || v.Automatic || !v.Sources[0].NextCheck.IsZero() || !v.Sources[0].Overdue {
		t.Errorf("off: %+v, %v", v, err)
	}
	broken := errors.New("no database")
	if _, err := app.NewSourceWatcher(b.svc.WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}}),
		oneTenant{err: broken}, b.site, "here").Work(context.Background()); !errors.Is(err, broken) {
		t.Errorf("a tenant that cannot be read: %v", err)
	}
}

// A person who checks or pauses the source while the cell reads it comes first,
// and what the cell read is not recorded over it.
func TestAPersonComesBeforeACheckUnderWay(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	b := newAutoBench(t, page)
	b.site.during = func() { b.look(app.FoundFailure, nil) }
	b.work()
	if got := b.nyChecks(); len(got) != 1 || got[0].CheckedBy.IsZero() || got[0].Outcome != watch.CheckFailed {
		t.Fatalf("checks = %+v", got)
	}
	b = newAutoBench(t, page)
	b.site.during = func() {
		if _, _, err := b.svc.Suspend(b.ctx, watchedNY, app.SuspensionInput{Suspended: true, Reason: "moving"}); err != nil {
			t.Error(err)
		}
	}
	b.work()
	if got := b.nyChecks(); len(got) != 0 {
		t.Fatalf("a paused source was checked: %+v", got)
	}
}

// A trial looks at every source each few minutes and records only what is new, so
// that leaving it on does not fill the database. The limits stay the list's own.
func TestATrialRecordsOnlyWhatIsNew(t *testing.T) {
	page := samplePage(t, "ny-186-e.sample.html")
	b := newAutoBench(t, page)
	b.svc.WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}, Poll: 10 * time.Second, TrialEvery: time.Minute})
	w := app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here")
	// minutes lets the trial run, and returns what it recorded.
	minutes := func(n int) app.WatchPass {
		t.Helper()
		all := app.WatchPass{}
		for range n * 6 {
			b.clock.t = b.clock.t.Add(10 * time.Second)
			pass, err := w.Work(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for o, n := range pass {
				all[o] += n
			}
		}
		return all
	}
	recorded := func(what string, got app.WatchPass, want watch.Outcome) {
		t.Helper()
		if len(got) != 1 || got[want] != 1 {
			t.Fatalf("%s: recorded %v, want one %s", what, got, want)
		}
	}
	if got := minutes(1); got[watch.FirstCopy] != 1 || got[watch.Removed] != 2 || len(b.store.checks) != 3 {
		t.Fatalf("first = %v", got)
	}
	first := b.nyChecks()[0].CheckedAt
	b.site.reads = nil
	if got := minutes(60); len(got) != 0 {
		t.Fatalf("an hour with nothing new recorded %v", got)
	}
	if n := len(b.site.reads); n != 3*60 {
		t.Errorf("the site was asked %d times in an hour, want 180", n)
	}

	b.site.ny.Body = b.changedPage()
	recorded("a change", minutes(60), watch.PossibleChange)
	b.site.ny = watch.Reading{Problem: "the website did not answer"}
	recorded("a failure", minutes(60), watch.CheckFailed)
	if s := b.ny(); s.State != watch.Degraded || s.OpenAlert.IsZero() {
		t.Errorf("after a failure: %s, alert %v", s.State, s.OpenAlert)
	}
	b.site.ny = watch.Reading{Status: 200, Body: page}
	recorded("back as it was", minutes(60), watch.Unchanged)
	a, err := b.svc.Alert(b.ctx, b.ny().OpenAlert)
	if err != nil || len(a.History) != 3 {
		t.Fatalf("the alert has %d checks, %v", len(a.History), err)
	}

	// The whole site is down. That says nothing about any source, and is not
	// recorded against all of them.
	b.site.down = errors.New("connection refused")
	for range 100 {
		b.clock.t = b.clock.t.Add(time.Minute)
		if pass, err := w.Work(context.Background()); !errors.Is(err, b.site.down) || len(pass) != 0 {
			t.Fatalf("site down: %v, %v", pass, err)
		}
	}
	b.site.down = nil
	if pass, err := w.Work(context.Background()); err != nil || len(pass) != 0 {
		t.Fatalf("site back: %v, %v", pass, err)
	}

	// The limits are the list's own, and a source that is due is recorded even
	// when nothing is new: that is what says it was read in time.
	s := b.ny()
	if want := s.History.LastCheckAt.Add(7*24*time.Hour - 20*time.Second); !s.NextCheck.Equal(want) || s.State != watch.Healthy || !s.History.LastGoodAt.After(first) {
		t.Fatalf("next %v, want %v, state %s", s.NextCheck, want, s.State)
	}
	b.clock.t = s.NextCheck
	if pass, err := w.Work(context.Background()); err != nil || pass[watch.Unchanged] != 1 {
		t.Fatalf("when due = %v, %v", pass, err)
	}

	// A paused source is not looked at.
	if _, _, err := b.svc.Suspend(b.ctx, watchedNY, app.SuspensionInput{Suspended: true, Reason: "moving"}); err != nil {
		t.Fatal(err)
	}
	b.site.reads = nil
	minutes(5)
	if slices.Contains(b.site.reads, watchedNY) || len(b.site.reads) == 0 {
		t.Errorf("read while paused: %v", b.site.reads)
	}
	if v, err := b.svc.Sources(b.as(security.RoleAnalyst)); err != nil || v.Automatic || v.TrialEvery != 0 {
		t.Errorf("another tenant: %+v, %v", v, err)
	}
}

// Every source is asked for as the kind of file it is.
func TestEverySourceOfTheListIsReadAsItsKind(t *testing.T) {
	b := newAutoBench(t, nil)
	list := wholeWatchList(t)
	site := kindSite{}
	svc := app.NewSourceWatchService(list, b.store, b.changes, noTx{}, b.clock, &idgen.Sequential{}).
		WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}, Poll: time.Minute})
	if pass, err := app.NewSourceWatcher(svc, oneTenant{t: b.tenant}, site, "here").Work(context.Background()); err != nil || pass[watch.Removed] != len(list.Sources) {
		t.Fatalf("%v, %v", pass, err)
	}
	for _, s := range list.Sources {
		if site[s.ID] != s.Format {
			t.Errorf("%s was read as %q", s.ID, site[s.ID])
		}
	}
}

// While the website does not answer at all, the list says since when, and stops
// saying so once it answers, even if nothing is due then.
func TestTheListSaysWhenTheWebsiteDoesNotAnswer(t *testing.T) {
	b := newAutoBench(t, samplePage(t, "ny-186-e.sample.html"))
	w := app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here")
	since := func() time.Time {
		t.Helper()
		v, err := b.svc.Sources(b.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v.UnreachableSince
	}
	b.site.down = errors.New("connection refused")
	began := b.clock.t
	for range 3 {
		if _, err := w.Work(context.Background()); !errors.Is(err, b.site.down) {
			t.Fatalf("site down: %v", err)
		}
		if got := since(); !got.Equal(began) {
			t.Fatalf("unreachable since %v, want %v", got, began)
		}
		b.clock.t = b.clock.t.Add(time.Minute)
	}
	// Someone the cell does not check for is told nothing about it.
	if v, err := b.svc.Sources(b.as(security.RoleAnalyst)); err != nil || !v.UnreachableSince.IsZero() {
		t.Errorf("another tenant: %v, %v", v.UnreachableSince, err)
	}
	// The cell stopping is not the website failing.
	b.site.down = nil
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if _, err := w.Work(stopped); !errors.Is(err, context.Canceled) || !since().Equal(began) {
		t.Errorf("while stopping: %v, since %v", err, since())
	}
	for _, src := range []string{watchedNY, "us-fl-stat-203-01", "us-ca-reg-1585"} {
		if _, _, err := b.svc.Suspend(b.ctx, src, app.SuspensionInput{Suspended: true, Reason: "moving"}); err != nil {
			t.Fatal(err)
		}
	}
	if pass, err := w.Work(context.Background()); err != nil || len(pass) != 0 || !since().IsZero() {
		t.Errorf("site back = %v, %v, since %v", pass, err, since())
	}
}

type kindSite map[string]watch.Format

func (kindSite) Reachable(context.Context) error { return nil }

func (k kindSite) Read(_ context.Context, source string, format watch.Format) watch.Reading {
	k[source] = format
	return watch.Reading{Status: 404}
}

func TestPausingASource(t *testing.T) {
	b := newAutoBench(t, samplePage(t, "ny-186-e.sample.html"))
	b.work()
	set := func(ctx context.Context, suspended bool, version int, reason string) (app.WatchedSource, bool, error) {
		return b.svc.Suspend(ctx, watchedNY, app.SuspensionInput{Suspended: suspended, Reason: reason, Version: version})
	}
	for _, role := range []security.Role{security.RoleOperator, security.RoleAuditor, security.RoleAdmin} {
		if _, _, err := set(b.as(role), true, 0, "x"); errs.ReasonOf(err) != errs.ReasonForbidden {
			t.Errorf("%s may pause: %v", role, err)
		}
	}
	if _, _, err := set(security.Into(context.Background(), security.System(b.tenant.ID)), true, 0, "x"); errs.CategoryOf(err) != errs.CategoryPolicy {
		t.Errorf("the cell may pause: %v", err)
	}
	for _, reason := range []string{"", "  ", strings.Repeat("x", 2001)} {
		if _, _, err := set(b.ctx, true, 0, reason); errs.CategoryOf(err) != errs.CategoryValidation {
			t.Errorf("reason of %d characters: %v", len(reason), err)
		}
	}
	if _, _, err := set(b.ctx, false, 0, "x"); errs.CategoryOf(err) != errs.CategoryConflict {
		t.Errorf("a source in use was resumed: %v", err)
	}
	if _, _, err := b.svc.Suspend(b.ctx, "none", app.SuspensionInput{Suspended: true, Reason: "x"}); errs.CategoryOf(err) != errs.CategoryNotFound {
		t.Errorf("no such source: %v", err)
	}
	if len(b.store.pauses) != 0 {
		t.Fatalf("a refusal was recorded: %+v", b.store.pauses)
	}

	s, changed, err := set(b.ctx, true, 0, " moving ")
	if err != nil || !changed || s.State != watch.Suspended || s.Overdue || !s.NextCheck.IsZero() || s.History.Suspension.Reason != "moving" {
		t.Fatalf("paused = %+v, %v, %v", s, changed, err)
	}
	if _, changed, err := set(b.ctx, true, 0, "moving"); err != nil || changed {
		t.Errorf("the same request again: %v, %v", changed, err)
	}
	if _, _, err := set(b.as(security.RoleAnalyst), true, 0, "moving"); errs.CategoryOf(err) != errs.CategoryConflict {
		t.Errorf("a second person pausing it: %v", err)
	}
	b.clock.t = b.clock.t.AddDate(0, 0, 30)
	b.site.reads = nil
	b.work()
	if slices.Contains(b.site.reads, watchedNY) {
		t.Error("a paused source was read")
	}
	if s, _, err = set(b.ctx, false, 1, "back"); err != nil || s.State != watch.Stale || !s.Overdue {
		t.Fatalf("resumed = %+v, %v", s, err)
	}
	// A retry of the first pause, sent after the source was resumed, does not
	// pause it again.
	if _, _, err := set(b.ctx, true, 0, "moving"); errs.CategoryOf(err) != errs.CategoryConflict {
		t.Errorf("an old pause: %v", err)
	}
	if b.work(); !slices.Contains(b.site.reads, watchedNY) || b.nyChecks()[0].Outcome != watch.Unchanged {
		t.Error("a resumed source was not read")
	}
}

func TestAPersonCannotPassACheckOffAsTheSystems(t *testing.T) {
	b := newWatchBench(t)
	_, _, err := b.svc.RecordCheck(b.ctx, app.CheckInput{IntakeKey: "automatic/" + uuid.NewString(), Source: watchedNY, Found: app.FoundNothing})
	if errs.CategoryOf(err) != errs.CategoryValidation || len(b.store.checks) != 0 {
		t.Errorf("err = %v, %d checks", err, len(b.store.checks))
	}
}
