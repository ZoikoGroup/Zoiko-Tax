package app

import (
	"context"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/ai"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// ExplanationWorker explains committed decisions in the background, so a
// person opening a decision finds its explanation already there.
//
// It is apart from the commit path on purpose: quote and commit hold no
// gateway and make no AI call (ZTAX-AIGOV-REQ-0085, the C0 hot-path NFR), and
// a decision is committed whether or not it is ever explained. The worker reads
// what was committed and explains it after the fact, as the tenant's system
// actor, through the same governed service a person's request uses.
//
// Its cost is bounded (ZTAX-AIGOV-REQ-0066). Each pass makes at most
// MaxModelCalls model calls; a decision whose rule shape already has a
// checked template costs none. A pass ends at the first sign that the AI
// plane is unavailable, and the decisions it did not reach wait for the next.
type ExplanationWorker struct {
	explainer *DecisionExplanationService
	store     port.ExplanationRepository
	clock     clock.Clock
	cfg       ExplanationWorkerConfig
}

// ExplanationWorkerConfig bounds the worker.
type ExplanationWorkerConfig struct {
	// Lookback is how far back a pass looks for unexplained decisions, so
	// switching the worker on does not explain the cell's whole history.
	Lookback time.Duration
	// Batch is the most decisions one pass reads.
	Batch int
	// MaxModelCalls is the most model calls one pass makes; 5 when unset.
	MaxModelCalls int
}

// ExplanationPass is what one pass did.
type ExplanationPass struct {
	Seen, ModelCalls, FromTemplate, Unsupported, HeldBack, Failed int
	// Stopped is set when the pass ended early: the budget was spent or the
	// AI plane could not be reached.
	Stopped string
}

// NewExplanationWorker wires the worker. The explainer must have a store:
// without one nothing is recorded, and every pass would explain the same
// decisions again.
func NewExplanationWorker(explainer *DecisionExplanationService, store port.ExplanationRepository, clk clock.Clock, cfg ExplanationWorkerConfig) *ExplanationWorker {
	if cfg.Batch <= 0 {
		cfg.Batch = 20
	}
	if cfg.MaxModelCalls <= 0 {
		cfg.MaxModelCalls = 5
	}
	return &ExplanationWorker{explainer: explainer, store: store, clock: clk, cfg: cfg}
}

// Work runs one pass.
func (w *ExplanationWorker) Work(ctx context.Context) (ExplanationPass, error) {
	var p ExplanationPass
	var last error
	pending, err := w.store.Unexplained(ctx, w.clock.Now().UTC().Add(-w.cfg.Lookback), w.cfg.Batch)
	if err != nil {
		return p, err
	}
	for _, d := range pending {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		if p.ModelCalls >= w.cfg.MaxModelCalls {
			p.Stopped = "model call budget for this pass spent"
			return p, nil
		}
		p.Seen++
		o, err := w.explainer.Explain(security.Into(ctx, security.System(d.Tenant)), d.Decision)
		if err != nil {
			// A governance refusal (the use case suspended, the kill switch
			// engaged) is not this decision's fault, and every decision after
			// it would meet the same answer. Stop, and try next pass.
			p.Failed++
			if errs.CategoryOf(err) == errs.CategoryPolicy {
				p.Stopped = "the AI plane refused the use case: " + string(errs.ReasonOf(err))
				return p, nil
			}
			// This decision's own problem: the rest of the pass goes on, and
			// the error is reported once the pass ends.
			last = err
			continue
		}
		switch o.Source {
		case ai.ExplanationFromModel:
			p.ModelCalls++
		case ai.ExplanationFromTemplate:
			p.FromTemplate++
		default:
			switch o.ReviewReason {
			case ai.ReasonExplanationNotSupported:
				p.Unsupported++
			case ai.ReasonExplanationShapeUnanswered:
				p.HeldBack++
			}
		}
		if o.Source == ai.ExplanationFromNone && isUnreachable(o.ReviewReason) {
			p.Stopped = "the AI plane is unavailable: " + string(o.ReviewReason)
			return p, nil
		}
	}
	return p, last
}

func isUnreachable(r errs.ReasonCode) bool {
	for _, u := range reviewWithoutAI {
		if r == u {
			return true
		}
	}
	return false
}
