//go:build integration

package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/adapter/testsite"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// Several servers, each with its own connections, watch one tenant against
// PostgreSQL and a website: each source that is due is asked for once and
// recorded once, whoever gets there first.
func TestIntegrationServersDoNotCheckASourceTwice(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	page := string(samplePage(t, "ny-186-e.sample.html"))
	var (
		served atomic.Value
		asked  atomic.Int32
	)
	served.Store(page)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+watchedNY+".html" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		asked.Add(1)
		time.Sleep(200 * time.Millisecond) // long enough for the others to come
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, served.Load().(string))
	}))
	defer site.Close()

	const servers = 4
	list, clk := watchList(t), &settableClock{t: time.Now().UTC().Truncate(time.Microsecond)}
	tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
	var (
		watchers []*app.SourceWatcher
		svc      *app.SourceWatchService
		store    *postgres.Store
		pool     = make([]interface{ Close() }, 0, servers)
	)
	defer func() {
		for _, p := range pool {
			p.Close()
		}
	}()
	for i := range servers {
		p, err := postgres.Open(base, postgres.DefaultConfig(dsn))
		if err != nil {
			t.Fatal(err)
		}
		pool, store = append(pool, p), postgres.NewStore(p)
		if i == 0 {
			if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "auto-" + strings.ReplaceAll(tenant.String(), "-", ""),
				DisplayName: "Automatic watch integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive,
				CreatedAt: clk.t}); err != nil {
				t.Fatal(err)
			}
		}
		reader, err := testsite.New(site.URL, app.WatchPageLimit, testsite.Timeout)
		if err != nil {
			t.Fatal(err)
		}
		svc = app.NewSourceWatchService(list, store.SourceWatch(), nil, store, clk, idgen.V7{}).
			WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{tenant}, Poll: time.Minute})
		watchers = append(watchers, app.NewSourceWatcher(svc, store.Tenants(), reader, "local-dev"))
	}
	together := func() app.WatchPass {
		t.Helper()
		results, total := make(chan app.WatchPass), app.WatchPass{}
		for _, w := range watchers {
			go func() {
				pass, err := w.Work(base)
				if err != nil {
					t.Error(err)
				}
				results <- pass
			}()
		}
		for range watchers {
			for o, n := range <-results {
				total[o] += n
			}
		}
		return total
	}

	if got := together(); got[watch.FirstCopy] != 1 || got[watch.Removed] != 2 || len(got) != 2 || asked.Load() != 1 {
		t.Fatalf("first = %v, the site was asked %d times", got, asked.Load())
	}
	if got := together(); len(got) != 0 || asked.Load() != 1 {
		t.Fatalf("not due = %v, the site was asked %d times", got, asked.Load())
	}
	served.Store(strings.Replace(page, "2.9%", "3.1%", 1))
	clk.t = clk.t.AddDate(0, 0, 7)
	if got := together(); got[watch.PossibleChange] != 1 || got[watch.Removed] != 2 || asked.Load() != 2 {
		t.Fatalf("a week later = %v, the site was asked %d times", got, asked.Load())
	}

	// What the cell did reads back as nobody's, and only a person closes it.
	analyst := id.NewUserID(uuid.Must(uuid.NewV7()))
	ctx := security.Into(base, security.New(tenant, analyst, id.NewSessionID(uuid.Must(uuid.NewV7())), []security.Role{security.RoleAnalyst}, clk.t))
	checks, err := svc.Checks(ctx, watchedNY, 10)
	if err != nil || len(checks) != 2 || !checks[0].CheckedBy.IsZero() || !checks[1].CheckedBy.IsZero() {
		t.Fatalf("checks = %+v, %v", checks, err)
	}
	saved, _, _, err := store.SourceWatch().Copy(ctx, list.Pack, watchedNY)
	if err != nil || !saved.SavedBy.IsZero() || saved.Seq != 1 {
		t.Fatalf("saved copy = %+v, %v", saved, err)
	}
	v, err := svc.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	alert, err := svc.Alert(ctx, v.Sources[0].OpenAlert)
	if err != nil || len(alert.History) != 1 || !alert.History[0].By.IsZero() {
		t.Fatalf("alert = %+v, %v", alert, err)
	}
	closing := watch.AlertEvent{Seq: 2, Kind: watch.AlertDismissal, Reason: "nobody", At: clk.t}
	if err := store.SourceWatch().AppendAlertEvent(ctx, alert.ID, closing); err == nil {
		t.Error("the database let the cell close an alert")
	}
	if err := store.SourceWatch().SaveCopy(ctx, watch.Copy{Pack: list.Pack, Source: watchedNY, Seq: 2, SHA256: checks[0].PageSHA256,
		Alert: alert.ID, SavedAt: clk.t}); err == nil {
		t.Error("the database let the cell replace a saved copy")
	}
	if done, _, err := svc.DismissAlert(ctx, alert.ID, "sample", app.AlertClosing{Version: 1, ReplaceCopy: true}); err != nil || !done.CopyReplaced {
		t.Fatalf("a person closing it: %+v, %v", done.Status, err)
	}
	// A person's check cannot be stored as nobody's.
	bad := checks[0]
	bad.ID, bad.IntakeKey = id.NewWatchCheckID(uuid.Must(uuid.NewV7())), uuid.NewString()
	if err := store.SourceWatch().SaveCheck(ctx, bad, []byte(served.Load().(string))); err == nil {
		t.Error("the database took a check by nobody under a person's key")
	}
	bad.CheckedBy, bad.IntakeKey = analyst, "automatic/"+uuid.NewString()
	if err := store.SourceWatch().SaveCheck(ctx, bad, []byte(served.Load().(string))); err == nil {
		t.Error("the database took a person's check under the cell's key")
	}

	// Two analysts pause the source at once: one pause is recorded. Paused, it is
	// not read however late it gets.
	conflicts := make(chan error)
	for _, reason := range []string{"one", "two"} {
		who := security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
			[]security.Role{security.RoleAnalyst}, clk.t))
		go func() {
			_, _, err := svc.Suspend(who, watchedNY, app.SuspensionInput{Suspended: true, Reason: reason})
			conflicts <- err
		}()
	}
	a, b := <-conflicts, <-conflicts
	if (a == nil) == (b == nil) || (a != nil && errs.CategoryOf(a) != errs.CategoryConflict) || (b != nil && errs.CategoryOf(b) != errs.CategoryConflict) {
		t.Fatalf("two pauses at once: %v and %v", a, b)
	}
	clk.t = clk.t.AddDate(0, 0, 30)
	if got := together(); got[watch.Removed] != 2 || len(got) != 1 || asked.Load() != 2 {
		t.Fatalf("while paused = %v, the site was asked %d times", got, asked.Load())
	}
	if v, err = svc.Sources(ctx); err != nil || v.Sources[0].State != watch.Suspended || v.Sources[0].Overdue ||
		v.Sources[0].History.Suspension.Seq != 1 || v.Sources[0].History.Suspension.By.IsZero() {
		t.Fatalf("the paused source = %+v, %v", v.Sources[0], err)
	}

	// Another tenant sees none of it.
	other := security.Into(base, security.New(id.NewTenantID(uuid.Must(uuid.NewV7())), analyst, id.NewSessionID(uuid.Must(uuid.NewV7())),
		[]security.Role{security.RoleAnalyst}, clk.t))
	if v, err := svc.Sources(other); err != nil || v.Automatic || v.Sources[0].History != (watch.History{}) {
		t.Fatalf("another tenant sees %+v, %v", v.Sources[0], err)
	}
}

// A page and a PDF of the largest size are stored and read back by PostgreSQL,
// and an hour of a trial with nothing new adds no row.
func TestIntegrationLargeSourcesAndAQuietTrial(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	// A guard against a hang, not a speed check: sixty-two passes over two
	// sources of the largest size take about 40s under -race on two cores,
	// and went past a 60s guard on CI's runner.
	base, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	p, err := postgres.Open(base, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	store, clk := postgres.NewStore(p), &settableClock{t: time.Now().UTC().Truncate(time.Microsecond)}
	tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
	if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "large-" + strings.ReplaceAll(tenant.String(), "-", ""),
		DisplayName: "Large source integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive,
		CreatedAt: clk.t}); err != nil {
		t.Fatal(err)
	}

	whole := wholeWatchList(t)
	list := whole
	list.Sources = nil
	for _, name := range []string{watchedNY, watchedUtah} {
		src, ok := whole.Source(name)
		if !ok {
			t.Fatalf("%s is not watched", name)
		}
		list.Sources = append(list.Sources, src)
	}
	page := string(samplePage(t, "ny-186-e.sample.html"))
	page = strings.Replace(page, "</body>", strings.Repeat("x", app.WatchPageLimit-len(page))+"</body>", 1)
	// Spacing after its end is allowed in a PDF.
	file := string(samplePage(t, "ut-59-12-103.sample.pdf"))
	file += strings.Repeat("\n", app.WatchPageLimit-len(file))
	var changed atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + watchedNY + ".html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, page)
		case "/" + watchedUtah + ".pdf":
			w.Header().Set("Content-Type", "application/pdf")
			if changed.Load() {
				_, _ = io.WriteString(w, strings.Replace(file, "1 May 2015", "1 May 2027", 1))
				return
			}
			_, _ = io.WriteString(w, file)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer site.Close()
	reader, err := testsite.New(site.URL, app.WatchPageLimit, testsite.Timeout)
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NewSourceWatchService(list, store.SourceWatch(), nil, store, clk, idgen.V7{}).
		WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{tenant}, Poll: 10 * time.Second, TrialEvery: time.Minute})
	w := app.NewSourceWatcher(svc, store.Tenants(), reader, "local-dev")
	work := func() app.WatchPass {
		t.Helper()
		clk.t = clk.t.Add(time.Minute)
		pass, err := w.Work(base)
		if err != nil {
			t.Fatal(err)
		}
		return pass
	}
	if got := work(); got[watch.FirstCopy] != 2 || len(got) != 1 {
		t.Fatalf("first = %v", got)
	}
	for range 60 {
		if got := work(); len(got) != 0 {
			t.Fatalf("nothing new was recorded as %v", got)
		}
	}
	changed.Store(true)
	if got := work(); got[watch.PossibleChange] != 1 || len(got) != 1 {
		t.Fatalf("changed = %v", got)
	}
	ctx := security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
		[]security.Role{security.RoleAnalyst}, clk.t))
	checks, err := svc.Checks(ctx, watchedUtah, 10)
	if err != nil || len(checks) != 2 || checks[0].Outcome != watch.PossibleChange || checks[0].Old+checks[0].New != "" {
		t.Fatalf("checks = %+v, %v", checks, err)
	}
	if ny, err := svc.Checks(ctx, watchedNY, 10); err != nil || len(ny) != 1 {
		t.Fatalf("the page has %d checks, %v", len(ny), err)
	}
}
