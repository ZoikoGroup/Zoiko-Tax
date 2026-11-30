/**
 * How a resolved exception says who resolved it. Pure: no React, no I/O.
 *
 * A person's resolution says so. Any other actor is shown as an automated
 * resolution and nothing more: the screen makes no claim about what kind of
 * automation it was or what authority it had.
 */
export function resolverText(actor: string): string {
  return actor === 'HUMAN' ? 'by a person' : 'Automated resolution'
}
