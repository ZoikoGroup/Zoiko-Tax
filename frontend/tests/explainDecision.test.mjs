import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import {
  AI_LABEL, DECISION_EXACT_HEADING, DECISION_EXACT_NOTE, DECISION_EXACT_NOTE_NO_FIGURE,
  DECISION_WORDING_HEADING,
} from '../src/components/ai/aiLabel.ts'
import { copyFor, DecisionExplainCard, ExactFigures } from '../src/pages/determine/DecisionExplainPanel.tsx'
import {
  exactNoteFor, HELD_EXPLANATION_LINE, sentenceHasFigure, viewOfDecisionExplanation, viewOfHeldExplanation,
} from '../src/pages/determine/viewOfDecisionExplanation.ts'
import { ExplanationBody } from '../src/pages/obligations/ObligationExplainPanel.tsx'
import { viewOfExplanationWaiting } from '../src/pages/obligations/viewOfExplanation.ts'
import { SLOW_AFTER_MS, TOO_MANY_SENTENCE } from '../src/pages/intelligence/viewOfProposal.ts'

const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e02'
const TEXT = 'The rule xt.voice-tax charged 3.20 USD.'
const MARKER = 'raw-error-marker-text'
const DOC = {
  currency: 'USD', state: 'RESOLVED', trace: [],
  totals: { net: '40.00', customerTax: '3.20', customerTotal: '43.20' },
  items: [{ key: 'v', components: [{ id: 'xt.voice-tax', version: '2026-01-01', treatment: 'CUSTOMER_CHARGE' }] }],
}

const reply = (over = {}) => ({
  kind: 'reply',
  reply: { decisionId: ID, status: 'ANSWERED', explanation: TEXT, citedIds: [ID], authoritative: false,
    provenance: { useCase: 'explain-decision-rules', invocationId: 'call-id-1' }, ...over },
})
const review = (reviewReason) => ({ kind: 'reply', reply: { decisionId: ID, status: 'REVIEW_REQUIRED', reviewReason, citedIds: [], authoritative: false } })
const apiError = (status, reasonCode = 'X_CODE') =>
  ({ kind: 'failure', error: Object.assign(new Error(`POST failed ${MARKER}`), { status, reasonCode }) })
const view = (ending, ms = 2000) => viewOfDecisionExplanation(ending, ms, ID)
const body = (v, slow = null) => renderToStaticMarkup(createElement(ExplanationBody, { view: v, slow, shownElapsed: v?.elapsed ?? null, onRetry() {}, onClose() {}, copy: copyFor(DOC, v) }))

describe('the endings of a decision explanation', () => {
  test('answered carries the sentence and the cited decision, and says the AI wrote no figure', () => {
    const v = view(reply())
    assert.equal(v.state, 'answered')
    assert.equal(v.explanation, TEXT)
    assert.deepEqual(v.citedIds, [ID])
    assert.match(v.sentence, /The AI did not write any figure\./)
  })
  test('every other ending has no text, even when the reply carries some', () => {
    const endings = [
      reply({ status: 'ABSTAINED' }), reply({ status: 'REVIEW_REQUIRED', reviewReason: 'AI_EXPLANATION_REPLY_UNUSABLE' }),
      reply({ status: 'nonsense' }), reply({ status: undefined }), reply({ citedIds: [] }),
      reply({ citedIds: ['01920a4d-1b2c-7d3e-8f40-5a6b7c8d9eff'] }), reply({ explanation: '  ' }),
      review('AI_EXPLANATION_NOT_SUPPORTED'), review('AI_GATEWAY_UNAVAILABLE'),
      apiError(403, 'AI_DATA_CLASS_REFUSED'), apiError(403, 'AI_KILL_SWITCH_ENGAGED'), apiError(403, 'FORBIDDEN'),
      apiError(404), apiError(503), apiError(500),
    ]
    for (const e of endings) {
      const v = view(e)
      assert.equal(v.explanation, null)
      assert.equal(v.state === 'answered', false)
      assert.deepEqual(v.citedIds, [])
    }
  })
  test('a decision that cannot be explained has its own words and no retry', () => {
    const v = view(review('AI_EXPLANATION_NOT_SUPPORTED'))
    assert.equal(v.state, 'review')
    assert.equal(v.retry, false)
    assert.match(v.headline, /cannot be explained here/)
  })
  test('a person without the role is told who can ask, and to raise it with the reviewer', () => {
    const v = view(apiError(403, 'FORBIDDEN'))
    assert.match(v.sentence, /operator or an analyst/)
    assert.match(v.sentence, /reviewer/)
  })
  test('no ending says obligation or row, and none shows the raw error text, status or reason code', () => {
    const every = [
      reply(), reply({ status: 'ABSTAINED' }), review('AI_GATEWAY_UNAVAILABLE'), review('AI_GATEWAY_NOT_CONFIGURED'),
      review('AI_GATEWAY_REPLY_UNEVIDENCED'), review('AI_EXPLANATION_REPLY_UNUSABLE'), review('AI_EXPLANATION_NOT_SUPPORTED'), review('OTHER'),
      apiError(400), apiError(401), apiError(403, 'AI_DATA_CLASS_REFUSED'), apiError(403, 'AI_KILL_SWITCH_ENGAGED'),
      apiError(403, 'FORBIDDEN'), apiError(404), apiError(503), apiError(500), { kind: 'failure', error: new Error(MARKER) },
    ]
    for (const e of every) {
      const v = view(e)
      const said = `${v.headline} ${v.sentence}`
      assert.ok(!/obligation|\brow\b/i.test(said), said)
      assert.ok(!said.includes(MARKER) && !/REVIEW_REQUIRED|ABSTAINED|AI_[A-Z_]+/.test(said), said)
    }
  })
})

describe('what the panel renders', () => {
  test('answered: the AI label, "Wording (AI)" over the sentence, "Exact (engine)" over the figures, rule id and call record', () => {
    const html = body(view(reply()))
    const at = (s) => html.indexOf(s)
    assert.ok(html.includes(AI_LABEL))
    assert.ok(at(DECISION_WORDING_HEADING) > 0 && at(TEXT) > at(DECISION_WORDING_HEADING))
    assert.ok(at(DECISION_EXACT_HEADING) > at(TEXT))
    assert.match(html, /Net 40\.00 · Tax 3\.20 · Total 43\.20 USD/)
    // The rules and their amounts are in the breakdown table above, so the AI block does not list them again.
    assert.ok(!/xt\.voice-tax · since/.test(html) && !html.includes('Rules cited') && !html.includes('<table'))
    assert.match(html, /call-id-1/)
    assert.match(html, /Think this is wrong\? Raise it with your reviewer\./)
    assert.ok(!/flag/i.test(html))
    assert.match(html, /role="status" aria-live="polite"/)
  })
  test('asking, slow, abstained, review and refused show no sentence, no figures and no label', () => {
    const states = [null, view(reply({ status: 'ABSTAINED' })), view(review('AI_EXPLANATION_NOT_SUPPORTED')), view(apiError(403, 'AI_KILL_SWITCH_ENGAGED')), view(apiError(403, 'FORBIDDEN'))]
    for (const v of states) {
      const html = body(v)
      assert.ok(!html.includes(TEXT) && !html.includes('43.20') && !html.includes(DECISION_EXACT_HEADING) && !html.includes(DECISION_WORDING_HEADING))
      assert.match(html, /role="status" aria-live="polite"/)
    }
    assert.match(body(null), /Asking the AI/)
    assert.match(body(null, viewOfExplanationWaiting(SLOW_AFTER_MS + 1000)), /Still waiting for the AI/)
  })
  test('the card first looks for a held explanation, and asks the AI nothing until pressed', () => {
    const html = renderToStaticMarkup(createElement(DecisionExplainCard, { decisionId: ID, document: DOC }))
    assert.match(html, /Explain the rules/)
    assert.match(html, /Looking for an explanation already made/)
    assert.ok(!/role="status"/.test(html))
  })
  test('the card reads the held explanation with GET, which never calls the AI, and asks with POST only on the button', () => {
    const src = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'DecisionExplainPanel.tsx'), 'utf8')
    assert.match(src, /ztax\.getDecisionExplanation\(decisionId/)
    assert.ok(src.indexOf('ztax.explainDecision(') > -1)
  })
})

describe('an explanation the cell already held', () => {
  test('an answered one is shown, marked as made earlier with no new AI call', () => {
    const v = viewOfHeldExplanation(reply().reply, ID)
    assert.ok(v !== null)
    assert.equal(v.state, 'answered')
    assert.equal(v.explanation, TEXT)
    assert.equal(v.elapsed, HELD_EXPLANATION_LINE)
    assert.ok(body(v).includes(HELD_EXPLANATION_LINE))
  })
  test('anything else is not shown unasked: the person keeps the button', () => {
    assert.equal(viewOfHeldExplanation(review('AI_EXPLANATION_REPLY_UNUSABLE').reply, ID), null)
    assert.equal(viewOfHeldExplanation({ decisionId: ID, status: 'ABSTAINED', reviewReason: 'AI_EXPLANATION_ABSTAINED', citedIds: [], authoritative: false }, ID), null)
    assert.equal(viewOfHeldExplanation(null, ID), null)
  })
})

const NO_FIGURE_TEXT = 'The voice part is charged to the customer and the sector contribution is a cost to the provider, in USD.'
const exact = (sentence) => renderToStaticMarkup(createElement(ExactFigures, { document: DOC, sentence }))

describe('the note under "Exact (engine)" follows the sentence', () => {
  test('a sentence with a figure says the service filled the figures in, and not that there is none', () => {
    assert.equal(sentenceHasFigure(TEXT), true)
    const html = exact(TEXT)
    assert.ok(html.includes(DECISION_EXACT_NOTE))
    assert.ok(!html.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    assert.match(html, /The AI did not write them\./)
  })
  test('a sentence with no figure says no value was filled in, keeps the exact figures, and does not claim any were filled in', () => {
    assert.equal(sentenceHasFigure(NO_FIGURE_TEXT), false)
    const html = exact(NO_FIGURE_TEXT)
    assert.ok(html.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    assert.ok(!html.includes(DECISION_EXACT_NOTE))
    assert.match(html, /No value was filled into this sentence by the service\./)
    assert.match(html, /Net 40\.00 · Tax 3\.20 · Total 43\.20 USD/)
  })
  test('any digit counts as a figure, including a filled version or a decimal, and a sentence of words does not', () => {
    for (const t of ['It took 3.20.', 'Since 2026-01-01 the rule applies.', 'Total 0.00 USD']) assert.equal(sentenceHasFigure(t), true, t)
    for (const t of ['', 'No numbers here, only USD.', 'The sector contribution is a cost to the provider.']) assert.equal(sentenceHasFigure(t), false, t)
    assert.equal(exactNoteFor('x 1'), DECISION_EXACT_NOTE)
    assert.equal(exactNoteFor('x'), DECISION_EXACT_NOTE_NO_FIGURE)
  })
  test('the panel draws the note from the answered sentence: a figure says the service filled it in, none says no value was', () => {
    const withFigure = body(view(reply()))
    assert.ok(withFigure.includes(TEXT) && withFigure.includes(DECISION_EXACT_NOTE))
    assert.ok(!withFigure.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    const without = body(view(reply({ explanation: NO_FIGURE_TEXT })))
    assert.ok(without.includes(NO_FIGURE_TEXT) && without.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    assert.ok(!without.includes(DECISION_EXACT_NOTE))
    assert.match(without, /Net 40\.00 · Tax 3\.20 · Total 43\.20 USD/)
  })
  test('the note is decided by the sentence, not by the status line, which has no digit either way', () => {
    // The status line under the headline is the same for both answers and holds no digit: if the
    // panel were wired to it, the figure answer would get the "no value" note.
    const a = view(reply())
    const b = view(reply({ explanation: NO_FIGURE_TEXT }))
    assert.equal(a.sentence, b.sentence)
    assert.equal(sentenceHasFigure(a.sentence), false)
    assert.ok(body(a).includes(DECISION_EXACT_NOTE))
  })
  test('with no answer there is no exact block, and so no note', () => {
    for (const v of [null, view(reply({ status: 'ABSTAINED' })), view(review('AI_EXPLANATION_NOT_SUPPORTED'))]) {
      const html = body(v)
      assert.ok(!html.includes(DECISION_EXACT_NOTE) && !html.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    }
  })
  test('the old status line no longer makes a claim about figures', () => {
    assert.ok(!/filled in by the service/.test(view(reply()).sentence))
    assert.equal(view(reply()).sentence, 'Read it against the exact result above. The AI did not write any figure.')
  })
})

describe('the panel source', () => {
  const read = (f) => readFileSync(join(process.cwd(), 'src', 'pages', 'determine', f), 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '')
  test('prints no status, reason code or error text, and calls the SDK once per attempt with a signal', () => {
    const src = read('DecisionExplainPanel.tsx')
    assert.ok(!/reasonCode|reviewReason|\.status\b|\.message\b/.test(src))
    assert.match(src, /ztax\.explainDecision\(decisionId, controller\.signal\)/)
    assert.match(src, /controller\.abort\(\)/)
    assert.match(src, /if \(controller\.signal\.aborted\) return/)
  })
  test('it takes focus, closes on Escape pressed inside it, and gives focus back to the button', () => {
    const src = read('DecisionExplainPanel.tsx')
    assert.match(src, /panelRef\.current\?\.focus\(\)/)
    assert.match(src, /panel\.addEventListener\('keydown'/)
    assert.match(src, /e\.key === 'Escape'/)
    assert.match(src, /buttonRef\.current\?\.focus\(\)/)
  })
  test('Try again keeps focus in the panel instead of letting it fall to the page', () => {
    // No DOM here, so this reads the source: the focus call must be inside retry(), before the state resets.
    const src = read('DecisionExplainPanel.tsx')
    const retry = /const retry = \(\) => \{([\s\S]*?)\n {2}\}/.exec(src)
    assert.ok(retry !== null, 'retry() is found')
    assert.match(retry[1], /panelRef\.current\?\.focus\(\)/)
    assert.ok(retry[1].indexOf('focus()') < retry[1].indexOf('setPhase'))
  })
  test('the page mounts it under the engine result with the loaded decision id', () => {
    const src = read('DecisionTab.tsx')
    assert.ok(src.indexOf('<DeterminationCard') < src.indexOf('<DecisionExplainCard decisionId={d.id}'))
  })
  test('the panel reads no figure from the service reply: the figures it shows come from the document', () => {
    assert.ok(!/reply\./.test(read('DecisionExplainPanel.tsx')))
  })
})

// A 429 means the service answered and asked the person to wait. The decision screen reuses the
// obligation view's words, so it must say the same thing, without the words "obligation" or "row".
describe('too many requests (429) on a decision', () => {
  const limited = (extra = {}, reasonCode = 'RATE_LIMITED') =>
    ({ kind: 'failure', error: Object.assign(new Error(`POST failed ${MARKER}`), { status: 429, reasonCode, ...extra }) })

  test('with a retryAfter of 30 seconds it says how long to wait', () => {
    const v = view(limited({ retryAfter: 30 }))
    assert.equal(v.state, 'failed')
    assert.equal(v.headline, 'Too many requests')
    assert.equal(v.sentence, 'Too many requests. Wait about 30 seconds, then try again.')
    assert.equal(v.explanation, null)
    assert.deepEqual(v.citedIds, [])
  })
  test('with no retryAfter it uses the classification screen\'s sentence', () => {
    assert.equal(view(limited()).sentence, TOO_MANY_SENTENCE)
    assert.equal(view(limited()).headline, 'Too many requests')
  })
  test('a retryAfter that is zero, negative, not finite, too long or not a number gives the same sentence', () => {
    for (const retryAfter of [0, -1, Number.NaN, Number.POSITIVE_INFINITY, 100000, '30', null, undefined, {}]) {
      assert.equal(view(limited({ retryAfter })).sentence, TOO_MANY_SENTENCE, String(retryAfter))
    }
  })
  test('a person may try again, and the panel offers the button', () => {
    const v = view(limited({ retryAfter: 30 }))
    assert.equal(v.retry, true)
    const html = body(v)
    assert.match(html, /Too many requests/)
    assert.match(html, /Wait about 30 seconds, then try again\./)
    assert.match(html, /Try again/)
  })
  test('it shows no status, no reason code, no error text, no "obligation" or "row", and not the other wordings', () => {
    for (const e of [limited({ retryAfter: 30 }), limited(), limited({ retryAfter: 0 })]) {
      const v = view(e)
      const shown = `${v.headline} ${v.sentence}`
      assert.ok(!shown.includes(MARKER) && !/429|RATE_LIMITED|[A-Z]{2,}_[A-Z_]+/.test(shown), shown)
      assert.ok(!/obligation|\brow\b|reach|had a problem|could not be read/i.test(shown), shown)
    }
  })
  test('the other failures are as they were', () => {
    assert.equal(view(apiError(500, 'INTERNAL_ERROR')).headline, 'The service had a problem')
    assert.equal(view(apiError(503, 'UNAVAILABLE')).headline, 'Explanations are not available here')
    assert.equal(view(apiError(404, 'NOT_FOUND')).headline, 'This decision was not found')
    assert.equal(view({ kind: 'failure', error: Object.assign(new Error('x'), { status: undefined, cause: new TypeError('Failed to fetch') }) }).headline,
      'The service could not be reached')
    for (const status of [500, 503, 404]) {
      const withHeader = view({ kind: 'failure', error: Object.assign(new Error('x'), { status, reasonCode: 'X_CODE', retryAfter: 30 }) })
      assert.equal(withHeader.sentence, view(apiError(status)).sentence)
    }
  })
})
