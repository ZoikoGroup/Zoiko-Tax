/**
 * The AI explanation of one obligation row, shown under the row.
 *
 * It asks the service once when it appears. Closing it, or opening another
 * row's, cancels the request, and a cancelled request never updates the screen.
 * Every word on screen comes from viewOfExplanation: this file prints no
 * status, no reason code and no error text. The panel takes focus when it
 * opens and closes with Escape pressed while focus is inside it; Escape typed
 * anywhere else on the page leaves it open. The page gives focus back to the
 * row's button.
 */
import { useEffect, useRef, useState, type ReactNode } from 'react'

import { AI_EXPLAIN_ESCALATION_LINE, AI_EXPLAIN_SOURCE_LINE, AI_LABEL } from '../../components/ai/aiLabel'
import { EndingText } from '../../components/ai/EndingText'
import { EvidenceIdValue } from '../../components/ai/EvidenceIdValue'
import { ztax } from '../../platform/client'
import { Id } from '../../ui/kit'
import '../obligations.css'
import {
  viewOfExplanation, viewOfExplanationWaiting, type ExplanationEnding, type ExplanationView,
} from './viewOfExplanation'

type Phase = { readonly kind: 'asking' } | { readonly kind: 'done'; readonly view: ExplanationView }

/**
 * What the panel shows once it has something to show: the status region, the
 * answer (with its labels, in this order: the AI label, the note about where it
 * came from, the text, then two plain lines about its source and what to do), and the buttons. A function of the view alone, so a
 * test can render any ending.
 */
export interface ExplanationCopy {
  readonly sourceLine: string
  readonly escalationLine: string
  readonly citedLabel: string
  /** Headed blocks around the sentence, for an answer whose figures are not the AI's. */
  readonly wordingHeading?: string
  readonly exact?: ReactNode
}

const OBLIGATION_COPY: ExplanationCopy = {
  sourceLine: AI_EXPLAIN_SOURCE_LINE, escalationLine: AI_EXPLAIN_ESCALATION_LINE, citedLabel: 'Cited row',
}

export const ExplanationBody = ({ view, slow, shownElapsed, onRetry, onClose, copy = OBLIGATION_COPY }: {
  view: ExplanationView | null
  slow: ExplanationView | null
  shownElapsed: string | null
  onRetry: () => void
  onClose: () => void
  copy?: ExplanationCopy
}) => (
  <>
    {/* One status region that is always on the panel, so a change in it is announced once. */}
    <div role="status" aria-live="polite">
      {view === null ? (
        <>
          <p className="ztax-empty-note">Asking the AI…</p>
          {slow === null ? null : <EndingText view={slow} />}
        </>
      ) : <EndingText view={view} />}
    </div>
    {/* The seconds count sits outside the live region, so it is not read out every second. */}
    {shownElapsed === null ? null : <p className="ztax-note muted ztax-intel-flush">{shownElapsed}</p>}

    {view === null || view.explanation === null ? null : (
      <>
        <p className="ztax-note ztax-intel-strong" role="note">{AI_LABEL}</p>
        {view.sourceNote === null ? null : view.sourceNote.tone === 'badge' ? (
          <p className="ztax-error-note" role="note" style={{ marginTop: 8, marginBottom: 0 }}><strong>{view.sourceNote.text}</strong></p>
        ) : (
          <p className="ztax-note muted" style={{ marginTop: 8, marginBottom: 0 }}>{view.sourceNote.text}</p>
        )}
        {copy.wordingHeading === undefined ? null : <p className="ztax-note ztax-intel-strong" style={{ marginBottom: 0 }}>{copy.wordingHeading}</p>}
        <p style={{ margin: '8px 0' }}>{view.explanation}</p>
        {copy.exact ?? null}
        <p className="ztax-note muted" style={{ marginTop: 0, marginBottom: 4 }}>{copy.sourceLine}</p>
        <p className="ztax-note muted ztax-intel-flush">{copy.escalationLine}</p>
        <dl className="ztax-kv">
          <dt>{copy.citedLabel}</dt>
          <dd>{view.citedIds.map((id) => <span key={id}><Id value={id} />{' '}</span>)}</dd>
          {view.evidenceId === null ? null : (
            <>
              <dt>Call record id</dt>
              <dd className="mono"><EvidenceIdValue id={view.evidenceId} /></dd>
            </>
          )}
        </dl>
      </>
    )}

    <div className="ztax-form-actions" style={{ justifyContent: 'flex-start', gap: 8 }}>
      {view !== null && view.retry ? (
        <button type="button" className="ztax-btn-quiet" onClick={onRetry}>Try again</button>
      ) : null}
      <button type="button" className="ztax-btn-quiet" onClick={onClose}>Close</button>
    </div>
  </>
)

export const ObligationExplainPanel = ({ obligationId, onClose }: { obligationId: string; onClose: () => void }) => {
  const [phase, setPhase] = useState<Phase>({ kind: 'asking' })
  const [attempt, setAttempt] = useState(0)
  const [waitedMs, setWaitedMs] = useState(0)
  const panelRef = useRef<HTMLElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  // One request per attempt. The cleanup runs when the panel goes away, and
  // when a retry starts the next attempt: it cancels this one, and a cancelled
  // request is dropped before it can touch the screen.
  useEffect(() => {
    const controller = new AbortController()
    const startedAt = Date.now()
    const timer = setInterval(() => { setWaitedMs(Date.now() - startedAt) }, 1000)
    void (async () => {
      let ending: ExplanationEnding
      try {
        const result = await ztax.explainObligation(obligationId, controller.signal)
        ending = result.ok ? { kind: 'reply', reply: result.data } : { kind: 'failure', error: result.error }
      } catch (error) {
        ending = { kind: 'failure', error }
      }
      clearInterval(timer)
      if (controller.signal.aborted) return
      setPhase({ kind: 'done', view: viewOfExplanation(ending, Date.now() - startedAt, obligationId) })
    })()
    return () => {
      clearInterval(timer)
      controller.abort()
    }
  }, [obligationId, attempt])

  // Focus moves into the panel when it opens.
  useEffect(() => { panelRef.current?.focus() }, [])

  // Escape closes the panel only when the key is pressed inside it: the handler
  // is on the panel element, so a key typed in any other field on the page never
  // reaches it.
  useEffect(() => {
    const panel = panelRef.current
    if (panel === null) return undefined
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === 'Escape') closeRef.current()
    }
    panel.addEventListener('keydown', onKeyDown)
    return () => { panel.removeEventListener('keydown', onKeyDown) }
  }, [])

  const retry = () => {
    setWaitedMs(0)
    setPhase({ kind: 'asking' })
    setAttempt((n) => n + 1)
  }

  const slow = phase.kind === 'asking' ? viewOfExplanationWaiting(waitedMs) : null
  const view = phase.kind === 'done' ? phase.view : null
  const shownElapsed = view === null ? (slow?.elapsed ?? null) : view.elapsed

  return (
    <section ref={panelRef} tabIndex={-1} className="ztax-stepper" aria-label="AI explanation of this obligation">
      <ExplanationBody view={view} slow={slow} shownElapsed={shownElapsed} onRetry={retry} onClose={onClose} />
    </section>
  )
}
