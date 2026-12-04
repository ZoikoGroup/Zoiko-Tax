package determination_test

import (
	"testing"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/determination"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
)

// ZTAX-EXC-2026-0011: tax-on-tax compounds on the rounded prior component by
// default (DET-001 §6.2, DET-REQ-0015), and on the unrounded one where content
// declares it. Every expected figure below is worked by hand in the comment
// above it, independently of the engine.

// compound builds b (ad valorem on net, HALF_UP/2) and a, which compounds on
// b under the given base kind and prior basis at HALF_UP/4.
func compound(t *testing.T, kind determination.BaseKind, rateA, rateB string, basis determination.PriorBasis) *determination.Plan {
	t.Helper()
	b := adValorem(t, "b", rateB)
	a := adValorem(t, "a", rateA)
	a.Base = determination.Base{Kind: kind, Components: all("b"), PriorBasis: basis}
	a.Policy = fiscaltest.LinePolicy(t, fiscal.RoundHalfUp, 4)
	return compile(t, determination.Schedule{Components: []determination.Component{a, b}})
}

func TestPriorBasisComponentSum(t *testing.T) {
	// b = 10.03 x 0.15 = 1.5045 raw, 1.50 rounded at HALF_UP/2.
	// a = 1 x b at HALF_UP/4:
	//   ROUNDED   -> 1 x 1.50   = 1.5000
	//   UNROUNDED -> 1 x 1.5045 = 1.5045
	for _, c := range []struct {
		basis determination.PriorBasis
		want  string
	}{{"", "1.5000"}, {determination.PriorRounded, "1.5000"}, {determination.PriorUnrounded, "1.5045"}} {
		d := evaluate(t, compound(t, determination.BaseComponentSum, "1", "0.15", c.basis),
			determination.Line{Key: "1", Amount: money(t, "10.03"), Applicable: all("a", "b")})
		if got := amountOf(t, d.Lines[0], "a"); got != c.want {
			t.Errorf("basis %q: a = %s, want %s", c.basis, got, c.want)
		}
		if got := amountOf(t, d.Lines[0], "b"); got != "1.50" {
			t.Errorf("basis %q: b = %s, want 1.50; the basis must not change the prior component itself", c.basis, got)
		}
	}
}

func TestPriorBasisNetPlusComponents(t *testing.T) {
	// b = 10.03 x 0.15 = 1.5045 raw, 1.50 rounded.
	// a = 0.1 x (net + b) at HALF_UP/4:
	//   ROUNDED   -> 0.1 x (10.03 + 1.50)   = 0.1 x 11.53   = 1.153    -> 1.1530
	//   UNROUNDED -> 0.1 x (10.03 + 1.5045) = 0.1 x 11.5345 = 1.15345  -> 1.1535
	for _, c := range []struct {
		basis determination.PriorBasis
		want  string
	}{{determination.PriorRounded, "1.1530"}, {determination.PriorUnrounded, "1.1535"}} {
		d := evaluate(t, compound(t, determination.BaseNetPlusComponents, "0.1", "0.15", c.basis),
			determination.Line{Key: "1", Amount: money(t, "10.03"), Applicable: all("a", "b")})
		if got := amountOf(t, d.Lines[0], "a"); got != c.want {
			t.Errorf("basis %q: a = %s, want %s", c.basis, got, c.want)
		}
	}
}

func TestPriorBasisNegativeCompounding(t *testing.T) {
	// A credit line. b = -10.03 x 0.15 = -1.5045 raw; HALF_UP rounds the
	// magnitude, so -1.50.
	// a = 1 x b at HALF_UP/4:
	//   ROUNDED   -> -1.5000
	//   UNROUNDED -> -1.5045
	for _, c := range []struct {
		basis determination.PriorBasis
		want  string
	}{{determination.PriorRounded, "-1.5000"}, {determination.PriorUnrounded, "-1.5045"}} {
		d := evaluate(t, compound(t, determination.BaseComponentSum, "1", "0.15", c.basis),
			determination.Line{Key: "1", Amount: money(t, "-10.03"), Applicable: all("a", "b")})
		if got := amountOf(t, d.Lines[0], "a"); got != c.want {
			t.Errorf("basis %q: a = %s, want %s", c.basis, got, c.want)
		}
	}
}

func TestPriorBasisIsTraced(t *testing.T) {
	d := evaluate(t, compound(t, determination.BaseComponentSum, "1", "0.15", determination.PriorUnrounded),
		determination.Line{Key: "1", Amount: money(t, "10.03"), Applicable: all("a", "b")})
	if !hasStep(d, determination.StepBase, "UNROUNDED") {
		t.Fatal("an unrounded compounding base is not visible in the trace")
	}
	d = evaluate(t, compound(t, determination.BaseComponentSum, "1", "0.15", ""),
		determination.Line{Key: "1", Amount: money(t, "10.03"), Applicable: all("a", "b")})
	if hasStep(d, determination.StepBase, "UNROUNDED") {
		t.Fatal("the default basis changed the trace that existing evidence records")
	}
}

func TestPriorBasisIsDeclaredOnlyWhereItMeansSomething(t *testing.T) {
	a := adValorem(t, "a", "0.1")
	a.Base.PriorBasis = determination.PriorUnrounded
	refuses(t, determination.Schedule{Components: []determination.Component{a}}, "compounds on nothing")

	b := adValorem(t, "b", "0.1")
	c := adValorem(t, "c", "0.1")
	c.Base = determination.Base{Kind: determination.BaseComponentSum, Components: all("b"), PriorBasis: "HALF_ROUNDED"}
	refuses(t, determination.Schedule{Components: []determination.Component{b, c}}, "prior basis")
}
