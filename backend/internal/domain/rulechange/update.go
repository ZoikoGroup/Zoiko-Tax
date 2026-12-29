package rulechange

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/content"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
)

// A rule update is what follows an accepted recommendation to change a rule: a
// proposal is waited for, prepared, approved by a different person, and live
// once the rules in use hold it. Where it stands is worked out from the
// proposals and the rules in use each time it is asked. It is not recorded, so
// nobody can say that an update is live.

// NewRate is what a rate change sets, in a form that can be compared with rule
// content: the component whose rate changes and its new ad valorem rate as a
// fraction, from the proposal's EffectiveFrom.
type NewRate struct {
	Component string
	Rate      string // canonical: 0.031 for 3.1%
}

// RateAdValorem is the only kind of rate a NewRate states.
const RateAdValorem = "AD_VALOREM"

var (
	componentShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,199}$`)
	fractionShape  = regexp.MustCompile(`^(0(\.[0-9]{1,12})?|1(\.0{1,12})?)$`)
)

// canonicalRate is a fraction without the zeros that say nothing, so that two
// spellings of one rate are equal as text and no arithmetic is needed.
func canonicalRate(rate string) (string, error) {
	if !fractionShape.MatchString(rate) {
		return "", errs.Invalid("newRate.rate", errs.ReasonInvalidValue,
			"The new rate is a fraction from 0 to 1 with at most 12 decimals: 3.1% is 0.031.")
	}
	if strings.Contains(rate, ".") {
		rate = strings.TrimRight(strings.TrimRight(rate, "0"), ".")
	}
	return rate, nil
}

func (n NewRate) validate(t ChangeType) error {
	if t != ChangeRate {
		return errs.Invalid("newRate", errs.ReasonInvalidValue, "Only a RATE_CHANGE states a new rate.")
	}
	if !componentShape.MatchString(n.Component) {
		return errs.Invalid("newRate.componentId", errs.ReasonInvalidValue,
			"Name the rule as the rule content does, such as us-ny.excise-186e-mobile.")
	}
	_, err := canonicalRate(n.Rate)
	return err
}

// RunningRate is the version of one component the rules in use hold on one day.
type RunningRate struct {
	Kind string
	Rate string
	// From is the day the version starts, and To the day after it ends, empty
	// for open-ended.
	From, To string
}

// RunningRules are the rules in use. The zero value is a cell with no rules.
type RunningRules struct {
	// Pack is the pack they are a release of, empty when they do not say.
	Pack content.PackID
	// RateOn is what they hold for a component on a day, and false when they hold
	// nothing.
	RateOn func(component string, on time.Time) (RunningRate, bool)
}

// Asked is what the accepted recommendation asks of its rule update.
type Asked struct {
	// EffectiveFrom is the day the reported regulatory change takes effect.
	EffectiveFrom time.Time
	// Components are the rules to update.
	Components []string
	// ByHand is a rule to add or to retire. One rate in the rules in use does not
	// show that either was done, so a person has to check.
	ByHand bool
}

// RunningCheck is how the rules in use compare with what a proposal sets.
type RunningCheck string

// The answers. Only RunningMatches says the change is in use.
const (
	// RunningMatches is a version that starts on the proposal's day with exactly
	// its rate.
	RunningMatches RunningCheck = "MATCHES"
	// RunningDiffers is another rate, or a version that starts on another day.
	RunningDiffers RunningCheck = "DIFFERS"
	// RunningAbsent is no such component in force that day.
	RunningAbsent RunningCheck = "ABSENT"
	// RunningNotComparable is a proposal that states no rate to compare.
	RunningNotComparable RunningCheck = "NOT_COMPARABLE"
	// RunningUnavailable is a cell with no rules loaded.
	RunningUnavailable RunningCheck = "UNAVAILABLE"
	// RunningByHand is a rule to add or to retire, which is not compared.
	RunningByHand RunningCheck = "CHECK_BY_HAND"
	// RunningOtherDate is a proposal that starts on another day than the reported
	// change takes effect.
	RunningOtherDate RunningCheck = "OTHER_DATE"
	// RunningOtherPack is a proposal for another pack than the one in use.
	RunningOtherPack RunningCheck = "OTHER_PACK"
	// RunningPackUnknown is rules in use that do not say which pack they are.
	RunningPackUnknown RunningCheck = "PACK_UNKNOWN"
)

// CheckRunning compares what the proposal sets with what was asked and with the
// rules in use on its first day.
func (p Proposal) CheckRunning(asked Asked, rules RunningRules) (RunningCheck, RunningRate) {
	switch {
	case asked.ByHand:
		return RunningByHand, RunningRate{}
	case p.EffectiveFrom.Format(time.DateOnly) != asked.EffectiveFrom.Format(time.DateOnly):
		return RunningOtherDate, RunningRate{}
	case p.NewRate == nil:
		return RunningNotComparable, RunningRate{}
	case rules.RateOn == nil:
		return RunningUnavailable, RunningRate{}
	case rules.Pack == "":
		return RunningPackUnknown, RunningRate{}
	case rules.Pack != p.Pack:
		return RunningOtherPack, RunningRate{}
	}
	got, ok := rules.RateOn(p.NewRate.Component, p.EffectiveFrom)
	if !ok {
		return RunningAbsent, RunningRate{}
	}
	want, err := canonicalRate(p.NewRate.Rate)
	have, err2 := canonicalRate(got.Rate)
	same := err == nil && err2 == nil && got.Kind == RateAdValorem && want == have &&
		got.From == p.EffectiveFrom.Format(time.DateOnly) &&
		(p.EffectiveTo.IsZero() || got.To == p.EffectiveTo.Format(time.DateOnly))
	if !same {
		return RunningDiffers, got
	}
	return RunningMatches, got
}

// UpdateState is where a rule update stands.
type UpdateState string

// The states, in order.
const (
	UpdateWaiting  UpdateState = "WAITING"
	UpdatePrepared UpdateState = "PREPARED"
	UpdateApproved UpdateState = "APPROVED"
	UpdateLive     UpdateState = "LIVE"
)

var updateOrder = []UpdateState{UpdateWaiting, UpdatePrepared, UpdateApproved, UpdateLive}

// UpdateItem is one proposal of a rule update.
type UpdateItem struct {
	Proposal Proposal
	State    UpdateState
	Check    RunningCheck
	Running  RunningRate
}

// Update is a rule update: where it stands, and the proposals that carry it.
type Update struct {
	State UpdateState
	Items []UpdateItem
	// Missing are the components the recommendation names that no proposal states
	// a new rate for. While there is one the update is not live.
	Missing []string
}

// Track works out a rule update from the proposals that name its recommendation,
// what the recommendation asks, and the rules in use. A rejected,
// withdrawn or superseded proposal carries nothing. An update is as far as the
// proposal that is furthest behind.
func Track(proposals []Proposal, asked Asked, rules RunningRules) Update {
	u := Update{State: UpdateLive}
	stated := map[string]bool{}
	for _, p := range proposals {
		it := UpdateItem{Proposal: p}
		switch p.Status {
		case StatusChangesRequested:
			it.State = UpdateWaiting
		case StatusProposed, StatusRecommended:
			it.State = UpdatePrepared
		case StatusApprovedForRelease:
			it.State = UpdateApproved
		default:
			continue
		}
		it.Check, it.Running = p.CheckRunning(asked, rules)
		if it.State == UpdateApproved && it.Check == RunningMatches {
			it.State = UpdateLive
		}
		if p.NewRate != nil {
			stated[p.NewRate.Component] = true
		}
		u.Items = append(u.Items, it)
		u.State = earlier(u.State, it.State)
	}
	if len(u.Items) == 0 {
		return Update{State: UpdateWaiting}
	}
	for _, c := range asked.Components {
		if !stated[c] && !slices.Contains(u.Missing, c) {
			u.Missing = append(u.Missing, c)
		}
	}
	if len(u.Missing) > 0 {
		u.State = earlier(u.State, UpdateApproved)
	}
	return u
}

func earlier(a, b UpdateState) UpdateState {
	if slices.Index(updateOrder, b) < slices.Index(updateOrder, a) {
		return b
	}
	return a
}
