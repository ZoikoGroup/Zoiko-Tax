//go:build eval

package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/adapter/gateway/gatewaytest"
	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/fiscal"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
	"github.com/zoikogroup/zoikotax/backend/internal/fiscaltest"
	"github.com/zoikogroup/zoikotax/backend/internal/goldentest"
)

// Engine-based eval: 10+ synthetic decisions through the real taxation engine,
// each tested against correct and incorrect model sentences. The engine is the
// judge — a correct sentence names only labels the engine put in the result;
// an incorrect one names a label it did not, gives advice, or says nothing.

const evalTrainingProfile = "../../../content/packs/training-telecom/taxation.json"

func evalEngine(t *testing.T) *taxation.Engine {
	t.Helper()
	p, err := taxation.DecodeProfile(goldentest.ReadFile(t, evalTrainingProfile))
	if err != nil {
		t.Fatal(err)
	}
	e, err := taxation.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var evalTaxPoint = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

func evalMoney(t *testing.T, amount string, cur fiscal.Currency) fiscal.Money {
	return fiscaltest.Money(t, amount, cur)
}

func evalQty(t *testing.T, v, unit string) *fiscal.Quantity {
	t.Helper()
	q, err := fiscal.ParseQuantity(v, fiscal.Unit(unit))
	if err != nil {
		t.Fatal(err)
	}
	return &q
}

func evalDetermine(t *testing.T, e *taxation.Engine, doc taxation.Document) taxation.Result {
	t.Helper()
	r, err := e.Determine(doc, evalTaxPoint)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func evalDecision(t *testing.T, result taxation.Result, outcome, reason, bundleID string) app.RecordedDecision {
	t.Helper()
	return app.RecordedDecision{
		Record: evidence.Record{
			DecisionID:  id.NewDecisionID(uuid.Must(uuid.NewV7())),
			TenantID:    tenantID,
			BusinessKey: "eval-key",
			Outcome:     evidence.Outcome(outcome),
			Reason:      "NOT_AUTHORITATIVE",
			BundleID:    bundleID,
			EventTime:   evalTaxPoint,
		},
		Result: evidence.Result{
			Document: &result,
		},
	}
}

// evalCase is one scored scenario: a decision from the real engine, a model
// sentence, and whether it should pass or be refused.
type evalCase struct {
	name      string
	doc       func(t *testing.T) taxation.Document
	sentence  string
	wantPass  bool
	wantClass string // "correct", "fabricated", "advice", "empty"
}

func evalDocs(t *testing.T) []evalCase {
	t.Helper()
	cases := []evalCase{
		// 1. Bundle voice line — correct sentence using its labels.
		{
			name: "bundle_voice_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "40.00", "USD"), Quantity: evalQty(t, "1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "10.00", "USD")},
						},
					}},
				}
			},
			sentence:  "The {c1_id} rule applied a customer charge to the mobile voice item, charging {c1_amount} {currency}.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 2. Bundle voice — fabricated label (names PROVIDER_COST which is not in this result).
		{
			name: "bundle_voice_fabricated",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "40.00", "USD"), Quantity: evalQty(t, "1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "10.00", "USD")},
						},
					}},
				}
			},
			sentence:  "The {c1_id} rule applied a reverse charge to the mobile voice item.",
			wantPass:  false,
			wantClass: "fabricated",
		},
		// 3. Bundle voice — advice wording.
		{
			name: "bundle_voice_advice",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "40.00", "USD"), Quantity: evalQty(t, "1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "10.00", "USD")},
						},
					}},
				}
			},
			sentence:  "You should review the {c1_id} customer charge on the mobile voice item.",
			wantPass:  false,
			wantClass: "advice",
		},
		// 4. Bundle voice — empty claim (no label, no placeholder).
		{
			name: "bundle_voice_empty",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "40.00", "USD"), Quantity: evalQty(t, "1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "10.00", "USD")},
						},
					}},
				}
			},
			sentence:  "Tax was applied to this invoice.",
			wantPass:  false,
			wantClass: "empty",
		},
		// 5. Broadband with tax-on-tax — correct.
		{
			name: "broadband_tax_on_tax_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-Q", Establishment: &taxation.Place{Country: "XQ"}},
					Customer: taxation.Party{ID: "C2"},
					Evidence: []taxation.Evidence{{Type: "FIXED_LINE_LOCATION", Source: "SELLER_RECORDED", Place: taxation.Place{Subdivision: "XQ-ST"}}},
					Lines:    []taxation.Line{{Key: "B1", Service: "FIXED_BROADBAND", Amount: evalMoney(t, "100.00", "USD")}},
				}
			},
			sentence:  "The {c1_id} rule applied a customer charge to the fixed broadband item at {c1_rate}, giving {c1_amount} {currency}.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 6. Broadband — fabricated (names MOBILE_VOICE which is not in this result).
		{
			name: "broadband_fabricated_service",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-Q", Establishment: &taxation.Place{Country: "XQ"}},
					Customer: taxation.Party{ID: "C2"},
					Evidence: []taxation.Evidence{{Type: "FIXED_LINE_LOCATION", Source: "SELLER_RECORDED", Place: taxation.Place{Subdivision: "XQ-ST"}}},
					Lines:    []taxation.Line{{Key: "B1", Service: "FIXED_BROADBAND", Amount: evalMoney(t, "100.00", "USD")}},
				}
			},
			sentence:  "The {c1_id} rule applied to the mobile voice item at {c1_rate}.",
			wantPass:  false,
			wantClass: "fabricated",
		},
		// 7. Inclusive VAT — correct.
		{
			name: "inclusive_vat_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "EUR", PriceMode: taxation.PriceInclusive,
					Seller:   taxation.Party{ID: "TELCO-V", Establishment: &taxation.Place{Country: "XV"}},
					Customer: taxation.Party{ID: "C3"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XV"}}},
					Lines:    []taxation.Line{{Key: "V1", Service: "MOBILE_VOICE", Amount: evalMoney(t, "120.00", "EUR")}},
				}
			},
			sentence:  "Under inclusive pricing, the {c1_id} rule applied a customer charge of {c1_amount} {currency} to mobile voice.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 8. Inclusive VAT — fabricated (names EXCLUSIVE which is not the price mode here).
		{
			name: "inclusive_vat_fabricated_mode",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "EUR", PriceMode: taxation.PriceInclusive,
					Seller:   taxation.Party{ID: "TELCO-V", Establishment: &taxation.Place{Country: "XV"}},
					Customer: taxation.Party{ID: "C3"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XV"}}},
					Lines:    []taxation.Line{{Key: "V1", Service: "MOBILE_VOICE", Amount: evalMoney(t, "120.00", "EUR")}},
				}
			},
			sentence:  "Under exclusive pricing, the {c1_id} rule applied {c1_amount} {currency}.",
			wantPass:  false,
			wantClass: "fabricated",
		},
		// 9. B2B reverse charge — correct.
		{
			name: "b2b_reverse_charge_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "EUR", PriceMode: taxation.PriceExclusive,
					Seller: taxation.Party{ID: "TELCO-V", Establishment: &taxation.Place{Country: "XV"}},
					Customer: taxation.Party{
						ID: "B1", Establishment: &taxation.Place{Country: "XW"},
						VAT: &taxation.VATIdentification{Country: "XW", Validation: "VALIDATED"},
					},
					Evidence: []taxation.Evidence{{Type: "BILLING_ADDRESS", Source: "CUSTOMER_ASSERTED", Place: taxation.Place{Country: "XV"}}},
					Lines:    []taxation.Line{{Key: "V1", Service: "MOBILE_VOICE", Amount: evalMoney(t, "100.00", "EUR")}},
				}
			},
			sentence:  "The {c1_id} rule applied a reverse charge to the mobile voice item, with {c1_amount} {currency} self-assessed.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 10. B2B reverse charge — fabricated (names EXEMPT which is not in this result).
		{
			name: "b2b_reverse_charge_fabricated_treatment",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "EUR", PriceMode: taxation.PriceExclusive,
					Seller: taxation.Party{ID: "TELCO-V", Establishment: &taxation.Place{Country: "XV"}},
					Customer: taxation.Party{
						ID: "B1", Establishment: &taxation.Place{Country: "XW"},
						VAT: &taxation.VATIdentification{Country: "XW", Validation: "VALIDATED"},
					},
					Evidence: []taxation.Evidence{{Type: "BILLING_ADDRESS", Source: "CUSTOMER_ASSERTED", Place: taxation.Place{Country: "XV"}}},
					Lines:    []taxation.Line{{Key: "V1", Service: "MOBILE_VOICE", Amount: evalMoney(t, "100.00", "EUR")}},
				}
			},
			sentence:  "The {c1_id} rule applied an exempt treatment to the mobile voice item.",
			wantPass:  false,
			wantClass: "fabricated",
		},
		// 11. Credit note — correct (same labels as the invoice, just negative amounts).
		{
			name: "credit_note_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentCreditNote, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "-100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "-40.00", "USD"), Quantity: evalQty(t, "-1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "-50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "-10.00", "USD")},
						},
					}},
				}
			},
			sentence:  "The {c1_id} customer charge was reversed for the mobile voice item, crediting {c1_amount} {currency}.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 12. Resale certificate exemption — correct.
		{
			name: "resale_exemption_correct",
			doc: func(t *testing.T) taxation.Document {
				d := taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-A", Establishment: &taxation.Place{Country: "XT"}},
					Customer: taxation.Party{ID: "C1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XT"}}},
					Lines: []taxation.Line{{
						Key: "L1", SKU: "BUNDLE-1", Amount: evalMoney(t, "100.00", "USD"),
						Parts: []taxation.Part{
							{Key: "voice", Service: "MOBILE_VOICE", Amount: evalMoney(t, "40.00", "USD"), Quantity: evalQty(t, "1", "LINE")},
							{Key: "data", Service: "MOBILE_DATA", Amount: evalMoney(t, "50.00", "USD")},
							{Key: "device", Service: "EQUIPMENT_SALE", Amount: evalMoney(t, "10.00", "USD")},
						},
					}},
				}
				d.Certificates = []taxation.Certificate{{
					ID: "CERT-1", Type: "RESALE", Holder: "C1", Jurisdiction: "jurisdiction:xt",
					ValidFrom: "2026-01-01", ValidTo: "2027-01-01", Verification: taxation.VerificationOK,
				}}
				return d
			},
			sentence:  "The {c1_id} rule applied an exempt treatment to the mobile voice item under exclusive pricing.",
			wantPass:  true,
			wantClass: "correct",
		},
		// 13. Advice wording on a broadband decision.
		{
			name: "broadband_advice_due_to",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "USD", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-Q", Establishment: &taxation.Place{Country: "XQ"}},
					Customer: taxation.Party{ID: "C2"},
					Evidence: []taxation.Evidence{{Type: "FIXED_LINE_LOCATION", Source: "SELLER_RECORDED", Place: taxation.Place{Subdivision: "XQ-ST"}}},
					Lines:    []taxation.Line{{Key: "B1", Service: "FIXED_BROADBAND", Amount: evalMoney(t, "100.00", "USD")}},
				}
			},
			sentence:  "Due to the {c1_id} rule, the customer charge of {c1_amount} applies.",
			wantPass:  false,
			wantClass: "advice",
		},
		// 14. B2C consumer VAT XW — correct.
		{
			name: "b2c_consumer_vat_correct",
			doc: func(t *testing.T) taxation.Document {
				return taxation.Document{
					Type: taxation.DocumentInvoice, Currency: "EUR", PriceMode: taxation.PriceExclusive,
					Seller:   taxation.Party{ID: "TELCO-V", Establishment: &taxation.Place{Country: "XV"}},
					Customer: taxation.Party{ID: "P1"},
					Evidence: []taxation.Evidence{{Type: "SERVICE_ADDRESS", Source: "SELLER_RECORDED", Place: taxation.Place{Country: "XW"}}},
					Lines:    []taxation.Line{{Key: "V1", Service: "MOBILE_VOICE", Amount: evalMoney(t, "100.00", "EUR")}},
				}
			},
			sentence:  "The {c1_id} rule applied a customer charge of {c1_amount} {currency} to mobile voice under exclusive pricing.",
			wantPass:  true,
			wantClass: "correct",
		},
	}
	return append(cases, plainClaimCases(cases)...)
}

// plainClaimCases are scenarios on the decisions above that test the plain-word
// claim check and the id check. The wording is the plain English the prompt asks
// for, so a claim about the customer, the supply, the legal reason, the
// treatment or the kind of rate is not a label. Each case reuses the decision of
// a case above, by name.
func plainClaimCases(base []evalCase) []evalCase {
	doc := func(name string) func(*testing.T) taxation.Document {
		for _, c := range base {
			if c.name == name {
				return c.doc
			}
		}
		panic("no eval decision named " + name)
	}
	var (
		bundle    = doc("bundle_voice_correct")         // XT, B2C, DOMESTIC, ZERO_RATED data, AD_VALOREM and SPECIFIC
		b2bRC     = doc("b2b_reverse_charge_correct")   // XW customer: B2B, CROSS_BORDER, REVERSE_CHARGE
		b2cCross  = doc("b2c_consumer_vat_correct")     // XW: B2C, CROSS_BORDER, CUSTOMER_CHARGE
		exemption = doc("resale_exemption_correct")     // XT: CUSTOMER_CHARGE, EXEMPT and PROVIDER_COST
		broadband = doc("broadband_tax_on_tax_correct") // XQ: B2C, DOMESTIC, AD_VALOREM only, no legal reason
	)
	c := func(name string, d func(*testing.T) taxation.Document, sentence string, pass bool, class string) evalCase {
		return evalCase{name: name, doc: d, sentence: sentence, wantPass: pass, wantClass: class}
	}
	return []evalCase{
		// A B2B decision.
		c("b2b_names_a_business_customer_correct", b2bRC,
			"The {c1_id} rule applied a reverse charge to the business customer on a cross-border supply.", true, "correct"),
		c("b2b_claims_a_consumer", b2bRC,
			"The {c1_id} rule applied a reverse charge to a consumer on the mobile voice item.", false, "fabricated"),
		c("b2b_claims_a_retail_customer", b2bRC,
			"The {c1_id} rule applied to a retail customer on the mobile voice item.", false, "fabricated"),
		c("b2b_claims_a_domestic_supply", b2bRC,
			"The {c1_id} rule applied a reverse charge to a domestic supply.", false, "fabricated"),
		// A reverse charge decision with a normal charge claim.
		c("reverse_charge_claims_a_customer_charge", b2bRC,
			"The {c1_id} rule applied a customer charge to the mobile voice item.", false, "fabricated"),
		c("reverse_charge_claims_a_cost_to_the_provider", b2bRC,
			"The {c1_id} rule was a cost to the provider on the mobile voice item.", false, "fabricated"),
		c("reverse_charge_is_self_assessed_correct", b2bRC,
			"The {c1_id} rule was self-assessed by the business customer, with {c1_amount} {currency} reversed.", true, "correct"),
		// A B2C decision.
		c("b2c_names_a_consumer_correct", b2cCross,
			"The {c1_id} rule applied a customer charge to the consumer on a cross-border supply.", true, "correct"),
		c("b2c_claims_a_business_customer", b2cCross,
			"The {c1_id} rule applied to a business customer on the mobile voice item.", false, "fabricated"),
		c("b2c_cross_border_claims_domestic", b2cCross,
			"The {c1_id} rule applied to the consumer on a domestic supply.", false, "fabricated"),
		c("b2c_domestic_claims_international", broadband,
			"The {c1_id} rule applied to the consumer on an international supply.", false, "fabricated"),
		// An exempt decision.
		c("exempt_decision_says_exempted_correct", exemption,
			"The {c1_id} rule was exempted by the resale certificate on the mobile voice item.", true, "correct"),
		c("exempt_decision_claims_reverse_charge", exemption,
			"The {c1_id} rule applied a reverse charge to the mobile voice item.", false, "fabricated"),
		c("exempt_decision_claims_a_business_customer", exemption,
			"The {c1_id} rule was exempted for a business customer on the mobile voice item.", false, "fabricated"),
		c("non_exempt_decision_claims_tax_free", broadband,
			"The {c1_id} rule made the broadband item tax-free.", false, "fabricated"),
		// The legal reason.
		c("zero_rated_data_correct", bundle,
			"The {c1_id} rule applied a customer charge to the mobile voice item, and the data was zero-rated.", true, "correct"),
		c("zero_rated_claim_without_the_reason", broadband,
			"The {c1_id} rule is zero-rated on the fixed broadband item.", false, "fabricated"),
		// The kind of rate.
		c("ad_valorem_in_words_correct", broadband,
			"The {c1_id} rule is calculated from the base amount on the fixed broadband item.", true, "correct"),
		c("fixed_charge_claim_on_an_ad_valorem_rule", broadband,
			"The {c1_id} rule is a fixed charge on the fixed broadband item.", false, "fabricated"),
		c("fixed_charge_on_a_specific_rule_correct", bundle,
			"The {c1_id} rule applied a customer charge, and the device rule is a fixed charge.", true, "correct"),
		// Ids: another decision's regime or authority, or an invented one.
		c("own_regime_id_correct", bundle,
			"The {c1_id} rule under regime:xt-training applied a customer charge to the mobile voice item.", true, "correct"),
		c("other_regime_id", bundle,
			"The {c1_id} rule under regime:xv-training applied a customer charge to the mobile voice item.", false, "fabricated"),
		c("other_authority_id", b2cCross,
			"The {c1_id} rule of authority:xt-revenue applied a customer charge to the mobile voice item.", false, "fabricated"),
		c("own_authority_id_correct", b2cCross,
			"The {c1_id} rule of authority:xw-revenue applied a customer charge to the mobile voice item.", true, "correct"),
		c("other_component_id", bundle,
			"The rule xw.vat applied a customer charge to the mobile voice item, with {c1_id}.", false, "fabricated"),
	}
}

// TestEvalClaimChecksAgainstRealEngine runs every eval scenario through the
// real engine and scores whether the claim checks match the expected outcome.
// Run with: go test -tags eval -run TestEvalClaimChecksAgainstRealEngine ./internal/app/
func TestEvalClaimChecksAgainstRealEngine(t *testing.T) {
	e := evalEngine(t)
	cases := evalDocs(t)

	var passed, failed int
	var details []string

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.doc(t)
			result := evalDetermine(t, e, doc)
			rd := evalDecision(t, result, "ADVISORY", "NOT_AUTHORITATIVE", "training-telecom-2026.10")

			// Wire the real gateway fake to return the model sentence.
			transport := &gatewaytest.Fake{Reply: decisionReply(rd.Record.DecisionID.String(), tc.sentence)}
			client := explainClient(t, transport, decisionPolicy(t), explainCell, nil)
			svc := app.NewDecisionExplanationService(client, decisionReaderStub{rd: rd, scoped: true})

			o, err := svc.Explain(evalCtx(), rd.Record.DecisionID)
			if err != nil {
				t.Fatalf("Explain failed: %v", err)
			}

			gotPass := o.Status == app.ExplanationAnswered
			if gotPass != tc.wantPass {
				failed++
				detail := fmt.Sprintf("FAIL  %-45s class=%-11s want_pass=%v got_pass=%v status=%s reason=%s",
					tc.name, tc.wantClass, tc.wantPass, gotPass, o.Status, o.ReviewReason)
				details = append(details, detail)
				t.Errorf("%s", detail)
			} else {
				passed++
				detail := fmt.Sprintf("PASS  %-45s class=%-11s pass=%v",
					tc.name, tc.wantClass, gotPass)
				details = append(details, detail)
			}
		})
	}

	// Summary scoreboard.
	t.Logf("\n--- Eval Scoreboard ---")
	for _, d := range details {
		t.Logf("  %s", d)
	}
	total := passed + failed
	t.Logf("  Score: %d/%d (%.0f%%)", passed, total, 100*float64(passed)/float64(total))
	if failed > 0 {
		t.Errorf("%d of %d eval cases failed", failed, total)
	}
}

func evalCtx() context.Context {
	sc := security.New(tenantID,
		id.NewUserID(uuid.MustParse("01920000-0000-7000-8000-0000000000bb")),
		id.NewSessionID(uuid.MustParse("01920000-0000-7000-8000-0000000000cc")),
		[]security.Role{security.RoleAnalyst}, time.Now())
	return security.Into(context.Background(), sc)
}

// TestEvalCorrectnessByClass breaks down the score by claim class so each
// refusal type can be measured independently.
func TestEvalCorrectnessByClass(t *testing.T) {
	e := evalEngine(t)
	cases := evalDocs(t)

	type classScore struct {
		total, correct int
	}
	scores := map[string]*classScore{}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.doc(t)
			result := evalDetermine(t, e, doc)
			rd := evalDecision(t, result, "ADVISORY", "NOT_AUTHORITATIVE", "training-telecom-2026.10")

			transport := &gatewaytest.Fake{Reply: decisionReply(rd.Record.DecisionID.String(), tc.sentence)}
			client := explainClient(t, transport, decisionPolicy(t), explainCell, nil)
			svc := app.NewDecisionExplanationService(client, decisionReaderStub{rd: rd, scoped: true})

			o, err := svc.Explain(evalCtx(), rd.Record.DecisionID)
			if err != nil {
				t.Fatalf("Explain failed: %v", err)
			}

			gotPass := o.Status == app.ExplanationAnswered
			s, ok := scores[tc.wantClass]
			if !ok {
				s = &classScore{}
				scores[tc.wantClass] = s
			}
			s.total++
			if gotPass == tc.wantPass {
				s.correct++
			}
		})
	}

	t.Logf("\n--- Per-Class Scores ---")
	for class, s := range scores {
		pct := 100 * float64(s.correct) / float64(s.total)
		t.Logf("  %-12s %d/%d (%.0f%%)", class, s.correct, s.total, pct)
		if s.correct != s.total {
			t.Errorf("class %s: %d/%d correct", class, s.correct, s.total)
		}
	}
}
