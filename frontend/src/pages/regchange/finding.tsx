import { outcomeMeaning, readable, type Meaning, type SourceCheck } from './sources'

// How a check's result is shown, wherever it is shown.

export const Tag = ({ meaning }: { meaning: Meaning }) => (
  <span className={`ztax-status ztax-status--${meaning.tone}`} title={meaning.text}>{meaning.label}</span>
)

/** What a check found: the result, why, and the words that differ. */
export const CheckFinding = ({ check: c }: { check: SourceCheck }) => {
  const m = outcomeMeaning(c.outcome)
  const texts = c.savedText === undefined || c.foundText === undefined ? null : readable(c.savedText, c.foundText)
  return (
    <>
      <p><Tag meaning={m} /> {m.text}</p>
      <p className="ztax-note">Reason: {c.reason}.</p>
      {texts === null ? null : (
        <dl className="ztax-dl">
          <dt>In the saved copy</dt><dd style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{texts[0]}</dd>
          <dt>In the new page</dt><dd style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{texts[1]}</dd>
        </dl>
      )}
      {c.outcome === 'POSSIBLE_CHANGE' && texts === null ? <p className="ztax-note">No words are shown, because a PDF is compared only as a file.</p> : null}
    </>
  )
}
