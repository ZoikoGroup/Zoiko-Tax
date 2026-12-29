// Package watch is the watch over the official pages behind the tax rules: what
// is watched, how fresh each source is, when it is next due, and the alerts a
// check raises.
//
// A person looks at a source and records what they found, or the cell reads its
// page itself; nothing here makes a request or runs on a timer. A check changes
// no rule, rate or tax result. The most it does is raise an alert for a person to
// close.
package watch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Priority is how closely a source is watched.
type Priority string

// The priorities.
const (
	P0 Priority = "P0"
	P1 Priority = "P1"
	P2 Priority = "P2"
)

// Priorities is every priority, most urgent first.
var Priorities = []Priority{P0, P1, P2}

// longest is the longest each priority may go between checks: daily, weekly,
// monthly.
var longest = map[Priority]time.Duration{P0: 24 * time.Hour, P1: 7 * 24 * time.Hour, P2: 31 * 24 * time.Hour}

// Format is what a source is. A check of a source that turns out to be another
// kind of file fails.
type Format string

// The formats.
const (
	HTML Format = "HTML"
	PDF  Format = "PDF"
)

// Limit is how long a source may go without a good check.
type Limit struct {
	// Every is when the next check is due.
	Every time.Duration
	// Grace is how long after that the source is DEGRADED before it is STALE.
	Grace time.Duration
}

// Source is one page, or one PDF, that is watched.
type Source struct {
	ID           string
	Title        string
	Authority    string
	Citation     string
	Jurisdiction string
	URL          string
	Format       Format
	// MustContain is text the page shows. A page without it is not this page.
	MustContain string
	// Rules are the content components that rest on the page.
	Rules    []string
	Priority Priority
	// Owner is who sees that it is checked.
	Owner string
}

// List is the watch list of one content pack.
type List struct {
	Pack string
	// Approved is false while the limits and priorities are placeholders.
	Approved bool
	Note     string
	Limits   map[Priority]Limit
	Sources  []Source
}

// Source returns a source by id.
func (l List) Source(id string) (Source, bool) {
	i := slices.IndexFunc(l.Sources, func(s Source) bool { return s.ID == id })
	if i < 0 {
		return Source{}, false
	}
	return l.Sources[i], true
}

var (
	idShape           = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	jurisdictionShape = regexp.MustCompile(`^[A-Z]{2}(-[A-Z0-9]{1,3})?$`)
)

type listFile struct {
	SchemaVersion int    `json:"schemaVersion"`
	Pack          string `json:"pack"`
	Approved      *bool  `json:"approved"`
	Note          string `json:"note"`
	Limits        map[Priority]struct {
		EveryDays int `json:"everyDays"`
		GraceDays int `json:"graceDays"`
	} `json:"limits"`
	Sources []struct {
		ID           string   `json:"id"`
		Title        string   `json:"title"`
		Authority    string   `json:"authority"`
		Citation     string   `json:"citation"`
		Jurisdiction string   `json:"jurisdiction"`
		URL          string   `json:"url"`
		Format       Format   `json:"format"`
		MustContain  string   `json:"mustContain"`
		Rules        []string `json:"rules"`
		Priority     Priority `json:"priority"`
		Owner        string   `json:"owner"`
	} `json:"sources"`
}

// ParseList reads content/watch/<pack>.json. It refuses a list it cannot fully
// understand: a source dropped quietly is a source nobody watches.
func ParseList(raw []byte) (List, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f listFile
	if err := dec.Decode(&f); err != nil {
		return List{}, fmt.Errorf("watch list: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return List{}, errors.New("watch list: there is more after the list")
	}
	if f.SchemaVersion != 1 {
		return List{}, fmt.Errorf("watch list: schemaVersion %d is not 1", f.SchemaVersion)
	}
	if !idShape.MatchString(f.Pack) {
		return List{}, fmt.Errorf("watch list: pack %q is not a pack id", f.Pack)
	}
	if f.Approved == nil {
		return List{}, errors.New("watch list: approved must say true or false")
	}
	if !*f.Approved && strings.TrimSpace(f.Note) == "" {
		return List{}, errors.New("watch list: a list that is not approved says so in its note")
	}
	out := List{Pack: f.Pack, Approved: *f.Approved, Note: strings.TrimSpace(f.Note), Limits: map[Priority]Limit{}}
	const day = 24 * time.Hour
	for _, p := range Priorities {
		l, ok := f.Limits[p]
		if !ok || l.EveryDays < 1 || l.GraceDays < 0 || l.GraceDays > 366 {
			return List{}, fmt.Errorf("watch list: %s needs a limit of at least one day", p)
		}
		if l.EveryDays > int(longest[p]/day) {
			return List{}, fmt.Errorf("watch list: %s is checked at least every %d day(s)", p, longest[p]/day)
		}
		out.Limits[p] = Limit{Every: time.Duration(l.EveryDays) * day, Grace: time.Duration(l.GraceDays) * day}
	}
	if len(f.Limits) != len(Priorities) {
		return List{}, errors.New("watch list: limits names a priority that does not exist")
	}
	if len(f.Sources) == 0 {
		return List{}, errors.New("watch list: it names no source")
	}
	for i, s := range f.Sources {
		src := Source{ID: s.ID, Title: strings.TrimSpace(s.Title), Authority: strings.TrimSpace(s.Authority),
			Citation: strings.TrimSpace(s.Citation), Jurisdiction: s.Jurisdiction, URL: s.URL, Format: s.Format,
			MustContain: strings.TrimSpace(s.MustContain), Rules: s.Rules, Priority: s.Priority, Owner: strings.TrimSpace(s.Owner)}
		if err := src.validate(); err != nil {
			return List{}, fmt.Errorf("watch list: source %d (%q): %w", i+1, s.ID, err)
		}
		if _, twice := out.Source(src.ID); twice {
			return List{}, fmt.Errorf("watch list: source %q is listed twice", s.ID)
		}
		out.Sources = append(out.Sources, src)
	}
	return out, nil
}

func (s Source) validate() error {
	if !idShape.MatchString(s.ID) || len(s.ID) > maxID {
		return errors.New("id is lower-case words joined by hyphens")
	}
	if !jurisdictionShape.MatchString(s.Jurisdiction) {
		return errors.New("jurisdiction is a country, or a country and one subdivision")
	}
	if !strings.HasPrefix(s.URL, "https://") || len(s.URL) > maxURL {
		return errors.New("url is an https:// address")
	}
	if s.Format != HTML && s.Format != PDF {
		return fmt.Errorf("format %q is not HTML or PDF", s.Format)
	}
	if u, err := url.Parse(s.URL); err != nil || strings.HasSuffix(strings.ToLower(u.Path), ".pdf") && s.Format != PDF {
		return errors.New("url is not a valid address, or is a PDF that format does not say is one")
	}
	if !slices.Contains(Priorities, s.Priority) {
		return fmt.Errorf("priority %q is not one of P0, P1 or P2", s.Priority)
	}
	for name, v := range map[string]string{"title": s.Title, "authority": s.Authority, "citation": s.Citation,
		"mustContain": s.MustContain, "owner": s.Owner} {
		if v == "" || len(v) > maxText {
			return fmt.Errorf("%s is 1 to %d characters", name, maxText)
		}
	}
	if len(s.Rules) == 0 || slices.Contains(s.Rules, "") {
		return errors.New("rules names the rules that rest on it")
	}
	return nil
}

// The bounds migration 000045 holds the same values to.
const (
	maxID   = 100
	maxText = 200
	maxURL  = 2048
)
