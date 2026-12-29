package sourcewatch

import (
	"errors"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This is a strict reader for a small, well-formed subset of HTML. It does not
// repair anything. A browser guesses at what a broken page meant; a watcher that
// guesses can report "no change" for a page it half read, so here every doubt is
// an error. In particular every element that has an end tag in this subset must
// be closed, which is what makes a cut-off page unreadable.

// MaxBytes is the largest page or file that is read: 2 MB.
const MaxBytes = 2 << 20

// token is one piece of a page's content: a tag or a run of text. The flag keeps
// text that spells a tag apart from the tag.
type token struct {
	markup bool
	text   string
}

type page struct {
	// tokens is the content compared. Two pages with equal tokens say the same. A
	// PDF has none: its file is compared.
	tokens []token
	// visible is the text shown, spacing collapsed.
	visible         string
	asksForPassword bool
}

type attribute struct{ name, value string }

type element struct {
	name string
	// dropped marks a plain wrapper, which leaves no token.
	dropped bool
}

var (
	// voidElements have no end tag.
	voidElements = set("area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr")
	// rawElements hold text that is not markup.
	rawElements = set("script", "style", "textarea", "title")
	// blockElements start on their own line, so spacing next to them is layout.
	blockElements = set("address", "article", "aside", "blockquote", "body", "br", "caption", "col", "colgroup", "dd", "div",
		"dl", "dt", "footer", "h1", "h2", "h3", "h4", "h5", "h6", "head", "header", "hr", "html", "li", "link", "main",
		"meta", "nav", "ol", "p", "pre", "script", "section", "style", "table", "tbody", "td", "tfoot", "th", "thead",
		"title", "tr", "ul")
	// wrappers with no attribute only group what they hold.
	wrappers = set("article", "div", "main", "section", "span")
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var errCutOff = errors.New("it ends before the page does")

type reader struct {
	out     page
	stack   []element
	text    strings.Builder
	visible strings.Builder
	// afterBlock is true when the last boundary was a block, so that spacing at
	// the start of the next text is layout.
	afterBlock           bool
	sawRoot, sawBody     bool
	insideHead, keptText int
}

func readPage(body []byte) (page, error) {
	switch {
	case len(body) == 0:
		return page{}, errors.New("it is empty")
	case len(body) > MaxBytes:
		return page{}, errors.New("it is too large")
	case !utf8.Valid(body) || slices.Contains(body, 0):
		return page{}, errors.New("it is not text")
	}
	r := &reader{afterBlock: true}
	src := strings.TrimPrefix(string(body), "\ufeff")
	for src != "" {
		var err error
		if src, err = r.next(src); err != nil {
			return page{}, err
		}
	}
	if !r.sawRoot || !r.sawBody || len(r.stack) != 0 {
		return page{}, errCutOff
	}
	r.out.visible = strings.Join(strings.Fields(r.visible.String()), " ")
	if r.out.visible == "" {
		return page{}, errors.New("it shows no text")
	}
	return r.out, nil
}

// next reads one run of text, comment or tag from the front of src.
func (r *reader) next(src string) (string, error) {
	if src[0] != '<' {
		end := strings.IndexByte(src, '<')
		if end < 0 {
			end = len(src)
		}
		return src[end:], r.addText(html.UnescapeString(src[:end]))
	}
	switch {
	case strings.HasPrefix(src, "<!--"):
		rest := src[len("<!--"):]
		end := strings.Index(rest, "-->")
		// A browser ends these comments earlier than "-->", and would show what
		// this reader hid.
		if end < 0 || strings.HasPrefix(rest, ">") || strings.HasPrefix(rest, "->") || strings.Contains(rest[:end], "--!>") {
			return "", errors.New("a comment is not closed properly")
		}
		return rest[end+len("-->"):], nil
	case strings.HasPrefix(asciiLower(src[:min(len(src), 9)]), "<!doctype"):
		end := strings.IndexByte(src, '>')
		if end < 0 || r.sawRoot {
			return "", errors.New("a document type is out of place")
		}
		return src[end+1:], nil
	case strings.HasPrefix(src, "</"):
		return r.endTag(src[len("</"):])
	default:
		return r.startTag(src[len("<"):])
	}
}

func (r *reader) addText(s string) error {
	if len(r.stack) == 0 {
		if strings.TrimSpace(s) != "" {
			return errors.New("there is text outside the page")
		}
		return nil
	}
	r.text.WriteString(s)
	if r.insideHead == 0 {
		r.visible.WriteString(s)
	}
	return nil
}

// boundary ends the current run of text at a tag.
func (r *reader) boundary(block bool) {
	s := r.text.String()
	r.text.Reset()
	if r.keptText == 0 {
		s = collapse(s)
		if r.afterBlock {
			s = strings.TrimPrefix(s, " ")
		}
		if block {
			s = strings.TrimSuffix(s, " ")
		}
	}
	if s != "" {
		r.out.tokens = append(r.out.tokens, token{text: s})
	}
	r.afterBlock = block
	if block {
		r.visible.WriteByte(' ')
	}
}

func (r *reader) startTag(src string) (string, error) {
	name, src := tagName(src)
	if name == "" {
		return "", errors.New("a \"<\" does not start a tag")
	}
	attrs, selfClosed, src, err := attributes(src)
	if err != nil {
		return "", err
	}
	void := voidElements[name]
	if selfClosed && !void {
		return "", errors.New("<" + shown(name) + "/> closes an element that needs an end tag")
	}
	if len(r.stack) == 0 {
		if r.sawRoot || name != "html" {
			return "", errors.New("it is not a single HTML page")
		}
		r.sawRoot = true
	}
	switch name {
	case "body":
		r.sawBody = true
	case "input":
		if strings.EqualFold(value(attrs, "type"), "password") {
			r.out.asksForPassword = true
		}
	}

	plain := wrappers[name] && len(attrs) == 0
	// A plain span is inside a line: it is as if it were not there.
	if plain && name == "span" {
		r.stack = append(r.stack, element{name: name, dropped: true})
		return src, nil
	}
	r.boundary(blockElements[name])
	if !plain {
		r.out.tokens = append(r.out.tokens, token{markup: true, text: openTag(name, attrs)})
	}
	if void {
		return src, nil
	}
	r.stack = append(r.stack, element{name: name, dropped: plain})
	switch name {
	case "head":
		r.insideHead++
	case "pre":
		r.keptText++
	}
	if !rawElements[name] {
		return src, nil
	}
	end := endTagOf(src, name)
	if end < 0 {
		return "", errCutOff
	}
	if content := strings.TrimSpace(src[:end]); content != "" {
		r.out.tokens = append(r.out.tokens, token{text: content})
	}
	return src[end:], nil
}

func (r *reader) endTag(src string) (string, error) {
	name, src := tagName(src)
	src = strings.TrimLeftFunc(src, unicode.IsSpace)
	if name == "" || !strings.HasPrefix(src, ">") {
		return "", errors.New("an end tag is broken")
	}
	if len(r.stack) == 0 || r.stack[len(r.stack)-1].name != name {
		return "", errors.New("</" + shown(name) + "> does not match what is open")
	}
	closed := r.stack[len(r.stack)-1]
	if !closed.dropped || name != "span" {
		r.boundary(blockElements[name])
		if !closed.dropped {
			r.out.tokens = append(r.out.tokens, token{markup: true, text: "</" + name + ">"})
		}
	}
	r.stack = r.stack[:len(r.stack)-1]
	switch name {
	case "head":
		r.insideHead--
	case "pre":
		r.keptText--
	}
	return src[1:], nil
}

// endTagOf is where the end tag of a raw element starts, or -1. It reads no
// further than that tag, so a page of many raw elements is still read once.
func endTagOf(src, name string) int {
	for from := 0; ; {
		i := strings.Index(src[from:], "</")
		if i < 0 {
			return -1
		}
		at := from + i
		from = at + len("</")
		if asciiLower(src[from:min(len(src), from+len(name))]) == name {
			return at
		}
	}
}

// shown is a tag name as a reason names it. The page chose the name, and a
// reason too long to record would lose the failed check with it.
func shown(name string) string {
	const most = 40
	if len(name) <= most {
		return name
	}
	return name[:most] + "..."
}

func tagName(src string) (string, string) {
	i := 0
	for i < len(src) && (isLetter(src[i]) || i > 0 && (src[i] == '-' || src[i] >= '0' && src[i] <= '9')) {
		i++
	}
	return asciiLower(src[:i]), src[i:]
}

// attributes reads to the end of a start tag, returning them sorted by name.
func attributes(src string) ([]attribute, bool, string, error) {
	var attrs []attribute
	for {
		rest := strings.TrimLeftFunc(src, unicode.IsSpace)
		spaced := len(rest) < len(src)
		src = rest
		switch {
		case src == "":
			return nil, false, "", errCutOff
		case strings.HasPrefix(src, ">"), strings.HasPrefix(src, "/>"):
			slices.SortFunc(attrs, func(a, b attribute) int { return strings.Compare(a.name, b.name) })
			for i := 1; i < len(attrs); i++ {
				if attrs[i].name == attrs[i-1].name {
					return nil, false, "", errors.New("a tag names an attribute twice")
				}
			}
			rest, selfClosed := strings.CutPrefix(src, "/")
			return attrs, selfClosed, rest[1:], nil
		case !spaced:
			return nil, false, "", errors.New("a tag is broken")
		}
		end := strings.IndexFunc(src, func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("/>=\"'<", c) })
		if end <= 0 {
			return nil, false, "", errors.New("a tag is broken")
		}
		a := attribute{name: asciiLower(src[:end])}
		src = src[end:]
		if after := strings.TrimLeftFunc(src, unicode.IsSpace); strings.HasPrefix(after, "=") {
			v, remaining, err := attributeValue(strings.TrimLeftFunc(after[1:], unicode.IsSpace))
			if err != nil {
				return nil, false, "", err
			}
			a.value, src = html.UnescapeString(v), remaining
		}
		attrs = append(attrs, a)
	}
}

func attributeValue(src string) (string, string, error) {
	if src == "" {
		return "", "", errCutOff
	}
	if q := src[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(src[1:], q)
		if end < 0 {
			return "", "", errCutOff
		}
		return src[1 : end+1], src[end+2:], nil
	}
	end := strings.IndexFunc(src, func(c rune) bool { return unicode.IsSpace(c) || c == '>' })
	if end <= 0 || strings.ContainsAny(src[:end], "\"'<=`") {
		return "", "", errors.New("an attribute value is broken")
	}
	return src[:end], src[end:], nil
}

func openTag(name string, attrs []attribute) string {
	var b strings.Builder
	b.WriteString("<" + name)
	for _, a := range attrs {
		b.WriteString(" " + a.name + "=" + strconv.Quote(a.value))
	}
	b.WriteString(">")
	return b.String()
}

func value(attrs []attribute, name string) string {
	for _, a := range attrs {
		if a.name == name {
			return a.value
		}
	}
	return ""
}

// collapse turns each run of spacing into one space, keeping one at either end.
func collapse(s string) string {
	var b strings.Builder
	spacing := false
	for _, c := range s {
		if unicode.IsSpace(c) {
			spacing = true
			continue
		}
		if spacing {
			b.WriteByte(' ')
			spacing = false
		}
		b.WriteRune(c)
	}
	if spacing {
		b.WriteByte(' ')
	}
	return b.String()
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// asciiLower lowers ASCII only, so that positions in the result are positions
// in the input.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
