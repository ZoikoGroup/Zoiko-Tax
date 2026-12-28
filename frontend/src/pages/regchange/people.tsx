import { Id } from '../../ui/kit'

// Who did what, by name. Histories record a user id; an approver needs to see
// that the person who recommended and the person who reviewed are two people.

/** The names shown for user ids. An id that is not in it is shown as an id. */
export type Names = ReadonlyMap<string, string>

interface Person {
  readonly id: string
  readonly displayName: string
  readonly email: string
}

/** Roles that may read the tenant's users (GET /v1/admin/users). */
export const MAY_READ_NAMES = ['ADMIN', 'ANALYST', 'AUDITOR'] as const

/** Names by user id. Two people with one name are told apart by their email. */
export function namesOf(people: readonly Person[]): Names {
  const byId = new Map(people.filter((p) => p.displayName.trim() !== '').map((p) => [p.id, p]))
  const same = (p: Person) => [...byId.values()].filter((o) => o.displayName.trim() === p.displayName.trim()).length > 1
  return new Map([...byId.values()].map((p) => [p.id, same(p) ? `${p.displayName.trim()} (${p.email})` : p.displayName.trim()]))
}

/** Who made a check: a person by name, or the system itself. */
export const By = ({ bySystem, id, names }: { bySystem: boolean; id: string | undefined; names: Names }) =>
  bySystem ? <span className="ztax-status ztax-status--neutral" title="The system made this check itself, on its schedule.">System</span>
    : id === undefined ? <>Not recorded</> : <Who id={id} names={names} />

export const Who = ({ id, names }: { id: string; names: Names }) => {
  const name = names.get(id)
  return name === undefined ? <Id value={id} /> : <span title={id}>{name}</span>
}
