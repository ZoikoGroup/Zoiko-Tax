package officialsite

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// robots is what one host's robots.txt asks of this reader (RFC 9309).
type robots struct {
	rules []robotsRule
	// delay is the pause it asks for between requests, zero for none.
	delay time.Duration
}

type robotsRule struct {
	allow   bool
	pattern string
}

// parseRobots reads the groups that name this reader or, when none does, the
// groups for everyone. A line it does not know is passed over, as the standard
// says.
func parseRobots(text, product string) robots {
	var (
		mine, everyone robots
		named          bool
		// forMe and forAll say whom the group being read is for. agents is true
		// while its user-agent lines are being read.
		forMe, forAll, agents bool
	)
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	for line := range strings.SplitSeq(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if key == "user-agent" {
			if !agents {
				forMe, forAll, agents = false, false, true
			}
			// A version after the name is not part of it.
			name, _, _ := strings.Cut(value, "/")
			switch name = strings.TrimSpace(name); {
			case name == "*":
				forAll = true
			case strings.EqualFold(name, product):
				forMe, named = true, true
			}
			continue
		}
		var add func(*robots)
		switch key {
		case "allow", "disallow":
			add = func(r *robots) {
				// An empty rule matches nothing.
				if value != "" {
					r.rules = append(r.rules, robotsRule{allow: key == "allow", pattern: normal(value)})
				}
			}
		case "crawl-delay":
			seconds, err := strconv.ParseFloat(value, 64)
			if err != nil || !(seconds > 0) {
				agents = false
				continue
			}
			// Longer than a day is as good as never, and does not overflow.
			delay := time.Duration(min(seconds, 24*60*60) * float64(time.Second))
			add = func(r *robots) { r.delay = max(r.delay, delay) }
		default:
			continue
		}
		agents = false
		if forMe {
			add(&mine)
		}
		if forAll {
			add(&everyone)
		}
	}
	if named {
		return mine
	}
	return everyone
}

// allows reports whether an address may be asked for. The longest rule that
// matches counts, and of two as long the one that allows.
func (r robots) allows(u *url.URL) bool {
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	path = normal(path)
	longest, allowed := -1, true
	for _, rule := range r.rules {
		if n := len(rule.pattern); (n > longest || n == longest && rule.allow) && matches(rule.pattern, path) {
			longest, allowed = n, rule.allow
		}
	}
	return allowed
}

// matches reports whether a pattern matches the start of a path. A * stands for
// anything, and a $ at the end for the end of the path.
func matches(pattern, path string) bool {
	pattern, whole := strings.CutSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")
	rest, ok := strings.CutPrefix(path, parts[0])
	if !ok {
		return false
	}
	if len(parts) == 1 {
		return !whole || rest == ""
	}
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	if whole {
		return strings.HasSuffix(rest, last)
	}
	return strings.Contains(rest, last)
}

// normal writes a path one way, so that two spellings of it are compared as one:
// a character that needs no escape has none, and one that is not ASCII has one.
func normal(path string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	escape := func(c byte) {
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c == '%' && i+2 < len(path) {
			if n, err := strconv.ParseUint(path[i+1:i+3], 16, 8); err == nil {
				if d := byte(n); unreserved(d) {
					b.WriteByte(d)
				} else {
					escape(d)
				}
				i += 2
				continue
			}
		}
		if c >= 0x80 {
			escape(c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0
}
