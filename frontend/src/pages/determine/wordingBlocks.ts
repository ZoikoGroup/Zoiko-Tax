/**
 * How the AI wording of a decision is laid out on the screen. Pure: no React, no I/O.
 *
 * The service may answer in lines separated by a line break: a first line that starts with
 * "Summary:" and one line for each service family. Such an answer is drawn as a lead
 * paragraph and a list. A one-line answer (an older one) is drawn as one paragraph, as it always was.
 * Only the layout is decided here: no line is changed, reordered, merged or added, and empty lines
 * are dropped.
 */

export const SUMMARY_PREFIX = 'Summary:'

export type WordingBlock =
  | { readonly kind: 'lead'; readonly text: string }
  | { readonly kind: 'items'; readonly items: readonly string[] }

/** The lines of a wording, in order, without the empty ones. Each line is exactly as written. */
export const wordingLines = (text: string): readonly string[] => text.split(/\r\n|\r|\n/).filter((l) => l.trim() !== '')

/**
 * The blocks to draw, or `null` when the wording is one line and is drawn as a single paragraph.
 * A line starting with "Summary:" is a lead paragraph; every other line is a list item, and
 * consecutive items share one list.
 */
export function wordingBlocks(text: string): readonly WordingBlock[] | null {
  const lines = wordingLines(text)
  if (lines.length < 2) return null
  const blocks: WordingBlock[] = []
  let items: string[] = []
  const flush = () => {
    if (items.length > 0) blocks.push({ kind: 'items', items })
    items = []
  }
  for (const line of lines) {
    if (line.trimStart().startsWith(SUMMARY_PREFIX)) {
      flush()
      blocks.push({ kind: 'lead', text: line })
    } else {
      items.push(line)
    }
  }
  flush()
  return blocks
}
