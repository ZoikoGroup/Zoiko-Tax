package ai

import "github.com/zoikogroup/zoikotax/backend/internal/domain/errs"

// The degraded-state reason codes: the AI plane could not contribute, through
// no refusal of governance's. port.ModelGateway promises the first three, and
// a caller acts on them — the work it was assisting goes to a person without
// a suggestion (ADR-0006 §2.4) — so they live here rather than in the adapter
// that raises them.
var (
	// ReasonGatewayNotConfigured is a cell with no Gateway transport wired.
	// CategoryUnsupported: it is a fact about this cell's coverage, not a
	// transient failure, and retrying will not change it.
	ReasonGatewayNotConfigured = errs.Register("AI_GATEWAY_NOT_CONFIGURED", errs.CategoryUnsupported,
		"lane-l",
		"AI assistance is not available in this region yet. Deterministic processing is unaffected.")

	// ReasonGatewayUnavailable is a deadline, an open circuit or a transport
	// failure. CategoryUnavailable: an advisory call has no side effect, so a
	// retry is safe. ADR-0006 §2.4 requires the caller to render it as a
	// degraded product state rather than as an error.
	ReasonGatewayUnavailable = errs.Register("AI_GATEWAY_UNAVAILABLE", errs.CategoryUnavailable,
		"lane-l",
		"AI assistance is temporarily unavailable. Deterministic processing is unaffected and the request may be retried.")

	// ReasonGatewayReplyUnevidenced is a reply that cannot say which model,
	// provider, prompt and AI train produced it. Such output is discarded:
	// ADR-0006 §2.7 makes the boundary an evidenced transfer, and an output
	// whose provenance is unknown cannot be evidenced.
	ReasonGatewayReplyUnevidenced = errs.Register("AI_GATEWAY_REPLY_UNEVIDENCED", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway returned a result without its provenance. The result was discarded.")

	// ReasonProposalNotAnOntologyNode is a classification proposal whose code
	// is not an `ontology:` identifier. The AI cannot name a node by any other
	// grammar, so the proposal is discarded rather than shown for review.
	ReasonProposalNotAnOntologyNode = errs.Register("AI_PROPOSAL_NOT_AN_ONTOLOGY_NODE", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway proposed a code that is not an ontology node. The proposal was discarded.")

	// ReasonProposalCodeNotApproved is a well-formed proposal whose code is not
	// on the approved ontology list at decision time: unlisted, expired or not
	// yet effective. It is the AI's answer being set aside for a person, not a
	// service failure, so it never counts toward the Gateway's circuit breaker.
	ReasonProposalCodeNotApproved = errs.Register("AI_PROPOSAL_CODE_NOT_APPROVED", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway proposed a code that is not approved at this time. The proposal was set aside for a person to review.")

	// The three explanation codes. They are fixed: the text a model wrote is
	// never put in a reason, and none of them counts toward the Gateway's
	// circuit breaker, because each is decided after the Gateway has answered.

	// ReasonExplanationAbstained is an explanation the Gateway set aside: the
	// model abstained or the Gateway's answer check did not pass it.
	ReasonExplanationAbstained = errs.Register("AI_EXPLANATION_ABSTAINED", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway set the explanation aside. A person should review the obligation.")

	// ReasonExplanationRefused is an explanation the Gateway refused to give
	// after taking the call.
	ReasonExplanationRefused = errs.Register("AI_EXPLANATION_REFUSED", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway declined to explain this obligation. A person should review it.")

	// ReasonExplanationReplyUnusable is a reply that cannot be used: no known
	// status, no usable citation, a citation to a row that was not sent, or no
	// text. The reply is discarded rather than guessed at.
	ReasonExplanationReplyUnusable = errs.Register("AI_EXPLANATION_REPLY_UNUSABLE", errs.CategoryInternal,
		"lane-l",
		"The AI Gateway's answer could not be used. The explanation was discarded.")

	// ReasonExplanationNotSupported is a decision this explainer does not
	// explain: one with no location-aware document, or one with too many
	// components to send. Nothing is sent to the AI plane for it; the person
	// reads the engine's own figures.
	ReasonExplanationNotSupported = errs.Register("AI_EXPLANATION_NOT_SUPPORTED", errs.CategoryInternal,
		"lane-l",
		"This decision cannot be explained by the AI. A person should read the engine's result.")

	// ReasonExplanationShapeUnanswered is a decision the background explainer
	// did not send: the model's answers for decisions with the same rules,
	// under the same prompt, could not be used, and asking again would only
	// cost another call. A person may still ask.
	ReasonExplanationShapeUnanswered = errs.Register("AI_EXPLANATION_SHAPE_UNANSWERED", errs.CategoryInternal,
		"lane-l",
		"The AI could not give a usable explanation for decisions with these rules, so it was not asked again. A person can still ask.")
)
