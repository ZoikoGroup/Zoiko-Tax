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
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// fakeSite serves the New York page, and says the others are not there unless
// told otherwise.
type fakeSite struct {
	ny    watch.Reading
	reads []string
	// during runs while the New York page is being read.
	during func()
}

func (f *fakeSite) Read(_ context.Context, source string) watch.Reading {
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

func TestATrialScheduleReplacesEveryLimit(t *testing.T) {
	b := newAutoBench(t, samplePage(t, "ny-186-e.sample.html"))
	b.svc.WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}, Poll: 10 * time.Second, TrialEvery: 3 * time.Minute})
	b.work()
	at := b.clock.t
	if s := b.ny(); !s.NextCheck.Equal(at.Add(160*time.Second)) || s.Limit.Every != 7*24*time.Hour {
		t.Fatalf("next %v, limit shown %v", s.NextCheck, s.Limit.Every)
	}
	for after, want := range map[time.Duration]watch.State{3 * time.Minute: watch.Healthy, 4 * time.Minute: watch.Degraded, 7 * time.Minute: watch.Stale} {
		b.clock.t = at.Add(after)
		if s := b.ny(); s.State != want || s.Overdue != (want != watch.Healthy) {
			t.Errorf("after %v: %s, overdue %v", after, s.State, s.Overdue)
		}
	}
	// Another tenant keeps the list's own limits.
	other, err := b.svc.Sources(b.as(security.RoleAnalyst))
	if err != nil || other.Automatic || other.TrialEvery != 0 || !other.Sources[0].NextCheck.IsZero() || other.Sources[0].State != watch.Healthy {
		t.Errorf("another tenant: %+v, %v", other.Sources[0], err)
	}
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
