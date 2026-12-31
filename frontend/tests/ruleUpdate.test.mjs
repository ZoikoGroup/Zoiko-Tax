import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { fractionOf, handoverOf, openDraft, percentOf, prepareDraft, runningText, startFrom, updateMeaning } from '../src/pages/regchange/ruleUpdate.ts'
import { RuleUpdateView } from '../src/pages/regchange/RuleUpdateView.tsx'

const RULE = 'us-ny.excise-186e-mobile'
const item = (p = {}) => ({
  ruleChangeId: 'rc1', status: 'PROPOSED', state: 'PREPARED', effectiveFrom: '2027-04-01', newRate: { componentId: RULE, rate: '0.031' },
  preparedBy: 'user-maker', preparedAt: '2026-12-28T10:00:00Z', runningCheck: 'DIFFERS', runningRate: '0.029', runningFrom: '2022-01-01', ...p,
})
const update = (p = {}) => ({ state: 'WAITING', reportedEffectiveFrom: '2027-04-01', runningBundleId: 'global-telecom-2026.11', runningPackId: 'ZTAX-CP-GLOBAL-TELECOM', ruleChanges: [], missingRules: [RULE], ...p })
const names = new Map()
const render = (u, mayPrepare = true) => renderToStaticMarkup(createElement(RuleUpdateView, {
  update: u, names, mayPrepare, onPrepare: () => {}, onOpen: () => {}, onRefresh: () => {},
}))

describe('a rate as a percentage', () => {
  it('moves the point by text, both ways', () => {
    for (const [fraction, percent] of [['0.031', '3.1'], ['0.029', '2.9'], ['0.0310', '3.1'], ['0', '0'], ['1', '100'], ['0.00375', '0.375'], ['0.1', '10']]) {
      assert.equal(percentOf(fraction), percent)
      assert.equal(percentOf(fractionOf(percent)), percent)
    }
    assert.equal(fractionOf('3.1'), '0.031')
    assert.equal(fractionOf(' 3.10 % '), '0.031')
    assert.equal(fractionOf('100'), '1')
  })
  it('refuses what is not a percentage from 0 to 100', () => {
    for (const bad of ['', '-1', '100.1', '101', '3,1', '1e2', 'abc', '3.']) assert.equal(fractionOf(bad), null, bad)
  })
})

describe('the rule update panel', () => {
  it('waits, names the rule still to do and offers to prepare it', () => {
    const html = render(update())
    assert.match(html, /Waiting for a rule change \(now\)/)
    assert.match(html, new RegExp(RULE))
    assert.match(html, /Prepare the rule change/)
    assert.doesNotMatch(render(update(), false), /Prepare the rule change/)
  })
  it('says live, and from when, only for the state the cell worked out', () => {
    const live = render(update({ state: 'LIVE', missingRules: [], ruleChanges: [item({ state: 'LIVE', status: 'APPROVED_FOR_RELEASE', runningCheck: 'MATCHES', runningRate: '0.031', approvedBy: 'user-third', approvedAt: '2026-12-28T11:00:00Z' })] }))
    assert.match(live, /It applies from 2027-04-01/)
    assert.match(live, /Live in the rules the app runs \(now\)/)
    assert.doesNotMatch(live, /Prepare the rule change/)
  })
  it('shows the rate the app runs while it is not live', () => {
    assert.match(render(update({ state: 'APPROVED', missingRules: [], ruleChanges: [item({ state: 'APPROVED' })] })), /the app runs 2\.9%, in force since 2022-01-01/)
  })
  it('warns when the rules hold a rate nobody approved', () => {
    const t = runningText(item({ runningCheck: 'MATCHES' }), '2027-04-01')
    assert.equal(t.bad, true)
    assert.match(t.text, /not approved/)
  })
  it('says why an approved change is not live', () => {
    const approved = (runningCheck, p = {}) => render(update({
      state: 'APPROVED', missingRules: [], ruleChanges: [item({ state: 'APPROVED', status: 'APPROVED_FOR_RELEASE', approvedBy: 'user-third', runningCheck })], ...p,
    }))
    assert.match(approved('OTHER_DATE', { reportedEffectiveFrom: '2027-05-01' }), /starts on 2027-04-01, but the reported change takes effect on 2027-05-01/)
    assert.match(approved('CHECK_BY_HAND'), /Check by hand/)
    assert.match(approved('OTHER_PACK'), /of pack <span class="mono">ZTAX-CP-GLOBAL-TELECOM<.*names another rule pack/)
    assert.match(approved('PACK_UNKNOWN', { runningPackId: undefined }), /cannot tell which rule pack it runs/)
    for (const c of ['OTHER_DATE', 'CHECK_BY_HAND', 'OTHER_PACK', 'PACK_UNKNOWN']) {
      assert.match(approved(c), /Approved by a different person \(now\)/)
      assert.doesNotMatch(approved(c), /The app is running this rate/)
    }
  })
  it('never treats an unknown answer as live', () => {
    assert.equal(updateMeaning('SOMETHING').tone, 'bad')
    assert.equal(runningText(item({ runningCheck: 'SOMETHING' }), '2027-04-01').bad, true)
    assert.match(runningText(item({ runningCheck: 'NOT_COMPARABLE' }), '2027-04-01').text, /cannot tell/)
  })
})

describe('preparing a rule change from a recommendation', () => {
  const change = {
    jurisdiction: 'US-NY', kind: 'RATE_CHANGE', title: 'SAMPLE rate change', publishedOn: '2026-12-01', effectiveFrom: '2027-04-01',
    source: { authority: 'NY', citation: 'Tax Law 186-e', edition: 'SAMPLE' },
  }
  const rec = (p = {}) => ({
    action: 'UPDATE_RULE', handoffRef: 'ztx-rcr:1:abc', targets: [{ kind: 'CONTENT_COMPONENT', ref: RULE }], ruleUpdate: update(), ...p,
  })
  it('fills in only what the two records say', () => {
    const s = startFrom(rec(), change)
    assert.equal(s.component, RULE)
    assert.equal(s.originRef, 'ztx-rcr:1:abc')
    assert.equal(s.effectiveFrom, '2027-04-01')
    assert.ok(!('rate' in s))
  })
  it('starts nothing when no rule is left, or it was not accepted', () => {
    assert.equal(startFrom(rec({ ruleUpdate: update({ missingRules: [], ruleChanges: [item()] }) }), change), null)
    assert.equal(startFrom(rec({ handoffRef: undefined }), change), null)
  })
  it('hands over by a draft no other page can mistake', () => {
    assert.deepEqual(handoverOf(prepareDraft('r1')), { prepareFor: 'r1' })
    assert.deepEqual(handoverOf(openDraft('c1')), { open: 'c1' })
    assert.equal(handoverOf('some text to classify'), null)
    assert.equal(handoverOf(undefined), null)
  })
})
