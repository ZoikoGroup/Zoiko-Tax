/**
 * How saving a reviewer's decision ends, in plain words. Pure: no React, no I/O.
 *
 * Only a saved reply (201) or a 409 (a decision is already on record) counts as
 * saved. Every other ending is a failure with its own sentence. No sentence
 * here ever contains the reason or note a person typed, or any error text.
 */
import { APPROVED_LIST_REFUSAL_DETAIL } from './aiLabel'

export type DecisionEnding =
  | { readonly ok: true }
  | { readonly ok: false; readonly error: unknown }

export interface DecisionView {
  readonly state: 'saved' | 'already' | 'failed'
  /** True for 'saved' and 'already': a decision is on record. */
  readonly onRecord: boolean
  /** True when the form must stay closed and no button is shown: a decision exists. */
  readonly locked: boolean
  readonly headline: string
  readonly sentence: string
}

const SAVE_UNSURE = 'The service could not be reached or failed. It may not have been saved. If you try again and it says a decision is already on record, it was.'

function statusOf(error: unknown): number | null {
  if (typeof error === 'object' && error !== null && 'status' in error) {
    const status = error.status
    return typeof status === 'number' ? status : null
  }
  return null
}

/**
 * The service answers 400 INVALID_VALUE naming the code field when a code is not
 * on the approved list. The same reason and field also come back for a code that
 * fails the format check on the server, so the field alone does not say which it
 * is: the approved-list refusal is the one whose detail is the service's fixed
 * approved-list text. Any other answer keeps the generic sentence. The sentence
 * never holds the code, the reason or the note.
 */
export const DECISION_NOT_APPROVED_SENTENCE =
  'That code is not on the approved list. Choose an approved code, or record Reject or Escalate. Nothing was saved.'

function codeNotApproved(error: unknown): boolean {
  if (typeof error !== 'object' || error === null) return false
  const reason = 'reasonCode' in error ? error.reasonCode : undefined
  const field = 'field' in error ? error.field : undefined
  const detail = 'message' in error ? error.message : undefined
  return reason === 'INVALID_VALUE' && (field === 'proposedCode' || field === 'modifiedCode') && detail === APPROVED_LIST_REFUSAL_DETAIL
}

const failed = (headline: string, sentence: string, nothingSaved = true): DecisionView => ({
  state: 'failed', onRecord: false, locked: false, headline, sentence: nothingSaved ? `${sentence} Nothing was saved.` : sentence,
})

export function viewOfDecision(ending: DecisionEnding): DecisionView {
  if (ending.ok) {
    return {
      state: 'saved', onRecord: true, locked: true,
      headline: 'Decision saved',
      sentence: 'Your decision was saved with who decided and when. It cannot be changed here.',
    }
  }
  switch (statusOf(ending.error)) {
    case 409:
      return {
        state: 'already', onRecord: true, locked: true,
        headline: 'A decision is already on record',
        sentence: 'A decision for this proposal is already on record. It cannot be changed here.',
      }
    case 400:
      if (codeNotApproved(ending.error)) {
        return failed('The decision was not accepted', DECISION_NOT_APPROVED_SENTENCE, false)
      }
      return failed('The decision was not accepted', 'Check the fields and try again.')
    case 401:
      return failed('Your session has ended', 'Sign in again.')
    case 403:
      return failed('You are not allowed to record a decision', 'Ask an operator or an analyst.')
    case 503:
      return failed('Saving is not available here', 'Saving decisions is not available in this cell.')
    default:
      return failed('The decision could not be saved', SAVE_UNSURE, false)
  }
}
