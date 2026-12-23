/**
 * Two small readings for the "Why" part of the explanation card, kept apart from the rows so the rows
 * stay free of any conversion. Pure: no React, no I/O.
 *
 * Neither reads a number. A rate is moved two places in its own string; a place is named from the
 * names the screen already holds (a country, a US state, a Canadian province) and is otherwise the
 * engine's own code without its prefix. Nothing is invented.
 */
import { countryName, subdivisionName } from '../locations/places'

/**
 * A proportion as the engine stored it ("0.09") as a percentage ("9%"), by moving the decimal point
 * two places in the string. No floating point, no rounding: every digit of the stored string stays.
 * A string that is not a plain decimal is returned as it is, so nothing is ever guessed.
 */
export function ratePercent(rate: string): string {
  const m = /^(-?)(\d+)(?:\.(\d+))?$/.exec(rate.trim())
  if (m === null) return rate
  const sign = m[1] ?? ''
  const whole = m[2] ?? ''
  const fraction = (m[3] ?? '').padEnd(2, '0')
  const intPart = (whole + fraction.slice(0, 2)).replace(/^0+(?=\d)/, '')
  const fracPart = fraction.slice(2).replace(/0+$/, '')
  const digits = fracPart === '' ? intPart : `${intPart}.${fracPart}`
  return `${/^0(?:\.0*)?$/.test(digits) ? '' : sign}${digits}%`
}

export interface PlaceInWords {
  readonly value: string
  /** True when it is the engine's code, shown in the fixed-width face; false when it is a name. */
  readonly mono: boolean
}

const countryNameOf = (code: string): string | null => {
  try {
    const name = countryName(code)
    return name === '' || name === code ? null : name
  } catch {
    return null
  }
}

/**
 * A place of supply for a reader: the name the screen already holds for a country, a US state or a
 * Canadian province, and for anything else (a city, a county, a made-up territory) the engine's own
 * code without the "jurisdiction:" prefix, as stored.
 */
export function placeInWords(placeOfSupply: string): PlaceInWords {
  const code = placeOfSupply.replace(/^jurisdiction:/, '')
  const country = /^([a-z]{2})$/.exec(code)
  if (country !== null) {
    const name = countryNameOf((country[1] ?? '').toUpperCase())
    if (name !== null) return { value: name, mono: false }
  }
  const sub = /^(us|ca)-([a-z]{2})$/.exec(code)
  if (sub !== null) {
    const cc = (sub[1] ?? '').toUpperCase()
    const code2 = (sub[2] ?? '').toUpperCase()
    const name = subdivisionName(cc, code2)
    if (name !== code2) return { value: name, mono: false }
  }
  return { value: code, mono: true }
}
