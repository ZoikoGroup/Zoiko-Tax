package app

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/evidence"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// chainRepo answers ByID from a fixed lineage; nothing else is called.
type chainRepo struct {
	port.DecisionRepository
	byID map[id.DecisionID]evidence.Record
}

func (r chainRepo) ByID(_ context.Context, d id.DecisionID) (evidence.Record, error) {
	rec, ok := r.byID[d]
	if !ok {
		return evidence.Record{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "no such decision")
	}
	return rec, nil
}

// lineage builds decisions oldest first, each superseding the one before.
func lineage(outcomes ...evidence.Outcome) (chainRepo, []evidence.Record) {
	repo := chainRepo{byID: map[id.DecisionID]evidence.Record{}}
	var recs []evidence.Record
	var prev *id.DecisionID
	for _, o := range outcomes {
		did := id.NewDecisionID(uuid.Must(uuid.NewV7()))
		rec := evidence.Record{DecisionID: did, Supersedes: prev, Outcome: o}
		repo.byID[did] = rec
		recs = append(recs, rec)
		prev = &did
	}
	return repo, recs
}

// ZTAX-CTO-REQ-REVIEW-001 §05: a refusal applies no fiscal effect, so a
// correction of a refusal withdraws what the last decision that did apply
// something applied — not the refusal's nothing, which would leave the
// original's contributions and postings counted twice.
func TestEffectivePriorSkipsRefusalsInTheLineage(t *testing.T) {
	adv, rev, uns := evidence.OutcomeAdvisory, evidence.OutcomeReviewRequired, evidence.OutcomeUnsupported
	cases := []struct {
		name     string
		outcomes []evidence.Outcome
		want     int // index into the lineage, or -1 for none
	}{
		{"a computed prior is itself", []evidence.Outcome{adv}, 0},
		{"a refused correction reaches back to the original", []evidence.Outcome{adv, rev}, 0},
		{"through several refusals", []evidence.Outcome{adv, rev, uns}, 0},
		{"to the latest computed decision, not the first", []evidence.Outcome{adv, adv, rev}, 1},
		{"a lineage of refusals applied nothing", []evidence.Outcome{rev, uns}, -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, recs := lineage(tc.outcomes...)
			s := &DeterminationService{decisions: repo}
			last := recs[len(recs)-1]
			got, err := s.effectivePrior(context.Background(), &last)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want < 0 && got != nil:
				t.Fatalf("got %s, want none", got.DecisionID)
			case tc.want >= 0 && (got == nil || got.DecisionID != recs[tc.want].DecisionID):
				t.Fatalf("got %v, want %s", got, recs[tc.want].DecisionID)
			}
		})
	}
}

func TestEffectivePriorOfNoPriorIsNone(t *testing.T) {
	s := &DeterminationService{decisions: chainRepo{}}
	got, err := s.effectivePrior(context.Background(), nil)
	if err != nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}
