import type { S } from '@zoikotax/sdk'

import { EXACT_RESULT_HEADING, EXACT_RESULT_LINE, RULES_APPLIED_HEADING } from '../../components/ai/aiLabel'
import { Card } from '../../ui/kit'
import { rulesApplied } from './rulesApplied'

/**
 * Sits above the engine's figures: says they are exact and use no AI, and lists
 * the rules that were applied. Everything shown is already on the decision.
 */
export const ExactResultHeader = ({ document }: { document: S<'DocumentDetermination'> }) => {
  const rules = rulesApplied(document)
  return (
    <Card title={EXACT_RESULT_HEADING}>
      <p className="ztax-note muted">{EXACT_RESULT_LINE}</p>
      {rules.length === 0 ? null : (
        <>
          <h3 className="ztax-card-title">{RULES_APPLIED_HEADING}</h3>
          <ul className="zp-list" aria-label={RULES_APPLIED_HEADING}>
            {rules.map((r) => (
              <li key={`${r.id}|${r.version}|${r.treatment}`}>
                <span className="mono">{r.id}</span> · since <span className="mono">{r.version}</span> · {r.treatment}
              </li>
            ))}
          </ul>
        </>
      )}
    </Card>
  )
}
