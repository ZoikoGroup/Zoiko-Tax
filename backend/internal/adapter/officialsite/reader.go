// Package officialsite reads the official pages on the source watch list. It is off
// unless ZTAX_WATCH_AUTO_OFFICIAL turns it on, and on a hosted server unless
// ZTAX_WATCH_AUTO_OFFICIAL_HOSTED allows it there as well. It reads in the same way
// wherever it runs.
//
// It asks for the addresses on the list and for the robots.txt of their sites, and
// for nothing else. It is a guest there: it says who it is, keeps to robots.txt,
// makes one request at a time with a pause before the next to the same site, and
// takes no more than a page may hold. It only ever asks for a page: it keeps no
// cookie, signs in nowhere and fills in no form. A site that refuses it is left
// alone, and the check says that it failed.
package officialsite

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/webhook"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

const (
	// Pack is the watch list whose sources may be read. The approval to read
	// official websites was given for that list.
	Pack = "global-telecom"

	// product is the name robots.txt may address this reader by.
	product = "ZoikoTax-SourceWatch"
	// userAgent says who is asking. It names the company and no person.
	userAgent = product + "/1 (+https://zoikotax.com)"

	// timeout is the longest one request may take, to the last byte.
	timeout = 30 * time.Second
	// pause is the least time between two requests to one site.
	pause = 10 * time.Second
	// longestPause is the longest pause a robots.txt can ask for and be read: the
	// other sources wait meanwhile.
	longestPause = 2 * time.Minute
	// robotsAge is how long a robots.txt is kept to before it is read again.
	robotsAge = time.Hour
	// robotsLimit is the largest robots.txt that is read, in bytes. The standard
	// asks for at least 500 KiB.
	robotsLimit = 512 << 10
	// maxRedirects is how many times one page may send the check on.
	maxRedirects = 5
	// A site that says it is asked too much is left alone for as long as it says,
	// between these two.
	shortestRest, longestRest = time.Hour, 24 * time.Hour
)

var errNotPublic = errors.New("officialsite: the address is not a public one")

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Reader reads official pages, one request at a time.
type Reader struct {
	pages  map[string]*url.URL
	hosts  []string
	limit  int64
	client *http.Client
	clock  clock.Clock
	wait   func(context.Context, time.Duration) error
	lookup func(context.Context, string) error

	// mu is held for the whole of a read, so that there is only ever one request.
	mu    sync.Mutex
	sites map[string]*site
}

// site is what is remembered of one official site.
type site struct {
	pause time.Duration
	// asked is when the last request to it ended.
	asked time.Time
	// rest is until when it is left alone.
	rest   time.Time
	robots map[string]robotsAnswer
}

// robotsAnswer is a host's robots.txt, or why nothing of that host is read.
type robotsAnswer struct {
	robots
	problem string
	at      time.Time
}

var _ port.SourceReader = (*Reader)(nil)

// New builds a reader for the sources of the list, and refuses a list with an
// address it may not read. A page larger than limit bytes is not read.
func New(list watch.List, limit int64, clk clock.Clock) (*Reader, error) {
	// The address is judged where the connection is made, after the name was
	// looked up, so a name that leads into this network is refused too.
	dialer := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error { return onlyPublic(address) }}
	lookup := func(ctx context.Context, host string) error {
		_, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		return err
	}
	return build(list, limit, clk, dialer.DialContext, nil, sleep, lookup)
}

func build(list watch.List, limit int64, clk clock.Clock, dial dialFunc, trust *tls.Config,
	wait func(context.Context, time.Duration) error, lookup func(context.Context, string) error) (*Reader, error) {
	if list.Pack != Pack {
		return nil, fmt.Errorf("officialsite: only the %s watch list may be read from official websites, not %q", Pack, list.Pack)
	}
	r := &Reader{pages: map[string]*url.URL{}, limit: limit, clock: clk, wait: wait, lookup: lookup, sites: map[string]*site{}}
	seen := map[string]bool{}
	for _, src := range list.Sources {
		u, err := url.Parse(src.URL)
		if err != nil || !readable(u) {
			return nil, fmt.Errorf("officialsite: source %q: %q is not the https:// address of a public website", src.ID, src.URL)
		}
		u.Fragment, u.RawFragment = "", ""
		r.pages[src.ID] = u
		if host := hostOf(u); !seen[host] {
			seen[host] = true
			r.hosts = append(r.hosts, host)
		}
	}
	r.client = &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			// No proxy, even one the environment names: the address judged would be
			// the proxy's.
			Proxy:                  nil,
			DialContext:            dial,
			TLSClientConfig:        trust,
			TLSHandshakeTimeout:    timeout,
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		// Where a page sends the check is judged in Read.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return r, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// onlyPublic refuses a connection to this machine, its network or any other
// address that is not a public one, whatever name led to it.
func onlyPublic(address string) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil || localNAT64.Contains(at.Addr()) || webhook.Forbidden(behindNAT64(at.Addr())) {
		return errNotPublic
	}
	return nil
}

// nat64 is how a network without IPv4 writes the IPv4 address of a website that
// has no other (RFC 6052). The last four bytes are that address.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// localNAT64 is the same for a network's own use (RFC 8215). Where the IPv4
// address stands in it is that network's choice, so none is read out of it.
var localNAT64 = netip.MustParsePrefix("64:ff9b:1::/48")

// behindNAT64 is the IPv4 address a NAT64 address leads to, which is the one to
// judge: it may be a private one too. Any other address is returned as it is.
func behindNAT64(ip netip.Addr) netip.Addr {
	if !nat64.Contains(ip) {
		return ip
	}
	b := ip.As16()
	return netip.AddrFrom4([4]byte(b[12:]))
}

func hostOf(u *url.URL) string { return strings.ToLower(u.Hostname()) }

// siteOf is the site an address belongs to: its host, with or without "www.".
func siteOf(u *url.URL) string { return strings.TrimPrefix(hostOf(u), "www.") }

// readable reports whether an address has the shape of an official page's: https
// on its usual port, a public name, and nobody signed in.
func readable(u *url.URL) bool {
	host := hostOf(u)
	_, err := netip.ParseAddr(host)
	return u.Scheme == "https" && u.User == nil && u.Opaque == "" && (u.Port() == "" || u.Port() == "443") && err != nil &&
		strings.Contains(host, ".") && host != "localhost" && !strings.HasSuffix(host, ".localhost")
}

// Reachable reports whether this machine can look up the name of any of the
// sites. It asks no site anything: when it fails the machine is offline, which
// says nothing about them.
func (r *Reader) Reachable(ctx context.Context) error {
	const tries = 3
	err := errors.New("the watch list names no website")
	for _, host := range r.hosts[:min(tries, len(r.hosts))] {
		one, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = r.lookup(one, host)
		cancel()
		if err == nil {
			return nil
		}
	}
	return fmt.Errorf("no official website could be looked up, so this machine may be offline: %w", err)
}

// kinds is the type each format is served as, and what a reason calls it.
var kinds = map[watch.Format]struct{ media, name string }{
	watch.HTML: {"text/html", "a web page"},
	watch.PDF:  {"application/pdf", "a PDF"},
}

// Read reads the official page of a source, at the address the list gives it.
func (r *Reader) Read(ctx context.Context, source string, format watch.Format) watch.Reading {
	kind, known := kinds[format]
	u, listed := r.pages[source]
	if !known || !listed {
		return problem("this source is not one the system may read")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for hop := 0; ; hop++ {
		if text := r.mayAsk(ctx, u); text != "" {
			return problem(text)
		}
		a, text := r.get(ctx, u, kind.media, r.limit)
		if text != "" {
			return problem(text)
		}
		switch {
		case a.status == http.StatusOK:
			if got, _, err := mime.ParseMediaType(a.header.Get("Content-Type")); err != nil || got != kind.media {
				return problem("the website answered with something that is not " + kind.name)
			}
			if len(a.body) == 0 {
				return problem("the page is empty")
			}
			return watch.Reading{Status: a.status, Body: a.body}
		case a.status == http.StatusNotFound || a.status == http.StatusGone:
			return watch.Reading{Status: a.status}
		case a.redirects():
			if hop == maxRedirects {
				return problem("the website kept sending the check from one address to another")
			}
			if u, text = follow(u, a.header.Get("Location")); text != "" {
				return problem(text)
			}
		default:
			return problem(refusal(a.status))
		}
	}
}

// refusal says in words what an answer that is not the page means.
func refusal(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusProxyAuthRequired:
		return "the website asks for a sign-in, and the system never signs in"
	case http.StatusForbidden, http.StatusUnavailableForLegalReasons:
		return fmt.Sprintf("the website refused the system (error %d), and the system does not try to get around that", status)
	case http.StatusTooManyRequests:
		return "the website says it is asked too often (error 429), so the system leaves it alone for now"
	}
	return fmt.Sprintf("the website answered with error %d", status)
}

// follow is the address a page sent the check to, if it is on the same site.
func follow(from *url.URL, location string) (*url.URL, string) {
	to, err := from.Parse(location)
	if location == "" || err != nil {
		return nil, "the website sent the check to an address that is not one"
	}
	to.Fragment, to.RawFragment = "", ""
	if !readable(to) || siteOf(to) != siteOf(from) {
		return nil, "the website sent the check to another website or to an address that is not secure, which is not followed"
	}
	return to, ""
}

func (r *Reader) site(u *url.URL) *site {
	name := siteOf(u)
	if r.sites[name] == nil {
		r.sites[name] = &site{pause: pause, robots: map[string]robotsAnswer{}}
	}
	return r.sites[name]
}

// mayAsk returns why an address may not be asked for, or nothing when it may.
func (r *Reader) mayAsk(ctx context.Context, u *url.URL) string {
	s, host := r.site(u), hostOf(u)
	answer, ok := s.robots[host]
	if !ok || r.clock.Now().Sub(answer.at) >= robotsAge {
		answer = r.readRobots(ctx, host)
		if ctx.Err() != nil {
			// The cell is stopping, which says nothing about the site.
			return "the check was stopped"
		}
		answer.at = r.clock.Now()
		s.robots[host] = answer
		s.pause = max(s.pause, min(answer.delay, longestPause))
	}
	switch {
	case answer.problem != "":
		return answer.problem
	case !answer.allows(u):
		return "the website's robots.txt says that programs may not read this page"
	case answer.delay > longestPause:
		return "the website's robots.txt asks for longer pauses than the system can keep, so the page was not asked for"
	}
	return ""
}

// readRobots reads a host's robots.txt. A host that has none allows everything.
// One whose robots.txt cannot be read is not read at all: it may forbid it.
func (r *Reader) readRobots(ctx context.Context, host string) robotsAnswer {
	const so = ", so the page was not asked for"
	u := &url.URL{Scheme: "https", Host: host, Path: "/robots.txt"}
	for hop := 0; ; hop++ {
		a, text := r.get(ctx, u, "text/plain", robotsLimit)
		if text != "" {
			return robotsAnswer{problem: "robots.txt could not be read (" + text + ")" + so}
		}
		switch {
		case a.status == http.StatusOK:
			// Some sites answer every address with a page, which gives no answer.
			if got, _, err := mime.ParseMediaType(a.header.Get("Content-Type")); err == nil && got == "text/html" {
				return robotsAnswer{problem: "the website answered with a web page in place of its robots.txt" + so}
			}
			return robotsAnswer{robots: parseRobots(string(a.body), product)}
		case a.redirects():
			if hop == maxRedirects {
				return robotsAnswer{problem: "robots.txt could not be read (it kept moving)" + so}
			}
			if u, text = follow(u, a.header.Get("Location")); text != "" {
				return robotsAnswer{problem: "robots.txt could not be read (it is on another website)" + so}
			}
		case a.status == http.StatusUnauthorized || a.status == http.StatusForbidden || a.status == http.StatusTooManyRequests ||
			a.status < 400 || a.status >= 500:
			return robotsAnswer{problem: fmt.Sprintf("robots.txt could not be read (error %d)", a.status) + so}
		default:
			return robotsAnswer{}
		}
	}
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) redirects() bool {
	switch a.status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// get makes one request, after the pause its site is due. The body is read only
// for a 200. The text says why there is no answer.
func (r *Reader) get(ctx context.Context, u *url.URL, accept string, limit int64) (answer, string) {
	s := r.site(u)
	now := r.clock.Now()
	if now.Before(s.rest) {
		return answer{}, "the website asked to be left alone for a while, so it was not asked"
	}
	if early := s.pause - now.Sub(s.asked); !s.asked.IsZero() && early > 0 {
		if err := r.wait(ctx, min(early, s.pause)); err != nil {
			return answer{}, "the check was stopped"
		}
	}
	defer func() { s.asked = r.clock.Now() }()

	// The time limit is held here as well as in the client, so that it can be asked
	// below whether it ran out.
	ctx, cancel := context.WithTimeout(ctx, r.client.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return answer{}, "the address is not one that can be asked for"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		return answer{}, noAnswer(err, "the website did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	a := answer{status: resp.StatusCode, header: resp.Header}
	if a.status == http.StatusTooManyRequests || a.status == http.StatusServiceUnavailable {
		s.rest = r.clock.Now().Add(restFor(resp.Header.Get("Retry-After"), r.clock.Now()))
	}
	if a.status != http.StatusOK {
		return a, ""
	}
	tooLarge := "the page is larger than " + size(limit)
	if resp.ContentLength > limit {
		return answer{}, tooLarge
	}
	// No packing was asked for, and a packed page cannot be compared.
	if packed := resp.Header.Get("Content-Encoding"); packed != "" && !strings.EqualFold(packed, "identity") {
		return answer{}, "the website sent the page packed in a way the system does not read"
	}
	a.body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil {
		// When the time is up the connection says goodbye before it closes, and a
		// website may end its answer in between. That end looks like the real one,
		// but the page may not be whole.
		err = ctx.Err()
	}
	switch {
	case err != nil:
		return answer{}, noAnswer(err, "the page stopped before its end")
	case int64(len(a.body)) > limit:
		return answer{}, tooLarge
	}
	return a, ""
}

// restFor is how long to leave a site alone that sent this Retry-After, which is
// a number of seconds or a time.
func restFor(retryAfter string, now time.Time) time.Duration {
	var asked time.Duration
	// A number too large to read comes back as the largest there is.
	if seconds, err := strconv.ParseInt(strings.TrimSpace(retryAfter), 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		asked = time.Duration(min(max(seconds, 0), int64(longestRest/time.Second))) * time.Second
	} else if at, err := http.ParseTime(retryAfter); err == nil {
		asked = at.Sub(now)
	}
	return min(max(asked, shortestRest), longestRest)
}

// size is a limit in words.
func size(bytes int64) string {
	switch {
	case bytes >= 1<<20 && bytes%(1<<20) == 0:
		return fmt.Sprintf("%d MB", bytes>>20)
	case bytes >= 1<<20 && bytes%(1<<19) == 0:
		return fmt.Sprintf("%d.5 MB", bytes>>20)
	case bytes >= 1<<10 && bytes%(1<<10) == 0:
		return fmt.Sprintf("%d KB", bytes>>10)
	}
	return fmt.Sprintf("%d bytes", bytes)
}

func problem(text string) watch.Reading { return watch.Reading{Problem: text} }

func noAnswer(err error, otherwise string) string {
	var (
		timedOut net.Error
		dns      *net.DNSError
		cert     *tls.CertificateVerificationError
	)
	switch {
	case errors.Is(err, errNotPublic):
		return "the website's name leads to a private address, so it was not contacted"
	case errors.As(err, &cert):
		return "the website could not prove who it is (its certificate is not trusted)"
	case errors.As(err, &timedOut) && timedOut.Timeout():
		return "the website was too slow to answer"
	case errors.As(err, &dns):
		return "the website's name could not be looked up"
	}
	return otherwise
}
