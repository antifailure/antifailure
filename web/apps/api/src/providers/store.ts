// Storing, using, rotating and budgeting a customer's provider key.
//
// One rule runs through the whole file and is worth stating before the code:
// THE PLAINTEXT LEAVES THIS MODULE IN EXACTLY ONE FUNCTION, `borrowKey`, and
// that function returns it to a caller that is about to put it in an
// Authorization header. Nothing else returns it, nothing here logs it, and the
// row is fetched with an explicit column list every time so that a `SELECT *`
// somewhere cannot start carrying it into a response by accident.
//
// The three columns beside the ciphertext -- provider, last four, fingerprint --
// are everything a screen needs, which is what makes that rule keepable rather
// than aspirational. A console page has no reason to ask for the secret.

import { sql } from 'drizzle-orm'
import type { Db, Pool } from '@antifailure/db'
import { appendAudit } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import type { Analytics } from '../analytics/record.ts'
import {
  checkKeyShape,
  fingerprintOf,
  type Keyring,
  open,
  seal,
  type Provider,
} from './seal.ts'

export class ProviderKeyError extends Error {}

/** What provider_budgets.cap_usd holds, a numeric(12, 4), in whole dollars. */
export const LARGEST_CAP_USD = 99_999_999

/**
 * Who may store, rotate, remove or cap a provider key.
 *
 * Here rather than at each caller, because there are two callers -- the console
 * and `af provider` -- and a capability whose gate is written twice is a
 * capability with two gates that will eventually disagree. The console was the
 * one that disagreed: it had no role check at all, so any signed-in member,
 * including a viewer, could rotate a key from a browser.
 *
 * Reading the LISTING is deliberately not restricted to these roles. It carries
 * a last four and a fingerprint and no key, and a member who can see that a key
 * is configured can tell why a run failed without asking somebody.
 */
export const MAY_MANAGE_KEYS: ReadonlySet<string> = new Set(['owner', 'admin'])

export interface StoredKey {
  id: string
  provider: Provider
  last4: string
  fingerprint: string
  createdAt: Date
  rotatedAt: Date | null
  createdBy: string | null
}

export interface Budget {
  provider: Provider
  period: string
  capUsd: number
  spentUsd: number
  remainingUsd: number
}

/** The month a budget row is keyed by. Stored rather than computed at read
 *  time, so a month rolling over is a row that does not match rather than an
 *  expression three places have to agree about. */
export function periodOf(now: Date): string {
  return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
}

// ---------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------

/** What the console shows. Never selects the ciphertext. */
export async function listKeys(pool: Pool, orgId: string): Promise<StoredKey[]> {
  return pool.withTenant({ orgId }, async (db) => {
    const rows = await db.execute<{
      id: string
      provider: Provider
      last4: string
      fingerprint: string
      created_at: Date | string
      rotated_at: Date | string | null
      created_by: string | null
    }>(sql`
      SELECT id, provider, last4, fingerprint, created_at, rotated_at, created_by
      FROM provider_keys WHERE revoked_at IS NULL ORDER BY provider`)
    return rows.map((r) => ({
      id: r.id,
      provider: r.provider,
      last4: r.last4,
      fingerprint: r.fingerprint,
      createdAt: asDate(r.created_at),
      rotatedAt: r.rotated_at ? asDate(r.rotated_at) : null,
      createdBy: r.created_by,
    }))
  })
}

// ---------------------------------------------------------------------------
// Writing
// ---------------------------------------------------------------------------

/**
 * Where a change came from.
 *
 * Recorded rather than assumed, because the console and a terminal are
 * different exposures of the same capability and an audit reader needs to tell
 * them apart. "Somebody rotated the Anthropic key from the console while signed
 * in" and "a token on a build machine rotated it" are the same row without this
 * and different incidents with it.
 */
export type Origin = 'web' | 'cli'

export interface SaveInput {
  orgId: string
  provider: Provider
  key: string
  actorUserId: string | null
  actorLabel: string
  /** Defaults to the console, which is where every call came from first. */
  origin?: Origin
  /** Where the analytics event goes. In the same transaction as the key, for
   *  the same reason the audit entry is: a funnel step recorded against a write
   *  that rolled back is a step that did not happen. */
  analytics: Analytics
}

/**
 * Stores a key, replacing whatever was there.
 *
 * Replacing rather than adding, because `provider_keys_one_live` allows one
 * live key per provider per organization: two live keys is ambiguity about
 * which one a run charged, and that ambiguity is a billing dispute with
 * somebody else's money.
 *
 * The previous key is REVOKED rather than deleted, so the audit trail still
 * shows which fingerprint was in use when. Revoked rows carry ciphertext that
 * nothing will ever open again; they are kept for the record and swept
 * elsewhere.
 */
/**
 * An amount in the unit spent_usd keeps, numeric(12,4), rounded UP.
 *
 * Each write to spent_usd rounds to four places. A reservation of 0.000149
 * was stored as 0.0001, and settling it subtracted the unrounded 0.000149 and
 * added the real 0.000098, so the row went back to 0.0000: a call that cost
 * just under its estimate was free. A thousand of them cost $0.098 and
 * recorded nothing. Rounded up here, before the database sees it, the amount
 * held and the amount released are the same number, and a call is charged at
 * least the ten-thousandth of a dollar it began to spend.
 */
function upToFourPlaces(usd: number): number {
  if (!(usd > 0)) return 0
  return Math.ceil(usd * 10_000 - 1e-9) / 10_000
}

export async function saveKey(
  pool: Pool,
  clock: Clock,
  keyring: Keyring,
  input: SaveInput,
): Promise<{ stored: StoredKey; replaced: boolean; sameAsBefore: boolean }> {
  const key = input.key.trim()
  const complaint = checkKeyShape(input.provider, key)
  if (complaint) throw new ProviderKeyError(complaint)

  const sealed = seal(keyring, key, { orgId: input.orgId, provider: input.provider })

  return pool.withTenant({ orgId: input.orgId, userId: input.actorUserId ?? undefined }, async (db) => {
    const existing = await db.execute<{ id: string; fingerprint: string }>(sql`
      SELECT id, fingerprint FROM provider_keys
      WHERE provider = ${input.provider} AND revoked_at IS NULL`)
    const previous = existing[0] ?? null

    // Told plainly rather than silently accepted. During a rotation, pasting
    // the key that is already there is the mistake somebody makes at the exact
    // moment they believe they have replaced it.
    const sameAsBefore = previous?.fingerprint === sealed.fingerprint

    if (previous) {
      await db.execute(sql`
        UPDATE provider_keys SET revoked_at = ${clock.now().toISOString()}
        WHERE id = ${previous.id}::uuid`)
    }

    const inserted = await db.execute<{ id: string; created_at: Date | string }>(sql`
      INSERT INTO provider_keys
        (org_id, provider, ciphertext, nonce, key_version, fingerprint, last4, created_by,
         created_at, rotated_at)
      VALUES (${input.orgId}::uuid, ${input.provider}, ${sealed.ciphertext}, ${sealed.nonce},
              ${sealed.keyVersion}, ${sealed.fingerprint}, ${sealed.last4},
              ${input.actorUserId}::uuid, ${clock.now().toISOString()},
              ${previous ? clock.now().toISOString() : null})
      RETURNING id, created_at`)

    await appendAudit(db, {
      orgId: input.orgId,
      actorLabel: input.actorLabel,
      action: previous ? 'provider_key.rotated' : 'provider_key.stored',
      targetType: 'provider_key',
      targetId: input.provider,
      origin: input.origin ?? 'web',
      // The fingerprint and the last four, never the key. This record exists to
      // prove WHICH key was in use, and it is written to a table an operator
      // reads, so it must be safe to read over somebody's shoulder.
      detail: {
        provider: input.provider,
        last4: sealed.last4,
        fingerprint: sealed.fingerprint,
        replacedFingerprint: previous?.fingerprint ?? null,
      },
      occurredAt: clock.now(),
    })

    await input.analytics.record(db, {
      name: 'onboarding.provider_key_stored',
      occurredAt: clock.now(),
      orgId: input.orgId,
      // The provider and whether it replaced one, and nothing else. Not the
      // fingerprint, which the audit entry carries deliberately and which has
      // no business in a store that is kept for years to draw graphs from.
      payload: { provider: input.provider, replaced: previous !== null },
    })

    return {
      stored: {
        id: inserted[0]!.id,
        provider: input.provider,
        last4: sealed.last4,
        fingerprint: sealed.fingerprint,
        createdAt: asDate(inserted[0]!.created_at),
        rotatedAt: previous ? clock.now() : null,
        createdBy: input.actorUserId,
      },
      replaced: previous !== null,
      sameAsBefore,
    }
  })
}

/** Removes a key. The old one stops working here immediately. */
export async function revokeKey(
  pool: Pool,
  clock: Clock,
  input: {
    orgId: string
    provider: Provider
    actorLabel: string
    actorUserId: string | null
    origin?: Origin
  },
): Promise<{ revoked: boolean }> {
  return pool.withTenant({ orgId: input.orgId, userId: input.actorUserId ?? undefined }, async (db) => {
    const rows = await db.execute<{ fingerprint: string; last4: string }>(sql`
      UPDATE provider_keys SET revoked_at = ${clock.now().toISOString()}
      WHERE provider = ${input.provider} AND revoked_at IS NULL
      RETURNING fingerprint, last4`)
    if (rows.length === 0) return { revoked: false }
    await appendAudit(db, {
      orgId: input.orgId,
      actorLabel: input.actorLabel,
      action: 'provider_key.revoked',
      targetType: 'provider_key',
      targetId: input.provider,
      origin: input.origin ?? 'web',
      detail: { provider: input.provider, last4: rows[0]!.last4, fingerprint: rows[0]!.fingerprint },
      occurredAt: clock.now(),
    })
    return { revoked: true }
  })
}

// ---------------------------------------------------------------------------
// Using
// ---------------------------------------------------------------------------

export interface Borrowed {
  key: string
  fingerprint: string
  budget: Budget
  /** What was charged to the budget up front, to be settled against the real
   *  cost by recordSpend. Zero when no estimate was given. */
  reservedUsd: number
}

/**
 * The one function that returns a plaintext key.
 *
 * It checks the budget FIRST and refuses before decrypting, so a run that has
 * no allowance never causes the key to exist in this process's memory at all.
 * That ordering is the difference between a spend cap and a spend suggestion.
 *
 * A provider with no budget row cannot spend. Not "unlimited": a key that
 * belongs to somebody else, with no cap anybody set, is the shape of an
 * unbounded bill, and the safe reading of a missing row is zero rather than
 * infinity.
 */
export async function borrowKey(
  pool: Pool,
  clock: Clock,
  keyring: Keyring,
  input: { orgId: string; provider: Provider; estimatedUsd?: number },
): Promise<Borrowed> {
  const period = periodOf(clock.now())
  const estimate = upToFourPlaces(input.estimatedUsd ?? 0)

  return pool.withTenant({ orgId: input.orgId }, async (db) => {
    const budget = await readBudget(db, input.orgId, input.provider, period)
    if (!budget) {
      throw new ProviderKeyError(
        `No budget is set for ${input.provider}, so nothing may be spent on it. ` +
          `Set a monthly cap in the console under Provider keys.`,
      )
    }
    if (budget.spentUsd >= budget.capUsd) {
      throw new ProviderKeyError(
        `The ${input.provider} budget for ${period.slice(0, 7)} is spent: ` +
          `${budget.spentUsd.toFixed(2)} of ${budget.capUsd.toFixed(2)} USD. ` +
          `Raise the cap or wait for the next month.`,
      )
    }
    // The estimate is RESERVED, not compared. Compared, every request that
    // arrived together read the same spent_usd, every one of them fitted, and
    // all of them went out: the cap held one request at a time and nothing at
    // all for a burst. The UPDATE takes the row lock and re-reads the row it
    // waited for, so concurrent reservations queue and the cap counts each one
    // the others made. Settled against the real cost by recordSpend.
    if (estimate > 0) {
      const reserved = await db.execute<{ spent_usd: string }>(sql`
        UPDATE provider_budgets SET spent_usd = spent_usd + ${estimate}
        WHERE provider = ${input.provider} AND period = ${period}::date
          AND spent_usd + ${estimate} <= cap_usd
        RETURNING spent_usd`)
      if (reserved.length === 0) {
        const now = await readBudget(db, input.orgId, input.provider, period)
        throw new ProviderKeyError(
          `This would take ${input.provider} past its cap: ` +
            `${(now?.spentUsd ?? budget.spentUsd).toFixed(2)} spent or held for calls in flight, ` +
            `plus ${estimate.toFixed(2)} this call could cost at most, against a cap of ` +
            `${budget.capUsd.toFixed(2)} USD.`,
        )
      }
    }

    // key_version is selected because the row decides which key opens it, and
    // because the associated data carries the version: opening a v1 row with
    // the version this process happens to be sealing under fails even while
    // holding both keys. Reading it here is the whole of what makes a rotation
    // possible, and the column existed for exactly this and was never read.
    const rows = await db.execute<{
      ciphertext: Buffer
      nonce: Buffer
      key_version: string
      fingerprint: string
    }>(sql`
      SELECT ciphertext, nonce, key_version, fingerprint FROM provider_keys
      WHERE provider = ${input.provider} AND revoked_at IS NULL`)
    const row = rows[0]
    if (!row) {
      throw new ProviderKeyError(
        `No ${input.provider} key is stored for this organization. Add one in the console, ` +
          `or with: af provider set ${input.provider}`,
      )
    }

    const key = open(
      keyring,
      { ciphertext: row.ciphertext, nonce: row.nonce, keyVersion: row.key_version },
      { orgId: input.orgId, provider: input.provider },
    )
    return { key, fingerprint: row.fingerprint, budget, reservedUsd: estimate > 0 ? estimate : 0 }
  })
}

/** Adds to what has been spent. Called after a request, with the real cost. */
export async function recordSpend(
  pool: Pool,
  clock: Clock,
  input: {
    orgId: string
    provider: Provider
    usd: number
    /**
     * The period this spend belongs to, which is the one borrowKey authorised
     * it against rather than the one it is now.
     *
     * Passed in rather than recomputed here, and that is the fix for a real
     * ordering bug. A budget row is keyed on (org, provider, period); borrowKey
     * reads the period when the request goes out and this ran when it came
     * back. A call that started at 23:59 on the last day of a month and
     * finished a minute later read two different periods, and the row for the
     * second one does not exist, because a cap is set per month by hand. The
     * UPDATE matched nothing, the charge vanished, and the cap that permitted
     * the spend never heard about it. Charging the month that allowed the money
     * out is also the only answer that adds up: the cap it was checked against
     * is the cap it has to count against.
     */
    period?: string
    /** What borrowKey reserved for this call, which this replaces with the real
     *  cost: released in full when the call cost nothing. */
    reservedUsd?: number
  },
): Promise<Budget | null> {
  const reserved = input.reservedUsd && input.reservedUsd > 0 ? upToFourPlaces(input.reservedUsd) : 0
  const usd = input.usd > 0 ? upToFourPlaces(input.usd) : 0
  if (usd === 0 && reserved === 0) return null
  const period = input.period ?? periodOf(clock.now())
  return pool.withTenant({ orgId: input.orgId }, async (db) => {
    // Added in SQL rather than read-modify-written, so two runs finishing at
    // once cannot lose one another's spend.
    //
    // RETURNING, because an UPDATE that matched no row looks exactly like one
    // that matched. This charge is money that has already left; a row that is
    // not there has to be an error somebody sees, not a zero.
    const updated = await db.execute<{ provider: Provider }>(sql`
      UPDATE provider_budgets
      SET spent_usd = GREATEST(0, spent_usd - ${reserved} + ${usd}),
          updated_at = ${clock.now().toISOString()}
      WHERE provider = ${input.provider} AND period = ${period}::date
      RETURNING provider`)
    if (updated.length === 0) {
      throw new ProviderKeyError(
        `${usd.toFixed(6)} USD was spent on ${input.provider} and there is no budget row ` +
          `for ${period.slice(0, 7)} to charge it to, so it has not been recorded. ` +
          `Set a cap for that month; until then the spend is not counted against anything.`,
      )
    }
    return readBudget(db, input.orgId, input.provider, period)
  })
}

// ---------------------------------------------------------------------------
// Budgets
// ---------------------------------------------------------------------------

export async function setBudget(
  pool: Pool,
  clock: Clock,
  input: {
    orgId: string
    provider: Provider
    capUsd: number
    actorLabel: string
    actorUserId: string | null
    origin?: Origin
    /** In the same transaction as the cap, for the reason appendAudit is. */
    analytics: Analytics
  },
): Promise<Budget> {
  if (!(input.capUsd >= 0)) throw new ProviderKeyError('A cap cannot be negative.')
  if (input.capUsd > LARGEST_CAP_USD) {
    throw new ProviderKeyError(`The largest cap is ${LARGEST_CAP_USD.toLocaleString('en-US')} US dollars.`)
  }
  const period = periodOf(clock.now())

  return pool.withTenant({ orgId: input.orgId, userId: input.actorUserId ?? undefined }, async (db) => {
    await db.execute(sql`
      INSERT INTO provider_budgets (org_id, provider, period, cap_usd, updated_at)
      VALUES (${input.orgId}::uuid, ${input.provider}, ${period}::date, ${input.capUsd},
              ${clock.now().toISOString()})
      ON CONFLICT (org_id, provider, period)
      DO UPDATE SET cap_usd = ${input.capUsd}, updated_at = ${clock.now().toISOString()}`)

    await appendAudit(db, {
      orgId: input.orgId,
      actorLabel: input.actorLabel,
      action: 'provider_budget.set',
      targetType: 'provider_budget',
      targetId: `${input.provider}:${period}`,
      origin: input.origin ?? 'web',
      detail: { provider: input.provider, capUsd: input.capUsd, period },
      occurredAt: clock.now(),
    })

    await input.analytics.record(db, {
      name: 'adoption.feature_used',
      occurredAt: clock.now(),
      orgId: input.orgId,
      // The feature, not the number. What an organization caps its spend at is
      // between them and their invoice, and an analytics store kept for years
      // is not where it belongs. The audit entry two statements up carries it.
      payload: { feature: 'provider_budget_set' },
    })

    const budget = await readBudget(db, input.orgId, input.provider, period)
    return budget!
  })
}

export async function listBudgets(pool: Pool, clock: Clock, orgId: string): Promise<Budget[]> {
  const period = periodOf(clock.now())
  return pool.withTenant({ orgId }, async (db) => {
    const rows = await db.execute<{
      provider: Provider
      period: Date | string
      cap_usd: string
      spent_usd: string
    }>(sql`
      SELECT provider, period, cap_usd, spent_usd FROM provider_budgets
      WHERE period = ${period}::date ORDER BY provider`)
    return rows.map(toBudget)
  })
}

async function readBudget(
  db: Db,
  _orgId: string,
  provider: Provider,
  period: string,
): Promise<Budget | null> {
  const rows = await db.execute<{
    provider: Provider
    period: Date | string
    cap_usd: string
    spent_usd: string
  }>(sql`
    SELECT provider, period, cap_usd, spent_usd FROM provider_budgets
    WHERE provider = ${provider} AND period = ${period}::date`)
  const row = rows[0]
  return row ? toBudget(row) : null
}

function toBudget(row: {
  provider: Provider
  period: Date | string
  cap_usd: string
  spent_usd: string
}): Budget {
  const cap = Number(row.cap_usd)
  const spent = Number(row.spent_usd)
  return {
    provider: row.provider,
    period: typeof row.period === 'string' ? row.period.slice(0, 10) : row.period.toISOString().slice(0, 10),
    capUsd: cap,
    spentUsd: spent,
    // Never below zero. A negative remaining reads as a refund on a screen and
    // is really just an overshoot from the last request before the cap bit.
    remainingUsd: Math.max(0, cap - spent),
  }
}

function asDate(v: Date | string): Date {
  return v instanceof Date ? v : new Date(v)
}

export { fingerprintOf }
