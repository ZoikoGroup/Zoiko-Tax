/**
 * What the "Explain the rules (AI)" card shows from the engine's stored decision: the figure tiles and
 * one table row per rule. Pure: no React, no I/O. Every figure is the string the decision holds, passed
 * through untouched (ADR-0019 C1: the browser never parses, rounds, formats, converts or adds a fiscal
 * amount), and nothing here is read from the AI's text.
 */
import type { S } from '@zoikotax/sdk'

import { breakdownOf, serviceWords } from './breakdownRows'

export interface FigureTile {
  readonly label: string
  /** Exactly as the decision's string. */
  readonly value: string
  /** The currency, said only where the figure is money the customer sees (the total). */
  readonly currency: string | null
}

export interface RuleLine {
  /** Unique within the table: the item, the rule, its version and its place in the list. */
  readonly key: string
  readonly service: string
  /** The rule's name as the decision holds it; the id when it has none. */
  readonly name: string
  readonly id: string
  /** How the rule was treated, in plain words. */
  readonly treated: string
  /** Exactly as the decision's string. */
  readonly amount: string
  readonly currency: string
}

const TILE_LABELS: ReadonlyMap<string, string> = new Map([
  ['Net', 'Net'],
  ['Customer tax', 'Customer tax'],
  ['Customer total', 'Total'],
  ['Provider accrual', 'Provider cost'],
  ['Reverse charge', 'Reverse charge'],
])

const TREATED_WORDS: ReadonlyMap<string, string> = new Map([
  ['CUSTOMER_CHARGE', 'Charged to the customer'],
  ['PROVIDER_COST', 'A cost to the provider'],
  ['REVERSE_CHARGE', 'Reverse charge: the customer accounts for it'],
  ['EXEMPT', 'Exempt'],
])

/** The same words on a credit note, where the amounts are credited back. */
const CREDITED_WORDS: ReadonlyMap<string, string> = new Map([
  ['CUSTOMER_CHARGE', 'Credited to the customer'],
  ['PROVIDER_COST', 'Credited: a cost to the provider'],
  ['REVERSE_CHARGE', 'Credited reverse charge: the customer accounts for it'],
])

/** True for a decimal string that is only zeros. Reads characters, never a number. */
const isZeroString = (value: string): boolean => /^-?0+(?:\.0+)?$/.test(value)
const isNegative = (value: string | undefined): boolean =>
  value !== undefined && value.startsWith('-') && !isZeroString(value)

/**
 * True when the decision is a credit note: an invoice carries no negative amount, so any line, rule
 * amount or base that is below zero says so. Reads the sign character of the stored string only.
 */
export function isCreditNote(document: S<'DocumentDetermination'>): boolean {
  return document.items.some((item) =>
    isNegative(item.amount) || (item.components ?? []).some((c) => {
      const base: string | undefined = c.base
      return isNegative(c.amount) || isNegative(base)
    }))
}

/** A treatment in plain words; a code with no word is shown as lower-case words, never as the raw code. */
export const treatedWords = (treatment: string, credited = false): string => {
  const known = (credited ? CREDITED_WORDS.get(treatment) : undefined) ?? TREATED_WORDS.get(treatment)
  if (known !== undefined) return known
  const plain = treatment.replaceAll('_', ' ').toLowerCase()
  return plain === '' ? '—' : plain.charAt(0).toUpperCase() + plain.slice(1)
}

export type Outcome = 'OUT_OF_SCOPE' | 'ZERO_RATED' | 'EXEMPT'

/**
 * Where the engine recorded that a rule on the customer's document charges nothing: out of scope,
 * zero rated or exempt on a rule that would otherwise be a customer charge or already is exempt.
 * A cost to the provider or a reverse charge stays what it is, whatever the legal reason recorded
 * on it: the AI's own wording keeps a provider cost a provider cost, and the table agrees. Nothing
 * when the decision records none of these. Reads the recorded words only.
 */
export function outcomeOf(c: { treatment: string; legalReason?: string | undefined; exemption?: unknown }): Outcome | null {
  if (c.treatment !== 'CUSTOMER_CHARGE' && c.treatment !== 'EXEMPT') return null
  const reason = c.legalReason
  if (reason === 'OUT_OF_SCOPE') return 'OUT_OF_SCOPE'
  if (reason === 'ZERO_RATED') return 'ZERO_RATED'
  if (reason === 'EXEMPT' || c.treatment === 'EXEMPT' || c.exemption !== undefined) return 'EXEMPT'
  return null
}

const OUTCOME_WORDS: ReadonlyMap<Outcome, string> = new Map([
  ['OUT_OF_SCOPE', 'Not taxed (out of scope)'],
  ['ZERO_RATED', 'Zero rated'],
  ['EXEMPT', 'Exempt'],
])

/** A service in plain words, where a code with no word of its own is shown as words, not as the code. */
export const serviceInWords = (service: string | undefined): string => {
  const known = serviceWords(service)
  if (service === undefined || known !== service) return known
  const plain = service.replaceAll('_', ' ').toLowerCase()
  return plain === '' ? '—' : plain.charAt(0).toUpperCase() + plain.slice(1)
}

/**
 * The tiles, in a fixed order: net, customer tax, total, provider cost, and the reverse charge only when
 * the decision has one. None when the decision holds no totals.
 */
export function figureTiles(document: S<'DocumentDetermination'>): readonly FigureTile[] {
  return breakdownOf(document).totals.map((t) => ({
    label: TILE_LABELS.get(t.label) ?? t.label,
    value: t.value,
    currency: t.label === 'Customer total' ? document.currency : null,
  }))
}

/** One line per rule, every rule of every item, in the order the decision holds them. */
export function ruleLines(document: S<'DocumentDetermination'>): readonly RuleLine[] {
  const lines: RuleLine[] = []
  const credited = isCreditNote(document)
  document.items.forEach((item, i) => {
    ;(item.components ?? []).forEach((c, j) => {
      // Typed wide on purpose: a decision that omits the name must not print "undefined".
      const name: string | undefined = c.name
      const legalReason: string | undefined = c.legalReason
      const outcome = outcomeOf({ treatment: c.treatment, legalReason, exemption: c.exemption })
      lines.push({
        key: `${i}|${item.key}|${c.id}|${c.version}|${j}`,
        service: serviceWords(item.service),
        name: name === undefined || name.trim() === '' ? c.id : name,
        id: c.id,
        treated: (outcome === null ? undefined : OUTCOME_WORDS.get(outcome)) ?? treatedWords(c.treatment, credited),
        amount: c.amount,
        currency: document.currency,
      })
    })
  })
  return lines
}
