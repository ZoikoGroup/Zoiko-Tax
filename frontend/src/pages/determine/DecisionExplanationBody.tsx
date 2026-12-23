/**
 * What the "Explain the rules (AI)" card shows once it has something to show.
 *
 * An answer is drawn top to bottom with space between the parts, and no box inside another:
 * the figure tiles, the rules table, the wording, one short line on what the wording is, and a
 * folded "More details" holding every other note. The tiles and the table come from the stored
 * decision the card already has and never from the AI's text; nothing here reads, adds or
 * rounds a figure. Every other ending keeps its plain headline and sentence.
 * A function of its props alone, so a test can render any ending.
 */
import type { S } from '@zoikotax/sdk'

import {
  AI_LABEL, DECISION_EXPLAIN_ESCALATION_LINE, DECISION_EXPLAIN_SOURCE_LINE, DECISION_MORE_DETAILS,
  DECISION_WORDING_HEADING, DECISION_WORDING_LINE,
} from '../../components/ai/aiLabel'
import { EndingText } from '../../components/ai/EndingText'
import { EvidenceIdValue } from '../../components/ai/EvidenceIdValue'
import { Id } from '../../ui/kit'
import type { ExplanationView } from '../obligations/viewOfExplanation'
import './explainCard.css'
import { figureTiles, ruleLines } from './explainCardRows'
import { StructuredWording } from './StructuredWording'
import { exactNoteFor } from './viewOfDecisionExplanation'

/** The engine's totals as tiles. Nothing when the decision holds none. */
const Tiles = ({ document }: { document: S<'DocumentDetermination'> }) => {
  const tiles = figureTiles(document)
  if (tiles.length === 0) return null
  return (
    <dl className="zx-tiles" aria-label="Figures from the engine">
      {tiles.map((t) => (
        <div key={t.label} className="zx-tile">
          <dt>{t.label}</dt>
          <dd className="mono">{t.value}{t.currency === null ? '' : ` ${t.currency}`}</dd>
        </div>
      ))}
    </dl>
  )
}

/** One row for every rule of the decision, whatever the number of rules or services. */
const Rules = ({ document }: { document: S<'DocumentDetermination'> }) => {
  const lines = ruleLines(document)
  if (lines.length === 0) return null
  return (
    <div className="ztax-table-scroll">
      <table className="table zx-rules" aria-label="The rules of this decision">
        <thead>
          <tr>
            <th scope="col">Service</th>
            <th scope="col">Rule</th>
            <th scope="col">How treated</th>
            <th scope="col" className="zx-amount">Amount</th>
          </tr>
        </thead>
        <tbody>
          {lines.map((r) => (
            <tr key={r.key}>
              <td>{r.service}</td>
              <td>
                <span className="zx-rule-name">{r.name}</span>
                <span className="zx-rule-id mono">{r.id}</span>
              </td>
              <td>{r.treated}</td>
              <td className="zx-amount mono">{r.amount} {r.currency}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export const DecisionExplanationBody = ({ view, slow, shownElapsed, document, onRetry, onClose }: {
  view: ExplanationView | null
  slow: ExplanationView | null
  /** The time of an ending that is not an answer, or of the wait. An answer's time sits in the card's title row. */
  shownElapsed: string | null
  document: S<'DocumentDetermination'>
  onRetry: () => void
  onClose: () => void
}) => {
  const answer = view !== null && view.explanation !== null ? { view, text: view.explanation } : null
  return (
    <>
      {/* One status region that is always on the card, so a change in it is announced once. */}
      <div role="status" aria-live="polite">
        {view === null ? (
          <>
            <p className="ztax-empty-note">Asking the AI…</p>
            {slow === null ? null : <EndingText view={slow} />}
          </>
        ) : answer === null ? <EndingText view={view} /> : (
          <div className="zx-answer">
            {answer.view.sourceNote?.tone === 'badge' ? (
              <p className="ztax-error-note" role="note"><strong>{answer.view.sourceNote.text}</strong></p>
            ) : null}
            <Tiles document={document} />
            <Rules document={document} />
            <section className="zx-words" aria-label={DECISION_WORDING_HEADING}>
              <h3 className="zx-heading">{DECISION_WORDING_HEADING}</h3>
              <StructuredWording text={answer.text} />
            </section>
            <p className="zx-muted">{DECISION_WORDING_LINE}</p>
            <details className="ztax-intel-details zx-more">
              <summary>{DECISION_MORE_DETAILS}</summary>
              {answer.view.sourceNote?.tone === 'quiet' ? <p>{answer.view.sourceNote.text}</p> : null}
              <p role="note">{AI_LABEL}</p>
              <p>{exactNoteFor(answer.text)}</p>
              <p>{DECISION_EXPLAIN_SOURCE_LINE}</p>
              <p>{DECISION_EXPLAIN_ESCALATION_LINE}</p>
              <dl className="ztax-kv">
                {answer.view.evidenceId === null ? null : (
                  <>
                    <dt>Call record id</dt>
                    <dd className="mono"><EvidenceIdValue id={answer.view.evidenceId} /></dd>
                  </>
                )}
                <dt>Cited decision</dt>
                <dd>{answer.view.citedIds.map((id) => <span key={id}><Id value={id} />{' '}</span>)}</dd>
              </dl>
            </details>
          </div>
        )}
      </div>
      {/* While there is no answer the seconds count sits outside the live region, so it is not read out every second. */}
      {shownElapsed === null || answer !== null ? null : <p className="ztax-note muted ztax-intel-flush">{shownElapsed}</p>}

      <div className="ztax-form-actions zx-actions">
        {view !== null && view.retry ? (
          <button type="button" className="ztax-btn-quiet" onClick={onRetry}>Try again</button>
        ) : null}
        <button type="button" className="ztax-btn-quiet" onClick={onClose}>Close</button>
      </div>
    </>
  )
}
