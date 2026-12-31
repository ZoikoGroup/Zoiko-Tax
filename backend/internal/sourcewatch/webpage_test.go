package sourcewatch_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

// webPage is written by us in the manner of an ordinary government web page: tags
// left open, icons drawn in the page, scripts, a hidden form field, a menu. Its
// numbers are made up.
const webPage = `<!DOCTYPE html>
<html lang=en class="no-js">
<head>
<meta charset="utf-8">
<meta name="csrf-token" content="TOKEN-1">
<title>Section 186-e - Tax Law</title>
<link rel="stylesheet" href="/css/site.css?v=100">
<style>.menu{color:#123} .skip{position:absolute}</style>
<script nonce="NONCE-1">window.visit = {"id": "VISIT-1", rate: "</p>"};</script>
</head>
<body class="page js-view-dom-id-VIEW-1">
<svg style="display:none" aria-hidden="true"><symbol id="i-search"><path d="M0 0h24v24H0z"/></symbol></svg>
<nav><button aria-controls="menu" aria-expanded=false><svg viewBox="0 0 24 24"><title>Menu</title><path d="M3 6h18"/></svg></button>
<ul id="menu" hidden><li><a href="/home?sid=SID-1">Home</a><li><a href="/forms">Forms</a></ul></nav>
<form action="/search" method=post>
<input type="hidden" name="__VIEWSTATE" value="STATE-1">
<input name=q placeholder="Search the site"><button type=submit>Go</button>
</form>
<h1>&sect; 186-e. Excise tax on telecommunication services</h1>
<p>The tax is <b>2.9%</b> of gross receipts &amp; applies from 1 May 2015.
<p>Bills under $5 & over are treated alike<br>in every county.
<table border=0>
<tr><th>Service<th>Rate
<tr><td>Mobile<td>2.9%
<tr><td>Other<td>2.5%
</table>
<ol><li>Mobile service<li>Other service</ol>
<p>See the <a href="/docs/rates-2026.pdf?t=TIME-1">rate table</a>.
<img src="/img/seal.png?x=IMG-1" alt="Seal of the department">
<img src="/pixel.gif?r=PIXEL-1" width=1 height=1>
<noscript><img src="/count?n=COUNT-1"></noscript>
<div style="display: none">trace TRACE-1</div>
<p>This form is protected by reCAPTCHA.
<div class="g-recaptcha" data-size="invisible"></div>
<!-- served by HOST-1 -->
</body>
</html>
<script src="/late.js?LATE-1"></script>
`

func first(body string) sourcewatch.Result {
	return sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(body)}, sourcewatch.HTML, "186-e")
}

func TestAnOrdinaryWebPageIsRead(t *testing.T) {
	want(t, first(webPage), sourcewatch.FirstCopy)
	want(t, compare(webPage, webPage, "186-e"), sourcewatch.Unchanged)
}

// What a reader does not see is not a change, one value at a time and all at once.
func TestWhatNobodySeesIsNotAChange(t *testing.T) {
	cases := map[string]string{
		"every value at once":    regexp.MustCompile(`[A-Z]+-1\b`).ReplaceAllString(webPage, "8c1f77"),
		"paragraphs closed":      edit(t, webPage, "1 May 2015.\n", "1 May 2015.</p>\n", "every county.\n", "every county.</p>\n"),
		"another icon":           edit(t, webPage, "M3 6h18", "M1 1h22v4"),
		"an icon added":          edit(t, webPage, "<h1>", `<h1><svg><title>Law</title><path d="M0 0"/></svg>`),
		"an icon picture":        edit(t, webPage, "<h1>", `<h1><img src="law-icon.png" alt="Law">`),
		"a script added":         edit(t, webPage, "<h1>", `<h1><script>document.title = "3.1%"</script>`),
		"a colour":               edit(t, webPage, "color:#123", "color:#456"),
		"bold taken off":         edit(t, webPage, "<b>2.9%</b>", "2.9%"),
		"a class renamed":        edit(t, webPage, `<table border=0>`, `<table class="t-9f3a">`),
		"a tracking frame":       edit(t, webPage, "</body>", `<iframe src="https://stats.example/?id=9"></iframe></body>`),
		"a style on one element": edit(t, webPage, "<h1>", `<h1 style="color:red; margin:0">`),
	}
	for _, value := range []string{"TOKEN-1", "NONCE-1", "VISIT-1", "VIEW-1", "SID-1", "STATE-1", "TIME-1", "IMG-1", "PIXEL-1", "COUNT-1", "TRACE-1", "HOST-1", "LATE-1"} {
		cases["value "+value] = edit(t, webPage, value, "8c1f77")
	}
	for name, latest := range cases {
		t.Run(name, func(t *testing.T) {
			if latest == webPage {
				t.Fatal("the case changed nothing")
			}
			want(t, compare(webPage, latest, "186-e"), sourcewatch.LayoutOnly)
		})
	}
}

// Every word and number a reader sees is changed in turn.
func TestEveryVisibleWordCounts(t *testing.T) {
	const from = "<h1>"
	start := strings.Index(webPage, from)
	body, tail, _ := strings.Cut(webPage[start:], "<img src=\"/img/seal.png")
	inTag, changed := false, 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '<':
			inTag = true
		case c == '>':
			inTag = false
		case c == '&' && strings.HasPrefix(body[i:], "&sect;"):
			i += len("&sect;") - 1
		case c == '&' && strings.HasPrefix(body[i:], "&amp;"):
			i += len("&amp;") - 1
		case !inTag && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'):
			other := byte('7')
			if c == other {
				other = '8'
			}
			latest := webPage[:start] + body[:i] + string(other) + body[i+1:] + "<img src=\"/img/seal.png" + tail
			got := compare(webPage, latest, "Tax")
			if got.Outcome == sourcewatch.CheckFailed {
				got = compare(webPage, latest, "tax")
			}
			if got.Outcome != sourcewatch.PossibleChange {
				t.Fatalf("%q changed at %d: %s (%s)", body[max(i-10, 0):min(i+10, len(body))], i, got.Outcome, got.Reason)
			}
			changed++
		}
	}
	if changed < 190 {
		t.Errorf("only %d letters were changed", changed)
	}
}

func TestWhatAReaderSeesIsAChange(t *testing.T) {
	for name, latest := range map[string]string{
		"a rate":                       edit(t, webPage, "<b>2.9%</b>", "<b>3.1%</b>"),
		"a rate in an open cell":       edit(t, webPage, "Mobile<td>2.9%", "Mobile<td>3.1%"),
		"a rate in another column":     edit(t, webPage, "<td>Mobile<td>2.9%", "<td>Mobile<td><td>2.9%"),
		"a cell over two rows":         edit(t, webPage, "Mobile<td>2.9%", "Mobile<td rowspan=2>2.9%"),
		"a number shown by a box":      edit(t, webPage, "<h1>", `<input value="3.1%"><h1>`),
		"the words in an empty box":    edit(t, webPage, "Search the site", "Search the law"),
		"a word on a button":           edit(t, webPage, ">Go<", ">Find<"),
		"a word in a menu":             edit(t, webPage, ">Forms<", ">Rates<"),
		"a menu always shown":          edit(t, webPage, `id="menu" hidden`, `id="menu"`),
		"a list numbered from 3":       edit(t, webPage, "<ol>", "<ol start=3>"),
		"a list no longer numbered":    edit(t, webPage, "<ol>", "<ul>", "</ol>", "</ul>"),
		"an empty point in a list":     edit(t, webPage, "<ol>", "<ol><li>"),
		"another file":                 edit(t, webPage, "rates-2026.pdf", "rates-2027.pdf"),
		"another picture":              edit(t, webPage, "/img/seal.png", "/img/rates.png"),
		"a number raised":              edit(t, webPage, "$5", "$5<sup>2</sup>"),
		"a half that was twelve":       edit(t, webPage, "$5", "<math><mfrac><mn>1</mn><mn>2</mn></mfrac></math>"),
		"a word struck":                edit(t, webPage, "in every county", "in <del>every</del> county"),
		"a word hidden":                edit(t, webPage, "in every county", "in <span hidden>every</span> county"),
		"a word hidden by a style":     edit(t, webPage, "in every county", `in <span style="DISPLAY : none !important">every</span> county`),
		"a word made invisible":        edit(t, webPage, "in every county", `in <span style="visibility:hidden">every</span> county`),
		"a word made transparent":      edit(t, webPage, "in every county", `in <span style="opacity:0">every</span> county`),
		"hidden words shown":           edit(t, webPage, `<div style="display: none">`, `<div>`),
		"a style sheet that hides":     edit(t, webPage, ".menu{color:#123}", ".menu{color:#123} @media screen { b { display:none } }"),
		"a style sheet that writes":    edit(t, webPage, ".menu{color:#123}", `b::after{content:" (3.1% from May)"}`),
		"a chart that writes a number": edit(t, webPage, "<h1>", `<svg><rect width="9"/><text>3.1%</text></svg><h1>`),
		"a bare less-than":             edit(t, webPage, "$5", "< $5"),
		"a comment that ends early":    edit(t, webPage, "<h1>", "<!--> 9% --><h1>"),
		"a comment badly closed":       edit(t, webPage, "<h1>", "<!-- note --!> 9% <!-- --><h1>"),
		"text after the body":          edit(t, webPage, "</body>", "</body><p>Repealed."),
		"a cut page closed again":      webPage[:strings.Index(webPage, "<tr><td>Other")] + "</table></body></html>",
	} {
		t.Run(name, func(t *testing.T) {
			got := compare(webPage, latest, "186-e")
			want(t, got, sourcewatch.PossibleChange)
			if got.Old == got.New {
				t.Errorf("the old and new text are the same: %q", got.Old)
			}
		})
	}
	// The same number in a chart, and then another.
	chart := edit(t, webPage, "<h1>", `<svg><g><text><tspan>2.9</tspan>%</text></g></svg><h1>`)
	want(t, compare(chart, strings.Replace(chart, "<tspan>2.9", "<tspan>3.1", 1), "186-e"), sourcewatch.PossibleChange)
}

func TestARefusalIsNotThePage(t *testing.T) {
	wrap := func(title, body string) string {
		return "<!DOCTYPE html><html><head><title>" + title + "</title></head><body><p>186-e</p>" + body + "</body></html>"
	}
	long := "<p>" + strings.Repeat("The tax applies to every bill. ", 60)
	for name, body := range map[string]string{
		"a check of the browser":     wrap("Just a moment...", "<p>Checking your browser before you go on."),
		"a title that says so":       wrap("Just a moment...", long),
		"access denied":              wrap("Tax Law", "<h2>Access Denied</h2><p>You don’t have permission to access this page."),
		"access denied, a long page": wrap("Tax Law", "<h1>Access denied</h1>"+long),
		"a captcha":                  wrap("Tax Law", "<p>Please complete the CAPTCHA to go on."+long),
		"a captcha with no words":    wrap("Tax Law", `<div class="g-recaptcha" data-sitekey="x"></div>`),
		"a captcha in a frame":       wrap("Tax Law", `<iframe src="https://captcha.example/a"></iframe>`),
		"a robot check":              wrap("Tax Law", "<p>Show that you are not a robot."),
		"a sign-in in two steps":     wrap("Sign in - Tax Law", `<input type=email>`+long),
		"a sign-in heading":          wrap("Tax Law", "<h1>Log in to your account</h1>"+long),
		"a password box":             wrap("Tax Law", `<input type=" PassWord ">`+long),
		"a session that ended":       wrap("Tax Law", "<p>Your session has expired."),
		"a step to another page":     wrap("Tax Law", `<meta http-equiv=Refresh content="0; URL='/login'">`+long),
	} {
		t.Run(name, func(t *testing.T) {
			want(t, first(body), sourcewatch.CheckFailed)
			want(t, compare(webPage, body, "186-e"), sourcewatch.CheckFailed)
			want(t, compare(body, body, "186-e"), sourcewatch.CheckFailed)
		})
	}
	// An ordinary page may load itself again after a while, and speak of access.
	want(t, first(wrap("Tax Law", `<meta http-equiv=refresh content="900;url=/again">`+long+"Access denied to a record may be appealed.")), sourcewatch.FirstCopy)
}

// A public page may carry a way in for those with an account. It is a sign-in page
// all the same when it is short, tells the reader to sign in, or is headed so.
func TestALoginBoxOnAPublicPage(t *testing.T) {
	const (
		outOfSight = `<input aria-hidden="true" type="password" style="width:0;visibility:hidden">`
		folded     = `<div style="display:none"><h3>Sign In</h3><input type=text name=user><input type=password name=pass></div>`
		shown      = `<form>User <input name=user> Password <input type=password name=pass></form>`
	)
	law := "<p>§ 186-e. The rate is 2.9%.</p>"
	long := "<p>" + strings.Repeat("The tax applies to every bill. ", 100) + "</p>"
	wrap := func(title, body string) string {
		return "<!DOCTYPE html><html><head><title>" + title + "</title></head><body>" + body + "</body></html>"
	}
	for name, box := range map[string]string{"out of sight": outOfSight, "folded away": folded, "shown": shown} {
		t.Run(name, func(t *testing.T) {
			public := wrap("Tax Law", box+law+long)
			want(t, first(public), sourcewatch.FirstCopy)
			want(t, compare(public, strings.Replace(public, "2.9%", "3.1%", 1), "186-e"), sourcewatch.PossibleChange)
			for name, body := range map[string]string{
				"short":                      wrap("Tax Law", box+law),
				"without the expected text":  wrap("Tax Law", box+long),
				"told to sign in":            wrap("Tax Law", box+law+"<p>Please log in.</p>"+long),
				"headed by a sign-in":        wrap("Tax Law", "<h1>Sign in</h1>"+box+law+long),
				"with a sign-in for a title": wrap("Log in | Tax Law", box+law+long),
			} {
				got := compare(public, body, "186-e")
				if got.Outcome != sourcewatch.CheckFailed || first(body).Outcome != sourcewatch.CheckFailed {
					t.Errorf("%s: %s (%s)", name, got.Outcome, got.Reason)
				}
			}
		})
	}
}

// Some official pages show more after an </html>: the foot of the page, or a second
// version of the section. It counts like the rest.
func TestTextAfterTheEndMark(t *testing.T) {
	for name, page := range map[string]string{
		"a part with an end of its own": `<html><body><div id=main><html><body><p>186-e rate 2.9%</body></html></div><footer>Phone 555</footer><script>x()</script></body></html>`,
		"an end mark and no start":      `<html><body><div><p>186-e rate 2.9%<br></html></div><div>Phone 555</div></body></html>`,
		"three pages in a row":          `<html><body><p>186-e rate 2.9%</p></body></html> <html><head><style>p{margin:0}</style></head><body><p>From 555</p></body></html><html><head><title>B</title></head><body><p>186-e rate 4%</p></body></html>`,
		"the first end in a script":     `<html><body><script>w("</body></html>")</script><p>186-e rate 2.9%</body><div>Phone 555</div></body></html>`,
		"text after the last end":       `<html><body><p>186-e rate 2.9%</p></body></html>Phone 555`,
	} {
		t.Run(name, func(t *testing.T) {
			want(t, first(page), sourcewatch.FirstCopy)
			want(t, compare(page, page, "186-e"), sourcewatch.Unchanged)
			want(t, compare(page, strings.Replace(page, "<p>186-e", "<p><!-- x --><b>186-e</b>", 1), "186-e"), sourcewatch.LayoutOnly)
			for _, seen := range []string{"2.9%", "555"} {
				got := compare(page, edit(t, page, seen, "777"), "186-e")
				want(t, got, sourcewatch.PossibleChange)
				if !strings.Contains(got.New, "777") {
					t.Errorf("the new text %q does not show 777", got.New)
				}
			}
			// Cut anywhere it is a failed check or a change, never "no change" while
			// something shown is missing.
			for n := range strings.LastIndex(page, "555") + 3 {
				if got := compare(page, page[:n], "186-e").Outcome; got != sourcewatch.CheckFailed && got != sourcewatch.PossibleChange {
					t.Fatalf("cut at %d: %s", n, got)
				}
			}
			// With no end mark at all it was cut off.
			want(t, first(strings.ReplaceAll(page, "</html>", "")), sourcewatch.CheckFailed)
		})
	}
	want(t, compare(webPage, webPage+webPage, "186-e"), sourcewatch.PossibleChange)
}

// An ordinary page is cut at every byte: until its last tag is there it is not read.
func TestAnOrdinaryPageCutOff(t *testing.T) {
	end := strings.Index(webPage, "</html>") + len("</html>")
	for n := range end {
		if got := first(webPage[:n]); got.Outcome != sourcewatch.CheckFailed {
			t.Fatalf("cut at %d of %d: %s", n, end, got.Outcome)
		}
	}
	want(t, first(webPage[:end]), sourcewatch.FirstCopy)
	for name, body := range map[string]string{
		"its end stands in a script":  "<html><body><p>186-e<script>x = '</html>'",
		"its end stands in a comment": "<html><body><p>186-e<!-- </body></html> more </html>",
		"its end stands in a title":   "<html><title>x</body></html>",
	} {
		t.Run(name, func(t *testing.T) { want(t, first(body), sourcewatch.CheckFailed) })
	}
}

func TestTheCharacterSetOfAPage(t *testing.T) {
	western := func(charset, rate string) string {
		return "<html><head>" + charset + "</head><body><p>\xa7 186-e \x96 rate " + rate + "</p></body></html>"
	}
	const meta, old = `<meta charset="windows-1252">`, `<meta http-equiv="Content-Type" content="text/html; charset=ISO-8859-1">`
	want(t, first(western(meta, "2.9%")), sourcewatch.FirstCopy)
	want(t, first(western(old, "2.9%")), sourcewatch.FirstCopy)
	want(t, compare(western(old, "2.9%"), western(old, "3.1%"), "186-e"), sourcewatch.PossibleChange)
	want(t, compare(western(old, "2\xbd%"), western(old, "2\xbc%"), "186-e"), sourcewatch.PossibleChange)
	// The same words, written in the other set.
	utf8 := "<html><body><p>§ 186-e – rate 2.9%</p></body></html>"
	want(t, compare(western(old, "2.9%"), utf8, "186-e"), sourcewatch.LayoutOnly)
	for name, charset := range map[string]string{"none named": "", "one not read": `<meta charset="shift_jis">`, "a false one": `<meta charset="utf-8">`} {
		t.Run(name, func(t *testing.T) { want(t, first(western(charset, "2.9%")), sourcewatch.CheckFailed) })
	}
}

// A page made to fill the memory is refused, soon, and is not "no change".
func TestAPageMadeToBeTangledIsRefused(t *testing.T) {
	var open strings.Builder
	for i := range 480 {
		fmt.Fprintf(&open, "<b id=%d>", i)
	}
	attributes := strings.Builder{}
	for i := range 20_000 {
		fmt.Fprintf(&attributes, " a%d", i)
	}
	for name, content := range map[string]string{
		"tags left open":       "<p>" + open.String() + strings.Repeat("<p>x", 400_000),
		"a long tag left open": "<p><b" + attributes.String() + ">" + strings.Repeat("<p>x", 300_000),
		"tags inside each one": strings.Repeat("<b>", 170_000) + strings.Repeat("</b>", 170_000),
		"many false ends":      "<script>" + strings.Repeat("</html>", 200_000) + "</script>",
	} {
		t.Run(name, func(t *testing.T) {
			body := "<html><body><p>186-e</p>" + content + "</body></html>"
			if len(body) > sourcewatch.MaxBytes {
				t.Fatalf("%d bytes", len(body))
			}
			start := time.Now()
			want(t, compare(body, body, "186-e"), sourcewatch.CheckFailed)
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}
