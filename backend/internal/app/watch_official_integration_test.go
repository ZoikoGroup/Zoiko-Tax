//go:build integration

package app_test

import (
	"bytes"
	"context"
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
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// One server reads the official pages for one tenant while people of another go on
// testing with sample pages: uploads, alerts and closing them. Neither tenant ever
// holds a page of the other kind. The website here is a stand-in.
func TestIntegrationOneTenantReadsOfficialPagesWhileAnotherTestsWithSamples(t *testing.T) {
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
	store, clk := postgres.NewStore(pool), &settableClock{t: time.Now().UTC().Truncate(time.Microsecond)}
	newTenant := func(name string) (context.Context, id.TenantID) {
		tenant := id.NewTenantID(uuid.Must(uuid.NewV7()))
		if err := store.Tenants().Create(base, identity.Tenant{ID: tenant, Slug: name + "-" + strings.ReplaceAll(tenant.String(), "-", ""),
			DisplayName: "Two tenants integration", ResidencyRegion: "local", HomeCell: "local-dev", Status: identity.TenantActive, CreatedAt: clk.t}); err != nil {
			t.Fatal(err)
		}
		return security.Into(base, security.New(tenant, id.NewUserID(uuid.Must(uuid.NewV7())), id.NewSessionID(uuid.Must(uuid.NewV7())),
			[]security.Role{security.RoleAnalyst}, clk.t)), tenant
	}
	watched, tenant := newTenant("real")
	qa, _ := newTenant("qa")

	official, sample := officialPage(t), samplePage(t, "ny-186-e.sample.html")
	list, site := watchList(t), &fakeSite{ny: watch.Reading{Status: 200, Body: official}}
	svc := app.NewSourceWatchService(list, store.SourceWatch(), nil, store, clk, idgen.V7{}).
		WithAutomatic(app.AutomaticWatch{Tenants: []id.TenantID{tenant}, Poll: time.Minute, Official: true})
	upload := func(ctx context.Context, page []byte) (app.CheckView, error) {
		clk.t = clk.t.Add(time.Minute)
		v, _, err := svc.RecordCheck(ctx, app.CheckInput{IntakeKey: uuid.NewString(), Source: watchedNY, Found: app.FoundPage, Page: page})
		return v, err
	}

	// The samples may be there first: they are another tenant's and stop nothing.
	if v, err := upload(qa, sample); err != nil || v.Outcome != watch.FirstCopy {
		t.Fatalf("the first sample = %s, %v", v.Outcome, err)
	}
	watcher := app.NewSourceWatcher(svc, store.Tenants(), site, "local-dev")
	if err := watcher.Ready(base); err != nil {
		t.Fatal(err)
	}
	if pass, err := watcher.Work(base); err != nil || pass[watch.FirstCopy] != 1 || len(site.reads) != len(list.Sources) {
		t.Fatalf("the pass = %v, %d reads, %v", pass, len(site.reads), err)
	}

	// Where official pages are read nobody uploads; the other tenant takes samples only.
	if _, err := upload(watched, sample); errs.CategoryOf(err) != errs.CategoryValidation {
		t.Errorf("a sample beside the official pages: %v", err)
	}
	if _, err := upload(qa, official); errs.CategoryOf(err) != errs.CategoryValidation {
		t.Errorf("an official page beside the samples: %v", err)
	}

	// A changed sample raises an alert, and a person closes it and takes the new copy.
	changed := bytes.Replace(sample, []byte("2.9%"), []byte("3.1%"), 1)
	v, err := upload(qa, changed)
	if err != nil || v.Outcome != watch.PossibleChange || v.Alert == nil {
		t.Fatalf("the changed sample = %s, %v", v.Outcome, err)
	}
	if closed, _, err := svc.DismissAlert(qa, v.Alert.ID, "a test", app.AlertClosing{Version: v.Alert.Version(), ReplaceCopy: true}); err != nil || !closed.CopyReplaced {
		t.Fatalf("closing the alert = %+v, %v", closed, err)
	}

	// Each tenant holds its own kind, and sees its own alerts and its own mode.
	for name, tc := range map[string]struct {
		ctx       context.Context
		copy      []byte
		automatic bool
		alerted   int
	}{"official": {watched, official, true, 0}, "samples": {qa, changed, false, 1}} {
		if _, page, has, err := store.SourceWatch().Copy(tc.ctx, list.Pack, watchedNY); err != nil || !has || !bytes.Equal(page, tc.copy) {
			t.Errorf("%s: the saved copy is not its own (%v, %v)", name, has, err)
		}
		if view, err := svc.Sources(tc.ctx); err != nil || view.Automatic != tc.automatic || view.Official != tc.automatic {
			t.Errorf("%s: automatic %v, official %v, %v", name, view.Automatic, view.Official, err)
		}
		alerts, err := svc.Alerts(tc.ctx, 100)
		n := 0
		for _, a := range alerts {
			if a.Source == watchedNY {
				n++
			}
		}
		if err != nil || n != tc.alerted {
			t.Errorf("%s: %d alerts on the page, %v", name, n, err)
		}
	}
}
