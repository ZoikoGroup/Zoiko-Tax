package officialsite

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
)

// No test here contacts a website. Every name leads to a server in the test.

const (
	page  = "<html><body>186-e</body></html>"
	limit = 1000
)

// web is a pretend internet: one local server that answers for every name.
type web struct {
	t      *testing.T
	server *httptest.Server
	trust  *tls.Config

	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
	asked []string
	open  int
	pages map[string]http.HandlerFunc
}

func (w *web) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *web) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *web) wait(ctx context.Context, d time.Duration) error {
	w.mu.Lock()
	w.waits = append(w.waits, d)
	w.mu.Unlock()
	w.pass(d)
	return ctx.Err()
}

// dial leads every name to the test's server.
func (w *web) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if _, p, err := net.SplitHostPort(address); err != nil || p != "443" {
		w.t.Errorf("connected to %s", address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, w.server.Listener.Addr().String())
}

// log is what was asked for since the last time, in order.
func (w *web) log() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	got := w.asked
	w.asked = nil
	return got
}

// newWeb serves pages by host and path. A robots.txt nobody wrote is not there.
func newWeb(t *testing.T, pages map[string]http.HandlerFunc) *web {
	t.Helper()
	w := &web{t: t, pages: pages, now: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}
	w.server = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.asked = append(w.asked, r.Host+r.URL.RequestURI())
		w.open++
		if w.open > 1 {
			t.Error("two requests at once")
		}
		serve := w.pages[r.Host+r.URL.Path]
		w.mu.Unlock()
		defer func() { w.mu.Lock(); w.open--; w.mu.Unlock() }()
		if r.Method != http.MethodGet || r.ContentLength > 0 || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
			r.Header.Get("User-Agent") != userAgent || strings.Contains(r.Header.Get("User-Agent"), "@") {
			t.Errorf("asked %s with %v", r.Method, r.Header)
		}
		if serve == nil {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		serve(rw, r)
	}))
	w.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"*.example", "*.gov.example", "law.example", "www.law.example"}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	w.server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	w.server.StartTLS()
	t.Cleanup(w.server.Close)
	w.trust = &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}
	w.trust.RootCAs.AddCert(cert)
	return w
}

func listOf(urls map[string]string) watch.List {
	l := watch.List{Pack: Pack}
	for id, u := range urls {
		l.Sources = append(l.Sources, watch.Source{ID: id, URL: u, Format: watch.HTML})
	}
	return l
}

func (w *web) reader(urls map[string]string) *Reader {
	w.t.Helper()
	r, err := build(listOf(urls), limit, w, w.dial, w.trust, w.wait, func(context.Context, string) error { return nil })
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func html(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}
}

func plain(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, body)
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func to(location string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	}
}

const lawURL = "https://www.law.example/tax/186-e?v=1"

// Whatever a site answers, only the page itself is taken for the page, and
// anything else is a failed check with a reason a person can read.
func TestReadingSaysWhatWentWrong(t *testing.T) {
	hangUp := func(w http.ResponseWriter, _ *http.Request) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = c.Close()
		}
	}
	const at, robotsAt = "www.law.example/tax/186-e", "www.law.example/robots.txt"
	for name, tc := range map[string]struct {
		pages   map[string]http.HandlerFunc
		status  int
		problem string
		// asked is how many requests were made, the robots.txt among them.
		asked int
	}{
		"the page":    {map[string]http.HandlerFunc{at: html(page)}, 200, "", 2},
		"not there":   {map[string]http.HandlerFunc{}, 404, "", 2},
		"gone":        {map[string]http.HandlerFunc{at: status(410)}, 410, "", 2},
		"sign-in":     {map[string]http.HandlerFunc{at: status(401)}, 0, "never signs in", 2},
		"blocked":     {map[string]http.HandlerFunc{at: status(403)}, 0, "refused the system (error 403)", 2},
		"too often":   {map[string]http.HandlerFunc{at: status(429)}, 0, "asked too often", 2},
		"error":       {map[string]http.HandlerFunc{at: status(500)}, 0, "error 500", 2},
		"no content":  {map[string]http.HandlerFunc{at: status(204)}, 0, "error 204", 2},
		"not changed": {map[string]http.HandlerFunc{at: status(304)}, 0, "error 304", 2},
		"empty":       {map[string]http.HandlerFunc{at: html("")}, 0, "empty", 2},
		"not a page":  {map[string]http.HandlerFunc{at: plain(page)}, 0, "not a web page", 2},
		"packed": {map[string]http.HandlerFunc{at: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			html(page)(w, r)
		}}, 0, "packed", 2},
		"too large, and says so": {map[string]http.HandlerFunc{at: html(strings.Repeat("x", limit+1))}, 0, "larger than 1000 bytes", 2},
		"too large, and does not say so": {map[string]http.HandlerFunc{at: func(w http.ResponseWriter, r *http.Request) {
			html(strings.Repeat("x", limit))(w, r)
			_ = http.NewResponseController(w).Flush()
			_, _ = io.WriteString(w, "x")
		}}, 0, "larger than 1000 bytes", 2},
		"as large as allowed": {map[string]http.HandlerFunc{at: html(strings.Repeat("x", limit))}, 200, "", 2},
		"cut off": {map[string]http.HandlerFunc{at: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "90")
			html(page)(w, r)
			_ = http.NewResponseController(w).Flush()
			hangUp(w, r)
		}}, 0, "stopped before its end", 2},
		"no answer": {map[string]http.HandlerFunc{at: hangUp}, 0, "did not answer", 2},

		"moved on the same site":                    {map[string]http.HandlerFunc{at: to("/new"), "www.law.example/new": html(page)}, 200, "", 3},
		"moved to the bare name":                    {map[string]http.HandlerFunc{at: to("https://law.example/new"), "law.example/new": html(page)}, 200, "", 4},
		"moved to another site":                     {map[string]http.HandlerFunc{at: to("https://other.example/"), "other.example/": html(page)}, 0, "another website", 2},
		"moved to another office of the same state": {map[string]http.HandlerFunc{at: to("https://tax.law.example/")}, 0, "another website", 2},
		"moved to a name that looks alike":          {map[string]http.HandlerFunc{at: to("https://www.law.example.evil.example/")}, 0, "another website", 2},
		"moved off https":                           {map[string]http.HandlerFunc{at: to("http://www.law.example/new")}, 0, "not secure", 2},
		"moved to another port":                     {map[string]http.HandlerFunc{at: to("https://www.law.example:8443/")}, 0, "not secure", 2},
		"moved to a sign-in in the address":         {map[string]http.HandlerFunc{at: to("https://a:b@www.law.example/")}, 0, "not secure", 2},
		"moved to this machine":                     {map[string]http.HandlerFunc{at: to("https://127.0.0.1/")}, 0, "another website", 2},
		"moved nowhere":                             {map[string]http.HandlerFunc{at: to("")}, 0, "address that is not one", 2},
		"moved in a circle":                         {map[string]http.HandlerFunc{at: to(lawURL)}, 0, "from one address to another", 2 + maxRedirects},
		"moved to where robots.txt forbids": {map[string]http.HandlerFunc{at: to("/private/x"), "www.law.example/private/x": html(page),
			robotsAt: plain("User-agent: *\nDisallow: /private")}, 0, "robots.txt says", 2},

		"robots.txt forbids it":        {map[string]http.HandlerFunc{at: html(page), robotsAt: plain("User-agent: *\nDisallow: /tax")}, 0, "robots.txt says", 1},
		"robots.txt forbids the query": {map[string]http.HandlerFunc{at: html(page), robotsAt: plain("User-agent: *\nDisallow: /*?v=")}, 0, "robots.txt says", 1},
		"robots.txt allows it":         {map[string]http.HandlerFunc{at: html(page), robotsAt: plain("User-agent: *\nDisallow: /x")}, 200, "", 2},
		"robots.txt is broken":         {map[string]http.HandlerFunc{at: html(page), robotsAt: status(500)}, 0, "robots.txt could not be read (error 500)", 1},
		"robots.txt is refused":        {map[string]http.HandlerFunc{at: html(page), robotsAt: status(403)}, 0, "robots.txt could not be read (error 403)", 1},
		"robots.txt does not answer":   {map[string]http.HandlerFunc{at: html(page), robotsAt: hangUp}, 0, "robots.txt could not be read (the website did not answer)", 1},
		"robots.txt is a web page":     {map[string]http.HandlerFunc{at: html(page), robotsAt: html(page)}, 0, "in place of its robots.txt", 1},
		"robots.txt is endless":        {map[string]http.HandlerFunc{at: html(page), robotsAt: plain(strings.Repeat("#", robotsLimit+1))}, 0, "larger than 512 KB", 1},
		"robots.txt is elsewhere":      {map[string]http.HandlerFunc{at: html(page), robotsAt: to("https://other.example/robots.txt")}, 0, "it is on another website", 1},
		"robots.txt moves in a circle": {map[string]http.HandlerFunc{at: html(page), robotsAt: to("/robots.txt")}, 0, "it kept moving", 1 + maxRedirects},
		"robots.txt moved nearby": {map[string]http.HandlerFunc{at: html(page), robotsAt: to("https://law.example/robots.txt"),
			"law.example/robots.txt": plain("User-agent: *\nDisallow: /")}, 0, "robots.txt says", 2},
		"robots.txt asks for hours": {map[string]http.HandlerFunc{at: html(page), robotsAt: plain("User-agent: *\nCrawl-delay: 3600")}, 0, "longer pauses", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWeb(t, tc.pages)
			got := w.reader(map[string]string{"ny": lawURL}).Read(context.Background(), "ny", watch.HTML)
			if got.Status != tc.status || (tc.problem == "") != (got.Problem == "") || !strings.Contains(got.Problem, tc.problem) ||
				(got.Status == 200) != (len(got.Body) > 0) {
				t.Errorf("status %d, problem %q, %d bytes", got.Status, got.Problem, len(got.Body))
			}
			// The contract holds a reason to 200 characters.
			if len(got.Problem) > 200 {
				t.Errorf("a reason of %d characters: %s", len(got.Problem), got.Problem)
			}
			if asked := w.log(); len(asked) != tc.asked || asked[0] != robotsAt {
				t.Errorf("asked for %v, want %d requests", asked, tc.asked)
			}
		})
	}
}

func TestASlowSiteIsGivenUpOn(t *testing.T) {
	for name, slow := range map[string]http.HandlerFunc{
		"slow to start": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"slow in the middle": func(w http.ResponseWriter, r *http.Request) {
			html(page)(w, r)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		},
	} {
		w := newWeb(t, map[string]http.HandlerFunc{"law.example/a": slow})
		r := w.reader(map[string]string{"a": "https://law.example/a"})
		if r.client.Timeout != timeout {
			t.Fatal("a request has no time limit")
		}
		r.client.Timeout = 500 * time.Millisecond
		if got := r.Read(context.Background(), "a", watch.HTML); !strings.Contains(got.Problem, "too slow") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// slowToClose is a connection that takes a moment to close once it has said goodbye,
// as one does on a busy machine.
type slowToClose struct{ net.Conn }

func (c slowToClose) Close() error {
	time.Sleep(200 * time.Millisecond)
	return c.Conn.Close()
}

// When the time is up the check says goodbye to the website before it closes the
// connection. A website that ends its answer at that moment has not sent all of it,
// though the end looks like any other.
func TestAnAnswerThatEndsWhenTheTimeIsUpIsNotTaken(t *testing.T) {
	half := func(start http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			start(w, r)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}
	}
	for name, pages := range map[string]map[string]http.HandlerFunc{
		"half a page":       {"law.example/a": half(html("<html><body>186"))},
		"half a robots.txt": {"law.example/a": html(page), "law.example/robots.txt": half(plain("User-agent: *\n"))},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWeb(t, pages)
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				c, err := w.dial(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return slowToClose{c}, nil
			}
			r, err := build(listOf(map[string]string{"a": "https://law.example/a"}), limit, w, dial, w.trust, w.wait,
				func(context.Context, string) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			r.client.Timeout = 500 * time.Millisecond
			if got := r.Read(context.Background(), "a", watch.HTML); !strings.Contains(got.Problem, "too slow") || got.Status != 0 || got.Body != nil {
				t.Errorf("status %d, problem %q, body %q", got.Status, got.Problem, got.Body)
			}
		})
	}
}

// The sites are asked one request at a time, with a pause between two to one site.
func TestASiteIsNotHurried(t *testing.T) {
	w := newWeb(t, map[string]http.HandlerFunc{
		"www.law.example/a": html(page), "law.example/b": html(page), "slow.gov.example/a": html(page), "slow.gov.example/b": html(page),
		"slow.gov.example/robots.txt": plain("User-agent: *\nCrawl-delay: 45"),
	})
	r := w.reader(map[string]string{"a": "https://www.law.example/a", "b": "https://law.example/b",
		"s1": "https://slow.gov.example/a", "s2": "https://slow.gov.example/b"})
	read := func(id string) {
		t.Helper()
		if got := r.Read(context.Background(), id, watch.HTML); got.Status != 200 {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	waited := func(want ...time.Duration) {
		t.Helper()
		if !slices.Equal(w.waits, want) {
			t.Errorf("waited %v, want %v", w.waits, want)
		}
		w.waits = nil
	}
	read("a")
	waited(pause)
	// The name with and without www. is one site, with a robots.txt for each.
	read("b")
	waited(pause, pause)
	// Another site is not kept waiting, and one that asks for longer pauses gets them.
	read("s1")
	waited(45 * time.Second)
	w.pass(5 * time.Second)
	read("s2")
	waited(40 * time.Second)
	if got, want := w.log(), []string{"www.law.example/robots.txt", "www.law.example/a", "law.example/robots.txt", "law.example/b",
		"slow.gov.example/robots.txt", "slow.gov.example/a", "slow.gov.example/b"}; !slices.Equal(got, want) {
		t.Errorf("asked for %v", got)
	}
	// robots.txt is read again after a while, and what it says then counts.
	w.pages["slow.gov.example/robots.txt"] = plain("User-agent: *\nDisallow: /")
	w.pass(robotsAge)
	if got := r.Read(context.Background(), "s1", watch.HTML); !strings.Contains(got.Problem, "robots.txt says") {
		t.Errorf("after robots.txt changed: %+v", got)
	}

	// Several readers at once still ask one thing at a time (newWeb checks).
	var all sync.WaitGroup
	for _, id := range []string{"a", "b", "a", "b"} {
		all.Add(1)
		go func() {
			defer all.Done()
			if got := r.Read(context.Background(), id, watch.HTML); got.Status != 200 {
				t.Errorf("%s: %+v", id, got)
			}
		}()
	}
	all.Wait()
}

// A site that says it is asked too much is not asked for its other pages either.
func TestASiteThatAsksToBeLeftAloneIs(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		w := newWeb(t, map[string]http.HandlerFunc{"law.example/b": html(page), "law.example/a": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7200")
			w.WriteHeader(code)
		}})
		r := w.reader(map[string]string{"a": "https://law.example/a", "b": "https://law.example/b"})
		if got := r.Read(context.Background(), "a", watch.HTML); got.Problem == "" {
			t.Fatalf("%d: %+v", code, got)
		}
		w.log()
		w.pass(2*time.Hour - time.Minute)
		if got := r.Read(context.Background(), "b", watch.HTML); !strings.Contains(got.Problem, "left alone") || len(w.log()) != 0 {
			t.Errorf("%d: too soon: %+v", code, got)
		}
		w.pass(2 * time.Hour)
		if got := r.Read(context.Background(), "b", watch.HTML); got.Status != 200 {
			t.Errorf("%d: later: %+v", code, got)
		}
	}
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	for header, want := range map[string]time.Duration{"": time.Hour, "5": time.Hour, "-5": time.Hour, "7200": 2 * time.Hour, "99999999999": 24 * time.Hour, "99999999999999999999999": 24 * time.Hour,
		"soon": time.Hour, now.Add(3 * time.Hour).Format(http.TimeFormat): 3 * time.Hour, now.AddDate(1, 0, 0).Format(http.TimeFormat): 24 * time.Hour} {
		if got := restFor(header, now); got != want {
			t.Errorf("Retry-After %q = %v, want %v", header, got, want)
		}
	}
}

// Only what is on the list can be asked for, and only under a public name.
func TestOnlyTheListIsRead(t *testing.T) {
	w := newWeb(t, nil)
	r := w.reader(map[string]string{"a": "https://law.example/a"})
	for _, id := range []string{"", "b", "https://law.example/a", "../a"} {
		if got := r.Read(context.Background(), id, watch.HTML); got.Problem == "" {
			t.Errorf("%q was read", id)
		}
	}
	if got := r.Read(context.Background(), "a", "DOC"); got.Problem == "" {
		t.Error("a kind nobody knows was read")
	}
	if got := w.log(); len(got) != 0 {
		t.Errorf("asked for %v", got)
	}
	for _, u := range []string{"http://law.example/", "https://localhost/", "https://a.localhost/", "https://127.0.0.1/", "https://8.8.8.8/",
		"https://[::1]/", "https://intranet/", "https://user@law.example/", "https://law.example:8443/", "ftp://law.example/", "https://", "https://%zz"} {
		if _, err := New(listOf(map[string]string{"a": u}), limit, clock.System{}); err == nil {
			t.Errorf("%s was accepted", u)
		}
	}
	other := listOf(map[string]string{"a": "https://law.example/"})
	other.Pack = "another-pack"
	if _, err := New(other, limit, clock.System{}); err == nil {
		t.Error("another list was accepted")
	}
	raw, err := os.ReadFile("../../../../content/watch/global-telecom.json")
	if err != nil {
		t.Fatal(err)
	}
	official, err := watch.ParseList(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := New(official, limit, clock.System{}); err != nil || len(r.pages) != len(official.Sources) {
		t.Errorf("the watch list: %v", err)
	}
}

// The name is not trusted: the address behind it is looked at when connecting.
func TestAPrivateAddressIsNeverContacted(t *testing.T) {
	for address, ok := range map[string]bool{
		"8.8.8.8:443": true, "[2606:4700::1111]:443": true,
		"127.0.0.1:443": false, "[::1]:443": false, "10.1.2.3:443": false, "172.18.0.4:443": false, "192.168.65.254:443": false, "100.64.0.1:443": false,
		"169.254.169.254:443": false, "0.0.0.0:443": false, "[::ffff:127.0.0.1]:443": false, "[fd00::1]:443": false, "[fe80::1]:443": false, "nonsense": false,
		// NAT64 is judged by the IPv4 address in it.
		"[64:ff9b::808:808]:443": true, "[64:ff9b::a01:203]:443": false, "[64:ff9b::7f00:1]:443": false, "[64:ff9b::a9fe:a9fe]:443": false,
		"[64:ff9b:1::808:808]:443": false,
	} {
		if got := onlyPublic(address) == nil; got != ok {
			t.Errorf("%s allowed = %v", address, got)
		}
	}
	// The reader New builds, led to a server on this machine by its name.
	contacted := false
	local := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted = true }))
	defer local.Close()
	r, err := New(listOf(map[string]string{"a": "https://law.example/a"}), limit, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	transport := r.client.Transport.(*http.Transport)
	guarded := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return guarded(ctx, network, local.Listener.Addr().String())
	}
	if got := r.Read(context.Background(), "a", watch.HTML); !strings.Contains(got.Problem, "private address") || contacted {
		t.Errorf("a name that leads here: %+v, contacted %v", got, contacted)
	}
	if transport.Proxy != nil || r.client.Jar != nil {
		t.Error("a proxy or cookies are used")
	}
}

func TestACertificateNobodyVouchesForIsRefused(t *testing.T) {
	w := newWeb(t, map[string]http.HandlerFunc{"law.example/a": html(page)})
	w.trust = &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}
	if got := w.reader(map[string]string{"a": "https://law.example/a"}).Read(context.Background(), "a", watch.HTML); !strings.Contains(got.Problem, "certificate") {
		t.Errorf("%+v", got)
	}
}

func TestAPDFIsTakenOnlyForAPDF(t *testing.T) {
	w := newWeb(t, map[string]http.HandlerFunc{"law.example/a.pdf": func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = io.WriteString(w, "%PDF-1.4")
	}, "law.example/b.pdf": html(page)})
	r := w.reader(map[string]string{"a": "https://law.example/a.pdf", "b": "https://law.example/b.pdf"})
	if got := r.Read(context.Background(), "a", watch.PDF); string(got.Body) != "%PDF-1.4" {
		t.Errorf("%+v", got)
	}
	if got := r.Read(context.Background(), "b", watch.PDF); !strings.Contains(got.Problem, "not a PDF") {
		t.Errorf("%+v", got)
	}
}

// Being offline is found out without asking any site.
func TestReachableAsksNoSite(t *testing.T) {
	w := newWeb(t, nil)
	r := w.reader(map[string]string{"a": "https://a.example/", "b": "https://b.example/", "c": "https://c.example/", "d": "https://d.example/"})
	looked, offline := 0, errors.New("no such host")
	r.lookup = func(context.Context, string) error { looked++; return offline }
	if err := r.Reachable(context.Background()); !errors.Is(err, offline) || looked != 3 {
		t.Errorf("offline: %v after %d names", err, looked)
	}
	r.lookup = func(context.Context, string) error { return nil }
	if err := r.Reachable(context.Background()); err != nil {
		t.Error(err)
	}
	if got := w.log(); len(got) != 0 {
		t.Errorf("asked for %v", got)
	}
}

// A check that is stopped remembers nothing against the site.
func TestStoppingIsNotTheSitesFault(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	w := newWeb(t, map[string]http.HandlerFunc{"law.example/a": html(page), "law.example/robots.txt": func(http.ResponseWriter, *http.Request) { stop() }})
	r := w.reader(map[string]string{"a": "https://law.example/a"})
	if got := r.Read(ctx, "a", watch.HTML); got.Problem == "" {
		t.Errorf("stopped: %+v", got)
	}
	delete(w.pages, "law.example/robots.txt")
	if got := r.Read(context.Background(), "a", watch.HTML); got.Status != 200 {
		t.Errorf("started again: %+v", got)
	}
}

func TestSleepStopsWithTheCell(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if err := sleep(context.Background(), time.Millisecond); err != nil {
		t.Error(err)
	}
}

func TestTheLimitIsNamedInWords(t *testing.T) {
	for bytes, want := range map[int64]string{100: "100 bytes", 512 << 10: "512 KB", 2 << 20: "2 MB", 5 << 19: "2.5 MB", 2<<20 + 1: strconv.Itoa(2<<20+1) + " bytes"} {
		if got := size(bytes); got != want {
			t.Errorf("%d = %q", bytes, got)
		}
	}
}
