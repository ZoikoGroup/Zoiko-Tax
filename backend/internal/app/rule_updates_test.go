package app_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/content"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/registration"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rule"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rulechange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

const nyMobileExcise = "us-ny.excise-186e-mobile"

// telecomRules is the global-telecom pack's rules, with New York's mobile excise
// at another rate from a day when one is given. The pack itself is only read.
func telecomRules(t *testing.T, bundle, rate, from string) *rule.Bundle {
	t.Helper()
	raw, err := os.ReadFile("../../../content/packs/global-telecom/taxation.json")
	if err != nil {
		t.Fatal(err)
	}
	var p taxation.Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if rate != "" {
		i := slices.IndexFunc(p.Components, func(c taxation.ComponentDecl) bool { return c.ID == nyMobileExcise })
		old := &p.Components[i].Versions[len(p.Components[i].Versions)-1]
		next := *old
		old.To, next.From, next.Rate = from, from, rate
		p.Components[i].Versions = append(p.Components[i].Versions, next)
	}
	b, err := rule.Load(rule.Manifest{BundleID: bundle, Digest: "digest-of-" + bundle, IRVersion: rule.IRVersion, Taxation: &p})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An accepted recommendation is followed to its rule update, and only the rules
// the cell runs make it live: not an approval, and not for longer than they hold
// the change.
func TestARuleUpdateIsLiveOnlyWhenTheRunningRulesHoldIt(t *testing.T) {
	var holder rule.Holder
	holder.Publish(telecomRules(t, "real", "", ""))
	queue, clk := &memRuleChanges{}, cwClock()
	regs := []registration.Registration{}
	svc := app.NewRegulatoryChangeService(&memRegChanges{}, app.BundleCoverage{Holder: &holder}, fixedRegistrations{regs: &regs},
		fixedObligations{}, noTx{}, clk, &idgen.Sequential{}).WithRuleChanges(queue)
	rules := app.NewRuleChangeService(queue, noTx{}, clk, &idgen.Sequential{})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	in := nyChange("k-1")
	in.EffectiveFrom = day("2027-04-01")
	c, _, err := svc.RecordChange(rcOperator, in)
	must(err)
	_, err = svc.TransitionChange(rcAnalyst, c.ID, regchange.Act{To: regchange.StatusTriaged, Priority: regchange.PriorityMaterial, Reason: "x", Version: 1})
	must(err)
	a, _, err := svc.AssessChange(rcAnalyst, c.ID)
	must(err)
	draft := func(key string, act regchange.Action) app.RecommendationView {
		t.Helper()
		r, _, err := svc.DraftRecommendation(rcAnalyst, app.RecommendationInput{IntakeKey: key, Assessment: a.ID, Origin: regchange.OriginHuman,
			Content: regchange.Content{Action: act, Rationale: "The rate rises",
				Targets: []regchange.Target{{Kind: regchange.ItemContentComponent, Ref: nyMobileExcise}}}})
		must(err)
		r, err = svc.RecommendRecommendation(rcAnalyst, r.ID, "Checked", 1)
		must(err)
		if r.RuleUpdate != nil {
			t.Fatalf("a rule update before the second person approved: %+v", r.RuleUpdate)
		}
		r, err = svc.ReviewRecommendation(rcAnalyst2, r.ID, regchange.DecisionAccept, "Agreed", 2)
		must(err)
		return r
	}
	if r := draft("r-0", regchange.ActionMonitor); r.RuleUpdate != nil {
		t.Errorf("a recommendation to monitor has a rule update: %+v", r.RuleUpdate)
	}
	rec := draft("r-1", regchange.ActionUpdateRule)
	state := func(want rulechange.UpdateState) *app.RuleUpdateView {
		t.Helper()
		one, err := svc.Recommendation(rcAuditor, rec.ID)
		must(err)
		all, err := svc.Recommendations(rcAuditor, regchange.RecFilter{Status: regchange.RecAccepted}, 0)
		must(err)
		i := slices.IndexFunc(all, func(v app.RecommendationView) bool { return v.ID == rec.ID })
		if one.RuleUpdate == nil || one.RuleUpdate.State != want || all[i].RuleUpdate.State != want {
			t.Fatalf("rule update = %+v, listed %+v, want %s", one.RuleUpdate, all[i].RuleUpdate, want)
		}
		return one.RuleUpdate
	}
	if rec.RuleUpdate == nil || rec.RuleUpdate.State != rulechange.UpdateWaiting || rec.RuleUpdate.BundleID != "real" {
		t.Fatalf("on acceptance = %+v", rec.RuleUpdate)
	}

	ref, _ := rec.HandoffRef()
	prop := app.RuleChangeInput{IntakeKey: "p-1", Pack: "ZTAX-CP-GLOBAL-TELECOM", BaseVersion: "0.3.0", Jurisdiction: "US-NY",
		ChangeType: rulechange.ChangeRate, Summary: "s", Detail: "2.9% to 3.1%", EffectiveFrom: day("2027-04-01"), OriginRef: ref,
		Citation:     rulechange.Citation{Source: "SAMPLE", Reference: "§186-e", Edition: "SAMPLE", Authority: content.AuthorityBindingPrimary},
		NewRate:      &rulechange.NewRate{Component: nyMobileExcise, Rate: "0.0310"},
		TestEvidence: &rulechange.TestEvidence{Ref: "SAMPLE run"}}
	p, _, err := rules.ProposeRuleChange(rcOperator, prop)
	must(err)
	state(rulechange.UpdatePrepared)

	// The rules hold the rate before anyone approved it: it says so, and is not live.
	holder.Publish(telecomRules(t, "demo", "0.031", "2027-04-01"))
	if u := state(rulechange.UpdatePrepared); u.Items[0].Check != rulechange.RunningMatches {
		t.Errorf("check = %s", u.Items[0].Check)
	}
	holder.Publish(telecomRules(t, "real", "", ""))
	p, err = rules.TransitionRuleChange(rcAnalyst, p.ID, rulechange.StatusRecommended, "ok", p.Revision())
	must(err)
	if _, err := rules.TransitionRuleChange(rcAnalyst, p.ID, rulechange.StatusApprovedForRelease, "ok", p.Revision()); errs.ReasonOf(err) != rulechange.ReasonMakerChecker {
		t.Fatalf("the reviewer approves: %v", err)
	}
	_, err = rules.TransitionRuleChange(rcAnalyst2, p.ID, rulechange.StatusApprovedForRelease, "ok", p.Revision())
	must(err)

	if u := state(rulechange.UpdateApproved); u.Items[0].Check != rulechange.RunningDiffers || u.Items[0].Running.Rate != "0.029" {
		t.Errorf("under the real rules = %+v", u.Items[0])
	}
	for _, wrong := range [][2]string{{"0.03", "2027-04-01"}, {"0.031", "2027-05-01"}} {
		holder.Publish(telecomRules(t, "wrong", wrong[0], wrong[1]))
		state(rulechange.UpdateApproved)
	}
	holder.Publish(telecomRules(t, "demo", "0.031", "2027-04-01"))
	if u := state(rulechange.UpdateLive); u.BundleID != "demo" || u.Items[0].Running.From != "2027-04-01" {
		t.Errorf("live = %+v", u)
	}
	// Going back to the real rules takes it back.
	holder.Publish(telecomRules(t, "real", "", ""))
	state(rulechange.UpdateApproved)

	// A cell with no rules still answers, and has nothing live.
	none := app.NewRegulatoryChangeService(nil, app.BundleCoverage{Holder: &rule.Holder{}}, nil, nil, noTx{}, clk, nil).WithRuleChanges(queue)
	views := []app.RecommendationView{rec}
	if err := app.FollowRuleUpdates(none, context.Background(), views); err != nil || views[0].RuleUpdate.State != rulechange.UpdateApproved ||
		views[0].RuleUpdate.Items[0].Check != rulechange.RunningUnavailable {
		t.Errorf("no rules = %+v, %v", views[0].RuleUpdate, err)
	}
}
