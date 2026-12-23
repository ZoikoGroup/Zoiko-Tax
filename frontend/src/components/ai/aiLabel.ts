/**
 * The label shown beside every AI-written explanation. One text, shared by the
 * Reports demo panel and the Obligations panel, so neither screen has to import
 * the other. It talks about an explanation, the register and cited rows, so it
 * belongs to explanations only: a suggestion has its own label below.
 */
export const AI_LABEL =
  'AI-generated explanation. General information, not tax advice or an authoritative determination. ' +
  'The figures come from the deterministic register. ' +
  'The wording can be wrong: check it against the cited rows.'

/**
 * The label shown with an AI suggestion that a person is asked to review, such
 * as a proposed classification. It says nothing about a register or cited rows,
 * because a suggestion has neither.
 */
export const AI_SUGGESTION_LABEL =
  'AI-generated suggestion. General information, not tax advice or an authoritative determination. ' +
  'It can be wrong: a person must review it before anything relies on it.'

/**
 * Two plain lines shown under an AI explanation of an obligation row, only when
 * an explanation is shown. What the call sends is the row's fields that carry no
 * amount (backend app/obligation_explanation.go), and nothing in it looks up a
 * tax rule.
 */
export const AI_EXPLAIN_SOURCE_LINE =
  'Based only on the fields of this row. No tax rule or regulation was consulted, and the assessed amount was not used.'
export const AI_EXPLAIN_ESCALATION_LINE =
  'If this looks wrong or you are unsure, do not rely on it. Ask a colleague who handles this filing.'

/** The same for a proposed classification, shown only on a proposed result. */
export const AI_SUGGEST_SOURCE_LINE =
  'Based only on the subject reference and description you entered. No tax rule or regulation was consulted.'
export const AI_SUGGEST_ESCALATION_LINE = 'If you are unsure, record Escalate with a reason.'

/**
 * Shown beside AI provenance that a person typed in. The service keeps what it
 * is given and does not check it against a call to the AI Gateway.
 */
export const AI_ENTERED_BY_HAND = 'Entered by hand. Not checked against an AI call.'

/** The help under the reviewer's own code when modifying a proposal. */
export const AI_MODIFY_CODE_HELP =
  'A code in ontology format, e.g. ontology:telecom/voice/mobile. ' +
  'If the service has an approved list, a code that is not on it is refused and nothing is saved.'

/**
 * The service's fixed detail for a decision whose code is not on the approved list
 * (backend app/classification_decision.go, checkApproved, and the contract's
 * codeNotApproved example). A format error on the same field has other text, so
 * this is what tells the two apart. A Go test pins the server's side of it.
 */
export const APPROVED_LIST_REFUSAL_DETAIL = 'The code is not on the approved ontology list at this time.'

/** Read out by the status region on the Intelligence page, and not shown. */
export const AI_PROPOSAL_READY_LINE = 'A proposal is ready for your review.'
export const AI_DECISION_SAVED_LINE = 'Decision saved.'

/** What a proposal card says when the answer came back without its provenance. */
export const AI_NO_USABLE_PROPOSAL = 'No usable proposal came back. Describe the item again, or classify it yourself.'

/** The one name of the classification screen: the page title, both menu entries and the Home card. */
export const AI_ASSISTANT_NAME = 'Classification Assistant'

/** Said of a decision read back after a 409 when it cannot be shown to be the signed-in person's. */
export const AI_DECIDED_BY_OTHER = 'Decided by another person'

/** Shown in place of the Decided time when the service's value is missing or not a time. */
export const AI_TIME_NOT_AVAILABLE = 'Time not available'

/**
 * The heading and line above the engine's own figures on a decision. They say what
 * the figures are, so a person can tell them from an AI explanation beneath them.
 */
export const EXACT_RESULT_HEADING = 'Exact result from the engine'
export const EXACT_RESULT_LINE = 'These figures come from the deterministic engine and do not use AI.'
export const RULES_APPLIED_HEADING = 'Rules applied'

/**
 * The lines on a decision's explanation. The model saw only the names of the
 * rules, so the source line says that, and "flag as wrong" is a sentence, not a
 * control: there is no route to flag it to.
 */
export const DECISION_EXPLAIN_SOURCE_LINE =
  'Based only on the names of the rules in this decision. No tax rule or regulation was consulted, and the AI was not shown any figure.'
export const DECISION_EXPLAIN_ESCALATION_LINE = 'Think this is wrong? Raise it with your reviewer.'
export const DECISION_WORDING_HEADING = 'In words (AI)'
/** The one line under the wording: what it is, and where the figures on the card come from. */
export const DECISION_WORDING_LINE = 'AI-written wording, not tax advice. Figures come from the engine.'
export const DECISION_MORE_DETAILS = 'More details'
/** The Why section: facts the engine recorded about the decision, said apart from the AI's wording. */
export const DECISION_WHY_HEADING = 'Why (from the engine)'
export const DECISION_WHY_LINE =
  'Recorded by the engine, not AI wording. A reason is given only where the engine recorded one.'
export const DECISION_EXACT_NOTE =
  'The figures in the sentence were filled in by the service from the stored decision. The AI did not write them.'
/** Said instead of DECISION_EXACT_NOTE when the sentence holds no figure at all. */
export const DECISION_EXACT_NOTE_NO_FIGURE =
  'No value was filled into this sentence by the service.'
