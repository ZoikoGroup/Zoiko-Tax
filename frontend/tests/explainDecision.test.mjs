import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import {
  AI_LABEL, DECISION_EXACT_NOTE, DECISION_EXACT_NOTE_NO_FIGURE, DECISION_EXPLAIN_ESCALATION_LINE,
  DECISION_EXPLAIN_SOURCE_LINE, DECISION_MORE_DETAILS, DECISION_WORDING_HEADING, DECISION_WORDING_LINE,
} from '../src/components/ai/aiLabel.ts'
import { DecisionExplainCard, DecisionExplainPanel } from '../src/pages/determine/DecisionExplainPanel.tsx'
import { DecisionExplanationBody } from '../src/pages/determine/DecisionExplanationBody.tsx'
import { figureTiles, ruleLines, treatedWords } from '../src/pages/determine/explainCardRows.ts'
import {
  exactNoteFor, HELD_EXPLANATION_LINE, sentenceHasFigure, viewOfDecisionExplanation, viewOfHeldExplanation,
} from '../src/pages/determine/viewOfDecisionExplanation.ts'
import { viewOfExplanationWaiting } from '../src/pages/obligations/viewOfExplanation.ts'
import { SLOW_AFTER_MS, TOO_MANY_SENTENCE } from '../src/pages/intelligence/viewOfProposal.ts'

const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e02'
const TEXT = 'The rule xt.voice-tax charged 3.20 USD.'
const MARKER = 'raw-error-marker-text'
const DOC = {
  currency: 'USD', state: 'RESOLVED', trace: [],
  totals: { net: '40.00', customerTax: '3.20', customerTotal: '43.20', providerAccrual: '0.80', reverseCharge: '0.00' },
  items: [{
    key: 'v', service: 'MOBILE_VOICE',
    components: [
      { id: 'xt.voice-tax', version: '2026-01-01', name: 'Voice tax', treatment: 'CUSTOMER_CHARGE', amount: '3.20' },
      { id: 'xt.sector', version: '2026-01-01', name: 'Sector contribution', treatment: 'PROVIDER_COST', amount: '0.80' },
    ],
  }],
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
const body = (v, slow = null, document = DOC) =>
  renderToStaticMarkup(createElement(DecisionExplanationBody, { view: v, slow, shownElapsed: v?.elapsed ?? null, document, onRetry() {}, onClose() {} }))
const card = (held, document = DOC) => renderToStaticMarkup(createElement(DecisionExplainPanel, { decisionId: ID, document, held, onClose() {} }))
const count = (html, needle) => html.split(needle).length - 1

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
  test('answered: tiles, the rules table, the wording, one short line, and the other notes folded away, in that order', () => {
    const html = body(view(reply()))
    const at = (x) => html.indexOf(x)
    assert.ok(at('zx-tiles') > 0 && at('<table') > at('zx-tiles'))
    assert.ok(at(DECISION_WORDING_HEADING) > at('</table>') && at(TEXT) > at(DECISION_WORDING_HEADING))
    assert.ok(at(DECISION_WORDING_LINE) > at(TEXT))
    assert.ok(at(`<summary>${DECISION_MORE_DETAILS}</summary>`) > at(DECISION_WORDING_LINE))
    assert.match(html, /role="status" aria-live="polite"/)
  })
  test('the other notes are all in "More details", each said once', () => {
    const html = body(view(reply()))
    const details = html.slice(html.indexOf('<details'))
    for (const note of [AI_LABEL, DECISION_EXACT_NOTE, DECISION_EXPLAIN_SOURCE_LINE, DECISION_EXPLAIN_ESCALATION_LINE]) {
      assert.equal(count(html, note), 1, note)
      assert.ok(details.includes(note), note)
    }
    assert.match(details, /call-id-1/)
    assert.match(details, new RegExp(`Cited decision`))
    assert.equal(count(html, DECISION_WORDING_LINE), 1)
    assert.equal(count(html, 'Think this is wrong?'), 1)
    // The status line the view carries is not drawn: the short line and the notes already say it.
    assert.ok(!html.includes('Read it against the exact result above'))
    assert.ok(!/flag/i.test(html))
  })
  test('the visible card has no label of its own for the notes: only the heading, the short line and the details', () => {
    const html = body(view(reply()))
    const visible = html.slice(0, html.indexOf('<details')).replace(/<[^>]+>/g, ' ')
    assert.ok(!visible.includes(AI_LABEL) && !visible.includes(DECISION_EXACT_NOTE) && !visible.includes(DECISION_EXPLAIN_SOURCE_LINE))
    assert.ok(visible.includes(DECISION_WORDING_LINE))
  })
  test('no bordered box holds another: no result block, no stepper and no inline border inside the answer', () => {
    const html = body(view(reply()))
    assert.ok(!/ztax-intel-result-block|ztax-stepper|border/.test(html))
  })
  test('a test runtime is flagged before the figures and the text are read; an unknown source is folded away', () => {
    const test = body(view(reply({ provenance: { useCase: 'explain-decision-rules', invocationId: 'c', modelProfile: 'model:fake-v1', providerProfile: 'provider:fake' } })))
    assert.ok(test.indexOf('role="note"') > -1 && test.indexOf('role="note"') < test.indexOf('zx-tiles'))
    const none = body(view(reply()))
    assert.ok(none.indexOf('zx-tiles') < none.indexOf('<details'))
  })
  test('asking, slow, abstained, review and refused show no sentence, no figures and no label', () => {
    const states = [null, view(reply({ status: 'ABSTAINED' })), view(review('AI_EXPLANATION_NOT_SUPPORTED')), view(apiError(403, 'AI_KILL_SWITCH_ENGAGED')), view(apiError(403, 'FORBIDDEN'))]
    for (const v of states) {
      const html = body(v)
      assert.ok(!html.includes(TEXT) && !html.includes('43.20') && !html.includes('<table') && !html.includes(DECISION_WORDING_HEADING) && !html.includes(DECISION_WORDING_LINE))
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
    // The time (here, the held line) is said once, small, in the card's title row, not in the body.
    const html = card(v)
    assert.equal(count(html, HELD_EXPLANATION_LINE), 1)
    assert.ok(html.indexOf(HELD_EXPLANATION_LINE) < html.indexOf('zx-tiles'))
    assert.ok(html.indexOf('Explain the rules (AI)') < html.indexOf(HELD_EXPLANATION_LINE))
    assert.ok(!body(v).includes(HELD_EXPLANATION_LINE))
  })
  test('anything else is not shown unasked: the person keeps the button', () => {
    assert.equal(viewOfHeldExplanation(review('AI_EXPLANATION_REPLY_UNUSABLE').reply, ID), null)
    assert.equal(viewOfHeldExplanation({ decisionId: ID, status: 'ABSTAINED', reviewReason: 'AI_EXPLANATION_ABSTAINED', citedIds: [], authoritative: false }, ID), null)
    assert.equal(viewOfHeldExplanation(null, ID), null)
  })
})

const NO_FIGURE_TEXT = 'The voice part is charged to the customer and the sector contribution is a cost to the provider, in USD.'
const more = (v) => { const html = body(v); return html.slice(html.indexOf('<details')) }

describe('the note on filled-in figures follows the sentence', () => {
  test('a sentence with a figure says the service filled the figures in, and not that there is none', () => {
    assert.equal(sentenceHasFigure(TEXT), true)
    const html = more(view(reply()))
    assert.ok(html.includes(DECISION_EXACT_NOTE))
    assert.ok(!html.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    assert.match(html, /The AI did not write them\./)
  })
  test('a sentence with no figure says no value was filled in, and does not claim any were', () => {
    assert.equal(sentenceHasFigure(NO_FIGURE_TEXT), false)
    const html = more(view(reply({ explanation: NO_FIGURE_TEXT })))
    assert.ok(html.includes(DECISION_EXACT_NOTE_NO_FIGURE))
    assert.ok(!html.includes(DECISION_EXACT_NOTE))
    assert.match(html, /No value was filled into this sentence by the service\./)
    // The tiles still come from the stored decision.
    assert.match(body(view(reply({ explanation: NO_FIGURE_TEXT }))), /Net<\/dt><dd class="mono">40\.00</)
  })
  test('any digit counts as a figure, including a filled version or a decimal, and a sentence of words does not', () => {
    for (const t of ['It took 3.20.', 'Since 2026-01-01 the rule applies.', 'Total 0.00 USD']) assert.equal(sentenceHasFigure(t), true, t)
    for (const t of ['', 'No numbers here, only USD.', 'The sector contribution is a cost to the provider.']) assert.equal(sentenceHasFigure(t), false, t)
    assert.equal(exactNoteFor('x 1'), DECISION_EXACT_NOTE)
    assert.equal(exactNoteFor('x'), DECISION_EXACT_NOTE_NO_FIGURE)
  })
  test('the note is decided by the sentence, not by the status line, which has no digit either way', () => {
    const a = view(reply())
    const b = view(reply({ explanation: NO_FIGURE_TEXT }))
    assert.equal(a.sentence, b.sentence)
    assert.equal(sentenceHasFigure(a.sentence), false)
    assert.ok(more(a).includes(DECISION_EXACT_NOTE))
  })
  test('with no answer there is no note', () => {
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

// A decision with many rules over several services, a credit note (negative amounts), and long names.
const many = (n) => ({
  currency: 'EUR', state: 'RESOLVED', trace: [],
  totals: { net: '-1250.00', customerTax: '-275.50', customerTotal: '-1525.50', providerAccrual: '-12.00', reverseCharge: '-99.00' },
  items: ['MOBILE_VOICE', 'MOBILE_DATA', 'EQUIPMENT_SALE', 'ROAMING_SPECIAL'].map((service, i) => ({
    key: `line-${i}`, service,
    components: Array.from({ length: n }, (_, j) => ({
      id: `r.${i}.${j}`, version: '2026-01-01', name: j === 0 ? 'A very long rule name that has to wrap on a narrow screen (§186-e)' : `Rule ${i}-${j}`,
      treatment: ['CUSTOMER_CHARGE', 'PROVIDER_COST', 'REVERSE_CHARGE', 'EXEMPT', 'SOMETHING_NEW'][j % 5], amount: j % 2 === 0 ? `-${j}.50` : `${j}.25`,
    })),
  })),
})

describe('the figure tiles and the rules table come from the stored decision', () => {
  test('four tiles: net, customer tax, total with its currency, and provider cost; the strings as held', () => {
    const tiles = figureTiles(DOC)
    assert.deepEqual(tiles.map((t) => [t.label, t.value, t.currency]),
      [['Net', '40.00', null], ['Customer tax', '3.20', null], ['Total', '43.20', 'USD'], ['Provider cost', '0.80', null]])
    const html = body(view(reply()))
    for (const m of [/Net<\/dt><dd class="mono">40\.00</, /Customer tax<\/dt><dd class="mono">3\.20</, /Total<\/dt><dd class="mono">43\.20 USD</, /Provider cost<\/dt><dd class="mono">0\.80</]) assert.match(html, m)
    assert.equal(count(html, 'class="zx-tile"'), 4)
  })
  test('a reverse charge is a fifth tile only when it is not zero; a decision with no totals has no tiles', () => {
    assert.equal(figureTiles({ ...DOC, totals: { ...DOC.totals, reverseCharge: '5.00' } }).length, 5)
    assert.equal(figureTiles({ ...DOC, totals: { ...DOC.totals, reverseCharge: '-0.00' } }).length, 4)
    assert.deepEqual(figureTiles({ ...DOC, totals: undefined }), [])
    assert.ok(!body(view(reply()), null, { ...DOC, totals: undefined }).includes('zx-tiles'))
  })
  test('the table has the four columns and one row for every rule, with the id small under the name', () => {
    const html = body(view(reply()))
    for (const h of ['Service', 'Rule', 'How treated', 'Amount']) assert.ok(html.includes(`>${h}</th>`), h)
    assert.equal(count(html, '<tr>'), 3)
    assert.match(html, /<td>Voice<\/td><td><span class="zx-rule-name">Voice tax<\/span><span class="zx-rule-id mono">xt\.voice-tax<\/span><\/td><td>Charged to the customer<\/td><td class="zx-amount mono">3\.20 USD<\/td>/)
    assert.match(html, /A cost to the provider<\/td><td class="zx-amount mono">0\.80 USD/)
    assert.match(html, /<th scope="col" class="zx-amount">Amount<\/th>/)
  })
  test('the treatment is in plain words and never a raw code', () => {
    assert.equal(treatedWords('CUSTOMER_CHARGE'), 'Charged to the customer')
    assert.equal(treatedWords('PROVIDER_COST'), 'A cost to the provider')
    assert.equal(treatedWords('EXEMPT'), 'Exempt')
    assert.equal(treatedWords('SOMETHING_NEW'), 'Something new')
    assert.equal(treatedWords(''), '—')
    const html = body(view(reply()), null, many(5))
    assert.ok(!/CUSTOMER_CHARGE|PROVIDER_COST|REVERSE_CHARGE|SOMETHING_NEW|MOBILE_VOICE|EQUIPMENT_SALE/.test(html.replace(/<span class="zx-rule-id[^>]*>[^<]*<\/span>/g, '')))
  })
  test('many rules and several services: every rule has a row, in order, with a key of its own', () => {
    const doc = many(6)
    const lines = ruleLines(doc)
    assert.equal(lines.length, 24)
    assert.equal(new Set(lines.map((l) => l.key)).size, 24)
    assert.deepEqual(lines.slice(0, 2).map((l) => l.id), ['r.0.0', 'r.0.1'])
    assert.equal(count(body(view(reply()), null, doc), '<tr>'), 25)
  })
  test('negative amounts and totals are printed as the strings the decision holds, with no arithmetic', () => {
    const html = body(view(reply()), null, many(2))
    assert.match(html, /Net<\/dt><dd class="mono">-1250\.00</)
    assert.match(html, /Total<\/dt><dd class="mono">-1525\.50 EUR</)
    assert.match(html, /Reverse charge<\/dt><dd class="mono">-99\.00</)
    assert.match(html, /class="zx-amount mono">-0\.50 EUR</)
  })
  test('a name with a digit is shown whole, and a missing name falls back to the id, never "undefined"', () => {
    assert.ok(body(view(reply()), null, many(1)).includes('(§186-e)'))
    const noName = { ...DOC, items: [{ key: 'v', components: [{ id: 'xt.x', version: '2026-01-01', treatment: 'EXEMPT', amount: '0.00' }] }] }
    const html = body(view(reply()), null, noName)
    assert.ok(!html.includes('undefined'))
    assert.match(html, /<span class="zx-rule-name">xt\.x<\/span>/)
  })
  test('a decision with no rules still shows the wording and the tiles, and no empty table', () => {
    const html = body(view(reply()), null, { ...DOC, items: [] })
    assert.ok(!html.includes('<table') && html.includes('zx-tiles') && html.includes(TEXT))
  })
  test('the rows and tiles are not read from the AI text', () => {
    const html = body(view(reply({ explanation: 'The rule xt.voice-tax charged 999.99 USD.' })))
    assert.ok(html.includes('3.20 USD') && html.includes('43.20 USD'))
    assert.equal(count(html, '999.99'), 1)
    const src = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'explainCardRows.ts'), 'utf8')
    assert.ok(!/parseFloat|Number\(|parseInt|toFixed|BigInt|Math\./.test(src))
  })
  test('the style file keeps the table inside a scroll area and the tiles wrap, for a narrow screen', () => {
    const css = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'explainCard.css'), 'utf8')
    assert.match(css, /grid-template-columns: repeat\(auto-fit, minmax\(/)
    assert.ok(readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'DecisionExplanationBody.tsx'), 'utf8').includes('ztax-table-scroll'))
    assert.ok(!/border:\s*1px/.test(css))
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
  test('the body prints no status, reason code or error text either', () => {
    const src = read('DecisionExplanationBody.tsx')
    assert.ok(!/reasonCode|reviewReason|\.status\b|\.message\b|reply\./.test(src))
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
