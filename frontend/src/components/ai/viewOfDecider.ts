/**
 * Who decided, in words, for a decision this screen has just saved. Pure: no
 * React, no I/O.
 *
 * It uses only what the signed-in session already holds: the display name, or
 * failing that the email address. It never shows a user id, and it never
 * names the AI as the decider: the decision-maker is a person. When the session
 * holds no usable name it says "you", because the saved decision belongs to the
 * person who is signed in, and a guess at a name would be worse.
 */
import { AI_DECIDED_BY_OTHER } from './aiLabel'

export interface DecidingPerson {
  readonly id?: unknown
  readonly displayName?: unknown
  readonly email?: unknown
}

// A name that is really an identifier, or that names the AI, is not a name for a person.
const ID_SHAPE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const AI_NAME = /^(?:the\s+)?(?:ai|a\.i\.|artificial intelligence)(?:\s+(?:assistant|model|system))?$/i

function usableName(value: unknown, id: unknown): string | null {
  if (typeof value !== 'string') return null
  const name = value.trim()
  if (name === '' || ID_SHAPE.test(name) || AI_NAME.test(name)) return null
  if (typeof id === 'string' && name === id) return null
  return name
}

/**
 * "Decided by <name>", or "Decided by you". Null when the saved record names a
 * different person than the one signed in: then this screen does not know who
 * decided and says nothing, rather than saying "you".
 */
export function decidedByText(signedIn: DecidingPerson | null | undefined, reviewerUserId?: unknown): string | null {
  if (typeof reviewerUserId === 'string' && reviewerUserId !== '' && typeof signedIn?.id === 'string' && signedIn.id !== reviewerUserId) {
    return null
  }
  const name = usableName(signedIn?.displayName, signedIn?.id) ?? usableName(signedIn?.email, signedIn?.id)
  return `Decided by ${name ?? 'you'}`
}

/**
 * Who decided, for a decision that was read back after a 409 and not saved on
 * this screen. It names the signed-in person only when that person has an id and
 * it is the record's reviewer; in every other case it says another person did.
 */
export function earlierDeciderText(signedIn: DecidingPerson | null | undefined, reviewerUserId?: unknown): string {
  const mine = typeof signedIn?.id === 'string' && signedIn.id !== ''
    && typeof reviewerUserId === 'string' && reviewerUserId === signedIn.id
  return mine ? decidedByText(signedIn, reviewerUserId) ?? AI_DECIDED_BY_OTHER : AI_DECIDED_BY_OTHER
}
