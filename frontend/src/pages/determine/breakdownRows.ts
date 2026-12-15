/**
 * The exact breakdown of a saved decision: one row per tax component, and the document totals.
 * Pure: no React, no I/O. Every figure is the string the decision holds, passed through untouched
 * (ADR-0019 C1: the browser never parses, rounds, formats, converts or adds a fiscal amount).
 * The words around the figures are looked up; a code with no plain word is shown as it is.
 */
import type { S } from '@zoikotax/sdk'

export interface BreakdownRow {
  /** Unique within the table: the item, the rule, its version and its place in the list. */
  readonly key: string
  readonly service: string
  readonly rule: string
  readonly effective: string
  readonly payer: string
  /** The component's amount, exactly as the decision's string. */
  readonly amount: string
  readonly currency: string
}

export interface BreakdownTotal {
  readonly label: string
  /** Exactly as the decision's string. */
  readonly value: string
}

export interface Breakdown {
  readonly rows: readonly BreakdownRow[]
  readonly totals: readonly BreakdownTotal[]
  readonly currency: string
}

const SERVICE_WORDS: ReadonlyMap<string, string> = new Map([
  ['MOBILE_VOICE', 'Voice'],
  ['MOBILE_DATA', 'Data'],
  ['EQUIPMENT_SALE', 'Device sale'],
])

const PAYER_WORDS: ReadonlyMap<string, string> = new Map([
  ['CUSTOMER_CHARGE', 'Customer'],
  ['PROVIDER_COST', 'Provider (not charged to the customer)'],
])

/** A service shown in plain words, or as the code it is when no word is known; none given is a dash. */
export const serviceWords = (service: string | undefined): string =>
  service === undefined ? '—' : (SERVICE_WORDS.get(service) ?? service)

/** Who bears a component, in plain words, or the treatment as it is when no word is known. */
export const payerWords = (treatment: string): string => PAYER_WORDS.get(treatment) ?? treatment

/** True for a decimal string that is only zeros (`0.00`, `0`, `-0.0`). Reads characters, never a number. */
const isZeroString = (value: string): boolean => /^-?0+(?:\.0+)?$/.test(value)

export function breakdownOf(document: S<'DocumentDetermination'>): Breakdown {
  const rows: BreakdownRow[] = []
  document.items.forEach((item, i) => {
    ;(item.components ?? []).forEach((c, j) => {
      rows.push({
        key: `${i}|${item.key}|${c.id}|${c.version}|${j}`,
        service: serviceWords(item.service),
        rule: c.id,
        effective: c.version,
        payer: payerWords(c.treatment),
        amount: c.amount,
        currency: document.currency,
      })
    })
  })

  const t = document.totals
  // Typed wide on purpose: a decision that omits the field must not print "undefined".
  const reverse: string | undefined = t?.reverseCharge
  const totals: BreakdownTotal[] = t === undefined ? [] : [
    { label: 'Net', value: t.net },
    { label: 'Customer tax', value: t.customerTax },
    { label: 'Customer total', value: t.customerTotal },
    { label: 'Provider accrual', value: t.providerAccrual },
    ...(reverse === undefined || isZeroString(reverse) ? [] : [{ label: 'Reverse charge', value: reverse }]),
  ]
  return { rows, totals, currency: document.currency }
}
