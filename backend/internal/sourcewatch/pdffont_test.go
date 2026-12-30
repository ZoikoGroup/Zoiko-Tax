package sourcewatch_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

// pdfWith builds a whole PDF of numbered objects, in this order. The files are
// written here, in the ways real ones spell their text.
func pdfWith(objects ...string) string {
	var b strings.Builder
	b.WriteString("%PDF-1.5\n")
	at := make([]int, 0, len(objects))
	for i, o := range objects {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	index := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, a := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", a)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, index)
	return b.String()
}

func stream(about, content string) string {
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(content), about, content)
}

func packedStream(about, content string) string {
	return stream("/Filter /FlateDecode "+about, pack(content))
}

// table is a ToUnicode table, as programs write them.
func table(lines string) string {
	return "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/CIDSystemInfo\n<< /Registry (Adobe)\n/Ordering (UCS)\n/Supplement 0\n>> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n" + lines +
		"\nendcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n"
}

const (
	pageOf   = "<< /Type /Page /Parent 9 0 R /Contents 2 0 R /Resources << /ProcSet [/PDF /Text] /Font << /F1 3 0 R >> >> >>"
	wideFont = "<< /Type /Font /Subtype /Type0 /BaseFont /ABCDEF+Times /Encoding /Identity-H /DescendantFonts [5 0 R] /ToUnicode 4 0 R >>"
	// 59-12-103, by numbers of this font: 5 is 0x18, and the digits count up.
	numbers = "BT /F1 12 Tf <0018001c00100014001500100014001300160010> Tj ET"
	runs    = "2 beginbfrange\n<0013> <001c> <0030>\n<0010> <0010> [<002d>]\nendbfrange"
)

func readable(file string) sourcewatch.Result {
	return sourcewatch.First(sourcewatch.Capture{Status: 200, Body: []byte(file)}, sourcewatch.PDF, utahText)
}

func TestAPDFThatNumbersItsOwnLetters(t *testing.T) {
	singles := "3 beginbfchar\n<01> <0035>\n<02> <0039>\n<03> <002D>\nendbfchar\n4 beginbfchar\n<04> <0031>\n<05> <0032>\n<06> <0030>\n<07> <0033>\nendbfchar"
	narrowFont := "<< /Type /Font /Subtype /TrueType /FirstChar 1 /ToUnicode 4 0 R >>"
	for name, file := range map[string]string{
		"runs of numbers": pdfWith(pageOf, stream("", numbers), wideFont, stream("", table(runs))),
		"all packed":      pdfWith(pageOf, packedStream("", numbers), wideFont, packedStream("", table(runs))),
		"in brackets, with escapes": pdfWith(pageOf, stream("", `BT /F1 12 Tf (\000\030\000\034\000\020\000\024\000\025\000\020\000\024\000\023\000\026) Tj ET`),
			wideFont, stream("", table(runs))),
		"letters of one byte": pdfWith(pageOf, stream("", "BT /F1 11 Tf [<01>-3<02>2<03><0405>1<03>-7<04><0607>] TJ ET"), narrowFont, stream("", table(singles))),
		"fonts of the part above it": pdfWith("<< /Type /Page /Parent 5 0 R /Contents [ 2 0 R ] >>", stream("", numbers), wideFont, stream("", table(runs)),
			"<< /Type /Pages /Kids [1 0 R] /Resources 6 0 R >>", "<< /Font 7 0 R >>", "<< /F1 3 0 R >>"),
		"in a drawing on the page": pdfWith("<< /Type /Page /Contents 5 0 R >>",
			stream("/Type /XObject /Subtype /Form /Resources << /Font << /F1 3 0 R >> >>", numbers), wideFont, stream("", table(runs)), stream("", "/X Do")),
		"objects packed together": func() string {
			packed := []string{pageOf, wideFont}
			first := fmt.Sprintf("1 0 3 %d ", len(packed[0])+1)
			return pdfWith("null", stream("", numbers), "null", stream("", table(runs)),
				packedStream(fmt.Sprintf("/Type /ObjStm /N 2 /First %d", len(first)), first+strings.Join(packed, " ")))
		}(),
		"the font set again after another": pdfWith(strings.Replace(pageOf, "/F1 3 0 R", "/F1 3 0 R /F2 5 0 R", 1),
			stream("", "BT /F1 12 Tf q /F2 12 Tf (x) Tj Q <0018001c0010001400150010001400130016> Tj ET"), wideFont, stream("", table(runs)),
			"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
	} {
		t.Run(name, func(t *testing.T) {
			got := readable(file)
			if got.Outcome != sourcewatch.FirstCopy {
				t.Errorf("%s (%s)", got.Outcome, got.Reason)
			}
		})
	}
}

// What the tables do not say is not guessed: the check fails.
func TestAPDFWithLettersNobodyNames(t *testing.T) {
	for name, file := range map[string]string{
		"no table":                    pdfWith(pageOf, stream("", numbers), strings.Replace(wideFont, "/ToUnicode 4 0 R", "", 1)),
		"a table that is not there":   pdfWith(pageOf, stream("", numbers), wideFont),
		"a letter left out":           pdfWith(pageOf, stream("", numbers), wideFont, stream("", table("1 beginbfrange\n<0013> <001c> <0030>\nendbfrange"))),
		"another numbering":           pdfWith(pageOf, stream("", numbers), strings.Replace(wideFont, "Identity-H", "GBK-EUC-H", 1), stream("", table(runs))),
		"the table of another font":   pdfWith(strings.Replace(pageOf, "/F1", "/F2", 1), stream("", numbers), wideFont, stream("", table(runs))),
		"a damaged table":             pdfWith(pageOf, stream("", numbers), wideFont, stream("/Filter /FlateDecode", pack(table(runs))[:20])),
		"digits that are not digits":  pdfWith(pageOf, stream("", numbers), wideFont, stream("", table("1 beginbfrange\n<00zz> <001c> <0030>\nendbfrange"))),
		"pages above it in a circle":  pdfWith("<< /Type /Page /Parent 5 0 R /Contents 2 0 R >>", stream("", numbers), wideFont, stream("", table(runs)), "<< /Type /Pages /Parent 5 0 R >>"),
		"plain letters in that font":  pdfWith(pageOf, stream("", "BT /F1 12 Tf (59-12-103) Tj ET"), wideFont, stream("", table(runs))),
		"its number hidden in a name": pdfWith(pageOf, stream("", "BT /F1 12 Tf /59-12-103 Tj ET"), wideFont, stream("", table(runs))),
	} {
		t.Run(name, func(t *testing.T) { want(t, readable(file), sourcewatch.CheckFailed) })
	}
}

// Files made to lead from part to part are read soon or refused soon.
func TestAPDFMadeToBeTangled(t *testing.T) {
	// The race detector is given what it is given for the largest page.
	most := 10 * time.Second
	if raceDetector {
		most = 40 * time.Second
	}
	many := func(n int, each string) string { return strings.Repeat(each, n) }
	// Each page names the same long list of fonts, or a long list of its own parts.
	pages := []string{"<< /Font << " + many(40_000, "/F1 3 0 R ") + " >> >>", stream("", numbers), wideFont, stream("", table(runs)), "[" + many(40_000, "2 0 R ") + "]"}
	for range 9_000 {
		pages = append(pages, "<< /Type /Page /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>")
	}
	nested := append([]string(nil), pages[:5]...)
	for range 9_000 {
		nested = append(nested, "<< /Type /Page /Resources 1 0 R /Contents 2 0 R >>")
	}
	fonts := []string{"<< /Type /Page /Contents 2 0 R /Resources << /Font << " + func() string {
		var b strings.Builder
		for i := range 6_000 {
			fmt.Fprintf(&b, "/F%d %d 0 R ", i, 3+2*i)
		}
		return b.String()
	}() + ">> >> >>", stream("", numbers)}
	for i := range 6_000 {
		fonts = append(fonts, fmt.Sprintf("<< /Subtype /Type0 /Encoding /Identity-H /ToUnicode %d 0 R >>", 4+2*i),
			stream("", "beginbfrange <0000> <ffff> [<0030>] <0000> <ffff> <00000000> endbfrange"))
	}
	for name, file := range map[string]string{
		"pages that share a long list of parts": pdfWith(pages...),
		"pages that share a long list of fonts": pdfWith(nested...),
		"tables that name every number":         pdfWith(fonts...),
		"lists in lists":                        pdfWith("<< /Type /Page /Contents 2 0 R /Resources "+many(400_000, "<<"), stream("", numbers)),
		"brackets in brackets":                  pdfWith("<< /Type /Page /Contents 2 0 R /Resources "+many(400_000, "("), stream("", numbers)),
	} {
		t.Run(name, func(t *testing.T) {
			if len(file) > sourcewatch.MaxBytes {
				t.Fatalf("%d bytes", len(file))
			}
			start := time.Now()
			got := readable(file)
			if took := time.Since(start); took > most {
				t.Errorf("took %v", took)
			}
			if got.Outcome != sourcewatch.FirstCopy && got.Outcome != sourcewatch.CheckFailed {
				t.Errorf("%s (%s)", got.Outcome, got.Reason)
			}
			t.Logf("%s after %v: %s", got.Outcome, time.Since(start), got.Reason)
		})
	}
}
