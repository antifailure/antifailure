// Every statement SCIM runs.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// One unscoped read: the bearer token lookup, which determines the tenant and
// therefore cannot be scoped by it. It declares the hash it is presenting and
// the policy in migration 0013 returns that row alone, exactly as engine tokens
// have done since migration 0004. Everything else here runs inside the
// organization that lookup named.
//
// Two decisions in this file are security decisions rather than modelling ones
// and both are worth arguing for.
//
// DEACTIVATION REMOVES THE MEMBERSHIP. `active: false` from a directory means
// this person no longer works here, and the only honest implementation of that
// is that the row granting them access stops existing. The alternative, a flag
// somewhere that every read path must remember to check, is the shape of bug
// this repository has shipped repeatedly: the flag is set, the button says
// deactivated, and one query that forgot the check still returns their data.
// Their sessions are revoked in the same transaction, so the change takes
// effect on their next request rather than at the end of whatever session they
// are holding. The cost is that a role set by hand here is not remembered
// across a deactivate and reactivate cycle, which is a real annoyance and the
// right trade against a departed employee keeping access.
//
// A GROUP MEMBERSHIP IS KEPT WHEN THE USER DOES NOT EXIST YET. Okta and Entra
// ID both send group membership naming users they have not created, and an
// implementation that resolves the reference at write time either drops the
// member silently or rejects the request. Both leave the group permanently
// missing somebody. The reference is stored as it arrived and resolved when the
// user turns up, which is what makes the "membership before user" ordering work
// rather than being a known limitation.

import { randomUUID } from 'node:crypto'
import { sql, type Db, type Pool } from '@antifailure/db'
import { appendAudit } from '@antifailure/db'
import type { Filter } from './filter.ts'
import { FilterRefused } from './filter.ts'
import { ScimError, type GroupMemberRecord, type GroupRecord, type UserRecord } from './scim.ts'

export interface Caller {
  orgId: string
  tokenId: string
}

// ---------------------------------------------------------------------------
// Authentication
// ---------------------------------------------------------------------------

/**
 * The organization a bearer token belongs to.
 *
 * Unscoped, because deciding which organization is what it does. The caller
 * declares the hash, the policy returns that row, and a hash the caller
 * invented returns nothing.
 */
export async function authenticate(
  pool: Pool,
  tokenHash: Buffer,
  now: Date,
): Promise<Caller | null> {
  const rows = await pool.withoutTenant(
    async (db) =>
      db.execute<{ id: string; org_id: string; revoked_at: Date | null; expires_at: Date | null }>(
        sql`SELECT id, org_id, revoked_at, expires_at FROM scim_tokens`,
      ),
    { scimTokenHash: tokenHash },
  )
  const row = rows[0]
  if (!row) return null
  if (row.revoked_at) return null
  if (row.expires_at && new Date(row.expires_at).getTime() <= now.getTime()) return null

  // Written on the request that used it, which is what makes a token nobody
  // has used visible in the dashboard. Best effort: a failure here must not
  // fail the provisioning request it is decorating.
  await pool
    .withoutTenant(
      async (db) => {
        await db.execute(
          sql`UPDATE scim_tokens SET last_used_at = ${now.toISOString()} WHERE id = ${row.id}`,
        )
      },
      { scimTokenHash: tokenHash },
    )
    .catch(() => {})

  return { orgId: row.org_id, tokenId: row.id }
}

// ---------------------------------------------------------------------------
// Filters
// ---------------------------------------------------------------------------

/**
 * The attributes a filter may name, per resource type.
 *
 * A closed set, and this is the whole of the injection defence: the parser
 * produced an abstract syntax tree, and this maps a known attribute name to a
 * known column. An attribute not in this map is refused. No string from the
 * request reaches the query as anything but a bound parameter.
 */
const USER_COLUMNS: Record<string, string> = {
  id: 'id',
  externalid: 'external_id',
  username: 'user_name',
  active: 'active',
  displayname: 'display_name',
  'emails.value': 'user_name',
  emails: 'user_name',
  'name.givenname': 'given_name',
  'name.familyname': 'family_name',
}

const GROUP_COLUMNS: Record<string, string> = {
  id: 'id',
  externalid: 'external_id',
  displayname: 'display_name',
}

/* eslint-disable @typescript-eslint/no-explicit-any */
type Sql = ReturnType<typeof sql>

function condition(filter: Filter, columns: Record<string, string>): Sql {
  switch (filter.kind) {
    case 'and':
      return sql`(${condition(filter.left, columns)} AND ${condition(filter.right, columns)})`
    case 'or':
      return sql`(${condition(filter.left, columns)} OR ${condition(filter.right, columns)})`
    case 'not':
      // NOT over a NULL is NULL, which is not true, so a row where the
      // attribute is absent does not come back from a negation. That is the
      // SCIM meaning too, and writing it out avoids the classic surprise where
      // "not (externalId eq x)" silently omits everyone without an externalId.
      return sql`(NOT COALESCE(${condition(filter.inner, columns)}, false))`
    case 'present': {
      const column = columnFor(filter.attribute, columns)
      return sql`${sql.raw(column)} IS NOT NULL`
    }
    case 'compare': {
      const column = columnFor(filter.attribute, columns)
      const value = filter.value
      // Compared as text for the string operators, so that a filter on a
      // boolean or a uuid column does not fail on a type mismatch.
      const asText = sql`${sql.raw(column)}::text`
      // userName is not case exact, and the store holds it trimmed and in lower
      // case under a CHECK constraint. So the value is folded here the way a
      // create or an update folds it, rather than the column: the comparison
      // stays the plain equality the unique index answers, and a directory that
      // holds Ada@Example.Test finds the ada@example.test it provisioned. Every
      // other attribute is compared exactly, as before.
      const exact = column === 'user_name' ? String(value).trim().toLowerCase() : String(value)
      switch (filter.operator) {
        case 'eq':
          return value === null ? sql`${sql.raw(column)} IS NULL` : sql`${asText} = ${exact}`
        case 'ne':
          return value === null
            ? sql`${sql.raw(column)} IS NOT NULL`
            : sql`${asText} IS DISTINCT FROM ${exact}`
        // Case-insensitively, because SCIM says these operators are, and
        // because a directory that sends Ada@Example.Test and a store that
        // holds ada@example.test must still match.
        case 'co':
          return sql`${asText} ILIKE ${'%' + like(String(value)) + '%'}`
        case 'sw':
          return sql`${asText} ILIKE ${like(String(value)) + '%'}`
        case 'ew':
          return sql`${asText} ILIKE ${'%' + like(String(value))}`
        case 'gt':
          return sql`${asText} > ${String(value)}`
        case 'ge':
          return sql`${asText} >= ${String(value)}`
        case 'lt':
          return sql`${asText} < ${String(value)}`
        case 'le':
          return sql`${asText} <= ${String(value)}`
      }
    }
  }
}
/* eslint-enable @typescript-eslint/no-explicit-any */

function columnFor(attribute: string, columns: Record<string, string>): string {
  const column = columns[attribute.toLowerCase()]
  if (!column) {
    throw new FilterRefused(
      `This implementation cannot filter on "${attribute}". Filterable attributes are: ` +
        `${Object.keys(columns).sort().join(', ')}.`,
    )
  }
  return column
}

/** Escapes the wildcards in a LIKE pattern, so a filter cannot smuggle one. */
function like(value: string): string {
  return value.replace(/([\\%_])/g, '\\$1')
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

/* eslint-disable @typescript-eslint/no-explicit-any */
function toUser(row: Record<string, any>): UserRecord {
  return {
    id: row.id,
    externalId: row.external_id ?? null,
    userName: row.user_name,
    active: row.active,
    givenName: row.given_name ?? null,
    familyName: row.family_name ?? null,
    displayName: row.display_name ?? null,
    version: Number(row.version),
    createdAt: asDate(row.created_at),
    updatedAt: asDate(row.updated_at),
  }
}
/* eslint-enable @typescript-eslint/no-explicit-any */

const USER_SELECT = sql`
  id, external_id, user_name, active, given_name, family_name, display_name,
  version, created_at, updated_at`

export async function listUsers(
  pool: Pool,
  caller: Caller,
  input: { filter: Filter | null; startIndex: number; count: number },
): Promise<{ users: UserRecord[]; total: number }> {
  const where = input.filter ? condition(input.filter, USER_COLUMNS) : sql`true`
  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const total = await db.execute<{ n: string }>(
      sql`SELECT count(*) AS n FROM scim_resources WHERE ${where}`,
    )
    const rows = await db.execute<Record<string, unknown>>(sql`
      SELECT ${USER_SELECT} FROM scim_resources WHERE ${where}
      ORDER BY created_at, id LIMIT ${input.count} OFFSET ${input.startIndex - 1}`)
    return { users: rows.map(toUser), total: Number(total[0]?.n ?? 0) }
  })
}

export async function getUser(
  pool: Pool,
  caller: Caller,
  id: string,
): Promise<UserRecord | null> {
  if (!isUuid(id)) return null
  const rows = await pool.withTenant({ orgId: caller.orgId }, async (db) =>
    db.execute<Record<string, unknown>>(
      sql`SELECT ${USER_SELECT} FROM scim_resources WHERE id = ${id}`,
    ),
  )
  return rows[0] ? toUser(rows[0]) : null
}

export interface UserInput {
  userName: string
  externalId?: string | null
  active?: boolean
  givenName?: string | null
  familyName?: string | null
  displayName?: string | null
}

export async function createUser(
  pool: Pool,
  caller: Caller,
  input: UserInput,
  now: Date,
  defaultRole: string,
  seats: number | null,
): Promise<UserRecord> {
  const userName = input.userName.trim().toLowerCase()
  requireAddress(userName)
  const active = input.active ?? true

  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    await writeDirectory(db, caller.orgId)
    const externalId = identifier(input.externalId)
    const userId = await upsertLocalUser(db, caller.orgId, userName, { ...input, externalId }, now)

    const created = await db.execute<Record<string, unknown>>(sql`
      INSERT INTO scim_resources
        (org_id, user_id, external_id, person_ref, user_name, active, given_name, family_name, display_name,
         created_at, updated_at)
      VALUES (${caller.orgId}, ${userId}, ${externalId}, ${externalId}, ${userName}, ${active},
              ${input.givenName ?? null}, ${input.familyName ?? null}, ${input.displayName ?? null},
              ${now.toISOString()}, ${now.toISOString()})
      RETURNING ${USER_SELECT}`)

    const resource = toUser(created[0]!)

    // The seat check, before the membership and not after it, so a refusal
    // leaves the directory's view and ours agreeing that this person was not
    // added. An inactive resource takes no seat: it is a profile the directory
    // owns and not somebody who can sign in.
    if (active) {
      await refuseWithoutASeat(db, caller.orgId, seats, userName)
      await grantMembership(db, caller.orgId, userId, defaultRole, now)
    } else {
      await revokePerson(db, caller.orgId, { id: resource.id, userId, name: userName }, now)
    }

    // The ordering this exists for. A group that named this person before they
    // existed now has a member to point at.
    await resolvePending(db, caller.orgId, resource.id, userName, externalId)

    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: 'scim.user.created',
      targetType: 'user',
      targetId: resource.id,
      origin: 'scim',
      detail: { userName, active, domainVerified: await proves(db, caller.orgId, userName) },
      occurredAt: now,
    })

    return resource
  })
}

/** A provider that has no identifier for somebody can send an empty one. */
function identifier(value: string | null | undefined): string | null {
  return value != null && /\S/.test(value) ? value : null
}

/** Refuses a userName that is not an address, wherever one comes from. */
function requireAddress(userName: string): void {
  if (userName.includes('@')) return
  throw new ScimError(
    400,
    'userName must be an email address: it is what links this account to a person signing in.',
    'invalidValue',
  )
}

export interface UserUpdate extends Partial<UserInput> {}

export async function updateUser(
  pool: Pool,
  caller: Caller,
  id: string,
  update: UserUpdate,
  now: Date,
  defaultRole: string,
  seats: number | null,
): Promise<UserRecord> {
  if (!isUuid(id)) throw new ScimError(404, 'No such user.')

  return recordingRefusal(pool, caller, id, now, () => pool.withTenant({ orgId: caller.orgId }, async (db) => {
    await writeDirectory(db, caller.orgId)
    const existing = await db.execute<Record<string, unknown>>(sql`
      SELECT ${USER_SELECT}, user_id, person_ref, shared_user_id, earlier_accounts
      FROM scim_resources WHERE id = ${id}`)
    const before = existing[0]
    if (!before) throw new ScimError(404, 'No such user.')

    const wasActive = before.active as boolean
    const active = update.active ?? wasActive
    const externalId = update.externalId === undefined
      ? identifier(before.external_id as string | null) : identifier(update.externalId)
    const userName = update.userName?.trim().toLowerCase() ?? (before.user_name as string)
    const linked = (before.user_id as string | null) ?? null
    // An entry of somebody who left can come back for somebody else: a provider
    // looks an address up first and reuses the entry it finds. When it becomes
    // active, its identifier has to be the one last known for this entry. Another
    // one, a first one or none where one was known does not show that it is the
    // same person, and they get an account of their own. Another one is enough
    // while the entry is still inactive.
    //
    // An entry that never had one says nothing either way. It is a new account
    // when that person can sign in, because the domain is verified, and when the
    // earlier account also opens another organization. Without a verified domain a
    // new account has no way in, so somebody who returns there keeps the old one.
    const known = (before.person_ref as string | null) ?? null
    const starts = active && !wasActive
    const nameless = starts && linked !== null && externalId === null && known === null
      && ((await proves(db, caller.orgId, userName)) || (await isElsewhere(db, caller.orgId, linked)))
    const replaced = nameless || (!wasActive && externalId !== known && (active || externalId !== null))
    const localUserId = replaced ? null : linked
    // For the audit log. An administrator has to be able to see why somebody's
    // role and history are on another account.
    const earlierAccountLeft = !linked || !replaced ? null
      : nameless ? 'the entry never had an externalId'
      : externalId === null ? 'the entry came back without its externalId'
      : known === null ? 'the entry had no externalId before' : 'the entry came back with another externalId'
    // The person before them was deactivated. If their account got back in some
    // other way, it goes now. So do the terminals and assistants it signed in,
    // which would work again if the account ever became a member again.
    if (linked && replaced) {
      await revokePerson(db, caller.orgId, { id, userId: linked, name: null }, now)
      await revokeTokens(db, caller.orgId, linked, now)
    }
    const earlier = [...(before.earlier_accounts as string[])]
    // Whoever else signs in here with the address this person is leaving is the
    // same person. Afterwards the address can belong to somebody new, so they are
    // noted by id until this person is deactivated.
    if (wasActive && userName !== before.user_name) {
      const same = await freeMembersAt(db, caller.orgId, before.user_name as string, { id, userId: linked })
      earlier.push(...same.map((member) => member.id))
    }

    // The rule a create is held to, on the other way a userName arrives, so the
    // account's address stays one a sign-in can be matched to.
    if (userName !== before.user_name) requireAddress(userName)
    if (localUserId && (userName !== before.user_name || starts)) {
      await refuseTakenName(db, caller.orgId, userName, { id, userId: localUserId })
    }

    const updated = await db.execute<Record<string, unknown>>(sql`
      UPDATE scim_resources SET
        user_id = ${localUserId},
        user_name = ${userName},
        external_id = ${externalId},
        person_ref = ${starts ? externalId : (externalId ?? known)},
        earlier_accounts = ${sql.param([...new Set(earlier)])}::uuid[],
        active = ${active},
        given_name = ${update.givenName === undefined ? (before.given_name ?? null) : update.givenName},
        family_name = ${update.familyName === undefined ? (before.family_name ?? null) : update.familyName},
        display_name = ${update.displayName === undefined ? (before.display_name ?? null) : update.displayName},
        removal_refused_at = CASE WHEN ${update.active === true} THEN NULL ELSE removal_refused_at END,
        version = version + 1,
        updated_at = ${now.toISOString()}
      WHERE id = ${id}
      RETURNING ${USER_SELECT}`)

    // COALESCE below rather than an overwrite: a PATCH that says nothing about
    // the name must not blank one. The directory owns this profile, and owning it
    // does not mean clearing every field it did not mention.
    const profile = {
      displayName: update.displayName ?? (before.display_name as string | null),
      givenName: update.givenName ?? (before.given_name as string | null),
      familyName: update.familyName ?? (before.family_name as string | null),
    }
    let account: 'changed' | 'kept' | 'new' | 'none' = 'none'
    let address: 'changed' | 'kept' | undefined

    if (localUserId) {
      if (starts) {
        // Reactivation adds a member, so it is an addition the seat limit is
        // about. A directory that deactivates somebody and reactivates them
        // after the seats filled up must be refused here, or the limit is one
        // PATCH away from meaning nothing.
        await refuseWithoutASeat(db, caller.orgId, seats, userName)
        await grantMembership(db, caller.orgId, localUserId, defaultRole, now)
      }
      // The account may belong to more than this organization. Which one made it,
      // and that it is nowhere else, is decided here and again by the policy on
      // users in migration 0058; the two domains here and again by its trigger.
      const written = await db.execute<{ email: string }>(sql`
        UPDATE users SET email = CASE
                           WHEN organization_proves_address(${caller.orgId}::uuid, email)
                            AND organization_proves_address(${caller.orgId}::uuid, ${userName})
                           THEN ${userName} ELSE email END,
                         name = COALESCE(${displayNameFor(profile)}, name),
                         updated_at = ${now.toISOString()}
        WHERE id = ${localUserId} AND identity_source <> 'github'
          AND provisioned_by = ${caller.orgId}::uuid
          AND NOT account_is_elsewhere(id, ${caller.orgId}::uuid)
        RETURNING email`)
      account = written[0] ? 'changed' : 'kept'
      if (userName !== before.user_name) address = written[0]?.email === userName ? 'changed' : 'kept'
    } else if (active) {
      // An entry with no account: the person before them had it, or it was closed.
      const userId = await upsertLocalUser(db, caller.orgId, userName, { ...profile, userName, externalId }, now)
      await db.execute(sql`UPDATE scim_resources SET user_id = ${userId} WHERE id = ${id}`)
      if (!(await isMember(db, caller.orgId, userId))) await refuseWithoutASeat(db, caller.orgId, seats, userName)
      await grantMembership(db, caller.orgId, userId, defaultRole, now)
      account = 'new'
    }

    // The deprovisioning path, and the reason it is a delete and not a flag.
    //
    // Revoked whenever the directory says inactive, NOT only on the
    // active-to-inactive transition. Guarding on the transition made a repeat
    // deactivation a silent no-op, and access can be regained BETWEEN two
    // deactivations by any path that grants a membership. Microsoft Entra
    // will not rescue us from that: once it has soft-deleted somebody it
    // answers the next deprovision with `RedundantSoftDelete` and skips
    // entirely, so the one call that would have cleaned up never arrives.
    // Revoking unconditionally is idempotent and costs one statement.
    //
    // Also for an entry without an account: somebody can be here under its
    // address all the same.
    if (!active) {
      await revokePerson(db, caller.orgId, {
        id, userId: localUserId, sharedId: before.shared_user_id as string | null, earlier, name: userName,
      }, now)
      await db.execute(sql`UPDATE scim_resources SET removal_refused_at = NULL WHERE id = ${id}`)
    }

    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: active === wasActive ? 'scim.user.updated' : active ? 'scim.user.activated' : 'scim.user.deactivated',
      targetType: 'user',
      targetId: id,
      origin: 'scim',
      // Whether the account behind the entry followed. It is kept when it is not
      // this directory's to change, and the answer to the directory does not say so.
      detail: { userName, active, account, ...(address ? { address } : {}), ...(earlierAccountLeft ? { earlierAccountLeft } : {}) },
      occurredAt: now,
    })

    return toUser(updated[0]!)
  }))
}

/**
 * Removes a user.
 *
 * A delete for somebody who is not here is a 404 and that is the specification
 * and the right behaviour: deprovisioning is the operation most likely to
 * arrive twice, and treating the second as an error produces alarms for exactly
 * the state everybody wanted.
 */
export async function deleteUser(
  pool: Pool,
  caller: Caller,
  id: string,
  now: Date,
): Promise<void> {
  if (!isUuid(id)) throw new ScimError(404, 'No such user.')

  await recordingRefusal(pool, caller, id, now, () => pool.withTenant({ orgId: caller.orgId }, async (db) => {
    await writeDirectory(db, caller.orgId)
    const rows = await db.execute<{
      user_id: string | null; shared_user_id: string | null; earlier_accounts: string[]; user_name: string
    }>(sql`
      SELECT user_id, shared_user_id, earlier_accounts, user_name FROM scim_resources WHERE id = ${id}`)
    const found = rows[0]
    if (!found) throw new ScimError(404, 'No such user.')

    await revokePerson(db, caller.orgId, {
      id, userId: found.user_id, sharedId: found.shared_user_id, earlier: found.earlier_accounts, name: found.user_name,
    }, now)

    // The next entry for this address can be somebody else's.
    if (found.user_id) await revokeTokens(db, caller.orgId, found.user_id, now)

    // The membership goes and the account row stays. Environments, runs and
    // audit entries reference a user, and deleting the row would either cascade
    // them away or leave dangling references; the organization keeps its
    // history and the person keeps no access, which is what "deprovisioned"
    // has to mean.
    await db.execute(sql`DELETE FROM scim_resources WHERE id = ${id}`)

    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: 'scim.user.deleted',
      targetType: 'user',
      targetId: id,
      origin: 'scim',
      detail: { userName: found.user_name },
      occurredAt: now,
    })
  }))
}

/**
 * Says that a removal was refused, where the company will see it.
 *
 * The refusal undoes the whole request, so what is written about it is written
 * afterwards. A provider retries for days: the audit log gets the first refusal
 * and the Members page shows it until it is settled.
 */
async function recordingRefusal<T>(
  pool: Pool,
  caller: Caller,
  id: string,
  now: Date,
  run: () => Promise<T>,
): Promise<T> {
  try {
    return await run()
  } catch (err) {
    if (!(err instanceof OnlyOwner)) throw err
    await pool.withTenant({ orgId: caller.orgId }, async (db) => {
      const first = await db.execute<{ user_name: string }>(sql`
        UPDATE scim_resources SET removal_refused_at = ${now.toISOString()}
        WHERE id = ${id} AND removal_refused_at IS NULL RETURNING user_name`)
      if (!first[0]) return
      await appendAudit(db, {
        orgId: caller.orgId,
        actorLabel: 'scim',
        action: 'scim.user.removal_refused',
        targetType: 'user',
        targetId: id,
        origin: 'scim',
        detail: { userName: first[0].user_name, reason: 'only owner' },
        occurredAt: now,
      })
    })
    throw err
  }
}

// ---------------------------------------------------------------------------
// Access
// ---------------------------------------------------------------------------

/** One write to an organization's directory at a time. Two creates for one
 *  address would otherwise each find nobody and make two accounts. */
async function writeDirectory(db: Db, orgId: string): Promise<void> {
  await db.execute(sql`SELECT pg_advisory_xact_lock(hashtext(${`directory:${orgId}`}))`)
}

/** Whether this organization has verified the domain of an address. */
async function proves(db: Db, orgId: string, address: string): Promise<boolean> {
  const rows = await db.execute<{ yes: boolean }>(
    sql`SELECT organization_proves_address(${orgId}::uuid, ${address}) AS yes`)
  return rows[0]?.yes === true
}

/** Whether an account is also in another organization or its directory. */
async function isElsewhere(db: Db, orgId: string, userId: string): Promise<boolean> {
  const rows = await db.execute<{ yes: boolean }>(
    sql`SELECT account_is_elsewhere(${userId}::uuid, ${orgId}::uuid) AS yes`)
  return rows[0]?.yes === true
}

async function isMember(db: Db, orgId: string, userId: string): Promise<boolean> {
  const rows = await db.execute(sql`
    SELECT 1 FROM members WHERE org_id = ${orgId} AND user_id = ${userId}`)
  return rows.length > 0
}

/**
 * The members signing in with an address that no entry points at, oldest first.
 *
 * An account that an entry points at is that person's, whatever its address says:
 * it keeps the old one after a rename it could not follow. The same goes for an
 * account noted on another entry. `known` is false for an account the directory
 * has never stood for, and `ref` is the identifier it had when it did.
 */
async function freeMembersAt(db: Db, orgId: string, address: string, self: { id: string | null; userId: string | null }) {
  const rows = await db.execute<{ id: string; known: boolean; ref: string | null }>(sql`
    SELECT u.id, a.user_id IS NOT NULL AS known, a.person_ref AS ref
    FROM members m JOIN users u ON u.id = m.user_id
    LEFT JOIN scim_accounts a ON a.org_id = m.org_id AND a.user_id = m.user_id
    WHERE m.org_id = ${orgId} AND u.email = ${address} AND u.id IS DISTINCT FROM ${self.userId}::uuid
      AND NOT EXISTS (SELECT 1 FROM scim_resources r WHERE r.org_id = ${orgId}
                      AND (r.user_id = u.id
                           OR (r.id IS DISTINCT FROM ${self.id}::uuid AND u.id = ANY(r.earlier_accounts))))
    ORDER BY u.created_at, u.id`)
  return [...rows]
}

/** Refuses a userName that a member signs in with whom the directory has not named
 *  yet. Two entries with one userName are refused by the key on the table. */
async function refuseTakenName(
  db: Db, orgId: string, userName: string, self: { id: string; userId: string },
): Promise<void> {
  // 409 and the exact scimType, because that is what tells a provider to
  // reconcile with the existing resource rather than retry forever.
  if ((await freeMembersAt(db, orgId, userName, self)).some((member) => !member.known)) {
    throw new ScimError(409, `A user with userName ${userName} already exists.`, 'uniqueness')
  }
}

async function upsertLocalUser(
  db: Db,
  orgId: string,
  userName: string,
  input: UserInput,
  now: Date,
): Promise<string> {
  // Somebody already in this organization under that address is the same person,
  // unless the directory has stood for the account before: then its identifier
  // has to say so. Matched inside the tenant only: an assertion or a provisioning
  // call is not evidence about an account in another organization, and merging
  // on it would be an account takeover.
  const ref = input.externalId ?? null
  const existing = (await freeMembersAt(db, orgId, userName, { id: null, userId: null }))
    .find((member) => !member.known || (ref !== null && member.ref === ref))
  if (existing) return existing.id

  // Somebody this organization previously deprovisioned is ADOPTED rather than
  // duplicated. The lookup above joins through members, so a person whose
  // membership was deleted matches nothing, and creating a fresh row for them
  // splits one human across two accounts. Only when the identifier shows that it
  // is the same person. Migration 0058 says which accounts qualify.
  const orphan = await db.execute<{ id: string | null }>(
    sql`SELECT adoptable_directory_user(${userName}, ${ref}) AS id`,
  )
  const adopted = orphan[0]?.id ?? null
  if (adopted) return adopted

  // The key is generated here rather than asked for back, and that is not a
  // style choice. INSERT ... RETURNING has the SELECT policies applied to the
  // returned row, and a directory account is not readable until its membership
  // row exists, which is written after this. RETURNING id therefore fails with
  // "new row violates row-level security policy" on a row that was inserted
  // perfectly well. Migration 0006 records the same trap on the GitHub path.
  //
  // randomUUID is a version 4 UUID, which is exactly what the column's
  // gen_random_uuid() default produces, so nothing downstream can tell.
  const id = randomUUID()
  // github_id is null, which migration 0013 made possible: this account did
  // not come from GitHub and there is no id to invent.
  await db.execute(sql`
    INSERT INTO users (id, email, name, identity_source, created_at, updated_at)
    VALUES (${id}, ${userName}, ${displayNameFor(input)}, 'scim', ${now.toISOString()}, ${now.toISOString()})`)
  return id
}

/**
 * Refuses an addition when the licence's seats are all in use.
 *
 * WHY THIS EXISTS, and it is the same gap ee/web/sso/src/provision.ts closed for
 * single sign-on. That package has taken a seat limit since AF-EE-004 was
 * written, and the enterprise entry point hands it the licence's own number.
 * scimExtension was never given one, and "seat" appeared nowhere in this package
 * at all, so a directory sync could add members without bound on a licence sold
 * with a seat count. A limit one of two provisioning paths enforces is not a
 * limit, it is a limit with a documented way around it.
 *
 * The direction is provision.ts's, deliberately and not by accident: the refusal
 * is on the ADDITION, always. A product that makes room by evicting somebody has
 * turned a billing question into an outage for a person who did nothing, and the
 * person it evicts is whoever the query happened to sort last.
 *
 * Null seats means unlimited, which is what a licence with no seat count means
 * and what the Go side already reads zero seats as.
 */
async function refuseWithoutASeat(
  db: Db,
  orgId: string,
  seats: number | null,
  who: string,
): Promise<void> {
  if (seats === null || seats === undefined) return
  const used = await db.execute<{ n: string }>(
    sql`SELECT count(*) AS n FROM members WHERE org_id = ${orgId}`,
  )
  const inUse = Number(used[0]?.n ?? 0)
  if (inUse < seats) return
  // 403 rather than 409: a provider retries a conflict and reconciles it, and
  // there is nothing here to reconcile until somebody buys a seat or removes a
  // member, so a retry loop would be the only thing this achieved.
  throw new ScimError(
    403,
    `AF-EE-004: the license covers ${seats} seats and they are all in use, so ${who} was not ` +
      `added. Remove an inactive member, or ask for more seats at https://antifailure.dev/contact. ` +
      `No existing member was removed.`,
  )
}

async function grantMembership(
  db: Db,
  orgId: string,
  userId: string,
  role: string,
  now: Date,
): Promise<void> {
  await db.execute(sql`
    INSERT INTO members (org_id, user_id, role, source, created_at, updated_at)
    -- Bound and cast, never interpolated. The value is server configuration
    -- today and a bound parameter costs nothing, and the day somebody wires
    -- this to a group mapping the role becomes attacker-influenced input.
    VALUES (${orgId}, ${userId}, ${role}::member_role, 'scim',
            ${now.toISOString()}, ${now.toISOString()})
    ON CONFLICT (org_id, user_id) DO UPDATE SET updated_at = ${now.toISOString()}`)
}

/**
 * Takes access away from everybody one entry stands for.
 *
 * That is the account it points at, the accounts noted on it, and any other
 * member signing in with its address. The first and the last differ after a
 * rename the account could not follow, or when somebody also signed in with
 * GitHub, and removing one of them would answer the directory with a success
 * while the person is still here.
 *
 * An account another entry has, or has noted, is that entry's to remove. If this
 * entry once shared it, nobody can say whose it is, so the directory gets an
 * error for as long as the account is still a member.
 */
async function revokePerson(
  db: Db,
  orgId: string,
  entry: { id: string; userId: string | null; name: string | null; sharedId?: string | null; earlier?: string[] },
  now: Date,
): Promise<void> {
  const { id, userId, name, sharedId = null, earlier = [] } = entry
  const [shared] = await db.execute<{ user_name: string }>(sql`
    SELECT r.user_name FROM scim_resources r JOIN members m ON m.user_id = r.user_id AND m.org_id = r.org_id
    WHERE r.org_id = ${orgId} AND r.user_id = ${sharedId}::uuid AND r.user_id IS DISTINCT FROM ${userId}::uuid`)
  if (shared) {
    throw new ScimError(403, `This entry shared an account with ${shared.user_name}, which still has access. ` +
      `Deactivate ${shared.user_name} first, then this one. After that you can activate ${shared.user_name} again. ` +
      `If ${shared.user_name} has no externalId, send one before you deactivate it, so that it keeps its account.`)
  }
  const others = await db.execute<{ id: string }>(sql`
    SELECT u.id FROM members m JOIN users u ON u.id = m.user_id
    WHERE m.org_id = ${orgId} AND u.id IS DISTINCT FROM ${userId}::uuid
      AND (u.email = ${name} OR u.id = ${sharedId}::uuid OR u.id = ANY(${sql.param(earlier)}::uuid[]))
      AND NOT EXISTS (SELECT 1 FROM scim_resources r WHERE r.org_id = ${orgId}
                      AND (r.user_id = u.id OR (r.id <> ${id} AND u.id = ANY(r.earlier_accounts))))`)
  // Noted for one moment, also on an entry that is about to be deleted: that is
  // what records them as accounts this directory has stood for, so that their
  // address does not open them for the next person who has it.
  await db.execute(sql`
    UPDATE scim_resources SET earlier_accounts = earlier_accounts || ${sql.param(others.map((o) => o.id))}::uuid[]
    WHERE id = ${id}`)
  for (const one of [...(userId ? [userId] : []), ...others.map((o) => o.id)]) {
    await revokeAccess(db, orgId, one, now)
  }
  await db.execute(sql`UPDATE scim_resources SET earlier_accounts = '{}' WHERE id = ${id}`)
}

class OnlyOwner extends ScimError {
  constructor() {
    super(403, 'This is the only owner of the organization. Make somebody else an owner first, then remove them.')
  }
}

/**
 * Takes access away, now.
 *
 * The membership is deleted rather than flagged, and the sessions go with it in
 * the same transaction. Deprovisioning that took effect at the end of somebody's
 * current session would mean a person removed at nine still reading data at
 * five, which is the thing a customer buys SCIM to prevent.
 */
async function revokeAccess(db: Db, orgId: string, userId: string, now: Date): Promise<void> {
  // The rule the Members page has: somebody has to be left who can manage
  // members and billing. Locked, so that two removals at once see each other.
  const owners = await db.execute<{ user_id: string }>(sql`
    SELECT user_id FROM members WHERE org_id = ${orgId} AND role = 'owner'
    ORDER BY user_id FOR UPDATE`)
  if (owners.length === 1 && owners[0]!.user_id === userId) {
    throw new OnlyOwner()
  }
  await db.execute(sql`DELETE FROM members WHERE org_id = ${orgId} AND user_id = ${userId}`)
  await db.execute(sql`
    UPDATE sessions SET revoked_at = ${now.toISOString()}
    WHERE user_id = ${userId} AND org_id = ${orgId} AND revoked_at IS NULL`)
}

/** Ends the terminals and assistants an account signed in to this organization. */
async function revokeTokens(db: Db, orgId: string, userId: string, now: Date): Promise<void> {
  await db.execute(sql`
    UPDATE engine_tokens SET revoked_at = ${now.toISOString()}
    WHERE org_id = ${orgId} AND user_id = ${userId} AND revoked_at IS NULL`)
}

/** Points every waiting group membership at a user who has now appeared. */
async function resolvePending(
  db: Db,
  orgId: string,
  resourceId: string,
  userName: string,
  externalId: string | null,
): Promise<void> {
  const refs = [resourceId, userName, ...(externalId ? [externalId] : [])]
  await db.execute(sql`
    UPDATE scim_group_members SET resource_id = ${resourceId}
    WHERE org_id = ${orgId} AND resource_id IS NULL
      AND member_ref = ANY(${sql.param(refs)}::text[])`)
}

// ---------------------------------------------------------------------------
// Groups
// ---------------------------------------------------------------------------

/* eslint-disable @typescript-eslint/no-explicit-any */
function toGroup(row: Record<string, any>): GroupRecord {
  return {
    id: row.id,
    externalId: row.external_id ?? null,
    displayName: row.display_name,
    role: row.role ?? null,
    version: Number(row.version),
    createdAt: asDate(row.created_at),
    updatedAt: asDate(row.updated_at),
  }
}
/* eslint-enable @typescript-eslint/no-explicit-any */

const GROUP_SELECT = sql`
  id, external_id, display_name, role::text AS role, version, created_at, updated_at`

export async function listGroups(
  pool: Pool,
  caller: Caller,
  input: { filter: Filter | null; startIndex: number; count: number },
): Promise<{ groups: GroupRecord[]; total: number }> {
  const where = input.filter ? condition(input.filter, GROUP_COLUMNS) : sql`true`
  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const total = await db.execute<{ n: string }>(
      sql`SELECT count(*) AS n FROM scim_groups WHERE ${where}`,
    )
    const rows = await db.execute<Record<string, unknown>>(sql`
      SELECT ${GROUP_SELECT} FROM scim_groups WHERE ${where}
      ORDER BY created_at, id LIMIT ${input.count} OFFSET ${input.startIndex - 1}`)
    return { groups: rows.map(toGroup), total: Number(total[0]?.n ?? 0) }
  })
}

export async function getGroup(
  pool: Pool,
  caller: Caller,
  id: string,
): Promise<{ group: GroupRecord; members: GroupMemberRecord[] } | null> {
  if (!isUuid(id)) return null
  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const rows = await db.execute<Record<string, unknown>>(
      sql`SELECT ${GROUP_SELECT} FROM scim_groups WHERE id = ${id}`,
    )
    if (!rows[0]) return null
    return { group: toGroup(rows[0]), members: await membersOf(db, id) }
  })
}

export async function membersOf(db: Db, groupId: string): Promise<GroupMemberRecord[]> {
  return (await membersOfGroups(db, [groupId])).get(groupId.toLowerCase()) ?? []
}

/**
 * The members of several groups, read together.
 *
 * One statement for a page of groups rather than one for each. A directory
 * reconciles by listing every group on a schedule, and a page is up to two
 * hundred of them, so reading members group by group made each page two
 * hundred statements in one transaction for an answer one statement holds.
 * Every group asked about is in the result, with an empty list when nobody is
 * in it. Each list is ordered as a read of one group always was: by when the
 * member was added, and arbitrarily among members added by the same request,
 * which share a timestamp. The result is keyed by each id in lower case,
 * which is how the database writes a UUID back whatever case it was asked in.
 */
export async function membersOfGroups(
  db: Db,
  groupIds: readonly string[],
): Promise<Map<string, GroupMemberRecord[]>> {
  const byGroup = new Map<string, GroupMemberRecord[]>(
    groupIds.map((id) => [id.toLowerCase(), []]),
  )
  if (groupIds.length === 0) return byGroup
  const rows = await db.execute<{
    group_id: string
    member_ref: string
    resource_id: string | null
    user_name: string | null
  }>(sql`
    SELECT gm.group_id, gm.member_ref, gm.resource_id, r.user_name
    FROM scim_group_members gm
    LEFT JOIN scim_resources r ON r.id = gm.resource_id
    WHERE gm.group_id = ANY(${sql.param([...groupIds])}::uuid[])
    ORDER BY gm.created_at, gm.id`)
  for (const r of rows) {
    byGroup.get(r.group_id)?.push({
      memberRef: r.member_ref,
      resourceId: r.resource_id,
      userName: r.user_name,
    })
  }
  return byGroup
}

export interface GroupInput {
  displayName: string
  externalId?: string | null
  members?: readonly string[]
}

export async function createGroup(
  pool: Pool,
  caller: Caller,
  input: GroupInput,
  now: Date,
): Promise<{ group: GroupRecord; members: GroupMemberRecord[] }> {
  const displayName = input.displayName.trim()
  if (!displayName) throw new ScimError(400, 'displayName is required.', 'invalidValue')

  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const clash = await db.execute<{ id: string }>(
      sql`SELECT id FROM scim_groups WHERE display_name = ${displayName}`,
    )
    if (clash.length > 0) {
      throw new ScimError(409, `A group named ${displayName} already exists.`, 'uniqueness')
    }

    const created = await db.execute<Record<string, unknown>>(sql`
      INSERT INTO scim_groups (org_id, external_id, display_name, created_at, updated_at)
      VALUES (${caller.orgId}, ${input.externalId ?? null}, ${displayName},
              ${now.toISOString()}, ${now.toISOString()})
      RETURNING ${GROUP_SELECT}`)
    const group = toGroup(created[0]!)

    for (const ref of input.members ?? []) await addMember(db, caller.orgId, group.id, ref)

    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: 'scim.group.created',
      targetType: 'group',
      targetId: group.id,
      origin: 'scim',
      detail: { displayName, members: (input.members ?? []).length },
      occurredAt: now,
    })

    return { group, members: await membersOf(db, group.id) }
  })
}

/**
 * Adds a member, whether or not the user is here yet.
 *
 * A reference that matches nothing is stored with a null resource_id, and
 * createUser resolves it later. Dropping it would leave the group permanently
 * missing whoever the provider sent first.
 */
export async function addMember(
  db: Db,
  orgId: string,
  groupId: string,
  memberRef: string,
): Promise<void> {
  const resolved = await db.execute<{ id: string }>(sql`
    SELECT id FROM scim_resources
    WHERE org_id = ${orgId}
      AND (id::text = ${memberRef} OR user_name = ${memberRef.toLowerCase()} OR external_id = ${memberRef})
    LIMIT 1`)

  await db.execute(sql`
    INSERT INTO scim_group_members (org_id, group_id, member_ref, resource_id)
    VALUES (${orgId}, ${groupId}, ${memberRef}, ${resolved[0]?.id ?? null})
    ON CONFLICT (group_id, member_ref) DO UPDATE SET resource_id = EXCLUDED.resource_id`)
}

export async function removeMember(db: Db, groupId: string, memberRef: string): Promise<void> {
  // By reference OR by resolved id, because a provider may name a member on
  // removal by a different identifier than it used to add them.
  await db.execute(sql`
    DELETE FROM scim_group_members
    WHERE group_id = ${groupId} AND (member_ref = ${memberRef} OR resource_id::text = ${memberRef})`)
}

export async function replaceGroup(
  pool: Pool,
  caller: Caller,
  id: string,
  input: GroupInput,
  now: Date,
): Promise<{ group: GroupRecord; members: GroupMemberRecord[] }> {
  if (!isUuid(id)) throw new ScimError(404, 'No such group.')

  return pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const existing = await db.execute<{ id: string }>(sql`SELECT id FROM scim_groups WHERE id = ${id}`)
    if (!existing[0]) throw new ScimError(404, 'No such group.')

    const updated = await db.execute<Record<string, unknown>>(sql`
      UPDATE scim_groups SET display_name = ${input.displayName.trim()},
        external_id = ${input.externalId === undefined ? sql`external_id` : input.externalId},
        version = version + 1, updated_at = ${now.toISOString()}
      WHERE id = ${id} RETURNING ${GROUP_SELECT}`)

    if (input.members) {
      // PUT is a replace, so the member list becomes exactly what arrived.
      await db.execute(sql`DELETE FROM scim_group_members WHERE group_id = ${id}`)
      for (const ref of input.members) await addMember(db, caller.orgId, id, ref)
    }

    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: 'scim.group.replaced',
      targetType: 'group',
      targetId: id,
      origin: 'scim',
      detail: { displayName: input.displayName },
      occurredAt: now,
    })

    return { group: toGroup(updated[0]!), members: await membersOf(db, id) }
  })
}

export async function deleteGroup(
  pool: Pool,
  caller: Caller,
  id: string,
  now: Date,
): Promise<void> {
  if (!isUuid(id)) throw new ScimError(404, 'No such group.')
  await pool.withTenant({ orgId: caller.orgId }, async (db) => {
    const rows = await db.execute<{ display_name: string }>(
      sql`DELETE FROM scim_groups WHERE id = ${id} RETURNING display_name`,
    )
    if (!rows[0]) throw new ScimError(404, 'No such group.')
    await appendAudit(db, {
      orgId: caller.orgId,
      actorLabel: 'scim',
      action: 'scim.group.deleted',
      targetType: 'group',
      targetId: id,
      origin: 'scim',
      detail: { displayName: rows[0].display_name },
      occurredAt: now,
    })
  })
}

/** Runs several statements inside one tenant transaction. */
export function inTenant<T>(pool: Pool, caller: Caller, fn: (db: Db) => Promise<T>): Promise<T> {
  return pool.withTenant({ orgId: caller.orgId }, fn)
}

export function isUuid(value: string): boolean {
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value)
}

function displayNameFor(input: {
  displayName?: string | null
  givenName?: string | null
  familyName?: string | null
}): string | null {
  if (input.displayName) return input.displayName
  const parts = [input.givenName, input.familyName].filter(Boolean)
  return parts.length ? parts.join(' ') : null
}

function asDate(value: unknown): Date {
  return value instanceof Date ? value : new Date(String(value))
}

export { sql }
