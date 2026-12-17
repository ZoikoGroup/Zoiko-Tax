/**
 * How the Intelligence screen ends, in plain words. Pure: no React, no I/O.
 *
 * Input is what the proposal call gave back (a proposal, or a failure) and how
 * long it took. Output is one of four states with a headline, a sentence that
 * says what to do next, and the time as text. A proposed code is carried by the
 * `proposed` state only, and no raw error text or reason code is ever returned.
 *
 * Display only. Nothing here changes the call, its request, its response types
 * or any deadline (the client's own limit is `timeoutMs` in platform/client.ts).
 */

/**
 * How long the call may run before the screen says it is still waiting. It is
 * below the Go gateway deadline (5 s default, backend config.go) and the
 * client's limit (10 s, platform/client.ts), so the person sees the line before
 * either ends the call. It is a display threshold only.
 */
export const SLOW_AFTER_MS = 3000

/**
 * The longest description the service accepts: `len(in.Description) > 2000` is
 * refused (backend/internal/app/classification.go:91). The box stops the person
 * before they send; the service still counts bytes, so text with many
 * multi-byte characters can reach it over the limit and gets the 400 sentence.
 */
export const DESCRIPTION_MAX = 2000

/**
 * The longest subject reference the service accepts, counted in bytes after
 * trimming: the propose check in backend/internal/app/classification.go refuses
 * a subject reference when `len(in.SubjectRef)` is over 512, and `len` counts
 * bytes. The box stops at this many characters; text with multi-byte
 * characters can still be over in bytes, so the check below counts bytes, as
 * the service does.
 */
export const SUBJECT_REF_MAX = 512

export const SUBJECT_REF_SENTENCE = `The subject reference can be at most ${String(SUBJECT_REF_MAX)} characters. Shorten it and try again.`

/** True when the trimmed value is longer than the service accepts (in UTF-8 bytes). */
export function subjectRefTooLong(value: string): boolean {
  return new TextEncoder().encode(value.trim()).length > SUBJECT_REF_MAX
}

/** The sentence to show under the box: when the limit is reached or passed, otherwise null. */
export function subjectRefNote(value: string): string | null {
  return value.length >= SUBJECT_REF_MAX || subjectRefTooLong(value) ? SUBJECT_REF_SENTENCE : null
}

/** The value to send (trimmed), or null when it is over the limit and nothing may be sent. */
export function subjectRefToSend(value: string): string | null {
  return subjectRefTooLong(value) ? null : value.trim()
}

export const SUBJECT_REF_MISSING_SENTENCE = 'Enter a subject reference.'
export const DESCRIPTION_MISSING_SENTENCE = 'Enter a description.'

export type EmptyField = 'subjectRef' | 'description'

/** What the form may do with what was typed: send it, or say which fields are empty, or stop (over the limit). */
export type Prepared =
  | { readonly kind: 'send'; readonly request: { readonly subjectRef: string; readonly description: string } }
  | { readonly kind: 'empty'; readonly fields: readonly EmptyField[] }
  | { readonly kind: 'too-long' }

/**
 * The one gate before a proposal is asked for. A value of only spaces is empty
 * (the service trims, and refuses it): the fields are named in form order and
 * nothing is sent. Over the subject reference limit nothing is sent either.
 */
export function prepareProposal(subjectRef: string, description: string): Prepared {
  const fields: EmptyField[] = []
  if (subjectRef.trim() === '') fields.push('subjectRef')
  if (description.trim() === '') fields.push('description')
  if (fields.length > 0) return { kind: 'empty', fields }
  const ref = subjectRefToSend(subjectRef)
  return ref === null ? { kind: 'too-long' } : { kind: 'send', request: { subjectRef: ref, description: description.trim() } }
}

export type ViewState = 'proposed' | 'review' | 'unavailable' | 'slow'

export interface ProposalView {
  readonly state: ViewState
  readonly headline: string
  /** What to do next, in one or two plain sentences. */
  readonly sentence: string
  /** "took 3 seconds", or "5 seconds so far" while the call is still running. */
  readonly elapsed: string
  /** The proposed code. Set only when `state` is `proposed`; null in every other state. */
  readonly code: string | null
}

/** The part of a classification proposal this helper reads. */
export interface ProposalLike {
  readonly disposition?: string
  readonly proposedCode?: string
  readonly provenance?: unknown
  readonly reviewReason?: string
}

export type Ending =
  | { readonly kind: 'proposal'; readonly proposal: ProposalLike }
  | { readonly kind: 'failure'; readonly error: unknown }

const UNAFFECTED = 'Deterministic processing is unaffected.'

// A 403 whose reason is not an AI rule is the person's own role (the explanation
// screen reads it the same way): the AI was never asked.
export const ROLE_REFUSED_HEADLINE = 'You are not allowed to ask'
export const ROLE_REFUSED_SENTENCE = 'Your role cannot ask for a suggestion. This needs the Operator or Analyst role.'
export const NOT_SET_UP_SENTENCE = 'AI assistance is not set up in this environment. Ask your administrator.'
export const TOO_MANY_SENTENCE = 'Too many requests. Wait a moment, then try again.'
export const TOO_MANY_HEADLINE = 'Too many requests'

/** The longest wait worth naming. A longer one, or one that is not a number of seconds, gets the plain sentence. */
const MAX_NAMED_WAIT_SECONDS = 120

/**
 * The sentence for a 429, on every screen that shows one. `retryAfter` is the number of
 * seconds the SDK read from the Retry-After header, or anything else when it did not;
 * only a plain number of seconds from 1 up to the limit above is named, and every other
 * value gives TOO_MANY_SENTENCE.
 */
export function tooManySentence(retryAfter?: unknown): string {
  if (typeof retryAfter === 'number' && Number.isFinite(retryAfter) && retryAfter >= 1 && retryAfter <= MAX_NAMED_WAIT_SECONDS) {
    return `Too many requests. Wait about ${secondsText(Math.ceil(retryAfter))}, then try again.`
  }
  return TOO_MANY_SENTENCE
}
export const NOT_FOUND_SENTENCE = 'That request was not found. Refresh the page. If it keeps happening, tell your administrator.'

function wholeSeconds(ms: number): number {
  return Number.isFinite(ms) && ms > 0 ? Math.floor(ms / 1000) : 0
}

function secondsText(seconds: number): string {
  return `${String(seconds)} ${seconds === 1 ? 'second' : 'seconds'}`
}

/** "took less than a second", "took 1 second", "took 5 seconds". */
export function tookText(ms: number): string {
  const s = wholeSeconds(ms)
  return s === 0 ? 'took less than a second' : `took ${secondsText(s)}`
}

/** The slow state, or null while the call is still within the threshold. */
export function viewOfWaiting(elapsedMs: number): ProposalView | null {
  if (!Number.isFinite(elapsedMs) || elapsedMs < SLOW_AFTER_MS) return null
  return {
    state: 'slow',
    headline: 'Still waiting for the AI',
    sentence: 'The AI is taking longer than usual. You can keep waiting. If it fails, classify the item by hand.',
    elapsed: `${secondsText(wholeSeconds(elapsedMs))} so far`,
    code: null,
  }
}

// Reasons that mean the AI could not be reached or failed, against reasons that
// mean it answered and the answer was set aside. Names are the SDK's
// `reviewReason` values (backend/internal/app/classification.go); they are
// read here and never shown.
const UNREACHED_REASONS: ReadonlySet<string> = new Set(['AI_GATEWAY_NOT_CONFIGURED', 'AI_GATEWAY_UNAVAILABLE'])

// The AI answered with a well-formed code that cannot be used today. That is a
// person's review, not a failure: no code, no retry (backend ReasonProposalCodeNotApproved).
const NOT_APPROVED_REASON = 'AI_PROPOSAL_CODE_NOT_APPROVED'

// The AI answered, and the answer carried no code at all (backend
// ReasonGatewayReplyUnevidenced, raised when the proposal has no code), against
// an answer that had text in the code place which is not a code of the right
// shape: blank spaces, a heading mark, a word (ReasonProposalNotAnOntologyNode).
// The two read differently on screen. Neither is a failure and neither offers a retry.
const NO_CODE_REASON = 'AI_GATEWAY_REPLY_UNEVIDENCED'
const NOT_A_CODE_REASON = 'AI_PROPOSAL_NOT_AN_ONTOLOGY_NODE'

// The kill switch is engaged: a refusal with this reason code (backend
// ReasonKillSwitchEngaged). It is read here to choose the words and never shown.
const KILL_SWITCH_REASON = 'AI_KILL_SWITCH_ENGAGED'

/** The reason code of a failed call, when the SDK error carries one. */
function reasonOf(error: unknown): string | null {
  if (typeof error === 'object' && error !== null && 'reasonCode' in error) {
    const reason = error.reasonCode
    return typeof reason === 'string' ? reason : null
  }
  return null
}

function statusOf(error: unknown): number | null {
  if (typeof error === 'object' && error !== null && 'status' in error) {
    const status = error.status
    return typeof status === 'number' ? status : null
  }
  return null
}

function fieldOf(error: unknown): string | null {
  if (typeof error === 'object' && error !== null && 'field' in error) {
    return typeof error.field === 'string' ? error.field : null
  }
  return null
}

const unavailable = (elapsedMs: number): ProposalView => ({
  state: 'unavailable',
  headline: 'The AI could not be reached',
  sentence: `Try again in a moment. If it keeps happening, classify the item by hand. ${UNAFFECTED} Nothing was changed.`,
  elapsed: tookText(elapsedMs),
  code: null,
})

// The kill switch is a switch a person turned off, not an outage: no retry is
// offered, because asking again cannot help until it is turned back on.
const killSwitch = (elapsedMs: number): ProposalView => ({
  state: 'unavailable',
  headline: 'AI suggestions are unavailable right now',
  sentence: 'The rest of this page is unaffected. Classify the item by hand. Nothing was changed.',
  elapsed: tookText(elapsedMs),
  code: null,
})

const review = (
  elapsedMs: number,
  sentence: string,
  headline = 'Set aside for a person to review',
): ProposalView => ({
  state: 'review',
  headline,
  sentence,
  elapsed: tookText(elapsedMs),
  code: null,
})

/**
 * Whether the "No proposal yet" note may show. Never while a call is running,
 * and never while a result (a proposal or a failure) exists, so it cannot
 * flash between the end of a call and the result appearing.
 */
export function emptyNoteVisible(busy: boolean, hasResult: boolean): boolean {
  return !busy && !hasResult
}

/** One ending of the call, as the person should see it. */
export function viewOfProposal(ending: Ending, elapsedMs: number): ProposalView {
  if (ending.kind === 'failure') {
    // A refusal by governance (kill switch, region, authority) is a 403 with a
    // reason: the AI was blocked, not down. Every other failure, including a
    // timeout or no answer at all, means the AI could not be reached.
    const status = statusOf(ending.error)
    if (status === 403) {
      const reason = reasonOf(ending.error)
      if (reason === KILL_SWITCH_REASON) return killSwitch(elapsedMs)
      // A reason that is not an AI rule (FORBIDDEN) means no role. No reason at
      // all keeps the older wording, as before.
      if (reason !== null && !reason.startsWith('AI_')) {
        return review(elapsedMs, ROLE_REFUSED_SENTENCE, ROLE_REFUSED_HEADLINE)
      }
      return review(
        elapsedMs,
        'The AI was not allowed to answer this request. Classify the item by hand, or ask a reviewer. Nothing was changed.',
      )
    }
    // The service did not accept the request (for example a description over
    // the limit): that is for the person to fix, not an outage.
    // The limit is named only for the field the service named: the same sentence for a
    // subject reference problem would send the person to the wrong box.
    if (status === 400 || status === 422) {
      const field = fieldOf(ending.error)
      const detail = field === 'description'
        ? ` The description can be at most ${String(DESCRIPTION_MAX)} characters.`
        : field === 'subjectRef'
          ? ` The subject reference can be at most ${String(SUBJECT_REF_MAX)} characters.`
          : ''
      return review(elapsedMs, `Check the fields and try again.${detail} Nothing was changed.`, 'The request was not accepted')
    }
    // Asking again cannot help a cell with no AI set up, or a request that is not found;
    // waiting can help a rate limit. Each has its own words and none says "could not be reached".
    if (status === 503) {
      return {
        state: 'unavailable', headline: 'AI assistance is not set up here', sentence: NOT_SET_UP_SENTENCE,
        elapsed: tookText(elapsedMs), code: null,
      }
    }
    if (status === 429) {
      return {
        state: 'unavailable', headline: TOO_MANY_HEADLINE, sentence: TOO_MANY_SENTENCE,
        elapsed: tookText(elapsedMs), code: null,
      }
    }
    if (status === 404) {
      return {
        state: 'unavailable', headline: 'The request was not found', sentence: NOT_FOUND_SENTENCE,
        elapsed: tookText(elapsedMs), code: null,
      }
    }
    // The session ended: signing in again fixes it, trying again does not.
    if (status === 401) {
      return {
        state: 'unavailable',
        headline: 'Your session has ended',
        sentence: 'Your session has ended. Sign in again. Nothing was changed.',
        elapsed: tookText(elapsedMs),
        code: null,
      }
    }
    return unavailable(elapsedMs)
  }

  const p = ending.proposal
  if (p.disposition === 'PROPOSED' && p.provenance !== undefined && p.provenance !== null && typeof p.proposedCode === 'string' && p.proposedCode !== '') {
    return {
      state: 'proposed',
      headline: 'The AI suggested a code',
      sentence: 'A person must review this suggestion before anything relies on it.',
      elapsed: tookText(elapsedMs),
      code: p.proposedCode,
    }
  }
  if (p.disposition === 'REVIEW_REQUIRED' && p.reviewReason !== undefined && UNREACHED_REASONS.has(p.reviewReason)) {
    return unavailable(elapsedMs)
  }
  if (p.disposition === 'REVIEW_REQUIRED' && p.reviewReason === NOT_APPROVED_REASON) {
    return review(
      elapsedMs,
      `The AI's suggestion is not a code that can be used today, so it is not shown. A person classifies this item. Nothing was changed. ${UNAFFECTED}`,
      'A person needs to review this item',
    )
  }
  if (p.disposition === 'REVIEW_REQUIRED' && p.reviewReason === NO_CODE_REASON) {
    return review(
      elapsedMs,
      `The AI answered, but gave no code. Classify it by hand. ${UNAFFECTED} Nothing was changed.`,
      'The AI gave no code',
    )
  }
  if (p.disposition === 'REVIEW_REQUIRED' && p.reviewReason === NOT_A_CODE_REASON) {
    return review(
      elapsedMs,
      `The AI answered with something that is not a usable code, so it is not shown. Classify it by hand. ${UNAFFECTED} Nothing was changed.`,
      'The AI did not give a usable code',
    )
  }
  // The AI answered and the answer was set aside, or the outcome is one this
  // screen does not know: either way there is no suggestion, so a person decides.
  return review(
    elapsedMs,
    `The AI did not give a usable suggestion for this item. Classify it by hand. ${UNAFFECTED} Nothing was changed.`,
  )
}
