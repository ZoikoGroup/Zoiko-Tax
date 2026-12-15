import type { S } from '@zoikotax/sdk'

import { Card } from '../../ui/kit'
import { breakdownOf } from './breakdownRows'

/**
 * The saved decision, rule by rule: what was charged, to whom, and under which rule version.
 * Read from the decision the screen already holds, so it is there before anyone asks the AI anything.
 * Every figure is the decision's own string, printed as it is; who bears it is written in words,
 * never carried by colour alone.
 */
export const BreakdownTable = ({ document }: { document: S<'DocumentDetermination'> }) => {
  const { rows, totals, currency } = breakdownOf(document)
  return (
    <Card title="Breakdown by rule">
      {rows.length === 0 ? (
        <p className="ztax-empty-note">This decision recorded no components, so there is nothing to break down.</p>
      ) : (
        <div className="ztax-table-scroll">
          <table className="table">
            <caption className="table__caption">
              The exact figures of this saved decision, one row per rule, in the order the decision holds them.
            </caption>
            <thead>
              <tr>
                <th scope="col">Service</th>
                <th scope="col">Rule</th>
                <th scope="col">Effective</th>
                <th scope="col">Payer</th>
                <th scope="col">Amount</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.key}>
                  <td>{r.service}</td>
                  <td className="mono">{r.rule}</td>
                  <td className="mono">{r.effective}</td>
                  <td>{r.payer}</td>
                  <td className="mono">{r.amount} {r.currency}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {totals.length === 0 ? null : (
        <p className="mono" style={{ margin: '8px 0 0' }}>
          {totals.map((t) => `${t.label} ${t.value} ${currency}`).join(' · ')}
        </p>
      )}
    </Card>
  )
}
