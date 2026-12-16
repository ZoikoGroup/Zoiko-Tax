/**
 * The rules a decision applied, read from the components already on the screen:
 * the rule id, the date its rate version took effect, and the treatment. Pure: no
 * React, no I/O. A rule that applied to several lines is listed once.
 */
import type { S } from '@zoikotax/sdk'

export interface RuleRow {
  readonly id: string
  readonly version: string
  readonly treatment: string
}

export function rulesApplied(document: S<'DocumentDetermination'>): readonly RuleRow[] {
  const seen = new Set<string>()
  const rows: RuleRow[] = []
  for (const item of document.items) {
    for (const c of item.components ?? []) {
      const key = `${c.id}\u0000${c.version}\u0000${c.treatment}`
      if (seen.has(key)) continue
      seen.add(key)
      rows.push({ id: c.id, version: c.version, treatment: c.treatment.replaceAll('_', ' ').toLowerCase() })
    }
  }
  return rows
}
