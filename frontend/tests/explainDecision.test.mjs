import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import {
  AI_LABEL, DECISION_EXACT_NOTE, DECISION_EXACT_NOTE_NO_FIGURE, DECISION_EXPLAIN_ESCALATION_LINE,
  DECISION_EXPLAIN_SOURCE_LINE, DECISION_MORE_DETAILS, DECISION_WHY_HEADING, DECISION_WHY_LINE, DECISION_WORDING_HEADING,
  DECISION_WORDING_LINE,
} from '../src/components/ai/aiLabel.ts'
import { DecisionExplainCard, DecisionExplainLayout, DecisionExplainPanel } from '../src/pages/determine/DecisionExplainPanel.tsx'
import { DecisionExplanationBody } from '../src/pages/determine/DecisionExplanationBody.tsx'
import { DecisionWhy } from '../src/pages/determine/DecisionWhy.tsx'
import { figureTiles, isCreditNote, outcomeOf, ruleLines, treatedWords } from '../src/pages/determine/explainCardRows.ts'
import { placeInWords, ratePercent } from '../src/pages/determine/explainPlainWords.ts'
import { whyOf } from '../src/pages/determine/explainWhyRows.ts'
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
    const details = html.slice(html.indexOf('zx-more'))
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
    const visible = html.slice(0, html.indexOf('zx-more')).replace(/<[^>]+>/g, ' ')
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
const more = (v) => { const html = body(v); return html.slice(html.indexOf('zx-more')) }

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

// The Why section: what the engine recorded, said apart from the AI's wording.
const SRC = 'SRC-ZOIKO-TRAINING-0001'
const comp = (over = {}) => ({
  id: 'xt.voice-tax', version: '2026-01-01', name: 'Voice tax', treatment: 'CUSTOMER_CHARGE', rateKind: 'AD_VALOREM',
  rate: '0.08', base: '40.00', amount: '3.20', charged: '3.20', source: SRC, citation: 'Training rule: 8% of the voice base.', ...over,
})
const whyDoc = (components, item = {}, currency = 'USD') => ({
  currency, state: 'RESOLVED', trace: [],
  totals: { net: '40.00', customerTax: '3.20', customerTotal: '43.20', providerAccrual: '0.00', reverseCharge: '0.00' },
  items: [{ key: 'v', service: 'MOBILE_VOICE', customerRole: 'B2C', supply: 'DOMESTIC', placeOfSupply: 'jurisdiction:xt', components, ...item }],
})
const rowsOf = (doc, n = 0) => Object.fromEntries(whyOf(doc)[0].rules[n].facts.map((f) => [f.label, f.value]))
const factsOf = (doc) => Object.fromEntries(whyOf(doc)[0].facts.map((f) => [f.label, f.value]))
const whyHtml = (doc) => renderToStaticMarkup(createElement(DecisionWhy, { document: doc }))

describe('the Why section says only what the engine recorded', () => {
  test('a zero-rated rule: the recorded reason, and the rate and base as stored', () => {
    const doc = whyDoc([comp({ id: 'xt.data-tax', name: 'Data tax', rate: '0', base: '50.00', amount: '0.00', charged: '0.00', legalReason: 'ZERO_RATED' })])
    const r = rowsOf(doc)
    assert.equal(r['How it was worked out'], 'A rate of 0% on a base of 50.00')
    assert.equal(r.Outcome, 'Zero rated: the engine recorded this as zero rated.')
    assert.ok(!('Who bears it' in r), 'a rule that charges nothing has no one who bears it')
    assert.ok(whyHtml(doc).includes('Zero rated: the engine recorded this as zero rated.'))
    assert.equal(ruleLines(doc)[0].treated, 'Zero rated')
  })
  test('an exempt rule: the certificate type and what it would have been, and never the certificate id', () => {
    const doc = whyDoc([comp({ treatment: 'EXEMPT', base: undefined, amount: '0.00', charged: '0.00', legalReason: 'EXEMPT',
      exemption: { certificate: 'CERT-1', type: 'RESALE', assessed: '3.20' } })])
    const r = rowsOf(doc)
    assert.equal(r.Outcome, 'Exempt: a certificate of type resale applied. Without it the charge would have been 3.20 USD.')
    assert.equal(r['How it was worked out'], 'A rate of 8%')
    assert.ok(!('Who bears it' in r))
    assert.ok(!whyHtml(doc).includes('CERT-1'))
    assert.equal(ruleLines(doc)[0].treated, 'Exempt')
    // Exempt with no certificate recorded: the engine's own word, and no certificate is claimed.
    const bare = rowsOf(whyDoc([comp({ treatment: 'EXEMPT', legalReason: 'EXEMPT' })]))
    assert.equal(bare.Outcome, 'Exempt: the engine recorded this as exempt.')
    assert.ok(!('Who bears it' in bare))
  })
  test('an out-of-scope rule is not taxed: no rate, no base, no one who bears it, and the table says so', () => {
    const doc = whyDoc([comp({ id: 'us-ca.telecom-untaxed', name: 'No state tax on these telecommunications services (California)',
      rate: '0', base: '100.00', amount: '0.00', charged: '0.00', legalReason: 'OUT_OF_SCOPE' })])
    const r = rowsOf(doc)
    assert.equal(r.Outcome, 'Not taxed: the engine recorded this as out of scope.')
    assert.ok(!('How it was worked out' in r) && !('Who bears it' in r))
    assert.equal(ruleLines(doc)[0].treated, 'Not taxed (out of scope)')
    const html = body(view(reply()), null, doc)
    assert.ok(html.includes('Not taxed (out of scope)') && !html.includes('Charged to the customer'))
    // On a credit note too, for a rule that would otherwise be a customer charge.
    assert.equal(ruleLines(whyDoc([comp({ legalReason: 'OUT_OF_SCOPE', base: '-100.00', amount: '0.00' })]))[0].treated, 'Not taxed (out of scope)')
  })
  test('a recorded outcome is said only where the engine recorded it, and a charge or a cost stays what it is', () => {
    assert.equal(outcomeOf({ treatment: 'CUSTOMER_CHARGE' }), null)
    assert.equal(outcomeOf({ treatment: 'CUSTOMER_CHARGE', legalReason: 'ZERO_RATED' }), 'ZERO_RATED')
    assert.equal(outcomeOf({ treatment: 'PROVIDER_COST', legalReason: 'ZERO_RATED' }), null)
    // A provider cost or a reverse charge stays what it is, even when the engine also recorded a
    // legal reason on it: a cost to the provider is never "not taxed".
    assert.equal(outcomeOf({ treatment: 'PROVIDER_COST', legalReason: 'OUT_OF_SCOPE' }), null)
    assert.equal(outcomeOf({ treatment: 'REVERSE_CHARGE', legalReason: 'OUT_OF_SCOPE' }), null)
    assert.equal(ruleLines(whyDoc([comp()]))[0].treated, 'Charged to the customer')
    assert.equal(ruleLines(whyDoc([comp({ treatment: 'PROVIDER_COST' })]))[0].treated, 'A cost to the provider')
    assert.equal(ruleLines(whyDoc([comp({ treatment: 'PROVIDER_COST', legalReason: 'OUT_OF_SCOPE' })]))[0].treated, 'A cost to the provider')
    assert.equal(ruleLines(whyDoc([comp({ treatment: 'REVERSE_CHARGE', legalReason: 'ZERO_RATED' })]))[0].treated, 'Reverse charge: the customer accounts for it')
    const html = whyHtml(whyDoc([comp({ legalReason: 'ZERO_RATED' }), comp({ legalReason: 'OUT_OF_SCOPE' }), comp({ treatment: 'EXEMPT', legalReason: 'EXEMPT' })]))
    assert.ok(!/because/i.test(html))
  })
  test('a rate is shown as a percentage by moving the decimal point in its string, with nothing worked out', () => {
    const cases = [['0.09', '9%'], ['0.05', '5%'], ['0.0725', '7.25%'], ['0.075', '7.5%'], ['0.10', '10%'], ['0.002', '0.2%'],
      ['0', '0%'], ['0.00', '0%'], ['1', '100%'], ['1.5', '150%'], ['0.25', '25%'], ['-0.05', '-5%'], ['-0', '0%'], ['0.123456789', '12.3456789%']]
    for (const [rate, shown] of cases) assert.equal(ratePercent(rate), shown, rate)
    // Not a plain decimal: kept as stored.
    for (const odd of ['1e-2', '9%', 'abc', '', '.5']) assert.equal(ratePercent(odd), odd)
    const how = rowsOf(whyDoc([comp({ rate: '0.09', base: '100.00' })]))['How it was worked out']
    assert.equal(how, 'A rate of 9% on a base of 100.00')
    // A fixed charge is money, not a proportion: it stays as stored.
    assert.equal(rowsOf(whyDoc([comp({ rateKind: 'SPECIFIC', rate: '0.75', base: undefined, unit: 'LINE' })]))['How it was worked out'], 'A fixed charge of 0.75 USD per line')
  })
  test('a fixed charge is a charge, never a rate on a base', () => {
    const per = rowsOf(whyDoc([comp({ rateKind: 'SPECIFIC', rate: '0.75', base: undefined, unit: 'LINE', amount: '0.75', citation: 'Training rule: 0.75 per eligible active line.' })]))
    assert.equal(per['How it was worked out'], 'A fixed charge of 0.75 USD per line')
    const flat = rowsOf(whyDoc([comp({ rateKind: 'FLAT', rate: '5.00', base: '40.00', amount: '5.00' })]))
    assert.equal(flat['How it was worked out'], 'A fixed charge of 5.00 USD')
    assert.ok(!/base|rate of/i.test(flat['How it was worked out']))
  })
  test('a reverse charge to a business abroad: who bought, the supply and the place, and who accounts for it', () => {
    const doc = whyDoc([comp({ id: 'xw.vat', name: 'XW value added tax', treatment: 'REVERSE_CHARGE', rate: '0.25', base: '100.00', amount: '25.00', charged: '0.00', citation: 'Training rule: 25%.' })],
      { customerRole: 'B2B', supply: 'CROSS_BORDER', placeOfSupply: 'jurisdiction:xw' }, 'EUR')
    assert.deepEqual(factsOf(doc), { 'Who bought': 'A business customer', Supply: 'Cross-border', 'Place of supply': 'xw' })
    assert.equal(rowsOf(doc)['Who bears it'], 'The customer accounts for it (reverse charge)')
    assert.ok(!('Outcome' in rowsOf(doc)), 'no reason was recorded, so none is given')
    const html = whyHtml(doc)
    for (const w of ['A business customer', 'Cross-border', '>xw<']) assert.ok(html.includes(w), w)
    assert.ok(!html.includes('jurisdiction:'))
  })
  test('a cost to the provider says it is not on the customer\'s document', () => {
    const doc = whyDoc([comp({ id: 'xt.sector', name: 'Sector contribution', treatment: 'PROVIDER_COST', rate: '0.02', amount: '0.80', charged: '0.00',
      citation: 'Training rule: 2% of voice regulatory revenue, borne by the provider; no customer recovery.' })])
    assert.equal(rowsOf(doc)['Who bears it'], "The provider: it is not on the customer's document")
    assert.equal(rowsOf(doc)['How it was worked out'], 'A rate of 2% on a base of 40.00')
  })
  test('a credit note reads as credited, in the Why section and in the table, and the figures stay as stored', () => {
    const doc = whyDoc([
      comp({ base: '-40.00', amount: '-3.20', charged: '-3.20' }),
      comp({ id: 'xt.sector', name: 'Sector contribution', treatment: 'PROVIDER_COST', rate: '0.02', base: '-40.00', amount: '-0.80', charged: '0.00' }),
      comp({ id: 'xt.emergency', name: 'Emergency charge', rateKind: 'SPECIFIC', rate: '0.75', base: undefined, unit: 'LINE', amount: '-0.75', charged: '-0.75' }),
    ])
    assert.equal(isCreditNote(doc), true)
    assert.equal(isCreditNote(whyDoc([comp()])), false)
    assert.equal(isCreditNote(whyDoc([comp({ base: '-0.00', amount: '0.00' })])), false)
    assert.equal(rowsOf(doc, 0)['How it was worked out'], 'A rate of 8% on a credited base of -40.00')
    assert.equal(rowsOf(doc, 0)['Who bears it'], 'The customer: it is credited back on the credit note')
    assert.equal(rowsOf(doc, 2)['How it was worked out'], 'A fixed charge of 0.75 USD per line, credited')
    assert.equal(treatedWords('CUSTOMER_CHARGE', true), 'Credited to the customer')
    assert.equal(treatedWords('CUSTOMER_CHARGE'), 'Charged to the customer')
    const html = body(view(reply()), null, doc)
    assert.ok(html.includes('Credited to the customer') && html.includes('Credited: a cost to the provider'))
    assert.ok(!html.includes('Charged to the customer'))
    assert.match(html, /class="zx-amount mono">-3\.20 USD</)
  })
  test('nothing is guessed: what the decision does not hold is left out, and "because" appears only for a recorded reason', () => {
    const bare = { id: 'xt.x', version: '2026-01-01', treatment: 'CUSTOMER_CHARGE', amount: '1.00' }
    const doc = { currency: 'USD', state: 'RESOLVED', trace: [], items: [{ key: 'v', service: 'MOBILE_VOICE', components: [bare] }] }
    assert.deepEqual(whyOf(doc)[0].facts, [])
    assert.deepEqual(rowsOf(doc), { 'Who bears it': 'The customer: it is on the invoice' })
    const html = whyHtml(doc)
    assert.ok(!/because|undefined|null|How it was worked out|Rule note|Source|Outcome/i.test(html))
    // A reason code the screen has no words for is said as recorded, not as a cause.
    const odd = rowsOf(whyDoc([comp({ legalReason: 'SOMETHING_ELSE' })])).Outcome
    assert.equal(odd, 'Recorded by the engine as something else.')
    // No rate means no "how": the figure is never worked out from the amount and the base.
    assert.ok(!('How it was worked out' in rowsOf(whyDoc([comp({ rate: undefined })]))))
    assert.ok(!('How it was worked out' in rowsOf(whyDoc([comp({ rateKind: 'SOMETHING_NEW' })]))))
    // An item with nothing to say and no rules adds nothing.
    assert.deepEqual(whyOf({ ...doc, items: [{ key: 'z', service: 'MOBILE_DATA', components: [] }] }), [])
    assert.equal(whyHtml({ ...doc, items: [] }), '')
  })
  test('the rule note and the source are shown exactly as recorded, with figures, symbols and all', () => {
    const doc = whyDoc([comp({ citation: 'Training rule B: 5% of net plus A. See "A" & §186-e <ok>.' })])
    const r = rowsOf(doc)
    assert.equal(r['Rule note'], 'Training rule B: 5% of net plus A. See "A" & §186-e <ok>.')
    assert.equal(r.Source, SRC)
    const html = whyHtml(doc)
    assert.ok(html.includes('Training rule B: 5% of net plus A. See &quot;A&quot; &amp; §186-e &lt;ok&gt;.'))
    assert.ok(html.includes(`<dd class="mono">${SRC}</dd>`))
    // The note is prose: exactly as recorded, but not in the fixed-width face the ids use.
    assert.ok(html.includes('<dd>Training rule B:') && !html.includes('<dd class="mono">Training'))
  })
  test('each rule is folded away by default, under a heading that says the engine wrote it and not the AI', () => {
    const html = whyHtml(whyDoc([comp(), comp({ id: 'xt.sector', name: 'Sector', treatment: 'PROVIDER_COST' })]))
    assert.equal(count(html, '<details class="zx-why-rule">'), 2)
    assert.ok(!/<details[^>]* open/.test(html))
    assert.ok(html.includes(`<h2 class="ztax-card-title">${DECISION_WHY_HEADING}</h2>`) && html.includes(DECISION_WHY_LINE))
    assert.ok(/not AI wording/.test(DECISION_WHY_LINE) && /engine/.test(DECISION_WHY_HEADING))
    assert.equal(count(html, DECISION_WHY_LINE), 1)
    assert.equal(count(html, 'class="zx-why"'), 1)
  })
  test('no raw code is shown, and a service with no word is said in words', () => {
    const doc = whyDoc([comp({ legalReason: 'ZERO_RATED' }), comp({ id: 'a.b', treatment: 'REVERSE_CHARGE' }), comp({ id: 'a.c', treatment: 'PROVIDER_COST' }), comp({ id: 'a.d', treatment: 'EXEMPT' })],
      { service: 'FIXED_BROADBAND', customerRole: 'UNDETERMINED', supply: 'CROSS_BORDER' })
    const html = whyHtml(doc)
    assert.ok(!/CUSTOMER_CHARGE|PROVIDER_COST|REVERSE_CHARGE|EXEMPT|ZERO_RATED|FIXED_BROADBAND|UNDETERMINED|CROSS_BORDER|B2B|B2C/.test(html.replace(/<span class="zx-rule-id[^>]*>[^<]*<\/span>/g, '')))
    assert.ok(html.includes('Fixed broadband') && html.includes('Not determined'))
  })
  test('many rules over several services: every rule has its own fold, in order, with a key of its own', () => {
    const doc = many(6)
    const services = whyOf(doc)
    assert.equal(services.length, 4)
    assert.equal(services.reduce((n, s) => n + s.rules.length, 0), 24)
    assert.equal(new Set(services.flatMap((s) => s.rules.map((r) => r.key))).size, 24)
    assert.equal(count(whyHtml(doc), '<details class="zx-why-rule">'), 24)
  })
  test('the source does no arithmetic, no rounding and no percent conversion, and the style stacks on a narrow screen', () => {
    const dir = join(process.cwd(), 'src', 'pages', 'determine')
    const src = readFileSync(join(dir, 'explainWhyRows.ts'), 'utf8')
    assert.ok(!/parseFloat|Number\(|parseInt|toFixed|BigInt|Math\.|\*\s*100|toLocale|Intl\./.test(src))
    assert.ok(!/['"`]%|%['"`]/.test(src.replace(/\/\*[\s\S]*?\*\//g, '')))
    // The decimal shift is string work only: no floating point, no integer parsing, no arithmetic on the rate.
    const plain = readFileSync(join(dir, 'explainPlainWords.ts'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
    assert.ok(!/parseFloat|Number\(|parseInt|toFixed|BigInt|Math\.|\*\s*100|\*\s*0\.|toLocale/.test(plain))
    const css = readFileSync(join(dir, 'explainCard.css'), 'utf8')
    assert.match(css, /@media \(max-width: 560px\) \{\s*\/\*[^*]*\*\/\s*\.zx-why \.zx-why-facts \{\s*grid-template-columns: minmax\(0, 1fr\)/)
    assert.ok(!/border:\s*1px/.test(css) && !/border/.test(whyHtml(whyDoc([comp()]))))
  })
})

describe('the Why section shows whether or not the AI answers, once, and calls nothing', () => {
  const doc = whyDoc([comp(), comp({ id: 'xt.sector', name: 'Sector contribution', treatment: 'PROVIDER_COST' })])
  const layout = (over) => renderToStaticMarkup(createElement(DecisionExplainLayout,
    { decisionId: ID, document: doc, held: { kind: 'none' }, open: false, onOpen() {}, onClose() {}, ...over }))
  const once = (html) => { assert.equal(count(html, 'class="zx-why"'), 1); assert.equal(count(html, DECISION_WHY_HEADING), 1) }
  const folded = (html) => { assert.equal(count(html, '<details class="zx-why-rule">'), 2); assert.ok(!/<details[^>]* open/.test(html)) }

  test('before Explain is pressed, with the button showing: the Why is there, once, and folded', () => {
    const html = layout({})
    assert.match(html, /Explain the rules<\/button>/)
    once(html); folded(html)
    // The button comes first; the Why follows it.
    assert.ok(html.indexOf('Explain the rules</button>') < html.indexOf('zx-why'))
  })
  test('while the explanation held for the decision is being looked for, the Why is already there', () => {
    const html = layout({ held: { kind: 'checking' } })
    assert.match(html, /Looking for an explanation already made/)
    assert.ok(!html.includes('</button>'))
    once(html); folded(html)
  })
  test('while the AI is asked: the card says so, and the Why is there, once', () => {
    const html = layout({ open: true })
    assert.match(html, /Asking the AI…/)
    once(html); folded(html)
  })
  test('with an answer: the answer and the Why, each once', () => {
    const held = view(reply())
    const html = layout({ open: true, held: { kind: 'held', view: held } })
    assert.ok(html.includes(TEXT) && html.includes('zx-tiles'))
    once(html); folded(html)
  })
  test('the AI card draws no Why for any ending, so it can never be twice: refused, review, abstained, rate limited, error', () => {
    const endings = [
      review('AI_EXPLANATION_REPLY_UNUSABLE'), review('AI_GATEWAY_UNAVAILABLE'),
      { kind: 'reply', reply: { decisionId: ID, status: 'REFUSED', citedIds: [], authoritative: false } },
      { kind: 'reply', reply: { decisionId: ID, status: 'ABSTAINED', citedIds: [], authoritative: false } },
      apiError(429), apiError(403), apiError(404), apiError(500), apiError(503),
      { kind: 'failure', error: new Error('network down') },
    ]
    for (const ending of endings) {
      const v = view(ending)
      assert.ok(!body(v, null, doc).includes('zx-why'), v.state)
      assert.equal(count(card(v, doc), 'zx-why'), 0, v.state)
    }
    assert.ok(!body(null, viewOfExplanationWaiting(SLOW_AFTER_MS + 1), doc).includes('zx-why'))
  })
  test('a decision that holds nothing to say draws no empty card', () => {
    const html = layout({ document: { ...doc, items: [] } })
    assert.ok(!html.includes('zx-why') && !html.includes(DECISION_WHY_HEADING))
  })
  test('the place of supply is a name the screen already holds, else the engine\'s code without its prefix', () => {
    assert.ok(whyHtml(doc).includes('<dd class="mono">xt</dd>'))
    assert.ok(!whyHtml(doc).includes('jurisdiction:'))
    const named = (id) => placeInWords(id)
    assert.deepEqual(named('jurisdiction:us-ca'), { value: 'California', mono: false })
    assert.deepEqual(named('jurisdiction:ca-bc'), { value: 'British Columbia', mono: false })
    assert.deepEqual(named('jurisdiction:us'), { value: 'United States', mono: false })
    assert.deepEqual(named('jurisdiction:de'), { value: 'Germany', mono: false })
    // No name is held for a city, a county or a made-up territory, and none is invented: the code, as stored.
    assert.deepEqual(named('jurisdiction:us-ca-los-angeles'), { value: 'us-ca-los-angeles', mono: true })
    assert.deepEqual(named('jurisdiction:us-nc-mcdowell-county'), { value: 'us-nc-mcdowell-county', mono: true })
    assert.deepEqual(named('jurisdiction:xq-st'), { value: 'xq-st', mono: true })
    assert.deepEqual(named('jurisdiction:xt'), { value: 'xt', mono: true })
    assert.deepEqual(named('us-ca'), { value: 'California', mono: false })
    const la = whyHtml(whyDoc([comp()], { placeOfSupply: 'jurisdiction:us-ca-los-angeles' }))
    assert.ok(la.includes('<dd class="mono">us-ca-los-angeles</dd>') && !la.includes('jurisdiction:'))
    const ca = whyHtml(whyDoc([comp()], { placeOfSupply: 'jurisdiction:us-ca' }))
    assert.ok(ca.includes('<dd>California</dd>'))
  })
  test('in the source: it is mounted once, outside the button-or-panel choice, and it holds no state and calls nothing', () => {
    const dir = join(process.cwd(), 'src', 'pages', 'determine')
    const panel = readFileSync(join(dir, 'DecisionExplainPanel.tsx'), 'utf8')
    assert.equal(count(panel, '<DecisionWhy '), 1)
    const choice = panel.slice(panel.indexOf('{open ? ('), panel.indexOf('<DecisionWhy '))
    assert.ok(/\n {4}\)\}\n\s*$/.test(choice), 'the choice is closed before the Why')
    assert.ok(!readFileSync(join(dir, 'DecisionExplanationBody.tsx'), 'utf8').includes('DecisionWhy'))
    const why = readFileSync(join(dir, 'DecisionWhy.tsx'), 'utf8')
    assert.ok(!/platform\/client|useState|useEffect|useRef|fetch\(|ztax\.|explainDecision|getDecisionExplanation|onClick/.test(why.replace(/\/\*[\s\S]*?\*\//g, '')))
    // The page mounts the card (and so the Why) in one place only.
    assert.equal(count(readFileSync(join(dir, 'DecisionTab.tsx'), 'utf8'), '<DecisionExplainCard'), 1)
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
