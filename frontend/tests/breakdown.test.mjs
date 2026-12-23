import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { BreakdownTable } from '../src/pages/determine/BreakdownTable.tsx'
import { breakdownOf, payerWords, serviceWords } from '../src/pages/determine/breakdownRows.ts'
import { DecisionExplainCard, DecisionExplainPanel } from '../src/pages/determine/DecisionExplainPanel.tsx'

const comp = (id, treatment, amount, over = {}) => ({
  id, version: '2026-01-01', treatment, amount, charged: treatment === 'CUSTOMER_CHARGE' ? amount : '0.00', ...over,
})

// The committed decision the screen is checked against: one bundle line, three parts, five components.
const DOC = {
  state: 'RESOLVED', currency: 'USD', trace: [],
  totals: { net: '100.00', customerTax: '4.45', customerTotal: '104.45', providerAccrual: '0.80', reverseCharge: '0.00' },
  items: [
    {
      key: 'L1/voice', line: 'L1', part: 'voice', service: 'MOBILE_VOICE', amount: '40.00', state: 'RESOLVED',
      components: [
        comp('xt.emergency-charge', 'CUSTOMER_CHARGE', '0.75'),
        comp('xt.sector-contribution', 'PROVIDER_COST', '0.80'),
        comp('xt.voice-tax', 'CUSTOMER_CHARGE', '3.20'),
      ],
    },
    { key: 'L1/data', line: 'L1', part: 'data', service: 'MOBILE_DATA', amount: '50.00', state: 'RESOLVED', components: [comp('xt.data-tax', 'CUSTOMER_CHARGE', '0.00')] },
    { key: 'L1/device', line: 'L1', part: 'device', service: 'EQUIPMENT_SALE', amount: '10.00', state: 'RESOLVED', components: [comp('xt.device-tax', 'CUSTOMER_CHARGE', '0.50')] },
  ],
}

const html = (document) => renderToStaticMarkup(createElement(BreakdownTable, { document }))
/** The cells of each body row, as text. */
const cellsOf = (markup) => {
  const body = /<tbody>([\s\S]*)<\/tbody>/.exec(markup)
  assert.ok(body, 'the table has a body')
  return [...body[1].matchAll(/<tr>([\s\S]*?)<\/tr>/g)].map((r) => [...r[1].matchAll(/<td[^>]*>([\s\S]*?)<\/td>/g)].map((c) => c[1].replaceAll('<!-- -->', '')))
}

describe('the breakdown rows', () => {
  test('one row per component, in the decision\'s own order, with the words and the exact strings', () => {
    const { rows } = breakdownOf(DOC)
    assert.deepEqual(rows.map((r) => [r.service, r.rule, r.effective, r.payer, r.amount, r.currency]), [
      ['Voice', 'xt.emergency-charge', '2026-01-01', 'Customer', '0.75', 'USD'],
      ['Voice', 'xt.sector-contribution', '2026-01-01', 'Provider (not charged to the customer)', '0.80', 'USD'],
      ['Voice', 'xt.voice-tax', '2026-01-01', 'Customer', '3.20', 'USD'],
      ['Data', 'xt.data-tax', '2026-01-01', 'Customer', '0.00', 'USD'],
      ['Device sale', 'xt.device-tax', '2026-01-01', 'Customer', '0.50', 'USD'],
    ])
    assert.equal(new Set(rows.map((r) => r.key)).size, rows.length)
  })

  test('the provider cost shows its own amount (0.80), not the 0.00 the customer was charged for it', () => {
    const sector = breakdownOf(DOC).rows.find((r) => r.rule === 'xt.sector-contribution')
    assert.equal(sector.amount, '0.80')
    assert.equal(DOC.items[0].components[1].charged, '0.00')
  })

  test('a service or treatment with no plain word is shown exactly as it is', () => {
    assert.equal(serviceWords('SATELLITE_CONNECTIVITY'), 'SATELLITE_CONNECTIVITY')
    assert.equal(payerWords('REVERSE_CHARGE'), 'REVERSE_CHARGE')
    assert.equal(payerWords('EXEMPT'), 'EXEMPT')
    assert.equal(serviceWords('mobile_voice'), 'mobile_voice')
    assert.equal(serviceWords('toString'), 'toString')
    assert.equal(payerWords('constructor'), 'constructor')
    const doc = { ...DOC, items: [{ key: 'k', service: 'IOT_CONNECTIVITY', components: [comp('r', 'EXEMPT', '1.00')] }] }
    const [row] = breakdownOf(doc).rows
    assert.equal(row.service, 'IOT_CONNECTIVITY')
    assert.equal(row.payer, 'EXEMPT')
  })

  test('an item that names no service shows a dash, and one with no components adds no row', () => {
    const doc = { ...DOC, items: [{ key: 'a', components: [comp('r', 'CUSTOMER_CHARGE', '1.00')] }, { key: 'b' }, { key: 'c', components: [] }] }
    const { rows } = breakdownOf(doc)
    assert.equal(rows.length, 1)
    assert.equal(rows[0].service, '—')
  })

  test('the same rule on two items gives two rows with different keys', () => {
    const doc = { ...DOC, items: [
      { key: 'a', service: 'MOBILE_VOICE', components: [comp('r', 'CUSTOMER_CHARGE', '1.00')] },
      { key: 'b', service: 'MOBILE_VOICE', components: [comp('r', 'CUSTOMER_CHARGE', '1.00')] },
    ] }
    const { rows } = breakdownOf(doc)
    assert.equal(rows.length, 2)
    assert.notEqual(rows[0].key, rows[1].key)
  })

  test('an empty components list gives no rows', () => {
    assert.deepEqual(breakdownOf({ ...DOC, items: [] }).rows, [])
  })
})

describe('the totals line', () => {
  test('is Net, Customer tax, Customer total and Provider accrual, each exactly the decision\'s string', () => {
    assert.deepEqual(breakdownOf(DOC).totals, [
      { label: 'Net', value: '100.00' },
      { label: 'Customer tax', value: '4.45' },
      { label: 'Customer total', value: '104.45' },
      { label: 'Provider accrual', value: '0.80' },
    ])
  })
  test('reverse charge appears only when it is not zero, and then as its string', () => {
    for (const zero of ['0.00', '0', '0.000']) {
      assert.ok(!breakdownOf({ ...DOC, totals: { ...DOC.totals, reverseCharge: zero } }).totals.some((t) => t.label === 'Reverse charge'), zero)
    }
    const shown = breakdownOf({ ...DOC, totals: { ...DOC.totals, reverseCharge: '12.30' } }).totals
    assert.deepEqual(shown[shown.length - 1], { label: 'Reverse charge', value: '12.30' })
    // 0.01 is not zero: a check that parsed or rounded the string would drop it.
    assert.ok(breakdownOf({ ...DOC, totals: { ...DOC.totals, reverseCharge: '0.01' } }).totals.some((t) => t.label === 'Reverse charge'))
  })
  test('an unresolved document has no totals, and a missing reverse charge prints nothing', () => {
    assert.deepEqual(breakdownOf({ ...DOC, totals: undefined }).totals, [])
    const rest = { ...DOC.totals }
    delete rest.reverseCharge
    const shown = breakdownOf({ ...DOC, totals: rest }).totals
    assert.equal(shown.length, 4)
    assert.ok(!shown.some((t) => t.value === undefined))
  })
})

describe('the breakdown table, rendered', () => {
  test('is a real table with a caption, column headers with scope, inside the scrolling wrapper the other tables use', () => {
    const out = html(DOC)
    assert.match(out, /<table class="table"><caption class="table__caption">/)
    for (const h of ['Service', 'Rule', 'Effective', 'Payer', 'Amount']) assert.ok(out.includes(`<th scope="col">${h}</th>`), h)
    assert.equal((out.match(/<th /g) ?? []).length, 5)
    assert.match(out, /<div class="ztax-table-scroll"><table class="table">/)
  })

  test('shows the five rows of the decision, cell by cell', () => {
    assert.deepEqual(cellsOf(html(DOC)), [
      ['Voice', 'xt.emergency-charge', '2026-01-01', 'Customer', '0.75 USD'],
      ['Voice', 'xt.sector-contribution', '2026-01-01', 'Provider (not charged to the customer)', '0.80 USD'],
      ['Voice', 'xt.voice-tax', '2026-01-01', 'Customer', '3.20 USD'],
      ['Data', 'xt.data-tax', '2026-01-01', 'Customer', '0.00 USD'],
      ['Device sale', 'xt.device-tax', '2026-01-01', 'Customer', '0.50 USD'],
    ])
  })

  test('says who bears each amount in words, so no meaning rests on colour', () => {
    const out = html(DOC)
    // Only layout classes and no inline colour: the status and tone classes of the kit are what would carry colour.
    const classes = new Set([...out.matchAll(/class="([^"]*)"/g)].flatMap((m) => m[1].split(' ')))
    const layout = new Set(['ztax-card', 'ztax-page-card', 'ztax-table-header', 'ztax-card-title', 'ztax-table-scroll', 'table', 'table__caption', 'mono'])
    for (const c of classes) assert.ok(layout.has(c), `class ${c} could carry colour`)
    assert.ok(!/color/i.test(out))
    assert.equal((out.match(/Provider \(not charged to the customer\)/g) ?? []).length, 1)
    assert.equal((out.match(/<td>Customer<\/td>/g) ?? []).length, 4)
  })

  test('prints the totals line with its labels and the currency', () => {
    const out = html(DOC)
    assert.match(out, /Net 100\.00 USD · Customer tax 4\.45 USD · Customer total 104\.45 USD · Provider accrual 0\.80 USD/)
    assert.ok(!out.includes('Reverse charge'))
    assert.ok(html({ ...DOC, totals: { ...DOC.totals, reverseCharge: '5.00' } }).replaceAll('<!-- -->', '').includes('Reverse charge 5.00 USD'))
  })

  test('zero is shown as 0.00, never dropped, and no row is hidden for being zero', () => {
    const rows = cellsOf(html(DOC))
    assert.equal(rows.length, 5)
    assert.ok(rows.some((r) => r[4] === '0.00 USD'))
  })

  test('an empty components list says so and draws no table, but still shows the totals', () => {
    const out = html({ ...DOC, items: [] }).replaceAll('<!-- -->', '')
    assert.ok(!out.includes('<table'))
    assert.match(out, /recorded no components/)
    assert.match(out, /Net 100\.00 USD/)
  })

  test('every figure in the output is one of the decision\'s own strings: nothing parsed, rounded, added or formatted', () => {
    const inputs = new Set([
      ...DOC.items.flatMap((i) => i.components.map((c) => c.amount)),
      ...Object.values(DOC.totals),
    ])
    const text = html(DOC).replaceAll('<!-- -->', '').replace(/<[^>]*>/g, ' ')
    // Take out the dates (the rule versions) and the id words, then every number left must be an input string.
    const numbers = text.replaceAll('2026-01-01', ' ').match(/\d+(?:\.\d+)?/g) ?? []
    assert.ok(numbers.length >= 9, 'figures were found')
    for (const n of numbers) assert.ok(inputs.has(n), `${n} is not a string of the decision`)
    // Scale is kept: 0.80 is not 0.8, 100.00 is not 100.
    for (const keep of ['0.80', '0.00', '100.00', '104.45']) assert.ok(text.includes(keep), keep)
    // Nothing the decision did not state: the sum of the parts is not shown.
    for (const invented of ['4.5', '104.5', '4.45 4.45']) assert.ok(!text.includes(` ${invented} `), invented)
  })

  test('a figure that differs from the input would be caught: odd scales survive untouched', () => {
    const doc = { ...DOC, totals: { ...DOC.totals, net: '1000.5', customerTax: '0.1', customerTotal: '1000.6' },
      items: [{ key: 'x', service: 'MOBILE_DATA', components: [comp('r', 'CUSTOMER_CHARGE', '1234567.8900')] }] }
    const text = html(doc).replaceAll('<!-- -->', '')
    for (const s of ['1234567.8900 USD', 'Net 1000.5 USD', 'Customer tax 0.1 USD', 'Customer total 1000.6 USD']) assert.ok(text.includes(s), s)
  })
})

describe('where the breakdown sits', () => {
  const tab = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'DecisionTab.tsx'), 'utf8')

  test('the Decision tab draws it for a decision with a document, above the AI card, with no button to press first', () => {
    const at = tab.indexOf('<BreakdownTable document={d.document} />')
    assert.ok(at !== -1)
    assert.ok(at > tab.indexOf('<ExactResultHeader') && at < tab.indexOf('<DecisionExplainCard'))
    // It is inside the branch that has a document, and is not behind any state or button.
    const branch = tab.slice(tab.indexOf('d.document === undefined ? null : ('), at)
    assert.ok(!/useState|onClick|open/.test(branch))
  })

  test('the AI card, before it is asked, holds no table; asking is still a button press', () => {
    const html = renderToStaticMarkup(createElement(DecisionExplainCard, { decisionId: 'd', document: DOC }))
    // The engine's own "Why" card follows the AI card; the AI card itself is what ends where it starts.
    const whyAt = html.indexOf('Why (from the engine)')
    assert.ok(whyAt > 0, 'the Why heading must be on the page before it is used to slice it')
    const card = html.slice(0, whyAt)
    assert.ok(!card.includes('<table') && !card.includes('xt.voice-tax'))
    assert.match(card, /Explain the rules/)
  })

  test('the AI card draws its own tiles and rules table from the stored decision, and the tab keeps the breakdown above it', () => {
    const held = { state: 'answered', headline: 'h', sentence: 's', elapsed: 'Explained earlier · no new AI call', retry: false,
      explanation: 'Words.', citedIds: ['01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e02'], evidenceId: null, sourceNote: null }
    const html = renderToStaticMarkup(createElement(DecisionExplainPanel, { decisionId: 'd', document: DOC, held, onClose() {} }))
    assert.match(html, /Net<\/dt><dd class="mono">100\.00</)
    assert.match(html, /Total<\/dt><dd class="mono">104\.45 USD</)
    assert.ok(html.includes('<table') && html.includes('xt.voice-tax'))
  })

  test('the quote and commit screens do not draw it', () => {
    const quote = readFileSync(join(process.cwd(), 'src', 'pages', 'determine', 'QuoteCommitTab.tsx'), 'utf8')
    assert.ok(!quote.includes('BreakdownTable'))
  })
})
