package testsite

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
)

func TestOnlyATestSiteIsAccepted(t *testing.T) {
	for _, site := range []string{"http://localhost:8090", "http://localhost:8090/", "http://127.0.0.1:1", "http://[::1]:8090",
		"http://host.docker.internal:8090", "http://watch-test-site:8090"} {
		if _, err := New(site, 10, time.Second); err != nil {
			t.Errorf("%s: %v", site, err)
		}
	}
	for _, site := range []string{"", "localhost:8090", "https://localhost:8090", "https://www.nysenate.gov", "http://www.nysenate.gov",
		"http://localhost.example.com", "http://localhost@example.com", "http://example.com/localhost", "http://10.0.0.1",
		"http://169.254.169.254", "http://localhost:8090/path", "http://localhost:8090?x=1", "http://user@localhost:8090", "file:///localhost"} {
		if _, err := New(site, 10, time.Second); err == nil {
			t.Errorf("%q was accepted", site)
		}
	}
}

// The name is not trusted: the address behind it is looked at too.
func TestAPublicAddressIsNeverDialled(t *testing.T) {
	for address, ok := range map[string]bool{
		"127.0.0.1:80": true, "[::1]:80": true, "172.18.0.4:80": true, "192.168.65.254:80": true, "[::ffff:127.0.0.1]:80": true,
		"8.8.8.8:80": false, "[2606:4700::1111]:80": false, "[::ffff:8.8.8.8]:80": false, "169.254.169.254:80": false, "0.0.0.0:80": false, "nonsense": false,
	} {
		if got := onlyLocal(address) == nil; got != ok {
			t.Errorf("%s allowed = %v", address, got)
		}
	}
}

func TestReadingSaysWhatWentWrong(t *testing.T) {
	const page, limit = "<html><body>186-e</body></html>", 100
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a redirect was followed") }))
	defer elsewhere.Close()
	html := func(w http.ResponseWriter) { w.Header().Set("Content-Type", "text/html; charset=utf-8") }
	hangUp := func(w http.ResponseWriter) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = c.Close()
		}
	}
	for name, tc := range map[string]struct {
		serve   http.HandlerFunc
		status  int
		problem string
	}{
		"the page": {func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/us-ny.html" || r.Method != http.MethodGet {
				t.Errorf("asked for %s %s", r.Method, r.URL)
			}
			html(w)
			_, _ = io.WriteString(w, page)
		}, 200, ""},
		"not there":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, 404, ""},
		"gone":       {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(410) }, 410, ""},
		"error":      {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }, 0, "error 503"},
		"no content": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, 0, "error 204"},
		"redirect": {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL, http.StatusFound) }, 0,
			"another address"},
		"redirect with a page": {func(w http.ResponseWriter, _ *http.Request) {
			html(w)
			w.Header().Set("Location", elsewhere.URL)
			w.WriteHeader(301)
			_, _ = io.WriteString(w, page)
		}, 0, "another address"},
		"too large": {func(w http.ResponseWriter, _ *http.Request) {
			html(w)
			_, _ = io.WriteString(w, strings.Repeat("x", limit+1))
		}, 0,
			"larger than 100 bytes"},
		"exactly as large as allowed": {func(w http.ResponseWriter, _ *http.Request) {
			html(w)
			_, _ = io.WriteString(w, strings.Repeat("x", limit))
		}, 200, ""},
		"empty": {func(w http.ResponseWriter, _ *http.Request) { html(w) }, 0, "empty"},
		"not a web page": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(w, page)
		}, 0, "not a web page"},
		"slow to start": {func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, 0, "too slow"},
		"slow in the middle": {func(w http.ResponseWriter, r *http.Request) {
			html(w)
			_, _ = io.WriteString(w, page)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}, 0, "too slow"},
		"cut off": {func(w http.ResponseWriter, _ *http.Request) {
			html(w)
			w.Header().Set("Content-Length", "90")
			_, _ = io.WriteString(w, page)
			_ = http.NewResponseController(w).Flush()
			hangUp(w)
		}, 0, "stopped before its end"},
		"no answer": {func(w http.ResponseWriter, _ *http.Request) { hangUp(w) }, 0, "did not answer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			site := httptest.NewServer(tc.serve)
			defer site.Close()
			r, err := New(site.URL, limit, 500*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			got := r.Read(context.Background(), "us-ny", watch.HTML)
			if got.Status != tc.status || (tc.problem == "") != (got.Problem == "") || !strings.Contains(got.Problem, tc.problem) ||
				(got.Status == 200) != (len(got.Body) > 0) {
				t.Errorf("status %d, problem %q, %d bytes", got.Status, got.Problem, len(got.Body))
			}
		})
	}
	down := httptest.NewServer(nil)
	down.Close()
	r, err := New(down.URL, limit, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Read(context.Background(), "us-ny", watch.HTML); got.Problem != "the website did not answer" {
		t.Errorf("a site that is down: %+v", got)
	}
}

// A PDF is asked for by its own name, and only an answer that says it is one is
// taken for one.
func TestReadingAPDF(t *testing.T) {
	media := "application/pdf"
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/us-ut.pdf" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", media)
		_, _ = io.WriteString(w, "%PDF-1.4")
	}))
	defer site.Close()
	r, err := New(site.URL, 2<<20, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Read(context.Background(), "us-ut", watch.PDF); got.Status != 200 || string(got.Body) != "%PDF-1.4" || got.Problem != "" {
		t.Errorf("a PDF: %+v", got)
	}
	if got := r.Read(context.Background(), "us-ut", watch.HTML); got.Status != 404 {
		t.Errorf("asked for as a web page: %+v", got)
	}
	if got := r.Read(context.Background(), "us-ut", ""); got.Problem == "" {
		t.Errorf("of no known kind: %+v", got)
	}
	media = "text/html"
	if got := r.Read(context.Background(), "us-ut", watch.PDF); !strings.Contains(got.Problem, "not a PDF") {
		t.Errorf("a web page in its place: %+v", got)
	}
	// The site answers, whatever it says; one that is gone does not.
	if err := r.Reachable(context.Background()); err != nil {
		t.Error(err)
	}
	site.Close()
	if err := r.Reachable(context.Background()); err == nil {
		t.Error("a site that is down was reachable")
	}
}

func TestTheLimitIsNamedInWords(t *testing.T) {
	for bytes, want := range map[int64]string{100: "100 bytes", 2 << 20: "2 MB", 5 << 19: "2.5 MB", 2<<20 + 1: "2097153 bytes"} {
		if got := size(bytes); got != want {
			t.Errorf("%d = %q", bytes, got)
		}
	}
}
