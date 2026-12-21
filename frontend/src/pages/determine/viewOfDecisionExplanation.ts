/**
 * How asking the AI to explain one committed decision ends, in plain words.
 * Pure: no React, no I/O.
 *
 * It reuses the obligation view for the shared endings (answered only when whole
 * and citing the decision asked about, abstained, unreachable, refused, role
 * refused) and rewrites the words that name an obligation or a row. The one
 * ending the decision has of its own is a decision the service cannot explain.
 * Nothing the service sent is shown as it came; the sentence is returned only
 * for an ANSWERED reply, and the service has already filled its figures.
 */
import { DECISION_EXACT_NOTE, DECISION_EXACT_NOTE_NO_FIGURE } from '../../components/ai/aiLabel'
import { viewOfExplanation, type ExplanationEnding, type ExplanationView } from '../obligations/viewOfExplanation'

const READ = 'A person should read the decision.'

const WORDS: readonly (readonly [string, string])[] = [
  ['This obligation was not found', 'This decision was not found'],
  ['This obligation could not be found. Refresh the list and try again.', 'This decision could not be found. Look it up again.'],
  ['The AI explained this row', 'The AI explained this decision'],
  ['Read it against the row. The figures come from the register, not from the AI.',
    'Read it against the exact result above. The AI did not write any figure.'],
  ['Refresh the list and try again.', 'Look it up again and try again.'],
  ['A person should read the row.', READ],
  ['a person should read the row.', 'a person should read the decision.'],
  ['close this and read the row.', 'close this and read the decision.'],
  ['or a person should read the row.', 'or a person should read the decision.'],
  ['An AI explanation is not available for this item yet.', 'An AI explanation is not available for this decision yet.'],
]

const REVIEW_TO_REVIEWER =
  'Only an operator or an analyst can ask for an explanation. Ask one of them, or raise it with your reviewer.'

const reword = (text: string): string => WORDS.reduce((t, [from, to]) => t.split(from).join(to), text)

const isRecord = (v: unknown): v is Readonly<Record<string, unknown>> => typeof v === 'object' && v !== null

export function viewOfDecisionExplanation(result: ExplanationEnding, elapsedMs: number, decisionId?: string): ExplanationView {
  const base = viewOfExplanation(result, elapsedMs, decisionId)
  if (base.state === 'answered') return { ...base, headline: reword(base.headline), sentence: reword(base.sentence) }
  const reply = result.kind === 'reply' && isRecord(result.reply) ? result.reply : null
  if (reply !== null && reply.status === 'REVIEW_REQUIRED' && reply.reviewReason === 'AI_EXPLANATION_NOT_SUPPORTED') {
    return {
      ...base, headline: 'This decision cannot be explained here',
      sentence: 'There is no result on this decision for the AI to name rules from. ' + READ, retry: false,
    }
  }
  const sentence = base.sentence.startsWith('Only an operator or an analyst') ? REVIEW_TO_REVIEWER : reword(base.sentence)
  return { ...base, headline: reword(base.headline), sentence }
}

/**
 * True when the answered sentence holds a figure. The service refuses any digit the
 * model wrote outside a placeholder and fills each placeholder from the stored
 * decision, so a digit in the sentence you are shown is a figure the service filled in.
 * Any Unicode number counts, as it does for the service's own check.
 */
export const sentenceHasFigure = (sentence: string): boolean => /\p{N}/u.test(sentence)

/** The note under "Exact (engine)": it speaks of filled-in figures only when the sentence has one. */
export const exactNoteFor = (sentence: string): string =>
  sentenceHasFigure(sentence) ? DECISION_EXACT_NOTE : DECISION_EXACT_NOTE_NO_FIGURE

/** The line shown where the wait would be, for an explanation the cell already held. */
export const HELD_EXPLANATION_LINE = 'Explained earlier · no new AI call'

/**
 * The view of an explanation the cell already holds, read when the decision is opened
 * (`GET /v1/decisions/{decisionId}/explanation`, which never calls the AI). Only an
 * answered explanation is shown unasked: anything else gives null, and the person
 * keeps the button, which asks the AI again.
 */
export function viewOfHeldExplanation(reply: unknown, decisionId: string): ExplanationView | null {
  const v = viewOfDecisionExplanation({ kind: 'reply', reply }, 0, decisionId)
  if (v.state !== 'answered' || v.explanation === null) return null
  return { ...v, elapsed: HELD_EXPLANATION_LINE }
}
