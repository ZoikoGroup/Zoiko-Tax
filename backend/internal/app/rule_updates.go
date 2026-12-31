package app

import (
	"context"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/content"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/rulechange"
)

// Following an accepted recommendation to its rule update. The recommendation's
// hand-off reference is the origin of the proposals on the rule approval queue;
// whether an approved one is live is read from the active content bundle, the one
// a determination runs. Nothing is written here and nothing is remembered, so the
// answer changes the moment the cell runs other rules.

// RuleUpdateView is a rule update, the day the reported change takes effect, and
// the bundle and pack it was compared with, empty when the cell runs none.
type RuleUpdateView struct {
	rulechange.Update
	ReportedFrom time.Time
	BundleID     string
	Pack         content.PackID
}

// changesRule reports whether an accepted recommendation leads to a rule update.
func changesRule(a regchange.Action) bool {
	return a == regchange.ActionUpdateRule || a == regchange.ActionAddRule || a == regchange.ActionRetireRule
}

func (s *RegulatoryChangeService) followed(ctx context.Context, v RecommendationView) (RecommendationView, error) {
	views := []RecommendationView{v}
	err := s.followRuleUpdates(ctx, views)
	return views[0], err
}

// followRuleUpdates fills in RuleUpdate where there is one.
func (s *RegulatoryChangeService) followRuleUpdates(ctx context.Context, views []RecommendationView) error {
	if s.ruleChanges == nil {
		return nil
	}
	origin := map[int]string{}
	var origins []string
	for i, v := range views {
		c, _ := v.Current()
		if ref, ok := v.HandoffRef(); ok && changesRule(c.Action) {
			origin[i] = ref
			origins = append(origins, ref)
		}
	}
	if len(origins) == 0 {
		return nil
	}
	proposals, err := s.ruleChanges.RuleChangesByOrigin(ctx, origins)
	if err != nil {
		return err
	}
	byOrigin := map[string][]rulechange.Proposal{}
	for _, p := range proposals {
		byOrigin[p.OriginRef] = append(byOrigin[p.OriginRef], p)
	}
	rules, bundle, err := s.runningRules()
	if err != nil {
		return err
	}
	for i, ref := range origin {
		reported, err := s.store.Change(ctx, views[i].Change)
		if err != nil {
			return err
		}
		c, _ := views[i].Current()
		asked := rulechange.Asked{EffectiveFrom: reported.EffectiveFrom, ByHand: c.Action != regchange.ActionUpdateRule}
		if !asked.ByHand {
			for _, t := range c.Targets {
				if t.Kind == regchange.ItemContentComponent {
					asked.Components = append(asked.Components, t.Ref)
				}
			}
		}
		views[i].RuleUpdate = &RuleUpdateView{Update: rulechange.Track(byOrigin[ref], asked, rules),
			ReportedFrom: reported.EffectiveFrom, BundleID: bundle, Pack: rules.Pack}
	}
	return nil
}

// midday is when on a day the rules are read. A version starts at midnight where
// its law applies, which in New York is hours after midnight UTC. By midday UTC
// the day has begun everywhere.
const midday = 12 * time.Hour

// runningRules reads the active content bundle, each day once. It returns the zero
// rules when the cell runs none, which is not an error here: an update can wait,
// be prepared and be approved in such a cell, and is never live in it.
func (s *RegulatoryChangeService) runningRules() (rulechange.RunningRules, string, error) {
	if s.coverage == nil {
		return rulechange.RunningRules{}, "", nil
	}
	now, err := s.coverage.CoverageAt(s.now())
	if err != nil {
		if errs.IsCategory(err, errs.CategoryUnavailable) {
			return rulechange.RunningRules{}, "", nil
		}
		return rulechange.RunningRules{}, "", err
	}
	days := map[time.Time]map[string]rulechange.RunningRate{}
	rateOn := func(component string, on time.Time) (rulechange.RunningRate, bool) {
		held, ok := days[on]
		if !ok {
			held = map[string]rulechange.RunningRate{}
			// The bundle is swapped whole. If it was swapped since, what is read is
			// another bundle than the one named, so nothing is claimed about it.
			if snap, err := s.coverage.CoverageAt(on.Add(midday)); err == nil && snap.BundleDigest == now.BundleDigest {
				for _, c := range snap.Components {
					held[c.ID] = rulechange.RunningRate{Kind: c.RateKind, Rate: c.Rate, From: c.From, To: c.To}
				}
			}
			days[on] = held
		}
		r, ok := held[component]
		return r, ok
	}
	return rulechange.RunningRules{Pack: content.PackID(now.PackID), RateOn: rateOn}, now.BundleID, nil
}
