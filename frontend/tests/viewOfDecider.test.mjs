import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { decidedByText } from '../src/components/ai/viewOfDecider.ts'

const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01'
const OTHER_ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e02'

describe('who decided, in words', () => {
  test('the display name is shown', () => {
    assert.equal(decidedByText({ id: ID, displayName: 'Grace Hopper', email: 'grace@acme.example' }, ID), 'Decided by Grace Hopper')
  })

  test('the name is trimmed', () => {
    assert.equal(decidedByText({ id: ID, displayName: '  Grace Hopper  ' }, ID), 'Decided by Grace Hopper')
  })

  test('with no display name the email is used', () => {
    for (const displayName of ['', '   ', undefined, null, 7]) {
      assert.equal(decidedByText({ id: ID, displayName, email: 'grace@acme.example' }, ID), 'Decided by grace@acme.example', String(displayName))
    }
  })

  test('with no name at all it says "you", and never guesses', () => {
    for (const person of [{}, { id: ID }, { id: ID, displayName: '', email: '' }, { id: ID, displayName: 7, email: null }, null, undefined]) {
      assert.equal(decidedByText(person, ID), 'Decided by you', JSON.stringify(person))
    }
  })

  test('a raw user id is never shown, whether it is the name, the email or the id itself', () => {
    for (const person of [
      { id: ID, displayName: ID }, { id: ID, displayName: OTHER_ID, email: OTHER_ID }, { id: ID, displayName: ID.toUpperCase() },
      { id: 'u-42', displayName: 'u-42' },
    ]) {
      const text = decidedByText(person, person.id)
      assert.equal(text, 'Decided by you', JSON.stringify(person))
      assert.ok(!text.includes(ID) && !text.includes(OTHER_ID) && !text.includes('u-42'))
    }
    assert.ok(!decidedByText({ id: ID, displayName: 'Grace Hopper' }, ID).includes(ID))
  })

  test('the AI is never the decider', () => {
    for (const displayName of ['AI', 'ai', 'The AI', 'AI assistant', 'A.I.', 'Artificial Intelligence', 'AI model', 'the ai system']) {
      const text = decidedByText({ id: ID, displayName }, ID)
      assert.equal(text, 'Decided by you', displayName)
    }
    // A real person whose name merely begins with those letters is a person.
    assert.equal(decidedByText({ id: ID, displayName: 'Ai Nguyen' }, ID), 'Decided by Ai Nguyen')
  })

  test('a saved record that names someone other than the signed-in person says nothing', () => {
    assert.equal(decidedByText({ id: ID, displayName: 'Grace Hopper' }, OTHER_ID), null)
  })

  test('with no id on either side it is the signed-in person', () => {
    assert.equal(decidedByText({ displayName: 'Grace Hopper' }), 'Decided by Grace Hopper')
    assert.equal(decidedByText({ displayName: 'Grace Hopper' }, ''), 'Decided by Grace Hopper')
    assert.equal(decidedByText({ displayName: 'Grace Hopper' }, undefined), 'Decided by Grace Hopper')
  })
})
