package sourcewatch_test

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

const (
	utah     = "ut-59-12-103.sample.pdf"
	utahText = "59-12-103"
)

// pdfOf builds a whole PDF of these parts. Each is what stands in front of its
// stream, inside the dictionary, and the stream.
func pdfOf(parts ...[2]string) string {
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	at := make([]int, 0, len(parts))
	for i, p := range parts {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n<< /Length %d %s >>\nstream\n%s\nendstream\nendobj\n", i+1, len(p[1]), p[0], p[1])
	}
	index := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(parts)+1)
	for _, a := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", a)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d >>\nstartxref\n%d\n%%%%EOF\n", len(parts)+1, index)
	return b.String()
}

func pack(content string) string {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	_, _ = w.Write([]byte(content))
	_ = w.Close()
	return b.String()
}

func comparePDF(saved, latest, text string) sourcewatch.Result {
	return sourcewatch.Compare([]byte(saved), sourcewatch.Capture{Status: 200, Body: []byte(latest)}, sourcewatch.PDF, text)
}

func TestAPDFIsComparedAsAFile(t *testing.T) {
	file := read(t, utah)
	want(t, sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(file)}, sourcewatch.PDF, utahText), sourcewatch.FirstCopy)
	got := comparePDF(file, file, utahText)
	want(t, got, sourcewatch.Unchanged)

	for name, latest := range map[string]string{
		"other words": pdfOf([2]string{"", "BT (Section 59-12-103, other words) Tj ET"}),
		// Even a file that shows the same words is not called the same.
		"one more line at its end": file + "\n",
		"another version number":   strings.Replace(file, "%PDF-1.4", "%PDF-1.7", 1),
	} {
		got := comparePDF(file, latest, utahText)
		if got.Outcome != sourcewatch.PossibleChange || !got.Outcome.NeedsReview() || got.Old+got.New != "" ||
			!strings.Contains(got.Reason, "a person must open it") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for _, status := range []int{404, 410} {
		want(t, sourcewatch.Compare([]byte(file), sourcewatch.Capture{Status: status}, sourcewatch.PDF, utahText), sourcewatch.Removed)
	}
}

// A file that is not whole, not a PDF or not clearly the right one is a failed
// check, even when the saved copy is the very same bytes.
func TestAPDFThatCannotBeReliedOnIsAFailedCheck(t *testing.T) {
	file := read(t, utah)
	show := func(content string) string { return pdfOf([2]string{"", content}) }
	bomb := pack(strings.Repeat(" ", 17<<20))
	for name, latest := range map[string]string{
		"empty":                       "",
		"a web page":                  read(t, newYork.file),
		"a web page named like a PDF": "%PDF-1.4\n" + read(t, newYork.file),
		"spacing before it":           "\n" + file,
		"only its start":              "%PDF-1.4\n",
		"only its end":                file[strings.Index(file, "xref"):],
		"a piece missing inside":      file[:200] + file[300:],
		"an index at nothing":         strings.Replace(file, "startxref\n", "startxref\n9", 1),
		"an index at zero":            file[:strings.Index(file, "startxref")] + "startxref\n0\n%%EOF\n",
		"locked":                      strings.Replace(file, "trailer\n<<", "trailer\n<< /Encrypt 9 0 R", 1),
		"half of a longer file":       pdfOf([2]string{"/Linearized 1 /L 99999", "BT (59-12-103) Tj ET"}),
		"another document":            show("BT (Section 59-12-104) Tj ET"),
		"no text":                     show("0 0 m 10 10 l S"),
		"the text in its data only":   show("(59-12-103) /Name BT ET"),
		"the text in a comment":       show("BT % (59-12-103) Tj\nET"),
		"letters by number":           show("BT <0012001300140015> Tj ET"),
		"the text as a picture":       pdfOf([2]string{"/Subtype /Image", "BT (59-12-103) Tj ET"}),
		"a damaged part":              pdfOf([2]string{"/Filter /FlateDecode", pack("BT (59-12-103) Tj ET")[:12]}),
		"a part that opens to a lot":  pdfOf([2]string{"/Filter /FlateDecode", bomb}, [2]string{"", "BT (59-12-103) Tj ET"}),
		"too large":                   file + strings.Repeat("\n", sourcewatch.MaxBytes),
	} {
		t.Run(name, func(t *testing.T) {
			if latest == file {
				t.Fatal("the case changed nothing")
			}
			want(t, comparePDF(file, latest, utahText), sourcewatch.CheckFailed)
			want(t, comparePDF(latest, latest, utahText), sourcewatch.CheckFailed)
			want(t, sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(latest)}, sourcewatch.PDF, utahText), sourcewatch.CheckFailed)
		})
	}
	// A PDF where a web page is watched, and a kind this code does not know.
	page := read(t, newYork.file)
	want(t, sourcewatch.Compare([]byte(page), sourcewatch.Capture{Status: 200, Body: []byte(file)}, sourcewatch.HTML, "186-e"), sourcewatch.CheckFailed)
	want(t, sourcewatch.Compare([]byte(page), sourcewatch.Capture{Status: 200, Body: []byte(page)}, "", "186-e"), sourcewatch.CheckFailed)
	want(t, comparePDF(file, file, " "), sourcewatch.CheckFailed)
}

func TestAPDFCutOffAnywhereIsAFailedCheck(t *testing.T) {
	file := read(t, utah)
	for n := range len(strings.TrimRight(file, "\n")) {
		if got := comparePDF(file, file[:n], utahText); got.Outcome != sourcewatch.CheckFailed {
			t.Fatalf("cut at %d of %d: %s", n, len(file), got.Outcome)
		}
	}
}

func TestTheWaysAPDFSpellsItsText(t *testing.T) {
	for name, content := range map[string]string{
		"one string":           "BT /F1 12 Tf (Section 59-12-103.) Tj ET",
		"pieces set close":     "BT [(59-) -20 (12) 15.5 (-103)] TJ ET",
		"letters in hex":       "BT <35392D31322D313033> Tj ET",
		"escapes":              `BT (\0659\05512-10\` + "\n" + `3 \(1\)) Tj ET`,
		"brackets in it":       "BT (see (59-12-103)) ' ET",
		"after another string": "BT (a) Tj 0 -14 Td (59-12-103) Tj ET",
	} {
		for kind, file := range map[string]string{
			"plain": pdfOf([2]string{"", content}), "packed": pdfOf([2]string{"/Filter /FlateDecode", pack(content)}),
			"packed in a list": pdfOf([2]string{"/Filter [ /FlateDecode ]", pack(content)}),
		} {
			got := comparePDF(file, file, utahText)
			if got.Outcome != sourcewatch.Unchanged {
				t.Errorf("%s, %s: %s (%s)", name, kind, got.Outcome, got.Reason)
			}
		}
	}
	// A gap as wide as a space is one, so two numbers do not run together.
	apart := pdfOf([2]string{"", "BT [(59-12-1) -300 (03)] TJ ET"})
	want(t, comparePDF(apart, apart, utahText), sourcewatch.CheckFailed)
}

// Files and pages of the largest size, each made to be slow to read, are compared
// quickly: a check holds its source's lock meanwhile.
func TestTheLargestPageIsComparedQuickly(t *testing.T) {
	// Each takes well under a second. Reading any of them in more than one pass
	// would take minutes, so a slow machine does not fail this.
	const most = 10 * time.Second
	const size = sourcewatch.MaxBytes - 10 // room for the difference
	fill := func(head, unit, tail string) string {
		return head + strings.Repeat(unit, (size-len(head)-len(tail))/len(unit)) + tail
	}
	page := func(unit string) string { return fill("<html><body><p>186-e</p>", unit, "</body></html>") }
	inside := func(head, unit, tail string) string {
		return fill("<html><body><p>186-e</p>"+head, unit, tail+"</body></html>")
	}
	var attributes strings.Builder
	for i := 0; attributes.Len() < size-100; i++ {
		fmt.Fprintf(&attributes, " a%d", i)
	}
	half := sourcewatch.MaxBytes/2/len("<b>") - 100
	for name, body := range map[string]string{
		"plain words":          page("words and more "),
		"many small tags":      page("<b></b>"),
		"many lines":           page("<br>"),
		"many comments":        page("<!---->"),
		"many scripts":         page("<script></script>"),
		"one long script":      inside("<script>", "</", "</script>"),
		"one long comment":     inside("<!--", "--!", "-->"),
		"one long preformat":   inside("<pre>", " \n", "</pre>"),
		"many ampersands":      page("&a"),
		"many entities":        page("&amp;"),
		"spacing only":         page(" "),
		"many attributes":      "<html><body><p>186-e</p><p" + attributes.String() + "></p></body></html>",
		"one long attribute":   inside(`<p title="`, "&quot;", `"></p>`),
		"tags inside each one": "<html><body><p>186-e</p>" + strings.Repeat("<b>", half/2) + strings.Repeat("</b>", half/2) + "</body></html>",
	} {
		t.Run(name, func(t *testing.T) {
			if len(body) > sourcewatch.MaxBytes || len(body) < sourcewatch.MaxBytes/2 {
				t.Fatalf("%d bytes", len(body))
			}
			// Differing at both ends is the most there is to compare and to show.
			other := edit(t, body, "<p>186-e</p>", "<p>186-e.</p>", "</body>", "x</body>")
			start := time.Now()
			first := sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(body)}, sourcewatch.HTML, "186-e")
			got := compare(body, other, "186-e")
			if took := time.Since(start); took > most {
				t.Errorf("took %v", took)
			}
			if first.Outcome != sourcewatch.FirstCopy || got.Outcome != sourcewatch.PossibleChange {
				t.Errorf("%s (%s), then %s (%s)", first.Outcome, first.Reason, got.Outcome, got.Reason)
			}
		})
	}

	small := pack("BT (x) Tj ET")
	parts := func(about, content string) string {
		each := len(pdfOf([2]string{about, content})) - len(pdfOf()) + 20
		all := make([][2]string, sourcewatch.MaxBytes/(each+20))
		for i := range all {
			all[i] = [2]string{about, content}
		}
		all[0] = [2]string{"", "BT (59-12-103) Tj ET"}
		return pdfOf(all...)
	}
	for name, file := range map[string]string{
		"many parts":          parts("", "BT (x) Tj ET"),
		"many packed parts":   parts("/Filter /FlateDecode", small),
		"words without end":   pdfOf([2]string{"", "BT (59-12-103) Tj " + strings.Repeat("(", sourcewatch.MaxBytes-1000)}),
		"hex without end":     pdfOf([2]string{"", "BT (59-12-103) Tj " + strings.Repeat("<1", sourcewatch.MaxBytes/2-1000)}),
		"many streams named":  pdfOf([2]string{"", "BT (59-12-103) Tj ET " + strings.Repeat("stream ", sourcewatch.MaxBytes/7-1000)}),
		"nearly all it opens": pdfOf([2]string{"/Filter /FlateDecode", pack("BT (59-12-103) Tj " + strings.Repeat("(x) Tj ", 15<<20/7))}),
	} {
		t.Run("pdf/"+name, func(t *testing.T) {
			if len(file) > sourcewatch.MaxBytes {
				t.Fatalf("%d bytes", len(file))
			}
			start := time.Now()
			got := comparePDF(file, strings.Replace(file, "%PDF-1.4", "%PDF-1.5", 1), utahText)
			if took := time.Since(start); took > most {
				t.Errorf("took %v", took)
			}
			want(t, got, sourcewatch.PossibleChange)
		})
	}
}
