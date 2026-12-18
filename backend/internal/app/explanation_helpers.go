package app

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Shared helpers for the explanation services. The digit check, number-word
// check, placeholder filler and claim vocabulary live here so both the
// decision and obligation explanations can use the same code. Today only
// DecisionExplanationService calls the claim checks; ObligationExplanation
// could adopt fillPlaceholders and the claim checks once it fills figures
// server-side rather than in the Gateway.

var placeholderRE = regexp.MustCompile(`\{([^{}]*)\}`)

// placeholderMark stands in for a placeholder while the number words are read.
const placeholderMark = "\x00"

// fillPlaceholders returns the model's text with each {name} replaced by its
// stored value, and false when the text cannot be used: a placeholder that was
// not offered, a stray brace, a control character other than the line break, a
// percent sign, or any digit outside a placeholder. The check is on the text as
// the model wrote it; the values go in afterwards and are never scanned again.
// Numbers written in English words are refused too (see hasNumberWord), except
// the phrase "zero-rated", which names a treatment and not a figure; a
// number in another language is not caught, which is why the text is advisory
// and sits beneath the exact figures.
func fillPlaceholders(text string, values map[string]string) (string, bool) {
	// A control character other than the line break has no place in a sentence;
	// the line break is kept because the screen draws one line per service.
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' {
			return "", false
		}
	}
	for _, m := range placeholderRE.FindAllStringSubmatch(text, -1) {
		if _, ok := values[m[1]]; !ok {
			return "", false
		}
	}
	outside := placeholderRE.ReplaceAllString(text, "")
	if strings.ContainsAny(outside, "{}") {
		return "", false
	}
	for _, r := range outside {
		if unicode.IsNumber(r) || percentSigns[r] {
			return "", false
		}
	}
	// The number-word check sees each placeholder as a marker, so a placeholder
	// cannot sit inside "zero-rated" and leave the phrase looking whole. A control
	// character was refused above, so the marker cannot be in the model's text.
	if hasNumberWord(placeholderRE.ReplaceAllString(text, placeholderMark)) {
		return "", false
	}
	filled := placeholderRE.ReplaceAllStringFunc(text, func(m string) string { return values[m[1:len(m)-1]] })
	if len(filled) > maxExplanationBytes {
		return "", false
	}
	return filled, true
}

// numberWords are the English words that state a quantity: zero to twenty, the
// tens, and the scale words, with their plurals, plus the words for a share
// ("percent", "per cent" -- its "cent" -- and "cents"). A compound such as
// "forty-two" or "forty two" is caught by its parts. Whole words only, so
// "central" and "tenant" are not flagged.
var numberWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`zero one two three four five six seven eight nine ten eleven twelve thirteen
		fourteen fifteen sixteen seventeen eighteen nineteen twenty thirty forty fifty sixty seventy eighty ninety
		hundred hundreds thousand thousands million millions billion billions percent percentage cent cents`) {
		m[w] = true
	}
	return m
}()

// percentSigns are the characters that state a share without a digit: the
// percent sign, its fullwidth and Arabic forms, and the per-mille and
// per-ten-thousand signs. They are refused as the word "percent" is.
var percentSigns = map[rune]bool{
	'%': true, '％': true, '٪': true, '‰': true, '‱': true,
}

// dropInvisible returns s without its format characters (Cf: zero-width space
// and joiners, soft hyphen, byte order mark), nonspacing marks (Mn) and
// enclosing marks (Me). They have no width of their own, so a model can put one
// inside a word to split it for a check that reads words. It is used to read
// the words only; the text that is returned is never changed by it.
func dropInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me) {
			return -1
		}
		return r
	}, s)
}

// zeroRated is the one phrase that contains a number word and is allowed:
// "zero-rated" is a tax treatment, not a figure the model wrote. Exactly this
// phrase passes, as in the gateway: "zero" and a hyphen or one ordinary space
// and "rated", in any case, as a whole word on both sides. Nothing else about
// the phrase is forgiven: an invisible character inside it, a second space, an
// underscore or a letter next to it leaves "zero" in the text, and it is refused.
var zeroRated = []rune("zero-rated")

// withoutZeroRated returns text with each whole-word "zero-rated" or "zero rated"
// (any case) replaced by one space. A whole word is one that is neither
// preceded nor followed by a letter. The space keeps its neighbours apart.
func withoutZeroRated(text string) string {
	rs := []rune(text)
	var b strings.Builder
	for i := 0; i < len(rs); {
		if matchesZeroRated(rs, i) {
			b.WriteByte(' ')
			i += len(zeroRated)
			continue
		}
		b.WriteRune(rs[i])
		i++
	}
	return b.String()
}

// matchesZeroRated reports whether rs holds "zero-rated" or "zero rated" at i as
// a whole word. Only ASCII letters are compared, so no other character can pass
// for one by case folding.
func matchesZeroRated(rs []rune, i int) bool {
	if i+len(zeroRated) > len(rs) {
		return false
	}
	if i > 0 && unicode.IsLetter(rs[i-1]) {
		return false
	}
	for j, want := range zeroRated {
		got := rs[i+j]
		if want == '-' {
			if got != '-' && got != ' ' {
				return false
			}
			continue
		}
		if got != want && got != want-'a'+'A' {
			return false
		}
	}
	end := i + len(zeroRated)
	return end == len(rs) || !unicode.IsLetter(rs[end])
}

// hasNumberWord reports whether text, with its placeholders already removed,
// contains a number word, once each whole-word "zero-rated" is set aside (see
// zeroRated). Words are runs of letters, so a hyphen or an apostrophe ends one.
// The words are read twice: as written, where an invisible character ends a
// word, and with the invisible characters dropped, where "t<zero-width
// space>wo" becomes "two". Reading both ways means an invisible character can
// neither hide a number word by splitting it nor join one to its neighbour.
func hasNumberWord(text string) bool {
	// A placeholder is dropped after "zero-rated" is set aside, not before, so
	// the words on either side of one still join as they always have.
	text = strings.ReplaceAll(withoutZeroRated(text), placeholderMark, "")
	return hasNumberWordIn(text) || hasNumberWordIn(dropInvisible(text))
}

// hasNumberWordIn reports whether the letter-only words of text include a number word.
func hasNumberWordIn(text string) bool {
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if numberWords[strings.ToLower(w)] {
			return true
		}
	}
	return false
}

// textToWords splits text into lowercase letter-only words: underscores,
// hyphens, digits, punctuation and whitespace are all word boundaries.
func textToWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
}

// containsWordSequence reports whether textWords contains labelWords as
// consecutive elements.
func containsWordSequence(textWords, labelWords []string) bool {
	if len(labelWords) == 0 || len(textWords) < len(labelWords) {
		return false
	}
	for i := 0; i <= len(textWords)-len(labelWords); i++ {
		match := true
		for j, lw := range labelWords {
			if textWords[i+j] != lw {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// claimVocabEntry is one value from the contract's closed enums.
type claimVocabEntry struct {
	words []string // lowercase, underscore-split
	lower string   // original value lowercased, underscores preserved
}

// claimVocab lists every value from the contract's closed vocabularies
// (Treatment, ServiceFamily, DeterminationState, PriceMode, Outcome) that the
// model could name in a sentence. A sentence that names one of these labels
// when it is not in the decision is making a claim the engine did not make.
//
// RateBasis (NET, GROSS, PER_UNIT, COMPOUND) is NOT included because
// TaxComponentResult.rateKind is a ContentLabel in the contract, not the
// RateBasis enum. SitusOutcome, situsRule, customerRole and supply are also
// ContentLabels: their values are content-pack-specific and cannot be
// vocabulary-checked statically.
//
// Ambiguous single-word labels (RESOLVED, SOFTWARE, MESSAGING, EXEMPT,
// EXCLUSIVE, INCLUSIVE, etc.) are included: a false refusal is preferred over
// a false pass.
var claimVocab = func() []claimVocabEntry {
	var out []claimVocabEntry
	seen := map[string]bool{}
	for _, v := range []string{
		// Treatment (ztax.v1.yaml Treatment)
		"CUSTOMER_CHARGE", "PROVIDER_COST", "REVERSE_CHARGE", "EXEMPT",
		// ServiceFamily (ztax.v1.yaml ServiceFamily)
		"MOBILE_VOICE", "FIXED_VOICE", "MESSAGING", "MOBILE_DATA",
		"FIXED_BROADBAND", "VOIP", "SIP_TRUNKING", "UCAAS", "CCAAS", "CPAAS",
		"IOT_CONNECTIVITY", "SUBSCRIPTION_IDENTITY", "SATELLITE_CONNECTIVITY",
		"ROAMING_RETAIL", "ROAMING_WHOLESALE", "INTERCONNECT",
		"WHOLESALE_ACCESS", "EQUIPMENT_SALE", "EQUIPMENT_RENTAL",
		"INSTALLATION_ACTIVATION", "PROFESSIONAL_SERVICES", "CONTENT_MEDIA",
		"SOFTWARE", "OTHER_NON_TELECOM",
		// DeterminationState / Outcome (overlapping values listed once)
		"RESOLVED", "REVIEW_REQUIRED", "UNSUPPORTED", "AMBIGUOUS", "CONFLICTED",
		// PriceMode (ztax.v1.yaml PriceMode)
		"EXCLUSIVE", "INCLUSIVE",
		// Outcome (remaining values not in DeterminationState)
		"AUTHORITATIVE", "ADVISORY",
	} {
		lower := strings.ToLower(v)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, claimVocabEntry{
			words: strings.Split(lower, "_"),
			lower: lower,
		})
	}
	return out
}()

// adviceWords are single words that constitute advice, causal reasoning or
// legal language. The model describes which rules applied; it does not say why
// a rule exists, whether it should, or what a person ought to do.
var adviceWords = map[string]bool{
	"should": true, "must": true, "recommend": true, "advise": true,
	"legal": true, "lawful": true, "illegal": true,
	"penalty": true, "evade": true,
}

// advicePhrases are multi-word phrases that constitute advice or causal reasoning.
var advicePhrases = [][]string{
	{"because", "of"}, {"due", "to"}, {"in", "your", "opinion"},
}

// plainClaim is wording in plain English that states one value of a closed
// vocabulary: the customer role, the supply, the legal reason, the treatment, the
// kind of rate and the situs outcome. The prompt tells the model to write these
// as plain words, so the label check alone would miss "a business customer" in a
// decision whose customer is B2C. The phrase is a fabricated claim unless the
// decision has one of the labels in anyOf (lowercase, as decisionLabels holds
// them). Words that only sound alike are left out on purpose ("business",
// "exemption", "charged to the customer"): they are ordinary English, or they
// are true of every decision.
type plainClaim struct {
	words []string
	anyOf []string
}

// plainClaims is the closed list of plain wording. The vocabularies are in the
// domain code: CustomerRole (B2B, B2C, UNDETERMINED), supply (DOMESTIC,
// CROSS_BORDER), the legal reasons (ZERO_RATED, EXEMPT, OUT_OF_SCOPE), the
// treatments, the rate kinds (AD_VALOREM, SPECIFIC, FLAT) and the situs outcomes.
// Regime, authority, tax type, situs rule and unit are open: the content pack
// defines them, so they have no list here (see hasForeignID).
var plainClaims = func() []plainClaim {
	var out []plainClaim
	add := func(anyOf []string, phrases ...string) {
		for _, p := range phrases {
			out = append(out, plainClaim{words: strings.Fields(p), anyOf: anyOf})
		}
	}
	// Customer role.
	add([]string{"b2b"}, "business customer", "business customers", "business buyer", "business buyers",
		"business to business")
	add([]string{"b2c"}, "consumer", "consumers", "retail customer", "retail customers",
		"private customer", "private customers", "private individual", "individual customer")
	// Supply.
	add([]string{"domestic"}, "domestic", "domestically")
	add([]string{"cross_border"}, "cross border", "international", "internationally", "foreign", "overseas",
		"abroad", "outside the country")
	// Legal reason.
	add([]string{"zero_rated"}, "zero rated")
	add([]string{"out_of_scope"}, "out of scope")
	add([]string{"exempt"}, "exempted", "tax free")
	// Treatment.
	add([]string{"provider_cost"}, "cost to the provider", "borne by the provider")
	add([]string{"reverse_charge"}, "self assessed", "self assess")
	// Kind of rate. A fixed amount is how both SPECIFIC and FLAT read in plain words.
	add([]string{"ad_valorem"}, "ad valorem", "calculated from the base")
	add([]string{"specific", "flat"}, "fixed charge", "flat rate", "flat fee", "flat amount", "flat charge")
	// Situs outcome.
	add([]string{"insufficient_evidence"}, "insufficient evidence")
	add([]string{"dataset_defect"}, "dataset defect")
	return out
}()

// negations are the words that turn a claim round: "is not a cost to the
// provider" says the opposite of the claim and is not made by the model as one.
var negations = map[string]bool{"not": true, "never": true, "no": true, "nor": true}

// hasFabricatedClaim reports whether outside (the model's text with
// placeholders already removed) names a known label that is not in this
// decision's labels, or says one in plain words (see plainClaims). The words are
// read as written and with invisible characters dropped, so a hidden character
// cannot split a phrase.
func hasFabricatedClaim(outside string, labels map[string]bool) bool {
	return hasFabricatedClaimIn(textToWords(outside), labels) ||
		hasFabricatedClaimIn(textToWords(dropInvisible(outside)), labels)
}

func hasFabricatedClaimIn(textWords []string, labels map[string]bool) bool {
	for _, entry := range claimVocab {
		if labels[entry.lower] {
			continue
		}
		if containsWordSequence(textWords, entry.words) {
			return true
		}
	}
	for _, pc := range plainClaims {
		if slices.ContainsFunc(pc.anyOf, func(l string) bool { return labels[l] }) {
			continue
		}
		if containsUnnegated(textWords, pc.words) {
			return true
		}
	}
	return false
}

// containsUnnegated reports whether textWords holds phrase at a place where
// neither of the two words before it is a negation ("not a cost to the provider").
func containsUnnegated(textWords, phrase []string) bool {
	for i := 0; i+len(phrase) <= len(textWords); i++ {
		if !containsWordSequence(textWords[i:i+len(phrase)], phrase) {
			continue
		}
		if (i > 0 && negations[textWords[i-1]]) || (i > 1 && negations[textWords[i-2]]) {
			continue
		}
		return true
	}
	return false
}

// hasForeignID reports whether outside (the model's text with placeholders
// removed) holds a token written as an id that is not one of this decision's own.
// Regime, authority and situs rule ids are open: the content pack defines them,
// so no list of them exists. What can be said is that a model told to write plain
// words has no reason to write one, and that a wrong one is an invention. A token
// is id-shaped if it has a colon between two letters or digits
// (regime:xt-training), or a dot with at least two letters or digits on each side
// that does not start a new sentence (xt.voice-tax). "U.S.", "e.g.", "etc." and a
// full stop are not. An id-shaped token must be one of the decision's labels,
// whatever its case. A hyphenated name without a colon or a dot
// (training-consumer) cannot be told from an ordinary hyphenated word and is not
// checked. The tokens are read as written and with invisible characters dropped.
func hasForeignID(outside string, labels map[string]bool) bool {
	return hasForeignIDIn(outside, labels) || hasForeignIDIn(dropInvisible(outside), labels)
}

func hasForeignIDIn(text string, labels map[string]bool) bool {
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",;()[]{}\"'“”‘’!?/\\|<>", r)
	}) {
		tok = strings.TrimFunc(tok, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if tok != "" && looksLikeID(tok) && !labels[strings.ToLower(tok)] {
			return true
		}
	}
	return false
}

// looksLikeID reports whether tok is written as an id: see hasForeignID.
func looksLikeID(tok string) bool {
	rs := []rune(tok)
	alnum := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	run := func(from, step int) int {
		n := 0
		for i := from; i >= 0 && i < len(rs) && alnum(rs[i]); i += step {
			n++
		}
		return n
	}
	for i, r := range rs {
		switch r {
		case ':':
			if i > 0 && i < len(rs)-1 && alnum(rs[i-1]) && alnum(rs[i+1]) {
				return true
			}
		case '.':
			if i > 0 && i < len(rs)-1 && run(i-1, -1) >= 2 && run(i+1, 1) >= 2 && !unicode.IsUpper(rs[i+1]) {
				return true
			}
		}
	}
	return false
}

// hasAdviceWording reports whether outside (the model's text with placeholders
// removed) contains advice, causal reasoning or legal language.
func hasAdviceWording(outside string) bool {
	textWords := textToWords(outside)
	for _, w := range textWords {
		if adviceWords[w] {
			return true
		}
	}
	for _, phrase := range advicePhrases {
		if containsWordSequence(textWords, phrase) {
			return true
		}
	}
	return false
}

// closedEnumWords are the one-word values of the contract's closed vocabularies
// (RESOLVED, EXEMPT, MESSAGING and the like). The words with an underscore
// need no list: any word with an underscore is caught by shape (see hasRawCode).
var closedEnumWords = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range claimVocab {
		if len(e.words) == 1 {
			m[e.lower] = true
		}
	}
	return m
}()

// hasRawCode reports whether outside (the model's text with placeholders
// removed) shows a raw code: the prompt asks for plain words, and a code such as
// CUSTOMER_CHARGE on the screen looks like a leak. A code is
//   - a word with an underscore between its characters, in any case
//     (CUSTOMER_CHARGE, Customer_Charge, customer_charge); an underscore only at
//     either end, as in _emphasis_, is not one; or
//   - one of this decision's own one-word enum values written in capitals
//     (RESOLVED, EXEMPT). The same word in lower or mixed case is plain wording.
//
// The words are read as written and with invisible characters dropped, so a
// hidden character cannot split a code. Ids and names reach the sentence through
// placeholders, which are gone by now, so they are never mistaken for codes.
func hasRawCode(outside string, labels map[string]bool) bool {
	return hasRawCodeIn(outside, labels) || hasRawCodeIn(dropInvisible(outside), labels)
}

func hasRawCodeIn(text string, labels map[string]bool) bool {
	for _, w := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		if strings.Contains(strings.Trim(w, "_"), "_") {
			return true
		}
		if lower := strings.ToLower(w); closedEnumWords[lower] && labels[lower] && isAllCapitals(w) {
			return true
		}
	}
	return false
}

// isAllCapitals reports whether w has at least two letters and none of them is lower case.
func isAllCapitals(w string) bool {
	letters := 0
	for _, r := range w {
		if unicode.IsLetter(r) {
			if !unicode.IsUpper(r) {
				return false
			}
			letters++
		}
	}
	return letters >= 2
}

// hasEmptyClaim reports whether the model's text references no rule at all:
// no placeholder and no known decision label from the closed vocabulary.
func hasEmptyClaim(text string, labels map[string]bool) bool {
	if placeholderRE.MatchString(text) {
		return false
	}
	textWords := textToWords(text)
	for _, entry := range claimVocab {
		if labels[entry.lower] && containsWordSequence(textWords, entry.words) {
			return false
		}
	}
	return true
}
