import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { EXACT_RESULT_HEADING, EXACT_RESULT_LINE, RULES_APPLIED_HEADING } from '../src/components/ai/aiLabel.ts'
import { ExactResultHeader } from '../src/pages/determine/ExactResultHeader.tsx'
import { rulesApplied } from '../src/pages/determine/rulesApplied.ts'

const comp = (id, version = '2026-01-01', treatment = 'CUSTOMER_CHARGE') => ({ id, version, treatment })
const doc = (items) => ({ items, trace: [] })

describe('rules applied', () => {
  test('lists id, version and treatment once per rule, in order', () => {
    const d = doc([
      { key: 'a', components: [comp('xt.voice-tax'), comp('xt.data-tax', '2026-01-01', 'EXEMPT')] },
      { key: 'b', components: [comp('xt.voice-tax')] },
    ])
    assert.deepEqual(rulesApplied(d), [
      { id: 'xt.voice-tax', version: '2026-01-01', treatment: 'customer charge' },
      { id: 'xt.data-tax', version: '2026-01-01', treatment: 'exempt' },
    ])
  })
  test('the same rule at another version is a different row', () => {
    assert.equal(rulesApplied(doc([{ key: 'a', components: [comp('r'), comp('r', '2027-01-01')] }])).length, 2)
  })
  test('an item with no components, or none missing, gives an empty list', () => {
    assert.deepEqual(rulesApplied(doc([{ key: 'a' }, { key: 'b', components: [] }])), [])
    assert.deepEqual(rulesApplied(doc([])), [])
  })
})

describe('the exact-result header, rendered', () => {
  const out = (d) => renderToStaticMarkup(createElement(ExactResultHeader, { document: d }))
  test('says the figures come from the engine and not from AI', () => {
    const html = out(doc([{ key: 'a', components: [comp('xt.voice-tax')] }]))
    assert.ok(html.includes(EXACT_RESULT_HEADING))
    assert.ok(html.includes('These figures come from the deterministic engine and do not use AI.'))
    assert.equal(EXACT_RESULT_LINE, 'These figures come from the deterministic engine and do not use AI.')
    assert.ok(html.includes(RULES_APPLIED_HEADING))
    assert.ok(html.includes('xt.voice-tax') && html.includes('2026-01-01') && html.includes('customer charge'))
  })
  test('with no components it shows the line and no rules list', () => {
    const html = out(doc([{ key: 'a' }]))
    assert.ok(html.includes(EXACT_RESULT_LINE))
    assert.ok(!html.includes(RULES_APPLIED_HEADING))
  })
  test('the decision page mounts it above the facts card', () => {
    const src = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'DecisionTab.tsx'), 'utf8')
    assert.ok(src.indexOf('<ExactResultHeader') !== -1 && src.indexOf('<ExactResultHeader') < src.indexOf('<DeterminationCard'))
  })
})
