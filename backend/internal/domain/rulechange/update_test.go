package rulechange_test

import (
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/content"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rulechange"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
)

const (
	nyMobile    = "us-ny.excise-186e-mobile"
	telecomPack = "ZTAX-CP-GLOBAL-TELECOM"
)

// asked is an update of components for a reported change of the proposals' day.
func asked(components ...string) rulechange.Asked {
	return rulechange.Asked{EffectiveFrom: civil("2027-04-01"), Components: components}
}

func civil(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func rateProposal(s rulechange.Status, component, rate string) rulechange.Proposal {
	p := rulechange.Proposal{Pack: telecomPack, Status: s, ChangeType: rulechange.ChangeRate, EffectiveFrom: civil("2027-04-01")}
	if component != "" {
		p.NewRate = &rulechange.NewRate{Component: component, Rate: rate}
	}
	return p
}

func running(r rulechange.RunningRate) rulechange.RunningRules {
	return rulechange.RunningRules{Pack: telecomPack, RateOn: func(component string, on time.Time) (rulechange.RunningRate, bool) {
		return r, component == nyMobile && on.Equal(civil("2027-04-01"))
	}}
}

// Only the exact rate from the exact day is a match.
func TestCheckRunning(t *testing.T) {
	good := rulechange.RunningRate{Kind: rulechange.RateAdValorem, Rate: "0.031", From: "2027-04-01"}
	p := rateProposal(rulechange.StatusApprovedForRelease, nyMobile, "0.031")
	until := p
	until.EffectiveTo = civil("2028-04-01")
	with := func(change func(*rulechange.RunningRate)) rulechange.RunningRules {
		r := good
		change(&r)
		return running(r)
	}
	for name, tc := range map[string]struct {
		p     rulechange.Proposal
		rules rulechange.RunningRules
		want  rulechange.RunningCheck
	}{
		"the same":              {p, running(good), rulechange.RunningMatches},
		"another spelling":      {p, with(func(r *rulechange.RunningRate) { r.Rate = "0.0310" }), rulechange.RunningMatches},
		"followed by a version": {p, with(func(r *rulechange.RunningRate) { r.To = "2029-01-01" }), rulechange.RunningMatches},
		"the old rate":          {p, with(func(r *rulechange.RunningRate) { r.Rate, r.From = "0.029", "2022-01-01" }), rulechange.RunningDiffers},
		"a wrong rate":          {p, with(func(r *rulechange.RunningRate) { r.Rate = "0.03" }), rulechange.RunningDiffers},
		"a day early":           {p, with(func(r *rulechange.RunningRate) { r.From = "2027-03-31" }), rulechange.RunningDiffers},
		"an amount per unit":    {p, with(func(r *rulechange.RunningRate) { r.Kind = "SPECIFIC" }), rulechange.RunningDiffers},
		"no end where one is":   {until, running(good), rulechange.RunningDiffers},
		"the same end":          {until, with(func(r *rulechange.RunningRate) { r.To = "2028-04-01" }), rulechange.RunningMatches},
		"another rule":          {rateProposal(rulechange.StatusApprovedForRelease, "us-ny.excise-186e", "0.031"), running(good), rulechange.RunningAbsent},
		"no rate stated":        {rateProposal(rulechange.StatusApprovedForRelease, "", ""), running(good), rulechange.RunningNotComparable},
		"no rules":              {p, rulechange.RunningRules{}, rulechange.RunningUnavailable},
		"another pack":          {p, rulechange.RunningRules{Pack: "ZTAX-CP-OTHER", RateOn: running(good).RateOn}, rulechange.RunningOtherPack},
		"a pack not known":      {p, rulechange.RunningRules{RateOn: running(good).RateOn}, rulechange.RunningPackUnknown},
	} {
		if got, _ := tc.p.CheckRunning(asked(nyMobile), tc.rules); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
	if got, _ := p.CheckRunning(rulechange.Asked{EffectiveFrom: civil("2027-05-01")}, running(good)); got != rulechange.RunningOtherDate {
		t.Errorf("another day than the reported change: %s", got)
	}
	if got, _ := p.CheckRunning(rulechange.Asked{EffectiveFrom: civil("2027-04-01"), ByHand: true}, running(good)); got != rulechange.RunningByHand {
		t.Errorf("a rule to add or retire: %s", got)
	}
}

func TestTrack(t *testing.T) {
	live := running(rulechange.RunningRate{Kind: rulechange.RateAdValorem, Rate: "0.031", From: "2027-04-01"})
	at := func(s rulechange.Status) rulechange.Proposal { return rateProposal(s, nyMobile, "0.031") }
	about := []string{nyMobile}
	for name, tc := range map[string]struct {
		proposals []rulechange.Proposal
		about     []string
		want      rulechange.UpdateState
		items     int
		missing   int
	}{
		"nothing yet":  {nil, about, rulechange.UpdateWaiting, 0, 0},
		"all rejected": {[]rulechange.Proposal{at(rulechange.StatusRejected), at(rulechange.StatusWithdrawn), at(rulechange.StatusSuperseded)}, about, rulechange.UpdateWaiting, 0, 0},
		"sent back":    {[]rulechange.Proposal{at(rulechange.StatusChangesRequested)}, about, rulechange.UpdateWaiting, 1, 0},
		// The rules already hold it, but nobody approved it: that is not live.
		"proposed":          {[]rulechange.Proposal{at(rulechange.StatusProposed)}, about, rulechange.UpdatePrepared, 1, 0},
		"recommended":       {[]rulechange.Proposal{at(rulechange.StatusRecommended)}, about, rulechange.UpdatePrepared, 1, 0},
		"approved and live": {[]rulechange.Proposal{at(rulechange.StatusApprovedForRelease), at(rulechange.StatusSuperseded)}, about, rulechange.UpdateLive, 1, 0},
		"approved, not in the rules": {[]rulechange.Proposal{rateProposal(rulechange.StatusApprovedForRelease, nyMobile, "0.032")},
			about, rulechange.UpdateApproved, 1, 0},
		"approved, no rate stated": {[]rulechange.Proposal{rateProposal(rulechange.StatusApprovedForRelease, "", "")}, nil, rulechange.UpdateApproved, 1, 0},
		"as far as the last one":   {[]rulechange.Proposal{at(rulechange.StatusApprovedForRelease), at(rulechange.StatusProposed)}, about, rulechange.UpdatePrepared, 2, 0},
		"a rule nobody updated":    {[]rulechange.Proposal{at(rulechange.StatusApprovedForRelease)}, []string{nyMobile, "us-ny.excise-186e"}, rulechange.UpdateApproved, 1, 1},
	} {
		got := rulechange.Track(tc.proposals, asked(tc.about...), live)
		if got.State != tc.want || len(got.Items) != tc.items || len(got.Missing) != tc.missing {
			t.Errorf("%s: %s with %d items, missing %v", name, got.State, len(got.Items), got.Missing)
		}
	}
	if got := rulechange.Track([]rulechange.Proposal{at(rulechange.StatusApprovedForRelease)}, asked(about...), rulechange.RunningRules{}); got.State != rulechange.UpdateApproved {
		t.Errorf("live in a cell with no rules: %s", got.State)
	}
}

func TestNewRateIsAFractionOfARateChange(t *testing.T) {
	ok := proposal(content.AuthorityBindingPrimary)
	ok.ChangeType = rulechange.ChangeRate
	for rate, canon := range map[string]string{"0.031": "0.031", " 0.0310 ": "0.031", "0": "0", "1": "1"} {
		p := ok
		p.NewRate = &rulechange.NewRate{Component: nyMobile, Rate: rate}
		if p = p.Normalize(); p.Validate() != nil || p.NewRate.Rate != canon {
			t.Errorf("%q became %q: %v", rate, p.NewRate.Rate, p.Validate())
		}
	}
	for _, rate := range []string{"", "3.1", "3.1%", "-0.01", "1.5", ".031", "0.", "3e-2", "NaN", "0,031", "0.0000000000001"} {
		p := ok
		p.NewRate = &rulechange.NewRate{Component: nyMobile, Rate: rate}
		if err := p.Normalize().Validate(); errs.CategoryOf(err) != errs.CategoryValidation {
			t.Errorf("rate %q: %v", rate, err)
		}
	}
	for _, component := range []string{"", "US-NY", "us ny", strings.Repeat("x", 201)} {
		p := ok
		p.NewRate = &rulechange.NewRate{Component: component, Rate: "0.031"}
		if p.Validate() == nil {
			t.Errorf("rule %q was accepted", component)
		}
	}
	p := ok
	p.ChangeType, p.NewRate = rulechange.ChangeBase, &rulechange.NewRate{Component: nyMobile, Rate: "0.031"}
	if p.Validate() == nil {
		t.Error("a base change states a new rate")
	}
	// A proposal without one hashes as it did before there was one.
	b, err := canonical.Encode(ok.Payload())
	if err != nil || strings.Contains(string(b), "newRate") {
		t.Errorf("payload = %s, %v", b, err)
	}
}
