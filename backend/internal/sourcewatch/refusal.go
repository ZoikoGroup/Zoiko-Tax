package sourcewatch

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// A website that keeps a program out often says so with status 200, on a page that
// may well name the page that was asked for. Such a page is not the source.

// shortPage is how much text, in characters, a page that only refuses may show. On
// a longer page the words in refusals are part of what it says.
const shortPage = 1000

// publicPage is how much text a page with a password box shows when the box is only
// a way in for those who have an account, as in the head of many a public site.
const publicPage = 2000

var (
	// challenges are said by no page but one that asks for proof of a person.
	challenges = []string{
		"verify you are human", "verify you are a human", "verify that you are human", "verify that you are a human", "verifying you are human",
		"confirm you are human", "confirm that you are human", "prove you are human", "prove that you are human",
		"you are not a robot", "you're not a robot", "i'm not a robot", "i am not a robot", "are you a robot", "checking your browser",
		"enable javascript and cookies to continue", "unusual traffic from your", "incapsula incident id", "pardon our interruption",
		"complete the captcha", "solve the captcha", "enter the captcha",
	}
	// refusals mean that the page is one when it is short, or headed by them.
	refusals = []string{
		"access denied", "access to this page has been denied", "you don't have permission to access", "you do not have permission to access",
		"request blocked", "request rejected", "you have been blocked", "you are blocked", "requested url was rejected",
		"captcha", "just a moment", "attention required", "security checkpoint", "security verification", "human verification",
		"robot check", "unusual traffic", "403 forbidden", "session has expired", "session expired",
	}
	// orders mean the same as refusals, and on a page with a password box they do
	// however long it is.
	orders = []string{
		"sign in to continue", "log in to continue", "please sign in", "please log in", "you must sign in", "you must log in",
		"you must be signed in", "you must be logged in",
	}
	signIn = regexp.MustCompile(`^(please )?(sign[ -]?in|log[ -]?in)\b`)
	// sendsOn finds a page that is only a step to another: it moves on by itself,
	// at once or after a few seconds.
	sendsOn = regexp.MustCompile(`(?i)^\s*0*([0-9]?)(\.[0-9]*)?\s*[;,\s]\s*(url\s*=)?\s*['"]?\s*[^\s'"]`)
)

// survey is what the page as a whole says about itself, shown or not.
type survey struct {
	// opened is the parts that a button or link of the page leads to, by id.
	opened map[string]bool
	titles []string
	// heads is the titles and main headings, in lower case.
	heads []string
	rules []token
	// asksForPassword, movesOn, blocked and puzzle are signs of a page that is not
	// the source. A puzzle is also found on forms, so it counts on a short page. A
	// password box is also found on public pages: see refusal.
	asksForPassword, movesOn, blocked, puzzle bool
}

func (s *survey) look(n *html.Node) {
	if n.Type == html.ElementNode {
		s.element(n)
		if n.Data == "template" {
			return
		}
	}
	for c := range n.ChildNodes() {
		s.look(c)
	}
}

func (s *survey) element(n *html.Node) {
	if len(n.Attr) == 0 && n.Data != "title" && n.Data != "h1" && n.Data != "style" {
		return // the other signs are all in attributes
	}
	for _, name := range []string{"aria-controls", "commandfor", "data-bs-target", "data-target", "popovertarget"} {
		for _, id := range strings.Fields(value(n, name)) {
			s.opened[strings.TrimPrefix(id, "#")] = true
		}
	}
	id, classes := value(n, "id"), " "+asciiLower(value(n, "class"))+" "
	if strings.HasPrefix(id, "challenge-form") || strings.HasPrefix(id, "challenge-running") || strings.HasPrefix(id, "challenge-stage") {
		s.blocked = true
	}
	for _, widget := range []string{" g-recaptcha ", " h-captcha ", " cf-turnstile "} {
		if strings.Contains(classes, widget) && value(n, "data-size") != "invisible" {
			s.puzzle = true
		}
	}
	switch n.Data {
	case "a":
		if id, ok := strings.CutPrefix(value(n, "href"), "#"); ok && id != "" {
			s.opened[id] = true
		}
	case "title", "h1":
		if n.Namespace != "" {
			return
		}
		text := strings.Join(strings.Fields(textOf(n)), " ")
		s.heads = append(s.heads, plainLower(text))
		if n.Data == "title" && text != "" {
			s.titles = append(s.titles, text)
		}
	case "style":
		for _, rule := range styleRules(textOf(n)) {
			if media := value(n, "media"); media != "" {
				rule.text = "@media " + media + " { " + rule.text + " }"
			}
			s.rules = append(s.rules, rule)
		}
	case "meta":
		if strings.EqualFold(value(n, "http-equiv"), "refresh") && sendsOn.MatchString(value(n, "content")) {
			s.movesOn = true
		}
	case "input":
		if strings.EqualFold(strings.TrimSpace(value(n, "type")), "password") {
			s.asksForPassword = true
		}
	case "iframe":
		src := asciiLower(value(n, "src"))
		s.blocked = s.blocked || strings.Contains(src, "_incapsula_resource")
		s.puzzle = s.puzzle || strings.Contains(src, "captcha")
	}
}

// refusal says why a page that shows this text is not the source, or nothing.
func (s *survey) refusal(visible string) string {
	const (
		asksWho = "asks for a sign-in"
		asksHow = "asks for proof that a person is reading, or refuses the system"
	)
	switch {
	case s.movesOn:
		return "sends the reader on to another page"
	case s.blocked:
		return asksHow
	}
	text := plainLower(visible)
	length := utf8.RuneCountInString(text)
	if s.asksForPassword && (length < publicPage || containsAny(text, orders)) {
		return "asks for a password"
	}
	if containsAny(text, challenges) {
		return asksHow
	}
	for _, head := range s.heads {
		if signIn.MatchString(head) {
			return asksWho
		}
		if containsAny(head, challenges) || containsAny(head, refusals) || containsAny(head, orders) {
			return asksHow
		}
	}
	if length < shortPage && (s.puzzle || containsAny(text, refusals) || containsAny(text, orders)) {
		return asksHow
	}
	return ""
}

// plainLower is text as the lists above write it. Many ordinary pages carry a line
// that says a form of theirs is protected.
func plainLower(text string) string {
	text = strings.ReplaceAll(strings.ToLower(text), "’", "'")
	return strings.ReplaceAll(strings.ReplaceAll(text, "protected by recaptcha", ""), "protected by hcaptcha", "")
}

func containsAny(text string, phrases []string) bool {
	for _, p := range phrases {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	for c := range n.Descendants() {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}
