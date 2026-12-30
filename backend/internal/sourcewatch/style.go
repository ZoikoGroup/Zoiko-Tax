package sourcewatch

import (
	"regexp"
	"strings"
)

// Styles are not compared: colours, fonts and places say nothing. A style can also
// hide words, strike them out or write some of its own, and then a page says
// something else with the same text. Only those are looked for, in the styles that
// stand in the page itself. A style sheet in another file is not read.

type declaration struct{ name, value string }

var (
	styleComment = regexp.MustCompile(`(?s)/\*.*?\*/|<!--|-->`)
	styleEscape  = regexp.MustCompile(`\\[0-9a-fA-F]{1,6}`)
	hasLetter    = regexp.MustCompile(`[\pL\pN]`)
)

func withoutComments(css string) string {
	if !strings.Contains(css, "/*") && !strings.Contains(css, "--") {
		return css
	}
	return styleComment.ReplaceAllString(css, " ")
}

// declarations reads "name: value; name: value".
func declarations(css string) []declaration {
	if css == "" {
		return nil
	}
	var out []declaration
	for part := range strings.SplitSeq(withoutComments(css), ";") {
		name, value, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if at := strings.LastIndexByte(value, '!'); at >= 0 && asciiLower(strings.TrimSpace(value[at+1:])) == "important" {
			value = strings.TrimSpace(value[:at])
		}
		out = append(out, declaration{asciiLower(strings.TrimSpace(name)), collapse(value)})
	}
	return out
}

// lastOf is the value a list of declarations ends up giving a name.
func lastOf(list []declaration, name string) string {
	v := ""
	for _, d := range list {
		if d.name == name {
			v = asciiLower(d.value)
		}
	}
	return v
}

// telling is the declarations of a list that hide words, strike them out or write
// some, or nothing.
func telling(list []declaration) string {
	var out []string
	for _, d := range list {
		v := asciiLower(d.value)
		tells := false
		switch d.name {
		case "display":
			tells = v == "none"
		case "visibility":
			tells = v == "hidden" || v == "collapse"
		case "opacity", "font-size":
			// Nothing but noughts and a unit.
			tells = (strings.HasPrefix(v, "0") || strings.HasPrefix(v, ".0")) && strings.Trim(v, "0.pxemrt%") == ""
		case "text-decoration", "text-decoration-line":
			tells = strings.Contains(v, "line-through")
		case "content":
			// An icon font writes one character by its number.
			tells = v != "none" && v != "normal" && hasLetter.MatchString(styleEscape.ReplaceAllString(v, ""))
		}
		if tells {
			out = append(out, d.name+":"+d.value)
		}
	}
	return strings.Join(out, "; ")
}

// styleRules is the rules of a style sheet that tell, each with what it is for.
func styleRules(css string) []token {
	var (
		out  []token
		open []string
		from int
	)
	css = withoutComments(css)
	add := func(list string) {
		if t := telling(declarations(list)); t != "" && len(open) > 0 {
			// Rules stand in one another two or three deep.
			out = append(out, token{markup: true, text: strings.Join(open[max(len(open)-3, 0):], " { ") + " { " + t + " }"})
		}
	}
	for i := range len(css) {
		switch css[i] {
		case '{':
			head := css[from:i]
			at := strings.LastIndexByte(head, ';') + 1
			add(head[:at])
			open = append(open, strings.TrimSpace(collapse(head[at:])))
			from = i + 1
		case '}':
			add(css[from:i])
			open = open[:max(len(open)-1, 0)]
			from = i + 1
		}
	}
	add(css[from:])
	return out
}
