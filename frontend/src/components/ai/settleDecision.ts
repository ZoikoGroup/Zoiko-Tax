/**
 * How a recorded decision ends on screen. Pure apart from the one read it is
 * handed: no React and no client of its own.
 *
 * A saved reply is shown as the saved record. A 409 means a decision is already
 * on record: the decision is read back once, so the screen can say who decided,
 * what, and when. If that read fails or throws, the plain 409 message stands.
 * Any other ending never reads anything back.
 */
import type { S } from '@zoikotax/sdk'

import { viewOfDecision, type DecisionView } from './viewOfDecision'

type Saved = S<'ClassificationDecision'>
type Outcome = { readonly ok: true; readonly data: Saved } | { readonly ok: false; readonly error: unknown }

export interface Settled {
  readonly view: DecisionView
  /** The record to show: the one just saved, or the earlier one read back after a 409. */
  readonly saved: Saved | null
  /** True when `saved` was read back, not saved here: its reason and note are not shown. */
  readonly earlier: boolean
}

export async function settleDecision(result: Outcome, readBack: () => Promise<Outcome>): Promise<Settled> {
  const view = viewOfDecision(result.ok ? { ok: true } : { ok: false, error: result.error })
  if (result.ok) return { view, saved: result.data, earlier: false }
  if (view.state !== 'already') return { view, saved: null, earlier: false }
  try {
    const got = await readBack()
    if (got.ok) return { view, saved: got.data, earlier: true }
  } catch {
    // The read is a courtesy: the 409 message already says a decision is on record.
  }
  return { view, saved: null, earlier: false }
}

/** What the panel does with each ending. Every hook is skipped once `isMounted` says the panel is gone. */
export interface DecisionHooks {
  readonly isMounted: () => boolean
  readonly onFailure: (view: DecisionView) => void
  readonly onRecorded: (settled: Settled) => void
  readonly onDecided: (view: DecisionView) => void
  /** Called only when the decision was saved by this call (not on a 409). */
  readonly onSaved: () => void
}

/**
 * Sends the decision, settles the ending and tells the panel, in that order.
 * After either await, nothing is called if the panel has gone: no state is set
 * and no callback runs, so a new request started during the save is not touched.
 * A throw from the send, or from a hook, ends as a failure (when still mounted).
 */
export async function finishDecision(
  send: () => Promise<Outcome>,
  readBack: () => Promise<Outcome>,
  hooks: DecisionHooks,
): Promise<void> {
  try {
    const result = await send()
    const settled = await settleDecision(result, readBack)
    if (!hooks.isMounted()) return
    if (!settled.view.locked) {
      hooks.onFailure(settled.view)
      return
    }
    hooks.onRecorded(settled)
    hooks.onDecided(settled.view)
    if (result.ok) hooks.onSaved()
  } catch {
    if (hooks.isMounted()) hooks.onFailure(viewOfDecision({ ok: false, error: null }))
  }
}
