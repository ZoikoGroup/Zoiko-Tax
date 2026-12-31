// Package sourcewatch compares a saved copy of an official source page with a
// later capture of it, and says whether a person has to look.
//
// A source is a web page or a PDF. What a page shows a person is compared: its
// words, and what changes their meaning, such as a strike or a cell of a table. A
// PDF is compared as a file: when it differs at all, a person has to open it.
//
// It has been tested on sample pages and files written by us. It fetches nothing, stores
// nothing and reads no clock: whoever calls it supplies both pages. It changes no
// rule: the most a result can do is ask for a review.
//
// The comparison fails closed. UNCHANGED means the two pages are the same bytes
// and were both read in full. LAYOUT_ONLY means that both pages were read in full
// and show the same, and is never said of a PDF. Everything else needs review.
package sourcewatch

import (
	"bytes"
	"errors"
	"slices"
	"strings"
)

// Format is what a source is. One this code does not know is never read, so its
// checks fail.
type Format string

// The formats.
const (
	HTML Format = "HTML"
	PDF  Format = "PDF"
)

func (f Format) read(body []byte) (page, error) {
	switch f {
	case HTML:
		return readPage(body)
	case PDF:
		return readPDF(body)
	}
	return page{}, errors.New("this check does not read sources of its kind")
}

// Outcome is what a comparison found.
type Outcome string

// The outcomes.
const (
	// FirstCopy is a page read in full with nothing saved to compare it with.
	FirstCopy Outcome = "FIRST_COPY"
	// Unchanged is a page identical to the saved one, byte for byte.
	Unchanged Outcome = "UNCHANGED"
	// LayoutOnly is a page whose bytes differ and which shows the same.
	LayoutOnly Outcome = "LAYOUT_ONLY"
	// PossibleChange is a page whose meaning may have changed.
	PossibleChange Outcome = "POSSIBLE_CHANGE"
	// Removed is a page its server says is not there.
	Removed Outcome = "REMOVED"
	// CheckFailed is a check that could not be made. It is not "no change".
	CheckFailed Outcome = "CHECK_FAILED"
)

// NeedsReview reports whether a person has to look. Only the first copy and the
// two outcomes that say the content is the same do not; an outcome this code does
// not know does.
func (o Outcome) NeedsReview() bool { return o != FirstCopy && o != Unchanged && o != LayoutOnly }

// Capture is what a later look at a source returned: the HTTP status and the
// body. Whoever looked supplies both; this package makes no request.
type Capture struct {
	// Problem says why the page was not read in full. A capture with one is a
	// failed check, whatever its status and body.
	Problem string
	Status  int
	Body    []byte
}

// Result is the finding of one comparison.
type Result struct {
	Outcome Outcome
	// Reason says why, for the reviewer.
	Reason string
	// Old and New are the saved and the latest content around what differs.
	// Both are empty unless the outcome is PossibleChange, and for a PDF.
	Old, New string
}

// Compare compares the saved page with the latest capture.
//
// format is what the source is: a file of another kind is not the source.
// mustContain is text the page is expected to show, such as a section number.
// A page without it is not the page that was being watched: an error page or a
// sign-in page served with status 200 must not pass for the source.
func Compare(saved []byte, latest Capture, format Format, mustContain string) Result {
	after, bad, ok := readLatest(latest, format, mustContain)
	if !ok {
		return bad
	}
	if bytes.Equal(saved, latest.Body) {
		// The page just read is the saved one too: reading it again finds the same.
		return Result{Outcome: Unchanged, Reason: "the page is identical"}
	}
	before, err := format.read(saved)
	if err != nil {
		return failed("the saved page cannot be read: " + err.Error())
	}
	if !strings.Contains(before.visible, mustContain) {
		return failed("the saved page does not show the expected text")
	}
	if format != HTML {
		return Result{Outcome: PossibleChange,
			Reason: "the PDF differs from the saved one. Only the files were compared, not the words, so a person must open it and read it"}
	}
	if slices.Equal(before.tokens, after.tokens) && slices.Equal(before.rules, after.rules) {
		return Result{Outcome: LayoutOnly, Reason: "the page shows the same. Only what a reader does not see differs"}
	}
	reason := "the content differs"
	if slices.Equal(before.tokens, after.tokens) {
		reason = "the words are the same, but the page's own styles now hide, strike out or write other text"
		before.tokens, after.tokens = before.rules, after.rules
	}
	was, is := differing(before.tokens, after.tokens)
	return Result{Outcome: PossibleChange, Reason: reason, Old: was, New: is}
}

// First looks at a page with nothing saved to compare it with. The page has to
// pass everything Compare asks of a latest page, so that what is kept to compare
// with later is the source and not an error page.
func First(latest Capture, format Format, mustContain string) Result {
	if _, bad, ok := readLatest(latest, format, mustContain); !ok {
		return bad
	}
	return Result{Outcome: FirstCopy, Reason: "the first page read for this source; there was nothing to compare it with"}
}

// readLatest reads a capture, or returns the outcome of one that cannot be used.
func readLatest(latest Capture, format Format, mustContain string) (page, Result, bool) {
	if latest.Problem != "" {
		return page{}, failed(latest.Problem), false
	}
	switch latest.Status {
	case 200:
	case 404, 410:
		return page{}, Result{Outcome: Removed, Reason: "the server says the page is not there"}, false
	default:
		return page{}, failed("the server did not return the page"), false
	}
	if strings.TrimSpace(mustContain) == "" {
		return page{}, failed("no expected text is set for this source"), false
	}
	p, err := format.read(latest.Body)
	switch {
	case err != nil:
		return page{}, failed("the latest page cannot be read: " + err.Error()), false
	case p.refusal != "":
		return page{}, failed("the latest page " + p.refusal), false
	case !strings.Contains(p.visible, mustContain):
		return page{}, failed("the latest page does not show the expected text"), false
	}
	return p, Result{}, true
}

func failed(reason string) Result { return Result{Outcome: CheckFailed, Reason: reason} }

// context is how many tokens either side of a difference are shown with it.
const context = 3

// differing returns the run of each list from the first token that differs to
// the last, with a little of what surrounds it.
func differing(before, after []token) (string, string) {
	shortest := min(len(before), len(after))
	start := 0
	for start < shortest && before[start] == after[start] {
		start++
	}
	end := 0
	for end < shortest-start && before[len(before)-1-end] == after[len(after)-1-end] {
		end++
	}
	window := func(tokens []token) string {
		from := max(start-context, 0)
		to := min(len(tokens)-end+context, len(tokens))
		parts := make([]string, 0, to-from)
		for _, t := range tokens[from:to] {
			parts = append(parts, t.text)
		}
		return strings.Join(parts, " ")
	}
	return window(before), window(after)
}
