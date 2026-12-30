import { useEffect, useState, type FormEvent, type ReactNode } from 'react'

import { ztax } from '../../platform/client'
import { Card, Empty, ErrorNote, errorText, Field, Loaded, newKey, Outcome, Submit, useAction, useLoad, type Load } from '../../ui/kit'
import { hasRole, Tiles } from '../workspace'
import { AlertDetail } from './AlertDetail'
import { CheckFinding, Tag } from './finding'
import { reasonOf } from './model'
import { By, Who, type Names } from './people'
import {
  ALERT_STATUS, ALERTS_SHOWN, automaticText, checkBody, filterSources, FOUND, isFound, isNew, alertStory, NO_FILTER, NOT_APPROVED, NOT_CHECKED_NOW, outcomeMeaning, overdueText, pauseBody,
  NO_UPLOADS, placesOf, SAMPLES_ONLY, stateMeaning, unreachableText, when, type Found, type SourceAlert, type SourceCheckResult, type SourceFilter, type WatchedSource, type WatchedSourceList,
} from './sources'

// The source watch (ZTAX-CONT-REQ-0018, -0019): the official pages behind the tax
// rules, when each was last read, and the alerts checks raised. A person uploads
// the page they found, or the system reads a test website or the official pages on
// its schedule, for the tenants it is set to do that for.

/** Says that the list is not approved, whenever it is not. */
export const ApprovalNote = ({ list }: { list: WatchedSourceList }) => list.pack === undefined || list.approved ? null : (
  <p className="ztax-error-note" role="note" aria-label="Watch list approval">
    <strong>NOT APPROVED.</strong> {NOT_APPROVED}
  </p>
)

const OVERDUE = { label: 'Overdue', tone: 'bad', text: 'Not read within its time limit.' } as const
const NEW = { label: 'New', tone: 'bad', text: 'Raised in the last day.' } as const

/** Says that no source is being checked, while the website does not answer. */
export const Unreachable = ({ list }: { list: WatchedSourceList }) => list.unreachableSince === undefined ? null : (
  <p className="ztax-error-note" role="alert"><strong>The website cannot be reached.</strong> {unreachableText(list.unreachableSince, list.official)}</p>
)

/** A longer list than this is folded away under its count, so that the sources stay in reach. */
const UNFOLDED = 10

const Folded = ({ count, title, children }: { count: number; title: string; children: ReactNode }) => (
  <details open={count <= UNFOLDED}>
    <summary style={{ cursor: 'pointer' }}><strong>{title}</strong></summary>
    <ul>{children}</ul>
  </details>
)

/** What a person has to look at now: open alerts and overdue sources, by name. */
export const Attention = ({ list, alerts, onOpenAlert, onOpenSource }: {
  list: WatchedSourceList
  alerts: readonly SourceAlert[]
  onOpenAlert: (id: string) => void
  onOpenSource: (id: string) => void
}) => {
  const alerted = list.sources.filter((s) => s.openAlertId !== undefined)
  const overdue = list.sources.filter((s) => s.overdue)
  // Where the alerts are folded away, a change among them must not be.
  const changes = alerted.length <= UNFOLDED ? 0 : alerted.filter((s) => alerts.find((a) => a.id === s.openAlertId)?.changeCheckId !== undefined).length
  if (list.pack === undefined) return null
  if (alerted.length + overdue.length === 0) return <p className="ztax-note" role="status">No open alert and no overdue source.</p>
  return (
    <section className="ztax-error-note" aria-label="Needs attention">
      {alerted.length === 0 ? null : (
        <Folded count={alerted.length} title={(alerted.length === 1 ? '1 open alert needs a person' : `${alerted.length} open alerts need a person`)
          + (changes === 0 ? '' : `, ${changes} with a possible change`)}>
          {alerted.map((s) => {
            const a = alerts.find((x) => x.id === s.openAlertId)
            const story = a === undefined ? null : alertStory(a)
            return (
              <li key={s.id}>
                {a !== undefined && isNew(a, list.asOf) ? <><Tag meaning={NEW} /> </> : null}
                {s.title}
                {a === undefined || story === null ? null : (
                  <>: raised by <strong>{story.raisedBy}</strong> on {when(a.openedAt)}{a.history[0]?.bySystem === true ? ', found by the system' : ''}.
                    {story.since === null ? '' : ` ${story.since}`} {story.latest}</>
                )}{' '}
                <button type="button" className="ztax-btn-quiet" onClick={() => { if (s.openAlertId !== undefined) onOpenAlert(s.openAlertId) }}>Open the alert</button>
              </li>
            )
          })}
        </Folded>
      )}
      {overdue.length === 0 ? null : (
        <Folded count={overdue.length} title={overdue.length === 1 ? '1 source is overdue' : `${overdue.length} sources are overdue`}>
          {overdue.map((s) => (
            <li key={s.id}>{s.title}: {overdueText(s)}{' '}
              <button type="button" className="ztax-btn-quiet" onClick={() => { onOpenSource(s.id) }}>Open the source</button>
            </li>
          ))}
        </Folded>
      )}
    </section>
  )
}

export const SourcesTable = ({ sources, selected, unreachable = false, onSelect }: {
  sources: readonly WatchedSource[]
  selected: string | null
  unreachable?: boolean
  onSelect: (id: string) => void
}) => (
  <div style={{ overflowX: 'auto' }}>
    <table className="ztax-action-table">
      <thead>
        <tr><th>Source</th><th>Place</th><th>Priority</th><th>State</th><th>Last good check</th><th>Last check</th><th>Next automatic check</th><th>Alert</th><th>Action</th></tr>
      </thead>
      <tbody>
        {sources.map((s) => (
          <tr key={s.id} className={s.id === selected ? 'ztax-row-selected' : undefined}>
            <td>{s.title}{s.format === 'PDF' ? <span className="muted"> · PDF</span> : null}</td>
            <td>{s.jurisdiction}</td>
            <td>{s.priority} <span className="muted">· every {s.everyDays} {s.everyDays === 1 ? 'day' : 'days'}</span></td>
            <td><Tag meaning={stateMeaning(s.state)} />{s.overdue ? <> <Tag meaning={OVERDUE} /></> : null}
              {unreachable && s.state !== 'SUSPENDED' ? <> <Tag meaning={NOT_CHECKED_NOW} /></> : null}</td>
            <td>{when(s.lastGoodCheckAt)}</td>
            <td>
              {s.lastOutcome === undefined ? 'Never checked' : <><Tag meaning={outcomeMeaning(s.lastOutcome)} /> <span className="muted">{when(s.lastCheckAt)}</span></>}
            </td>
            <td>{s.nextCheckAt === undefined ? 'None' : when(s.nextCheckAt)}</td>
            <td>{s.openAlertId === undefined ? 'No alert' : <Tag meaning={ALERT_STATUS.OPEN} />}</td>
            <td>
              <button type="button" className="ztax-table-action-btn" aria-pressed={s.id === selected} onClick={() => { onSelect(s.id) }}>Open</button>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  </div>
)

/** The sources, with a search box and a place filter over them. */
export const SourceList = ({ sources, selected, unreachable = false, onSelect, initial = NO_FILTER }: {
  sources: readonly WatchedSource[]
  selected: string | null
  unreachable?: boolean
  onSelect: (id: string) => void
  initial?: SourceFilter
}) => {
  const [filter, setFilter] = useState(initial)
  const shown = filterSources(sources, filter)
  const filtered = filter.search.trim() !== '' || filter.place !== ''
  return (
    <>
      <div className="ztax-filter-bar" role="search" aria-label="Find a source">
        <Field label="Search">
          <input type="search" value={filter.search} placeholder="name, law or website" onChange={(e) => { setFilter({ ...filter, search: e.target.value }) }} />
        </Field>
        <Field label="Place">
          <select value={filter.place} onChange={(e) => { setFilter({ ...filter, place: e.target.value }) }}>
            <option value="">All</option>
            {placesOf(sources).map((p) => <option key={p} value={p}>{p}</option>)}
          </select>
        </Field>
        {filtered ? <button type="button" className="ztax-btn-quiet" onClick={() => { setFilter(NO_FILTER) }}>Clear</button> : null}
      </div>
      <p className="ztax-note" role="status">Showing {shown.length} of {sources.length} sources.</p>
      {shown.length === 0 ? <Empty>No source matches. Try fewer words, or all places.</Empty>
        : <SourcesTable sources={shown} selected={selected} unreachable={unreachable} onSelect={onSelect} />}
    </>
  )
}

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

export const CheckForm = ({ source, official = false, onChecked }: { source: WatchedSource; official?: boolean; onChecked: () => void }) => {
  const [found, setFound] = useState<Found>(official ? 'NOT_THERE' : 'PAGE')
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
      <p className="ztax-note"><strong>{official ? NO_UPLOADS : SAMPLES_ONLY}</strong></p>
      <form className="ztax-form" onSubmit={submit}>
        <Field label="What did you find?">
          <select value={found} onChange={(e) => { if (isFound(e.target.value)) { changed(); setFound(e.target.value) } }}>
            {FOUND.filter((f) => !official || f.value !== 'PAGE').map((f) => <option key={f.value} value={f.value}>{f.label}</option>)}
          </select>
        </Field>
        {found === 'PAGE' ? (
          <Field label={source.format === 'PDF' ? 'Sample PDF' : 'Sample page'}
            help={`${source.format === 'PDF' ? 'A .pdf' : 'An .html'} file written for testing, up to 2.5 MB.`}>
            <input key={picked} type="file" accept={source.format === 'PDF' ? '.pdf,application/pdf' : '.html,.htm,text/html'} onChange={(e) => { void pick(e.target.files?.[0]) }} />
          </Field>
        ) : null}
        <div className="ztax-form-actions"><Submit busy={action.busy}>{found !== 'PAGE' ? 'Record this check' : source.format === 'PDF' ? 'Check this PDF' : 'Check this page'}</Submit></div>
      </form>
      {invalid === null ? null : <p className="ztax-error-note" role="alert">{invalid}</p>}
      <Outcome error={action.error} done={action.done === null || action.busy ? null : <CheckAnswer result={action.done} />} />
    </>
  )
}

/** Pausing a source, or resuming it. Analyst only, always with a reason. */
export const PauseForm = ({ source: s, onDone }: { source: WatchedSource; onDone: () => void }) => {
  const [reason, setReason] = useState('')
  const [invalid, setInvalid] = useState<string | null>(null)
  const action = useAction<WatchedSource>()
  const paused = s.state === 'SUSPENDED'
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = pauseBody(s, reason)
    if ('invalid' in body) {
      setInvalid(body.invalid)
      return
    }
    setInvalid(null)
    void action.run(() => ztax.setSourcePause(s.id, body).then((r) => {
      if (r.ok || reasonOf(r.error) === 'VERSION_CONFLICT') onDone()
      return r
    }))
  }
  return (
    <>
      <form className="ztax-form" onSubmit={submit}>
        <Field label={paused ? 'Why it is checked again' : 'Why it is paused'} help={paused ? 'If it is due, the system reads it soon after.' : 'The system stops checking it. Open alerts stay open.'}>
          <textarea required maxLength={2000} value={reason} onChange={(e) => { setReason(e.target.value) }} />
        </Field>
        <div className="ztax-form-actions"><Submit busy={action.busy}>{paused ? 'Resume this source' : 'Pause this source'}</Submit></div>
      </form>
      {invalid === null ? null : <p className="ztax-error-note" role="alert">{invalid}</p>}
      {action.error === null ? null : reasonOf(action.error) === 'VERSION_CONFLICT'
        ? <p className="ztax-error-note" role="alert">{errorText(action.error)}</p> : <ErrorNote error={action.error} />}
    </>
  )
}

const SourceDetail = ({ source: s, official, roles, names, onChecked, onClose }: {
  source: WatchedSource
  official: boolean
  roles: readonly string[]
  names: Names
  onChecked: () => void
  onClose: () => void
}) => {
  // Read again whenever the source shows a newer check, whoever recorded it.
  const { load, reload } = useLoad((signal) => ztax.listSourceChecks(s.id, { limit: 20 }, signal), [s.id, s.lastCheckAt])
  const checks = useKept(load)
  return (
    <Card title={s.title} aside={<button type="button" className="ztax-btn-quiet" onClick={onClose}>Close</button>}>
      <dl className="ztax-dl">
        <dt>State</dt><dd><Tag meaning={stateMeaning(s.state)} /> {stateMeaning(s.state).text}</dd>
        {s.overdue ? <><dt>Overdue</dt><dd><Tag meaning={OVERDUE} /> {overdueText(s)}</dd></> : null}
        {s.lastPause === undefined ? null : (
          <><dt>{s.lastPause.paused ? 'Paused' : 'Resumed'}</dt><dd>{when(s.lastPause.recordedAt)} by <Who id={s.lastPause.recordedBy} names={names} />. Reason: {s.lastPause.reason}</dd></>
        )}
        <dt>Authority</dt><dd>{s.authority}</dd>
        <dt>Citation</dt><dd>{s.citation} · {s.jurisdiction}</dd>
        <dt>Official link</dt><dd style={{ overflowWrap: 'anywhere' }}><a href={s.url} target="_blank" rel="noreferrer noopener">{s.url}</a></dd>
        <dt>Kind</dt><dd>{s.format === 'PDF' ? 'PDF. Only the file is compared: if it differs, a person must open it.' : 'Web page. Its words are compared.'}</dd>
        <dt>Must show the text</dt><dd>{s.expectedText}</dd>
        <dt>Tax rules that rest on it</dt><dd className="mono">{s.rules.join(', ')}</dd>
        <dt>Owner</dt><dd>{s.owner}</dd>
        <dt>Time limit</dt><dd>Every {s.everyDays} {s.everyDays === 1 ? 'day' : 'days'}, then {s.graceDays} more before it is stale</dd>
      </dl>
      <h4>Check this source</h4>
      {hasRole(roles, 'OPERATOR', 'ANALYST') ? <CheckForm source={s} official={official} onChecked={onChecked} />
        : <p className="ztax-note">Recording a check needs the Operator or Analyst role.</p>}
      <h4>{s.state === 'SUSPENDED' ? 'Resume this source' : 'Pause this source'}</h4>
      {/* A new form each time it is paused or resumed, so a reason is never sent for the opposite. */}
      {hasRole(roles, 'ANALYST') ? <PauseForm key={s.pauseVersion} source={s} onDone={onChecked} />
        : <p className="ztax-note">Pausing or resuming a source needs the Analyst role.</p>}
      <h4>Past checks</h4>
      <NotRefreshed load={checks.status === 'ready' ? load : { status: 'loading' }} onRetry={reload} />
      <Loaded load={checks}>
        {(data) => data.checks.length === 0 ? <Empty>This source has not been checked yet.</Empty> : (
          <div style={{ overflowX: 'auto' }}>
            <table className="ztax-action-table">
              <thead><tr><th>When</th><th>Result</th><th>Reason</th><th>Checked by</th></tr></thead>
              <tbody>
                {data.checks.map((c) => (
                  <tr key={c.id}>
                    <td>{when(c.checkedAt)}</td><td><Tag meaning={outcomeMeaning(c.outcome)} /></td><td>{c.reason}</td>
                    <td><By bySystem={c.bySystem} id={c.checkedBy} names={names} /></td>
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
  return load.status !== 'ready' && last !== null ? { status: 'ready', data: last } : load
}

/** Says that what is shown is old, when reading it again failed. */
const NotRefreshed = ({ load, onRetry }: { load: Load<unknown>; onRetry: () => void }) => load.status !== 'error' ? null : (
  <p className="ztax-error-note" role="alert">
    This could not be refreshed, so what you see may be out of date. {errorText(load.error)}{' '}
    <button type="button" className="ztax-btn-quiet" onClick={onRetry}>Try again</button>
  </p>
)

/** How often the screen looks for what the system found, in milliseconds. */
const LOOK_AGAIN = 15_000

/** Brings a part of the page into view, once it is there. */
const scrollTo = (id: string) => { setTimeout(() => { document.getElementById(id)?.scrollIntoView({ behavior: 'smooth' }) }, 0) }

export const SourceWatch = ({ roles, names, onOpenChange }: {
  roles: readonly string[]
  names: Names
  onOpenChange: (changeId: string) => void
}) => {
  const sources = useLoad((signal) => ztax.listWatchedSources(signal), [])
  const alerts = useLoad((signal) => ztax.listSourceAlerts({ limit: ALERTS_SHOWN }, signal), [])
  const [selected, setSelected] = useState<string | null>(null)
  const [opened, setOpened] = useState<string | null>(null)
  const shown = useKept(sources.load)
  const shownAlerts = useKept(alerts.load)
  const refresh = () => { sources.reload(); alerts.reload() }
  // It opens below the table of alerts, which may be long.
  const openAlert = (id: string) => { setOpened(id); scrollTo('alert-detail') }
  const automatic = shown.status === 'ready' && shown.data.automatic
  const { reload: readSources } = sources
  const { reload: readAlerts } = alerts
  useEffect(() => {
    if (!automatic) return
    const timer = setInterval(() => { if (!document.hidden) { readSources(); readAlerts() } }, LOOK_AGAIN)
    return () => { clearInterval(timer) }
  }, [automatic, readSources, readAlerts])

  return (
    <Loaded load={shown}>
      {(list) => {
        const sourceOf = (id: string | null) => list.sources.find((s) => s.id === id)
        const source = sourceOf(selected)
        return (
          <>
            {/* When this very list could not be read at all, Loaded shows the error instead. */}
            <NotRefreshed load={sources.load} onRetry={refresh} />
            <ApprovalNote list={list} />
            {list.pack === undefined ? null : <p className="ztax-note" role="note" aria-label="Automatic checks">{automaticText(list)}</p>}
            <Unreachable list={list} />
            <Attention list={list} alerts={shownAlerts.status === 'ready' ? shownAlerts.data.alerts : []}
              onOpenAlert={openAlert} onOpenSource={(id) => { setSelected(id); scrollTo('source-detail') }} />
            <Tiles tiles={[
              { label: 'Watched sources', count: list.sources.length },
              { label: 'Overdue', count: list.sources.filter((s) => s.overdue).length, tone: 'bad' },
              { label: 'Paused', count: list.sources.filter((s) => s.state === 'SUSPENDED').length },
              { label: 'Open alerts', count: list.sources.filter((s) => s.openAlertId !== undefined).length, tone: 'bad' },
            ]} />
            <Card title="Watched sources" aside={<button type="button" className="ztax-btn-quiet" onClick={refresh}>Refresh</button>}>
              {list.pack === undefined ? <Empty>This cell loads no watch list, so no source is being watched.</Empty>
                : <SourceList sources={list.sources} selected={selected} unreachable={list.unreachableSince !== undefined} onSelect={(id) => { setSelected(id); scrollTo('source-detail') }} />}
            </Card>
            <div id="source-detail" />
            {source === undefined ? null : (
              <SourceDetail key={source.id} source={source} official={list.official === true} roles={roles} names={names} onChecked={refresh} onClose={() => { setSelected(null) }} />
            )}
            <Card title="Alerts">
              <NotRefreshed load={shownAlerts.status === 'ready' ? alerts.load : { status: 'loading' }} onRetry={refresh} />
              <Loaded load={shownAlerts}>
                {(data) => {
                  const alert = data.alerts.find((a) => a.id === opened)
                  return data.alerts.length === 0 ? <Empty>No check has raised an alert.</Empty> : (
                    <>
                      <div style={{ overflowX: 'auto' }}>
                        <table className="ztax-action-table">
                          <thead><tr><th>Source</th><th>Raised</th><th>Raised by</th><th>First result</th><th>Checks</th><th>Status</th><th>Action</th></tr></thead>
                          <tbody>
                            {data.alerts.map((a) => (
                              <tr key={a.id} className={a.id === opened ? 'ztax-row-selected' : undefined}>
                                <td>{sourceOf(a.sourceId)?.title ?? a.sourceId}</td>
                                <td>{when(a.openedAt)}{isNew(a, list.asOf) ? <> <Tag meaning={NEW} /></> : null}</td>
                                <td>{a.history[0] === undefined ? '—' : <By bySystem={a.history[0].bySystem} id={a.history[0].recordedBy} names={names} />}</td>
                                <td>{a.history[0]?.check === undefined ? '—' : <Tag meaning={outcomeMeaning(a.history[0].check.outcome)} />}</td>
                                <td>{a.history.filter((e) => e.check !== undefined).length}</td>
                                <td><Tag meaning={ALERT_STATUS[a.status]} /></td>
                                <td><button type="button" className="ztax-table-action-btn" aria-pressed={a.id === opened} onClick={() => { openAlert(a.id) }}>Open</button></td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                      <div id="alert-detail" />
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
