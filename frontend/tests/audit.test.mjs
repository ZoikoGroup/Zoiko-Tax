// Tests for the audit fixes on the AI screens: wording by status, the test-model badge, the status
// region, focus, the stale hint, the provenance label and the layout rules. There is no DOM, so what
// is drawn is checked with react-dom/server and what needs a real page (focus moving, a key press)
// is checked in the source and listed as untested in the report.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import {
  AI_DECISION_SAVED_LINE, AI_ENTERED_BY_HAND, AI_MODIFY_CODE_HELP, AI_NO_USABLE_PROPOSAL, AI_PROPOSAL_READY_LINE,
} from '../src/components/ai/aiLabel.ts'
import { ProposalCard, SavedDecision } from '../src/components/ai/ProposalCard.tsx'
import { provenanceKind } from '../src/components/ai/provenanceKind.ts'
import { UNKNOWN_SOURCE_TEXT } from '../src/components/ai/provenanceNote.ts'
import { viewOfDecision } from '../src/components/ai/viewOfDecision.ts'
import { ProposalStatus } from '../src/pages/intelligence/ProposalStatus.tsx'
import {
  NOT_FOUND_SENTENCE, NOT_SET_UP_SENTENCE, ROLE_REFUSED_HEADLINE, ROLE_REFUSED_SENTENCE, SLOW_AFTER_MS, TOO_MANY_SENTENCE,
  viewOfProposal, viewOfWaiting,
} from '../src/pages/intelligence/viewOfProposal.ts'

const html = (component, props) => renderToStaticMarkup(createElement(component, props))
const read = (...parts) => readFileSync(join(process.cwd(), 'src', ...parts), 'utf8')
const code = (src) => src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '')

const failure = (error) => ({ kind: 'failure', error })
const apiError = (status, reasonCode) => Object.assign(new Error('POST /v1/classifications:propose failed'), { status, reasonCode })
const GENERIC_403 = 'The AI was not allowed to answer this request. Classify the item by hand, or ask a reviewer. Nothing was changed.'

describe('A1: a 403 for the role is told apart from an AI refusal', () => {
  test('FORBIDDEN says the role cannot ask, in its own words', () => {
    const v = viewOfProposal(failure(apiError(403, 'FORBIDDEN')), 1500)
    assert.equal(v.state, 'review')
    assert.equal(v.headline, ROLE_REFUSED_HEADLINE)
    assert.equal(v.sentence, 'Your role cannot ask for a suggestion. This needs the Operator or Analyst role.')
    assert.equal(v.sentence, ROLE_REFUSED_SENTENCE)
    assert.equal(v.code, null)
    assert.ok(!/not allowed to answer|ask a reviewer/.test(v.sentence))
  })

  test('an AI refusal keeps its wording, and the kill switch keeps its own', () => {
    for (const reason of ['AI_DATA_CLASS_REFUSED', 'AI_RESIDENCY_REFUSED', 'AI_AUTHORITY_EXCEEDED']) {
      assert.equal(viewOfProposal(failure(apiError(403, reason)), 1).sentence, GENERIC_403, reason)
    }
    const kill = viewOfProposal(failure(apiError(403, 'AI_KILL_SWITCH_ENGAGED')), 1)
    assert.equal(kill.headline, 'AI suggestions are unavailable right now')
  })

  test('a 403 with no reason keeps the older wording, and a role failure shows no reason code', () => {
    assert.equal(viewOfProposal(failure(Object.assign(new Error('x'), { status: 403 })), 1).sentence, GENERIC_403)
    const v = viewOfProposal(failure(apiError(403, 'FORBIDDEN')), 1)
    assert.ok(!/FORBIDDEN|403/.test(`${v.headline} ${v.sentence} ${v.elapsed}`))
  })
})

describe('A5 and A6: 503, 429 and 404 each have their own words', () => {
  const cases = [
    [503, 'AI assistance is not set up in this environment. Ask your administrator.', NOT_SET_UP_SENTENCE],
    [429, 'Too many requests. Wait a moment, then try again.', TOO_MANY_SENTENCE],
    [404, 'That request was not found. Refresh the page. If it keeps happening, tell your administrator.', NOT_FOUND_SENTENCE],
  ]
  for (const [status, sentence, constant] of cases) {
    test(`${String(status)} says ${sentence.slice(0, 24)}…`, () => {
      const v = viewOfProposal(failure(apiError(status, 'X_CODE')), 2000)
      assert.equal(v.sentence, sentence)
      assert.equal(constant, sentence)
      assert.equal(v.state, 'unavailable')
      assert.equal(v.code, null)
      assert.notEqual(v.headline, 'The AI could not be reached')
      assert.ok(!/could not be reached/i.test(`${v.headline} ${v.sentence}`))
      assert.ok(!/X_CODE|\b(404|429|503)\b/.test(`${v.headline} ${v.sentence} ${v.elapsed}`))
    })
  }

  test('"Try again in a moment" stays only where trying again can help', () => {
    for (const status of [500, 502]) {
      assert.match(viewOfProposal(failure(apiError(status, 'X')), 1).sentence, /Try again in a moment/)
    }
    assert.match(viewOfProposal(failure(new Error('no status')), 1).sentence, /Try again in a moment/)
    assert.ok(!/Try again in a moment/.test(NOT_SET_UP_SENTENCE + NOT_FOUND_SENTENCE))
  })
})

describe('A2: the test-model badge follows the provenance', () => {
  const base = { id: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e10', subjectRef: 'sku:A', disposition: 'PROPOSED', proposedCode: 'ontology:a/b', authoritative: false }
  const prov = (modelProfile, providerProfile) => ({ useCase: 'classification-review', modelProfile, providerProfile, promptProfile: 'prompt:q', aiTrainVersion: '0' })

  test('a fake model shows the badge', () => {
    const out = html(ProposalCard, { proposal: { ...base, provenance: prov('model:fake-v1', 'provider:fake') } })
    assert.ok(out.includes('Test model — not approved'))
  })

  test('a hosted model shows no badge and no approval claim', () => {
    const out = html(ProposalCard, { proposal: { ...base, provenance: prov('model:hosted:openai/gpt-oss-20b', 'provider:groq-demo') } })
    assert.ok(!out.includes('Test model'))
    assert.ok(!/not approved|is approved|approved model/i.test(out.replace(/approved (ontology )?list/gi, '')))
    assert.ok(out.includes('Advisory — never authoritative'), 'the advisory badge stays')
  })

  test('the "could not be confirmed" note is gone for a hosted model on the live demo provider, and stays for the same id on another provider', () => {
    const shown = (modelProfile, providerProfile) => html(ProposalCard, { proposal: { ...base, provenance: prov(modelProfile, providerProfile) } })
    assert.ok(!shown('model:hosted:openai/gpt-oss-20b', 'provider:groq-demo').includes(UNKNOWN_SOURCE_TEXT))
    assert.ok(!shown('model:hosted', 'provider:groq-demo').includes(UNKNOWN_SOURCE_TEXT))
    assert.ok(shown('model:hosted:openai/gpt-oss-20b', 'provider:other').includes(UNKNOWN_SOURCE_TEXT))
    assert.ok(shown('model:hostedx', 'provider:groq-demo').includes(UNKNOWN_SOURCE_TEXT))
  })

  test('what provenanceKind returns for the hosted ids: the live demo provider confirms them, any other provider does not', () => {
    assert.equal(provenanceKind({ modelProfile: 'model:hosted:openai/gpt-oss-20b', providerProfile: 'provider:groq-demo' }), 'model')
    assert.equal(provenanceKind({ modelProfile: 'model:hosted:openai/gpt-oss-20b', providerProfile: 'provider:other' }), 'unknown')
    assert.equal(provenanceKind({ modelProfile: 'model:fake-v1', providerProfile: 'provider:fake' }), 'test')
  })

  test('the always-shown flag and its TODO are gone', () => {
    assert.ok(!/TODO/.test(read('components', 'ai', 'ProposalCard.tsx')))
    assert.match(code(read('components', 'ai', 'ProposalCard.tsx')), /kind === 'test' \? <span[^>]*>Test model — not approved<\/span> : null/)
  })
})

describe('A3: provenance typed in by hand says so', () => {
  const src = () => read('pages', 'RegulatoryIntelligencePage.tsx')

  test('the sentence is one shared text', () => {
    assert.equal(AI_ENTERED_BY_HAND, 'Entered by hand. Not checked against an AI call.')
  })

  test('each hand-typed AI field and the displayed provenance carry it, and the fields are unchanged', () => {
    const s = src()
    for (const label of ['AI use case', 'Model profile', 'Provider profile', 'Prompt profile', 'AI release train', "The model's original text"]) {
      assert.match(s, new RegExp(`<Field label="${label}" help=\\{AI_ENTERED_BY_HAND\\}>`), label)
    }
    assert.match(s, /<Field label="Invocation id" help=\{`Optional, the Gateway evidence record id\. \$\{AI_ENTERED_BY_HAND\}`\}>/)
    assert.match(s, /<span className="muted">\{AI_ENTERED_BY_HAND\}<\/span><\/dd>/)
    // What is sent is untouched: the same seven fields, with the same names.
    for (const f of ['useCase: ai.useCase.trim()', 'modelProfile: ai.modelProfile.trim()', 'providerProfile: ai.providerProfile.trim()',
      'promptProfile: ai.promptProfile.trim()', 'aiTrainVersion: ai.aiTrainVersion.trim()', "authorityOutcome: 'A1' as const", 'draft: ai.draft.trim()']) {
      assert.ok(s.includes(f), f)
    }
  })
})

describe('A4: the hint under the reviewer code', () => {
  test('it names the refusal and drops the old claim', () => {
    assert.equal(AI_MODIFY_CODE_HELP,
      'A code in ontology format, e.g. ontology:telecom/voice/mobile. If the service has an approved list, a code that is not on it is refused and nothing is saved.')
    const s = read('components', 'ai', 'ProposalCard.tsx')
    assert.match(s, /help=\{AI_MODIFY_CODE_HELP\}/)
    assert.ok(!s.includes('Whether it exists is not verified'))
  })
})

describe('B1: the status region says when a proposal is ready and when a decision is saved', () => {
  const view = (state, extra = {}) => ({ state, headline: 'H', sentence: 'S', elapsed: 'took 1 second', code: null, ...extra })
  const draw = (over) => html(ProposalStatus, { busy: false, waiting: null, end: null, hasEnding: false, decisionLine: null, ...over })
  const count = (text, part) => text.split(part).length - 1

  test('there is one live region in every state', () => {
    for (const over of [{}, { busy: true }, { busy: true, waiting: viewOfWaiting(SLOW_AFTER_MS) }, { end: view('proposed'), hasEnding: true },
      { end: view('review'), hasEnding: true }, { end: view('proposed'), hasEnding: true, decisionLine: AI_DECISION_SAVED_LINE }]) {
      const out = draw(over)
      assert.equal(count(out, 'role="status"'), 1)
      assert.equal(count(out, 'aria-live="polite"'), 1)
    }
  })

  test('a ready proposal adds its one hidden line', () => {
    const out = draw({ end: view('proposed'), hasEnding: true })
    assert.equal(count(out, AI_PROPOSAL_READY_LINE), 1)
    assert.ok(out.includes(`<p class="zt-visually-hidden">${AI_PROPOSAL_READY_LINE}</p>`))
    assert.ok(!out.includes(AI_DECISION_SAVED_LINE))
  })

  test('a saved decision adds its line, and only then', () => {
    const saved = draw({ end: view('proposed'), hasEnding: true, decisionLine: AI_DECISION_SAVED_LINE })
    assert.equal(count(saved, AI_DECISION_SAVED_LINE), 1)
    assert.equal(count(saved, AI_PROPOSAL_READY_LINE), 1)
    assert.ok(!draw({ end: view('proposed'), hasEnding: true }).includes(AI_DECISION_SAVED_LINE))
  })

  test('the other states keep their words and add neither line', () => {
    const empty = draw({})
    assert.ok(empty.includes('No proposal yet. Describe an item and ask.'))
    const busy = draw({ busy: true })
    assert.ok(busy.includes('Asking the AI…'))
    for (const out of [empty, busy, draw({ end: view('review', { headline: 'Set aside' }), hasEnding: true }), draw({ end: view('unavailable'), hasEnding: true })]) {
      assert.ok(!out.includes(AI_PROPOSAL_READY_LINE) && !out.includes(AI_DECISION_SAVED_LINE))
    }
    assert.ok(draw({ end: view('review', { headline: 'Set aside' }), hasEnding: true }).includes('Set aside'))
  })

  test('the page uses the region and passes the decision through the card', () => {
    const page = code(read('pages', 'IntelligencePage.tsx'))
    assert.match(page, /<ProposalStatus /)
    assert.match(page, /onDecided=\{\(view\) => \{ setDecisionLine\(view\.state === 'saved' \? AI_DECISION_SAVED_LINE : view\.headline\) \}\}/)
    assert.match(page, /setDecisionLine\(null\)/)
  })
})

describe('B2: focus after a decision is saved and after a failed save', () => {
  const ID = '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e01'
  const proposal = { id: ID, subjectRef: 's', proposedCode: 'ontology:a/b', provenance: { useCase: 'u', modelProfile: 'm', providerProfile: 'p', promptProfile: 'q', aiTrainVersion: '0' } }

  test('the saved-decision headline can take focus and is not in the tab order', () => {
    const out = html(SavedDecision, { view: viewOfDecision({ ok: true }), saved: null, proposal, signedIn: null })
    assert.match(out, /<p tabindex="-1" class="ztax-note ztax-intel-lead">Decision saved<\/p>/)
  })

  test('a decision that was already on record gets the same focus target', () => {
    const out = html(SavedDecision, { view: viewOfDecision({ ok: false, error: { status: 409 } }), saved: null, proposal, signedIn: null })
    assert.match(out, /<p tabindex="-1"[^>]*>A decision is already on record<\/p>/)
  })

  test('both error notes take focus, and every failure path asks for it', () => {
    const s = code(read('components', 'ai', 'ProposalCard.tsx'))
    assert.equal((s.match(/tabIndex=\{-1\} className="ztax-error-note" role="alert"/g) ?? []).length, 2)
    assert.equal((s.match(/ref=\{\(el\) => \{ errorRef\.current = el \}\}/g) ?? []).length, 2)
    // The form problem, and onFailure (a refused save and a thrown send both end there).
    assert.equal((s.match(/setErrorTick\(\(n\) => n \+ 1\)/g) ?? []).length, 2)
    assert.match(s, /if \(errorTick > 0\) errorRef\.current\?\.focus\(\)/)
    assert.match(s, /useEffect\(\(\) => \{ headlineRef\.current\?\.focus\(\) \}, \[\]\)/)
  })

  test('the submit button stays disabled by default, and keepFocus is opt-in', () => {
    assert.match(code(read('ui', 'kit.tsx')), /<button type="submit" className="ztax-btn-copper" disabled=\{busy && !keepFocus\}/)
  })
})

describe('B3 and B6: contrast and narrow screens', () => {
  const css = () => read('dashboard.css')

  test('table headings are dark enough and 12px', () => {
    const rule = /\.ztax-action-table th \{[^}]*\}/.exec(css())[0]
    assert.match(rule, /font-size: 12px;/)
    assert.match(rule, /color: #4b5563;/)
    assert.ok(!rule.includes('#9ca3af') && !rule.includes('10.5px'))
  })

  test('the columns can shrink below 320px', () => {
    assert.match(css(), /\.ztax-page-columns \{[^}]*grid-template-columns: repeat\(auto-fit, minmax\(min\(320px, 100%\), 1fr\)\);/)
  })

  test('the technical-details table scrolls inside a class, not an inline style', () => {
    const proposal = { id: 'x', subjectRef: 's', proposedCode: 'ontology:a/b', provenance: { useCase: 'u', modelProfile: 'm', providerProfile: 'p', promptProfile: 'q', aiTrainVersion: '0' } }
    const out = html(ProposalCard, { proposal })
    assert.match(out, /<div class="ztax-intel-table-scroll"><table class="ztax-action-table">/)
    assert.match(read('pages', 'intelligence', 'intelligence.css'), /\.ztax-intel-table-scroll \{\s*overflow-x: auto;\s*\}/)
  })
})

describe('B4: Escape closes the explanation only from inside it', () => {
  test('the key handler is on the panel, not on the document', () => {
    const s = code(read('pages', 'obligations', 'ObligationExplainPanel.tsx'))
    assert.ok(!/document\.(add|remove)EventListener/.test(s))
    assert.match(s, /panel\.addEventListener\('keydown', onKeyDown\)/)
    assert.match(s, /panel\.removeEventListener\('keydown', onKeyDown\)/)
    assert.match(s, /const panel = panelRef\.current/)
    assert.match(s, /e\.key === 'Escape'\) closeRef\.current\(\)/)
  })
})

describe('B8: a proposal with no provenance is not shown as a proposal', () => {
  const base = { id: '01920a4d-1b2c-7d3e-8f40-5a6b7c8d9e10', subjectRef: 's', disposition: 'PROPOSED', proposedCode: 'ontology:telecom/voice/mobile' }

  test('it says so in one sentence and shows no code and no review', () => {
    for (const provenance of [undefined, null]) {
      const out = html(ProposalCard, { proposal: { ...base, provenance } })
      assert.equal(out, `<p class="ztax-note">${AI_NO_USABLE_PROPOSAL}</p>`)
      assert.equal(AI_NO_USABLE_PROPOSAL, 'No usable proposal came back. Describe the item again, or classify it yourself.')
      assert.ok(!out.includes('ontology:') && !out.includes('Review') && !out.includes('Accept'))
    }
  })
})
