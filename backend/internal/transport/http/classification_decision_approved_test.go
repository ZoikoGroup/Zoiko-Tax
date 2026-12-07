package http

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/classification"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
)

const approvedOnlyList = `{"list_version":"t","approved":[{"code":"ontology:telecom/voice/mobile","effective_from":"2024-01-01"}]}`

func newApprovedDecisionRig(t *testing.T) *decisionRig {
	t.Helper()
	list, err := app.ParseApprovedList([]byte(approvedOnlyList))
	if err != nil {
		t.Fatal(err)
	}
	rig := newDecisionRig(t, false)
	rt := NewRouter(nil, nil, nil, nil, slog.New(slog.NewTextHandler(rig.logs, nil)), idgen.V7{})
	rt.Cell = testCell
	rt.ClassificationDecisions = app.NewClassificationDecisionService(&decisionStore{rows: map[string]classification.ReviewDecision{}},
		quietAudit{}, noTxManager{}, clock.Fixed{Instant: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)}, &idgen.Sequential{}).
		WithApprovedCodes(list)
	rig.h = rt.Handler()
	return rig
}

// The detail of the approved-list refusal. The screen tells it apart from a format
// error on the same field by this exact text (frontend aiLabel.ts,
// APPROVED_LIST_REFUSAL_DETAIL), and the contract's codeNotApproved example shows
// it, so a change here must change those.
const approvedListRefusalDetail = "The code is not on the approved ontology list at this time."

// An unapproved code is a 400 with INVALID_VALUE naming the code field that was
// relied on: proposedCode for an ACCEPT, modifiedCode for a MODIFY. The code,
// reason and note are not echoed.
func TestAnUnapprovedCodeInADecisionIs400InvalidValueNamingTheFieldAndEchoesNothing(t *testing.T) {
	const unapproved = "ontology:telecom/data/mobile"
	for name, c := range map[string]struct{ body, field string }{
		"ACCEPT": {strings.Replace(decisionBody(""), "ontology:telecom/voice/mobile", unapproved, 1), "proposedCode"},
		"MODIFY": {strings.Replace(decisionBody(`,"modifiedCode":"`+unapproved+`"`), `"action":"ACCEPT"`, `"action":"MODIFY"`, 1), "modifiedCode"},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newApprovedDecisionRig(t)
			rec := rig.do(http.MethodPost, decisionPath, c.body, testClassificationContext(security.RoleOperator))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			p := decode(t, rec)
			if got := p["ztx_reason_code"]; got != "INVALID_VALUE" {
				t.Fatalf("reason code = %v, want INVALID_VALUE", got)
			}
			if got := p["ztx_field"]; got != c.field {
				t.Fatalf("ztx_field = %v, want %s", got, c.field)
			}
			if got := p["detail"]; got != approvedListRefusalDetail {
				t.Fatalf("detail = %v, want %q", got, approvedListRefusalDetail)
			}
			if got := p["status"]; got != float64(http.StatusBadRequest) {
				t.Fatalf("problem status = %v, want 400", got)
			}
			for _, bad := range []string{"data/mobile", markerReason, markerNote} {
				if strings.Contains(rec.Body.String(), bad) {
					t.Errorf("the response echoed %q: %s", bad, rec.Body.String())
				}
			}
			// Nothing was recorded, so the same proposal can still be decided with an approved code.
			ok := rig.do(http.MethodPost, decisionPath, decisionBody(""), testClassificationContext(security.RoleOperator))
			if ok.Code != http.StatusCreated {
				t.Fatalf("approved status = %d, want 201; body=%s", ok.Code, ok.Body.String())
			}
		})
	}
}
