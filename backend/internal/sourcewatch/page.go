package sourcewatch

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/charmap"
)

// A page is read as a browser reads it, with the HTML parser of the Go project,
// and then only what it shows is kept: its words, and the few marks that change
// what words say, such as a strike or the cell of a table. Scripts, styles, icons,
// hidden fields and the names a page gives its parts are not kept.
//
// A browser never says that a page is broken, so the doubt is raised here: a page
// has to reach its own </html>. Some official pages show more after it, such as a
// footer or a second version of a section. A browser shows that too, so it is read
// and compared like the rest.

// MaxBytes is the largest page or file that is read: 2.5 MB. The largest
// official file on the watch list, a chapter of the Minnesota statutes, has 2.37.
const MaxBytes = 5 << 19

// token is one piece of a page's content: a mark or a run of text. The flag keeps
// text that spells a mark apart from the mark.
type token struct {
	markup bool
	text   string
}

type page struct {
	// tokens is the content compared. Two pages with equal tokens say the same. A
	// PDF has none: its file is compared.
	tokens []token
	// rules is what the page's own style sheets hide, strike out or write.
	rules []token
	// visible is the text shown, spacing collapsed.
	visible string
	// refusal says why the page is not the source although it could be read: it
	// asks for a sign-in, or for proof that a person is asking.
	refusal string
}

var (
	// notShown elements show none of the text they hold in a browser that runs
	// scripts.
	notShown = set("audio", "canvas", "datalist", "iframe", "noembed", "noframes", "noscript", "rp", "script", "style",
		"template", "title", "video")
	// blockElements stand apart from the text next to them, so spacing there is
	// layout.
	blockElements = set("address", "article", "aside", "audio", "blockquote", "body", "br", "button", "canvas", "caption",
		"center", "col", "colgroup", "dd", "details", "dialog", "dir", "div", "dl", "dt", "embed", "fieldset", "figcaption",
		"figure", "footer", "form", "frameset", "h1", "h2", "h3", "h4", "h5", "h6", "head", "header", "hgroup", "hr", "html",
		"iframe", "img", "input", "legend", "li", "main", "menu", "nav", "object", "ol", "optgroup", "option", "p", "pre",
		"search", "section", "select", "summary", "table", "tbody", "td", "textarea", "tfoot", "th", "thead", "tr", "ul", "video")
	// marks are the elements that change what the words in them say.
	marks = set("del", "ins", "q", "s", "strike", "sub", "sup", "u")
	// tellingClass finds the class names that say a style strikes or hides.
	tellingClass = regexp.MustCompile(`stri(c?k)|struck|line-?through|repeal|delet|remov|supersed|obsolete|expired|hidden|hide|invisible|d-none`)

	documents = set(".csv", ".doc", ".docx", ".ods", ".odt", ".pdf", ".ppt", ".pptx", ".rtf", ".txt", ".xls", ".xlsx", ".zip")
	pictures  = set(".bmp", ".gif", ".jpeg", ".jpg", ".png", ".tif", ".tiff", ".webp")
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var errCutOff = errors.New("it ends before the page does")

func readPage(body []byte) (page, error) {
	src, err := pageText(body)
	if err != nil {
		return page{}, err
	}
	root, err := parseWhole(src)
	if err != nil {
		return page{}, err
	}
	p := show(root)
	if p.visible == "" {
		return page{}, errors.New("it shows no text")
	}
	return p, nil
}

// declaredCharset finds the character set a page says it is written in. A browser
// looks for it in the same first part of the page.
var declaredCharset = regexp.MustCompile(`(?i)<meta\s[^>]*charset\s*=\s*["']?\s*([a-z0-9_-]+)`)

// pageText is the page's source as text. A page is UTF-8, or says that it is in
// the older Western set, which browsers read as Windows-1252 whichever of its
// names is given. Any other page is not guessed at.
func pageText(body []byte) (string, error) {
	notText := errors.New("it is not text, or is written in a character set this check does not read")
	switch {
	case len(body) == 0:
		return "", errors.New("it is empty")
	case len(body) > MaxBytes:
		return "", errors.New("it is too large")
	case slices.Contains(body, 0):
		return "", notText
	case utf8.Valid(body):
		return strings.TrimPrefix(string(body), "\ufeff"), nil
	}
	if m := declaredCharset.FindSubmatch(body[:min(1024, len(body))]); m != nil {
		switch asciiLower(string(m[1])) {
		case "windows-1252", "cp1252", "iso-8859-1", "iso8859-1", "latin1", "us-ascii", "ascii":
			if text, err := charmap.Windows1252.NewDecoder().Bytes(body); err == nil {
				return string(text), nil
			}
		}
	}
	return "", notText
}

var endTag = regexp.MustCompile(`(?i)</html[\t\n\f\r ]*>`)

// parseWhole parses a page that reaches its own </html>, with all that follows it.
// A page without one was cut off, as far as anyone can tell. The letters may also
// stand in a script or a comment, where they end nothing: to know, the page up to
// there is parsed with a comment behind it, which is found again only if it was not
// swallowed too.
//
// A page cut after an </html> that is not its last is not found out here. It shows
// less than the whole one, so it differs from it.
func parseWhole(src string) (*html.Node, error) {
	const (
		mark = "the end of the page"
		// most bounds the work on a page made to be slow.
		most = 8
	)
	for _, at := range endTag.FindAllStringIndex(src, most) {
		root, err := parse(src[:at[1]], "<!--"+mark+"-->")
		if err != nil {
			return nil, err
		}
		for n := range root.Descendants() {
			if n.Type != html.CommentNode || n.Data != mark {
				continue
			}
			if strings.TrimSpace(src[at[1]:]) == "" {
				return root, nil
			}
			return parse(src)
		}
	}
	return nil, errCutOff
}

// show is what a parsed page shows.
func show(root *html.Node) page {
	s := survey{opened: map[string]bool{}}
	s.look(root)
	r := &reader{afterBlock: true, opened: s.opened}
	for _, t := range s.titles {
		r.mark("<title>")
		r.out.tokens = append(r.out.tokens, token{text: t})
	}
	r.read(root, state{})
	r.boundary(true)
	r.out.rules = s.rules
	r.out.visible = strings.TrimSpace(collapse(r.visible.String()))
	r.out.refusal = s.refusal(r.out.visible)
	return r.out
}

// state is what an element passes on to what is in it.
type state struct {
	// unseen is true where a style keeps the place of the text and hides it.
	unseen bool
	// drawing is true in an SVG picture outside the text it writes.
	drawing bool
}

type reader struct {
	out    page
	opened map[string]bool
	// text is the pieces of the current run of text. A page may be one long piece,
	// so none is copied before it has to be.
	text    []string
	visible strings.Builder
	// afterBlock is true when the last boundary was a block, so that spacing at
	// the start of the next text is layout.
	afterBlock bool
	// kept is how many elements around the text keep its spacing.
	kept int
}

func (r *reader) addText(s string) { r.text = append(r.text, s) }

// boundary ends the current run of text.
func (r *reader) boundary(block bool) {
	s := strings.Join(r.text, "")
	r.text = r.text[:0]
	r.visible.WriteString(s)
	if r.kept == 0 {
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

func (r *reader) mark(text string) {
	r.out.tokens = append(r.out.tokens, token{markup: true, text: text})
}

func (r *reader) children(n *html.Node, in state) {
	for c := range n.ChildNodes() {
		r.read(c, in)
	}
}

func (r *reader) read(n *html.Node, in state) {
	switch n.Type {
	case html.TextNode:
		if !in.unseen && !in.drawing {
			r.addText(n.Data)
		}
		return
	case html.ElementNode:
	default:
		r.children(n, in)
		return
	}

	inline := declarations(value(n, "style"))
	if hidden(n, inline) {
		// Text folded away behind a button or link of the page is there to be
		// opened and read. The mark tells it from text that is always shown.
		if !r.opened[value(n, "id")] && !strings.EqualFold(value(n, "hidden"), "until-found") {
			return
		}
		r.boundary(true)
		r.mark("<" + n.Data + " folded away>")
	}
	switch lastOf(inline, "visibility") {
	case "hidden", "collapse":
		in.unseen = true
	case "visible":
		in.unseen = false
	}
	switch n.Namespace {
	case "svg":
		r.readDrawing(n, in)
		return
	case "math":
		// Where a number stands says what it is: a half is not twelve.
		r.boundary(false)
		r.mark("<" + n.Data + ">")
		r.children(n, in)
		r.boundary(false)
		r.mark("</" + n.Data + ">")
		return
	}

	block := blockElements[n.Data]
	if block {
		r.boundary(true)
	}
	if !in.unseen {
		for _, m := range shownBy(n) {
			r.boundary(block)
			r.mark(m)
		}
		if text := written(n); text != "" {
			r.addText(text)
			r.boundary(true)
		}
	}
	if notShown[n.Data] {
		return
	}
	label := emphasis(n, inline)
	if label != "" {
		r.boundary(block)
		r.mark("<" + label + ">")
	}
	if n.Data == "pre" {
		r.kept++
	}
	r.children(n, in)
	if block {
		r.boundary(true)
	}
	if n.Data == "pre" {
		r.kept--
	}
	if label != "" {
		r.boundary(block)
		r.mark("</" + n.Data + ">")
	}
}

// readDrawing reads an inline SVG picture. An icon is lines and shapes and says
// nothing; a chart may write words and numbers, and those are shown.
func (r *reader) readDrawing(n *html.Node, in state) {
	switch n.Data {
	case "title", "desc", "metadata", "script", "style":
		return
	case "text", "foreignObject":
		in.drawing = false
		r.boundary(true)
		r.children(n, in)
		r.boundary(true)
		return
	case "svg":
		in.drawing = true
	}
	r.children(n, in)
}

// hidden reports whether an element and all that is in it is left out of what the
// page shows, as far as the element itself says so.
func hidden(n *html.Node, inline []declaration) bool {
	return has(n, "hidden") || has(n, "popover") || lastOf(inline, "display") == "none" || n.Data == "dialog" && !has(n, "open")
}

// emphasis is the mark of an element that changes what its words say, or nothing.
func emphasis(n *html.Node, inline []declaration) string {
	label := n.Data
	for _, class := range strings.Fields(value(n, "class")) {
		if tellingClass.MatchString(asciiLower(class)) {
			label += " ." + class
		}
	}
	if style := telling(inline); style != "" {
		label += " " + style
	}
	if label == n.Data && !marks[n.Data] {
		return ""
	}
	return label
}

// shownBy is the marks of what an element shows besides text: the cells of a
// table, the numbers of a list, a choice made, and which file it shows or links to.
func shownBy(n *html.Node) []string {
	with := func(names ...string) string {
		label := n.Data
		for _, name := range names {
			if has(n, name) {
				label += " " + name + "=" + strings.TrimSpace(value(n, name))
			}
		}
		return "<" + label + ">"
	}
	file := func(attribute string, kinds map[string]bool) []string {
		if name := fileName(value(n, attribute), kinds); name != "" {
			return []string{"<" + n.Data + " " + name + ">"}
		}
		return nil
	}
	switch n.Data {
	case "tr":
		return []string{"<tr>"}
	case "td", "th":
		return []string{strings.Replace(with("colspan", "rowspan"), "<th", "<td", 1)}
	case "ol":
		return []string{with("start", "reversed", "type")}
	case "li":
		if n.Parent != nil && n.Parent.Data == "ol" {
			return []string{with("value", "type")}
		}
	case "option":
		if has(n, "selected") {
			return []string{"<selected>"}
		}
	case "input":
		if kind := asciiLower(value(n, "type")); (kind == "checkbox" || kind == "radio") && has(n, "checked") {
			return []string{"<checked>"}
		}
	case "a", "area":
		return file("href", documents)
	case "iframe", "embed":
		return file("src", documents)
	case "object":
		return file("data", documents)
	case "img":
		if name := fileName(value(n, "src"), pictures); name != "" && !icon(n, name) {
			return []string{strings.TrimSpace("<img "+name+" "+collapse(value(n, "alt"))) + ">"}
		}
	}
	return nil
}

// fileName is the name of the file an address leads to, if it is of one of these
// kinds. The rest of the address is left out: that is where values made for one
// visit stand.
func fileName(address string, kinds map[string]bool) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil {
		return ""
	}
	file, _, _ := strings.Cut(u.Path, ";")
	if name := path.Base(file); kinds[asciiLower(path.Ext(name))] {
		return name
	}
	return ""
}

// icon reports whether a picture is decoration: it is described as nothing, named
// an icon, or no larger than one.
func icon(n *html.Node, name string) bool {
	small := func(size string) bool {
		size = strings.TrimSuffix(strings.TrimSpace(size), "px")
		return len(size) == 1 || len(size) == 2 && size <= "32"
	}
	return has(n, "alt") && strings.TrimSpace(value(n, "alt")) == "" || strings.Contains(asciiLower(name), "icon") ||
		small(value(n, "width")) || small(value(n, "height"))
}

// written is the text an element shows that stands in its attributes.
func written(n *html.Node) string {
	switch n.Data {
	case "optgroup", "option":
		return value(n, "label")
	case "input":
		switch asciiLower(value(n, "type")) {
		case "hidden", "password", "checkbox", "radio", "image", "file", "color", "range":
			return ""
		}
	case "textarea":
		if n.FirstChild != nil {
			return ""
		}
	default:
		return ""
	}
	if v := value(n, "value"); v != "" {
		return v
	}
	return value(n, "placeholder")
}

func has(n *html.Node, name string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Namespace == "" && a.Key == name })
}

func value(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}

// collapse turns each run of spacing into one space, keeping one at either end.
func collapse(s string) string {
	var (
		b       strings.Builder
		from    int
		spacing bool
	)
	// What stands between two runs is copied in one piece, and text with nothing to
	// change is not copied at all.
	for i, c := range s {
		if !unicode.IsSpace(c) {
			spacing = false
			continue
		}
		if !spacing && c == ' ' {
			// The first space of a run stays where it is.
			spacing = true
			continue
		}
		b.WriteString(s[from:i])
		if !spacing {
			b.WriteByte(' ')
			spacing = true
		}
		from = i + utf8.RuneLen(c)
	}
	if from == 0 {
		return s
	}
	b.WriteString(s[from:])
	return b.String()
}

// asciiLower lowers ASCII only, as HTML compares names.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
