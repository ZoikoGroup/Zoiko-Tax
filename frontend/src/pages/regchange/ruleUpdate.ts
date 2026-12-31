import type { components } from '@zoikotax/sdk'

import type { Meaning } from './sources'
import { when } from './sources'

// Where the rule update of an accepted recommendation stands, in words. The cell
// works the state out from the rule approval queue and the rules it runs; nothing
// on the screen can set it.

type S = components['schemas']
export type RuleUpdate = S['RuleUpdate']
export type RuleUpdateItem = S['RuleUpdateItem']
export type RuleUpdateState = S['RuleUpdateState']

const STATES: Partial<Record<string, Meaning>> = {
  WAITING: { label: 'Waiting', tone: 'warn', text: 'Nobody has prepared the rule change yet, or it was sent back.' },
  PREPARED: { label: 'Prepared', tone: 'warn', text: 'The rule change is written and in review. It is not approved.' },
  APPROVED: { label: 'Approved, not live', tone: 'warn', text: 'A different person approved it. The rules the app runs do not hold it yet, or the app cannot tell.' },
  LIVE: { label: 'Live', tone: 'ok', text: 'It is approved, and the rules the app runs hold it.' },
}

export const updateMeaning = (state: string): Meaning =>
  STATES[state] ?? { label: state, tone: 'bad', text: 'This app does not know this state. Do not treat the update as live.' }

/** The steps of a rule update, in order. */
export const UPDATE_STEPS: readonly { state: RuleUpdateState; label: string }[] = [
  { state: 'WAITING', label: 'Waiting for a rule change' },
  { state: 'PREPARED', label: 'Prepared' },
  { state: 'APPROVED', label: 'Approved by a different person' },
  { state: 'LIVE', label: 'Live in the rules the app runs' },
]

/** A fraction as a percentage, moved by text so that no digit changes: 0.031 is 3.1. */
export function percentOf(fraction: string): string {
  const [whole = '0', part = ''] = fraction.split('.')
  const digits = part.padEnd(2, '0')
  const rest = digits.slice(2).replace(/0+$/, '')
  return `${`${whole}${digits.slice(0, 2)}`.replace(/^0+(?=\d)/, '')}${rest === '' ? '' : `.${rest}`}`
}

/** A percentage from 0 to 100 as a fraction, or null when it is not one: 3.1 is 0.031. */
export function fractionOf(percent: string): string | null {
  const m = /^(\d{1,3})(?:\.(\d{1,10}))?$/.exec(percent.trim().replace(/\s*%$/, ''))
  if (m === null) return null
  const digits = `${(m[1] ?? '').padStart(3, '0')}${m[2] ?? ''}`
  const part = digits.slice(1).replace(/0+$/, '')
  const whole = digits.slice(0, 1)
  if (whole !== '0' && (whole !== '1' || part !== '')) return null
  return part === '' ? whole : `${whole}.${part}`
}

/** What the rules the app runs say about one rule change. `reported` is the day the reported change takes effect. */
export function runningText(i: RuleUpdateItem, reported: string): { text: string; bad: boolean } {
  switch (i.runningCheck) {
    case 'CHECK_BY_HAND':
      return { text: 'The app cannot tell when a rule was added or retired, so it never shows this as live. Check by hand.', bad: false }
    case 'OTHER_DATE':
      return { text: `This rule change starts on ${i.effectiveFrom}, but the reported change takes effect on ${reported}. While the two dates differ, this is not shown as live.`, bad: true }
    case 'OTHER_PACK':
      return { text: 'This rule change names another rule pack than the one the app runs, so it is not shown as live. Open the rule change to see its pack.', bad: true }
    case 'PACK_UNKNOWN':
      return { text: 'The app cannot tell which rule pack it runs, so this is not shown as live.', bad: true }
    case 'MATCHES':
      return i.state === 'LIVE' ? { text: `The app is running this rate. It applies from ${i.effectiveFrom}.`, bad: false }
        : { text: 'The app already runs this rate, but this rule change is not approved. Find out why.', bad: true }
    case 'DIFFERS':
      return {
        text: i.runningRate === undefined ? `For ${i.effectiveFrom} the app runs something else.`
          : `For ${i.effectiveFrom} the app runs ${percentOf(i.runningRate)}%, in force since ${i.runningFrom ?? 'an unknown day'}.`,
        bad: false,
      }
    case 'ABSENT':
      return { text: `The rules the app runs have no such rule on ${i.effectiveFrom}. Check the rule's name.`, bad: true }
    case 'NOT_COMPARABLE':
      return { text: 'No new rate was entered with this rule change, so the app cannot tell whether it is live. A person has to check.', bad: false }
    case 'UNAVAILABLE':
      return { text: 'The app runs no rules now, so nothing is live.', bad: true }
    default:
      return { text: 'This app does not understand the answer. Do not treat the change as live.', bad: true }
  }
}

/** Who did a step of one rule change, and when. */
export const stepAt = (at: string | undefined) => (at === undefined ? '' : ` on ${when(at)}`)

/** Whether a rule named by the recommendation still has no rule change. */
export const leftToPrepare = (u: RuleUpdate): boolean => u.ruleChanges.length === 0 || u.missingRules.length > 0

// ---------------------------------------------------------------------------
// handing over to Content > Rule approvals
// ---------------------------------------------------------------------------

/** What another screen asks the Rule approvals tab to do. */
export type Handover = { readonly prepareFor: string } | { readonly open: string }

export const prepareDraft = (recommendationId: string) => `prepare-rule-change:${recommendationId}`
export const openDraft = (ruleChangeId: string) => `open-rule-change:${ruleChangeId}`

export function handoverOf(draft: string | undefined): Handover | null {
  const m = /^(prepare|open)-rule-change:(.+)$/.exec(draft ?? '')
  if (m?.[2] === undefined) return null
  return m[1] === 'prepare' ? { prepareFor: m[2] } : { open: m[2] }
}

/** What a rule change form starts with. */
export interface RuleChangeStart {
  readonly jurisdiction: string
  readonly changeType: S['RuleChangeType']
  readonly summary: string
  readonly detail: string
  readonly reference: string
  readonly edition: string
  readonly publishedOn: string
  readonly effectiveFrom: string
  readonly originRef: string
  readonly component: string
}

const CHANGE_TYPE: Partial<Record<string, S['RuleChangeType']>> = {
  RATE_CHANGE: 'RATE_CHANGE', NEW_LEVY: 'NEW_LEVY',
}

/**
 * A rule change started from an accepted recommendation and the change it is
 * about. Only what those two say is filled in; the pack, its version, the source
 * id and the new rate are the person's to give.
 */
export function startFrom(r: S['ReviewRecommendation'], c: S['RegulatoryChange']): RuleChangeStart | null {
  if (r.handoffRef === undefined || r.ruleUpdate === undefined || !leftToPrepare(r.ruleUpdate)) return null
  const rules = r.ruleUpdate.missingRules.length > 0 ? r.ruleUpdate.missingRules
    : r.targets.filter((t) => t.kind === 'CONTENT_COMPONENT').map((t) => t.ref)
  return {
    jurisdiction: c.jurisdiction, changeType: CHANGE_TYPE[c.kind] ?? 'OTHER', summary: c.title, detail: c.summary ?? '',
    reference: c.source.citation, edition: c.source.edition, publishedOn: c.publishedOn, effectiveFrom: c.effectiveFrom,
    originRef: r.handoffRef, component: r.action === 'UPDATE_RULE' ? rules[0] ?? '' : '',
  }
}
