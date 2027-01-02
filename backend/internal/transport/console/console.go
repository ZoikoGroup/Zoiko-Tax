// Package console serves the tenant console: the web pages staff use to
// create, suspend, reactivate and close tenants.
//
// It is not part of ztax-core and shares nothing with its API. Staff are not
// tenant users, sign in here and nowhere else, and reach tenant metadata
// only: this package is given no repository that can read fiscal data. The
// pages are rendered here and carry no script.
package console

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

const (
	cookieName = "ztax_console"
	// maxForm is far above any form here.
	maxForm = 64 << 10
	// listLimit is the most the tenant register returns in one read.
	listLimit = 500
)

//go:embed assets
var assets embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"when":  func(t time.Time) string { return t.UTC().Format("2 Jan 2006, 15:04 UTC") },
	"lower": func(s identity.TenantStatus) string { return strings.ToLower(string(s)) },
}).ParseFS(assets, "assets/*.html"))

// Tenants is what the console does to tenants.
type Tenants interface {
	ListTenants(ctx context.Context, limit int) ([]identity.Tenant, error)
	TenantBySlug(ctx context.Context, slug string) (identity.Tenant, []port.AuditRecord, error)
	ProvisionTenant(ctx context.Context, in app.ProvisionTenantInput) (identity.Tenant, identity.User, error)
	SetTenantStatus(ctx context.Context, slug string, to identity.TenantStatus, by app.OperatorAct) (identity.Tenant, error)
}

// Staff authenticates staff.
type Staff interface {
	SignIn(ctx context.Context, username, password string) (identity.StaffUser, error)
	StillValid(ctx context.Context, user identity.StaffUser) (bool, error)
}

// Console is the console's HTTP surface.
type Console struct {
	tenants  Tenants
	staff    Staff
	clock    clock.Clock
	log      *slog.Logger
	region   string
	cell     string
	secure   bool
	sessions *sessions
	throttle *throttle
}

// New wires the console. secure marks its cookie Secure, which a browser
// refuses over plain HTTP.
func New(tenants Tenants, staff Staff, clk clock.Clock, log *slog.Logger, region, cell string, secure bool) *Console {
	return &Console{tenants: tenants, staff: staff, clock: clk, log: log, region: region, cell: cell, secure: secure,
		sessions: newSessions(), throttle: newThrottle()}
}

// Handler returns the console's routes.
func (c *Console) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, assets, "assets/style.css")
	})
	mux.HandleFunc("GET /sign-in", c.signInPage)
	mux.HandleFunc("POST /sign-in", c.signIn)
	mux.HandleFunc("POST /sign-out", c.signOut)
	mux.HandleFunc("GET /{$}", c.signedIn(c.list))
	mux.HandleFunc("GET /new", c.signedIn(c.newPage))
	mux.HandleFunc("POST /new", c.signedIn(c.create))
	mux.HandleFunc("GET /tenants/{slug}", c.signedIn(c.tenant))
	mux.HandleFunc("POST /tenants/{slug}/status", c.signedIn(c.setStatus))

	// A form another site submits is refused by its Origin or Sec-Fetch-Site
	// header; the Strict cookie is the second wall.
	guarded := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		guarded.ServeHTTP(w, r)
	})
}

// visit is one signed-in request.
type visit struct {
	staff identity.StaffUser
	token identity.SessionToken
}

func (v visit) act(reason string) app.OperatorAct {
	return app.OperatorAct{Operator: v.staff.Username, Reason: strings.TrimSpace(reason), Channel: app.ChannelConsole}
}

// signedIn runs next for a live session, and sends anyone else to sign in.
// The account is read on every request, so disabling it or changing its
// password takes effect at once.
func (c *Console) signedIn(next func(http.ResponseWriter, *http.Request, visit)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := tokenOf(r)
		if ok {
			var user identity.StaffUser
			if user, ok = c.sessions.use(token, c.clock.Now()); ok {
				valid, err := c.staff.StillValid(r.Context(), user)
				if err != nil {
					c.fail(w, r, err)
					return
				}
				if valid {
					next(w, r, visit{staff: user, token: token})
					return
				}
				c.sessions.close(token)
			}
		}
		http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
	}
}

func tokenOf(r *http.Request) (identity.SessionToken, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return identity.SessionToken{}, false
	}
	token, err := identity.ParseSessionToken(cookie.Value)
	return token, err == nil
}

func (c *Console) setCookie(w http.ResponseWriter, value string, maxAge int) {
	// #nosec G124 -- HttpOnly and SameSite=Strict are unconditional; Secure is
	// off only where configuration says so, which config.Load refuses outside
	// development.
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: c.secure, SameSite: http.SameSiteStrictMode})
}

// page is what every template is given.
type page struct {
	Title  string
	Staff  string
	Region string
	Cell   string
	Notice string
	Error  string
	Data   any
}

func (c *Console) render(w http.ResponseWriter, status int, name string, p page) {
	p.Region, p.Cell = c.region, c.cell
	var b strings.Builder
	if err := pages.ExecuteTemplate(&b, name, p); err != nil {
		c.log.Error("console page failed to render", "page", name, "error", err.Error())
		http.Error(w, "The page could not be shown.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(b.String()))
}

// describe turns an error into a status and a sentence. Only an errs.Error's
// Detail is shown; its cause goes to the log.
func (c *Console) describe(err error) (int, string) {
	var e *errs.Error
	if !errors.As(err, &e) {
		c.log.Error("console request failed", "error", err.Error())
		return http.StatusInternalServerError, "Something went wrong. Nothing was changed."
	}
	switch e.Category {
	case errs.CategoryValidation:
		return http.StatusUnprocessableEntity, e.Detail
	case errs.CategoryConflict:
		if e.Reason == errs.ReasonAlreadyExists {
			return http.StatusConflict, "A tenant with that handle already exists."
		}
		return http.StatusConflict, e.Detail
	case errs.CategoryNotFound:
		return http.StatusNotFound, "There is no such tenant in this cell."
	case errs.CategoryUnavailable:
		c.log.Error("console request failed", "error", err.Error())
		return http.StatusServiceUnavailable, "The database could not be reached. Try again."
	default:
		c.log.Error("console request failed", "error", err.Error())
		return http.StatusInternalServerError, "Something went wrong. Nothing was changed."
	}
}

func (c *Console) fail(w http.ResponseWriter, _ *http.Request, err error) {
	status, detail := c.describe(err)
	c.render(w, status, "error.html", page{Title: "Problem", Error: detail})
}

func (c *Console) signInPage(w http.ResponseWriter, _ *http.Request) {
	c.render(w, http.StatusOK, "sign-in.html", page{Title: "Sign in"})
}

func (c *Console) signIn(w http.ResponseWriter, r *http.Request) {
	username, password := strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("password")
	refuse := func(status int, message string) {
		c.render(w, status, "sign-in.html", page{Title: "Sign in", Error: message, Data: username})
	}
	const wrong = "The username or password is not right."
	if identity.ValidateStaffUsername(username) != nil || password == "" || len(password) > identity.MaxPasswordLength {
		refuse(http.StatusUnauthorized, wrong)
		return
	}

	c.throttle.Lock()
	defer c.throttle.Unlock()
	now := c.clock.Now()
	if !c.throttle.allowed(username, now) {
		refuse(http.StatusTooManyRequests, "Too many failed sign-ins. Wait 15 minutes and try again.")
		return
	}
	user, err := c.staff.SignIn(r.Context(), username, password)
	if err != nil {
		if errs.IsCategory(err, errs.CategoryPolicy) {
			c.throttle.failed(username, now)
			refuse(http.StatusUnauthorized, wrong)
			return
		}
		c.fail(w, r, err)
		return
	}
	c.throttle.succeeded(username)
	token, err := c.sessions.open(user, now)
	if err != nil {
		c.fail(w, r, err)
		return
	}
	c.setCookie(w, token.Cookie(), int(sessionMax.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (c *Console) signOut(w http.ResponseWriter, r *http.Request) {
	if token, ok := tokenOf(r); ok {
		c.sessions.close(token)
	}
	c.setCookie(w, "", -1)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

type listData struct {
	Tenants   []identity.Tenant
	Counts    map[string]int
	Total     int
	Query     string
	Status    string
	Truncated bool
}

func (c *Console) list(w http.ResponseWriter, r *http.Request, v visit) {
	all, err := c.tenants.ListTenants(r.Context(), listLimit)
	if err != nil {
		c.fail(w, r, err)
		return
	}
	d := listData{Counts: map[string]int{}, Total: len(all), Truncated: len(all) >= listLimit,
		Query: strings.TrimSpace(r.URL.Query().Get("q")), Status: r.URL.Query().Get("status")}
	q := strings.ToLower(d.Query)
	for _, t := range all {
		d.Counts[string(t.Status)]++
		if (d.Status == "" || d.Status == string(t.Status)) &&
			(strings.Contains(t.Slug, q) || strings.Contains(strings.ToLower(t.DisplayName), q)) {
			d.Tenants = append(d.Tenants, t)
		}
	}
	c.render(w, http.StatusOK, "list.html", page{Title: "Tenants", Staff: v.staff.Username,
		Notice: c.sessions.takeNotice(v.token), Data: d})
}

type newForm struct{ Slug, Name, AdminEmail, AdminName, Reason string }

func (c *Console) newPage(w http.ResponseWriter, _ *http.Request, v visit) {
	c.render(w, http.StatusOK, "new.html", page{Title: "New tenant", Staff: v.staff.Username, Data: newForm{}})
}

func (c *Console) create(w http.ResponseWriter, r *http.Request, v visit) {
	field := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	f := newForm{Slug: field("tenant"), Name: field("name"), AdminEmail: field("adminEmail"),
		AdminName: field("adminName"), Reason: field("reason")}
	refuse := func(status int, message string) {
		c.render(w, status, "new.html", page{Title: "New tenant", Staff: v.staff.Username, Error: message, Data: f})
	}
	if f.Name == "" || utf8.RuneCountInString(f.Name) > 200 || utf8.RuneCountInString(f.AdminName) > 200 {
		refuse(http.StatusUnprocessableEntity, "Give the tenant a name of up to 200 characters.")
		return
	}
	if f.AdminName == "" {
		f.AdminName = f.AdminEmail
	}
	by := v.act(f.Reason)
	tenant, _, err := c.tenants.ProvisionTenant(r.Context(), app.ProvisionTenantInput{
		Slug: f.Slug, DisplayName: f.Name, AdminEmail: f.AdminEmail, AdminName: f.AdminName,
		AdminPasswordProvider: app.StaticPassword(r.PostFormValue("password")), By: &by,
	})
	if err != nil {
		status, detail := c.describe(err)
		refuse(status, detail)
		return
	}
	c.sessions.setNotice(v.token, "Created "+tenant.DisplayName+". Its administrator can sign in now.")
	http.Redirect(w, r, "/tenants/"+tenant.Slug, http.StatusSeeOther)
}

// act is one line of a tenant's history.
type act struct {
	When                            time.Time
	What, Operator, Reason, Channel string
}

type tenantData struct {
	Tenant                              identity.Tenant
	History                             []act
	CanSuspend, CanReactivate, CanClose bool
}

func (c *Console) tenant(w http.ResponseWriter, r *http.Request, v visit) {
	c.tenantPage(w, r, v, http.StatusOK, "")
}

func (c *Console) tenantPage(w http.ResponseWriter, r *http.Request, v visit, status int, problem string) {
	t, records, err := c.tenants.TenantBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		c.fail(w, r, err)
		return
	}
	d := tenantData{Tenant: t, CanSuspend: t.Status.CanBecome(identity.TenantSuspended),
		CanReactivate: t.Status.CanBecome(identity.TenantActive), CanClose: t.Status.CanBecome(identity.TenantClosed)}
	for _, rec := range records {
		d.History = append(d.History, toAct(rec))
	}
	c.render(w, status, "tenant.html", page{Title: t.DisplayName, Staff: v.staff.Username, Error: problem,
		Notice: c.sessions.takeNotice(v.token), Data: d})
}

func toAct(rec port.AuditRecord) act {
	var detail struct{ To, Operator, Reason, Channel string }
	// A record that does not decode still shows that something happened.
	_ = json.Unmarshal(rec.Detail, &detail)
	a := act{When: rec.RecordedAt, What: "Created", Operator: detail.Operator, Reason: detail.Reason}
	switch identity.TenantStatus(detail.To) {
	case identity.TenantSuspended:
		a.What = "Suspended"
	case identity.TenantActive:
		a.What = "Reactivated"
	case identity.TenantClosed:
		a.What = "Closed"
	}
	switch app.Channel(detail.Channel) {
	case app.ChannelConsole:
		a.Channel = "console"
	case app.ChannelCLI:
		a.Channel = "command line, name not verified"
	}
	if a.Operator == "" {
		a.Operator, a.Reason = "System", "Set up from configuration at startup"
	}
	return a
}

func (c *Console) setStatus(w http.ResponseWriter, r *http.Request, v visit) {
	slug, to := r.PathValue("slug"), identity.TenantStatus(r.PostFormValue("to"))
	if !slices.Contains([]identity.TenantStatus{identity.TenantActive, identity.TenantSuspended, identity.TenantClosed}, to) {
		c.tenantPage(w, r, v, http.StatusUnprocessableEntity, "That is not a status a tenant can have.")
		return
	}
	if to == identity.TenantClosed && strings.TrimSpace(r.PostFormValue("confirm")) != slug {
		c.tenantPage(w, r, v, http.StatusUnprocessableEntity,
			"The tenant was not closed. Closing is permanent, so type the handle "+slug+" exactly to confirm.")
		return
	}
	t, err := c.tenants.SetTenantStatus(r.Context(), slug, to, v.act(r.PostFormValue("reason")))
	if err != nil {
		status, detail := c.describe(err)
		if status == http.StatusNotFound {
			c.fail(w, r, err)
			return
		}
		c.tenantPage(w, r, v, status, detail)
		return
	}
	c.sessions.setNotice(v.token, t.DisplayName+" is now "+strings.ToLower(string(t.Status))+".")
	http.Redirect(w, r, "/tenants/"+t.Slug, http.StatusSeeOther)
}
