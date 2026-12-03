/**
 * The Decided row's time. The service's value is shown by the shared instant
 * helper; a value that is missing, not text or not a time never throws.
 */
import { instant } from '../../dashboard/format'
import { AI_TIME_NOT_AVAILABLE } from './aiLabel'

const INSTANT_SHAPE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/

export function decidedTimeText(decidedAt: unknown): string {
  if (typeof decidedAt !== 'string' || !INSTANT_SHAPE.test(decidedAt) || Number.isNaN(Date.parse(decidedAt))) {
    return AI_TIME_NOT_AVAILABLE
  }
  return instant(decidedAt)
}
