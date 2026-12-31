import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { AlertDetail, DismissForm, RecordChangeForm } from '../src/pages/regchange/AlertDetail.tsx'
import { ApprovalNote, Attention, CheckAnswer, CheckForm, PauseForm, SourceList, SourcesTable, Unreachable } from '../src/pages/regchange/SourceWatch.tsx'
import {
  ALERTS_SHOWN, alertChangeBody, alertEntries, automaticText, base64, checkBody, dismissalBody, EMPTY_ALERT_CHANGE, filterSources, isNew, latestCheckWarning, outcomeMeaning, PAGE_LIMIT, pauseBody, placesOf, readable,
  stateMeaning, wentBack, when,
} from '../src/pages/regchange/sources.ts'

const html = (component, props) => renderToStaticMarkup(createElement(component, props))
const AT = '2026-12-26T09:00:00.000000Z'
const SOURCE = {
  id: 'us-ny-tax-186-e', title: 'New York Tax Law section 186-e', authority: 'New York', citation: '186-e', jurisdiction: 'US-NY',
  url: 'https://example.invalid/186-e', format: 'HTML', expectedText: '186-e', rules: ['us-ny.excise-186e'], priority: 'P1', owner: 'NOT ASSIGNED',
  everyDays: 7, graceDays: 7, state: 'UNKNOWN', overdue: true, pauseVersion: 0,
}
const check = (outcome, over = {}) => ({ id: 'c1', sourceId: SOURCE.id, outcome, reason: 'the reason given', checkedAt: AT, bySystem: false, checkedBy: 'u1', ...over })
const alertOf = (...checks) => ({
  id: 'a1', sourceId: SOURCE.id, status: 'OPEN', version: checks.length, openedAt: AT, savedCopyReplaced: false,
  history: checks.map((c, i) => ({ seq: i + 1, kind: i === 0 ? 'OPENED' : 'CHECKED', check: c, recordedAt: AT, bySystem: c.bySystem, recordedBy: c.checkedBy })),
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
    for (const text of ['Unknown', '<td>Never</td>', 'Never checked', '<td>No alert</td>', 'every 7 days', 'Overdue']) assert.ok(never.includes(text), text)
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

  test('a PDF that differs says that a person must open it, and shows no words', () => {
    const c = check('POSSIBLE_CHANGE', { reason: 'the PDF differs from the saved one' })
    const shown = html(CheckAnswer, { result: { check: c, alert: alertOf(c) } })
    for (const text of ['Possible change', 'A person has to open it', 'a PDF is compared only as a file']) assert.ok(shown.includes(text), text)
    assert.doesNotMatch(shown, NO_CHANGE)
    assert.doesNotMatch(shown, /In the saved copy/)
  })

  test('the list is searched by words in any order and filtered by place', () => {
    const sources = [
      SOURCE,
      { ...SOURCE, id: 'us-ut-code-59-12-103', title: 'Utah: Utah Code 59-12-103', citation: 'Utah Code 59-12-103', jurisdiction: 'US-UT', format: 'PDF', authority: 'le.utah.gov', rules: ['us-ut.sales-telecom'] },
      { ...SOURCE, id: 'gb-vat-notice-741a', title: 'United Kingdom: Notice 741A', citation: 'Notice 741A', jurisdiction: 'GB', authority: 'www.gov.uk', rules: ['regime:gb-vat'] },
    ]
    const found = (search, place = '') => filterSources(sources, { search, place }).map((s) => s.jurisdiction)
    assert.deepEqual(found(''), ['US-NY', 'US-UT', 'GB'])
    assert.deepEqual(found('  '), ['US-NY', 'US-UT', 'GB'])
    assert.deepEqual(found('103  UTAH'), ['US-UT'])
    assert.deepEqual(found('pdf'), ['US-UT'])
    assert.deepEqual(found('gov.uk'), ['GB'])
    assert.deepEqual(found('sales-telecom'), ['US-UT'])
    assert.deepEqual(found('', 'GB'), ['GB'])
    assert.deepEqual(found('utah', 'GB'), [])
    assert.deepEqual(found('(.*'), [])
    assert.deepEqual(placesOf([...sources, SOURCE]), ['GB', 'US-NY', 'US-UT'])

    const list = (initial) => html(SourceList, { sources, selected: null, onSelect: () => {}, initial })
    for (const text of ['class="field ztax-field"><span>Search</span>', '<span>Place</span>', 'Showing 3 of 3 sources', '· PDF']) assert.ok(list().includes(text), text)
    assert.doesNotMatch(list(), />Clear</)
    const one = list({ search: 'utah', place: '' })
    assert.ok(one.includes('Showing 1 of 3 sources') && one.includes('>Clear<') && !one.includes('Notice 741A'))
    assert.match(list({ search: 'nothing like it', place: '' }), /Showing 0 of 3 sources.*No source matches/)
  })

  test('a long watch list is shown whole, each source with its open alert', () => {
    const sources = Array.from({ length: 178 }, (_, i) => ({ ...SOURCE, id: `source-${i}`, title: `Source ${i}`, openAlertId: `alert-${i}`, overdue: false }))
    const alerts = sources.map((s) => ({ ...alertOf(check('CHECK_FAILED')), id: s.openAlertId, sourceId: s.id }))
    assert.ok(ALERTS_SHOWN >= 2 * sources.length)
    const all = html(SourceList, { sources, selected: null, onSelect: () => {} })
    assert.ok(all.includes('Showing 178 of 178 sources'))
    assert.equal(all.match(/Source \d+</g).length, 178)
    const list = { pack: 'global-telecom', sources, asOf: AT }
    const attention = html(Attention, { list, alerts, onOpenAlert: () => {}, onOpenSource: () => {} })
    assert.ok(attention.includes('178 open alerts need a person'))
    assert.equal(attention.match(/raised by/g).length, 178)
    // Folded away, but not a change among them. A short list is open.
    assert.ok(attention.includes('<details><summary') && !attention.includes('with a possible change'))
    const changed = alerts.map((a, i) => i === 170 ? { ...a, changeCheckId: 'c1' } : a)
    assert.match(html(Attention, { list, alerts: changed, onOpenAlert: () => {}, onOpenSource: () => {} }), /178 open alerts need a person, 1 with a possible change/)
    assert.ok(html(Attention, { list: { ...list, sources: sources.slice(0, 10) }, alerts, onOpenAlert: () => {}, onOpenSource: () => {} }).includes('<details open=""'))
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

  test('a check the system made is shown as the system\'s', () => {
    const c = check('POSSIBLE_CHANGE', { bySystem: true, checkedBy: undefined, savedText: '2.9%', foundText: '3.1%' })
    assert.match(detail(alertOf(c)), /Raised 2026-12-26 09:00 UTC by <span[^>]*>System<\/span>/)
    assert.doesNotMatch(detail(alertOf(check('CHECK_FAILED'))), />System</)
  })

  test('open alerts and overdue sources are named at the top', () => {
    const list = (sources) => ({ pack: 'p', approved: true, automatic: true, asOf: '2026-12-26T10:00:00.000000Z', sources })
    const c = check('CHECK_FAILED', { bySystem: true, checkedBy: undefined })
    const show = (sources, alerts = []) => html(Attention, { list: list(sources), alerts, onOpenAlert: () => {}, onOpenSource: () => {} })
    const shown = show([{ ...SOURCE, openAlertId: 'a1' }, { ...SOURCE, id: 'b', title: 'Florida', lastGoodCheckAt: AT, lastCheckAt: '2026-12-26T09:30:00.000000Z' }], [alertOf(c)])
    for (const text of ['1 open alert needs a person', '>New</span>', 'raised by <strong>a failed check</strong> on 2026-12-26 09:00 UTC, found by the system.', 'There has been no check since.', '2 sources are overdue',
      'It has never been read.', 'Florida: It was last read on 2026-12-26 09:00 UTC. Later checks did not read the page.']) assert.ok(shown.includes(text), text)
    assert.match(show([{ ...SOURCE, overdue: false }]), /No open alert and no overdue source/)
    // A change is not hidden behind a check that failed before or after it.
    const mixed = { ...alertOf(c, check('POSSIBLE_CHANGE', { id: 'c-differs' }), check('CHECK_FAILED')), changeCheckId: 'c-differs' }
    const story = (alert) => show([{ ...SOURCE, openAlertId: 'a1' }], [alert]).replace(/<[^>]*>/g, '')
    assert.match(story(mixed), /raised by a failed check on .*A possible change was found on 2026-12-26 09:00 UTC\. The latest check, on .*, found: check failed\./)
    // "No change" is only ever what the latest check found, never what the alert is.
    assert.match(story(alertOf(c, check('UNCHANGED'))), /raised by a failed check on .* The latest check, on 2026-12-26 09:00 UTC, found: no change\./)
    assert.match(story(alertOf(check('REMOVED'), check('UNCHANGED'))), /raised by a page that was not there on/)
    const differs = check('POSSIBLE_CHANGE', { id: 'c-differs' })
    assert.match(story({ ...alertOf(differs, check('UNCHANGED')), changeCheckId: 'c-differs' }), /raised by a possible change on .*\. The latest check, on .*found: no change/)
    assert.match(story(alertOf(check('SOMETHING_NEW'))), /raised by a result this app does not know \(SOMETHING_NEW\)/)
    // An alert is named even when the alerts themselves could not be read.
    assert.match(show([{ ...SOURCE, overdue: false, openAlertId: 'a1' }]), /1 open alert needs a person/)
    assert.ok(isNew(alertOf(c), AT) && !isNew(alertOf(c), '2026-12-28T09:00:00.000000Z') && !isNew({ ...alertOf(c), status: 'DISMISSED' }, AT))
  })

  test('while the website cannot be reached the sources do not look fine', () => {
    assert.equal(html(Unreachable, { list: { sources: [] } }), '')
    const shown = html(Unreachable, { list: { unreachableSince: AT, sources: [] } })
    assert.match(shown, /role="alert".*cannot be reached.*since 2026-12-26 09:00 UTC, so it is checking no source/)
    const table = (unreachable) => html(SourceList, { sources: [{ ...SOURCE, state: 'HEALTHY' }, { ...SOURCE, id: 'b', state: 'SUSPENDED' }], selected: null, unreachable, onSelect: () => {} })
    assert.equal(table(true).split('Not being checked').length, 2)
    assert.doesNotMatch(table(false), /Not being checked/)
  })

  test('the screen says whether the system checks, and what it reads', () => {
    assert.match(automaticText({ automatic: false }), /are off/)
    assert.match(automaticText({ automatic: true }), /are on\. The system reads a test website.*never the official links/)
    assert.match(automaticText({ automatic: true, trialEveryMinutes: 3 }), /trial: the system also looks at every source about every 3 minutes\. It records a check only when it finds something new/)
    const row = html(SourcesTable, { sources: [{ ...SOURCE, nextCheckAt: '2026-12-26T09:03:00.000000Z' }], selected: null, onSelect: () => {} })
    assert.ok(row.includes('2026-12-26 09:03 UTC'))
  })

  test('where the system reads the official pages the screen says so and takes no upload', () => {
    const official = automaticText({ automatic: true, official: true })
    assert.match(official, /reads the real official pages.*only raises alerts.*never changes a tax rule.*only a person closes/)
    assert.doesNotMatch(official, /test website|trial/)
    assert.match(html(Unreachable, { list: { unreachableSince: AT, official: true, sources: [] } }), /reach any official website since/)
    const form = (over) => html(CheckForm, { source: SOURCE, onChecked: () => {}, ...over })
    assert.match(form({}), /Sample pages and PDFs only.*type="file"/)
    assert.match(form({ official: true }), /cannot upload a page.*not there/)
    assert.doesNotMatch(form({ official: true }), /type="file"|I will upload it|Sample/)
  })

  test('pausing and resuming ask for a reason and name the version read', () => {
    assert.ok('invalid' in pauseBody(SOURCE, '  '))
    assert.deepEqual(pauseBody(SOURCE, ' moving '), { expectedVersion: 0, paused: true, reason: 'moving' })
    assert.deepEqual(pauseBody({ ...SOURCE, state: 'SUSPENDED', pauseVersion: 1 }, 'back'), { expectedVersion: 1, paused: false, reason: 'back' })
    assert.match(html(PauseForm, { source: SOURCE, onDone: () => {} }), /Pause this source/)
    assert.match(html(PauseForm, { source: { ...SOURCE, state: 'SUSPENDED' }, onDone: () => {} }), /Resume this source/)
    assert.equal(stateMeaning('SUSPENDED').label, 'Paused')
    assert.equal(when(undefined), 'Never')
  })
})

const LATER = '2026-12-27T10:30:00.000000Z'
const differs = check('POSSIBLE_CHANGE', { id: 'c-differs', savedText: '2.9%', foundText: '3.1%', receivedSha256: 'ab'.repeat(32) })
const failed = check('CHECK_FAILED', { id: 'c-failed', checkedAt: LATER })
const OFFERED = { changeCheckId: 'c-differs', replacementCheckId: 'c-differs' }

describe('repeated checks in an alert', () => {
  const at = (n) => `2026-12-26T09:0${n}:00.000000Z`
  const bySystem = { bySystem: true, checkedBy: undefined }
  const down = (n, over = {}) => check('CHECK_FAILED', { id: `c${n}`, checkedAt: at(n), ...bySystem, ...over })
  const alert = (...checks) => {
    const a = alertOf(...checks)
    return { ...a, history: a.history.map((e) => ({ ...e, recordedAt: e.check.checkedAt })) }
  }
  const counts = (a, read = a.version) => alertEntries(a.history, read).map((e) => [e.event.seq, e.more])

  test('checks in a row that found the same are one entry with a count and the last time', () => {
    const a = alert(down(1), down(2), down(3))
    assert.deepEqual(counts(a), [[1, 2]])
    const shown = detail(a)
    assert.equal((shown.match(/the reason given/g) ?? []).length, 1)
    assert.match(shown, /Raised 2026-12-26 09:01 UTC.*found 2 more times in a row, last on 2026-12-26 09:03 UTC/)
    assert.match(detail(alert(down(1), down(2))), /found 1 more time in a row/)
    assert.doesNotMatch(detail(alert(down(1))), /more time/)
  })

  test('a check that differs in anything, or by another checker, is never folded away', () => {
    for (const over of [
      { outcome: 'REMOVED' }, { reason: 'another reason' }, { receivedSha256: 'cd'.repeat(32) }, { savedText: 'a' }, { foundText: 'b' },
      { bySystem: false, checkedBy: 'u1' },
    ]) assert.deepEqual(counts(alert(down(1), down(2, over), down(3))), [[1, 0], [2, 0], [3, 0]], JSON.stringify(over))
    const person = { bySystem: false, checkedBy: 'u1' }
    assert.deepEqual(counts(alert(down(1, person), down(2, { ...person, checkedBy: 'u2' }))), [[1, 0], [2, 0]])
  })

  test('new checks are not folded into the ones already read', () => {
    assert.deepEqual(counts(alert(down(1), down(2), down(3), down(4)), 2), [[1, 1], [3, 1]])
    assert.deepEqual(counts(alert(down(1), down(2)), 1), [[1, 0], [2, 0]])
  })
})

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
