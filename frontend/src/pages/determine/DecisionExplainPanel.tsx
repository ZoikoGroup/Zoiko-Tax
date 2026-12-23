/**
 * The AI wording for one committed decision, under the engine's own result.
 *
 * When the decision is opened, the card reads the explanation the cell already
 * holds (a read that never calls the AI: the cell explains committed decisions in
 * the background). An answered one is shown at once. Otherwise nothing is asked
 * of the AI until the person presses the button. The panel then asks the
 * service once; closing it, or opening another decision, cancels the request,
 * and a cancelled request never updates the screen. Every word of an ending
 * comes from viewOfDecisionExplanation: this file prints no status, no reason
 * code and no error text. The panel takes focus when it opens and closes with
 * Escape pressed inside it.
 */
import { useEffect, useRef, useState, type Ref } from 'react'

import type { S } from '@zoikotax/sdk'

import { ztax } from '../../platform/client'
import { Card } from '../../ui/kit'
import {
  viewOfExplanationWaiting, type ExplanationEnding, type ExplanationView,
} from '../obligations/viewOfExplanation'
import { DecisionExplanationBody } from './DecisionExplanationBody'
import { DecisionWhy } from './DecisionWhy'
import { viewOfDecisionExplanation, viewOfHeldExplanation } from './viewOfDecisionExplanation'

type Phase = { readonly kind: 'asking' } | { readonly kind: 'done'; readonly view: ExplanationView }

const TITLE = 'Explain the rules (AI)'

/** The card once opened: it is the card, so the time taken sits in its title row. */
export const DecisionExplainPanel = ({ decisionId, document, held, onClose }: {
  decisionId: string
  document: S<'DocumentDetermination'>
  /** An explanation the cell already held: shown with no request. "Try again" still asks. */
  held?: ExplanationView | undefined
  onClose: () => void
}) => {
  const [phase, setPhase] = useState<Phase>(held === undefined ? { kind: 'asking' } : { kind: 'done', view: held })
  const [attempt, setAttempt] = useState(0)
  const [waitedMs, setWaitedMs] = useState(0)
  const panelRef = useRef<HTMLElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  useEffect(() => {
    if (attempt === 0 && held !== undefined) return undefined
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
  }, [decisionId, attempt, held])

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

  const answered = view !== null && view.explanation !== null
  return (
    <section ref={panelRef} tabIndex={-1} className="ztax-card ztax-page-card zx-explain" aria-label="AI explanation of this decision">
      <div className="zx-explain-head">
        <h2 className="ztax-card-title">{TITLE}</h2>
        {answered && shownElapsed !== null ? <span className="zx-timing">{shownElapsed}</span> : null}
      </div>
      <DecisionExplanationBody
        view={view} slow={slow} shownElapsed={shownElapsed} document={document} onRetry={retry} onClose={onClose}
      />
    </section>
  )
}

/** What the card found held for the decision when it was opened. */
export type Held = { readonly kind: 'checking' } | { readonly kind: 'none' } | { readonly kind: 'held'; readonly view: ExplanationView }

/**
 * What the card draws for one state: the button or the panel, and under it the engine's own "Why", which is
 * the same in every state. The "Why" sits outside the part that changes, so it is on screen once, before the
 * AI is asked, while it is asked and after any ending, and it is never rebuilt when the panel opens.
 */
export const DecisionExplainLayout = ({ decisionId, document, held, open, buttonRef, onOpen, onClose }: {
  decisionId: string
  document: S<'DocumentDetermination'>
  held: Held
  open: boolean
  buttonRef?: Ref<HTMLButtonElement>
  onOpen: () => void
  onClose: () => void
}) => (
  <>
    {open ? (
      <DecisionExplainPanel
        decisionId={decisionId} document={document}
        held={held.kind === 'held' ? held.view : undefined}
        onClose={onClose}
      />
    ) : (
      <Card title={TITLE}>
        {held.kind === 'checking' ? (
          <p className="ztax-note muted">Looking for an explanation already made for this decision…</p>
        ) : (
          <>
            <p className="ztax-note muted">
              The AI names the rules that applied, in words. It is never shown a figure, and it does not change the result above.
            </p>
            <button ref={buttonRef} type="button" className="ztax-btn-copper" onClick={onOpen}>Explain the rules</button>
          </>
        )}
      </Card>
    )}
    <DecisionWhy document={document} />
  </>
)

/**
 * The card under the engine's result: the explanation already held, if there is one,
 * otherwise a button first and the panel once asked.
 */
export const DecisionExplainCard = ({ decisionId, document }: { decisionId: string; document: S<'DocumentDetermination'> }) => {
  const [held, setHeld] = useState<Held>({ kind: 'checking' })
  const [open, setOpen] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    setHeld({ kind: 'checking' })
    setOpen(false)
    void (async () => {
      let found: ExplanationView | null = null
      try {
        const result = await ztax.getDecisionExplanation(decisionId, controller.signal)
        found = result.ok ? viewOfHeldExplanation(result.data, decisionId) : null
      } catch {
        found = null
      }
      if (controller.signal.aborted) return
      if (found === null) {
        setHeld({ kind: 'none' })
        return
      }
      setHeld({ kind: 'held', view: found })
      setOpen(true)
    })()
    return () => { controller.abort() }
  }, [decisionId])
  const buttonRef = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(false)
  useEffect(() => {
    if (wasOpen.current && !open) buttonRef.current?.focus()
    wasOpen.current = open
  }, [open])
  return (
    <DecisionExplainLayout
      decisionId={decisionId} document={document} held={held} open={open} buttonRef={buttonRef}
      onOpen={() => { setOpen(true) }}
      onClose={() => { setOpen(false); setHeld({ kind: 'none' }) }}
    />
  )
}
