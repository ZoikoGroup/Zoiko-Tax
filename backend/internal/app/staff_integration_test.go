//go:build integration

package app_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

func TestStaffAccounts(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, postgres.DefaultConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := postgres.NewStore(pool)
	staff := app.NewStaffService(store.Staff(), store, clock.System{}, idgen.V7{})
	name := "s" + strings.ReplaceAll(uuid.NewString(), "-", "")
	by := app.OperatorAct{Operator: "root", Reason: "test", Channel: app.ChannelCLI}
	const first, second = "first-long-password", "second-long-password"

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refused := func(name, password string) {
		t.Helper()
		if _, err := staff.SignIn(ctx, name, password); !errs.IsCategory(err, errs.CategoryPolicy) {
			t.Fatalf("got %v, want a refused sign-in", err)
		}
	}

	refused(name, first)
	if err := staff.Add(ctx, name, "short", by); errs.ReasonOf(err) != errs.ReasonPasswordTooWeak {
		t.Fatalf("a short password: %v", err)
	}
	must(staff.Add(ctx, name, first, by))
	refused(name, second)
	user, err := staff.SignIn(ctx, name, first)
	must(err)
	valid := func(want bool) {
		t.Helper()
		if ok, err := staff.StillValid(ctx, user); err != nil || ok != want {
			t.Fatalf("session valid=%v, %v; want %v", ok, err, want)
		}
	}
	valid(true)
	must(staff.SetEnabled(ctx, name, false, by))
	valid(false)
	refused(name, first)
	must(staff.SetEnabled(ctx, name, true, by))
	valid(true)
	must(staff.SetPassword(ctx, name, second, by))
	valid(false)
	refused(name, first)
	if err := staff.SetEnabled(ctx, "nobody-"+name[:8], false, by); !errs.IsCategory(err, errs.CategoryNotFound) {
		t.Fatalf("disabling nobody: %v", err)
	}

	count := func(scope string) (users, events int) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		must(err)
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, `SELECT set_config('ztax.scope', $1, true)`, scope)
		must(err)
		must(tx.QueryRow(ctx, `SELECT count(*) FROM ztax.staff_user WHERE username = $1`, name).Scan(&users))
		must(tx.QueryRow(ctx, `SELECT count(*) FROM ztax.staff_event WHERE username = $1`, name).Scan(&events))
		return users, events
	}
	// Added, failed, signed in, disabled, refused, enabled, password, failed.
	if u, e := count("staff"); u != 1 || e != 8 {
		t.Fatalf("staff scope sees %d accounts and %d events", u, e)
	}
	// The widest scope ztax-core takes sees no staff.
	if u, e := count("cell"); u != 0 || e != 0 {
		t.Fatalf("cell scope sees %d accounts and %d events", u, e)
	}
}
