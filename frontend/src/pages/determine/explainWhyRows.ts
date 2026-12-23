/**
 * The "Why" part of the explanation card: what the engine recorded about who bought, what kind of
 * supply it was, where it was placed, and for each rule how it was worked out, who bears it, the
 * reason the engine recorded for it, and the rule's own note and source. Pure: no React, no I/O.
 *
 * Every value is read from the stored decision and passed through as the engine wrote it
 * (ADR-0019 C1: the browser never parses, rounds, formats, converts or adds a fiscal amount). A
 * figure is never worked out here, and a cause is never guessed: a row exists only when the decision
 * holds what it says. A rate is shown as a percentage only by moving the decimal point in its own
 * string (explainPlainWords.ts). Nothing here comes from the AI's text.
 */
import type { S } from '@zoikotax/sdk'

import { isCreditNote, outcomeOf, serviceInWords } from './explainCardRows'
import { placeInWords, ratePercent } from './explainPlainWords'

export interface WhyFact {
  readonly label: string
  readonly value: string
  /** True for an identifier, shown in the fixed-width face. The rule note is also exactly as recorded, but is prose. */
  readonly mono: boolean
}

export interface WhyRule {
  /** Unique within the section: the item, the rule, its version and its place in the list. */
  readonly key: string
  readonly name: string
  readonly facts: readonly WhyFact[]
}

export interface WhyService {
  readonly key: string
  readonly service: string
  readonly facts: readonly WhyFact[]
  readonly rules: readonly WhyRule[]
}

const BUYER_WORDS: ReadonlyMap<string, string> = new Map([
  ['B2B', 'A business customer'],
  ['B2C', 'A consumer'],
  ['UNDETERMINED', 'Not determined'],
])

const SUPPLY_WORDS: ReadonlyMap<string, string> = new Map([
  ['DOMESTIC', 'Domestic'],
  ['CROSS_BORDER', 'Cross-border'],
])

/** A label of the engine's content in lower-case words: `DIPLOMATIC_MISSION` is "diplomatic mission". */
const plainLabel = (label: string): string => label.replace(/[_-]+/g, ' ').trim().toLowerCase()

const sentence = (text: string): string => {
  const plain = plainLabel(text)
  return plain === '' ? '' : plain.charAt(0).toUpperCase() + plain.slice(1)
}

/** True for a decimal string that is only zeros. Reads characters, never a number. */
const isZeroString = (value: string): boolean => /^-?0+(?:\.0+)?$/.test(value)
const isNegative = (value: string | undefined): boolean =>
  value !== undefined && value.startsWith('-') && !isZeroString(value)

const present = (value: string | undefined): value is string => value !== undefined && value.trim() !== ''

/** Who bears a rule, in plain words, from its treatment alone. */
export function bearerWords(treatment: string, credited: boolean): string {
  switch (treatment) {
    case 'CUSTOMER_CHARGE':
      return credited ? 'The customer: it is credited back on the credit note' : 'The customer: it is on the invoice'
    case 'PROVIDER_COST':
      return "The provider: it is not on the customer's document"
    case 'REVERSE_CHARGE':
      return 'The customer accounts for it (reverse charge)'
    case 'EXEMPT':
      return 'No one: it is exempt'
    default:
      return sentence(treatment) === '' ? '—' : sentence(treatment)
  }
}

/** How a rule was worked out, or nothing when the decision does not say. Never guessed. */
function workedOut(
  c: { rateKind?: string; rate?: string; base?: string; unit?: string },
  currency: string,
  credited: boolean,
): string | null {
  const { rateKind, rate, base, unit } = c
  if (!present(rate)) return null
  if (rateKind === 'AD_VALOREM') {
    if (!present(base)) return `A rate of ${ratePercent(rate)}`
    return `A rate of ${ratePercent(rate)} on a ${isNegative(base) ? 'credited ' : ''}base of ${base}`
  }
  if (rateKind === 'SPECIFIC' || rateKind === 'FLAT') {
    const per = present(unit) ? ` per ${plainLabel(unit)}` : ''
    return `A fixed charge of ${rate} ${currency}${per}${credited ? ', credited' : ''}`
  }
  return null
}

/**
 * What the engine recorded for a rule that charges nothing, or a reason it gave, in a plain sentence
 * of its own: only what was recorded, and never a cause the engine did not give.
 */
function outcomeSentence(
  c: {
    treatment: string
    legalReason?: string | undefined
    exemption?: { type?: string | undefined; assessed?: string | undefined } | undefined
  },
  currency: string,
): string | null {
  const outcome = outcomeOf(c)
  if (outcome === 'OUT_OF_SCOPE') return 'Not taxed: the engine recorded this as out of scope.'
  if (outcome === 'ZERO_RATED') return 'Zero rated: the engine recorded this as zero rated.'
  if (outcome === 'EXEMPT') {
    const { exemption } = c
    if (exemption === undefined) return 'Exempt: the engine recorded this as exempt.'
    const type = present(exemption.type) ? ` of type ${plainLabel(exemption.type)}` : ''
    const first = `Exempt: a certificate${type} applied.`
    return present(exemption.assessed)
      ? `${first} Without it the charge would have been ${exemption.assessed} ${currency}.`
      : first
  }
  return present(c.legalReason) ? `Recorded by the engine as ${plainLabel(c.legalReason)}.` : null
}

/** One block per service line of the decision, each with its rules. Services and rules the decision holds nothing on are left out. */
export function whyOf(document: S<'DocumentDetermination'>): readonly WhyService[] {
  const credited = isCreditNote(document)
  const out: WhyService[] = []
  document.items.forEach((item, i) => {
    const facts: WhyFact[] = []
    // Typed wide on purpose: a decision that omits a field must not print "undefined".
    const role: string | undefined = item.customerRole
    const supply: string | undefined = item.supply
    const place: string | undefined = item.placeOfSupply
    if (present(role)) facts.push({ label: 'Who bought', value: BUYER_WORDS.get(role) ?? sentence(role), mono: false })
    if (present(supply)) facts.push({ label: 'Supply', value: SUPPLY_WORDS.get(supply) ?? sentence(supply), mono: false })
    if (present(place)) {
      const where = placeInWords(place)
      facts.push({ label: 'Place of supply', value: where.value, mono: where.mono })
    }

    const rules: WhyRule[] = (item.components ?? []).map((c, j) => {
      const name: string | undefined = c.name
      const citation: string | undefined = c.citation
      const source: string | undefined = c.source
      const rows: WhyFact[] = []
      const legalReason: string | undefined = c.legalReason
      const kind = { treatment: c.treatment, legalReason, exemption: c.exemption }
      const outcome = outcomeOf(kind)
      // A rule recorded as out of scope has no rate or base worth showing, and a rule that charges
      // nothing has no one who bears it.
      const how = outcome === 'OUT_OF_SCOPE' ? null : workedOut(c, document.currency, credited)
      if (how !== null) rows.push({ label: 'How it was worked out', value: how, mono: false })
      if (outcome === null) rows.push({ label: 'Who bears it', value: bearerWords(c.treatment, credited), mono: false })
      const result = outcomeSentence(kind, document.currency)
      if (result !== null) rows.push({ label: 'Outcome', value: result, mono: false })
      if (present(citation)) rows.push({ label: 'Rule note', value: citation, mono: false })
      if (present(source)) rows.push({ label: 'Source', value: source, mono: true })
      return {
        key: `${i}|${item.key}|${c.id}|${c.version}|${j}`,
        name: present(name) ? name : c.id,
        facts: rows,
      }
    })
    if (facts.length === 0 && rules.length === 0) return
    out.push({ key: `${i}|${item.key}`, service: serviceInWords(item.service), facts, rules })
  })
  return out
}
