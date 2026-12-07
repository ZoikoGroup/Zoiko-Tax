package app_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/classification"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

// The list of classification_approved_test.go approves voice/mobile from 2024,
// and edge/window only in March 2025. data/mobile is not on it at all.
const (
	approvedCode   = "ontology:telecom/voice/mobile"
	unapprovedCode = "ontology:telecom/data/mobile"
	windowCode     = "ontology:telecom/edge/window"
)

var decisionAt = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

func newApprovedDecisionHarness(t *testing.T, at time.Time) *decisionHarness {
	t.Helper()
	h := &decisionHarness{store: newMemReviewDecisions(), audit: &memAudit{}}
	clk := &settableClock{t: at}
	h.svc = app.NewClassificationDecisionService(h.store, h.audit, noTx{}, clk, &idgen.Sequential{}).
		WithApprovedCodes(approvedList(t))
	return h
}

func decisionFor(action classification.Action, proposed, modified string) app.DecisionInput {
	in := validDecision(action)
	in.ProposedCode, in.ModifiedCode = proposed, modified
	return in
}

func assertRefusedAndNothingWritten(t *testing.T, h *decisionHarness, err error) {
	t.Helper()
	if errs.CategoryOf(err) != errs.CategoryValidation || errs.ReasonOf(err) != errs.ReasonInvalidValue {
		t.Fatalf("err = %v, want a validation INVALID_VALUE refusal", err)
	}
	if len(h.store.rows) != 0 || len(h.audit.recs) != 0 {
		t.Fatal("a refused decision left a trace")
	}
}

func TestAcceptWithAnUnapprovedProposedCodeIsRefusedAndNothingIsWritten(t *testing.T) {
	h := newApprovedDecisionHarness(t, decisionAt)
	_, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionAccept, unapprovedCode, ""))
	assertRefusedAndNothingWritten(t, h, err)
}

func TestModifyWithAnUnapprovedModifiedCodeIsRefusedAndNothingIsWritten(t *testing.T) {
	h := newApprovedDecisionHarness(t, decisionAt)
	_, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionModify, approvedCode, unapprovedCode))
	assertRefusedAndNothingWritten(t, h, err)
}

// A MODIFY relies on the modified code, so an unapproved proposed code does not matter.
func TestModifyWithAnApprovedModifiedCodeSucceedsWhateverWasProposed(t *testing.T) {
	h := newApprovedDecisionHarness(t, decisionAt)
	d, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionModify, unapprovedCode, approvedCode))
	if err != nil || d.ModifiedCode != approvedCode || d.ProposedCode != unapprovedCode {
		t.Fatalf("d = %+v, err = %v", d, err)
	}
	if len(h.store.rows) != 1 || len(h.audit.recs) != 1 {
		t.Fatalf("rows = %d, audit = %d, want 1 and 1", len(h.store.rows), len(h.audit.recs))
	}
}

func TestRejectAndEscalateAreNotCheckedAgainstTheList(t *testing.T) {
	for _, a := range []classification.Action{classification.ActionReject, classification.ActionEscalate} {
		t.Run(string(a), func(t *testing.T) {
			h := newApprovedDecisionHarness(t, decisionAt)
			if _, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(a, unapprovedCode, "")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWithNoListEveryActionSucceedsWithAnyCode(t *testing.T) {
	for _, a := range []classification.Action{classification.ActionAccept, classification.ActionReject, classification.ActionModify, classification.ActionEscalate} {
		t.Run(string(a), func(t *testing.T) {
			h := newDecisionHarness() // no list
			mod := ""
			if a == classification.ActionModify {
				mod = "ontology:telecom/never/listed"
			}
			if _, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(a, unapprovedCode, mod)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestACodeOutsideItsWindowAtDecisionTimeIsRefusedAndInsideItIsNot(t *testing.T) {
	for name, c := range map[string]struct {
		at      time.Time
		refused bool
	}{
		"before the window": {time.Date(2025, 2, 28, 12, 0, 0, 0, time.UTC), true},
		"first day":         {time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), false},
		"inside":            {time.Date(2025, 3, 15, 12, 0, 0, 0, time.UTC), false},
		"last day":          {time.Date(2025, 3, 31, 23, 0, 0, 0, time.UTC), false},
		"after the window":  {time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC), true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newApprovedDecisionHarness(t, c.at)
			_, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionAccept, windowCode, ""))
			if c.refused {
				assertRefusedAndNothingWritten(t, h, err)
			} else if err != nil {
				t.Fatalf("err = %v, want it recorded", err)
			}
		})
	}
}

func TestTheApprovedListRefusalNamesNoCodeReasonOrNote(t *testing.T) {
	h := newApprovedDecisionHarness(t, decisionAt)
	in := decisionFor(classification.ActionAccept, unapprovedCode, "")
	in.Reason, in.Note = "marker-reason-text", "marker-note-text"
	_, err := h.svc.Record(asReviewer(security.RoleOperator), in)
	assertRefusedAndNothingWritten(t, h, err)
	for _, bad := range []string{"marker-", "data/mobile", "ontology:"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal holds %q: %v", bad, err)
		}
	}
	_, err = h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionModify, approvedCode, unapprovedCode))
	if err == nil || strings.Contains(err.Error(), "data/mobile") {
		t.Fatalf("err = %v", err)
	}
}

// The refusal names the field the decision relied on, which the contract's
// ztx_field and the screen's wording follow.
func TestTheApprovedListRefusalNamesTheFieldRelied(t *testing.T) {
	for name, c := range map[string]struct {
		in    app.DecisionInput
		field string
	}{
		"ACCEPT": {decisionFor(classification.ActionAccept, unapprovedCode, ""), "proposedCode"},
		"MODIFY": {decisionFor(classification.ActionModify, approvedCode, unapprovedCode), "modifiedCode"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newApprovedDecisionHarness(t, decisionAt)
			_, err := h.svc.Record(asReviewer(security.RoleOperator), c.in)
			var e *errs.Error
			if !errors.As(err, &e) || e.Field != c.field {
				t.Fatalf("err = %v, want a refusal naming %s", err, c.field)
			}
			if e.Detail != "The code is not on the approved ontology list at this time." {
				t.Errorf("detail = %q", e.Detail)
			}
		})
	}
}

// A refused decision writes nothing, so it does not use up the proposal.
func TestARefusedDecisionDoesNotUseUpTheProposal(t *testing.T) {
	h := newApprovedDecisionHarness(t, decisionAt)
	if _, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionAccept, unapprovedCode, "")); err == nil {
		t.Fatal("want a refusal")
	}
	if _, err := h.svc.Record(asReviewer(security.RoleOperator), decisionFor(classification.ActionAccept, approvedCode, "")); err != nil {
		t.Fatalf("a second try with an approved code: %v", err)
	}
}
