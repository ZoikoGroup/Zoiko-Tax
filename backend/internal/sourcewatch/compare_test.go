package sourcewatch_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

type sample struct{ name, file, mustContain string }

var (
	newYork    = sample{"new york", "ny-186-e.sample.html", "186-e"}
	florida    = sample{"florida", "fl-203-01.sample.html", "203.01"}
	california = sample{"california", "ca-reg-1585.sample.html", "1585"}
	samples    = []sample{newYork, florida, california}
)

func read(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// edit replaces text that must be there once, so that a case cannot pass by
// changing nothing.
func edit(t *testing.T, page string, pairs ...string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if n := strings.Count(page, pairs[i]); n != 1 {
			t.Fatalf("%q is in the page %d times, not once", pairs[i], n)
		}
		page = strings.Replace(page, pairs[i], pairs[i+1], 1)
	}
	return page
}

func compare(saved, latest, mustContain string) sourcewatch.Result {
	return sourcewatch.Compare([]byte(saved), sourcewatch.Capture{Status: 200, Body: []byte(latest)}, sourcewatch.HTML, mustContain)
}

func want(t *testing.T, got sourcewatch.Result, outcome sourcewatch.Outcome) {
	t.Helper()
	if got.Outcome != outcome {
		t.Fatalf("outcome = %s (%s), want %s", got.Outcome, got.Reason, outcome)
	}
}

func TestNothingChanged(t *testing.T) {
	for _, s := range samples {
		t.Run(s.name, func(t *testing.T) {
			page := read(t, s.file)
			got := compare(page, page, s.mustContain)
			want(t, got, sourcewatch.Unchanged)
			if got.Outcome.NeedsReview() {
				t.Error("an unchanged page asked for review")
			}
		})
	}
}

func TestOnlyLayoutChanged(t *testing.T) {
	for _, s := range samples {
		page := read(t, s.file)
		for name, latest := range map[string]string{
			"windows line endings": strings.ReplaceAll(page, "\n", "\r\n"),
			"no indentation":       strings.ReplaceAll(page, "\n  ", "\n"),
			"deeper indentation":   strings.ReplaceAll(page, "\n  ", "\n\t\t      "),
			"a comment":            edit(t, page, "<body>", "<body><!-- redesigned -->"),
			"a plain wrapper":      edit(t, page, "<body>", "<body><div><section>", "</body>", "</section></div></body>"),
			"a plain span":         edit(t, page, "made-up page", "made-<span>up</span> page"),
			"a wrapped line":       edit(t, page, "made-up page", "made-up\n      page"),
		} {
			t.Run(s.name+"/"+name, func(t *testing.T) {
				if latest == page {
					t.Fatal("the case changed nothing")
				}
				got := compare(page, latest, s.mustContain)
				want(t, got, sourcewatch.LayoutOnly)
				if got.Outcome.NeedsReview() {
					t.Error("a layout change asked for review")
				}
			})
		}
	}
}

func TestContentChanged(t *testing.T) {
	for _, c := range []struct {
		name     string
		of       sample
		pairs    []string
		old, new string // text the reviewer must be shown
	}{
		{"rate", newYork, []string{"2.9%", "3.1%"}, "2.9%", "3.1%"},
		{"date", newYork, []string{"1 May 2015", "1 June 2027"}, "1 May 2015", "1 June 2027"},
		{"second rate", florida, []string{"0.15%", "0.25%"}, "0.15%", "0.25%"},
		{"wording with no number", california, []string{"does not apply to charges", "applies to charges"}, "does not apply", "applies to charges"},
		{"a word added", florida, []string{"homes are included", "homes are not included"}, "homes are included", "homes are not included"},
		{"rates swapped between rows", newYork, []string{"<td>2.9%</td>", "<td>X</td>", "<td>2.5%</td>", "<td>2.9%</td>", "<td>X</td>", "<td>2.5%</td>"}, "2.9%", "2.5%"},
		{"a row removed", florida, []string{"    <tr><td>Additional gross receipts tax</td><td>0.15%</td></tr>\n", ""}, "Additional", "</table>"},
		{"a digit split in two", newYork, []string{"2.9%", "2.<div></div>9%"}, "2.9%", "2. 9%"},
		{"struck with s", california, []string{"does not apply to charges", "does <s>not</s> apply to charges"}, "does not apply", "<s> not </s>"},
		{"struck with del", california, []string{"does not apply to charges", "does <del>not</del> apply to charges"}, "does not apply", "<del> not </del>"},
		{"struck with strike", california, []string{"does not apply to charges", "does <strike>not</strike> apply to charges"}, "does not apply", "<strike> not </strike>"},
		{"struck with a style", california, []string{"does not apply to charges", `does <span style="text-decoration:line-through">not</span> apply to charges`}, "does not apply", "line-through"},
		{"struck with a class", california, []string{"does not apply to charges", `does <span class="stricken">not</span> apply to charges`}, "does not apply", "stricken"},
		{"a whole row struck", newYork, []string{"<tr><td>Mobile", `<tr class="repealed"><td>Mobile`}, "Mobile", "repealed"},
		{"new words underlined", florida, []string{"homes are", "homes <u>and schools</u> are"}, "homes are", "and schools"},
		{"a style rule that strikes", california, []string{"</head>", "<style>p { text-decoration: line-through }</style></head>"}, "</head>", "line-through"},
		{"another stylesheet", california, []string{`href="sample.css"`, `href="new.css"`}, "sample.css", "new.css"},
		{"a redirect added in the head", newYork, []string{`<meta charset="utf-8">`, `<meta charset="utf-8" http-equiv="refresh" content="0;url=other.html">`}, "utf-8", "refresh"},
		{"words hidden", california, []string{"<p>Sales tax applies", "<p hidden>Sales tax applies"}, "Sales tax applies", "hidden"},
		{"words moved into a comment", california, []string{"sales tax does not", "sales tax does <!--not-->"}, "does not apply", "apply"},
		{"a footnote mark", newYork, []string{"2.9%", "2.9%<sup>1</sup>"}, "2.9%", "<sup> 1 </sup>"},
		{"a link added", florida, []string{"two charges", `two <a href="amendment.pdf">charges</a>`}, "two charges", "amendment.pdf"},
	} {
		t.Run(c.name, func(t *testing.T) {
			page := read(t, c.of.file)
			got := compare(page, edit(t, page, c.pairs...), c.of.mustContain)
			want(t, got, sourcewatch.PossibleChange)
			if !got.Outcome.NeedsReview() {
				t.Error("a possible change did not ask for review")
			}
			if !strings.Contains(got.Old, c.old) {
				t.Errorf("old text %q does not show %q", got.Old, c.old)
			}
			if !strings.Contains(got.New, c.new) {
				t.Errorf("new text %q does not show %q", got.New, c.new)
			}
			if got.Old == got.New {
				t.Errorf("old and new text are the same: %q", got.Old)
			}
		})
	}
}

func TestPageRemoved(t *testing.T) {
	saved := []byte(read(t, newYork.file))
	for _, status := range []int{404, 410} {
		got := sourcewatch.Compare(saved, sourcewatch.Capture{Status: status}, sourcewatch.HTML, newYork.mustContain)
		want(t, got, sourcewatch.Removed)
		if !got.Outcome.NeedsReview() {
			t.Error("a removed page did not ask for review")
		}
	}
}

func TestCheckThatCannotBeMade(t *testing.T) {
	page := read(t, newYork.file)
	// A server that fails may still send the old page with its error.
	for _, status := range []int{0, 204, 206, 301, 302, 403, 429, 500, 503} {
		got := sourcewatch.Compare([]byte(page), sourcewatch.Capture{Status: status, Body: []byte(page)}, sourcewatch.HTML, newYork.mustContain)
		want(t, got, sourcewatch.CheckFailed)
	}
	for name, latest := range map[string]string{
		"empty":                  "",
		"blank":                  "  \n ",
		"no text":                "<!DOCTYPE html><html><head><title>186-e</title></head><body> </body></html>",
		"text built by a script": "<!DOCTYPE html><html><body><script>show('186-e')</script></body></html>",
		"not a page":             `{"error":"186-e unavailable"}`,
		"not text":               "\xff\xfe\x00",
		"an error page":          "<!DOCTYPE html><html><body><p>Something went wrong.</p></body></html>",
		"a sign-in page":         read(t, "sign-in.sample.html"),
		"a tag left open":        edit(t, page, "2015.</p>", "2015."),
		"two pages in one":       page + page,
		"text after the page":    page + "and more",
		"an odd comment":         edit(t, page, "<body>", "<body><!--> 9% -->"),
		"a bare less-than":       edit(t, page, "2.9%", "< 2.9%"),
	} {
		t.Run(name, func(t *testing.T) {
			got := compare(page, latest, newYork.mustContain)
			want(t, got, sourcewatch.CheckFailed)
			if !got.Outcome.NeedsReview() {
				t.Error("a failed check did not ask for review")
			}
		})
	}
	// Identical pages that cannot be read are not "no change".
	for name, both := range map[string]string{"empty": "", "cut off": page[:len(page)/2], "sign-in": read(t, "sign-in.sample.html")} {
		t.Run("both "+name, func(t *testing.T) {
			want(t, compare(both, both, newYork.mustContain), sourcewatch.CheckFailed)
		})
	}
	t.Run("no expected text set", func(t *testing.T) {
		want(t, compare(page, page, " "), sourcewatch.CheckFailed)
	})
}

// TestPageCutOff cuts each sample at every byte, half way included.
func TestPageCutOff(t *testing.T) {
	for _, s := range samples {
		t.Run(s.name, func(t *testing.T) {
			page := read(t, s.file)
			whole := len(strings.TrimRight(page, " \r\n"))
			for n := range whole {
				got := compare(page, page[:n], s.mustContain)
				if got.Outcome != sourcewatch.CheckFailed {
					t.Fatalf("cut at %d of %d: %s", n, len(page), got.Outcome)
				}
			}
		})
	}
}

// A server may cut a page and still close its tags. That reads as a page, so it
// must read as a changed one.
func TestPageCutOffAndClosed(t *testing.T) {
	page := read(t, california.file)
	cut := page[:strings.Index(page, "<p>Sales tax applies")] + "</body></html>"
	want(t, compare(page, cut, california.mustContain), sourcewatch.PossibleChange)
}

func TestUnknownOutcomeNeedsReview(t *testing.T) {
	for _, o := range []sourcewatch.Outcome{"", "SOMETHING_ELSE"} {
		if !o.NeedsReview() {
			t.Errorf("outcome %q did not ask for review", o)
		}
	}
}

func TestEverySampleSaysItIsOne(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.sample.*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 5 {
		t.Fatalf("%d samples, want 5", len(files))
	}
	for _, f := range files {
		if page := read(t, filepath.Base(f)); !strings.Contains(page, "SAMPLE. Written by Zoiko for testing.") {
			t.Errorf("%s does not say it is a sample", f)
		}
	}
}

// A first page has nothing to be compared with, and has to be the source all the
// same: it is what every later page is compared with.
func TestFirstCopy(t *testing.T) {
	page := read(t, newYork.file)
	for name, tc := range map[string]struct {
		status int
		body   string
		want   sourcewatch.Outcome
	}{
		"the page":          {200, page, sourcewatch.FirstCopy},
		"cut off half way":  {200, page[:len(page)/2], sourcewatch.CheckFailed},
		"a sign-in page":    {200, read(t, "sign-in.sample.html"), sourcewatch.CheckFailed},
		"another page":      {200, read(t, florida.file), sourcewatch.CheckFailed},
		"nothing":           {200, "", sourcewatch.CheckFailed},
		"not there":         {404, "", sourcewatch.Removed},
		"gone, with a page": {410, page, sourcewatch.Removed},
		"a server error":    {500, page, sourcewatch.CheckFailed},
		"no answer":         {0, "", sourcewatch.CheckFailed},
	} {
		t.Run(name, func(t *testing.T) {
			got := sourcewatch.First(sourcewatch.Capture{Status: tc.status, Body: []byte(tc.body)}, sourcewatch.HTML, newYork.mustContain)
			want(t, got, tc.want)
			if got.Outcome.NeedsReview() != (tc.want != sourcewatch.FirstCopy) {
				t.Errorf("%s: needs review = %v", tc.want, got.Outcome.NeedsReview())
			}
		})
	}
	want(t, sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(page)}, sourcewatch.HTML, " "), sourcewatch.CheckFailed)
}

// The reason goes into a column of at most 500 characters: a page that breaks on
// a very long tag must still be recorded as a failed check.
func TestTheReasonOfABrokenPageIsShort(t *testing.T) {
	long := strings.Repeat("a", 600)
	for _, tag := range []string{"</" + long + ">", "<" + long + "/>"} {
		body := strings.Replace(read(t, newYork.file), "</body>", tag+"</body>", 1)
		got := sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(body)}, sourcewatch.HTML, newYork.mustContain)
		want(t, got, sourcewatch.CheckFailed)
		if len(got.Reason) > 200 {
			t.Errorf("a reason of %d characters", len(got.Reason))
		}
	}
}

// A page made to be slow is read about as fast as any other of its size: a check
// holds its source's lock while the page is compared.
func TestAnAwkwardPageIsReadQuickly(t *testing.T) {
	var attributes strings.Builder
	for i := range 100_000 {
		attributes.WriteString(" a" + strconv.Itoa(i))
	}
	for name, content := range map[string]string{
		"many raw elements": strings.Repeat("<script></script>", 40_000),
		"many attributes":   "<p" + attributes.String() + "></p>",
	} {
		body := "<html><body><p>186-e</p>" + content + "</body></html>"
		start := time.Now()
		want(t, sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(body)}, sourcewatch.HTML, "186-e"), sourcewatch.FirstCopy)
		// It took over ten seconds when each element read the rest of the page.
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
}

// Whoever read the page can say it was not read in full. The page that came with
// it may look right; it is still a failed check.
func TestACaptureWithAProblemIsAFailedCheck(t *testing.T) {
	page := []byte("<html><body><p>186-e 2.9%</p></body></html>")
	latest := sourcewatch.Capture{Problem: "the page stopped before its end", Status: 200, Body: page}
	for name, got := range map[string]sourcewatch.Result{
		"compared": sourcewatch.Compare(page, latest, sourcewatch.HTML, "186-e"), "first": sourcewatch.First(latest, sourcewatch.HTML, "186-e"),
	} {
		if got.Outcome != sourcewatch.CheckFailed || got.Reason != latest.Problem {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
