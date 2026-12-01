// Render tests: the real components, drawn to HTML with react-dom/server, and asserted on what a
// person would read. There is no DOM, so only the first render is seen: that is enough for a card
// with its data, an answer, an ending and a fine print, and it is what these tests check.
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { AI_LABEL, AI_SUGGESTION_LABEL } from '../src/components/ai/aiLabel.ts'
import { ProposalCard, SavedDecision } from '../src/components/ai/ProposalCard.tsx'
import { TEST_RUNTIME_TEXT, UNKNOWN_SOURCE_TEXT } from '../src/components/ai/provenanceNote.ts'
import { viewOfDecision } from '../src/components/ai/viewOfDecision.ts'
import { Assistant } from '../src/home/Assistant.tsx'
import { viewOfProposal } from '../src/pages/intelligence/viewOfProposal.ts'
import { ExplanationBody } from '../src/pages/obligations/ObligationExplainPanel.tsx'
import { viewOfExplanation } from '../src/pages/obligations/viewOfExplanation.ts'

const html = (component, props) => renderToStaticMarkup(createElement(component, props))
const RAW_CODE = /\b[A-Z]{2,}(?:_[A-Z0-9]+)+\b/
const noop = () => {}

const FAKE = { useCase: 'classification-review', modelProfile: 'model:fake-v1', providerProfile: 'provider:fake', promptProfile: 'prompt:q', aiTrainVersion: '0.0.0-dev' }
const proposal = (provenance = FAKE) => ({
  id: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e10', subjectRef: 'sku:PLAN-UNL-5G', disposition: 'PROPOSED',
  proposedCode: 'ontology:telecom/voice/mobile', authoritative: false, provenance,
})

describe('the suggestion card, rendered', () => {
  const out = () => html(ProposalCard, { proposal: proposal() })

  test('it shows the shared suggestion label, from the constant', () => {
    assert.ok(out().includes(AI_SUGGESTION_LABEL))
    assert.ok(!out().includes(AI_LABEL), 'the explanation label must not appear on a suggestion')
  })

  test('it keeps the one extra sentence that is true: deterministic processing decides', () => {
    assert.ok(out().includes(`${AI_SUGGESTION_LABEL} Deterministic processing decides.`))
  })

  test('it shows the "Test model" badge and the test-runtime note for a fake runtime', () => {
    assert.ok(out().includes('Test model'))
    assert.ok(out().includes(TEST_RUNTIME_TEXT))
  })

  test('it says only what is built about the record of the call', () => {
    assert.ok(out().includes('A record that this AI call happened is kept. The request and the answer text are not shown here.'))
    assert.ok(!/full audit record|kept by the AI service/i.test(out()))
  })

  test('it shows the code and never a raw reason code', () => {
    assert.ok(out().includes('ontology:telecom/voice/mobile'))
    assert.ok(!RAW_CODE.test(out().replace(/ontology:[a-z/_-]+/g, '')), 'a raw code is on screen')
    assert.ok(!/AI_[A-Z_]+/.test(out()))
  })

  test('it offers the four review actions and no decider yet', () => {
    for (const label of ['Accept', 'Reject', 'Modify', 'Escalate']) assert.ok(out().includes(`>${label}<`), label)
    assert.ok(!out().includes('Decided by'))
  })
})

describe('a saved decision, rendered', () => {
  const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01'
  const saved = { proposalId: 'p', subjectRef: 's', proposedCode: 'ontology:a/b', action: 'ACCEPT', reason: 'Matches the catalog.',
    tenantId: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e99', reviewerUserId: ID, decidedAt: '2026-12-01T09:00:00.000000Z' }
  const view = viewOfDecision({ ok: true })
  const out = (signedIn, record = saved) => html(SavedDecision, { view, saved: record, proposal: proposal(), signedIn })

  test('it says who decided, by name, with the time', () => {
    const text = out({ id: ID, displayName: 'Grace Hopper', email: 'grace@acme.example' })
    assert.ok(text.includes('Decided by Grace Hopper'))
    assert.ok(text.includes('2026-12-01T09:00:00.000000Z'))
  })

  test('with no name in the session it says "you", and never shows an id', () => {
    const text = out({ id: ID })
    assert.ok(text.includes('Decided by you'))
    assert.ok(!text.includes(ID), 'the raw user id is on screen')
    assert.ok(!text.includes(saved.tenantId))
  })

  test('the AI is never named as the decider', () => {
    assert.ok(!/Decided by (the )?AI\b/i.test(out({ id: ID, displayName: 'AI' })))
    assert.ok(out({ id: ID, displayName: 'AI' }).includes('Decided by you'))
  })

  test('a decision that was already on record from before names nobody', () => {
    const text = html(SavedDecision, { view: viewOfDecision({ ok: false, error: { status: 409 } }), saved: null, proposal: proposal(), signedIn: { id: ID, displayName: 'Grace Hopper' } })
    assert.ok(!text.includes('Decided by'))
    assert.ok(text.includes('A decision is already on record'))
  })

  test('a record by a different person than the one signed in names nobody', () => {
    assert.ok(!out({ id: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9eff', displayName: 'Someone Else' }).includes('Decided by'))
  })
})

describe('the explain panel with an answered reply, rendered', () => {
  const ROW = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01'
  const TEXT = 'Synthetic explanation text for the row.'
  const answered = (provenance, over = {}) => viewOfExplanation({
    kind: 'reply',
    reply: { obligationId: ROW, status: 'ANSWERED', explanation: TEXT, citedIds: [ROW], authoritative: false, provenance, ...over },
  }, 2000, ROW)
  const out = (view) => html(ExplanationBody, { view, slow: null, shownElapsed: view.elapsed, onRetry: noop, onClose: noop })

  test('a fake runtime: the AI label, then the test-runtime note, then the explanation, in that order', () => {
    const text = out(answered({ modelProfile: 'model:fake-v1', providerProfile: 'provider:fake', invocationId: 'call-1' }))
    const label = text.indexOf(AI_LABEL)
    const note = text.indexOf(TEST_RUNTIME_TEXT)
    const body = text.indexOf(TEXT)
    assert.ok(label >= 0 && note >= 0 && body >= 0, `label ${String(label)} note ${String(note)} text ${String(body)}`)
    assert.ok(label < note && note < body, `order: label ${String(label)}, note ${String(note)}, text ${String(body)}`)
  })

  test('an unknown source gets the quiet note, still between the label and the text', () => {
    const text = out(answered({ modelProfile: 'model:other', providerProfile: 'provider:other' }))
    assert.ok(text.indexOf(AI_LABEL) < text.indexOf(UNKNOWN_SOURCE_TEXT) && text.indexOf(UNKNOWN_SOURCE_TEXT) < text.indexOf(TEXT))
  })

  test('a real model gets the label and the text and no note', () => {
    const text = out(answered({ modelProfile: 'model:groq-live-demo:x', providerProfile: 'provider:groq-demo' }))
    assert.ok(text.includes(AI_LABEL) && text.includes(TEXT))
    assert.ok(!text.includes(TEST_RUNTIME_TEXT) && !text.includes(UNKNOWN_SOURCE_TEXT))
  })

  test('an unusable reply shows no explanation text, no label and no note about a model', () => {
    const text = out(answered({ modelProfile: 'model:fake-v1', providerProfile: 'provider:fake' }, { explanation: '   ' }))
    assert.ok(!text.includes(AI_LABEL) && !text.includes(TEST_RUNTIME_TEXT) && !text.includes(UNKNOWN_SOURCE_TEXT))
    assert.ok(text.includes('The answer could not be used'))
  })

  test('no raw reason code is ever on the panel', () => {
    assert.ok(!RAW_CODE.test(out(answered({ modelProfile: 'model:fake-v1', providerProfile: 'provider:fake' }))))
  })
})

describe('the kill switch, rendered', () => {
  const HEADLINE = 'AI suggestions are unavailable right now'
  const kill = Object.assign(new Error('POST failed'), { status: 403, reasonCode: 'AI_KILL_SWITCH_ENGAGED' })

  test('the explain panel shows the plain headline and no retry button', () => {
    const view = viewOfExplanation({ kind: 'failure', error: kill }, 1000, undefined)
    const text = html(ExplanationBody, { view, slow: null, shownElapsed: view.elapsed, onRetry: noop, onClose: noop })
    assert.ok(text.includes(HEADLINE))
    assert.ok(text.includes('The rest of this page is unaffected.'))
    assert.ok(!/Try again|Retry/i.test(text))
    assert.ok(text.includes('>Close<'))
    assert.ok(!RAW_CODE.test(text))
  })

  test('another failure that can succeed next time does show the retry button, so the check means something', () => {
    const view = viewOfExplanation({ kind: 'failure', error: Object.assign(new Error('x'), { status: 500, reasonCode: 'INTERNAL_ERROR' }) }, 1000, undefined)
    assert.ok(html(ExplanationBody, { view, slow: null, shownElapsed: null, onRetry: noop, onClose: noop }).includes('Try again'))
  })

  test('the Intelligence page ending has the same headline and no retry wording', () => {
    // The page renders this ending from its view inside a stateful form, which has no DOM to
    // stand on here, so its pure view function is what is checked. The page has no retry button.
    const v = viewOfProposal({ kind: 'failure', error: kill }, 1000)
    assert.equal(v.headline, HEADLINE)
    assert.ok(!/try again|retry/i.test(`${v.headline} ${v.sentence}`))
  })
})

describe('the Home assistant fine print, rendered', () => {
  const text = () => html(Assistant, { onNavigate: noop })

  test('it says "Do not enter customer data."', () => {
    assert.ok(text().includes('Advisory only, never a tax determination. Do not enter customer data.'))
  })

  test('it never says "Catalog text only"', () => {
    assert.ok(!/Catalog text only/i.test(text()))
    assert.ok(!/never customer data/i.test(text()))
  })
})
