// Command ztax-admin is the operator's tool for managing a cell's tenants, and
// the staff accounts that can sign in to the tenant console (ztax-console).
//
// Creating and closing tenants is an operator act with a residency decision
// attached (ADR-0009 §2.6), so it has no HTTP endpoint and no role that could
// reach one. This command handles tenant metadata only: it reads no fiscal
// data, and it runs as the application's database role, so it cannot alter the
// schema (that is ztax-migrate).
//
//	ztax-admin tenant list
//	ztax-admin tenant create     --tenant T --name N --admin-email E --operator O --reason R < password
//	ztax-admin tenant suspend    --tenant T --operator O --reason R
//	ztax-admin tenant reactivate --tenant T --operator O --reason R
//	ztax-admin tenant close      --tenant T --operator O --reason R --confirm T
//	ztax-admin staff list
//	ztax-admin staff add         --username U --operator O --reason R < password
//	ztax-admin staff password    --username U --operator O --reason R < password
//	ztax-admin staff disable     --username U --operator O --reason R
//	ztax-admin staff enable      --username U --operator O --reason R
//
// It takes the same configuration as ztax-core.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/postgres"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/config"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/secrets"
)

const usage = `usage:
  ztax-admin tenant list
  ztax-admin tenant create     --tenant T --name N --admin-email E [--admin-name N] --operator O --reason R
                               (the first administrator's password is read from standard input)
  ztax-admin tenant suspend    --tenant T --operator O --reason R
  ztax-admin tenant reactivate --tenant T --operator O --reason R
  ztax-admin tenant close      --tenant T --operator O --reason R --confirm T
  ztax-admin staff list
  ztax-admin staff add         --username U --operator O --reason R   (password on standard input)
  ztax-admin staff password    --username U --operator O --reason R   (password on standard input)
  ztax-admin staff disable     --username U --operator O --reason R
  ztax-admin staff enable      --username U --operator O --reason R`

// listLimit is the most the tenant register returns in one read.
const listLimit = 500

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "ztax-admin: %v\n", err)
		os.Exit(1)
	}
}

// command is one parsed invocation.
type command struct {
	noun       string
	verb       string
	tenant     string
	username   string
	name       string
	adminEmail string
	adminName  string
	by         app.OperatorAct
}

// verbs is every command, by what it acts on.
var verbs = map[string][]string{
	"tenant": {"list", "create", "suspend", "reactivate", "close"},
	"staff":  {"list", "add", "password", "disable", "enable"},
}

// needsPassword reports whether the command reads a password from standard
// input.
func (c command) needsPassword() bool {
	return c.verb == "create" || c.verb == "add" || c.verb == "password"
}

// statuses maps each status verb to the status it sets.
var statuses = map[string]identity.TenantStatus{
	"suspend":    identity.TenantSuspended,
	"reactivate": identity.TenantActive,
	"close":      identity.TenantClosed,
}

// parse reads the arguments, before anything connects to a database.
func parse(args []string) (command, error) {
	if len(args) < 2 || verbs[args[0]] == nil {
		return command{}, errors.New(usage)
	}
	c := command{noun: args[0], verb: args[1], by: app.OperatorAct{Channel: app.ChannelCLI}}
	if !slices.Contains(verbs[c.noun], c.verb) {
		return command{}, fmt.Errorf("unknown command %q\n%s", c.noun+" "+c.verb, usage)
	}

	fs := flag.NewFlagSet(c.verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var confirm string
	required := map[string]*string{}
	if c.verb != "list" {
		subject, value := "tenant", &c.tenant
		if c.noun == "staff" {
			subject, value = "username", &c.username
		}
		fs.StringVar(value, subject, "", "")
		fs.StringVar(&c.by.Operator, "operator", "", "")
		fs.StringVar(&c.by.Reason, "reason", "", "")
		required[subject], required["operator"], required["reason"] = value, &c.by.Operator, &c.by.Reason
	}
	if c.verb == "create" {
		fs.StringVar(&c.name, "name", "", "")
		fs.StringVar(&c.adminEmail, "admin-email", "", "")
		fs.StringVar(&c.adminName, "admin-name", "", "")
		required["name"], required["admin-email"] = &c.name, &c.adminEmail
	}
	if c.verb == "close" {
		fs.StringVar(&confirm, "confirm", "", "")
	}
	if err := fs.Parse(args[2:]); err != nil {
		return command{}, fmt.Errorf("%w\n%s", err, usage)
	}
	if fs.NArg() > 0 {
		return command{}, fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), usage)
	}
	for _, name := range []string{"tenant", "username", "name", "admin-email", "operator", "reason"} {
		if v, ok := required[name]; ok && strings.TrimSpace(*v) == "" {
			return command{}, fmt.Errorf("--%s is required\n%s", name, usage)
		}
	}
	if c.verb == "close" && confirm != c.tenant {
		return command{}, fmt.Errorf("closing a tenant is permanent; repeat its handle with --confirm %s", c.tenant)
	}
	if c.adminName == "" {
		c.adminName = c.adminEmail
	}
	return c, nil
}

// readPassword takes the first line of r.
func readPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return "", errors.New("no password on standard input; pipe it in")
	}
	return line, nil
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	c, err := parse(args)
	if err != nil {
		return err
	}
	var password string
	if c.needsPassword() {
		if password, err = readPassword(stdin); err != nil {
			return err
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	dsn, err := secrets.Resolve(secrets.EnvResolver{Environment: cfg.Environment}, cfg.DatabaseURLRef)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, postgres.DefaultConfig(dsn))
	if err != nil {
		return err
	}
	defer pool.Close()

	store := postgres.NewStore(pool)
	admin := app.NewAdminService(store.Tenants(), store.Users(), store.Sessions(), store.Audit(), store,
		clock.System{}, idgen.V7{}, cfg.Region).InCell(cfg.Cell).WithLegalEntities(store.LegalEntities())
	if c.noun == "staff" {
		return executeStaff(ctx, app.NewStaffService(store.Staff(), store, clock.System{}, idgen.V7{}), c, password, stdout)
	}
	return execute(ctx, admin, c, password, stdout)
}

func execute(ctx context.Context, admin *app.AdminService, c command, password string, stdout io.Writer) error {
	switch c.verb {
	case "list":
		tenants, err := admin.ListTenants(ctx, listLimit)
		if err != nil {
			return err
		}
		return printTenants(stdout, tenants)
	case "create":
		tenant, user, err := admin.ProvisionTenant(ctx, app.ProvisionTenantInput{
			Slug: c.tenant, DisplayName: c.name, AdminEmail: c.adminEmail, AdminName: c.adminName,
			AdminPasswordProvider: app.StaticPassword(password), By: &c.by,
		})
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "created tenant %s (%s) in region %s, cell %s; first administrator %s\n",
			tenant.Slug, tenant.ID, tenant.ResidencyRegion, tenant.HomeCell, user.ID)
		return err
	default:
		tenant, err := admin.SetTenantStatus(ctx, c.tenant, statuses[c.verb], c.by)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "tenant %s is now %s\n", tenant.Slug, tenant.Status)
		return err
	}
}

func executeStaff(ctx context.Context, staff *app.StaffService, c command, password string, stdout io.Writer) error {
	var err error
	switch c.verb {
	case "list":
		users, err := staff.List(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "USERNAME\tSTATUS\tCREATED")
		for _, u := range users {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", u.Username, u.Status, u.CreatedAt.UTC().Format(time.RFC3339))
		}
		return tw.Flush()
	case "add":
		err = staff.Add(ctx, c.username, password, c.by)
	case "password":
		err = staff.SetPassword(ctx, c.username, password, c.by)
	default:
		err = staff.SetEnabled(ctx, c.username, c.verb == "enable", c.by)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "staff account %s: %s done\n", c.username, c.verb)
	return err
}

func printTenants(w io.Writer, tenants []identity.Tenant) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TENANT\tSTATUS\tNAME\tREGION\tCELL\tCREATED\tID")
	for _, t := range tenants {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%q\t%s\t%s\t%s\t%s\n", t.Slug, t.Status, t.DisplayName,
			t.ResidencyRegion, t.HomeCell, t.CreatedAt.UTC().Format(time.RFC3339), t.ID)
	}
	if len(tenants) >= listLimit {
		_, _ = fmt.Fprintf(tw, "(showing the newest %d; there may be more)\n", listLimit)
	}
	return tw.Flush()
}
