import { Tag } from './finding'
import { Who, type Names } from './people'
import {
  leftToPrepare, percentOf, runningText, stepAt, UPDATE_STEPS, updateMeaning, type RuleUpdate, type RuleUpdateItem,
} from './ruleUpdate'

const Item = ({ item: i, reported, names, onOpen }: { item: RuleUpdateItem; reported: string; names: Names; onOpen: (id: string) => void }) => {
  const running = runningText(i, reported)
  return (
    <li>
      <p>
        <strong>{i.newRate === undefined ? 'Rule change' : <><span className="mono">{i.newRate.componentId}</span> to {percentOf(i.newRate.rate)}%</>}</strong>
        {' '}from {i.effectiveFrom} <Tag meaning={updateMeaning(i.state)} />{' '}
        <button type="button" className="ztax-btn-quiet" onClick={() => { onOpen(i.ruleChangeId) }}>Open the rule change</button>
      </p>
      <p>
        Prepared by <Who id={i.preparedBy} names={names} />{stepAt(i.preparedAt)}.{' '}
        {i.approvedBy === undefined ? (i.status === 'CHANGES_REQUESTED' ? 'It was sent back for changes.' : 'Not approved yet.')
          : <>Approved by <Who id={i.approvedBy} names={names} />{stepAt(i.approvedAt)}.</>}
      </p>
      <p className={running.bad ? 'ztax-error-note' : 'ztax-note'}>{running.text}</p>
    </li>
  )
}

/** Where the rule update stands, step by step. */
export const RuleUpdateView = ({ update: u, names, mayPrepare, onPrepare, onOpen, onRefresh }: {
  update: RuleUpdate
  names: Names
  mayPrepare: boolean
  onPrepare: () => void
  onOpen: (ruleChangeId: string) => void
  onRefresh: () => void
}) => {
  const now = UPDATE_STEPS.findIndex((s) => s.state === u.state)
  const meaning = updateMeaning(u.state)
  return (
    <section aria-label="Rule update">
      <h3>Rule update <Tag meaning={meaning} /></h3>
      <p>{meaning.text}</p>
      <ol>
        {UPDATE_STEPS.map((s, i) => (
          <li key={s.state} aria-current={i === now ? 'step' : undefined}>
            {i === now ? <strong>{s.label} (now)</strong> : <span className="muted">{s.label}{i < now ? ' (done)' : ''}</span>}
          </li>
        ))}
      </ol>
      <p className="ztax-note">
        {u.runningBundleId === undefined ? 'The app runs no rules now.' : <>Rules the app is running: <span className="mono">{u.runningBundleId}</span>{u.runningPackId === undefined ? null : <>, of pack <span className="mono">{u.runningPackId}</span></>}.</>}
        {' '}Live is read from these rules. Nobody can set it.
      </p>
      {u.ruleChanges.length === 0 ? null : (
        <ul>{u.ruleChanges.map((i) => <Item key={i.ruleChangeId} item={i} reported={u.reportedEffectiveFrom} names={names} onOpen={onOpen} />)}</ul>
      )}
      {u.missingRules.length === 0 ? null : (
        <p className="ztax-error-note">No rule change gives a new rate for: <span className="mono">{u.missingRules.join(', ')}</span>. Until one does, this is not shown as live.</p>
      )}
      <div className="ztax-filter-bar">
        {mayPrepare && leftToPrepare(u) ? <button type="button" className="ztax-btn-quiet" onClick={onPrepare}>Prepare the rule change</button> : null}
        <button type="button" className="ztax-btn-quiet" onClick={onRefresh}>Check again</button>
      </div>
    </section>
  )
}
