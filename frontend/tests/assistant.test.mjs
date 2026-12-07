// Tests for the naming, wording, shared-code and decision read-back changes on the AI screens.
// No DOM here, so what is drawn is checked with react-dom/server and the rest in the source.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { AI_ASSISTANT_NAME, AI_DECIDED_BY_OTHER, AI_TIME_NOT_AVAILABLE } from '../src/components/ai/aiLabel.ts'
import { decidedTimeText } from '../src/components/ai/decidedTime.ts'
import { EndingText } from '../src/components/ai/EndingText.tsx'
import { ProposalCard, SavedDecision } from '../src/components/ai/ProposalCard.tsx'
import { SAMPLE_ITEMS } from '../src/components/ai/sampleItems.ts'
import { finishDecision, settleDecision } from '../src/components/ai/settleDecision.ts'
import { viewOfDecision } from '../src/components/ai/viewOfDecision.ts'
import { earlierDeciderText } from '../src/components/ai/viewOfDecider.ts'
import { Assistant } from '../src/home/Assistant.tsx'
import { Submit } from '../src/ui/kit.tsx'
import { ExplanationBody } from '../src/pages/obligations/ObligationExplainPanel.tsx'
import { viewOfExplanationWaiting } from '../src/pages/obligations/viewOfExplanation.ts'

const html = (component, props) => renderToStaticMarkup(createElement(component, props))
const root = join(process.cwd(), 'src')
const read = (...parts) => readFileSync(join(root, ...parts), 'utf8')
const noop = () => undefined
const walk = (dir) => readdirSync(dir).flatMap((f) => {
  const p = join(dir, f)
  return statSync(p).isDirectory() ? walk(p) : /\.(ts|tsx)$/.test(f) ? [p] : []
})

const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01'
const proposal = {
  id: ID, subjectRef: 'sku:A', proposedCode: 'ontology:telecom/voice/mobile', authoritative: false,
  provenance: { useCase: 'u', modelProfile: 'model:fake-v1', providerProfile: 'provider:fake', promptProfile: 'prompt:v1', aiTrainVersion: 't1', invocationId: 'call-1' },
}
const record = (over = {}) => ({
  proposalId: ID, subjectRef: 'sku:A', proposedCode: 'ontology:telecom/voice/mobile', action: 'REJECT',
  reason: 'SECRET-REASON-TEXT', note: 'SECRET-NOTE-TEXT', tenantId: ID, reviewerUserId: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e77',
  decidedAt: '2026-12-01T09:00:00.000000Z', ...over,
})

describe('C1: one name for the classification screen', () => {
  const NAME = 'Classification Assistant'
  test('the Home card, the page title and both menu entries use it', () => {
    assert.equal(AI_ASSISTANT_NAME, NAME)
    assert.ok(html(Assistant, { onNavigate: noop }).includes(`>${NAME}</h2>`))
    assert.ok(html(Assistant, { onNavigate: noop }).includes('Beta'))
    // The name is one constant, used by all four places; no other file spells it out.
    assert.match(read('pages', 'IntelligencePage.tsx'), /<PageHeader title=\{AI_ASSISTANT_NAME\}/)
    assert.match(read('home', 'Assistant.tsx'), />\{AI_ASSISTANT_NAME\}<\/h2>/)
    const side = read('components', 'layout', 'Sidebar.tsx')
    assert.match(side, /id: 'determine\.classification', label: AI_ASSISTANT_NAME, target: at\('intelligence'\)/)
    assert.match(side, /id: 'intelligence\.assistant', label: AI_ASSISTANT_NAME, target: at\('intelligence'\)/)
    for (const file of walk(root)) {
      if (file.endsWith('aiLabel.ts')) continue
      assert.ok(!/Classification [Aa]ssistant/.test(readFileSync(file, 'utf8').replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, '')), file)
    }
  })
  test('the route key, the domain and the other four entries are untouched', () => {
    const side = read('components', 'layout', 'Sidebar.tsx')
    assert.match(side, /id: 'intelligence', label: 'Intelligence'/)
    for (const label of ['Regulatory Change Feed', 'Tax Impact Analysis', 'Coverage Intelligence', 'Review Recommendations']) {
      assert.ok(side.includes(`label: '${label}'`), label)
    }
    assert.ok(!/Service Classification|AI Assistant/.test(side + read('home', 'Assistant.tsx') + read('pages', 'IntelligencePage.tsx')))
  })
})

describe('C3: one ellipsis, and role names in words', () => {
  test('the explain panel waits with the single ellipsis character', () => {
    const out = html(ExplanationBody, { view: null, slow: viewOfExplanationWaiting(0), shownElapsed: null, onRetry: noop, onClose: noop })
    assert.ok(out.includes('Asking the AI…'))
    assert.ok(!out.includes('Asking the AI...'))
  })
  test('no sentence names OPERATOR or ANALYST as a role in capitals', () => {
    for (const file of walk(root)) {
      const text = readFileSync(file, 'utf8')
      assert.ok(!/\b(?:OPERATOR|ANALYST)(?: or (?:OPERATOR|ANALYST))? role\b/.test(text), file)
    }
  })
  test('the role values used in code are unchanged', () => {
    assert.match(read('pages', 'IntelligencePage.tsx'), /r === 'OPERATOR' \|\| r === 'ANALYST'/)
  })
})

describe('C4: the decided time reads as a date', () => {
  test('it is shown by the shared instant helper, not as the raw string', () => {
    const out = html(SavedDecision, { view: viewOfDecision({ ok: true }), saved: record(), proposal, signedIn: null })
    assert.ok(out.includes('01 Dec 2026, 09:00 (UTC)'))
    assert.ok(!out.includes('2026-12-01T09:00'))
    assert.match(read('components', 'ai', 'decidedTime.ts'), /import \{ instant \} from '\.\.\/\.\.\/dashboard\/format'/)
  })
})

describe('C5: one copy of the shared pieces', () => {
  test('the Home card offers every shared sample, and the page fills its form from the same list', () => {
    const out = html(Assistant, { onNavigate: noop })
    for (const item of SAMPLE_ITEMS) assert.ok(out.includes(item.description), item.subjectRef)
    assert.match(read('pages', 'IntelligencePage.tsx'), /import \{ SAMPLE_ITEMS \} from '\.\.\/components\/ai\/sampleItems'/)
    assert.ok(!/const sampleItems|const SUGGESTIONS/.test(read('pages', 'IntelligencePage.tsx') + read('home', 'Assistant.tsx')))
  })
  test('the ending text is defined once and used by both screens', () => {
    const out = html(EndingText, { view: { headline: 'Head', sentence: 'Sentence' } })
    assert.match(out, /<p class="ztax-note ztax-intel-lead">Head<\/p><p class="ztax-note ztax-intel-flush">Sentence<\/p>/)
    for (const file of [['pages', 'intelligence', 'ProposalStatus.tsx'], ['pages', 'obligations', 'ObligationExplainPanel.tsx']]) {
      const src = read(...file)
      assert.ok(!/const EndingText/.test(src), file.join('/'))
      assert.ok(/import \{ EndingText \}/.test(src), file.join('/'))
    }
  })
})

describe('C6: unused rule gone, repeated styles named', () => {
  test('the advisory badge rule is gone from the css and nothing uses it', () => {
    assert.ok(!read('pages', 'intelligence', 'intelligence.css').includes('ztax-intel-badge--advisory'))
    for (const file of walk(root)) assert.ok(!readFileSync(file, 'utf8').includes('ztax-intel-badge--advisory'), file)
  })
  test('the three named classes exist, and the repeated inline styles are gone from the AI components', () => {
    const css = read('pages', 'intelligence', 'intelligence.css')
    for (const c of ['ztax-intel-lead', 'ztax-intel-flush', 'ztax-intel-strong']) assert.ok(css.includes(`.ztax-note.${c} {`), c)
    for (const file of [['components', 'ai', 'ProposalCard.tsx'], ['components', 'ai', 'EndingText.tsx'], ['pages', 'intelligence', 'ProposalStatus.tsx']]) {
      assert.ok(!/fontWeight: 600|style=\{\{ marginTop: 0 \}\}/.test(read(...file)), file.join('/'))
    }
  })
})

describe('C7: the disabled menu entry is gone', () => {
  test('every entry has a target and nothing says "not available"', () => {
    const side = read('components', 'layout', 'Sidebar.tsx')
    assert.ok(!/NOT_BUILT|Not available in this build/.test(side))
    assert.match(side, /readonly target: NavTarget/)
    for (const line of side.split('\n').filter((l) => /^\s*\{ id: '/.test(l))) assert.ok(line.includes('target:'), line)
  })
})

describe('C8: the Home card says the subject reference is still needed', () => {
  test('the sentence under the title says so', () => {
    const out = html(Assistant, { onNavigate: noop })
    assert.ok(out.includes('subject reference on the next screen'))
  })
})

describe('C9: plain labels in the card', () => {
  const out = html(ProposalCard, { proposal })
  test('the table and the evidence row use the plain labels', () => {
    assert.ok(out.includes('<th scope="row">Prompt version</th>'))
    assert.ok(out.includes('<th scope="row">AI release</th>'))
    assert.ok(out.includes('<th scope="row">Use case</th>'))
    assert.ok(!out.includes('<th scope="row">Prompt</th>'))
    assert.ok(out.includes('>Call record id<'))
    assert.ok(read('pages', 'obligations', 'ObligationExplainPanel.tsx').includes('<dt>Call record id</dt>'))
    assert.ok(!read('pages', 'obligations', 'ObligationExplainPanel.tsx').includes('Evidence id'))
    assert.ok(!read('pages', 'intelligence', 'intelligence.css').includes('Evidence id'))
    assert.ok(!out.includes('>Evidence id<'))
  })
  test('"ontology node" is not in any sentence, the "ontology:" examples are', () => {
    assert.ok(out.includes('approved classification code'))
    for (const file of walk(root)) assert.ok(!/ontology node/.test(readFileSync(file, 'utf8')), file)
    assert.ok(read('components', 'ai', 'aiLabel.ts').includes('ontology:telecom/voice/mobile'))
  })
})

describe('B5: a 409 reads the decision back once', () => {
  const conflict = { ok: false, error: Object.assign(new Error('409'), { status: 409 }) }
  const reader = (result) => { const calls = { n: 0 }; return { calls, read: () => { calls.n += 1; return typeof result === 'function' ? result() : Promise.resolve(result) } } }

  test('409 then success: the earlier record is returned and flagged', async () => {
    const r = reader({ ok: true, data: record() })
    const s = await settleDecision(conflict, r.read)
    assert.equal(r.calls.n, 1)
    assert.equal(s.view.state, 'already')
    assert.equal(s.earlier, true)
    assert.equal(s.saved.action, 'REJECT')
  })
  test('409 then a failed read, or a thrown one: today\'s 409 message stands', async () => {
    for (const result of [{ ok: false, error: { status: 500 } }, () => Promise.reject(new Error('down'))]) {
      const r = reader(result)
      const s = await settleDecision(conflict, r.read)
      assert.equal(r.calls.n, 1)
      assert.equal(s.view.state, 'already')
      assert.equal(s.saved, null)
      assert.equal(s.earlier, false)
    }
  })
  test('no read at any other time', async () => {
    const endings = [
      { ok: true, data: record() },
      { ok: false, error: { status: 400 } }, { ok: false, error: { status: 401 } }, { ok: false, error: { status: 403 } },
      { ok: false, error: { status: 500 } }, { ok: false, error: { status: 503 } }, { ok: false, error: null },
    ]
    for (const e of endings) {
      const r = reader({ ok: true, data: record() })
      await settleDecision(e, r.read)
      assert.equal(r.calls.n, 0, JSON.stringify(e))
    }
  })
  test('a record just saved here keeps being shown as before, with its reason and note', async () => {
    const s = await settleDecision({ ok: true, data: record() }, () => Promise.reject(new Error('never')))
    assert.equal(s.earlier, false)
    const out = html(SavedDecision, { view: s.view, saved: s.saved, proposal, signedIn: null, earlier: s.earlier })
    assert.ok(out.includes('SECRET-REASON-TEXT') && out.includes('SECRET-NOTE-TEXT'))
  })
  test('an earlier record says who, what and when, and never shows the reason or the note', async () => {
    const s = await settleDecision(conflict, () => Promise.resolve({ ok: true, data: record() }))
    const out = html(SavedDecision, { view: s.view, saved: s.saved, proposal, signedIn: { id: 'someone-else', displayName: 'Grace' }, earlier: s.earlier })
    assert.ok(out.includes(AI_DECIDED_BY_OTHER))
    assert.equal(AI_DECIDED_BY_OTHER, 'Decided by another person')
    assert.ok(out.includes('Reject'))
    assert.ok(out.includes('01 Dec 2026, 09:00 (UTC)'))
    assert.ok(!out.includes('SECRET-REASON-TEXT') && !out.includes('SECRET-NOTE-TEXT'))
    assert.ok(!out.includes('01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e77'))
  })
  test('an earlier record by the signed-in person says "you"; a Modify shows its codes', async () => {
    const mine = record({ action: 'MODIFY', modifiedCode: 'ontology:telecom/voice/fixed', reviewerUserId: 'me' })
    const out = html(SavedDecision, { view: viewOfDecision({ ok: false, error: { status: 409 } }), saved: mine, proposal, signedIn: { id: 'me' }, earlier: true })
    assert.ok(out.includes('Decided by you'))
    assert.ok(out.includes('ontology:telecom/voice/fixed'))
    assert.ok(!out.includes('SECRET-REASON-TEXT'))
  })
  test('the card asks the service through finishDecision and the SDK method, once', () => {
    const src = read('components', 'ai', 'ProposalCard.tsx')
    assert.equal((src.match(/getClassificationDecision/g) ?? []).length, 1)
    assert.match(src, /finishDecision\(\s*\(\) => ztax\.recordClassificationDecision\(built\.request\),\s*\(\) => ztax\.getClassificationDecision\(built\.request\.proposalId\),/)
  })
})

describe('B2b: the Propose button keeps focus while busy', () => {
  test('with keepFocus it is aria-disabled, not disabled; without it, it stays disabled', () => {
    const on = html(Submit, { busy: true, keepFocus: true, children: 'Go' })
    assert.ok(on.includes('aria-disabled="true"') && !/ disabled/.test(on))
    const off = html(Submit, { busy: true, children: 'Go' })
    assert.ok(/ disabled/.test(off) && !off.includes('aria-disabled'))
    const idle = html(Submit, { busy: false, keepFocus: true, children: 'Go' })
    assert.ok(!/ disabled/.test(idle) && !idle.includes('aria-disabled'))
  })
  test('only the Intelligence page opts in, and its handler ignores a press while busy', () => {
    const page = read('pages', 'IntelligencePage.tsx')
    assert.match(page, /<Submit busy=\{action\.busy\} keepFocus>/)
    assert.match(page, /e\.preventDefault\(\)[\s\S]{0,200}if \(action\.busy\) return/)
    for (const file of walk(root)) {
      if (file.endsWith('IntelligencePage.tsx') || file.endsWith('kit.tsx')) continue
      assert.ok(!/<Submit[^>]*keepFocus/.test(readFileSync(file, 'utf8')), file)
    }
  })
})

describe('finishDecision: nothing runs after the panel has gone', () => {
  const ok = { ok: true, data: record() }
  const conflict = { ok: false, error: { status: 409 } }
  const hooks = (mounted) => {
    const calls = []
    return {
      calls,
      hooks: {
        isMounted: () => mounted(),
        onFailure: (v) => calls.push(['failure', v.state]),
        onRecorded: (s) => calls.push(['recorded', s.view.state]),
        onDecided: (v) => calls.push(['decided', v.state]),
        onSaved: () => calls.push(['saved']),
      },
    }
  }

  test('mounted: a saved decision records, announces and accepts, in that order', async () => {
    const h = hooks(() => true)
    await finishDecision(() => Promise.resolve(ok), () => Promise.reject(new Error('no read')), h.hooks)
    assert.deepEqual(h.calls, [['recorded', 'saved'], ['decided', 'saved'], ['saved']])
  })
  test('mounted: a 409 records and announces but never calls onSaved', async () => {
    const h = hooks(() => true)
    await finishDecision(() => Promise.resolve(conflict), () => Promise.resolve(ok), h.hooks)
    assert.deepEqual(h.calls, [['recorded', 'already'], ['decided', 'already']])
  })
  test('mounted: a refusal and a thrown send both end as a failure', async () => {
    for (const send of [() => Promise.resolve({ ok: false, error: { status: 400 } }), () => Promise.reject(new Error('down'))]) {
      const h = hooks(() => true)
      await finishDecision(send, () => Promise.resolve(ok), h.hooks)
      assert.deepEqual(h.calls.map((c) => c[0]), ['failure'])
    }
  })
  test('gone before the save ends: no hook runs for any ending', async () => {
    for (const send of [() => Promise.resolve(ok), () => Promise.resolve(conflict), () => Promise.resolve({ ok: false, error: { status: 400 } }), () => Promise.reject(new Error('down'))]) {
      const h = hooks(() => false)
      await finishDecision(send, () => Promise.resolve(ok), h.hooks)
      assert.deepEqual(h.calls, [])
    }
  })
  test('gone during the read-back after a 409: no hook runs', async () => {
    let mounted = true
    const h = hooks(() => mounted)
    await finishDecision(() => Promise.resolve(conflict), () => { mounted = false; return Promise.resolve(ok) }, h.hooks)
    assert.deepEqual(h.calls, [])
  })
  test('the panel wires it to a mounted flag that its cleanup clears, and still sets inFlight as before', () => {
    const src = read('components', 'ai', 'ProposalCard.tsx')
    assert.match(src, /const mounted = useRef\(true\)/)
    assert.match(src, /return \(\) => \{ mounted\.current = false \}/)
    assert.match(src, /isMounted: \(\) => mounted\.current/)
    assert.match(src, /inFlight\.current = false\s+if \(mounted\.current\) setSaving\(false\)/)
  })
})

describe('the Decided time never throws', () => {
  test('a good value keeps the normal format', () => {
    assert.equal(decidedTimeText('2026-12-01T09:00:00.000000Z'), '01 Dec 2026, 09:00 (UTC)')
  })
  test('missing, empty, not text and malformed values say the time is not available', () => {
    for (const v of [undefined, null, '', '   ', 5, {}, 'yesterday', '2026-13-45T99:99:00Z', 'not-a-time', '2026-12-01']) {
      assert.equal(decidedTimeText(v), AI_TIME_NOT_AVAILABLE, String(v))
    }
    assert.equal(AI_TIME_NOT_AVAILABLE, 'Time not available')
  })
  test('the saved decision renders with a missing or malformed time', () => {
    for (const decidedAt of [undefined, '', 'garbage']) {
      const out = html(SavedDecision, { view: viewOfDecision({ ok: true }), saved: record({ decidedAt }), proposal, signedIn: null })
      assert.ok(out.includes('<dd>Time not available</dd>'))
    }
  })
})

describe('who decided, on a decision read back after a 409', () => {
  const REVIEWER = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e77'
  test('the signed-in person with the same id is named', () => {
    assert.equal(earlierDeciderText({ id: REVIEWER, displayName: 'Grace Hopper' }, REVIEWER), 'Decided by Grace Hopper')
    assert.equal(earlierDeciderText({ id: REVIEWER }, REVIEWER), 'Decided by you')
  })
  test('a different id, no id, an empty id and no signed-in person all say another person', () => {
    for (const person of [{ id: 'someone-else', displayName: 'Grace' }, { displayName: 'Grace' }, { id: '', displayName: 'Grace' }, { id: 5 }, null, undefined]) {
      assert.equal(earlierDeciderText(person, REVIEWER), AI_DECIDED_BY_OTHER, JSON.stringify(person))
    }
    assert.equal(earlierDeciderText({ id: REVIEWER }, undefined), AI_DECIDED_BY_OTHER)
    assert.equal(earlierDeciderText({ id: REVIEWER }, ''), AI_DECIDED_BY_OTHER)
  })
  test('rendered: an earlier record with a person who has no id never says "you"', () => {
    for (const signedIn of [{ displayName: 'Grace' }, null]) {
      const out = html(SavedDecision, { view: viewOfDecision({ ok: false, error: { status: 409 } }), saved: record(), proposal, signedIn, earlier: true })
      assert.ok(out.includes(AI_DECIDED_BY_OTHER))
      assert.ok(!out.includes('Decided by you') && !out.includes('Grace'))
    }
  })
  test('a record saved on this screen is unchanged: the signed-in person is named, with or without an id', () => {
    const view = viewOfDecision({ ok: true })
    assert.ok(html(SavedDecision, { view, saved: record(), proposal, signedIn: { displayName: 'Grace' } }).includes('Decided by Grace'))
    assert.ok(html(SavedDecision, { view, saved: record(), proposal, signedIn: null }).includes('Decided by you'))
  })
})
