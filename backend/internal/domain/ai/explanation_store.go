package ai

import (
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
)

// ExplanationTemplate is a model's explanation of one rule shape, held so
// that the next decision with the same shape is explained without a model
// call.
//
// A decision's explanation input is its P0 labels and the names of the
// placeholders it offers, never a figure. Two decisions whose labels and
// placeholder names agree send the model the same request but for the
// decision id, so one checked answer serves both: the figures are filled in
// from each decision's own stored strings when it is read, never from the
// decision that first produced the text. The text therefore holds labels and
// placeholders only (P0), and is re-checked against the decision it explains
// every time it is filled.
//
// Templates are tenant-scoped (ZTAX-SEC-REQ-0029), and the shape includes the
// content bundle, so new content gets new text (by analogy with
// ZTAX-CLS-REQ-0112).
type ExplanationTemplate struct {
	UseCase AiUseCase
	// ShapeDigest is the canonical digest of the explanation input with the
	// decision id left out.
	ShapeDigest string
	BundleID    string
	// Text is the model's answer as checked, with its placeholders unfilled.
	Text             string
	ValidatorVersion string
	// Provenance is the call that wrote Text.
	Provenance Provenance
	// PromptKey names the prompt in force when Text was written: the AI
	// train and a fingerprint of the prompt's id, version and text. It is
	// part of the shape, and kept here so the record says which prompt.
	PromptKey      string
	SourceDecision id.DecisionID
	RecordedAt     time.Time
}

// ExplanationSource says where a decision's explanation came from.
type ExplanationSource string

// The sources.
const (
	// ExplanationFromModel is an answer the model wrote for this decision.
	ExplanationFromModel ExplanationSource = "MODEL"
	// ExplanationFromTemplate is a held template filled for this decision,
	// with no model call.
	ExplanationFromTemplate ExplanationSource = "TEMPLATE"
	// ExplanationFromNone is an outcome reached with no text at all: a
	// decision the explainer does not support, or an answer it could not use.
	ExplanationFromNone ExplanationSource = "NONE"
)

// StoredExplanation is one recorded attempt to explain a decision. It is
// kept apart from the decision (ZTAX-DOM-REQ-0045): nothing in it is written
// into the decision's row or its sealed result, and it holds no figure.
type StoredExplanation struct {
	DecisionID id.DecisionID
	UseCase    AiUseCase
	// Attempt numbers a decision's attempts from 1; the highest is current.
	Attempt int
	// Status is ANSWERED, ABSTAINED or REVIEW_REQUIRED.
	Status       string
	ReviewReason errs.ReasonCode
	Source       ExplanationSource
	// ShapeDigest names the template an ANSWERED attempt is filled from.
	ShapeDigest string
	// RequestShape is the shape of the request, whatever came of it; empty
	// for a decision that could not be sent at all.
	RequestShape string
	RecordedAt   time.Time
	// Template is the template ShapeDigest names, read with the attempt.
	Template *ExplanationTemplate
}

// PendingExplanation is a committed decision with no recorded explanation.
type PendingExplanation struct {
	Tenant   id.TenantID
	Decision id.DecisionID
}
