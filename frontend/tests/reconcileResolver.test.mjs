import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { resolverText } from '../src/pages/reconcile/resolverText.ts'

const page = () => readFileSync(join(process.cwd(), 'src', 'pages', 'ReconcilePage.tsx'), 'utf8')

describe('who resolved an exception, in words', () => {
  test('a person is "by a person", as it always was', () => {
    assert.equal(resolverText('HUMAN'), 'by a person')
  })

  test('any other actor is "Automated resolution"', () => {
    assert.equal(resolverText('AI_A3'), 'Automated resolution')
    for (const other of ['', 'human', 'SYSTEM', 'AI', 'anything else']) {
      assert.equal(resolverText(other), 'Automated resolution', other)
    }
  })

  test('nothing it returns says A3, AI or an authority level', () => {
    for (const actor of ['HUMAN', 'AI_A3', 'x']) {
      assert.ok(!/A3|\bAI\b|authority/i.test(resolverText(actor)), actor)
    }
  })
})

describe('the Reconcile page', () => {
  test('it takes the words from the helper and prints no A3 itself', () => {
    const src = page()
    assert.match(src, /import \{ resolverText \} from '\.\/reconcile\/resolverText'/)
    assert.match(src, /\{resolverText\(r\.actor\)\}/)
    assert.ok(!/A3/.test(src), 'the page still mentions A3')
    assert.ok(!/AI \(A3\)/.test(src))
  })

  test('it no longer tests the actor against HUMAN to choose its own words', () => {
    assert.ok(!/r\.actor === 'HUMAN'/.test(page()))
  })
})
