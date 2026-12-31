package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// officialPage is a page as an official site might serve it: written here, and
// without the mark the samples carry.
func officialPage(t *testing.T) []byte {
	t.Helper()
	return []byte(strings.ReplaceAll(string(samplePage(t, "ny-186-e.sample.html")), "SAMPLE. Written by Zoiko for testing.", ""))
}

func newOfficialBench(t *testing.T) *autoBench {
	b := newAutoBench(t, officialPage(t))
	b.official(true)
	return b
}

func (b *autoBench) official(on bool) {
	b.svc.WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{b.tenant.ID}, Poll: b.poll, Official: on})
}

func (b *autoBench) ready() error {
	return app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here").Ready(context.Background())
}

// An official page goes the way of any other: a first copy, then an alert that
// only a person closes, on the list's own timings.
func TestOfficialPagesOnlyRaiseAlerts(t *testing.T) {
	b := newOfficialBench(t)
	if pass := b.work(); pass[watch.FirstCopy] != 1 || pass[watch.Removed] != 2 {
		t.Fatalf("first pass = %v", pass)
	}
	first := b.nyChecks()[0]
	if want := first.CheckedAt.Add(7*24*time.Hour - 2*b.poll); !b.ny().NextCheck.Equal(want) {
		t.Fatalf("next check at %v, want %v", b.ny().NextCheck, want)
	}
	b.site.reads = nil
	b.clock.t = b.ny().NextCheck.Add(-time.Second)
	if b.work(); slices.Contains(b.site.reads, watchedNY) {
		t.Fatal("the page was read before it was due")
	}
	b.site.ny.Body = []byte(strings.Replace(string(b.site.ny.Body), "2.9%", "3.1%", 1))
	b.clock.t = b.ny().NextCheck
	if pass := b.work(); pass[watch.PossibleChange] != 1 {
		t.Fatalf("after the change = %v", pass)
	}
	// It stays open and the saved copy stays, whatever later checks find.
	for range 3 {
		b.clock.t = b.ny().NextCheck
		b.work()
	}
	a, err := b.svc.Alert(b.ctx, b.ny().OpenAlert)
	if err != nil || a.Status != watch.AlertOpen || len(a.History) != 4 || len(b.store.copies[watchedNY]) != 1 {
		t.Fatalf("alert = %+v, %v, %d copies", a.Status, err, len(b.store.copies[watchedNY]))
	}
	if v, _, err := b.svc.DismissAlert(b.ctx, a.ID, "read by a person", app.AlertClosing{Version: a.Version(), ReplaceCopy: true}); err != nil ||
		!v.CopyReplaced || len(b.store.copies[watchedNY]) != 2 || b.store.copies[watchedNY][1].SavedBy.IsZero() {
		t.Fatalf("closed by a person = %+v, %v", v, err)
	}
	if v, err := b.svc.Sources(b.ctx); err != nil || !v.Automatic || !v.Official || v.TrialEvery != 0 {
		t.Errorf("the list = %+v, %v", v, err)
	}
	if v, err := b.svc.Sources(b.as(security.RoleAnalyst)); err != nil || v.Automatic || v.Official {
		t.Errorf("another tenant's list = %+v, %v", v, err)
	}
}

// What was not read in full is a failed check, never "no change".
func TestAnOfficialPageThatIsNotReadIsAFailedCheck(t *testing.T) {
	good := officialPage(t)
	for name, bad := range map[string]watch.Reading{
		"blocked":        {Problem: "the website refused the system (error 403)"},
		"too large":      {Status: 200, Body: append(slices.Clone(good), make([]byte, app.WatchPageLimit)...)},
		"a captcha page": {Status: 200, Body: []byte("<html><body>Are you a robot? Type the letters.</body></html>")},
		"a sign-in page": {Status: 200, Body: []byte(`<html><body>186-e <input type="password"></body></html>`)},
		"cut off":        {Status: 200, Body: good[:len(good)-20]},
		"a sample page":  {Status: 200, Body: samplePage(t, "ny-186-e.sample.html")},
	} {
		b := newOfficialBench(t)
		b.work()
		b.site.ny, b.clock.t = bad, b.ny().NextCheck
		b.work()
		c, s := b.nyChecks()[0], b.ny()
		if c.Outcome != watch.CheckFailed || c.Reason == "" || s.OpenAlert.IsZero() || s.State != watch.Degraded || len(b.store.copies[watchedNY]) != 1 {
			t.Errorf("%s: %s (%s), source %+v", name, c.Outcome, c.Reason, s)
		}
		// A site in trouble is left alone for a day.
		if want := c.CheckedAt.Add(24 * time.Hour); !s.NextCheck.Equal(want) {
			t.Errorf("%s: tried again at %v, want %v", name, s.NextCheck, want)
		}
	}
}

// Sample pages and official ones never meet: not by upload, not by pointing the
// cell at a tenant that holds the other kind, and not by comparing them.
func TestSamplesAndOfficialPagesDoNotMix(t *testing.T) {
	sample := samplePage(t, "ny-186-e.sample.html")
	upload := func(b *autoBench, key string, page []byte) error {
		_, _, err := b.svc.RecordCheck(b.ctx, app.CheckInput{IntakeKey: key, Source: watchedNY, Found: app.FoundPage, Page: page})
		return err
	}
	b := newOfficialBench(t)
	if err := b.ready(); err != nil {
		t.Fatalf("an empty tenant: %v", err)
	}
	for _, page := range [][]byte{sample, officialPage(t)} {
		if err := upload(b, "k", page); errs.CategoryOf(err) != errs.CategoryValidation || len(b.store.checks) != 0 {
			t.Errorf("a page was uploaded: %v", err)
		}
	}
	if v := b.look(app.FoundNothing, nil); v.Outcome != watch.Removed {
		t.Errorf("a person who found nothing: %s", v.Outcome)
	}
	b.clock.t = b.ny().NextCheck
	b.work()
	if err := b.ready(); err != nil {
		t.Errorf("a tenant with official pages: %v", err)
	}
	// Set back to the test website, the cell does not start with this tenant, and
	// a sample is not compared with what it holds.
	b.official(false)
	if err := b.ready(); err == nil || !strings.Contains(err.Error(), "an official page") {
		t.Errorf("samples over official pages: %v", err)
	}
	b.clock.t = b.clock.t.Add(time.Hour)
	if v := b.look(app.FoundPage, sample); v.Outcome != watch.CheckFailed || !strings.Contains(v.Reason, "not compared") || len(v.Reason) > 200 {
		t.Errorf("a sample beside an official copy: %s, %s", v.Outcome, v.Reason)
	}

	// And the other way round.
	b = newAutoBench(t, sample)
	b.work()
	if err := b.ready(); err != nil {
		t.Errorf("a tenant with samples: %v", err)
	}
	copies := len(b.store.copies[watchedNY])
	b.official(true)
	if err := b.ready(); err == nil || !strings.Contains(err.Error(), "a sample page") {
		t.Errorf("official pages over samples: %v", err)
	}
	b.site.ny.Body, b.clock.t = officialPage(t), b.ny().NextCheck
	b.work()
	if c := b.nyChecks()[0]; c.Outcome != watch.CheckFailed || !strings.Contains(c.Reason, "not compared") || len(b.store.copies[watchedNY]) != copies {
		t.Errorf("an official page beside a sample copy: %s, %s", c.Outcome, c.Reason)
	}
}

// brokenStore reads as usual and records nothing.
type brokenStore struct{ *memWatch }

func (brokenStore) SaveCheck(context.Context, watch.Check, []byte) error {
	return errors.New("disk full")
}

// When what was read cannot be recorded the page stays due, and its site is still
// not asked again on every pass.
func TestAnOfficialSiteIsNotAskedAgainAtOnceWhenRecordingFails(t *testing.T) {
	b := newOfficialBench(t)
	b.svc = app.NewSourceWatchService(watchList(t), brokenStore{b.store}, b.changes, noTx{}, b.clock, &idgen.Sequential{})
	b.official(true)
	w := app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here")
	reads := func(minutes int) int {
		b.site.reads = nil
		for range minutes {
			b.clock.t = b.clock.t.Add(time.Minute)
			_, _ = w.Work(context.Background())
		}
		return len(b.site.reads)
	}
	if n := reads(60); n != 3 {
		t.Errorf("three pages were read %d times in an hour", n)
	}
	if n := reads(12 * 60); n != 3 {
		t.Errorf("three pages were read %d times in the next twelve hours", n)
	}
}

// watchedTx counts the transactions that are open.
type watchedTx struct {
	noTx
	open *int
}

func (w watchedTx) Begin(ctx context.Context) (port.Tx, context.Context, error) {
	*w.open++
	return endingTx{open: w.open, done: new(bool)}, ctx, nil
}

type endingTx struct {
	noTx
	open *int
	done *bool
}

func (e endingTx) end() {
	if !*e.done {
		*e.done = true
		*e.open--
	}
}
func (e endingTx) Commit(context.Context) error   { e.end(); return nil }
func (e endingTx) Rollback(context.Context) error { e.end(); return nil }

// The pauses an official site is due are longer than the database lets a
// transaction wait, so none is open while one is read.
func TestNoTransactionWaitsForAnOfficialSite(t *testing.T) {
	for _, official := range []bool{true, false} {
		page := officialPage(t)
		if !official {
			page = samplePage(t, "ny-186-e.sample.html")
		}
		b, open := newAutoBench(t, page), 0
		b.svc = app.NewSourceWatchService(watchList(t), b.store, b.changes, watchedTx{open: &open}, b.clock, &idgen.Sequential{})
		b.official(official)
		read := false
		b.site.during = func() {
			read = true
			if (open == 0) != official {
				t.Errorf("official %v: %d transactions open while reading", official, open)
			}
		}
		if pass := b.work(); pass[watch.FirstCopy] != 1 || !read || open != 0 {
			t.Errorf("official %v: %v, read %v, %d left open", official, pass, read, open)
		}
	}
}

// A person who acts while an official page is read still comes first, and a cell
// that is stopping records nothing.
func TestAPersonOrAStopComesBeforeAnOfficialRead(t *testing.T) {
	b := newOfficialBench(t)
	b.site.during = func() {
		if _, _, err := b.svc.Suspend(b.ctx, watchedNY, app.SuspensionInput{Suspended: true, Reason: "moving"}); err != nil {
			t.Error(err)
		}
	}
	if b.work(); len(b.nyChecks()) != 0 {
		t.Error("a paused source was checked")
	}
	b = newOfficialBench(t)
	ctx, stop := context.WithCancel(context.Background())
	b.site.during = stop
	b.site.ny = watch.Reading{Problem: "the check was stopped"}
	_, err := app.NewSourceWatcher(b.svc, oneTenant{t: b.tenant}, b.site, "here").Work(ctx)
	if !errors.Is(err, context.Canceled) || len(b.nyChecks()) != 0 {
		t.Errorf("stopping: %v, %d checks", err, len(b.nyChecks()))
	}
}
