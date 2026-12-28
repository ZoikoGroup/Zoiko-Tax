// Package testsite reads the pages of a test website on the developer's own
// machine, for the automatic source watch.
//
// It cannot reach a real website. The site is one of a few names that mean this
// machine, the address behind the name is checked again when the connection is
// made, no redirect is followed and no proxy is used. It is never given a
// source's official address: it asks for the source by its id.
package testsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// Timeout is the longest one page may take, from the first connection to the last
// byte. It is shorter than the database lets a transaction wait (15 seconds),
// because one is open while the page is read.
const Timeout = 8 * time.Second

// Hosts are the names a test site may have: this machine, this machine as a
// container sees it, and the container of the local trial.
var Hosts = []string{"localhost", "127.0.0.1", "::1", "host.docker.internal", "watch-test-site"}

var errNotLocal = errors.New("testsite: the address is not on this machine or its private network")

// Reader reads the test site.
type Reader struct {
	site   string
	limit  int64
	client *http.Client
}

var _ port.SourceReader = (*Reader)(nil)

// New builds a reader for a site such as http://localhost:8090, and refuses any
// that is not a test site. A page larger than limit bytes is not read.
func New(site string, limit int64, timeout time.Duration) (*Reader, error) {
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "http" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" ||
		!slices.Contains(Hosts, u.Hostname()) {
		return nil, fmt.Errorf("testsite: %q is not a test website; use http:// and one of %s", site, strings.Join(Hosts, ", "))
	}
	dialer := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error { return onlyLocal(address) }}
	return &Reader{site: "http://" + u.Host, limit: limit, client: &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			// No proxy, even one the environment names: the address checked
			// would be the proxy's.
			Proxy:                  nil,
			DialContext:            dialer.DialContext,
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// onlyLocal refuses a connection to a public address, whatever name led to it.
func onlyLocal(address string) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil {
		return errNotLocal
	}
	if ip := at.Addr().Unmap(); !ip.IsLoopback() && !ip.IsPrivate() {
		return errNotLocal
	}
	return nil
}

// Read reads the test site's page for a source.
func (r *Reader) Read(ctx context.Context, source string) watch.Reading {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.site+"/"+url.PathEscape(source)+".html", nil)
	if err != nil {
		return problem("the address of the page is not valid")
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "ZoikoTax-SourceWatch-Trial/1")
	resp, err := r.client.Do(req)
	if err != nil {
		return noAnswer(err, "the website did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	switch s := resp.StatusCode; {
	case s == http.StatusNotFound || s == http.StatusGone:
		return watch.Reading{Status: s}
	case s >= 300 && s < 400:
		return problem("the website sent the check to another address, which is not followed")
	case s != http.StatusOK:
		return problem(fmt.Sprintf("the website answered with error %d", s))
	}
	if kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || kind != "text/html" {
		return problem("the website answered with something that is not a web page")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.limit+1))
	switch {
	case err != nil:
		return noAnswer(err, "the page stopped before its end")
	case int64(len(body)) > r.limit:
		return problem(fmt.Sprintf("the page is larger than %d bytes", r.limit))
	case len(body) == 0:
		return problem("the page is empty")
	}
	return watch.Reading{Status: resp.StatusCode, Body: body}
}

func problem(text string) watch.Reading { return watch.Reading{Problem: text} }

func noAnswer(err error, otherwise string) watch.Reading {
	var ne net.Error
	switch {
	case errors.Is(err, errNotLocal):
		return problem("the address is not a test website on this machine, so it was not contacted")
	case errors.As(err, &ne) && ne.Timeout():
		return problem("the website was too slow to answer")
	}
	return problem(otherwise)
}
