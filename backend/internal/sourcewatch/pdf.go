package sourcewatch

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// This is not a PDF reader. It answers three questions about a file: is it a PDF,
// is it all there, and does it show the expected text. What the file says is never
// compared: that takes a person. As with a web page, every doubt is an error.
//
// The text is found only where a file spells it in plain letters, packed or not.
// Many real PDFs number the letters of their own fonts instead. Such a file does
// not show the expected text here, so its check fails; it does not pass.

// maxPDFOpened bounds what the packed parts of one file may open to in all. A
// small file can be made to open to gigabytes.
const maxPDFOpened = 16 << 20

// pdfSpace is what a PDF counts as spacing.
const pdfSpace = "\x00\t\n\f\r "

var (
	pdfStart = regexp.MustCompile(`^%PDF-[12]\.[0-9]`)
	pdfEnd   = regexp.MustCompile(`startxref[\x00\s]+([0-9]{1,10})[\x00\s]+%%EOF$`)
	pdfIndex = regexp.MustCompile(`^(xref[\x00\s]|[0-9]+[\x00\s]+[0-9]+[\x00\s]+obj)`)
	// pdfWhole is the length a file made for reading while it loads gives itself.
	pdfWhole = regexp.MustCompile(`/L[\x00\s]+([0-9]{1,10})`)
	// pdfNotText marks the packed parts that hold no text a page shows.
	pdfNotText = regexp.MustCompile(`/(XRef|ObjStm|Image|Metadata|Length1|Length2|Length3|FontFile[23]?|DecodeParms)\b`)
	pdfFilter  = regexp.MustCompile(`/Filter[\x00\s]*\[?[\x00\s]*(/[A-Za-z0-9]+)([\x00\s]*/[A-Za-z0-9]+Decode)?`)
)

// readPDF returns a page with the text the file shows, and no tokens.
func readPDF(body []byte) (page, error) {
	switch {
	case len(body) == 0:
		return page{}, errors.New("it is empty")
	case len(body) > MaxBytes:
		return page{}, errors.New("it is too large")
	case !pdfStart.Match(body):
		return page{}, errors.New("it is not a PDF")
	}
	// A PDF is read from its end: the last lines say where its index is, and the
	// index says where everything else is. A file cut anywhere loses them.
	whole := bytes.TrimRight(body, pdfSpace)
	tail := whole[max(len(whole)-64, 0):]
	end := pdfEnd.FindSubmatch(tail)
	if end == nil {
		return page{}, errCutOff
	}
	at, err := strconv.Atoi(string(end[1]))
	if err != nil || at <= 0 || at >= len(whole) || !pdfIndex.Match(whole[at:min(at+64, len(whole))]) {
		return page{}, errors.New("its index is not where the file says it is, so part of it is missing")
	}
	if head := body[:min(1024, len(body))]; bytes.Contains(head, []byte("/Linearized")) {
		m := pdfWhole.FindSubmatch(head)
		if m == nil {
			return page{}, errCutOff
		}
		if l, err := strconv.Atoi(string(m[1])); err != nil || l > len(body) {
			return page{}, errCutOff
		}
	}
	if bytes.Contains(whole[at:], []byte("/Encrypt")) {
		return page{}, errors.New("it is locked")
	}
	text, err := pdfText(whole)
	if err != nil {
		return page{}, err
	}
	if text == "" {
		return page{}, errors.New("it shows no text that this check can read")
	}
	return page{visible: text}, nil
}

// pdfText is the text the file's parts show, spacing collapsed. It passes over
// the file once.
func pdfText(body []byte) (string, error) {
	var (
		out    strings.Builder
		opener io.ReadCloser
		left   = int64(maxPDFOpened)
	)
	for from := 0; ; {
		i := bytes.Index(body[from:], []byte("stream"))
		if i < 0 {
			break
		}
		word := from + i
		data := word + len("stream")
		before := bytes.TrimRight(body[from:word], pdfSpace)
		if !bytes.HasSuffix(before, []byte(">>")) {
			from = data
			continue
		}
		size := bytes.Index(body[data:], []byte("endstream"))
		if size < 0 {
			return "", errCutOff
		}
		// What describes the part stands just before it.
		about := before[max(len(before)-2048, 0):]
		if o := bytes.LastIndex(about, []byte("obj")); o >= 0 {
			about = about[o:]
		}
		part := body[data : data+size]
		from = data + size + len("endstream")
		part = bytes.TrimPrefix(bytes.TrimPrefix(part, []byte("\r")), []byte("\n"))
		if pdfNotText.Match(about) {
			continue
		}
		if f := pdfFilter.FindSubmatch(about); f != nil {
			if string(f[1]) != "/FlateDecode" || len(f[2]) > 0 {
				continue
			}
			var err error
			if opener == nil {
				opener, err = zlib.NewReader(bytes.NewReader(part))
			} else {
				err = opener.(zlib.Resetter).Reset(bytes.NewReader(part), nil)
			}
			if err == nil {
				part, err = io.ReadAll(io.LimitReader(opener, left+1))
			}
			if err != nil {
				return "", errors.New("a part of it is damaged")
			}
			if left -= int64(len(part)); left < 0 {
				return "", errors.New("it unpacks to more than this check reads")
			}
		}
		showText(&out, part)
	}
	return strings.Join(strings.Fields(out.String()), " "), nil
}

// showText adds the text a part of a page draws: the strings given to an operator
// that shows them, between BT and ET. It passes over the part once.
func showText(out *strings.Builder, src []byte) {
	var pending strings.Builder
	drawing := false
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '%':
			for i < len(src) && src[i] != '\n' && src[i] != '\r' {
				i++
			}
		case c == '(':
			i = literal(&pending, src, i+1)
		case c == '<' && i+1 < len(src) && src[i+1] != '<':
			n := bytes.IndexByte(src[i:], '>')
			if n < 0 {
				return
			}
			spelled := strings.Join(strings.Fields(string(src[i+1:i+n])), "")
			if len(spelled)%2 == 1 {
				spelled += "0"
			}
			if letters, err := hex.DecodeString(spelled); err == nil {
				for _, l := range letters {
					pending.WriteRune(rune(l))
				}
			}
			i += n + 1
		case strings.IndexByte(pdfSpace+"[]<>{})", c) >= 0:
			i++
		default:
			from := i
			for i++; i < len(src) && strings.IndexByte(pdfSpace+"[]<>{}()/%", src[i]) < 0; i++ {
			}
			switch word := string(src[from:i]); word {
			case "BT", "ET":
				drawing = word == "BT"
				pending.Reset()
			case "Tj", "TJ", "'", "\"":
				if drawing {
					out.WriteString(pending.String())
					out.WriteByte(' ')
				}
				pending.Reset()
			default:
				// In a list of strings, a number well below zero is a gap as wide
				// as a space. Any other word is not one that shows text.
				if strings.Trim(word, "+-.0123456789") != "" {
					if c != '/' {
						pending.Reset()
					}
				} else if n, _, _ := strings.Cut(word, "."); len(n) > 4 || len(n) == 4 && n[0] == '-' && n[1] >= '2' {
					pending.WriteByte(' ')
				}
			}
		}
	}
}

// literal reads a string in brackets from after its first bracket, and returns
// where it ends.
func literal(out *strings.Builder, src []byte, i int) int {
	for depth := 1; i < len(src); i++ {
		c := src[i]
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i + 1
			}
		case '\\':
			if i++; i >= len(src) {
				return i
			}
			switch c = src[i]; {
			case c >= '0' && c <= '7':
				n := 0
				for k := 0; k < 3 && i < len(src) && src[i] >= '0' && src[i] <= '7'; k++ {
					n, i = n*8+int(src[i]-'0'), i+1
				}
				i--
				c = byte(n & 0xff)
			case strings.IndexByte("nrtbf", c) >= 0:
				c = ' '
			case c == '\r' || c == '\n':
				if c == '\r' && i+1 < len(src) && src[i+1] == '\n' {
					i++
				}
				continue
			}
		}
		out.WriteRune(rune(c))
	}
	return i
}
