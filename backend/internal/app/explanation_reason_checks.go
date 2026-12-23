package app

import (
	"fmt"
	"regexp"
)

// A rule the engine recorded as out of scope, zero rated or exempt charges the
// customer nothing. A text that says it was "charged to the customer" says the
// opposite of what the decision holds, and an answer stored before the prompt
// told the model to use the legal reason would say exactly that. The check
// below refuses such a text, so an old stored answer is not shown again and the
// model is asked afresh.

// chargedToTheCustomer is the phrase a rule that charges nothing may not carry.
var chargedToTheCustomer = []string{"charged", "to", "the", "customer"}

// ruleRefRE reads a placeholder that belongs to one rule: c1_name, c2_charged.
var ruleRefRE = regexp.MustCompile(`^c(\d+)_(?:name|id|version|rate|base|amount|charged)$`)

// hasChargeOnAZeroReasonRule reports whether text says "charged to the
// customer" in a clause that names a rule the decision records as out of
// scope, zero rated or exempt. A clause is the text between a line break, a
// full stop or a semicolon, so a line that names a charged rule and an
// out-of-scope rule in their own clauses is judged rule by rule, whether the
// phrase comes before or after the flagged rule's placeholder. A negation
// ("not charged to the customer") is not the phrase, and a cost to the
// provider is never in question.
func hasChargeOnAZeroReasonRule(text string, rd RecordedDecision) bool {
	flagged := zeroReasonRefs(rd)
	if len(flagged) == 0 {
		return false
	}
	return hasChargeOnFlaggedRule(text, flagged) || hasChargeOnFlaggedRule(dropInvisible(text), flagged)
}

// zeroReasonRefs names, by the ref the model is given (c1, c2, in the order the
// request lists them), each rule that is on the customer's document or exempt
// and whose legal reason says it charges nothing.
func zeroReasonRefs(rd RecordedDecision) map[string]bool {
	doc := rd.Result.Document
	if doc == nil {
		return nil
	}
	out := map[string]bool{}
	ref := 0
	for _, it := range doc.Items {
		for _, c := range it.Components {
			ref++ // the same count the request builder uses
			if c.Treatment != "CUSTOMER_CHARGE" && c.Treatment != "EXEMPT" {
				continue
			}
			switch c.LegalReason {
			case "OUT_OF_SCOPE", "ZERO_RATED", "EXEMPT":
				out[fmt.Sprintf("c%d", ref)] = true
			}
		}
	}
	return out
}

// clauseSepRE splits text into the clauses hasChargeOnFlaggedRule judges one
// at a time: a line break, a full stop or a semicolon ends one.
var clauseSepRE = regexp.MustCompile(`[\n.;]+`)

func hasChargeOnFlaggedRule(text string, flagged map[string]bool) bool {
	for _, clause := range clauseSepRE.Split(text, -1) {
		refs := map[string]bool{}
		for _, loc := range placeholderRE.FindAllStringSubmatchIndex(clause, -1) {
			if m := ruleRefRE.FindStringSubmatch(clause[loc[2]:loc[3]]); m != nil {
				refs["c"+m[1]] = true
			}
		}
		named := false
		for ref := range refs {
			if flagged[ref] {
				named = true
				break
			}
		}
		if !named {
			continue
		}
		stretch := placeholderRE.ReplaceAllString(clause, " ")
		if containsUnnegated(textToWords(stretch), chargedToTheCustomer) {
			return true
		}
	}
	return false
}
