package watch_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/sourcewatch"
)

const contentDir = "../../../../content/"

func listBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(contentDir + "watch/global-telecom.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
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
	if l.Pack != "global-telecom" || len(l.Sources) != 3 {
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
	raw, err := os.ReadFile(contentDir + "packs/global-telecom/taxation.json")
	if err != nil {
		t.Fatal(err)
	}
	var pack struct {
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
	for _, c := range pack.Components {
		for _, v := range c.Versions {
			cites[c.ID] += v.Citation + "\n"
		}
	}
	for _, s := range list(t).Sources {
		for _, r := range s.Rules {
			if !strings.Contains(cites[r], s.URL) {
				t.Errorf("%s: rule %s does not cite %s", s.ID, r, s.URL)
			}
		}
	}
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
		"no rules":             {`["us-ca.telecom-untaxed"]`, `[]`},
		"unknown priority":     {"\"rules\": [\"us-ca.telecom-untaxed\"],\n      \"priority\": \"P1\"", "\"rules\": [\"us-ca.telecom-untaxed\"],\n      \"priority\": \"P9\""},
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
		{"suspended while fresh", watch.History{Suspended: true, LastOutcome: watch.Unchanged, LastGoodAt: now}, weekly, watch.Suspended},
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
