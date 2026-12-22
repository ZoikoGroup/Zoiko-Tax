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

/** A treatment in plain words; a code with no word is shown as lower-case words, never as the raw code. */
export const treatedWords = (treatment: string): string => {
  const known = TREATED_WORDS.get(treatment)
  if (known !== undefined) return known
  const plain = treatment.replaceAll('_', ' ').toLowerCase()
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
  document.items.forEach((item, i) => {
    ;(item.components ?? []).forEach((c, j) => {
      // Typed wide on purpose: a decision that omits the name must not print "undefined".
      const name: string | undefined = c.name
      lines.push({
        key: `${i}|${item.key}|${c.id}|${c.version}|${j}`,
        service: serviceWords(item.service),
        name: name === undefined || name.trim() === '' ? c.id : name,
        id: c.id,
        treated: treatedWords(c.treatment),
        amount: c.amount,
        currency: document.currency,
      })
    })
  })
  return lines
}
