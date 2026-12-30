import type { components } from '@zoikotax/sdk'

import { codes, isKind, type ServiceFamily } from './model'

// The source watch: what its words mean on the screen. A failed check is
// never worded as "no change", and an outcome this app does not know is worded as
// something a person has to look at.

type S = components['schemas']
export type WatchedSource = S['WatchedSource']
export type WatchedSourceList = S['WatchedSourceList']
export type SourceCheck = S['SourceCheck']
export type SourceCheckResult = S['SourceCheckResult']
export type SourceAlert = S['SourceAlert']
export type Found = S['SourceCheckFound']

export type Tone = 'ok' | 'warn' | 'bad' | 'neutral'
export interface Meaning {
  readonly label: string
  readonly tone: Tone
  readonly text: string
}

export const NOT_APPROVED =
  'This watch list is not approved. Its priorities and time limits are placeholders until the Tax Lead approves them.'
export const SAMPLES_ONLY =
  'Sample pages and PDFs only. Here you upload the file yourself. Copies of real official pages are refused until Legal agrees that they may be kept.'

/** In place of SAMPLES_ONLY, where the system reads the official pages itself. */
export const NO_UPLOADS =
  'The system reads the official pages itself here, so you cannot upload a page. You can record that a page is not there or could not be read.'

/** Whether the system checks the sources itself, and what it reads. */
export function automaticText(list: Pick<WatchedSourceList, 'automatic' | 'official' | 'trialEveryMinutes'>): string {
  if (!list.automatic) return 'Automatic checks are off. A source is checked only when a person checks it.'
  if (list.official === true) {
    return 'Automatic checks are on. The system reads the real official pages linked here, each when it is due. '
      + 'It only raises alerts. It never changes a tax rule, and only a person closes an alert.'
  }
  const every = list.trialEveryMinutes
  return `Automatic checks are on. The system reads a test website with sample pages and PDFs, never the official links shown here.${
    every === undefined ? '' : ` This is a trial: the system also looks at every source about every ${every === 1 ? 'minute' : `${every} minutes`}. `
      + 'It records a check only when it finds something new, or when the source is due.'}`
}

const STATES: Partial<Record<string, Meaning>> = {
  HEALTHY: { label: 'Healthy', tone: 'ok', text: 'Read within its time limit. An open alert, if there is one, says whether the page may have changed.' },
  DEGRADED: { label: 'Degraded', tone: 'warn', text: 'A check is overdue, or the last check did not read the page.' },
  STALE: { label: 'Stale', tone: 'bad', text: 'Not read for longer than its time limit and grace time.' },
  UNKNOWN: { label: 'Unknown', tone: 'warn', text: 'The page has never been read.' },
  SUSPENDED: { label: 'Paused', tone: 'neutral', text: 'A person paused this source, so the system does not check it.' },
}

export const stateMeaning = (state: string): Meaning =>
  STATES[state] ?? { label: state, tone: 'bad', text: 'This app does not know this state. Treat the source as not checked.' }

const OUTCOMES: Partial<Record<string, Meaning>> = {
  FIRST_COPY: { label: 'First copy saved', tone: 'neutral', text: 'There was nothing to compare this page with. Later pages are compared with it.' },
  UNCHANGED: { label: 'No change', tone: 'ok', text: 'The page is identical to the saved copy.' },
  LAYOUT_ONLY: { label: 'Only the layout differs', tone: 'ok', text: 'The words are the same. Only spacing or plain formatting differs.' },
  POSSIBLE_CHANGE: { label: 'Possible change', tone: 'warn', text: 'It differs from the saved copy. A person has to open it and read it.' },
  REMOVED: { label: 'Page not there', tone: 'bad', text: 'The server says the page is not there. A person has to look.' },
  CHECK_FAILED: { label: 'Check failed', tone: 'bad', text: 'The page was not read, so this check says nothing about whether it changed.' },
}

export const outcomeMeaning = (outcome: string): Meaning =>
  OUTCOMES[outcome] ?? { label: `Not understood: ${outcome}`, tone: 'bad', text: 'This app does not know this result. A person has to look.' }

export const ALERT_STATUS: Record<SourceAlert['status'], Meaning> = {
  OPEN: { label: 'Open', tone: 'bad', text: 'Nobody has decided on it yet.' },
  CHANGE_RECORDED: { label: 'Change recorded', tone: 'ok', text: 'Closed by a recorded regulatory change.' },
  DISMISSED: { label: 'Dismissed', tone: 'neutral', text: 'Closed with a reason and no change.' },
}

export const FOUND: readonly { value: Found; label: string }[] = [
  { value: 'PAGE', label: 'The page or PDF opened: I will upload it' },
  { value: 'NOT_THERE', label: 'The server said the page is not there' },
  { value: 'COULD_NOT_READ', label: 'I could not open or read the page' },
]
export const isFound = (v: string): v is Found => FOUND.some((f) => f.value === v)

const tidy = (text: string) => text
  .replace(/<\/?(?:td|th)>/g, ' · ')
  .replace(/<\/?(?:html|body|div|p|table|thead|tbody|tr|ul|ol|li|h[1-6])>/g, '\n')
  .replace(/[ \t]*(?:·[ \t]*)+/g, ' · ')
  .split('\n').map((l) => l.replace(/^[ ·]+|[ ·]+$/g, '')).filter((l) => l !== '').join('\n')

/**
 * The two texts of a difference without the page's plain layout tags. When the
 * tags are all that differ, both are shown whole: a difference is never hidden.
 */
export function readable(saved: string, found: string): readonly [string, string] {
  const both = [tidy(saved), tidy(found)] as const
  return both[0] === both[1] ? [saved, found] : both
}

/** A canonical UTC timestamp to the minute. */
export const when = (at: string | undefined) => (at === undefined ? 'Never' : `${at.slice(0, 16).replace('T', ' ')} UTC`)

/** That no source is being checked, because the website the system reads does not answer. */
export const unreachableText = (since: string, official = false) =>
  `The system has not been able to reach ${official ? 'any official website' : 'the test website'} since ${when(since)}, so it is checking no source. `
  + 'The states below are from before that. They do not show that a page is unchanged.'

/** On each source the system would check, while it cannot. */
export const NOT_CHECKED_NOW: Meaning = { label: 'Not being checked', tone: 'warn', text: 'The system cannot reach the website it reads.' }

/** Why an overdue source is overdue. */
export const overdueText = (s: WatchedSource) => (s.lastGoodCheckAt === undefined ? 'It has never been read.'
  : `It was last read on ${when(s.lastGoodCheckAt)}.${s.lastCheckAt === s.lastGoodCheckAt ? '' : ' Later checks did not read the page.'}`)

export interface SourceFilter {
  readonly search: string
  /** A jurisdiction, or '' for every place. */
  readonly place: string
}
export const NO_FILTER: SourceFilter = { search: '', place: '' }

/** The places of a list, each once, in order. */
export const placesOf = (sources: readonly WatchedSource[]): string[] => [...new Set(sources.map((s) => s.jurisdiction))].sort()

const plain = (text: string) => text.toLowerCase().replace(/\s+/g, ' ').trim()

/**
 * The sources that match: every word of the search, in any order, somewhere in
 * what the source says about itself, and the place.
 */
export function filterSources(sources: readonly WatchedSource[], { search, place }: SourceFilter): WatchedSource[] {
  const words = plain(search).split(' ')
  return sources.filter((s) => {
    const says = plain([s.title, s.authority, s.citation, s.jurisdiction, s.format, s.url, s.id, ...s.rules].join(' '))
    return (place === '' || s.jurisdiction === place) && words.every((w) => says.includes(w))
  })
}

const DAY = 24 * 60 * 60 * 1000

/** True for an open alert raised in the last day. */
export const isNew = (a: SourceAlert, asOf: string) => a.status === 'OPEN' && Date.parse(asOf) - Date.parse(a.openedAt) < DAY

/** What pausing or resuming a source sends, or why it cannot be sent. */
export function pauseBody(s: WatchedSource, reason: string): S['SourcePauseRequest'] | { invalid: string } {
  const text = reason.trim()
  return text === '' ? { invalid: 'Give the reason.' } : { expectedVersion: s.pauseVersion, paused: s.state !== 'SUSPENDED', reason: text }
}

/**
 * How many alerts the screen asks for: the most the cell lists. Open ones come
 * first and a source has at most one, so every open one is among them.
 */
export const ALERTS_SHOWN = 500

/** The largest page or PDF the cell takes, in bytes: 2.5 MB. */
export const PAGE_LIMIT = 2.5 * 1024 * 1024

/** Bytes as base64. In pieces, because one call takes only so many arguments. */
export function base64(bytes: Uint8Array): string {
  let text = ''
  for (let i = 0; i < bytes.length; i += 8192) text += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(text)
}

/** What a check sends, or why it cannot be sent. */
export function checkBody(found: Found, page: Uint8Array | null): S['SourceCheckRequest'] | { invalid: string } {
  if (found !== 'PAGE') return { found }
  if (page === null) return { invalid: 'Choose the page you saved.' }
  if (page.length === 0) return { invalid: 'That file is empty.' }
  if (page.length > PAGE_LIMIT) return { invalid: 'That file is larger than 2.5 MB.' }
  return { found, page: base64(page) }
}

// ---------------------------------------------------------------------------
// closing an alert
// ---------------------------------------------------------------------------

const checksOf = (a: SourceAlert): SourceCheck[] => a.history.flatMap((e) => (e.check === undefined ? [] : [e.check]))

export interface AlertEntry {
  /** The first event of the run. */
  readonly event: SourceAlert['history'][number]
  /** How many later checks in a row found exactly the same. */
  readonly more: number
  /** When the last of them was made. */
  readonly lastAt?: string
}

/** Everything a check says except its own id and time. */
const finding = (c: SourceCheck) => JSON.stringify(Object.entries(c).filter(([k, v]) => k !== 'id' && k !== 'checkedAt' && v !== undefined).sort())

/**
 * An alert's history with checks in a row that found exactly the same, by the
 * same checker, as one entry. A run never joins checks the person has read with
 * ones recorded after, so a new check stays marked.
 */
export function alertEntries(history: SourceAlert['history'], read: number): AlertEntry[] {
  const entries: AlertEntry[] = []
  for (const e of history) {
    const last = entries.at(-1)
    const first = last?.event
    if (last !== undefined && first?.check !== undefined && e.check !== undefined && e.kind === 'CHECKED'
      && (first.seq > read) === (e.seq > read) && finding(first.check) === finding(e.check)) {
      entries[entries.length - 1] = { event: first, more: last.more + 1, lastAt: e.recordedAt }
    } else entries.push({ event: e, more: 0 })
  }
  return entries
}

/** The check of an alert with this id. */
export const pageOf = (a: SourceAlert, checkId: string | undefined): SourceCheck | undefined =>
  checkId === undefined ? undefined : checksOf(a).find((c) => c.id === checkId)

const RAISED_BY: Partial<Record<string, string>> = {
  POSSIBLE_CHANGE: 'a possible change', REMOVED: 'a page that was not there', CHECK_FAILED: 'a failed check',
}

/**
 * What raised an alert, and what its latest check found: the two are never
 * mixed. A page that differs is named too when it came in between, so that
 * neither a failed check nor a later "no change" hides it.
 */
export function alertStory(a: SourceAlert): { raisedBy: string; since: string | null; latest: string } | null {
  const checks = checksOf(a)
  const [first, latest] = [checks[0], checks.at(-1)]
  if (first === undefined || latest === undefined) return null
  const differs = pageOf(a, a.changeCheckId)
  const label = outcomeMeaning(latest.outcome).label.toLowerCase()
  return {
    raisedBy: RAISED_BY[first.outcome] ?? `a result this app does not know (${first.outcome})`,
    since: differs === undefined || differs === first || differs === latest || first.outcome === 'POSSIBLE_CHANGE' ? null
      : `A possible change was found on ${when(differs.checkedAt)}.`,
    latest: checks.length === 1 ? 'There has been no check since.' : `The latest check, on ${when(latest.checkedAt)}, found: ${label}.`,
  }
}

const readThePage = (c: SourceCheck) => ['FIRST_COPY', 'UNCHANGED', 'LAYOUT_ONLY', 'POSSIBLE_CHANGE'].includes(c.outcome)

/** What a person has to know before closing on a latest check that did not read the page. */
export function latestCheckWarning(a: SourceAlert): string | null {
  const checks = checksOf(a)
  const latest = checks.at(-1)
  if (latest === undefined || readThePage(latest)) return null
  const what = latest.outcome === 'REMOVED' ? `The latest check, on ${when(latest.checkedAt)}, found that the page is not there.`
    : `The latest check failed, on ${when(latest.checkedAt)}. It did not read the page, so what the page says now is not known.`
  const lastRead = checks.filter(readThePage).at(-1)
  return `${what} ${lastRead === undefined ? 'No check in this alert has read the page.' : `The last page that was read is from ${when(lastRead.checkedAt)}.`}`
}

/** True when the page that differs was later read as it was saved. */
export const wentBack = (a: SourceAlert) => a.changeCheckId !== undefined && a.replacementCheckId === undefined

export interface AlertChangeForm {
  kind: string
  title: string
  edition: string
  publishedOn: string
  effectiveFrom: string
  summary: string
  services: string
  taxTypes: string
}

/** Nothing is assumed: no kind, no date. */
export const EMPTY_ALERT_CHANGE: AlertChangeForm = {
  kind: '', title: '', edition: '', publishedOn: '', effectiveFrom: '', summary: '', services: '', taxTypes: '',
}

/** What recording a change from an alert sends, or why it cannot be sent. */
export function alertChangeBody(f: AlertChangeForm, version: number, replaceSavedCopy: boolean): S['SourceAlertChangeRequest'] | { invalid: string } {
  if (!isKind(f.kind)) return { invalid: 'Choose the kind of change.' }
  if (f.title.trim() === '' || f.edition.trim() === '') return { invalid: 'Give the title and the edition.' }
  if (f.publishedOn === '' || f.effectiveFrom === '') return { invalid: 'Give both dates. They are never assumed.' }
  if (f.kind === 'BACKDATED_RULE' && !(f.effectiveFrom < f.publishedOn)) return { invalid: 'A backdated rule takes effect before it was published.' }
  const summary = f.summary.trim()
  return {
    expectedVersion: version, kind: f.kind, title: f.title.trim(), edition: f.edition.trim(), publishedOn: f.publishedOn,
    effectiveFrom: f.effectiveFrom, ...(summary === '' ? {} : { summary }),
    serviceFamilies: codes(f.services) as ServiceFamily[], taxTypes: codes(f.taxTypes), replaceSavedCopy,
  }
}

/** What dismissing an alert sends, or why it cannot be sent. */
export function dismissalBody(reason: string, version: number, replaceSavedCopy: boolean): S['SourceAlertDismissalRequest'] | { invalid: string } {
  const text = reason.trim()
  return text === '' ? { invalid: 'Give the reason.' } : { expectedVersion: version, reason: text, replaceSavedCopy }
}
