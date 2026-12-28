import { useState, type FormEvent, type ReactNode } from 'react'

import { ztax } from '../../platform/client'
import { ErrorNote, errorText, Field, newKey, Submit, useAction } from '../../ui/kit'
import { hasRole } from '../workspace'
import { CheckFinding, Tag } from './finding'
import { isKind, KINDS, reasonOf, refusalText } from './model'
import { By, type Names } from './people'
import {
  alertChangeBody, ALERT_STATUS, alertEntries, dismissalBody, EMPTY_ALERT_CHANGE, latestCheckWarning, pageOf, wentBack, when,
  type AlertChangeForm, type AlertEntry, type SourceAlert, type WatchedSource,
} from './sources'

// One source alert: what its checks found, and closing it. A person records a
// regulatory change from it or dismisses it with a reason. Neither changes a tax
// rule or a rate.

interface ClosingProps {
  readonly alert: SourceAlert
  /** The version whose checks the person has said they read. */
  readonly read: number
  /** Reads the alert again: it closed, or the cell refused because it moved on. */
  readonly onReload: () => void
}

export const AlertDetail = ({ alert: a, source, title, roles, names, onReload, onOpenChange, onClose }: {
  alert: SourceAlert
  source: WatchedSource | undefined
  title: string
  roles: readonly string[]
  names: Names
  onReload: () => void
  onOpenChange: (changeId: string) => void
  onClose: () => void
}) => {
  const [read, setRead] = useState(a.version)
  const open = a.status === 'OPEN'
  const unread = open && a.version > read
  const entry = ({ event: e, more, lastAt }: AlertEntry) => (
    <div key={e.seq}>
      <p className="muted">
        {unread && e.seq > read ? <><Tag meaning={{ label: 'New', tone: 'bad', text: 'Recorded after you opened this alert.' }} /> </> : null}
        {e.kind === 'OPENED' ? 'Raised' : e.kind === 'CHECKED' ? 'Checked again' : ALERT_STATUS[a.status].label} {when(e.recordedAt)} by <By bySystem={e.bySystem} id={e.recordedBy} names={names} />
      </p>
      {e.check === undefined ? null : <CheckFinding check={e.check} />}
      {more === 0 ? null : <p className="ztax-note">The same was found {more} more {more === 1 ? 'time' : 'times'} in a row, last on {when(lastAt)}.</p>}
      {e.reason === undefined ? null : <p>Reason: {e.reason}</p>}
      {e.changeId === undefined ? null : (
        <p>
          <button type="button" className="ztax-btn-quiet" onClick={() => { if (e.changeId !== undefined) onOpenChange(e.changeId) }}>
            Open the change in the Regulatory Change Feed
          </button>
        </p>
      )}
    </div>
  )
  return (
    <section aria-label="Source alert">
      <p><strong>{title}</strong> <Tag meaning={ALERT_STATUS[a.status]} /> <button type="button" className="ztax-btn-quiet" onClick={onClose}>Close this view</button></p>
      {open ? null : (
        <p className="ztax-note">
          This alert is closed. {a.savedCopyReplaced ? 'The last page that was read became the saved copy.' : 'The saved copy was left as it was.'}
        </p>
      )}
      {alertEntries(a.history, open ? read : a.version).map(entry)}
      {unread ? (
        <div className="ztax-error-note" role="alert">
          <p>A new check came in after you opened this alert, so it was not closed. The check is marked New above. Read it before you decide.</p>
          <button type="button" className="ztax-btn-quiet" onClick={() => { setRead(a.version) }}>I have read the new check</button>
        </div>
      ) : null}
      {open ? <CloseAlert alert={a} source={source} roles={roles} read={read} unread={unread} onReload={onReload} /> : null}
    </section>
  )
}

export const CloseAlert = ({ alert: a, source, roles, read, unread, onReload }: ClosingProps & {
  source: WatchedSource | undefined
  roles: readonly string[]
  unread: boolean
}) => {
  const [way, setWay] = useState<'change' | 'dismiss' | null>(null)
  const warning = latestCheckWarning(a)
  const mayRecord = hasRole(roles, 'OPERATOR', 'ANALYST')
  const mayDismiss = hasRole(roles, 'ANALYST')
  const canRecord = a.changeCheckId !== undefined && source !== undefined
  return (
    <section aria-label="Close this alert">
      <h4>Close this alert</h4>
      {warning === null ? null : <p className="ztax-error-note" role="note" aria-label="Latest check">{warning}</p>}
      <p className="ztax-note">
        Closing an alert changes no tax rule and no rate.
        {canRecord ? '' : ' No regulatory change can be recorded from it, because none of its checks read a page that differs from the saved copy.'}
        {mayRecord ? '' : ' Recording a change needs the Operator or Analyst role.'}
        {mayDismiss ? '' : ' Dismissing an alert needs the Analyst role.'}
      </p>
      <div className="ztax-filter-bar">
        {canRecord && mayRecord ? (
          <button type="button" className="ztax-btn-quiet" aria-pressed={way === 'change'} onClick={() => { setWay('change') }}>Record a regulatory change</button>
        ) : null}
        {mayDismiss ? (
          <button type="button" className="ztax-btn-quiet" aria-pressed={way === 'dismiss'} onClick={() => { setWay('dismiss') }}>Dismiss with a reason</button>
        ) : null}
      </div>
      {way === 'change' && source !== undefined && canRecord ? <RecordChangeForm alert={a} source={source} read={read} blocked={unread} onReload={onReload} />
        : way === 'dismiss' ? <DismissForm alert={a} read={read} blocked={unread} onReload={onReload} /> : null}
    </section>
  )
}

/** The box that replaces the saved copy, or why there is none. */
const CopyBox = ({ alert: a, checked, onChange }: { alert: SourceAlert; checked: boolean; onChange: (checked: boolean) => void }) => {
  const page = pageOf(a, a.replacementCheckId)
  return page === undefined ? (
    <p className="ztax-note" style={{ gridColumn: '1 / -1' }}>The saved copy stays as it is: there is no later page that was read and differs from it.</p>
  ) : (
    <label style={{ gridColumn: '1 / -1' }}>
      <input type="checkbox" checked={checked} onChange={(e) => { onChange(e.target.checked) }} />{' '}
      Make the page read on {when(page.checkedAt)} the new saved copy.
      <span className="field__help"> If you leave this empty, checking the same page again raises a new alert.</span>
    </label>
  )
}

/** Why a closing was refused. The alert is read again when it had moved on. */
const Refused = ({ error }: { error: unknown }): ReactNode => {
  if (error === null) return null
  if (reasonOf(error) === 'VERSION_CONFLICT') return <p className="ztax-error-note" role="alert">Not closed. {error instanceof Error ? error.message : ''}</p>
  const text = refusalText(reasonOf(error))
  return text === null ? <ErrorNote error={error} /> : <p className="ztax-error-note" role="alert">Not closed, and nothing was recorded. {text} <span className="mono muted">{errorText(error)}</span></p>
}

export const RecordChangeForm = ({ alert: a, source: s, read, blocked, onReload }: ClosingProps & { source: WatchedSource; blocked: boolean }) => {
  const [form, setForm] = useState<AlertChangeForm>(EMPTY_ALERT_CHANGE)
  const [replace, setReplace] = useState(false)
  const [invalid, setInvalid] = useState<string | null>(null)
  // One key per filled form: a retry of the same form is the same request.
  const [key, setKey] = useState(newKey)
  const action = useAction<SourceAlert>()
  const page = pageOf(a, a.changeCheckId)
  const set = (k: keyof AlertChangeForm) => (v: string) => { setKey(newKey()); setInvalid(null); setForm((f) => ({ ...f, [k]: v })) }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = alertChangeBody(form, read, replace && a.replacementCheckId !== undefined)
    if ('invalid' in body) {
      setInvalid(body.invalid)
      return
    }
    void action.run(() => ztax.recordSourceAlertChange(a.id, key, body).then((r) => {
      if (r.ok || reasonOf(r.error) === 'VERSION_CONFLICT') onReload()
      return r
    }))
  }

  return (
    <>
      <p><strong>Known from the alert</strong></p>
      <dl className="ztax-dl">
        <dt>Jurisdiction</dt><dd>{s.jurisdiction}</dd>
        <dt>Authority</dt><dd>{s.authority}</dd>
        <dt>Citation</dt><dd>{s.citation}</dd>
        <dt>Official link</dt><dd style={{ overflowWrap: 'anywhere' }}>{s.url}</dd>
        <dt>Page read on</dt><dd>{when(page?.checkedAt)}</dd>
        <dt>Digest of that page</dt><dd className="mono" style={{ overflowWrap: 'anywhere' }}>{page?.receivedSha256 ?? '—'}</dd>
        <dt>Detected by</dt><dd>Source watch, alert <span className="mono">{a.id}</span></dd>
      </dl>
      {wentBack(a) ? <p className="ztax-error-note" role="note">After that page, a later check read the page the same as the saved copy again. Look at both checks before you record a change.</p> : null}
      <p><strong>Read these from the page. Nothing is filled in for you.</strong></p>
      <form className="ztax-form" onSubmit={submit}>
        <Field label="Kind" help="One legal effect per change.">
          <select required value={form.kind} onChange={(e) => { if (e.target.value === '' || isKind(e.target.value)) set('kind')(e.target.value) }}>
            <option value="">Choose…</option>
            {KINDS.map((k) => <option key={k.value} value={k.value}>{k.label}</option>)}
          </select>
        </Field>
        <Field label="Title"><input required maxLength={200} value={form.title} onChange={(e) => { set('title')(e.target.value) }} /></Field>
        <Field label="Edition / version" help="As the page names it.">
          <input required maxLength={200} value={form.edition} onChange={(e) => { set('edition')(e.target.value) }} />
        </Field>
        <Field label="Published on" help="The authority's publication date.">
          <input type="date" required value={form.publishedOn} onChange={(e) => { set('publishedOn')(e.target.value) }} />
        </Field>
        <Field label="Effective from" help="The legal effective date. Never assumed to be the publication date.">
          <input type="date" required value={form.effectiveFrom} onChange={(e) => { set('effectiveFrom')(e.target.value) }} />
        </Field>
        <Field label="Summary" help="Optional.">
          <textarea maxLength={4000} value={form.summary} onChange={(e) => { set('summary')(e.target.value) }} />
        </Field>
        <Field label="Service families" help="Optional: MOBILE_VOICE, MOBILE_DATA. Empty means the whole jurisdiction.">
          <input value={form.services} onChange={(e) => { set('services')(e.target.value) }} />
        </Field>
        <Field label="Tax types" help="Optional: SALES_TAX, TELECOM_EXCISE.">
          <input value={form.taxTypes} onChange={(e) => { set('taxTypes')(e.target.value) }} />
        </Field>
        <CopyBox alert={a} checked={replace} onChange={setReplace} />
        <div className="ztax-form-actions"><Submit busy={action.busy || blocked}>Record the change and close the alert</Submit></div>
      </form>
      {invalid === null ? null : <p className="ztax-error-note" role="alert">{invalid}</p>}
      <Refused error={action.error} />
    </>
  )
}

export const DismissForm = ({ alert: a, read, blocked, onReload }: ClosingProps & { blocked: boolean }) => {
  const [reason, setReason] = useState('')
  const [replace, setReplace] = useState(false)
  const [invalid, setInvalid] = useState<string | null>(null)
  const action = useAction<SourceAlert>()

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = dismissalBody(reason, read, replace && a.replacementCheckId !== undefined)
    if ('invalid' in body) {
      setInvalid(body.invalid)
      return
    }
    setInvalid(null)
    void action.run(() => ztax.dismissSourceAlert(a.id, body).then((r) => {
      if (r.ok || reasonOf(r.error) === 'VERSION_CONFLICT') onReload()
      return r
    }))
  }

  return (
    <>
      <form className="ztax-form" onSubmit={submit}>
        <Field label="Why no change is needed">
          <textarea required maxLength={2000} value={reason} onChange={(e) => { setReason(e.target.value) }} />
        </Field>
        <CopyBox alert={a} checked={replace} onChange={setReplace} />
        <div className="ztax-form-actions"><Submit busy={action.busy || blocked}>Dismiss the alert</Submit></div>
      </form>
      {invalid === null ? null : <p className="ztax-error-note" role="alert">{invalid}</p>}
      <Refused error={action.error} />
    </>
  )
}
