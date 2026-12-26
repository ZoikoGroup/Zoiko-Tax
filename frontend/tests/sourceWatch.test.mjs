import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { AlertDetail, DismissForm, RecordChangeForm } from '../src/pages/regchange/AlertDetail.tsx'
import { ApprovalNote, CheckAnswer, SourcesTable } from '../src/pages/regchange/SourceWatch.tsx'
import {
  alertChangeBody, base64, checkBody, dismissalBody, EMPTY_ALERT_CHANGE, latestCheckWarning, needsCheck, outcomeMeaning, PAGE_LIMIT, readable,
  stateMeaning, wentBack, when,
} from '../src/pages/regchange/sources.ts'

const html = (component, props) => renderToStaticMarkup(createElement(component, props))
const AT = '2026-12-26T09:00:00.000000Z'
const SOURCE = {
  id: 'us-ny-tax-186-e', title: 'New York Tax Law section 186-e', authority: 'New York', citation: '186-e', jurisdiction: 'US-NY',
  url: 'https://example.invalid/186-e', expectedText: '186-e', rules: ['us-ny.excise-186e'], priority: 'P1', owner: 'NOT ASSIGNED',
  everyDays: 7, graceDays: 7, state: 'UNKNOWN',
}
const check = (outcome, over = {}) => ({ id: 'c1', sourceId: SOURCE.id, outcome, reason: 'the reason given', checkedAt: AT, checkedBy: 'u1', ...over })
const alertOf = (...checks) => ({
  id: 'a1', sourceId: SOURCE.id, status: 'OPEN', version: checks.length, openedAt: AT, savedCopyReplaced: false,
  history: checks.map((c, i) => ({ seq: i + 1, kind: i === 0 ? 'OPENED' : 'CHECKED', check: c, recordedAt: AT, recordedBy: 'u1' })),
})
const detail = (alert, over = {}) => html(AlertDetail, {
  alert, source: SOURCE, title: SOURCE.title, roles: ['ANALYST'], names: new Map([['u1', 'Test Reviewer']]), onReload: () => {}, onOpenChange: () => {}, onClose: () => {}, ...over,
})
const NO_CHANGE = /no change|identical|words are the same/i

describe('source watch', () => {
  test('a list that is not approved says so, and an approved one does not', () => {
    const note = (over) => html(ApprovalNote, { list: { pack: 'global-telecom', approved: false, asOf: AT, sources: [], ...over } })
    assert.match(note({}), /NOT APPROVED/)
    assert.match(note({}), /placeholders until the Tax Lead approves/)
    assert.equal(note({ approved: true }), '')
    assert.equal(note({ pack: undefined }), '')
  })

  test('a failed check, a missing page and a result not known are never worded as no change', () => {
    for (const outcome of ['CHECK_FAILED', 'REMOVED', 'SOMETHING_NEW']) {
      const c = check(outcome)
      for (const shown of [
        html(CheckAnswer, { result: { check: c, alert: alertOf(c) } }),
        detail(alertOf(c)),
        html(SourcesTable, { sources: [{ ...SOURCE, state: 'DEGRADED', lastOutcome: outcome, lastCheckAt: AT }], selected: null, onSelect: () => {} }),
      ]) {
        assert.doesNotMatch(shown, NO_CHANGE, outcome)
        assert.doesNotMatch(shown, /ztax-status--ok/, outcome)
      }
      assert.equal(outcomeMeaning(outcome).tone, 'bad')
    }
    assert.match(html(CheckAnswer, { result: { check: check('UNCHANGED') } }), NO_CHANGE)
  })

  test('only a page that was read and says the same is shown as good', () => {
    const good = ['FIRST_COPY', 'UNCHANGED', 'LAYOUT_ONLY', 'POSSIBLE_CHANGE', 'REMOVED', 'CHECK_FAILED'].filter((o) => outcomeMeaning(o).tone === 'ok')
    assert.deepEqual(good, ['UNCHANGED', 'LAYOUT_ONLY'])
    const states = ['HEALTHY', 'DEGRADED', 'STALE', 'UNKNOWN', 'SUSPENDED', 'NEW_STATE'].filter((s) => stateMeaning(s).tone === 'ok')
    assert.deepEqual(states, ['HEALTHY'])
  })

  test('the table shows the state, the last good check, the last check and an open alert', () => {
    const row = (over) => html(SourcesTable, { sources: [{ ...SOURCE, ...over }], selected: null, onSelect: () => {} })
    const never = row({})
    for (const text of ['Unknown', '<td>Never</td>', 'Never checked', '<td>None</td>', 'every 7 days']) assert.ok(never.includes(text), text)
    const failed = row({ state: 'DEGRADED', lastGoodCheckAt: AT, lastCheckAt: '2026-12-27T10:30:00.000000Z', lastOutcome: 'CHECK_FAILED', openAlertId: 'a1' })
    for (const text of ['Degraded', '2026-12-26 09:00 UTC', 'Check failed', '2026-12-27 10:30 UTC', '>Open</span>']) assert.ok(failed.includes(text), text)
  })

  test('a possible change shows both texts, as text', () => {
    const c = check('POSSIBLE_CHANGE', { savedText: 'Mobile 2.9%', foundText: 'Mobile <b>3.1%</b>' })
    const shown = html(CheckAnswer, { result: { check: c, alert: alertOf(c) } })
    assert.match(shown, /An alert was raised/)
    assert.ok(shown.includes('Mobile 2.9%') && shown.includes('Mobile &lt;b&gt;3.1%&lt;/b&gt;'))
    assert.ok(!shown.includes('<b>'))
    assert.match(html(CheckAnswer, { result: { check: c, alert: alertOf(check('REMOVED'), c) } }), /already had an open alert/)
    assert.match(html(CheckAnswer, { result: { check: check('FIRST_COPY') } }), /No alert was needed/)
  })

  test('layout tags are left out of the texts, but never when they are the difference', () => {
    const cell = (rate) => `Mobile </td> <td> ${rate} </td> </tr> </table> <p> From 1 May. </p> </body>`
    assert.deepEqual(readable(cell('2.9%'), cell('3.1%')), ['Mobile · 2.9%\nFrom 1 May.', 'Mobile · 3.1%\nFrom 1 May.'])
    assert.deepEqual(readable('<p> a </p>', '<li> a </li>'), ['<p> a </p>', '<li> a </li>'])
    // A tag that can change the meaning stays: struck-out text is not in force.
    assert.deepEqual(readable('<td> 2.9% </td>', '<td> <s> 2.9% </s> </td>'), ['2.9%', '<s> 2.9% </s>'])
  })

  test('an alert lists every check with who made it', () => {
    const shown = detail(alertOf(check('CHECK_FAILED'), check('UNCHANGED')))
    for (const text of ['Raised 2026-12-26 09:00 UTC', 'Checked again', 'Test Reviewer', 'changes no tax rule and no rate']) assert.ok(shown.includes(text), text)
  })

  test('a check sends the page as it is, or nothing but what was found', () => {
    const bytes = Uint8Array.from({ length: 20_000 }, (_, i) => (i * 7) % 256)
    assert.deepEqual(new Uint8Array(Buffer.from(base64(bytes), 'base64')), bytes)
    assert.deepEqual(checkBody('PAGE', bytes), { found: 'PAGE', page: base64(bytes) })
    assert.deepEqual(checkBody('COULD_NOT_READ', bytes), { found: 'COULD_NOT_READ' })
    for (const page of [null, new Uint8Array(0), new Uint8Array(PAGE_LIMIT + 1)]) assert.ok('invalid' in checkBody('PAGE', page))
  })

  test('sources that were never read, are overdue or failed need a check', () => {
    assert.deepEqual(['HEALTHY', 'DEGRADED', 'STALE', 'UNKNOWN', 'SUSPENDED'].filter((state) => needsCheck({ ...SOURCE, state })), ['DEGRADED', 'STALE', 'UNKNOWN'])
    assert.equal(when(undefined), 'Never')
  })
})

const LATER = '2026-12-27T10:30:00.000000Z'
const differs = check('POSSIBLE_CHANGE', { id: 'c-differs', savedText: '2.9%', foundText: '3.1%', receivedSha256: 'ab'.repeat(32) })
const failed = check('CHECK_FAILED', { id: 'c-failed', checkedAt: LATER })
const OFFERED = { changeCheckId: 'c-differs', replacementCheckId: 'c-differs' }

describe('closing a source alert', () => {
  const RECORD = 'Record a regulatory change<'
  const DISMISS = 'Dismiss with a reason<'

  test('a change is offered only when a page differs, and dismissing only to an analyst', () => {
    const offers = (alert, roles) => { const h = detail(alert, { roles }); return [h.includes(RECORD), h.includes(DISMISS)] }
    const open = { ...alertOf(differs), ...OFFERED }
    assert.deepEqual(offers(open, ['ANALYST']), [true, true])
    assert.deepEqual(offers(open, ['OPERATOR']), [true, false])
    assert.deepEqual(offers(open, ['AUDITOR']), [false, false])
    assert.deepEqual(offers(alertOf(failed), ['ANALYST']), [false, true])
    assert.match(detail(alertOf(failed)), /none of its checks read a page that differs/)
    assert.match(detail(open, { roles: ['OPERATOR'] }), /needs the Analyst role/)
    // A source no longer watched has no authority or citation to fill in.
    assert.ok(!detail(open, { source: undefined }).includes(RECORD))
  })

  test('a latest check that did not read the page is said before closing', () => {
    const warned = latestCheckWarning(alertOf(differs, failed))
    assert.match(warned, /latest check failed, on 2026-12-27 10:30 UTC.*not known.*last page that was read is from 2026-12-26 09:00 UTC/)
    const shown = detail({ ...alertOf(differs, failed), ...OFFERED })
    assert.ok(shown.includes('The latest check failed') && shown.indexOf('The latest check failed') < shown.indexOf(RECORD))
    assert.match(latestCheckWarning(alertOf(check('REMOVED'))), /page is not there.*No check in this alert has read the page/)
    assert.match(latestCheckWarning(alertOf(check('SOMETHING_NEW'))), /latest check failed/)
    for (const outcome of ['POSSIBLE_CHANGE', 'UNCHANGED', 'LAYOUT_ONLY', 'FIRST_COPY']) assert.equal(latestCheckWarning(alertOf(failed, check(outcome))), null)
  })

  test('the form shows what the alert knows and guesses nothing else', () => {
    const alert = { ...alertOf(differs, failed), ...OFFERED }
    const shown = html(RecordChangeForm, { alert, source: SOURCE, read: 2, blocked: false, onReload: () => {} })
    for (const text of ['US-NY', 'New York', '186-e', SOURCE.url, 'ab'.repeat(32), 'a1', 'Nothing is filled in for you']) assert.ok(shown.includes(text), text)
    assert.match(shown, /<option value="" selected="">Choose…/)
    assert.equal((shown.match(/type="date" required="" value=""/g) ?? []).length, 2)
    assert.deepEqual(Object.values(EMPTY_ALERT_CHANGE).filter((v) => v !== ''), [])
  })

  test('the box for the saved copy is there only for a page that was read and differs, and starts empty', () => {
    const box = (over) => html(DismissForm, { alert: { ...alertOf(differs, failed), ...over }, read: 2, blocked: false, onReload: () => {} })
    const offered = box(OFFERED)
    assert.match(offered, /type="checkbox"/)
    assert.doesNotMatch(offered, /checked=""/)
    assert.match(offered, /page read on 2026-12-26 09:00 UTC the new saved copy/)
    const none = box({ changeCheckId: 'c-differs' })
    assert.doesNotMatch(none, /checkbox/)
    assert.match(none, /The saved copy stays as it is/)
  })

  test('a page that went back to what it was is pointed out', () => {
    const alert = { ...alertOf(differs, check('UNCHANGED')), changeCheckId: 'c-differs' }
    assert.ok(wentBack(alert) && !wentBack({ ...alert, ...OFFERED }) && !wentBack(alertOf(failed)))
    assert.match(html(RecordChangeForm, { alert, source: SOURCE, read: 2, blocked: false, onReload: () => {} }), /the same as the saved copy again/)
  })

  test('a closed alert links to its change and says what became of the saved copy', () => {
    const closed = { ...alertOf(differs), status: 'CHANGE_RECORDED', savedCopyReplaced: true }
    closed.history = [...closed.history, { seq: 2, kind: 'CHANGE_RECORDED', changeId: 'chg', recordedAt: LATER, recordedBy: 'u1' }]
    const shown = detail(closed)
    for (const text of ['Open the change in the Regulatory Change Feed', 'became the saved copy', 'Change recorded 2026-12-27 10:30 UTC']) assert.ok(shown.includes(text), text)
    assert.ok(!shown.includes(RECORD) && !shown.includes(DISMISS))
    const dismissed = detail({ ...alertOf(differs), status: 'DISMISSED', history: [...alertOf(differs).history, { seq: 2, kind: 'DISMISSED', reason: 'wording only', recordedAt: LATER, recordedBy: 'u1' }] })
    for (const text of ['Reason: wording only', 'left as it was']) assert.ok(dismissed.includes(text), text)
    assert.ok(!dismissed.includes('Open the change'))
  })

  test('closing names the version read, and is not sent with anything missing', () => {
    const full = { ...EMPTY_ALERT_CHANGE, kind: 'RATE_CHANGE', title: ' SAMPLE ', edition: 'S-1', publishedOn: '2026-12-24', effectiveFrom: '2027-04-01' }
    assert.deepEqual(alertChangeBody(full, 2, true), {
      expectedVersion: 2, kind: 'RATE_CHANGE', title: 'SAMPLE', edition: 'S-1', publishedOn: '2026-12-24', effectiveFrom: '2027-04-01',
      serviceFamilies: [], taxTypes: [], replaceSavedCopy: true,
    })
    for (const k of ['kind', 'title', 'edition', 'publishedOn', 'effectiveFrom']) assert.ok('invalid' in alertChangeBody({ ...full, [k]: '' }, 2, false), k)
    assert.ok('invalid' in alertChangeBody({ ...full, kind: 'BACKDATED_RULE' }, 2, false))
    assert.deepEqual(dismissalBody(' wording ', 2, false), { expectedVersion: 2, reason: 'wording', replaceSavedCopy: false })
    assert.ok('invalid' in dismissalBody('  ', 2, false))
  })
})
