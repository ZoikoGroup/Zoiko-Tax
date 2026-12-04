import { useEffect, useRef, useState, type FormEvent } from 'react'

import type { S } from '@zoikotax/sdk'

import { AI_ASSISTANT_NAME, AI_DECISION_SAVED_LINE } from '../components/ai/aiLabel'
import { ProposalCard } from '../components/ai/ProposalCard'
import { SAMPLE_ITEMS } from '../components/ai/sampleItems'
import { ztax } from '../platform/client'
import { Card, Columns, Field, PageHeader, Submit, useAction } from '../ui/kit'
import { ProposalStatus } from './intelligence/ProposalStatus'
import {
  DESCRIPTION_MAX, DESCRIPTION_MISSING_SENTENCE, SUBJECT_REF_MAX, SUBJECT_REF_MISSING_SENTENCE, prepareProposal, subjectRefNote,
  viewOfProposal, viewOfWaiting, type EmptyField,
} from './intelligence/viewOfProposal'
import type { PageProps } from './types'
import './obligations.css'
import './intelligence/intelligence.css'

type Proposal = S<'ClassificationProposal'>

export const IntelligencePage = ({ session, route }: PageProps) => {
  const canAsk = session.user.roles.some((r) => r === 'OPERATOR' || r === 'ANALYST')
  const [subjectRef, setSubjectRef] = useState('')
  // A description handed over from Home's assistant card, if any.
  const [description, setDescription] = useState(route?.draft ?? '')
  const action = useAction<Proposal>()
  // How long the call has run (display only; the real limit is the client's own).
  const startedAt = useRef(0)
  const [waitedMs, setWaitedMs] = useState(0)
  const [tookMs, setTookMs] = useState<number | null>(null)
  // What the status region says once a decision is on record; cleared with each new request.
  const [decisionLine, setDecisionLine] = useState<string | null>(null)
  // Fields that were empty (or only spaces) at the last press, and the boxes to put focus in.
  const [empty, setEmpty] = useState<readonly EmptyField[]>([])
  const subjectRefBox = useRef<HTMLInputElement>(null)
  const descriptionBox = useRef<HTMLTextAreaElement>(null)
  const clearEmpty = (field: EmptyField) => { setEmpty((fields) => fields.filter((f) => f !== field)) }

  useEffect(() => {
    if (!action.busy) return undefined
    const timer = setInterval(() => { setWaitedMs(Date.now() - startedAt.current) }, 1000)
    return () => { clearInterval(timer) }
  }, [action.busy])

  const submit = (e: FormEvent) => {
    e.preventDefault()
    // A press while a request is running is ignored: the button stays focusable but does nothing.
    if (action.busy) return
    // Empty or only spaces: nothing is sent, each empty field says so, and focus goes to the first.
    // Over the service limit: nothing is sent. The sentence is already under the box.
    const prepared = prepareProposal(subjectRef, description)
    if (prepared.kind === 'empty') {
      setEmpty(prepared.fields)
      const first = prepared.fields[0] === 'subjectRef' ? subjectRefBox : descriptionBox
      first.current?.focus()
      return
    }
    if (prepared.kind === 'too-long') return
    setEmpty([])
    startedAt.current = Date.now()
    setWaitedMs(0)
    setTookMs(null)
    setDecisionLine(null)
    // The time is recorded as the call ends, inside the same update as the
    // result, so the screen never shows a gap between the two.
    void action.run(async () => {
      try {
        return await ztax.proposeClassification(prepared.request)
      } finally {
        setTookMs(Date.now() - startedAt.current)
      }
    })
  }

  const proposal = action.done
  const waitingView = action.busy ? viewOfWaiting(waitedMs) : null
  const ending = action.error !== null
    ? { kind: 'failure' as const, error: action.error }
    : proposal !== null
      ? { kind: 'proposal' as const, proposal }
      : null
  const endView = !action.busy && tookMs !== null && ending !== null ? viewOfProposal(ending, tookMs) : null
  const shownElapsed = action.busy ? (waitingView?.elapsed ?? null) : (endView?.elapsed ?? null)

  return (
    <div className="ztax-page">
      <PageHeader title={AI_ASSISTANT_NAME} subtitle="AI-assisted classification suggestions · advisory only" />

      <div className="ztax-intel-banner">
        <span className="ztax-intel-banner-icon" aria-hidden="true">ℹ</span>
        <div>
          <p>AI suggestions are advisory. A person must confirm them before anything relies on them.</p>
          <p>Send catalog text only — never customer data. A proposal is never a decision on its own.</p>
        </div>
      </div>

      <Columns>
        <Card title="Ask for a proposal">
          <form className="ztax-form" onSubmit={submit}>
            <Field label="Sample item" help="Fills the fields below. You can still edit them, or type your own.">
              <select
                value=""
                onChange={(e) => {
                  const item = SAMPLE_ITEMS.find((s) => s.subjectRef === e.target.value)
                  if (item !== undefined) {
                    setSubjectRef(item.subjectRef)
                    setDescription(item.description)
                  }
                }}
              >
                <option value="">Choose a sample…</option>
                {SAMPLE_ITEMS.map((s) => (
                  <option key={s.subjectRef} value={s.subjectRef}>{s.description}</option>
                ))}
              </select>
            </Field>
            <Field label="Subject reference" help="Your reference for the item, e.g. a catalog SKU.">
              <input
                ref={subjectRefBox}
                type="text"
                value={subjectRef}
                required
                aria-invalid={empty.includes('subjectRef') ? true : undefined}
                maxLength={SUBJECT_REF_MAX}
                placeholder="sku:PLAN-UNL-5G"
                onChange={(e) => { setSubjectRef(e.target.value); clearEmpty('subjectRef') }}
              />
              {empty.includes('subjectRef') ? <span className="field__help" role="alert">{SUBJECT_REF_MISSING_SENTENCE}</span> : null}
              {subjectRefNote(subjectRef) === null ? null : <span className="field__help" role="note">{subjectRefNote(subjectRef)}</span>}
            </Field>
            <Field label="Description" help="The item's commercial description. Catalog text, never customer data.">
              <textarea
                ref={descriptionBox}
                value={description}
                required
                aria-invalid={empty.includes('description') ? true : undefined}
                rows={3}
                maxLength={DESCRIPTION_MAX}
                placeholder="Unlimited 5G mobile plan with 20 GB hotspot"
                onChange={(e) => { setDescription(e.target.value); clearEmpty('description') }}
              />
              {empty.includes('description') ? <span className="field__help" role="alert">{DESCRIPTION_MISSING_SENTENCE}</span> : null}
            </Field>
            <div className="ztax-form-actions">
              <Submit busy={action.busy} keepFocus>Propose a classification</Submit>
            </div>
          </form>
          {canAsk ? null : (
            <p className="ztax-note">Asking for a proposal needs the Operator or Analyst role.</p>
          )}
        </Card>

        <Card {...(endView?.state === 'proposed' && proposal !== null ? {} : { title: 'Proposal' })}>
          {/* One status region that is always on the page, so a change in it is announced. */}
          <ProposalStatus busy={action.busy} waiting={waitingView} end={endView} hasEnding={ending !== null} decisionLine={decisionLine} />
          {/* The seconds count sits outside the live region, so it is not read out every second. */}
          {shownElapsed === null || (endView?.state === 'proposed' && proposal !== null) ? null : <p className="ztax-note muted ztax-intel-flush">{shownElapsed}</p>}
          {!action.busy && endView?.state === 'proposed' && proposal !== null ? <ProposalCard proposal={proposal} elapsed={shownElapsed} signedIn={session.user} onDecided={(view) => { setDecisionLine(view.state === 'saved' ? AI_DECISION_SAVED_LINE : view.headline) }} /> : null}
        </Card>
      </Columns>
    </div>
  )
}