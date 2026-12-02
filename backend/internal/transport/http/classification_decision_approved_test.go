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

// An unapproved code is a 400 with INVALID_VALUE, which is what the screen's
// "check the fields" sentence says. The code, reason and note are not echoed.
func TestAnUnapprovedCodeInADecisionIs400InvalidValueAndEchoesNothing(t *testing.T) {
	rig := newApprovedDecisionRig(t)
	body := strings.Replace(decisionBody(""), "ontology:telecom/voice/mobile", "ontology:telecom/data/mobile", 1)
	rec := rig.do(http.MethodPost, decisionPath, body, testClassificationContext(security.RoleOperator))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if got := decode(t, rec)["ztx_reason_code"]; got != "INVALID_VALUE" {
		t.Fatalf("reason code = %v, want INVALID_VALUE", got)
	}
	for _, bad := range []string{"data/mobile", markerReason, markerNote} {
		if strings.Contains(rec.Body.String(), bad) {
			t.Errorf("the response echoed %q: %s", bad, rec.Body.String())
		}
	}
	ok := rig.do(http.MethodPost, decisionPath, decisionBody(""), testClassificationContext(security.RoleOperator))
	if ok.Code != http.StatusCreated {
		t.Fatalf("approved status = %d, want 201; body=%s", ok.Code, ok.Body.String())
	}
}
