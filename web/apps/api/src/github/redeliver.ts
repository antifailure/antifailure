// Asking GitHub to send again what this control plane failed to take.
//
// GITHUB DOES NOT SEND A FAILED DELIVERY AGAIN BY ITSELF. It records the
// failure, keeps it for three days, and sends it again only when the App asks.
// Until this existed nothing asked, so a pull request opened while the database
// was away for a moment, or while a deploy ended the process handling it, never
// got a check and nobody was told.
//
// OUR LEDGER DECIDES WHAT IS MISSING, NOT GITHUB'S STATUS. A handler that ends
// after GitHub's ten seconds is a failure over there and done over here, and
// asking for it again would only be answered as a replay. The other way round,
// GitHub's word that an attempt went well does not stop one from being asked for
// when the ledger never recorded it.
//
// ONE REPLICA ASKS. The lease makes sure of that for a whole pass, and each
// delivery is taken by a compare and set of its own, so a pass that outlives its
// lease still cannot ask for the same one twice.
//
// WHAT FAILED BEFORE THIS BEGAN IS ONLY COUNTED, unless somebody asks for it. See
// redeliverFrom.
//
// NOTHING IS ASKED FOR FOREVER. Six times with growing waits, or until GitHub no
// longer keeps it, and then it is given up on with a reason, and stays where the
// health page counts it.

import { sql } from 'drizzle-orm'
import type { Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import { appJwt, type AppConfig } from './app.ts'
import { gitHubIsBusy, reachGitHub } from '../auth/github.ts'
import type { ControlPlaneMetrics } from '../metrics.ts'
import { CLAIM_TAKEOVER_MS } from './deliveries.ts'

const MINUTE_MS = 60 * 1000
const HOUR_MS = 60 * MINUTE_MS

/** How long github.com keeps a delivery and will send it again. */
export const DELIVERY_RETENTION_MS = 3 * 24 * HOUR_MS

/** How long to wait after each request before the next one. Its length is how
 *  many times one delivery is asked for. */
export const ASK_AGAIN_AFTER_MS = [
  5 * MINUTE_MS, 15 * MINUTE_MS, HOUR_MS, 4 * HOUR_MS, 12 * HOUR_MS, 24 * HOUR_MS,
] as const

/** One pass, bounded, so it ends well inside its lease. */
export const ASKS_PER_PASS = 20
export const PAGES_PER_PASS = 20
/** And of those, how many for one installation. An event that comes back costs its
 *  organization at most about twenty calls to GitHub, or one for each hundred of
 *  its repositories, and an installation has at least 5000 an hour. Three a minute
 *  leaves most of that for the work that is on time. */
export const ASKS_PER_INSTALLATION = 3
export const SWEEP_LEASE_MS = 5 * MINUTE_MS

/** Read again on every pass. GitHub dates a delivery when it starts and lists it
 *  when it ends, so one can appear behind a point that was already read. */
const OVERLAP_MS = 10 * MINUTE_MS
const CALL_TIMEOUT_MS = 10 * 1000

export interface HookDelivery {
  /** Text. GitHub's ids are larger than a JavaScript number holds exactly. */
  id: string
  guid: string
  deliveredAt: Date
  statusCode: number
  status: string
  event: string
  action: string | null
  installationId: number | null
}

/** GitHub refused in a way that says nothing about one delivery. */
export class HooksUnavailable extends Error {
  override readonly name = 'HooksUnavailable'
}

export interface AppHooks {
  /** One page of the App's delivery log, newest first. `next` is null on the
   *  last page. Answers null when GitHub no longer accepts the cursor. */
  deliveries(cursor: string | null): Promise<{ page: HookDelivery[]; next: string | null } | null>
  /** Asks for one again. 'gone' means GitHub will not send it, ever. */
  redeliver(id: string): Promise<'accepted' | 'gone'>
}

export class RealAppHooks implements AppHooks {
  private readonly config: AppConfig
  private readonly clock: Clock
  private readonly fetchImpl: typeof fetch

  constructor(config: AppConfig, clock: Clock, fetchImpl: typeof fetch = fetch) {
    this.config = config
    this.clock = clock
    this.fetchImpl = fetchImpl
  }

  private call(method: 'GET' | 'POST', path: string): Promise<Response> {
    return reachGitHub(
      this.fetchImpl,
      new URL(path, this.config.apiBase ?? 'https://api.github.com'),
      {
        method,
        signal: AbortSignal.timeout(CALL_TIMEOUT_MS),
        headers: {
          authorization: `Bearer ${appJwt(this.config, this.clock)}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
          'user-agent': 'antifailure',
        },
      },
    )
  }

  async deliveries(cursor: string | null) {
    // No status filter. GitHub's covers only answers from 400 to 599, and a
    // process that was not there answered nothing at all.
    const query = new URLSearchParams({ per_page: '100', ...(cursor ? { cursor } : {}) })
    const res = await this.call('GET', `/app/hook/deliveries?${query}`)
    const text = await res.text()
    if (cursor && (res.status === 400 || res.status === 422)) return null
    if (!res.ok) throw new HooksUnavailable(`GitHub answered ${res.status} for the list of deliveries`)
    return { page: decodeDeliveries(text), next: nextCursor(res.headers.get('link')) }
  }

  async redeliver(id: string): Promise<'accepted' | 'gone'> {
    const res = await this.call('POST', `/app/hook/deliveries/${encodeURIComponent(id)}/attempts`)
    const body = await res.text().catch(() => '')
    if (res.ok) return 'accepted'
    if (!gitHubIsBusy(res, body) && [400, 404, 410, 422].includes(res.status)) return 'gone'
    throw new HooksUnavailable(`GitHub answered ${res.status} when asked to send a delivery again`)
  }
}

/** Reads a page of the log. An entry that cannot be read is left out and said so,
 *  because one of them must not hide the rest of the page. */
export function decodeDeliveries(text: string): HookDelivery[] {
  // The reviver is given the digits as they arrived, which is the only place the
  // whole id still exists: by the time a value is a number it has been rounded.
  const revive = (key: string, value: unknown, context?: { source?: string }): unknown =>
    key === 'id' && typeof value === 'number' ? (context?.source ?? String(value)) : value
  const list = JSON.parse(text, revive as (key: string, value: unknown) => unknown) as unknown
  if (!Array.isArray(list)) throw new HooksUnavailable('GitHub sent a list of deliveries that is not a list')
  const page: HookDelivery[] = []
  let unread = 0
  for (const raw of list as Record<string, unknown>[]) {
    const at = new Date(typeof raw?.delivered_at === 'string' ? raw.delivered_at : NaN)
    if (
      typeof raw?.id !== 'string' || !/^\d+$/.test(raw.id) ||
      typeof raw.guid !== 'string' || !raw.guid || Number.isNaN(at.getTime())
    ) {
      unread += 1
      continue
    }
    page.push({
      id: raw.id,
      guid: raw.guid,
      deliveredAt: at,
      statusCode: typeof raw.status_code === 'number' ? raw.status_code : 0,
      status: typeof raw.status === 'string' ? raw.status : 'unknown',
      event: typeof raw.event === 'string' ? raw.event : 'unknown',
      action: typeof raw.action === 'string' ? raw.action : null,
      installationId: typeof raw.installation_id === 'number' ? raw.installation_id : null,
    })
  }
  if (unread > 0) console.error(`github redelivery: ${unread} entries in GitHub's list could not be read`)
  return page
}

function nextCursor(link: string | null): string | null {
  const next = /<([^>]+)>\s*;\s*rel="next"/.exec(link ?? '')?.[1]
  return next ? new URL(next, 'https://api.github.com').searchParams.get('cursor') : null
}

const failed = (d: HookDelivery): boolean => d.statusCode < 200 || d.statusCode >= 400

/** What a pass asks for: what failed since this began here, everything GitHub
 *  still keeps, or nothing. All of them read and count everything. */
export type Asking = 'new' | 'all' | 'none'

/**
 * NEW FAILURES ARE THE DEFAULT. An event that fails from now on has nobody else to
 * bring it back, and an installation of the App is one of them: it is refused
 * while GitHub does not answer, and nothing else records it.
 *
 * The backlog is not. On the first pass it is whatever failed in the last three
 * days, all of it customers' events, and somebody should have seen how many that
 * is before it is sent.
 */
export function redeliverFrom(value: string | undefined | null): Asking {
  const raw = value?.trim().toLowerCase()
  if (!raw) return 'new'
  if (raw === '0' || raw === 'false') return 'none'
  if (raw === '1' || raw === 'true') return 'all'
  throw new Error(`AF_GITHUB_REDELIVER must be 1, 0 or unset; received ${JSON.stringify(value)}.`)
}

export interface RedeliverDeps {
  pool: Pool
  asking: Asking
  clock: Clock
  hooks: AppHooks
  holder?: string
  metrics?: Pick<ControlPlaneMetrics, 'githubDeliveries' | 'githubRedeliveryFinished'>
}

export interface RedeliverySweep {
  /** False when another replica has the lease. */
  ran: boolean
  asked: number
  recovered: number
  givenUp: number
}

interface SweepRow extends Record<string, unknown> {
  read_through: Date | string | null
  cursor: string | null
  reading_since: Date | string | null
}

interface DueRow extends Record<string, unknown> {
  delivery_id: string
  attempt_id: string
  asks: number
}

export async function sweepFailedDeliveries(deps: RedeliverDeps): Promise<RedeliverySweep> {
  const { pool, clock } = deps
  const result: RedeliverySweep = { ran: false, asked: 0, recovered: 0, givenUp: 0 }
  const now = clock.now()
  const lease = new Date(now.getTime() + SWEEP_LEASE_MS).toISOString()
  // Names this pass and not only this replica: one process can have two passes
  // running when the first is slow, and the second must not end the first's lease.
  const holder = `${deps.holder ?? 'control-plane'}/${now.getTime()}/${Math.random().toString(36).slice(2, 8)}`

  const [state] = await pool.withSweeper((db) =>
    db.execute<SweepRow>(sql`
      UPDATE github_redelivery_sweep SET holder = ${holder}, leased_until = ${lease}::timestamptz
      WHERE leased_until IS NULL OR leased_until <= ${now.toISOString()}::timestamptz
      RETURNING read_through, cursor, reading_since`),
  )
  if (!state) {
    await measure(deps)
    return result
  }
  result.ran = true

  let problem: string | null = null
  try {
    await readLog(deps, state, now, holder)
    result.recovered = await settleHandled(deps)
    result.givenUp += await giveUpOnOld(deps)
    if (deps.asking !== 'none') await askForDue(deps, result)
  } catch (err) {
    problem = err instanceof Error ? err.message : String(err)
    throw err
  } finally {
    await pool.withSweeper((db) =>
      db.execute(sql`
        UPDATE github_redelivery_sweep
        SET leased_until = NULL, asking = ${deps.asking}, last_error = ${problem?.slice(0, 300) ?? null},
            last_finished_at = CASE WHEN ${problem === null} THEN ${clock.now().toISOString()}::timestamptz
                                    ELSE last_finished_at END
        WHERE holder = ${holder}`),
    )
    await measure(deps)
  }
  return result
}

/** How long a delivery that was given up on goes on being counted. */
export const GIVEN_UP_SHOWN_MS = 7 * 24 * HOUR_MS

/** Every replica measures, also one that did not get the lease, or its gauges
 *  would go on saying what was true when it last had it. */
async function measure(deps: RedeliverDeps): Promise<void> {
  if (!deps.metrics) return
  const now = deps.clock.now()
  const [row] = await deps.pool.withSweeper((db) =>
    db.execute<{ waiting: number; given_up: number; finished: number }>(sql`
      SELECT count(*) FILTER (WHERE state = 'waiting' AND asks > 0)::int AS waiting,
             count(*) FILTER (WHERE state = 'given_up' AND settled_at >= ${new Date(
               now.getTime() - GIVEN_UP_SHOWN_MS,
             ).toISOString()}::timestamptz)::int AS given_up,
             (SELECT coalesce(extract(epoch FROM last_finished_at), 0)::float8
              FROM github_redelivery_sweep) AS finished
      FROM github_redeliveries`),
  )
  if (!row) return
  deps.metrics.githubDeliveries.set(Number(row.waiting), { state: 'waiting' })
  deps.metrics.githubDeliveries.set(Number(row.given_up), { state: 'given_up' })
  deps.metrics.githubRedeliveryFinished.set(Number(row.finished))
}

/** Reads GitHub's log from the newest entry back to where the last complete
 *  reading began, and stores every failure on the way. */
async function readLog(deps: RedeliverDeps, state: SweepRow, now: Date, holder: string): Promise<void> {
  const oldest = now.getTime() - DELIVERY_RETENTION_MS
  const until = state.read_through
    ? Math.max(oldest, new Date(state.read_through).getTime() - OVERLAP_MS)
    : oldest
  // An unfinished reading is finished before a new one begins, or a busy App
  // would read its newest pages on every pass and never reach the older ones.
  let cursor = state.cursor
  let since = cursor && state.reading_since ? new Date(state.reading_since) : now

  for (let pages = 0; pages < PAGES_PER_PASS; pages += 1) {
    const got = await deps.hooks.deliveries(cursor)
    if (got === null) {
      // The place it had reached no longer exists over there. Begin again.
      cursor = null
      since = now
      continue
    }
    const failures = got.page.filter((d) => failed(d) && d.deliveredAt.getTime() >= oldest)
    const done = got.next === null || got.page.some((d) => d.deliveredAt.getTime() < until)
    cursor = done ? null : got.next
    // The failures and the place reached are written together, so a pass that
    // dies here repeats a page and never skips one.
    await deps.pool.withSweeper(async (db) => {
      for (const d of failures) {
        await db.execute(sql`
          INSERT INTO github_redeliveries
            (delivery_id, attempt_id, installation_id, event, action, first_failed_at, last_status, next_ask_at)
          VALUES (${d.guid}, ${d.id}, ${d.installationId}, ${d.event}, ${d.action}, ${d.deliveredAt.toISOString()}::timestamptz,
                  ${`${d.statusCode} ${d.status}`.slice(0, 200)}, ${now.toISOString()}::timestamptz)
          ON CONFLICT (delivery_id) DO UPDATE SET
            first_failed_at = least(github_redeliveries.first_failed_at, EXCLUDED.first_failed_at),
            attempt_id = CASE WHEN EXCLUDED.attempt_id::numeric > github_redeliveries.attempt_id::numeric
                              THEN EXCLUDED.attempt_id ELSE github_redeliveries.attempt_id END,
            last_status = CASE WHEN EXCLUDED.attempt_id::numeric > github_redeliveries.attempt_id::numeric
                               THEN EXCLUDED.last_status ELSE github_redeliveries.last_status END`)
      }
      await db.execute(sql`
        UPDATE github_redelivery_sweep SET
          cursor = ${cursor},
          reading_since = ${cursor ? since.toISOString() : null}::timestamptz,
          read_through = CASE WHEN ${done} THEN ${since.toISOString()}::timestamptz ELSE read_through END
        WHERE holder = ${holder}`)
    })
    if (done) return
  }
}

/** What the ledger has as handled is not missing, whoever brought it back. That
 *  includes one that was given up on and then sent again by a person. */
async function settleHandled(deps: RedeliverDeps): Promise<number> {
  const rows = await deps.pool.withSweeper((db) =>
    db.execute<{ delivery_id: string }>(sql`
      UPDATE github_redeliveries r
      SET state = 'recovered', reason = NULL, settled_at = ${deps.clock.now().toISOString()}::timestamptz
      FROM github_deliveries d
      WHERE d.delivery_id = r.delivery_id AND d.handled_at IS NOT NULL AND r.state <> 'recovered'
      RETURNING r.delivery_id`),
  )
  return rows.length
}

async function giveUpOnOld(deps: RedeliverDeps): Promise<number> {
  const now = deps.clock.now()
  const rows = await deps.pool.withSweeper((db) =>
    db.execute<{ delivery_id: string }>(sql`
      UPDATE github_redeliveries
      SET state = 'given_up', settled_at = ${now.toISOString()}::timestamptz,
          reason = CASE WHEN asks >= ${ASK_AGAIN_AFTER_MS.length}
                        THEN 'It failed every time GitHub sent it.'
                        WHEN asks = 0 AND ${deps.asking}::text = 'none'
                        THEN 'It was only counted, because asking is turned off.'
                        WHEN asks = 0 AND ${deps.asking}::text = 'new'
                             AND first_failed_at < (SELECT asks_from FROM github_redelivery_sweep)
                        THEN 'It was only counted, because it failed before this control plane began to ask.'
                        ELSE 'GitHub no longer keeps it, so it cannot be sent again.' END
      WHERE state = 'waiting'
        AND (first_failed_at < ${new Date(now.getTime() - DELIVERY_RETENTION_MS).toISOString()}::timestamptz
             OR (asks >= ${ASK_AGAIN_AFTER_MS.length} AND next_ask_at <= ${now.toISOString()}::timestamptz))
      RETURNING delivery_id`),
  )
  return rows.length
}

async function askForDue(deps: RedeliverDeps, result: RedeliverySweep): Promise<void> {
  // Oldest first, so events come back in the order they happened.
  const due = await deps.pool.withSweeper((db) =>
    db.execute<DueRow>(sql`
      SELECT delivery_id, attempt_id, asks FROM (
        SELECT r.delivery_id, r.attempt_id, r.asks, r.first_failed_at,
               row_number() OVER (
                 PARTITION BY r.installation_id ORDER BY r.first_failed_at, r.delivery_id) AS turn
        FROM github_redeliveries r LEFT JOIN github_deliveries d ON d.delivery_id = r.delivery_id
        WHERE r.state = 'waiting' AND r.next_ask_at <= ${deps.clock.now().toISOString()}::timestamptz
          -- In here and not around it, or the old ones would use up the turns.
          AND (${deps.asking}::text = 'all'
               OR r.first_failed_at >= (SELECT asks_from FROM github_redelivery_sweep))
          -- Somebody may still be handling it. Asked for now, it would be told to
          -- come back, and that would be one of its attempts spent on nothing.
          AND (d.received_at IS NULL OR d.failed_at IS NOT NULL OR d.received_at <= ${new Date(
            deps.clock.now().getTime() - CLAIM_TAKEOVER_MS,
          ).toISOString()}::timestamptz)) due
      WHERE turn <= ${ASKS_PER_INSTALLATION}
      ORDER BY first_failed_at, delivery_id
      LIMIT ${ASKS_PER_PASS}`),
  )
  for (const row of due) {
    const now = deps.clock.now()
    const asks = Number(row.asks)
    const wait = ASK_AGAIN_AFTER_MS[Math.min(asks, ASK_AGAIN_AFTER_MS.length - 1)]!
    // Counted before asking. A process that dies in between has spent one
    // attempt, and the other order could ask without end.
    const mine = await deps.pool.withSweeper((db) =>
      db.execute<{ delivery_id: string }>(sql`
        UPDATE github_redeliveries
        SET asks = asks + 1, last_asked_at = ${now.toISOString()}::timestamptz,
            next_ask_at = ${new Date(now.getTime() + wait).toISOString()}::timestamptz
        WHERE delivery_id = ${row.delivery_id} AND state = 'waiting' AND asks = ${asks}
        RETURNING delivery_id`),
    )
    if (mine.length === 0) continue
    let answer: 'accepted' | 'gone'
    try {
      answer = await deps.hooks.redeliver(row.attempt_id)
    } catch (err) {
      // GitHub refused every request alike, or did not answer. That is not this
      // delivery failing, so it does not cost one of its attempts.
      await deps.pool.withSweeper((db) =>
        db.execute(sql`
          UPDATE github_redeliveries SET asks = ${asks}
          WHERE delivery_id = ${row.delivery_id} AND asks = ${asks + 1} AND state = 'waiting'`),
      )
      throw err
    }
    if (answer === 'accepted') {
      result.asked += 1
      continue
    }
    await deps.pool.withSweeper((db) =>
      db.execute(sql`
        UPDATE github_redeliveries
        SET state = 'given_up', settled_at = ${now.toISOString()}::timestamptz,
            reason = 'GitHub refused to send it again.'
        WHERE delivery_id = ${row.delivery_id} AND state = 'waiting'`),
    )
    result.givenUp += 1
  }
}
