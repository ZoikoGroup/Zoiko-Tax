import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { DECISION_EXACT_NOTE, DECISION_EXACT_NOTE_NO_FIGURE } from '../src/components/ai/aiLabel.ts'
import { DecisionExplanationBody } from '../src/pages/determine/DecisionExplanationBody.tsx'
import { StructuredWording } from '../src/pages/determine/StructuredWording.tsx'
import { exactNoteFor, sentenceHasFigure, viewOfDecisionExplanation } from '../src/pages/determine/viewOfDecisionExplanation.ts'
import { wordingBlocks, wordingLines } from '../src/pages/determine/wordingBlocks.ts'
import { ExplanationBody } from '../src/pages/obligations/ObligationExplainPanel.tsx'

const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e02'
const DOC = {
  currency: 'USD', state: 'RESOLVED', trace: [],
  totals: { net: '100.00', customerTax: '4.45', customerTotal: '104.45', providerAccrual: '0.80', reverseCharge: '0.00' },
  items: [{ key: 'v', components: [{ id: 'xt.voice-tax', version: '2026-01-01', treatment: 'CUSTOMER_CHARGE', amount: '3.20' }] }],
}

// The answer as the core returns it: placeholders already filled, lines separated by a line break.
const LINES = [
  'Summary: net 100.00, customer tax 4.45, customer total 104.45 and provider accrual 0.80.',
  'Voice: the XT emergency services charge (xt.emergency-charge) 0.75, charged to the customer; the XT sector contribution (xt.sector-contribution) 0.80, a cost to the provider; the XT voice tax (xt.voice-tax) 3.20, charged to the customer.',
  'Data: the XT data tax (xt.data-tax) 0.00, charged to the customer.',
  'Device sale: the XT device tax (xt.device-tax) 0.50, charged to the customer.',
]
const MULTI = LINES.join('\n')
const ONE = 'The rule xt.voice-tax charged 3.20 USD.'

const draw = (text) => renderToStaticMarkup(createElement(StructuredWording, { text }))
/** The text of every <li>, with the markup and the entity escaping taken off. */
const items = (html) => [...html.matchAll(/<li>([\s\S]*?)<\/li>/g)].map((m) => m[1].replaceAll('&amp;', '&'))
const reply = (explanation) => ({ kind: 'reply', reply: { decisionId: ID, status: 'ANSWERED', explanation, citedIds: [ID], authoritative: false, provenance: { useCase: 'explain-decision-rules', invocationId: 'call-id-1' } } })
const view = (explanation) => viewOfDecisionExplanation(reply(explanation), 2000, ID)
const panel = (explanation) => {
  const v = view(explanation)
  return renderToStaticMarkup(createElement(DecisionExplanationBody, { view: v, slow: null, shownElapsed: v.elapsed, document: DOC, onRetry() {}, onClose() {} }))
}

describe('the layout of the wording', () => {
  test('a multi-line answer is one lead paragraph and one list item per line', () => {
    const blocks = wordingBlocks(MULTI)
    assert.deepEqual(blocks, [
      { kind: 'lead', text: LINES[0] },
      { kind: 'items', items: [LINES[1], LINES[2], LINES[3]] },
    ])
  })

  test('a one-line answer is not split: it is drawn as one paragraph', () => {
    assert.equal(wordingBlocks(ONE), null)
    assert.equal(wordingBlocks(`${ONE}\n`), null)
    assert.equal(wordingBlocks(`\n\n${ONE}\n\n`), null)
  })

  test('empty and blank lines are dropped, and a CRLF or CR break is a break too', () => {
    assert.deepEqual(wordingLines('a\n\n  \nb\r\nc\rd'), ['a', 'b', 'c', 'd'])
    const blocks = wordingBlocks('Summary: s\n\n\nVoice: v\n   \nData: d')
    assert.deepEqual(blocks, [{ kind: 'lead', text: 'Summary: s' }, { kind: 'items', items: ['Voice: v', 'Data: d'] }])
  })

  test('only a line that starts with "Summary:" is a lead; the word elsewhere in a line is not', () => {
    const blocks = wordingBlocks('Voice: a Summary: b\nData: d')
    assert.deepEqual(blocks, [{ kind: 'items', items: ['Voice: a Summary: b', 'Data: d'] }])
    assert.deepEqual(wordingBlocks('summary: lower\nVoice: v'), [{ kind: 'items', items: ['summary: lower', 'Voice: v'] }])
  })

  test('a Summary line in the middle splits the list around it, in the order given', () => {
    assert.deepEqual(wordingBlocks('Voice: a\nSummary: s\nData: d'), [
      { kind: 'items', items: ['Voice: a'] }, { kind: 'lead', text: 'Summary: s' }, { kind: 'items', items: ['Data: d'] },
    ])
  })
})

describe('the wording, rendered', () => {
  test('a multi-line answer is a lead paragraph and a real list of three items, with no bullet characters added', () => {
    const html = draw(MULTI)
    assert.equal((html.match(/<ul /g) ?? []).length, 1)
    assert.equal((html.match(/<li>/g) ?? []).length, 3)
    assert.equal((html.match(/<p /g) ?? []).length, 1)
    assert.ok(html.indexOf('<p ') < html.indexOf('<ul '), 'the lead comes before the list')
    assert.ok(/<p [^>]*>Summary: net 100\.00/.test(html))
    assert.ok(!/<li>Summary/.test(html), 'the Summary line is not a list item')
    assert.deepEqual(items(html), LINES.slice(1))
    assert.ok(!/<li>\s*[-*•\d]/.test(html))
  })

  test('a one-line answer is one paragraph and no list, exactly as before', () => {
    assert.equal(draw(ONE), `<p class="ztax-intel-answer">${ONE}</p>`)
    assert.ok(!draw(ONE).includes('<ul'))
  })

  test('the text is never altered: every line appears whole, in order, and nothing is added', () => {
    const html = draw(MULTI)
    let at = -1
    for (const line of LINES) {
      const next = html.indexOf(line, at + 1)
      assert.ok(next > at, `${line.slice(0, 20)} is present and after the previous line`)
      at = next
    }
    const plain = html.replace(/<[^>]*>/g, '\n').split('\n').filter((l) => l.trim() !== '')
    assert.deepEqual(plain, LINES)
  })

  test('markup in a line is escaped, never drawn', () => {
    const html = draw('Summary: a <b>x</b>\nVoice: <script>1</script>')
    assert.ok(!html.includes('<b>') && !html.includes('<script>'))
    assert.ok(html.includes('&lt;b&gt;x&lt;/b&gt;'))
  })

  test('one Summary line alone is one paragraph; two Summary lines are two leads', () => {
    assert.equal(wordingBlocks('Summary: only'), null)
    assert.deepEqual(wordingBlocks('Summary: a\nSummary: b'), [{ kind: 'lead', text: 'Summary: a' }, { kind: 'lead', text: 'Summary: b' }])
  })
})

describe('inside the decision panel', () => {
  test('a multi-line answer shows as a lead and a list under the "In words (AI)" heading, after the figures and the table', () => {
    const html = panel(MULTI)
    assert.equal((html.match(/<li>/g) ?? []).length, 3)
    assert.ok(html.indexOf('zx-tiles') < html.indexOf('In words (AI)') && html.indexOf('In words (AI)') < html.indexOf('Summary: net'))
    assert.ok(html.indexOf('Summary: net') < html.indexOf('AI-written wording, not tax advice.'))
    assert.match(html, /Total<\/dt><dd class="mono">104\.45 USD</)
  })

  test('a one-line answer stays the paragraph the panel always drew', () => {
    const html = panel(ONE)
    assert.ok(html.includes(`<p class="ztax-intel-answer">${ONE}</p>`))
    assert.ok(!html.includes('<ul'))
  })

  test('the obligation panel is unchanged: with no wording set it draws a multi-line text as one paragraph', () => {
    const v = viewOfDecisionExplanation(reply(MULTI), 2000, ID)
    const html = renderToStaticMarkup(createElement(ExplanationBody, { view: v, slow: null, shownElapsed: v.elapsed, onRetry() {}, onClose() {} }))
    assert.ok(html.includes('<p class="ztax-intel-answer">Summary: net 100.00'))
    assert.ok(!html.includes('<li>'))
  })

  test('no answer, no wording: an abstained reply draws no list and no paragraph of text', () => {
    const v = viewOfDecisionExplanation({ kind: 'reply', reply: { decisionId: ID, status: 'ABSTAINED', explanation: MULTI, citedIds: [ID], authoritative: false } }, 2000, ID)
    const html = renderToStaticMarkup(createElement(DecisionExplanationBody, { view: v, slow: null, shownElapsed: v.elapsed, document: DOC, onRetry() {}, onClose() {} }))
    assert.ok(!html.includes('<li>') && !html.includes('Summary: net'))
  })
})

describe('the figure note on a multi-line answer', () => {
  test('a figure on any line counts, and the note says the service filled the figures in', () => {
    assert.equal(sentenceHasFigure(MULTI), true)
    assert.equal(exactNoteFor(MULTI), DECISION_EXACT_NOTE)
    // The figure is only on the last line: a check that read the first line alone would miss it.
    assert.equal(sentenceHasFigure('Summary: none here\nVoice: no figure\nDevice sale: 0.50'), true)
  })
  test('lines with no figure at all give the no-figure note', () => {
    const none = 'Summary: the totals are below.\nVoice: charged to the customer.\nData: charged to the customer.'
    assert.equal(sentenceHasFigure(none), false)
    assert.equal(exactNoteFor(none), DECISION_EXACT_NOTE_NO_FIGURE)
  })
  test('the panel shows the note that matches the multi-line text it drew', () => {
    assert.ok(panel(MULTI).includes(DECISION_EXACT_NOTE) && !panel(MULTI).includes(DECISION_EXACT_NOTE_NO_FIGURE))
    const none = 'Summary: the totals are below.\nVoice: charged to the customer.'
    assert.ok(panel(none).includes(DECISION_EXACT_NOTE_NO_FIGURE) && !panel(none).includes(DECISION_EXACT_NOTE))
  })
})
