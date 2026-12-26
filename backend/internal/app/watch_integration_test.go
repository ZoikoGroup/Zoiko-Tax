//go:build integration

package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// What a tenant's checks found is stored, read back and turned into states
// against PostgreSQL, and is invisible to another tenant.
func TestIntegrationSourceWatchIsStoredPerTenant(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgres.Open(base, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := postgres.NewStore(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tenantAs := func() (context.Context, id.TenantID, id.UserID) {
		tenant, user := id.NewTenantID(uuid.Must(uuid.NewV7())), id.NewUserID(uuid.Must(uuid.NewV7()))
		if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "watch-" + strings.ReplaceAll(tenant.String(), "-", ""),
			DisplayName: "Source watch integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive,
			CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		return security.Into(base, security.New(tenant, user, id.NewSessionID(uuid.Must(uuid.NewV7())),
			[]security.Role{security.RoleAnalyst}, now)), tenant, user
	}
	ctx, tenant, user := tenantAs()
	other, _, _ := tenantAs()
	repo, list := store.SourceWatch(), watchList(t)
	ny, fl := list.Sources[0], list.Sources[1]

	digest := func(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
	check := func(src watch.Source, o watch.Outcome, at time.Time, page []byte) watch.Check {
		c := watch.Check{ID: id.NewWatchCheckID(uuid.Must(uuid.NewV7())), TenantID: tenant, Pack: list.Pack, Source: src.ID, URL: src.URL,
			Outcome: o, Reason: "test", CheckedAt: at, CheckedBy: user, IntakeKey: uuid.NewString()}
		if len(page) > 0 {
			c.ReceivedSHA256 = digest(page)
		}
		if o.KeepsPage() {
			c.PageSHA256 = c.ReceivedSHA256
		}
		if o == watch.PossibleChange {
			c.Old, c.New = "2.9%", "3.1%"
		}
		if c.IntakeHash, err = canonical.Sum(canonical.String(c.IntakeKey)); err != nil {
			t.Fatal(err)
		}
		return c
	}
	save := func(c watch.Check, page []byte) error {
		if !c.Outcome.KeepsPage() {
			page = nil
		}
		return repo.SaveCheck(ctx, c, page)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// A first page, and its copy.
	first, changed := []byte("<p>2.9%</p>"), []byte("<p>3.1%</p>")
	c1 := check(ny, watch.FirstCopy, now.AddDate(0, 0, -10), first)
	must(save(c1, first))
	must(repo.SaveCopy(ctx, watch.Copy{Pack: list.Pack, Source: ny.ID, Seq: 1, SHA256: c1.PageSHA256, SavedAt: c1.CheckedAt, SavedBy: user}))

	// A possible change opens an alert, and a failed check is added to it.
	c2 := check(ny, watch.PossibleChange, now.AddDate(0, 0, -3), changed)
	must(save(c2, changed))
	alert := watch.Alert{ID: id.NewWatchAlertID(uuid.Must(uuid.NewV7())), TenantID: tenant, Pack: list.Pack, Source: ny.ID}
	must(repo.CreateAlert(ctx, alert, watch.AlertEvent{Seq: 1, Kind: watch.AlertOpened, Check: c2.ID, At: c2.CheckedAt, By: user}))
	c3 := check(ny, watch.CheckFailed, now, nil)
	must(save(c3, nil))
	must(repo.AppendAlertEvent(ctx, alert.ID, watch.AlertEvent{Seq: 2, Kind: watch.AlertChecked, Check: c3.ID, At: now, By: user}))

	got, err := repo.Check(ctx, c2.ID)
	must(err)
	if got != c2 {
		t.Fatalf("check read back as %+v, written as %+v", got, c2)
	}
	if latest, err := repo.Checks(ctx, list.Pack, ny.ID, 2); err != nil || len(latest) != 2 || latest[0].ID != c3.ID || latest[1].ID != c2.ID {
		t.Fatalf("latest checks = %v, %v", latest, err)
	}
	if same, found, err := repo.CheckByIntakeKey(ctx, c2.IntakeKey); err != nil || !found || same.ID != c2.ID {
		t.Fatalf("by intake key = %v %v %v", same.ID, found, err)
	}
	open, found, err := repo.OpenAlert(ctx, list.Pack, ny.ID)
	must(err)
	if !found || open.ID != alert.ID || open.Status != watch.AlertOpen || open.Version() != 2 {
		t.Fatalf("open alert = %+v, %v", open, found)
	}

	// The states: read three days ago but failing since; never read; suspended.
	must(repo.AppendSuspension(ctx, watch.Suspension{Pack: list.Pack, Source: fl.ID, Seq: 1, Suspended: true, Reason: "test", At: now, By: user}))
	svc := app.NewSourceWatchService(list, repo, nil, store, &settableClock{t: now}, idgen.V7{})
	states := func(ctx context.Context) string {
		v, err := svc.Sources(ctx)
		must(err)
		out := make([]string, len(v.Sources))
		for i, s := range v.Sources {
			out[i] = string(s.State)
		}
		return strings.Join(out, " ")
	}
	if s := states(ctx); s != "DEGRADED SUSPENDED UNKNOWN" {
		t.Fatalf("states = %s", s)
	}
	if s := states(other); s != "UNKNOWN UNKNOWN UNKNOWN" {
		t.Fatalf("another tenant sees %s", s)
	}
	// Good and failed checks of an address since replaced do not count.
	moved, err := repo.Histories(ctx, list.Pack, map[string]string{ny.ID: "https://example.invalid/moved"})
	must(err)
	if h, ok := moved[ny.ID]; ok {
		t.Fatalf("a replaced address still has history %+v", h)
	}
	must(repo.AppendSuspension(ctx, watch.Suspension{Pack: list.Pack, Source: fl.ID, Seq: 2, Suspended: false, Reason: "test", At: now, By: user}))
	if s := states(ctx); s != "DEGRADED UNKNOWN UNKNOWN" {
		t.Fatalf("states after resuming = %s", s)
	}

	// Another tenant sees none of the records either.
	if _, err := repo.Check(other, c1.ID); errs.CategoryOf(err) != errs.CategoryNotFound {
		t.Errorf("another tenant read a check: %v", err)
	}
	if _, err := repo.Alert(other, alert.ID); errs.CategoryOf(err) != errs.CategoryNotFound {
		t.Errorf("another tenant read an alert: %v", err)
	}
	if _, _, found, err := repo.Copy(other, list.Pack, ny.ID); err != nil || found {
		t.Errorf("another tenant read a copy: %v %v", found, err)
	}

	// The database itself refuses what must never be stored.
	refuses := func(what string, err error) {
		t.Helper()
		if c := errs.CategoryOf(err); c != errs.CategoryValidation && c != errs.CategoryConflict {
			t.Errorf("%s: %v", what, err)
		}
	}
	refuses("a second copy with no alert", repo.SaveCopy(ctx, watch.Copy{Pack: list.Pack, Source: ny.ID, Seq: 2, SHA256: c2.PageSHA256, SavedAt: now, SavedBy: user}))
	noPage := check(ny, watch.Unchanged, now, nil)
	refuses("no change with no page read", save(noPage, nil))
	wrong := check(ny, watch.FirstCopy, now, first)
	wrong.ReceivedSHA256, wrong.PageSHA256 = digest([]byte("other")), digest([]byte("other"))
	refuses("a page under another page's digest", save(wrong, first))
	twice := check(ny, watch.Unchanged, now, first)
	twice.IntakeKey = c1.IntakeKey
	refuses("one intake key twice", save(twice, nil))

	// The alert is closed, the copy it gives replaces the first, and neither
	// can happen twice.
	must(repo.AppendAlertEvent(ctx, alert.ID, watch.AlertEvent{Seq: 3, Kind: watch.AlertDismissal, Reason: "test", At: now, By: user}))
	refuses("closing twice", repo.AppendAlertEvent(ctx, alert.ID, watch.AlertEvent{Seq: 4, Kind: watch.AlertDismissal, Reason: "again", At: now, By: user}))
	if _, found, err := repo.OpenAlert(ctx, list.Pack, ny.ID); err != nil || found {
		t.Errorf("a closed alert is still open: %v %v", found, err)
	}
	must(repo.SaveCopy(ctx, watch.Copy{Pack: list.Pack, Source: ny.ID, Seq: 2, SHA256: c2.PageSHA256, Alert: alert.ID, SavedAt: now, SavedBy: user}))
	refuses("two copies from one alert", repo.SaveCopy(ctx, watch.Copy{Pack: list.Pack, Source: ny.ID, Seq: 3, SHA256: c1.PageSHA256, Alert: alert.ID, SavedAt: now, SavedBy: user}))
	saved, body, found, err := repo.Copy(ctx, list.Pack, ny.ID)
	must(err)
	if !found || saved.Seq != 2 || saved.Alert != alert.ID || string(body) != string(changed) {
		t.Fatalf("saved copy = %+v %q %v", saved, body, found)
	}
	if all, err := repo.Alerts(ctx, list.Pack, 10); err != nil || len(all) != 1 || all[0].Status != watch.AlertDismissed {
		t.Fatalf("alerts = %+v, %v", all, err)
	}
}

// Recording checks through the service, against PostgreSQL: the first page is
// saved, a change raises one alert, later checks join it, and two people checking
// a source at once cannot both save a first copy or both raise an alert.
func TestIntegrationSourceCheckRaisesOneAlert(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgres.Open(base, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store, now := postgres.NewStore(pool), time.Now().UTC().Truncate(time.Microsecond)
	tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
	if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "check-" + strings.ReplaceAll(tenant.String(), "-", ""),
		DisplayName: "Source check integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive,
		CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	ctx := security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
		[]security.Role{security.RoleOperator}, now))
	list := watchList(t)
	svc := app.NewSourceWatchService(list, store.SourceWatch(), nil, store, clock.System{}, idgen.V7{})
	source := list.Sources[0].ID
	page := samplePage(t, "ny-186-e.sample.html")
	changed := []byte(strings.Replace(string(page), "2.9%", "3.1%", 1))

	// together has four people record the same thing at once.
	together := func(body []byte) map[watch.Outcome]int {
		t.Helper()
		type result struct {
			v   app.CheckView
			err error
		}
		results := make(chan result)
		for range 4 {
			go func() {
				v, _, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: uuid.NewString(), Source: source, Found: app.FoundPage, Page: body})
				results <- result{v, err}
			}()
		}
		got := map[watch.Outcome]int{}
		for range 4 {
			r := <-results
			if r.err != nil {
				t.Error(r.err)
			}
			got[r.v.Outcome]++
		}
		return got
	}
	if got := together(page); got[watch.FirstCopy] != 1 || got[watch.Unchanged] != 3 {
		t.Fatalf("four first pages at once = %v", got)
	}
	if got := together(changed); got[watch.PossibleChange] != 4 {
		t.Fatalf("four changed pages at once = %v", got)
	}
	failed, created, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: "once", Source: source, Found: app.FoundFailure})
	if err != nil || !created || failed.Outcome != watch.CheckFailed || failed.Alert == nil || failed.Alert.Version() != 5 {
		t.Fatalf("failed check = %+v, %v, %v", failed, created, err)
	}
	if again, created, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: "once", Source: source, Found: app.FoundFailure}); err != nil ||
		created || again.ID != failed.ID {
		t.Fatalf("the same request again = %v, %v, %v", again.ID, created, err)
	}
	alerts, err := svc.Alerts(ctx, 10)
	if err != nil || len(alerts) != 1 || alerts[0].Status != watch.AlertOpen {
		t.Fatalf("alerts = %+v, %v", alerts, err)
	}
	v, err := svc.Sources(ctx)
	if err != nil || v.Sources[0].State != watch.Degraded || v.Sources[0].OpenAlert != alerts[0].ID || !v.Sources[1].OpenAlert.IsZero() {
		t.Fatalf("sources = %+v, %v", v.Sources, err)
	}
	if checks, err := svc.Checks(ctx, source, 100); err != nil || len(checks) != 9 || checks[0].ID != failed.ID {
		t.Fatalf("%d checks, %v", len(checks), err)
	}
	saved, body, _, err := store.SourceWatch().Copy(ctx, list.Pack, source)
	if err != nil || saved.Seq != 1 || string(body) != string(page) {
		t.Fatalf("the saved copy moved: %+v, %v", saved, err)
	}
}

// breaking is the real store with one write that fails.
type breaking struct {
	port.SourceWatchRepository
	copy, event bool
}

var errBroken = errs.New(errs.CategoryUnavailable, errs.ReasonDatabaseUnavailable, "broken for the test")

func (b breaking) SaveCopy(ctx context.Context, c watch.Copy) error {
	if b.copy {
		return errBroken
	}
	return b.SourceWatchRepository.SaveCopy(ctx, c)
}

func (b breaking) AppendAlertEvent(ctx context.Context, alertID id.WatchAlertID, e watch.AlertEvent) error {
	if b.event {
		return errBroken
	}
	return b.SourceWatchRepository.AppendAlertEvent(ctx, alertID, e)
}

// Recording a change and closing its alert are one act against PostgreSQL: a
// failure at any step leaves neither, a retry does not repeat it, and of people
// closing or checking at once exactly one wins.
func TestIntegrationClosingAnAlertIsAllOrNothing(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgres.Open(base, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store, now := postgres.NewStore(pool), time.Now().UTC().Truncate(time.Microsecond)
	tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
	if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "close-" + strings.ReplaceAll(tenant.String(), "-", ""),
		DisplayName: "Alert closing integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive,
		CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	person := func() context.Context {
		return security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
			[]security.Role{security.RoleAnalyst}, now))
	}
	ctx, list := person(), watchList(t)
	changes := app.NewRegulatoryChangeService(store.RegulatoryChanges(), nil, store.Registrations(), store.Obligations(), store, clock.System{}, idgen.V7{})
	with := func(repo port.SourceWatchRepository) *app.SourceWatchService {
		return app.NewSourceWatchService(list, repo, changes, store, clock.System{}, idgen.V7{})
	}
	svc, source := with(store.SourceWatch()), list.Sources[0].ID
	page := samplePage(t, "ny-186-e.sample.html")
	look := func(body []byte) app.CheckView {
		t.Helper()
		v, _, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: uuid.NewString(), Source: source, Found: app.FoundPage, Page: body})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	look(page)
	page2 := []byte(strings.Replace(string(page), "2.9%", "3.1%", 1))
	alert := look(page2).Alert
	in := app.AlertChangeInput{AlertClosing: app.AlertClosing{Version: 1, ReplaceCopy: true}, IntakeKey: "close-1", Kind: regchange.KindRateChange,
		Title: "SAMPLE", Edition: "SAMPLE-1", PublishedOn: regchange.Day(now.AddDate(0, 0, -2)), EffectiveFrom: regchange.Day(now.AddDate(0, 3, 0))}
	expect := func(what string, status watch.AlertStatus, version, recorded, copySeq int) {
		t.Helper()
		a, err := svc.Alert(ctx, alert.ID)
		all, err2 := changes.Changes(ctx, regchange.Filter{}, 0)
		c, _, _, err3 := store.SourceWatch().Copy(ctx, list.Pack, source)
		if err != nil || err2 != nil || err3 != nil {
			t.Fatal(err, err2, err3)
		}
		if a.Status != status || a.Version() != version || len(all) != recorded || c.Seq != copySeq {
			t.Fatalf("%s: alert %s at %d, %d changes, copy %d", what, a.Status, a.Version(), len(all), c.Seq)
		}
	}
	for name, broken := range map[string]breaking{"the event": {event: true}, "the copy": {copy: true}} {
		broken.SourceWatchRepository = store.SourceWatch()
		if _, _, err := with(broken).RecordAlertChange(ctx, alert.ID, in); errs.CategoryOf(err) != errs.CategoryUnavailable {
			t.Fatalf("%s fails: %v", name, err)
		}
		expect(name+" fails", watch.AlertOpen, 1, 0, 1)
	}

	// Five retries of one request at once, then one more: one change, one closing.
	type result struct {
		closed bool
		err    error
	}
	results := make(chan result)
	for range 5 {
		go func() {
			_, closed, err := svc.RecordAlertChange(ctx, alert.ID, in)
			results <- result{closed, err}
		}()
	}
	closings := 0
	for range 5 {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
		}
		if r.closed {
			closings++
		}
	}
	if closings != 1 {
		t.Errorf("closed %d times", closings)
	}
	expect("closed once", watch.AlertChangeRecorded, 2, 1, 2)
	v, _, err := svc.RecordAlertChange(ctx, alert.ID, in)
	if err != nil || !v.CopyReplaced {
		t.Fatalf("a later retry: %v, %v", v.CopyReplaced, err)
	}
	last, _ := v.Closing()
	if c, err := changes.Change(ctx, last.Change); err != nil || c.MonitorRef != alert.ID.String() || c.DetectedBy != regchange.DetectedByMonitor {
		t.Fatalf("the change it names = %+v, %v", c.Change, err)
	}
	if got := look(page2); got.Outcome != watch.Unchanged || got.Alert != nil {
		t.Fatalf("the next check = %s", got.Outcome)
	}

	// Different people dismiss while someone records a check: whichever comes
	// first, no closing rests on a check nobody read.
	alert = look(page).Alert
	for range 3 {
		who := person()
		go func() {
			_, closed, err := svc.DismissAlert(who, alert.ID, "wording only", app.AlertClosing{Version: 1})
			results <- result{closed, err}
		}()
	}
	go func() {
		_, _, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: uuid.NewString(), Source: source, Found: app.FoundFailure})
		results <- result{false, err}
	}()
	closings = 0
	for range 4 {
		r := <-results
		if r.closed {
			closings++
		} else if r.err != nil && errs.CategoryOf(r.err) != errs.CategoryConflict {
			t.Error(r.err)
		}
	}
	a, err := svc.Alert(ctx, alert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok := closings == 1 && a.Status == watch.AlertDismissed && a.Version() == 2 || closings == 0 && a.Status == watch.AlertOpen && a.Version() == 2; !ok {
		t.Errorf("%d closings, alert %s at version %d", closings, a.Status, a.Version())
	}
}
