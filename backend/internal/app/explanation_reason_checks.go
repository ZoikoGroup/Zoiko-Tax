package app

import (
	"fmt"
	"regexp"
	"strings"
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
// customer" in the stretch of a line that is about a rule the decision records
// as out of scope, zero rated or exempt. A stretch runs from the first
// placeholder of a rule to the first placeholder of the next rule, so a line
// that names a charged rule and an out-of-scope rule is judged rule by rule. A
// negation ("not charged to the customer") is not the phrase, and a cost to the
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

func hasChargeOnFlaggedRule(text string, flagged map[string]bool) bool {
	type start struct {
		ref string
		at  int
	}
	for _, line := range strings.Split(text, "\n") {
		var starts []start
		for _, loc := range placeholderRE.FindAllStringSubmatchIndex(line, -1) {
			m := ruleRefRE.FindStringSubmatch(line[loc[2]:loc[3]])
			if m == nil {
				continue
			}
			ref := "c" + m[1]
			if n := len(starts); n > 0 && starts[n-1].ref == ref {
				continue
			}
			starts = append(starts, start{ref: ref, at: loc[0]})
		}
		for i, s := range starts {
			if !flagged[s.ref] {
				continue
			}
			end := len(line)
			if i+1 < len(starts) {
				end = starts[i+1].at
			}
			stretch := placeholderRE.ReplaceAllString(line[s.at:end], " ")
			if containsUnnegated(textToWords(stretch), chargedToTheCustomer) {
				return true
			}
		}
	}
	return false
}
