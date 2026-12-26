import { useState, type FormEvent } from 'react'

import { ztax } from '../../platform/client'
import { Card, Empty, Field, Loaded, newKey, Outcome, Submit, useAction, useLoad, type Load } from '../../ui/kit'
import { hasRole, Tiles } from '../workspace'
import { AlertDetail } from './AlertDetail'
import { CheckFinding, Tag } from './finding'
import { Who, type Names } from './people'
import {
  ALERT_STATUS, checkBody, FOUND, isFound, needsCheck, NOT_APPROVED, outcomeMeaning, SAMPLES_ONLY, stateMeaning, when,
  type Found, type SourceCheckResult, type WatchedSource, type WatchedSourceList,
} from './sources'

// The manual source watch (ZTAX-CONT-REQ-0018, -0019): the official pages behind
// the tax rules, when each was last read, and the alerts checks raised. A person
// uploads the page they found; nothing here reads a website.

/** Says that the list is not approved, whenever it is not. */
export const ApprovalNote = ({ list }: { list: WatchedSourceList }) => list.pack === undefined || list.approved ? null : (
  <p className="ztax-error-note" role="note" aria-label="Watch list approval">
    <strong>NOT APPROVED.</strong> {NOT_APPROVED}
  </p>
)

export const SourcesTable = ({ sources, selected, onSelect }: {
  sources: readonly WatchedSource[]
  selected: string | null
  onSelect: (id: string) => void
}) => (
  <div style={{ overflowX: 'auto' }}>
    <table className="ztax-action-table">
      <thead>
        <tr><th>Source</th><th>Place</th><th>Priority</th><th>State</th><th>Last good check</th><th>Last check</th><th>Alert</th><th>Action</th></tr>
      </thead>
      <tbody>
        {sources.map((s) => (
          <tr key={s.id} className={s.id === selected ? 'ztax-row-selected' : undefined}>
            <td>{s.title}</td>
            <td>{s.jurisdiction}</td>
            <td>{s.priority} <span className="muted">· every {s.everyDays} {s.everyDays === 1 ? 'day' : 'days'}</span></td>
            <td><Tag meaning={stateMeaning(s.state)} /></td>
            <td>{when(s.lastGoodCheckAt)}</td>
            <td>
              {s.lastOutcome === undefined ? 'Never checked' : <><Tag meaning={outcomeMeaning(s.lastOutcome)} /> <span className="muted">{when(s.lastCheckAt)}</span></>}
            </td>
            <td>{s.openAlertId === undefined ? 'None' : <Tag meaning={ALERT_STATUS.OPEN} />}</td>
            <td>
              <button type="button" className="ztax-table-action-btn" aria-pressed={s.id === selected} onClick={() => { onSelect(s.id) }}>Open</button>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  </div>
)

/** The answer to a check just recorded. */
export const CheckAnswer = ({ result }: { result: SourceCheckResult }) => (
  <div role="status" aria-label="Result of the check">
    <CheckFinding check={result.check} />
    <p>
      {result.alert === undefined ? 'No alert was needed.'
        : result.alert.history.length > 1 ? 'This source already had an open alert, so this check was added to it. It is listed under Alerts below.'
          : <strong>An alert was raised. It is listed under Alerts below.</strong>}
    </p>
  </div>
)

const CheckForm = ({ source, onChecked }: { source: WatchedSource; onChecked: () => void }) => {
  const [found, setFound] = useState<Found>('PAGE')
  const [page, setPage] = useState<Uint8Array | null>(null)
  const [picked, setPicked] = useState(0)
  const [invalid, setInvalid] = useState<string | null>(null)
  // One key per filled form: a retry of the same form is the same request.
  const [key, setKey] = useState(newKey)
  const action = useAction<SourceCheckResult>()
  const changed = () => { setKey(newKey()); setInvalid(null); action.reset() }

  const pick = async (f: File | undefined) => {
    changed()
    setPage(null)
    if (f !== undefined) setPage(new Uint8Array(await f.arrayBuffer()))
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = checkBody(found, page)
    if ('invalid' in body) {
      setInvalid(body.invalid)
      return
    }
    setInvalid(null)
    action.reset()
    void action.run(() => ztax.recordSourceCheck(source.id, key, body)).then((r) => {
      if (r !== null) {
        setKey(newKey())
        setPage(null)
        setPicked((n) => n + 1)
        onChecked()
      }
    })
  }

  return (
    <>
      <p className="ztax-note"><strong>{SAMPLES_ONLY}</strong></p>
      <form className="ztax-form" onSubmit={submit}>
        <Field label="What did you find?">
          <select value={found} onChange={(e) => { if (isFound(e.target.value)) { changed(); setFound(e.target.value) } }}>
            {FOUND.map((f) => <option key={f.value} value={f.value}>{f.label}</option>)}
          </select>
        </Field>
        {found === 'PAGE' ? (
          <Field label="Sample page" help="An .html file written for testing, up to 700,000 bytes.">
            <input key={picked} type="file" accept=".html,.htm,text/html" onChange={(e) => { void pick(e.target.files?.[0]) }} />
          </Field>
        ) : null}
        <div className="ztax-form-actions"><Submit busy={action.busy}>{found === 'PAGE' ? 'Check this page' : 'Record this check'}</Submit></div>
      </form>
      {invalid === null ? null : <p className="ztax-error-note" role="alert">{invalid}</p>}
      <Outcome error={action.error} done={action.done === null || action.busy ? null : <CheckAnswer result={action.done} />} />
    </>
  )
}

const SourceDetail = ({ source: s, roles, names, onChecked, onClose }: {
  source: WatchedSource
  roles: readonly string[]
  names: Names
  onChecked: () => void
  onClose: () => void
}) => {
  // Read again whenever the source shows a newer check, whoever recorded it.
  const checks = useKept(useLoad((signal) => ztax.listSourceChecks(s.id, { limit: 20 }, signal), [s.id, s.lastCheckAt]).load)
  return (
    <Card title={s.title} aside={<button type="button" className="ztax-btn-quiet" onClick={onClose}>Close</button>}>
      <dl className="ztax-dl">
        <dt>State</dt><dd><Tag meaning={stateMeaning(s.state)} /> {stateMeaning(s.state).text}</dd>
        <dt>Authority</dt><dd>{s.authority}</dd>
        <dt>Citation</dt><dd>{s.citation} · {s.jurisdiction}</dd>
        <dt>Official link</dt><dd style={{ overflowWrap: 'anywhere' }}><a href={s.url} target="_blank" rel="noreferrer noopener">{s.url}</a></dd>
        <dt>Must show the text</dt><dd>{s.expectedText}</dd>
        <dt>Tax rules that rest on it</dt><dd className="mono">{s.rules.join(', ')}</dd>
        <dt>Owner</dt><dd>{s.owner}</dd>
        <dt>Time limit</dt><dd>Every {s.everyDays} {s.everyDays === 1 ? 'day' : 'days'}, then {s.graceDays} more before it is stale</dd>
      </dl>
      <h4>Check this source</h4>
      {hasRole(roles, 'OPERATOR', 'ANALYST') ? <CheckForm source={s} onChecked={onChecked} />
        : <p className="ztax-note">Recording a check needs the Operator or Analyst role.</p>}
      <h4>Past checks</h4>
      <Loaded load={checks}>
        {(data) => data.checks.length === 0 ? <Empty>Nobody has checked this source yet.</Empty> : (
          <div style={{ overflowX: 'auto' }}>
            <table className="ztax-action-table">
              <thead><tr><th>When</th><th>Result</th><th>Reason</th><th>Who</th></tr></thead>
              <tbody>
                {data.checks.map((c) => (
                  <tr key={c.id}>
                    <td>{when(c.checkedAt)}</td><td><Tag meaning={outcomeMeaning(c.outcome)} /></td><td>{c.reason}</td>
                    <td><Who id={c.checkedBy} names={names} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Loaded>
    </Card>
  )
}

/**
 * What was last read stays on the screen while it is read again, so a check's
 * result or a half-filled form does not vanish with it.
 */
function useKept<T>(load: Load<T>): Load<T> {
  const [last, setLast] = useState<T | null>(null)
  if (load.status === 'ready' && load.data !== last) setLast(load.data)
  return load.status === 'loading' && last !== null ? { status: 'ready', data: last } : load
}

export const SourceWatch = ({ roles, names, onOpenChange }: {
  roles: readonly string[]
  names: Names
  onOpenChange: (changeId: string) => void
}) => {
  const sources = useLoad((signal) => ztax.listWatchedSources(signal), [])
  const alerts = useLoad((signal) => ztax.listSourceAlerts({ limit: 100 }, signal), [])
  const [selected, setSelected] = useState<string | null>(null)
  const [opened, setOpened] = useState<string | null>(null)
  const shown = useKept(sources.load)
  const shownAlerts = useKept(alerts.load)
  const refresh = () => { sources.reload(); alerts.reload() }

  return (
    <Loaded load={shown}>
      {(list) => {
        const sourceOf = (id: string | null) => list.sources.find((s) => s.id === id)
        const source = sourceOf(selected)
        return (
          <>
            <ApprovalNote list={list} />
            <Tiles tiles={[
              { label: 'Watched sources', count: list.sources.length },
              { label: 'Need a check', count: list.sources.filter(needsCheck).length, tone: 'warn' },
              { label: 'Open alerts', count: list.sources.filter((s) => s.openAlertId !== undefined).length, tone: 'bad' },
            ]} />
            <Card title="Watched sources" aside={<button type="button" className="ztax-btn-quiet" onClick={refresh}>Refresh</button>}>
              {list.pack === undefined ? <Empty>This cell loads no watch list, so no source is being watched.</Empty>
                : <SourcesTable sources={list.sources} selected={selected} onSelect={setSelected} />}
            </Card>
            {source === undefined ? null : (
              <SourceDetail key={source.id} source={source} roles={roles} names={names} onChecked={refresh} onClose={() => { setSelected(null) }} />
            )}
            <Card title="Alerts">
              <Loaded load={shownAlerts}>
                {(data) => {
                  const alert = data.alerts.find((a) => a.id === opened)
                  return data.alerts.length === 0 ? <Empty>No check has raised an alert.</Empty> : (
                    <>
                      <div style={{ overflowX: 'auto' }}>
                        <table className="ztax-action-table">
                          <thead><tr><th>Source</th><th>Raised</th><th>Raised by the result</th><th>Checks</th><th>Status</th><th>Action</th></tr></thead>
                          <tbody>
                            {data.alerts.map((a) => (
                              <tr key={a.id} className={a.id === opened ? 'ztax-row-selected' : undefined}>
                                <td>{sourceOf(a.sourceId)?.title ?? a.sourceId}</td>
                                <td>{when(a.openedAt)}</td>
                                <td>{a.history[0]?.check === undefined ? '—' : <Tag meaning={outcomeMeaning(a.history[0].check.outcome)} />}</td>
                                <td>{a.history.filter((e) => e.check !== undefined).length}</td>
                                <td><Tag meaning={ALERT_STATUS[a.status]} /></td>
                                <td><button type="button" className="ztax-table-action-btn" aria-pressed={a.id === opened} onClick={() => { setOpened(a.id) }}>Open</button></td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                      {alert === undefined ? null : (
                        <AlertDetail key={alert.id} alert={alert} source={sourceOf(alert.sourceId)} title={sourceOf(alert.sourceId)?.title ?? alert.sourceId}
                          roles={roles} names={names} onReload={refresh} onOpenChange={onOpenChange} onClose={() => { setOpened(null) }} />
                      )}
                    </>
                  )
                }}
              </Loaded>
            </Card>
          </>
        )
      }}
    </Loaded>
  )
}
