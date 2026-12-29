import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { namesOf, Who } from '../src/pages/regchange/people.tsx'

const A = '01920a4c-0000-7000-8000-0000000000a1'
const B = '01920a4c-0000-7000-8000-0000000000a2'
const person = (id, displayName, email = `${displayName}@acme.example`) => ({ id, displayName, email })
const who = (id, names) => renderToStaticMarkup(createElement(Who, { id, names }))

describe('who did what', () => {
  test('a known person is shown by name, with the id kept as a tooltip', () => {
    assert.equal(who(A, namesOf([person(A, 'Ada')])), `<span title="${A}">Ada</span>`)
  })

  test('an unknown person stays an id and is never given someone else’s name', () => {
    const html = who(B, namesOf([person(A, 'Ada')]))
    assert.ok(html.includes(B))
    assert.ok(!html.includes('Ada'))
  })

  test('two people with one name are told apart; the same person listed twice is one person', () => {
    const two = namesOf([person(A, 'Analyst', 'one@acme.example'), person(B, ' Analyst ', 'two@acme.example')])
    assert.equal(two.get(A), 'Analyst (one@acme.example)')
    assert.equal(two.get(B), 'Analyst (two@acme.example)')
    assert.equal(namesOf([person(A, 'Ada'), person(A, 'Ada')]).get(A), 'Ada')
  })

  test('a blank name is no name', () => {
    assert.equal(namesOf([person(A, '  ')]).size, 0)
  })
})
