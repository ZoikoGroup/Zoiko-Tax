//go:build integration

package officialsite

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// The whole way from a site to PostgreSQL, against pretend sites on this machine:
// what is read is recorded, what is not is a failed check, only a person closes
// what it raises, and a site slower than the database waits for is still recorded.
func TestIntegrationOfficialPagesAreRecorded(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cfg := postgres.DefaultConfig(dsn)
	cfg.IdleInTransactionTimeout = 300 * time.Millisecond
	pool, err := postgres.Open(base, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := postgres.NewStore(pool)

	law := "<html><head><title>Law</title></head><body><p>Section 186-e. The rate is 2.9%.</p></body></html>"
	// A page of exactly the largest size, which the database has to take too.
	full := "<html><body><p>186-e</p>" + strings.Repeat("x", app.WatchPageLimit-38) + "</body></html>"
	w := newWeb(t, map[string]http.HandlerFunc{
		"www.law.example/186-e": func(rw http.ResponseWriter, r *http.Request) {
			time.Sleep(700 * time.Millisecond) // longer than the database lets a transaction wait
			html(law)(rw, r)
		},
		"blocked.gov.example/a":          status(http.StatusForbidden),
		"private.gov.example/a":          html(law),
		"private.gov.example/robots.txt": plain("User-agent: *\nDisallow: /"),
		"large.gov.example/a":            html(strings.Repeat("x", app.WatchPageLimit+1)),
		"full.gov.example/a":             html(full),
		"human.gov.example/a":            html("<html><body>Show that you are not a robot</body></html>"),
	})
	w.now = time.Now().UTC().Truncate(time.Microsecond)
	list := watch.List{Pack: Pack, Limits: map[watch.Priority]watch.Limit{watch.P1: {Every: 7 * 24 * time.Hour, Grace: 7 * 24 * time.Hour}}}
	for name, u := range map[string]string{"law": "https://www.law.example/186-e", "blocked": "https://blocked.gov.example/a",
		"private": "https://private.gov.example/a", "large": "https://large.gov.example/a", "human": "https://human.gov.example/a",
		"full": "https://full.gov.example/a", "gone": "https://gone.gov.example/a"} {
		list.Sources = append(list.Sources, watch.Source{ID: name, URL: u, Format: watch.HTML, MustContain: "186-e", Priority: watch.P1})
	}
	reader, err := build(list, app.WatchPageLimit, w, w.dial, w.trust, w.wait, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
	if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: "official-" + strings.ReplaceAll(tenant.String(), "-", ""),
		DisplayName: "Official site integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive, CreatedAt: w.now}); err != nil {
		t.Fatal(err)
	}
	svc := app.NewSourceWatchService(list, store.SourceWatch(), nil, store, w, idgen.V7{}).
		WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{tenant}, Poll: time.Minute, Official: true})
	watcher := app.NewSourceWatcher(svc, store.Tenants(), reader, "local-dev")
	work := func() app.WatchPass {
		t.Helper()
		if err := watcher.Ready(base); err != nil {
			t.Fatal(err)
		}
		pass, err := watcher.Work(base)
		if err != nil {
			t.Fatal(err)
		}
		return pass
	}
	if got := work(); got[watch.FirstCopy] != 2 || got[watch.Removed] != 1 || got[watch.CheckFailed] != 4 {
		t.Fatalf("first = %v", got)
	}
	w.log()
	if got := work(); len(got) != 0 || len(w.log()) != 0 {
		t.Fatalf("not due = %v", got)
	}
	ctx := security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
		[]security.Role{security.RoleAnalyst}, w.now))
	for source, reason := range map[string]string{"blocked": "error 403", "private": "robots.txt says", "large": "larger than 2.5 MB", "human": "proof that a person is reading"} {
		got, err := svc.Checks(ctx, source, 10)
		if err != nil || len(got) != 1 || got[0].Outcome != watch.CheckFailed || !strings.Contains(got[0].Reason, reason) || got[0].PageSHA256 != "" {
			t.Errorf("%s: %+v, %v", source, got, err)
		}
	}

	w.pages["www.law.example/186-e"] = func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(rw, strings.Replace(law, "2.9%", "3.1%", 1))
	}
	w.pass(7 * 24 * time.Hour)
	if got := work(); got[watch.PossibleChange] != 1 {
		t.Fatalf("a week later = %v", got)
	}
	v, err := svc.Sources(ctx)
	if err != nil || !v.Official {
		t.Fatalf("the list = %+v, %v", v, err)
	}
	for _, s := range v.Sources {
		if s.OpenAlert.IsZero() != (s.ID == "full") {
			t.Errorf("%s: alert %v", s.ID, s.OpenAlert)
		}
		if s.ID != "law" {
			continue
		}
		a, err := svc.Alert(ctx, s.OpenAlert)
		if err != nil || a.Status != watch.AlertOpen || a.CopyReplaced || !strings.Contains(a.Differing.New, "3.1%") {
			t.Errorf("the alert = %+v, %v", a, err)
		}
		// Closed, the newest alert is listed after all the open ones, so a list with
		// a limit loses it before any of them.
		if _, _, err := svc.DismissAlert(ctx, a.ID, "sample", app.AlertClosing{Version: a.Version()}); err != nil {
			t.Fatal(err)
		}
		for limit, closed := range map[int]int{5: 0, 6: 1} {
			got, err := svc.Alerts(ctx, limit)
			if err != nil || len(got) != limit {
				t.Fatalf("%d alerts, %v", len(got), err)
			}
			for i, one := range got {
				if (one.Status != watch.AlertOpen) != (i >= limit-closed) {
					t.Errorf("of %d, alert %d is %s", limit, i, one.Status)
				}
			}
		}
	}
	if saved, _, _, err := store.SourceWatch().Copy(ctx, Pack, "law"); err != nil || saved.Seq != 1 || !saved.SavedBy.IsZero() {
		t.Errorf("the saved copy = %+v, %v", saved, err)
	}
}
