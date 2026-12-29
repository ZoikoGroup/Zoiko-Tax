import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { ZoikoTaxError } from '@zoikotax/sdk'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { RelatedChangeView } from '../src/pages/regchange/RelatedChange.tsx'

const CHANGE = {
  id: 'c1', title: 'SAMPLE New York rate change', status: 'CLOSED', jurisdiction: 'US-NY', kind: 'RATE_CHANGE',
  summary: 'The mobile rate rises.', publishedOn: '2026-12-24', effectiveFrom: '2027-04-01', detectedBy: 'MONITOR',
  monitorRef: 'SAMPLE-TEST-1', retroactive: false,
  source: { authority: 'SAMPLE Department of Taxation', citation: 'SAMPLE Tax Law 186-e', edition: 'SAMPLE-2026-12', documentSha256: 'ab'.repeat(32) },
}

const render = (load) => renderToStaticMarkup(createElement(RelatedChangeView, { load, onOpen: () => {}, onRetry: () => {} }))
const ready = (over = {}) => render({ status: 'ready', data: { ...CHANGE, ...over } })

describe('the change a recommendation is about', () => {
  test('a reviewer is shown what the change is, not only its id', () => {
    const html = ready()
    for (const text of [
      'SAMPLE New York rate change', 'CLOSED', 'US-NY', 'Rate change', 'The mobile rate rises.', 'SAMPLE Department of Taxation',
      'SAMPLE Tax Law 186-e', 'SAMPLE-2026-12', '2026-12-24', '2027-04-01', 'Source watcher alert SAMPLE-TEST-1',
      'Open in the Regulatory Change Feed',
    ]) {
      assert.ok(html.includes(text), `missing ${text}`)
    }
  })

  test('the official link opens safely, and its absence is said', () => {
    const html = ready({ source: { ...CHANGE.source, url: 'https://example.invalid/186-e' } })
    assert.match(html, /<a href="https:\/\/example\.invalid\/186-e" target="_blank" rel="noreferrer noopener">/)
    const without = ready()
    assert.ok(!without.includes('<a '))
    assert.ok(without.includes('None was recorded.'))
  })

  test('what was not recorded is said, and a person’s intake is not called an alert', () => {
    const html = ready({ summary: undefined, detectedBy: 'HUMAN', monitorRef: undefined, retroactive: true })
    assert.ok(html.includes('No summary was recorded.'))
    assert.ok(html.includes('Human legal intake'))
    assert.ok(!html.includes('Source watcher'))
    assert.ok(html.includes('retroactive'))
  })

  test('a change that cannot be loaded is said clearly, with a way to try again', () => {
    const error = new ZoikoTaxError({ status: 503, title: 'Unavailable', detail: 'The cell cannot be reached.', ztx_reason_code: 'UNAVAILABLE', ztx_retryable: true })
    const html = render({ status: 'error', error })
    assert.match(html, /role="alert">The related change could not be loaded/)
    assert.ok(html.includes('UNAVAILABLE: The cell cannot be reached.'))
    assert.ok(html.includes('Try again'))
    assert.ok(!html.includes('Open in the Regulatory Change Feed'))
  })

  test('while it loads, nothing about the change is claimed', () => {
    const html = render({ status: 'loading' })
    assert.ok(html.includes('Reading the change'))
    assert.ok(!html.includes('<dl'))
  })
})
