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
// The text is found where a file spells it in plain letters, packed or not, and
// where it numbers the letters of its own fonts and says which is which
// (pdffont.go). Any other file does not show the expected text here, so its check
// fails; it does not pass.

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
	pdfObjStm  = regexp.MustCompile(`/ObjStm\b`)
	// pdfPacked is where the objects begin in a part that packs several.
	pdfPacked      = regexp.MustCompile(`/First[\x00\s]+([0-9]{1,9})`)
	pdfDecodeParms = regexp.MustCompile(`/DecodeParms\b`)
	pdfFilter      = regexp.MustCompile(`/Filter[\x00\s]*\[?[\x00\s]*(/[A-Za-z0-9]+)([\x00\s]*/[A-Za-z0-9]+Decode)?`)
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

// pdfPart is one stream of the file, still packed, with what stands before it.
type pdfPart struct {
	number      int
	about, data []byte
}

// pdfFile opens the parts of a file. left is what they may still open to in all.
type pdfFile struct {
	opener io.ReadCloser
	left   int64
}

// open unpacks a part. known is false for one packed in a way this check does not
// read, such as a picture's.
func (f *pdfFile) open(p pdfPart) (data []byte, known bool, err error) {
	packed := pdfFilter.FindSubmatch(p.about)
	if packed == nil {
		return p.data, true, nil
	}
	if string(packed[1]) != "/FlateDecode" || len(packed[2]) > 0 {
		return nil, false, nil
	}
	if f.opener == nil {
		f.opener, err = zlib.NewReader(bytes.NewReader(p.data))
	} else {
		err = f.opener.(zlib.Resetter).Reset(bytes.NewReader(p.data), nil)
	}
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f.opener, f.left+1))
	}
	if err != nil {
		return nil, true, errors.New("a part of it is damaged")
	}
	if f.left -= int64(len(data)); f.left < 0 {
		return nil, true, errors.New("it unpacks to more than this check reads")
	}
	return data, true, nil
}

// pdfText is the text the file's parts show, spacing collapsed. It passes over
// the file once to find the parts, and once over what they hold.
func pdfText(body []byte) (string, error) {
	var (
		out    strings.Builder
		file   = pdfFile{left: maxPDFOpened}
		parts  []pdfPart
		places = map[int]int{}
	)
	objects := newPDFObjects(func(number int) ([]byte, error) {
		at, ok := places[number]
		if !ok {
			return nil, errCutOff
		}
		data, known, err := file.open(parts[at])
		if err == nil && !known {
			err = errors.New("it is packed in a way this check does not read")
		}
		return data, err
	})
	began := 0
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
		number := objects.add(body[began:word])
		from = data + size + len("endstream")
		began = from
		part = bytes.TrimPrefix(bytes.TrimPrefix(part, []byte("\r")), []byte("\n"))
		places[number] = len(parts)
		parts = append(parts, pdfPart{number: number, about: about, data: part})
	}
	objects.add(body[began:])
	for _, p := range parts {
		if first := pdfPacked.FindSubmatch(p.about); first != nil && pdfObjStm.Match(p.about) && !pdfDecodeParms.Match(p.about) {
			data, known, err := file.open(p)
			if err != nil {
				return "", err
			}
			if at, err := strconv.Atoi(string(first[1])); known && err == nil {
				objects.addPacked(data, at)
			}
		}
	}
	fonts, err := objects.owners()
	if err != nil {
		return "", err
	}
	for _, p := range parts {
		if pdfNotText.Match(p.about) {
			continue
		}
		data, known, err := file.open(p)
		if err != nil {
			return "", err
		}
		if known {
			showText(&out, data, fonts[p.number])
		}
	}
	return strings.Join(strings.Fields(out.String()), " "), nil
}

// showText adds the text a part of a page draws: the strings given to an operator
// that shows them, between BT and ET, in the font set for them. It passes over the
// part once.
func showText(out *strings.Builder, src []byte, fonts pdfFonts) {
	var (
		pending strings.Builder
		spelled []byte
		name    string
		font    *pdfFont
		// kept is the fonts to go back to, one for each q without its Q.
		kept []*pdfFont
	)
	drawing := false
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '%':
			for i < len(src) && src[i] != '\n' && src[i] != '\r' {
				i++
			}
		case c == '(':
			spelled, i = literal(spelled[:0], src, i+1)
			font.write(&pending, spelled)
		case c == '<' && i+1 < len(src) && src[i+1] != '<':
			n := bytes.IndexByte(src[i:], '>')
			if n < 0 {
				return
			}
			digits := strings.Join(strings.Fields(string(src[i+1:i+n])), "")
			if len(digits)%2 == 1 {
				digits += "0"
			}
			if letters, err := hex.DecodeString(digits); err == nil {
				font.write(&pending, letters)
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
			case "Tf":
				font = fonts[name]
				pending.Reset()
			case "q":
				kept = append(kept, font)
				pending.Reset()
			case "Q":
				if len(kept) > 0 {
					font, kept = kept[len(kept)-1], kept[:len(kept)-1]
				}
				pending.Reset()
			default:
				// In a list of strings, a number well below zero is a gap as wide
				// as a space. Any other word is not one that shows text.
				if strings.Trim(word, "+-.0123456789") != "" {
					if c != '/' {
						pending.Reset()
					} else {
						name = word[1:]
					}
				} else if n, _, _ := strings.Cut(word, "."); len(n) > 4 || len(n) == 4 && n[0] == '-' && n[1] >= '2' {
					pending.WriteByte(' ')
				}
			}
		}
	}
}

// literal adds the bytes of a string in brackets, read from after its first
// bracket, and returns them with where it ends.
func literal(out, src []byte, i int) ([]byte, int) {
	for depth := 1; i < len(src); i++ {
		c := src[i]
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return out, i + 1
			}
		case '\\':
			if i++; i >= len(src) {
				return out, i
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
				c = "\n\r\t\b\f"[strings.IndexByte("nrtbf", c)]
			case c == '\r' || c == '\n':
				if c == '\r' && i+1 < len(src) && src[i+1] == '\n' {
					i++
				}
				continue
			}
		}
		out = append(out, c)
	}
	return out, i
}
