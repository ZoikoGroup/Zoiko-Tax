/**
 * The AI wording for one committed decision, under the engine's own result.
 *
 * Nothing is asked until the person presses the button. The panel then asks the
 * service once; closing it, or opening another decision, cancels the request,
 * and a cancelled request never updates the screen. Every word of an ending
 * comes from viewOfDecisionExplanation: this file prints no status, no reason
 * code and no error text. The panel takes focus when it opens and closes with
 * Escape pressed inside it.
 */
import { useEffect, useRef, useState } from 'react'

import type { S } from '@zoikotax/sdk'

import {
  DECISION_EXACT_HEADING, DECISION_EXPLAIN_ESCALATION_LINE, DECISION_EXPLAIN_SOURCE_LINE, DECISION_WORDING_HEADING,
} from '../../components/ai/aiLabel'
import { ztax } from '../../platform/client'
import { Card } from '../../ui/kit'
import { ExplanationBody, type ExplanationCopy } from '../obligations/ObligationExplainPanel'
import {
  viewOfExplanationWaiting, type ExplanationEnding, type ExplanationView,
} from '../obligations/viewOfExplanation'
import { rulesApplied } from './rulesApplied'
import { exactNoteFor, viewOfDecisionExplanation } from './viewOfDecisionExplanation'

type Phase = { readonly kind: 'asking' } | { readonly kind: 'done'; readonly view: ExplanationView }

/**
 * The engine's own figures and the rules they came from, headed and noted so they are not mistaken for the AI's words.
 * The note depends on the sentence shown above: it says the service filled in its figures only if it has one.
 */
export const ExactFigures = ({ document, sentence }: { document: S<'DocumentDetermination'>; sentence: string }) => {
  const totals = document.totals
  const rules = rulesApplied(document)
  return (
    <div aria-label="Exact figures from the engine">
      <p className="ztax-note ztax-intel-strong" style={{ marginBottom: 0 }}>{DECISION_EXACT_HEADING}</p>
      <p className="ztax-note muted" style={{ marginTop: 0, marginBottom: 4 }}>{exactNoteFor(sentence)}</p>
      {totals === undefined ? null : (
        <p className="mono" style={{ margin: '4px 0' }}>
          Net {totals.net} · Tax {totals.customerTax} · Total {totals.customerTotal} {document.currency}
        </p>
      )}
      {rules.length === 0 ? null : (
        <ul aria-label="Rules cited">
          {rules.map((r) => <li key={`${r.id}|${r.version}|${r.treatment}`} className="mono">{r.id} · since {r.version}</li>)}
        </ul>
      )}
    </div>
  )
}

/**
 * The copy the panel's body is drawn with. The exact block is told the sentence that is shown above it,
 * which is the answered explanation and nothing else, so its note matches what the person reads.
 */
export const copyFor = (document: S<'DocumentDetermination'>, view: ExplanationView | null): ExplanationCopy => ({
  sourceLine: DECISION_EXPLAIN_SOURCE_LINE,
  escalationLine: DECISION_EXPLAIN_ESCALATION_LINE,
  citedLabel: 'Cited decision',
  wordingHeading: DECISION_WORDING_HEADING,
  exact: <ExactFigures document={document} sentence={view?.explanation ?? ''} />,
})

const Panel = ({ decisionId, document, onClose }: {
  decisionId: string
  document: S<'DocumentDetermination'>
  onClose: () => void
}) => {
  const [phase, setPhase] = useState<Phase>({ kind: 'asking' })
  const [attempt, setAttempt] = useState(0)
  const [waitedMs, setWaitedMs] = useState(0)
  const panelRef = useRef<HTMLElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  useEffect(() => {
    const controller = new AbortController()
    const startedAt = Date.now()
    const timer = setInterval(() => { setWaitedMs(Date.now() - startedAt) }, 1000)
    void (async () => {
      let ending: ExplanationEnding
      try {
        const result = await ztax.explainDecision(decisionId, controller.signal)
        ending = result.ok ? { kind: 'reply', reply: result.data } : { kind: 'failure', error: result.error }
      } catch (error) {
        ending = { kind: 'failure', error }
      }
      clearInterval(timer)
      if (controller.signal.aborted) return
      setPhase({ kind: 'done', view: viewOfDecisionExplanation(ending, Date.now() - startedAt, decisionId) })
    })()
    return () => {
      clearInterval(timer)
      controller.abort()
    }
  }, [decisionId, attempt])

  useEffect(() => { panelRef.current?.focus() }, [])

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
    // The button that was pressed goes away while the AI is asked again: keep focus in the panel.
    panelRef.current?.focus()
    setWaitedMs(0)
    setPhase({ kind: 'asking' })
    setAttempt((n) => n + 1)
  }

  const slow = phase.kind === 'asking' ? viewOfExplanationWaiting(waitedMs) : null
  const view = phase.kind === 'done' ? phase.view : null
  const shownElapsed = view === null ? (slow?.elapsed ?? null) : view.elapsed

  return (
    <section ref={panelRef} tabIndex={-1} className="ztax-stepper" aria-label="AI explanation of this decision">
      <ExplanationBody view={view} slow={slow} shownElapsed={shownElapsed} onRetry={retry} onClose={onClose} copy={copyFor(document, view)} />
    </section>
  )
}

/** The card under the engine's result: a button first, the panel once asked. */
export const DecisionExplainCard = ({ decisionId, document }: { decisionId: string; document: S<'DocumentDetermination'> }) => {
  const [open, setOpen] = useState(false)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(false)
  useEffect(() => {
    if (wasOpen.current && !open) buttonRef.current?.focus()
    wasOpen.current = open
  }, [open])
  return (
    <Card title="Explain the rules (AI)">
      {open ? (
        <Panel decisionId={decisionId} document={document} onClose={() => { setOpen(false) }} />
      ) : (
        <>
          <p className="ztax-note muted">
            The AI names the rules that applied, in words. It is never shown a figure, and it does not change the result above.
          </p>
          <button ref={buttonRef} type="button" className="ztax-btn-copper" onClick={() => { setOpen(true) }}>Explain the rules</button>
        </>
      )}
    </Card>
  )
}
