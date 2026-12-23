/**
 * "Why (from the engine)": what the engine recorded about who bought and where, and under each rule how
 * it was worked out, who bears it, the reason recorded for it, and its note and source.
 *
 * It is read from the decision the screen already holds, so it is there before anyone asks the AI anything,
 * while the AI is asked, and whatever the AI answers: an answer, a refusal, a review, a limit or an error.
 * It calls nothing and holds no state, and it is mounted once, by the explanation card, outside the part of
 * the card that changes with the AI's ending. Each rule is folded away until opened.
 */
import { Fragment } from 'react'

import type { S } from '@zoikotax/sdk'

import { DECISION_WHY_HEADING, DECISION_WHY_LINE } from '../../components/ai/aiLabel'
import { Card } from '../../ui/kit'
import './explainCard.css'
import { whyOf, type WhyFact } from './explainWhyRows'

const WhyFacts = ({ facts }: { facts: readonly WhyFact[] }) => (
  <dl className="ztax-kv zx-why-facts">
    {facts.map((f) => (
      <Fragment key={f.label}>
        <dt>{f.label}</dt>
        <dd className={f.mono ? 'mono' : undefined}>{f.value}</dd>
      </Fragment>
    ))}
  </dl>
)

/** Nothing when the decision holds nothing to say. */
export const DecisionWhy = ({ document }: { document: S<'DocumentDetermination'> }) => {
  const services = whyOf(document)
  if (services.length === 0) return null
  return (
    <Card title={DECISION_WHY_HEADING}>
      <div className="zx-why">
        <p className="zx-muted">{DECISION_WHY_LINE}</p>
        {services.map((s) => (
          <div key={s.key} className="zx-why-service">
            <h3 className="zx-why-name">{s.service}</h3>
            {s.facts.length === 0 ? null : <WhyFacts facts={s.facts} />}
            {s.rules.map((r) => (
              <details key={r.key} className="zx-why-rule">
                <summary>{r.name}</summary>
                <WhyFacts facts={r.facts} />
              </details>
            ))}
          </div>
        ))}
      </div>
    </Card>
  )
}
