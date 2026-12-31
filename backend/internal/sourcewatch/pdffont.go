package sourcewatch

import (
	"bytes"
	"encoding/hex"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Many PDFs number the letters of their own fonts, and carry a table that says
// which letter each number is (ToUnicode): it is what a viewer copies text with.
// The text is read with that table, and only with it. A letter it does not name is
// a mark no expected text holds, so a file that leaves some out does not pass.
//
// Which table belongs to a string is found as a viewer finds it: the page, or the
// drawing used on it, names its fonts, and the text names the one it is set in.

// maxPDFWork bounds how much of a file is looked through for its fonts, in bytes,
// counting every pass, and how many letters its tables may name. A file can be
// made to lead from one part to another without end.
const maxPDFWork = 64 << 20

var (
	errPDFTangled = errors.New("its parts refer to each other in too tangled a way")

	pdfObject   = regexp.MustCompile(`([0-9]{1,9})[\x00\s]+[0-9]{1,5}[\x00\s]+obj\b`)
	pdfRefShape = regexp.MustCompile(`^([0-9]{1,9})[\x00\s]+[0-9]{1,5}[\x00\s]+R$`)
	pdfRefs     = regexp.MustCompile(`([0-9]{1,9})[\x00\s]+[0-9]{1,5}[\x00\s]+R\b`)
)

// pdfFont is how a font of the file spells.
type pdfFont struct {
	// wide is true when a letter is two bytes long.
	wide    bool
	letters map[int]string
}

// pdfFonts is the fonts a page or a drawing names. A name with no table is there
// with nothing: its text is read as plain letters.
type pdfFonts map[string]*pdfFont

// pdfObjects is the numbered objects of a file, and the fonts found among them.
type pdfObjects struct {
	body map[int][]byte
	// data is the unpacked content of the objects that are ToUnicode tables.
	data  func(int) ([]byte, error)
	work  int
	fonts map[int]*pdfFont
	named map[int]pdfFonts
}

func newPDFObjects(data func(int) ([]byte, error)) *pdfObjects {
	return &pdfObjects{body: map[int][]byte{}, data: data, work: maxPDFWork, fonts: map[int]*pdfFont{}, named: map[int]pdfFonts{}}
}

// add finds the objects that begin in a stretch of the file with no stream in it.
// The number of the last is returned, because the stream that follows is its own.
func (o *pdfObjects) add(text []byte) int {
	found := pdfObject.FindAllSubmatchIndex(text, -1)
	last := 0
	for i, f := range found {
		end := len(text)
		if i+1 < len(found) {
			end = found[i+1][0]
		}
		last, _ = strconv.Atoi(string(text[f[2]:f[3]]))
		o.body[last] = bytes.TrimSpace(bytes.TrimSuffix(bytes.TrimSpace(text[f[1]:end]), []byte("endobj")))
	}
	return last
}

// addPacked finds the objects in a part that packs several: a list of numbers and
// places, and from first on the objects.
func (o *pdfObjects) addPacked(part []byte, first int) {
	if first <= 0 || first > len(part) {
		return
	}
	list := bytes.Fields(part[:first])
	for i := 0; i+1 < len(list); i += 2 {
		number, err := strconv.Atoi(string(list[i]))
		at, err2 := strconv.Atoi(string(list[i+1]))
		if err != nil || err2 != nil || at < 0 || at > len(part)-first {
			return
		}
		end := len(part) - first
		if i+3 < len(list) {
			if next, err := strconv.Atoi(string(list[i+3])); err == nil && next >= at && next < end {
				end = next
			}
		}
		o.body[number] = bytes.TrimSpace(part[first+at : first+end])
	}
}

// spend counts work, and reports whether some is left.
func (o *pdfObjects) spend(n int) bool {
	o.work -= n + 1
	return o.work >= 0
}

// follow is a value, or what it refers to.
func (o *pdfObjects) follow(v []byte) []byte {
	if n, ok := refersTo(v); ok {
		return o.body[n]
	}
	return v
}

func refersTo(v []byte) (int, bool) {
	if len(v) > 32 {
		return 0, false
	}
	m := pdfRefShape.FindSubmatch(v)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(string(m[1]))
	return n, err == nil
}

// entries calls each with every name of a dictionary and its value, until it
// returns false.
func (o *pdfObjects) entries(dict []byte, each func(name string, value []byte) bool) {
	if !bytes.HasPrefix(dict, []byte("<<")) || !o.spend(len(dict)) {
		return
	}
	for i := 2; ; {
		i = pastSpace(dict, i)
		if i >= len(dict) || dict[i] != '/' {
			return
		}
		end := pastWord(dict, i+1)
		name := string(dict[i+1 : end])
		from := pastSpace(dict, end)
		if i = pastValue(dict, from); i <= from {
			return
		}
		if !each(name, bytes.TrimSpace(dict[from:i])) {
			return
		}
	}
}

// entry is the value a dictionary gives a name, or nothing.
func (o *pdfObjects) entry(dict []byte, name string) []byte {
	var out []byte
	o.entries(dict, func(n string, v []byte) bool {
		if n == name {
			out = v
		}
		return out == nil
	})
	return out
}

// owners says which fonts each stream names, by the number of the stream: a page
// names them for its contents, and a drawing for itself.
func (o *pdfObjects) owners() (map[int]pdfFonts, error) {
	out, listed := map[int]pdfFonts{}, map[int]bool{}
	// In order, so that a stream two pages use is read the same way each time.
	for _, number := range slices.Sorted(maps.Keys(o.body)) {
		body := o.body[number]
		// Most objects are neither, and are not taken apart.
		if !bytes.Contains(body, []byte("/Contents")) && !bytes.Contains(body, []byte("/Form")) {
			continue
		}
		switch {
		case string(o.entry(body, "Type")) == "/Page":
			fonts := o.pageFonts(number, 0)
			// The first page to use a stream names its fonts.
			give := func(n int) {
				if _, given := out[n]; !given {
					out[n] = fonts
				}
			}
			contents := o.entry(body, "Contents")
			if n, ok := refersTo(contents); ok {
				if !bytes.HasPrefix(o.body[n], []byte("[")) {
					give(n)
					continue
				}
				// A list that many pages share is read once.
				if listed[n] {
					continue
				}
				listed[n], contents = true, o.body[n]
			}
			if !o.spend(len(contents)) {
				return nil, errPDFTangled
			}
			for _, m := range pdfRefs.FindAllSubmatch(contents, -1) {
				if n, err := strconv.Atoi(string(m[1])); err == nil {
					give(n)
				}
			}
		case string(o.entry(body, "Subtype")) == "/Form":
			if r := o.entry(body, "Resources"); r != nil {
				out[number] = o.fontsOf(r)
			}
		}
	}
	if o.work < 0 {
		return nil, errPDFTangled
	}
	return out, nil
}

// pageFonts is the fonts of a page, which it may leave to the part above it.
func (o *pdfObjects) pageFonts(number, depth int) pdfFonts {
	const deepest = 32
	if fonts, ok := o.named[number]; ok {
		return fonts
	}
	var fonts pdfFonts
	body := o.body[number]
	if r := o.entry(body, "Resources"); r != nil {
		fonts = o.fontsOf(r)
	} else if n, ok := refersTo(o.entry(body, "Parent")); ok && depth < deepest {
		fonts = o.pageFonts(n, depth+1)
	}
	o.named[number] = fonts
	return fonts
}

func (o *pdfObjects) fontsOf(resources []byte) pdfFonts {
	// What is referred to is shared by many pages, so it is read once.
	number, shared := refersTo(resources)
	if shared {
		if fonts, ok := o.named[number]; ok {
			return fonts
		}
	}
	out := pdfFonts{}
	o.entries(o.follow(o.entry(o.follow(resources), "Font")), func(name string, v []byte) bool {
		out[name] = o.font(v)
		return o.work >= 0
	})
	if shared {
		o.named[number] = out
	}
	return out
}

// font is how a font spells, or nothing when the file has no table for it.
func (o *pdfObjects) font(v []byte) *pdfFont {
	number, shared := refersTo(v)
	if shared {
		if f, ok := o.fonts[number]; ok {
			return f
		}
	}
	var out *pdfFont
	dict := o.follow(v)
	if table, ok := refersTo(o.entry(dict, "ToUnicode")); ok {
		wide := string(o.entry(dict, "Subtype")) == "/Type0"
		encoding := string(o.entry(dict, "Encoding"))
		// Any other way to number the letters of a wide font is not read.
		if !wide || encoding == "/Identity-H" || encoding == "/Identity-V" {
			if data, err := o.data(table); err == nil {
				out = &pdfFont{wide: wide, letters: o.letters(data)}
			}
		}
	}
	if shared {
		o.fonts[number] = out
	}
	return out
}

// letters reads a ToUnicode table: single numbers with their letters, and runs of
// numbers with the letter of the first or a list.
func (o *pdfObjects) letters(table []byte) map[int]string {
	out := map[int]string{}
	if !o.spend(len(table)) {
		return out
	}
	var (
		given  [][]byte
		inList bool
		list   []string
	)
	for i := 0; i < len(table); {
		switch c := table[i]; {
		case bytes.HasPrefix(table[i:], []byte("<<")):
			i += 2
		case c == '<':
			end := bytes.IndexByte(table[i:], '>')
			if end < 0 {
				return out
			}
			spelled, err := hex.DecodeString(string(bytes.Join(bytes.Fields(table[i+1:i+end]), nil)))
			if err != nil {
				return map[int]string{}
			}
			if inList {
				list = append(list, utf16Text(spelled))
			} else {
				given = append(given, spelled)
			}
			i += end + 1
		case c == '[':
			inList, list = true, nil
			i++
		case c == ']':
			inList = false
			// The list is for the run just before it. Those before that stay.
			if runs := len(given) - 2; runs >= 0 {
				from, to := number(given[runs]), number(given[runs+1])
				given = given[:runs]
				for k, letter := range list {
					if from+k > to || from+k > 0xffff || !o.spend(1) {
						break
					}
					out[from+k] = letter
				}
			}
			i++
		case strings.IndexByte(pdfSpace+"<>(){}/", c) >= 0:
			i++
		default:
			end := max(pastWord(table, i), i+1)
			switch string(table[i:end]) {
			case "endbfchar":
				for k := 0; k+1 < len(given); k += 2 {
					if n := number(given[k]); n <= 0xffff && o.spend(1) {
						out[n] = utf16Text(given[k+1])
					}
				}
			case "endbfrange":
				for k := 0; k+2 < len(given); k += 3 {
					from, to, letter := number(given[k]), number(given[k+1]), given[k+2]
					for n := from; n <= min(to, 0xffff) && len(letter) > 0 && o.spend(1); n++ {
						out[n] = utf16Text(letter)
						// Only the last byte counts up, so a run ends with it.
						if letter = bytes.Clone(letter); letter[len(letter)-1] == 0xff {
							break
						}
						letter[len(letter)-1]++
					}
				}
			}
			given = given[:0]
			i = end
		}
	}
	return out
}

func number(b []byte) int {
	if len(b) == 0 || len(b) > 2 {
		return 0x10000
	}
	n := 0
	for _, c := range b {
		n = n<<8 | int(c)
	}
	return n
}

func utf16Text(b []byte) string {
	if len(b) == 1 {
		return string(rune(b[0]))
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(units))
}

// notNamed stands for a letter the font's table does not name.
const notNamed = "\ufffd"

// write adds a string as the font spells it. Without a table each byte is a
// letter, as in the older Western set.
func (f *pdfFont) write(out *strings.Builder, spelled []byte) {
	switch {
	case f == nil:
		for _, c := range spelled {
			out.WriteRune(rune(c))
		}
	case f.wide:
		for ; len(spelled) >= 2; spelled = spelled[2:] {
			letter, ok := f.letters[int(spelled[0])<<8|int(spelled[1])]
			if !ok {
				letter = notNamed
			}
			out.WriteString(letter)
		}
		if len(spelled) > 0 {
			out.WriteString(notNamed)
		}
	default:
		for _, c := range spelled {
			letter, ok := f.letters[int(c)]
			if !ok {
				letter = notNamed
			}
			out.WriteString(letter)
		}
	}
}

func pastSpace(b []byte, i int) int {
	for i < len(b) {
		switch {
		case strings.IndexByte(pdfSpace, b[i]) >= 0:
			i++
		case b[i] == '%':
			for i < len(b) && b[i] != '\n' && b[i] != '\r' {
				i++
			}
		default:
			return i
		}
	}
	return i
}

func pastWord(b []byte, i int) int {
	for i < len(b) && strings.IndexByte(pdfSpace+"[]<>{}()/%", b[i]) < 0 {
		i++
	}
	return i
}

// pastValue is where the value that begins at i ends: a dictionary, a list, a
// string, a name, a reference or a word. It is i where there is none.
func pastValue(b []byte, i int) int {
	if i >= len(b) {
		return i
	}
	switch c := b[i]; c {
	case '/':
		return pastWord(b, i+1)
	case '(':
		_, i = literal(nil, b, i+1)
		return i
	case '<', '[':
		return pastNested(b, i)
	case '>', ']', ')', '{', '}':
		return i
	}
	end := pastWord(b, i)
	// Two numbers and an R are a reference.
	if m := pdfRefs.FindIndex(b[i:min(i+32, len(b))]); m != nil && m[0] == 0 {
		return i + m[1]
	}
	return end
}

func pastNested(b []byte, i int) int {
	for depth := 0; i < len(b); {
		two := b[i:min(i+2, len(b))]
		switch {
		case string(two) == "<<":
			depth++
			i += 2
		case string(two) == ">>":
			depth--
			i += 2
		case b[i] == '<':
			end := bytes.IndexByte(b[i:], '>')
			if end < 0 {
				return len(b)
			}
			i += end + 1
		case b[i] == '[':
			depth++
			i++
		case b[i] == ']':
			depth--
			i++
		case b[i] == '(':
			_, i = literal(nil, b, i+1)
		default:
			i++
		}
		if depth <= 0 {
			return i
		}
	}
	return i
}
