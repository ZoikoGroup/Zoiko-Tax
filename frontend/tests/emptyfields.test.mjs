// Fields made only of spaces: the proposal form and the decision form say so and send nothing.
// No DOM here, so the gates are the pure functions the screens call, and the order of the code is
// checked in the source. A real key press and the focus move are not exercised.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { buildDecisionRequest } from '../src/components/ai/decisionRequest.ts'
import {
  DESCRIPTION_MAX, DESCRIPTION_MISSING_SENTENCE, SUBJECT_REF_MAX, SUBJECT_REF_MISSING_SENTENCE, prepareProposal, viewOfProposal,
} from '../src/pages/intelligence/viewOfProposal.ts'

const read = (...parts) => readFileSync(join(process.cwd(), 'src', ...parts), 'utf8')
const apiError = (status, field) => Object.assign(new Error('POST failed'), { status, reasonCode: 'MISSING_FIELD', field })
const spaces = ['   ', '\t', '\n  \n', '  ', '']

describe('the proposal form: a value of only spaces is empty', () => {
  test('the exact sentences', () => {
    assert.equal(SUBJECT_REF_MISSING_SENTENCE, 'Enter a subject reference.')
    assert.equal(DESCRIPTION_MISSING_SENTENCE, 'Enter a description.')
  })

  test('a subject reference of only spaces: nothing to send, the subject reference is named', () => {
    for (const ref of spaces) {
      const p = prepareProposal(ref, 'Unlimited 5G plan')
      assert.deepEqual(p, { kind: 'empty', fields: ['subjectRef'] }, JSON.stringify(ref))
      assert.ok(!('request' in p))
    }
  })

  test('a description of only spaces: nothing to send, the description is named', () => {
    for (const d of spaces) {
      const p = prepareProposal('sku:A', d)
      assert.deepEqual(p, { kind: 'empty', fields: ['description'] }, JSON.stringify(d))
      assert.ok(!('request' in p))
    }
  })

  test('both empty: both are named, in form order, so focus goes to the subject reference', () => {
    assert.deepEqual(prepareProposal('  ', ' '), { kind: 'empty', fields: ['subjectRef', 'description'] })
  })

  test('good values are trimmed and sent as before; an over-limit reference still stops', () => {
    assert.deepEqual(prepareProposal('  sku:A ', ' a plan  '), { kind: 'send', request: { subjectRef: 'sku:A', description: 'a plan' } })
    assert.deepEqual(prepareProposal('a'.repeat(SUBJECT_REF_MAX + 1), 'x'), { kind: 'too-long' })
  })

  test('the page asks only with what the gate returned, after it, and puts focus on the first empty box', () => {
    const src = read('pages', 'IntelligencePage.tsx')
    const gate = src.indexOf('prepareProposal(subjectRef, description)')
    const emptyReturn = src.indexOf("if (prepared.kind === 'empty')")
    const call = src.indexOf('proposeClassification(')
    assert.ok(gate > 0 && emptyReturn > gate && call > emptyReturn)
    assert.equal((src.match(/proposeClassification\(/g) ?? []).length, 1)
    assert.match(src.slice(emptyReturn, call), /setEmpty\(prepared\.fields\)[\s\S]*first\.current\?\.focus\(\)[\s\S]*return/)
    assert.match(src, /proposeClassification\(prepared\.request\)/)
  })

  test('the sentences live in the wording module, not in the page', () => {
    const page = read('pages', 'IntelligencePage.tsx')
    assert.ok(!page.includes('Enter a subject reference') && !page.includes('Enter a description'))
    assert.match(page, /\{SUBJECT_REF_MISSING_SENTENCE\}/)
    assert.match(page, /\{DESCRIPTION_MISSING_SENTENCE\}/)
  })
})

describe('the 400 and 422 sentence names only the limit that was passed', () => {
  const sentence = (status, field) => viewOfProposal({ kind: 'failure', error: apiError(status, field) }, 1000).sentence

  test('the description field names the description limit only', () => {
    for (const status of [400, 422]) {
      const s = sentence(status, 'description')
      assert.ok(s.includes(`The description can be at most ${String(DESCRIPTION_MAX)} characters.`))
      assert.ok(!s.includes('subject reference'))
    }
  })
  test('the subject reference field names the subject reference limit only', () => {
    for (const status of [400, 422]) {
      const s = sentence(status, 'subjectRef')
      assert.ok(s.includes(`The subject reference can be at most ${String(SUBJECT_REF_MAX)} characters.`))
      assert.ok(!s.includes('description') && !s.includes(String(DESCRIPTION_MAX)))
    }
  })
  test('no field, or another field, names no limit', () => {
    for (const field of [undefined, null, 'other', 7]) {
      const s = sentence(400, field)
      assert.equal(s, 'Check the fields and try again. Nothing was changed.')
    }
  })
})

describe('the decision form: an empty reason or Modify code is named, never ignored', () => {
  const proposal = { id: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01', subjectRef: 'sku:A', proposedCode: 'ontology:telecom/voice/mobile' }
  const REASON = 'Write a reason before saving.'
  const CODE = "Enter the reviewer's ontology code for Modify."

  test('a reason of only spaces is refused with its sentence, for every action', () => {
    for (const action of ['ACCEPT', 'REJECT', 'MODIFY', 'ESCALATE']) {
      for (const reason of ['   ', '\t\n', '']) {
        const built = buildDecisionRequest(proposal, { action, reason, note: '', modifiedCode: 'ontology:a/b' })
        assert.equal(built.ok, false, `${action} ${JSON.stringify(reason)}`)
        assert.equal(built.sentence, REASON)
      }
    }
  })

  test('a Modify code of only spaces is refused with its sentence', () => {
    for (const modifiedCode of ['   ', '\t', '']) {
      const built = buildDecisionRequest(proposal, { action: 'MODIFY', reason: 'because', note: '', modifiedCode })
      assert.equal(built.ok, false)
      assert.equal(built.sentence, CODE)
    }
  })

  test('the panel no longer returns silently: the refusal shows in the note and takes focus, before any send', () => {
    const src = read('components', 'ai', 'ProposalCard.tsx')
    assert.ok(!/canRecord/.test(src))
    const record = src.slice(src.indexOf('const record = async'))
    assert.match(record.slice(0, 400), /if \(pending === null \|\| inFlight\.current\) \{\s*return\s*\}/)
    const refusal = record.indexOf('if (!built.ok)')
    const send = record.indexOf('finishDecision(')
    assert.ok(refusal > 0 && send > refusal)
    assert.match(record.slice(refusal, send), /setProblem\(built\.sentence\)[\s\S]*setErrorTick\(\(n\) => n \+ 1\)[\s\S]*return/)
    assert.match(src, /ref=\{\(el\) => \{ errorRef\.current = el \}\} tabIndex=\{-1\} className="ztax-error-note" role="alert">\{problem\}/)
  })
})
