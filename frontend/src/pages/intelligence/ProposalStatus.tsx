import { AI_PROPOSAL_READY_LINE } from '../../components/ai/aiLabel'
import { EndingText } from '../../components/ai/EndingText'
import { emptyNoteVisible, type ProposalView } from './viewOfProposal'

/**
 * The one status region of the Intelligence page, always on the page so a change
 * in it is announced. It carries the waiting and ending words; when a proposal is
 * ready, and when a decision is saved, it also carries one short line that is not
 * drawn on screen (the card and the saved decision show themselves). The two
 * lines are never shown for any other ending, so nothing is announced twice.
 * A function of its inputs alone, so a test can render any state.
 */
export const ProposalStatus = ({ busy, waiting, end, hasEnding, decisionLine }: {
  busy: boolean
  waiting: ProposalView | null
  end: ProposalView | null
  hasEnding: boolean
  decisionLine: string | null
}) => (
  <div role="status" aria-live="polite">
    {busy ? (
      <>
        <p className="ztax-empty-note">Asking the AI…</p>
        {waiting === null ? null : <EndingText view={waiting} />}
      </>
    ) : end !== null && end.state !== 'proposed' ? (
      <EndingText view={end} />
    ) : emptyNoteVisible(busy, hasEnding) ? (
      <p className="ztax-empty-note">No proposal yet. Describe an item and ask.</p>
    ) : null}
    {!busy && end?.state === 'proposed' ? <p className="zt-visually-hidden">{AI_PROPOSAL_READY_LINE}</p> : null}
    {decisionLine === null ? null : <p className="zt-visually-hidden">{decisionLine}</p>}
  </div>
)
