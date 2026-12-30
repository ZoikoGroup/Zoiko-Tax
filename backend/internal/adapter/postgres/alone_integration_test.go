//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
)

// Two servers of one database never run the same named work at once, and the work
// is free again however it ended.
func TestIntegrationOnlyOneServerWorksAlone(t *testing.T) {
	dsn := os.Getenv("ZTAX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ZTAX_TEST_DATABASE_URL is not set")
	}
	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	server := func() *postgres.Store {
		cfg := postgres.DefaultConfig(dsn)
		cfg.IdleInTransactionTimeout = 200 * time.Millisecond
		pool, err := postgres.Open(base, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return postgres.NewStore(pool)
	}
	const work = "alone-integration-test"
	one, two := server(), server()
	other := func(name string) bool {
		t.Helper()
		ran, err := two.Alone(base, name, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}
	failed := errors.New("failed")
	ctx, stop := context.WithCancel(base)
	defer stop()
	for name, end := range map[string]func() error{
		"done": func() error { return nil }, "failed": func() error { return failed }, "stopped": func() error { stop(); return ctx.Err() },
	} {
		runs := ctx
		if name != "stopped" {
			runs = base
		}
		var want error
		ran, err := one.Alone(runs, work, func() error {
			time.Sleep(400 * time.Millisecond) // longer than a transaction may stand idle
			if other(work) {
				t.Errorf("%s: two servers worked at once", name)
			}
			if !other(work + "-2") {
				t.Errorf("%s: other work was held up", name)
			}
			want = end()
			return want
		})
		if !ran || !errors.Is(err, want) {
			t.Errorf("%s: ran %v, %v", name, ran, err)
		}
		if !other(work) {
			t.Errorf("%s: the lock was kept", name)
		}
	}
}
