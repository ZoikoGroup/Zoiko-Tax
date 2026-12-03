import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, test } from 'node:test'

import { AI_LABEL, AI_SUGGESTION_LABEL } from '../src/components/ai/aiLabel.ts'

const read = (...parts) => readFileSync(join(process.cwd(), 'src', ...parts), 'utf8')
const squash = (s) => s.replace(/\s+/g, ' ')

describe('the shared label for AI suggestions', () => {
  test('the constant is exactly this text', () => {
    assert.equal(
      AI_SUGGESTION_LABEL,
      'AI-generated suggestion. General information, not tax advice or an authoritative determination. ' +
      'It can be wrong: a person must review it before anything relies on it.',
    )
  })

  test('it says nothing about a register or cited rows, which a suggestion does not have', () => {
    assert.ok(!/register|cited|figures|explanation/i.test(AI_SUGGESTION_LABEL))
  })

  test('the explanation label is unchanged and is a different text', () => {
    assert.equal(
      AI_LABEL,
      'AI-generated explanation. General information, not tax advice or an authoritative determination. ' +
      'The figures come from the deterministic register. The wording can be wrong: check it against the cited rows.',
    )
    assert.notEqual(AI_LABEL, AI_SUGGESTION_LABEL)
  })

  test('the proposal card shows it from the shared file and keeps its one true added sentence', () => {
    const src = read('components', 'ai', 'ProposalCard.tsx')
    assert.match(src, /import \{[^}]*AI_SUGGESTION_LABEL[^}]*\} from '\.\/aiLabel'/)
    assert.match(squash(src), /\{AI_SUGGESTION_LABEL\} Deterministic processing decides\./)
    assert.ok(!/export const AI_SUGGESTION_LABEL/.test(src))
    // The text it used to hold itself is gone, so there is one source for it.
    assert.ok(!src.includes('A qualified person must review it before anything relies on it'))
    assert.ok(!squash(src).includes('AI-generated suggestion. General information'))
  })

  test('the explain panels still use the explanation label, and not the suggestion label', () => {
    for (const file of [['pages', 'obligations', 'ObligationExplainPanel.tsx'], ['pages', 'reportsDemo', 'ExplainPanel.tsx']]) {
      const src = read(...file)
      assert.match(src, /import \{[^}]*AI_LABEL[^}]*\} from '\.\.\/\.\.\/components\/ai\/aiLabel'/, file.join('/'))
      assert.match(src, /\{AI_LABEL\}/, file.join('/'))
      assert.ok(!/AI_SUGGESTION_LABEL/.test(src), file.join('/'))
    }
  })
})

describe('the Home assistant fine print', () => {
  const home = () => squash(read('home', 'Assistant.tsx'))

  test('it says what is true: advisory, and do not enter customer data', () => {
    assert.match(home(), /<p className="zh-fine">Advisory only, never a tax determination\. Do not enter customer data\.<\/p>/)
  })

  test('it no longer claims the text is catalog text only', () => {
    assert.ok(!/Catalog text only|never customer data/i.test(home()))
  })

  test('the card makes no AI call, so it carries no AI-generated label of its own', () => {
    // It only opens the Intelligence page with the text. The label belongs where the suggestion is shown.
    assert.ok(!/AI_SUGGESTION_LABEL|AI_LABEL/.test(read('home', 'Assistant.tsx') + read('home', 'HomePage.tsx')))
    assert.ok(!/ztax\.proposeClassification|ztax\.explain/.test(read('home', 'Assistant.tsx') + read('home', 'HomePage.tsx')))
  })
})
