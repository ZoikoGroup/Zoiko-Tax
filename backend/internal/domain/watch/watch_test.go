package watch_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/goldentest"
	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

const contentDir = "../../../../content/"

func listBytes(t *testing.T) []byte {
	t.Helper()
	return goldentest.ReadFile(t, contentDir+"watch/global-telecom.json")
}

func noteOf(t *testing.T, raw string) string {
	t.Helper()
	var f struct {
		Note string `json:"note"`
	}
	if err := json.Unmarshal([]byte(raw), &f); err != nil || f.Note == "" {
		t.Fatal("the list has no note")
	}
	return f.Note
}

func list(t *testing.T) watch.List {
	t.Helper()
	l, err := watch.ParseList(listBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestThePlaceholderListSaysItIsNotApproved(t *testing.T) {
	l := list(t)
	if l.Approved || !strings.Contains(l.Note, "NOT APPROVED BY THE TAX LEAD") {
		t.Fatalf("approved = %v, note = %q", l.Approved, l.Note)
	}
	if l.Pack != "global-telecom" || len(l.Sources) < 3 {
		t.Fatalf("pack %q with %d sources", l.Pack, len(l.Sources))
	}
	const day = 24 * time.Hour
	for p, want := range map[watch.Priority]watch.Limit{watch.P0: {Every: day, Grace: day},
		watch.P1: {Every: 7 * day, Grace: 7 * day}, watch.P2: {Every: 31 * day, Grace: 31 * day}} {
		if l.Limits[p] != want {
			t.Errorf("%s = %v, want %v", p, l.Limits[p], want)
		}
	}
}

// Every rule a source names is in the pack and cites that page, so the list
// cannot drift from the content it watches for.
func TestEverySourceIsCitedByTheRulesItNames(t *testing.T) {
	raw := goldentest.ReadFile(t, contentDir+"packs/global-telecom/taxation.json")
	type cited struct {
		ID       string `json:"id"`
		Citation string `json:"citation"`
	}
	var pack struct {
		Regimes    []cited `json:"regimes"`
		Components []struct {
			ID       string `json:"id"`
			Versions []struct {
				Citation string `json:"citation"`
			} `json:"versions"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &pack); err != nil {
		t.Fatal(err)
	}
	cites := map[string]string{}
	for _, r := range pack.Regimes {
		cites[r.ID] = r.Citation + "\n"
	}
	for _, c := range pack.Components {
		for _, v := range c.Versions {
			cites[c.ID] += v.Citation + "\n"
		}
	}
	links := map[string][]string{}
	for r, text := range cites {
		for _, word := range strings.Fields(text) {
			if !strings.HasPrefix(word, "http") {
				continue
			}
			link := strings.TrimRight(word, ".,;")
			if strings.Count(link, ")") > strings.Count(link, "(") {
				link = strings.TrimSuffix(link, ")")
			}
			if !slices.Contains(links[link], r) {
				links[link] = append(links[link], r)
			}
		}
	}
	// Where an address the rules cite could not be read, another official one is
	// watched for it.
	stands := map[string][]string{}
	sources := list(t).Sources
	for _, row := range table(t, "replaced", "source", "cited", "watched", "reason") {
		i := slices.IndexFunc(sources, func(s watch.Source) bool { return s.ID == row[0] })
		if i < 0 || sources[i].URL != row[2] || row[1] == row[2] || links[row[1]] == nil || row[3] == "" {
			t.Errorf("replaced, but not cited, not watched or with no reason: %v", row)
		}
		stands[row[2]] = append(stands[row[2]], row[1])
	}
	covered, titles := map[string]string{}, map[string]string{}
	for i, s := range sources {
		pages := stands[s.URL]
		if links[s.URL] != nil {
			pages = append(pages, s.URL)
		}
		var rules []string
		for _, page := range pages {
			if other := covered[page]; other != "" {
				t.Errorf("%s and %s are both watched for %s", other, s.ID, page)
			}
			covered[page] = s.ID
			for _, r := range links[page] {
				if !slices.Contains(rules, r) {
					rules = append(rules, r)
				}
			}
		}
		if got, want := slices.Sorted(slices.Values(s.Rules)), slices.Sorted(slices.Values(rules)); len(got) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s names the rules %v, and %v cite its page", s.ID, got, want)
		}
		if other := titles[s.Title]; other != "" {
			t.Errorf("%s and %s have the same title", other, s.ID)
		}
		titles[s.Title] = s.ID
		if i < 3 {
			continue // written by hand before the others
		}
		// The words of the citation are the rules' own, and the site is the link's.
		u, err := url.Parse(s.URL)
		if err != nil || s.Authority != u.Host {
			t.Errorf("%s: the authority %q is not the site of the link", s.ID, s.Authority)
		}
		if !slices.ContainsFunc(s.Rules, func(r string) bool { return strings.Contains(cites[r], s.Citation) }) {
			t.Errorf("%s: no rule says %q", s.ID, s.Citation)
		}
		// The expected text is a number that the rules cite and that is in the link, or
		// words long enough not to be on any page of the site.
		number := strings.Contains(s.Citation, s.MustContain) && digits(s.MustContain) != "" &&
			strings.Contains(digits(s.URL), digits(s.MustContain))
		if !strings.Contains(s.Title, ": ") || len(s.MustContain) < 4 || !number && len(s.MustContain) < 6 {
			t.Errorf("%s: %q, expecting %q", s.ID, s.Title, s.MustContain)
		}
		if s.Owner != "NOT ASSIGNED" || s.Priority != watch.P1 {
			t.Errorf("%s: owner %q, priority %s", s.ID, s.Owner, s.Priority)
		}
	}

	// Every other link is on the list of those left out, with the reason.
	for _, row := range table(t, "left-out", "url", "rules", "reason") {
		if covered[row[0]] != "" || links[row[0]] == nil || row[2] == "" {
			t.Errorf("left out, and watched, not cited or with no reason: %v", row)
		}
		covered[row[0]] = "left out"
	}
	for link := range links {
		if covered[link] == "" {
			t.Errorf("%s is cited, and neither watched nor listed as left out", link)
		}
	}
}

// What the system cannot read is on a list for a person, under the address that
// is watched, with the reason.
func TestTheManualCheckListIsOfWatchedSources(t *testing.T) {
	sources, seen := list(t).Sources, map[string]bool{}
	for _, row := range table(t, "manual", "source", "address", "reason") {
		if !slices.ContainsFunc(sources, func(s watch.Source) bool { return s.ID == row[0] && s.URL == row[1] }) || seen[row[0]] || row[2] == "" {
			t.Errorf("not watched at this address, listed twice or with no reason: %v", row)
		}
		seen[row[0]] = true
	}
	if len(seen) == 0 {
		t.Error("the list is empty")
	}
}

// table reads one of the tables that go with the watch list, without its header.
func table(t *testing.T, name string, header ...string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(goldentest.ReadFile(t, contentDir+"watch/global-telecom."+name+".csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], header) {
		t.Fatalf("the %s table does not start with %v", name, header)
	}
	return rows[1:]
}

// digits are the digits of a text but for the zeros, which links add and drop:
// 42-5064 is /42/05064.htm.
func digits(s string) string {
	return strings.Map(func(c rune) rune {
		if c < '1' || c > '9' {
			return -1
		}
		return c
	}, s)
}

func TestAListThatIsNotUnderstoodIsRefused(t *testing.T) {
	good := string(listBytes(t))
	for name, edit := range map[string][2]string{
		"unknown field":        {`"schemaVersion": 1,`, `"schemaVersion": 1, "surprise": 1,`},
		"other version":        {`"schemaVersion": 1`, `"schemaVersion": 2`},
		"no approval stated":   {`"approved": false,`, ``},
		"unapproved, unsaid":   {noteOf(t, good), " "},
		"weekly source slower": {`"P1": { "everyDays": 7`, `"P1": { "everyDays": 8`},
		"no limit":             {`"P0": { "everyDays": 1, "graceDays": 1 },`, ``},
		"zero days":            {`"P0": { "everyDays": 1`, `"P0": { "everyDays": 0`},
		"twice":                {`"id": "us-fl-stat-203-01"`, `"id": "us-ny-tax-186-e"`},
		"plain http":           {`"url": "https://www.fl`, `"url": "http://www.fl`},
		"no expected text":     {`"mustContain": "203.01"`, `"mustContain": " "`},
		"no format":            {"203.01\",\n      \"format\": \"HTML\",", "203.01\","},
		"a PDF called a page":  {"tf2025-37-1.pdf\",\n      \"format\": \"PDF\"", "tf2025-37-1.pdf\",\n      \"format\": \"HTML\""},
		"unknown format":       {"1585.html\",\n      \"format\": \"HTML\"", "1585.html\",\n      \"format\": \"DOC\""},
		"no rules":             {`["us-fl.grt", "us-fl.grt-additional"]`, `[]`},
		"unknown priority":     {"\"rules\": [\"us-fl.grt\", \"us-fl.grt-additional\"],\n      \"priority\": \"P1\"", "\"rules\": [\"us-fl.grt\", \"us-fl.grt-additional\"],\n      \"priority\": \"P9\""},
		"more after it":        {"  ]\n}\n", "  ]\n}\n{}"},
	} {
		t.Run(name, func(t *testing.T) {
			if n := strings.Count(good, edit[0]); n != 1 {
				t.Fatalf("%q is in the list %d times, not once", edit[0], n)
			}
			if _, err := watch.ParseList([]byte(strings.Replace(good, edit[0], edit[1], 1))); err == nil {
				t.Fatal("the list was accepted")
			}
		})
	}
}

func TestStateOfASource(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	weekly := watch.Limit{Every: 7 * day, Grace: 7 * day}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	good := func(d time.Duration) watch.History {
		return watch.History{LastCheckAt: ago(d), LastOutcome: watch.Unchanged, LastGoodAt: ago(d)}
	}
	failedAfter := func(outcome watch.Outcome, d time.Duration) watch.History {
		return watch.History{LastCheckAt: now, LastOutcome: outcome, LastGoodAt: ago(d)}
	}
	for _, c := range []struct {
		name  string
		h     watch.History
		limit watch.Limit
		want  watch.State
	}{
		{"never checked", watch.History{}, weekly, watch.Unknown},
		{"only ever failed", watch.History{LastCheckAt: now, LastOutcome: watch.CheckFailed}, weekly, watch.Unknown},
		{"checked today", good(0), weekly, watch.Healthy},
		{"due now", good(7 * day), weekly, watch.Healthy},
		{"just overdue", good(7*day + time.Second), weekly, watch.Degraded},
		{"end of grace", good(14 * day), weekly, watch.Degraded},
		{"past grace", good(14*day + time.Second), weekly, watch.Stale},
		{"last check failed", failedAfter(watch.CheckFailed, day), weekly, watch.Degraded},
		{"page removed", failedAfter(watch.Removed, day), weekly, watch.Degraded},
		{"failing for weeks", failedAfter(watch.CheckFailed, 15*day), weekly, watch.Stale},
		{"unknown outcome", failedAfter("SOMETHING", day), weekly, watch.Degraded},
		{"may have changed", failedAfter(watch.PossibleChange, 0), weekly, watch.Healthy},
		{"good check from the future", watch.History{LastOutcome: watch.Unchanged, LastGoodAt: now.Add(time.Hour)}, weekly, watch.Unknown},
		{"no limit", good(0), watch.Limit{}, watch.Unknown},
		{"suspended while fresh", watch.History{Suspension: watch.Suspension{Suspended: true}, LastOutcome: watch.Unchanged, LastGoodAt: now}, weekly, watch.Suspended},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.h.StateAt(c.limit, now); got != c.want {
				t.Fatalf("state = %s, want %s", got, c.want)
			}
		})
	}
}

func TestAFailedCheckIsNeverNoChange(t *testing.T) {
	for _, o := range []watch.Outcome{watch.CheckFailed, watch.Removed, "", "SOMETHING"} {
		if o.Good() || !o.RaisesAlert() || o.KeepsPage() {
			t.Errorf("%q: good %v, alert %v, keeps page %v", o, o.Good(), o.RaisesAlert(), o.KeepsPage())
		}
	}
	// The two packages name the outcomes they share alike, and agree on which
	// need a person.
	for _, c := range []sourcewatch.Outcome{sourcewatch.Unchanged, sourcewatch.LayoutOnly, sourcewatch.PossibleChange,
		sourcewatch.Removed, sourcewatch.CheckFailed} {
		o := watch.Outcome(c)
		known := false
		for _, k := range watch.Outcomes {
			known = known || k == o
		}
		if !known || o.RaisesAlert() != c.NeedsReview() {
			t.Errorf("%s: known %v, alert %v, review %v", c, known, o.RaisesAlert(), c.NeedsReview())
		}
	}
}

func TestAlertHistory(t *testing.T) {
	check, change := id.NewWatchCheckID(uuid.New()), id.NewRegulatoryChangeID(uuid.New())
	open := watch.AlertEvent{Seq: 1, Kind: watch.AlertOpened, Check: check}
	again := watch.AlertEvent{Seq: 2, Kind: watch.AlertChecked, Check: check}
	recorded := func(seq int) watch.AlertEvent {
		return watch.AlertEvent{Seq: seq, Kind: watch.AlertRecorded, Change: change}
	}
	dismissed := func(seq int) watch.AlertEvent {
		return watch.AlertEvent{Seq: seq, Kind: watch.AlertDismissal, Reason: "not a change of law"}
	}
	for name, c := range map[string]struct {
		events []watch.AlertEvent
		want   watch.AlertStatus // empty for refused
	}{
		"open":               {[]watch.AlertEvent{open}, watch.AlertOpen},
		"seen again":         {[]watch.AlertEvent{open, again}, watch.AlertOpen},
		"change recorded":    {[]watch.AlertEvent{open, again, recorded(3)}, watch.AlertChangeRecorded},
		"dismissed":          {[]watch.AlertEvent{open, dismissed(2)}, watch.AlertDismissed},
		"no history":         {nil, ""},
		"not opened first":   {[]watch.AlertEvent{again}, ""},
		"closed twice":       {[]watch.AlertEvent{open, dismissed(2), recorded(3)}, ""},
		"checked once shut":  {[]watch.AlertEvent{open, dismissed(2), {Seq: 3, Kind: watch.AlertChecked, Check: check}}, ""},
		"a gap":              {[]watch.AlertEvent{open, dismissed(3)}, ""},
		"dismissed unsaid":   {[]watch.AlertEvent{open, {Seq: 2, Kind: watch.AlertDismissal}}, ""},
		"recorded no change": {[]watch.AlertEvent{open, {Seq: 2, Kind: watch.AlertRecorded}}, ""},
		"unknown event":      {[]watch.AlertEvent{open, {Seq: 2, Kind: "SOMETHING"}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a, err := watch.FoldAlert(watch.Alert{}, c.events)
			if (err != nil) != (c.want == "") || a.Status != c.want {
				t.Fatalf("status = %q, err = %v, want %q", a.Status, err, c.want)
			}
			if err == nil && a.Version() != len(c.events) {
				t.Errorf("version = %d", a.Version())
			}
		})
	}
}

func TestWhenASourceIsOverdueAndNextRead(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	weekly := watch.Limit{Every: 7 * day, Grace: 7 * day}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	paused := watch.Suspension{Seq: 1, Suspended: true}
	for name, tc := range map[string]struct {
		h       watch.History
		l       watch.Limit
		overdue bool
		reads   bool
		next    time.Time
	}{
		"never read":             {watch.History{}, weekly, true, true, time.Time{}},
		"read in time":           {watch.History{LastCheckAt: ago(day), LastOutcome: watch.Unchanged, LastGoodAt: ago(day)}, weekly, false, true, now.Add(6*day - time.Hour)},
		"at its limit":           {watch.History{LastCheckAt: ago(7 * day), LastOutcome: watch.LayoutOnly, LastGoodAt: ago(7 * day)}, weekly, false, true, now.Add(-time.Hour)},
		"past its limit":         {watch.History{LastCheckAt: ago(8 * day), LastOutcome: watch.Unchanged, LastGoodAt: ago(8 * day)}, weekly, true, true, now.Add(-day - time.Hour)},
		"failed, read recently":  {watch.History{LastCheckAt: now, LastOutcome: watch.CheckFailed, LastGoodAt: ago(day)}, weekly, false, true, now.Add(day)},
		"failing for long":       {watch.History{LastCheckAt: now, LastOutcome: watch.CheckFailed, LastGoodAt: ago(8 * day)}, weekly, true, true, now.Add(day)},
		"gone, daily":            {watch.History{LastCheckAt: now, LastOutcome: watch.Removed}, watch.Limit{Every: day}, true, true, now.Add(12 * time.Hour)},
		"outcome not known":      {watch.History{LastCheckAt: now, LastOutcome: "NEW", LastGoodAt: now}, weekly, false, true, now.Add(day)},
		"read in the future":     {watch.History{LastCheckAt: now.Add(day), LastOutcome: watch.Unchanged, LastGoodAt: now.Add(day)}, weekly, true, true, now.Add(8*day - time.Hour)},
		"paused and long unread": {watch.History{Suspension: paused, LastCheckAt: ago(80 * day), LastOutcome: watch.Unchanged, LastGoodAt: ago(80 * day)}, weekly, false, false, time.Time{}},
		"with no limit":          {watch.History{LastCheckAt: now, LastOutcome: watch.Unchanged, LastGoodAt: now}, watch.Limit{}, true, false, time.Time{}},
	} {
		if got := tc.h.Overdue(tc.l, now); got != tc.overdue {
			t.Errorf("%s: overdue = %v", name, got)
		}
		if next, reads := tc.h.NextCheck(tc.l, time.Hour); reads != tc.reads || !next.Equal(tc.next) {
			t.Errorf("%s: next = %v, %v, want %v, %v", name, next, reads, tc.next, tc.reads)
		}
	}
	// However early it is told to be, a source is not read all the time.
	h := watch.History{LastCheckAt: now, LastOutcome: watch.Unchanged, LastGoodAt: now}
	if next, _ := h.NextCheck(watch.Limit{Every: 4 * time.Minute}, time.Hour); !next.Equal(now.Add(3 * time.Minute)) {
		t.Errorf("next = %v", next)
	}
}
