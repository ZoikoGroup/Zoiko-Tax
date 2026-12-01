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
