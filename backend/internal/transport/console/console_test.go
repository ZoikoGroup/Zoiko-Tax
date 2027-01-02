package console

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

type fakeTenants struct {
	tenant  identity.Tenant
	history []port.AuditRecord
	acts    []app.OperatorAct
	created []app.ProvisionTenantInput
}

func (f *fakeTenants) ListTenants(context.Context, int) ([]identity.Tenant, error) {
	return []identity.Tenant{f.tenant}, nil
}

func (f *fakeTenants) TenantBySlug(_ context.Context, slug string) (identity.Tenant, []port.AuditRecord, error) {
	if slug != f.tenant.Slug {
		return identity.Tenant{}, nil, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "none")
	}
	return f.tenant, f.history, nil
}

func (f *fakeTenants) ProvisionTenant(_ context.Context, in app.ProvisionTenantInput) (identity.Tenant, identity.User, error) {
	if in.Slug == f.tenant.Slug {
		return identity.Tenant{}, identity.User{}, errs.New(errs.CategoryConflict, errs.ReasonAlreadyExists, "exists")
	}
	f.created = append(f.created, in)
	return identity.Tenant{Slug: in.Slug, DisplayName: in.DisplayName}, identity.User{}, nil
}

func (f *fakeTenants) SetTenantStatus(_ context.Context, _ string, to identity.TenantStatus, by app.OperatorAct) (identity.Tenant, error) {
	f.acts = append(f.acts, by)
	f.tenant.Status = to
	return f.tenant, nil
}

type fakeStaff struct {
	valid  bool
	checks int
	down   bool
}

func (f *fakeStaff) SignIn(_ context.Context, username, password string) (identity.StaffUser, error) {
	f.checks++
	if password != "right" {
		return identity.StaffUser{}, errs.New(errs.CategoryPolicy, errs.ReasonUnauthenticated, "no")
	}
	return identity.StaffUser{Username: username}, nil
}

func (f *fakeStaff) StillValid(context.Context, identity.StaffUser) (bool, error) {
	if f.down {
		return true, errors.New("secret database detail")
	}
	return f.valid, nil
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

type bench struct {
	t       *testing.T
	h       http.Handler
	tenants *fakeTenants
	staff   *fakeStaff
	clock   *fakeClock
	cookie  *http.Cookie
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, staff: &fakeStaff{valid: true}, clock: &fakeClock{t: time.Unix(1_800_000_000, 0)},
		tenants: &fakeTenants{tenant: identity.Tenant{Slug: "acme", DisplayName: "<script>x</script>", Status: identity.TenantActive}}}
	b.h = New(b.tenants, b.staff, b.clock, slog.New(slog.NewTextHandler(io.Discard, nil)), "local", "local-dev", true).Handler()
	return b
}

func (b *bench) do(method, path string, form url.Values, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func (b *bench) signIn() {
	b.t.Helper()
	w := b.do(http.MethodPost, "/sign-in", url.Values{"username": {"jsmith"}, "password": {"right"}})
	if w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 {
		b.t.Fatalf("sign-in: %d", w.Code)
	}
	b.cookie = w.Result().Cookies()[0]
}

func (b *bench) signedOut(w *httptest.ResponseRecorder) {
	b.t.Helper()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sign-in" {
		b.t.Fatalf("got %d to %q, want the sign-in page", w.Code, w.Header().Get("Location"))
	}
}

func TestEveryPageNeedsASession(t *testing.T) {
	b := newBench(t)
	for _, req := range [][2]string{{"GET", "/"}, {"GET", "/new"}, {"POST", "/new"}, {"GET", "/tenants/acme"}, {"POST", "/tenants/acme/status"}} {
		b.signedOut(b.do(req[0], req[1], url.Values{"to": {"SUSPENDED"}, "reason": {"r"}}))
	}
	if len(b.tenants.acts)+len(b.tenants.created) != 0 {
		t.Fatal("an anonymous request changed a tenant")
	}
}

func TestSessionCookieAndPagesAreLockedDown(t *testing.T) {
	b := newBench(t)
	b.signIn()
	if !b.cookie.HttpOnly || !b.cookie.Secure || b.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %+v", b.cookie)
	}
	w := b.do("GET", "/", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "<script>") {
		t.Fatalf("%d: a tenant's name reached the page unescaped", w.Code)
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("no content security policy")
	}
}

func TestSessionsEnd(t *testing.T) {
	for name, end := range map[string]func(*bench){
		"idle":            func(b *bench) { b.clock.t = b.clock.t.Add(sessionIdle) },
		"account changed": func(b *bench) { b.staff.valid = false },
		"signed out":      func(b *bench) { b.do("POST", "/sign-out", nil) },
		"too old": func(b *bench) {
			for range 7 {
				b.clock.t = b.clock.t.Add(10 * time.Minute)
				b.do("GET", "/", nil)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.signIn()
			if w := b.do("GET", "/", nil); w.Code != http.StatusOK {
				t.Fatalf("live session: %d", w.Code)
			}
			end(b)
			b.signedOut(b.do("GET", "/", nil))
		})
	}
}

func TestGuessingIsThrottled(t *testing.T) {
	b := newBench(t)
	guess := func(password string) int {
		return b.do("POST", "/sign-in", url.Values{"username": {"jsmith"}, "password": {password}}).Code
	}
	for range failuresPerUser {
		if code := guess("wrong"); code != http.StatusUnauthorized {
			t.Fatalf("got %d", code)
		}
	}
	if code := guess("right"); code != http.StatusTooManyRequests || b.staff.checks != failuresPerUser {
		t.Fatalf("got %d after %d checks", code, b.staff.checks)
	}
	b.clock.t = b.clock.t.Add(failuresUserReset)
	if code := guess("right"); code != http.StatusSeeOther {
		t.Fatalf("still locked after the window: %d", code)
	}
}

func TestAnotherSiteCannotSubmitForms(t *testing.T) {
	b := newBench(t)
	b.signIn()
	form := url.Values{"to": {"SUSPENDED"}, "reason": {"r"}}
	// The product's own web app is another origin on the same host.
	for _, h := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Origin", "http://localhost:13000"}} {
		if w := b.do("POST", "/tenants/acme/status", form, h...); w.Code != http.StatusForbidden {
			t.Fatalf("%v: %d", h, w.Code)
		}
	}
	if len(b.tenants.acts) != 0 {
		t.Fatal("a cross-origin form changed a tenant")
	}
}

func TestChangesCarryTheSignedInName(t *testing.T) {
	b := newBench(t)
	b.signIn()
	b.do("POST", "/tenants/acme/status", url.Values{"to": {"SUSPENDED"}, "reason": {" unpaid "}, "operator": {"someone-else"}})
	want := app.OperatorAct{Operator: "jsmith", Reason: "unpaid", Channel: app.ChannelConsole}
	if len(b.tenants.acts) != 1 || b.tenants.acts[0] != want {
		t.Fatalf("got %+v", b.tenants.acts)
	}
}

func TestClosingNeedsTheHandleTyped(t *testing.T) {
	b := newBench(t)
	b.signIn()
	form := url.Values{"to": {"CLOSED"}, "reason": {"ended"}, "confirm": {"acne"}}
	if w := b.do("POST", "/tenants/acme/status", form); w.Code != http.StatusUnprocessableEntity || len(b.tenants.acts) != 0 {
		t.Fatalf("%d with %d changes", w.Code, len(b.tenants.acts))
	}
	form.Set("confirm", "acme")
	if w := b.do("POST", "/tenants/acme/status", form); w.Code != http.StatusSeeOther || len(b.tenants.acts) != 1 {
		t.Fatalf("%d with %d changes", w.Code, len(b.tenants.acts))
	}
}

func TestCreateKeepsTheFormButNotThePassword(t *testing.T) {
	b := newBench(t)
	b.signIn()
	form := url.Values{"tenant": {"acme"}, "name": {"Kept Name"}, "adminEmail": {"a@b.example"}, "password": {"hunter2-hunter2"}, "reason": {"r"}}
	w := b.do("POST", "/new", form)
	if body := w.Body.String(); w.Code != http.StatusConflict || !strings.Contains(body, "Kept Name") || strings.Contains(body, "hunter2") {
		t.Fatalf("%d: %s", w.Code, body)
	}
	form.Set("tenant", "globex")
	if w := b.do("POST", "/new", form); w.Code != http.StatusSeeOther || len(b.tenants.created) != 1 || b.tenants.created[0].By.Operator != "jsmith" {
		t.Fatalf("%d, created %+v", w.Code, b.tenants.created)
	}
}

func TestProblemsDoNotLeak(t *testing.T) {
	b := newBench(t)
	b.signIn()
	if w := b.do("GET", "/tenants/nosuch", nil); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
	// A database that cannot be read must not let a session through.
	b.staff.down = true
	if w := b.do("GET", "/", nil); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("%d: %s", w.Code, w.Body)
	}
}
