// The worker behind the timer and the alerts.
//
// TWO LOOPS, BECAUSE ONE WAITS FOR STRANGERS. The first writes a run for each timer
// that is due, asks GitHub to start it, and gives up on runs that never reported.
// The second works out what each channel is owed and sends what is waiting. A
// receiver is a customer's own server and may take ten seconds to say nothing, so
// nothing in the first loop waits for the second.
//
// Inside the second, one organization cannot use up the time of the others. A few
// are served at once, each for a limited time, and what is left is for the next
// pass. A channel that did not take a message is left alone for longer each time,
// and the messages behind that one wait with it.
//
// Everything the worker needs to remember is a row, so a server that stops in the
// middle is continued by the next one, and two servers at once share the work
// through row locks.
//
// A run may be asked for twice, and a message may be sent twice, in one case only:
// the server stopped between the call and the note that it was made. The other
// choice is that it may not happen at all. A second run reports against the same
// row and changes nothing, and a second message carries the same id.
//
// An organization that is suspended or being deleted is looked up in the
// transaction of every step, so nothing is started and nothing is sent for it.

import { TRPCError } from '@trpc/server'
import { sql } from 'drizzle-orm'
import type { Db, Pool } from '@antifailure/db'
import { GitHubUnavailable, type GitHubClient } from '../auth/github.ts'
import type { Mailer } from '../auth/mail.ts'
import type { Clock } from '../clock.ts'
import type { HostedRequiredPlan } from '../hosted.ts'
import { permits, type Role } from '../permissions.ts'
import type { Keyring } from '../providers/seal.ts'
import {
  dispatch, installationFor, refuseOverLimits, refuseWhileFrozen, type Acting,
} from '../routers/dispatch.ts'
import { mailMessage, slackPayload, webhookPayload, type AlertBody } from './message.ts'
import { nextFireAt } from './schedule.ts'
import { engineRunId, START_WAIT_MS } from './scheduled.ts'
import { SendFailed, signatureOf, type Sender } from './send.ts'
import {
  evaluate, openDestination, runsUrl, stoppedBecause, type ChannelKind, type ChannelRow,
} from './store.ts'

const POLL_MS = 15_000
/** How long one server holds a run or a message while it makes a call. */
const LEASE_MS = 2 * 60_000
/** The same while it asks GitHub to start a run. The calls for one start can take
 *  ten minutes before they fail, and a second server that began in that time would
 *  start the run twice. */
const START_LEASE_MS = 15 * 60_000
/** A timer that is found later than this is not run. It is told instead. */
export const LATEST_START_MS = 6 * 60 * 60 * 1000
const START_ATTEMPTS = 5
/** How long a message is tried for. */
export const KEEP_TRYING_MS = 24 * 60 * 60 * 1000
/** Organizations served at once by each loop. Every one of them may hold a
 *  database connection, and the requests of the console need some too. */
const ORGS_AT_ONCE = 4
/** Channels of one organization that are sent to at once. */
const CHANNELS_AT_ONCE = 3
/** How long one organization is served in one pass before the next one is. Nothing
 *  new is begun after it, and what is under way ends by its own timeout. */
export const BUDGET_MS = 20_000

export interface AlertDeps {
  pool: Pool
  clock: Clock
  github: GitHubClient
  send: Sender
  /** Null when this installation has no sealing key, and then no address can be
   *  stored or opened. */
  keyring: Keyring | null
  /** Null when this installation sends no mail. */
  mailer: Mailer | null
  hostedRequiredPlan: HostedRequiredPlan | null
  consoleBase: string | null
  log?: (message: string, error: unknown) => void
  /** Set by the loop that sends, and aborted when the server stops. */
  stopping?: AbortSignal
}

const later = (now: Date, ms: number): string => new Date(now.getTime() + ms).toISOString()
/** Half a minute, then twice as long each time, up to half an hour. */
const backoff = (attempts: number): number =>
  Math.min(30_000 * 2 ** Math.max(0, attempts - 1), 30 * 60_000)

type Step = (deps: AlertDeps, orgId: string, go: () => boolean) => Promise<void>

/** Runs `work` for every item, at most `limit` at a time, while `go` allows it. */
async function atOnce<T>(items: T[], limit: number, go: () => boolean, work: (item: T) => Promise<void>): Promise<void> {
  const left = [...items]
  await Promise.all(Array.from({ length: Math.min(limit, left.length) }, async () => {
    while (left.length > 0 && go()) await work(left.shift()!)
  }))
}

async function serve(deps: AlertDeps, orgs: { org_id: string }[], steps: Step[], signal?: AbortSignal): Promise<void> {
  await atOnce([...orgs], ORGS_AT_ONCE, () => !signal?.aborted, async ({ org_id: orgId }) => {
    const until = deps.clock.monotonicMs() + BUDGET_MS
    const go = (): boolean => !signal?.aborted && deps.clock.monotonicMs() < until
    // One organization's trouble must not keep the others from being served, and
    // one step's must not keep the next step from running.
    for (const step of steps) {
      try {
        await step(deps, orgId, go)
      } catch (err) {
        (deps.log ?? console.error)(`alerts: ${step.name} failed for organization ${orgId}`, err)
      }
    }
  })
}

/** One pass over the timers that are due and the runs that are open. */
export async function runTimersOnce(deps: AlertDeps, signal?: AbortSignal): Promise<void> {
  const at = deps.clock.now().toISOString()
  const orgs = await deps.pool.withSweeper((db) => db.execute<{ org_id: string }>(sql`
    SELECT org_id FROM check_schedules WHERE next_fire_at <= ${at}::timestamptz
    UNION SELECT org_id FROM scheduled_check_runs
      WHERE state IN ('starting', 'asked', 'running') AND look_at <= ${at}::timestamptz`))
  await serve(deps, orgs, [fireDue, startRuns, giveUpOnSilentRuns], signal)
}

/** One pass over the channels: what each is owed, and what is waiting for it. */
export async function runAlertsOnce(deps: AlertDeps, signal?: AbortSignal): Promise<void> {
  const orgs = await deps.pool.withSweeper((db) => db.execute<{ org_id: string }>(sql`
    SELECT DISTINCT org_id FROM alert_channels`))
  await serve({ ...deps, stopping: signal }, orgs, [evaluateChannels, sendWaiting], signal)
}

// ---------------------------------------------------------------------------
// The timer
// ---------------------------------------------------------------------------

async function fireDue(deps: AlertDeps, orgId: string): Promise<void> {
  const now = deps.clock.now()
  await deps.pool.withTenant({ orgId }, async (db) => {
    const stopped = await stoppedBecause(db, orgId, deps.hostedRequiredPlan)
    const due = await db.execute<{
      id: string; repository_id: string; at_minute: number; time_zone: string; workflows: string[]
      workflow_file: string; created_by: string | null; next_fire_at: Date | string; default_branch: string; archived: boolean
    }>(sql`
      SELECT s.id, s.repository_id, s.at_minute, s.time_zone, s.workflows, s.workflow_file,
             s.created_by, s.next_fire_at, r.default_branch, r.archived_at IS NOT NULL AS archived
      FROM check_schedules s JOIN repositories r ON r.id = s.repository_id
      WHERE s.next_fire_at <= ${now.toISOString()}::timestamptz
      FOR UPDATE OF s SKIP LOCKED`)
    for (const s of due) {
      const dueAt = new Date(s.next_fire_at)
      let after = now
      // The timer moves on all the same, so that nothing is due in a heap on the
      // day a suspension is lifted.
      if (!s.archived && stopped === null) {
        // The run is written in the transaction that moves the timer on. So a
        // timer never moves without a run, and never writes two for one time.
        const missed = now.getTime() - dueAt.getTime() > LATEST_START_MS
        // After an outage of days the last time can still be early enough to start.
        // The timer stops at it, and the next pass takes it. One millisecond more,
        // because a time exactly that late is not missed.
        if (missed) after = new Date(now.getTime() - LATEST_START_MS - 1)
        await db.execute(sql`
          INSERT INTO scheduled_check_runs
            (org_id, repository_id, schedule_id, due_at, branch, workflows, workflow_file, set_by,
             state, detail, look_at)
          VALUES (${orgId}, ${s.repository_id}, ${s.id}, ${dueAt.toISOString()}::timestamptz,
                  ${s.default_branch}, ${sql.param(s.workflows)}::text[], ${s.workflow_file}, ${s.created_by},
                  ${missed ? 'not_started' : 'starting'},
                  ${missed ? 'Antifailure was not running at that time, and found it more than six hours late.' : null},
                  ${now.toISOString()}::timestamptz)
          ON CONFLICT (schedule_id, due_at) DO NOTHING`)
      }
      await db.execute(sql`
        UPDATE check_schedules
        SET next_fire_at = ${nextFireAt(s.at_minute, s.time_zone, after).toISOString()}::timestamptz
        WHERE id = ${s.id}`)
    }
  })
}

interface Starting extends Record<string, unknown> {
  id: string
  repository_id: string
  repository: string
  branch: string
  workflows: string[]
  workflow_file: string
  attempts: number
  set_by: string | null
}

/** Takes one run that has to be started. One at a time, because the lease begins
 *  here and GitHub may be slow for the one before it. */
async function claimStart(deps: AlertDeps, orgId: string): Promise<Starting | null> {
  const now = deps.clock.now()
  return deps.pool.withTenant({ orgId }, async (db) => {
    const stopped = await stoppedBecause(db, orgId, deps.hostedRequiredPlan)
    if (stopped !== null) {
      await db.execute(sql`
        UPDATE scheduled_check_runs SET state = 'not_started', detail = ${stopped}
        WHERE state = 'starting'`)
      return null
    }
    const [run] = await db.execute<Starting>(sql`
      WITH due AS (
        SELECT id FROM scheduled_check_runs
        WHERE state = 'starting' AND look_at <= ${now.toISOString()}::timestamptz
        ORDER BY look_at LIMIT 1 FOR UPDATE SKIP LOCKED
      )
      UPDATE scheduled_check_runs s
      SET attempts = s.attempts + 1, look_at = ${later(now, START_LEASE_MS)}::timestamptz
      FROM due, repositories r WHERE s.id = due.id AND r.id = s.repository_id
      RETURNING s.id, s.repository_id, r.full_name AS repository, s.branch, s.workflows,
                s.workflow_file, s.attempts, s.set_by`)
    return run ?? null
  })
}

async function startRuns(deps: AlertDeps, orgId: string, go: () => boolean): Promise<void> {
  while (go()) {
    const run = await claimStart(deps, orgId)
    if (!run) return
    const next = await startOne(deps, orgId, run)
    await deps.pool.withTenant({ orgId }, (db) => db.execute(sql`
      UPDATE scheduled_check_runs
      SET state = ${next.state}, detail = ${next.detail?.slice(0, 1000) ?? null},
          look_at = ${later(deps.clock.now(), next.wait)}::timestamptz
      -- The engine may have reported before this line. Then it is right and this
      -- is late.
      WHERE id = ${run.id} AND state = 'starting' AND attempts = ${run.attempts}`))
  }
}

/** Whether the person who set the timer could still press the button. They can have
 *  left, have another role than on that day, or be suspended. */
async function mayStart(deps: AlertDeps, orgId: string, run: Starting): Promise<boolean> {
  const userId = run.set_by
  if (userId === null) return false
  const [member] = await deps.pool.withTenant({ orgId }, (db) => db.execute<{ role: Role }>(sql`
    SELECT m.role FROM members m JOIN users u ON u.id = m.user_id
    WHERE m.user_id = ${userId}::uuid AND u.suspended_at IS NULL`))
  return member !== undefined &&
    permits({ orgId, userId, role: member.role, permission: 'agents.run', repository: run.repository })
}

async function startOne(
  deps: AlertDeps, orgId: string, run: Starting,
): Promise<{ state: 'asked' | 'starting' | 'not_started'; detail: string | null; wait: number }> {
  const c: Acting = {
    pool: deps.pool, clock: deps.clock, github: deps.github, requestId: `timer ${run.id}`,
    actor: { orgId, userId: run.set_by }, tenant: { orgId },
  }
  try {
    if (!await mayStart(deps, orgId, run)) {
      return {
        state: 'not_started', wait: 0,
        detail: 'The person who set this timer may no longer start agent runs in this repository. ' +
          'Somebody who may has to save it again.',
      }
    }
    // The same refusals a person meets when they press the button. The one for a
    // suspended organization, or for its plan, was made when this run was claimed.
    await refuseWhileFrozen(c)
    await c.pool.withTenant(c.tenant, async (db) => {
      await refuseOverLimits(db, c, run.repository_id)
    })
    await dispatch(c, await installationFor(c), run.repository, run.workflow_file, run.branch, {
      command: 'agents',
      workflows: run.workflows.join(','),
      duration: '',
      scale: '',
      run_id: engineRunId(run.id),
    })
    return { state: 'asked', detail: null, wait: START_WAIT_MS }
  } catch (err) {
    const unavailable = err instanceof TRPCError && err.cause instanceof GitHubUnavailable ? err.cause : null
    // The answer was lost and not the request, so the run may be in the queue.
    // Its report, or the lack of one, says which.
    if (unavailable?.mayHaveActed) return { state: 'asked', detail: null, wait: START_WAIT_MS }
    const refused = err instanceof TRPCError && unavailable === null
    if (!refused && unavailable === null) {
      (deps.log ?? console.error)(`alerts: the run ${run.id} could not be started`, err)
    }
    if (!refused && run.attempts < START_ATTEMPTS) {
      return { state: 'starting', detail: null, wait: backoff(run.attempts) }
    }
    return {
      state: 'not_started', wait: 0,
      detail: err instanceof TRPCError ? err.message : 'Something went wrong inside Antifailure.',
    }
  }
}

async function giveUpOnSilentRuns(deps: AlertDeps, orgId: string): Promise<void> {
  const now = deps.clock.now().toISOString()
  await deps.pool.withTenant({ orgId }, async (db) => {
    if (await stoppedBecause(db, orgId, deps.hostedRequiredPlan) !== null) return
    await db.execute(sql`
      UPDATE scheduled_check_runs SET state = 'no_report', finished_at = ${now}::timestamptz
      WHERE state IN ('asked', 'running') AND look_at <= ${now}::timestamptz`)
  })
}

// ---------------------------------------------------------------------------
// The alerts
// ---------------------------------------------------------------------------

async function evaluateChannels(deps: AlertDeps, orgId: string, go: () => boolean): Promise<void> {
  const channels = await deps.pool.withTenant({ orgId }, (db) => db.execute<{ id: string }>(sql`
    SELECT id FROM alert_channels ORDER BY created_at, id`))
  for (const { id } of channels) {
    if (!go()) return
    await deps.pool.withTenant({ orgId }, async (db) => {
      if (await stoppedBecause(db, orgId, deps.hostedRequiredPlan) !== null) return
      // The lock is what makes the difference one server's to tell.
      const [channel] = await db.execute<ChannelRow>(sql`
        SELECT c.id, c.repository_id, r.full_name AS repository,
               coalesce(c.branch, r.default_branch) AS branch, c.created_at
        FROM alert_channels c JOIN repositories r ON r.id = c.repository_id
        WHERE c.id = ${id}::uuid AND r.archived_at IS NULL
        FOR UPDATE OF c SKIP LOCKED`)
      if (channel) await evaluate(db, orgId, channel, deps.clock.now(), runsUrl(deps.consoleBase))
    })
  }
}

interface Waiting extends Record<string, unknown> {
  id: string
  channel_id: string
  body: AlertBody
  attempts: number
  created_at: Date | string
  kind: ChannelKind
  email: string | null
  ciphertext: Buffer | null
  nonce: Buffer | null
  key_version: string | null
}

async function sendWaiting(deps: AlertDeps, orgId: string, go: () => boolean): Promise<void> {
  // The one that has waited longest first. A channel that fails gets a later time,
  // so the next pass begins with the ones this pass did not reach.
  const due = await deps.pool.withTenant({ orgId }, (db) => db.execute<{ id: string }>(sql`
    SELECT channel_id AS id FROM (
      SELECT DISTINCT ON (channel_id) channel_id, look_at, seq FROM alert_messages
      WHERE state = 'waiting' ORDER BY channel_id, seq
    ) first
    WHERE look_at <= ${deps.clock.now().toISOString()}::timestamptz ORDER BY look_at, seq`))
  await atOnce([...due], CHANNELS_AT_ONCE, go, async ({ id }) => {
    while (go() && await sendNext(deps, orgId, id));
  })
}

/** Sends the oldest message that waits for a channel. False when there is none, or
 *  when it could not be sent: the ones behind it wait for it, so that nobody reads
 *  "good again" before "failed". */
async function sendNext(deps: AlertDeps, orgId: string, channelId: string): Promise<boolean> {
  const now = deps.clock.now()
  const message = await deps.pool.withTenant({ orgId }, async (db) => {
    if (await stoppedBecause(db, orgId, deps.hostedRequiredPlan) !== null) return null
    const [claimed] = await db.execute<Waiting>(sql`
    WITH oldest AS (
      SELECT id, look_at FROM alert_messages
      WHERE channel_id = ${channelId}::uuid AND state = 'waiting' ORDER BY seq LIMIT 1
    ), claimed AS (
      SELECT m.id FROM alert_messages m JOIN oldest ON oldest.id = m.id
      WHERE m.state = 'waiting' AND m.look_at <= ${now.toISOString()}::timestamptz
      FOR UPDATE OF m SKIP LOCKED
    )
    UPDATE alert_messages m
    SET attempts = m.attempts + 1, look_at = ${later(now, LEASE_MS)}::timestamptz
    FROM claimed, alert_channels c LEFT JOIN users u ON u.id = c.user_id AND u.suspended_at IS NULL
    WHERE m.id = claimed.id AND c.id = m.channel_id
    RETURNING m.id, m.channel_id, m.body, m.attempts, m.created_at, c.kind, u.email,
              c.ciphertext, c.nonce, c.key_version`)
    return claimed ?? null
  })
  if (!message) return false

  let error: string | null = null
  try {
    await deliver(deps, orgId, message)
  } catch (err) {
    // This server is stopping. The next one sends it when the lease runs out.
    if (deps.stopping?.aborted) return false
    // Only a sentence that was written to be read is kept.
    error = err instanceof SendFailed ? err.message : 'The message could not be sent.'
    if (!(err instanceof SendFailed)) (deps.log ?? console.error)(`alerts: message ${message.id}`, err)
  }
  const after = deps.clock.now()
  const state = error === null ? 'sent'
    : after.getTime() - new Date(message.created_at).getTime() >= KEEP_TRYING_MS ? 'given_up' : 'waiting'
  await deps.pool.withTenant({ orgId }, (db) => db.execute(sql`
    UPDATE alert_messages
    SET state = ${state}, last_error = ${error?.slice(0, 500) ?? null},
        look_at = ${later(after, backoff(message.attempts))}::timestamptz,
        sent_at = ${error === null ? after.toISOString() : null}::timestamptz
    WHERE id = ${message.id} AND state = 'waiting' AND attempts = ${message.attempts}`))
  return state !== 'waiting'
}

async function deliver(deps: AlertDeps, orgId: string, m: Waiting): Promise<void> {
  if (m.kind === 'mail') {
    if (!deps.mailer) throw new SendFailed('This installation has no mail set up.')
    if (!m.email) throw new SendFailed('This person can no longer sign in, so nothing was sent.')
    try {
      await deps.mailer.send(mailMessage(m.email, m.body))
    } catch (err) {
      (deps.log ?? console.error)(`alerts: message ${m.id}`, err)
      throw new SendFailed('The mail provider did not take the message.')
    }
    return
  }
  if (!deps.keyring) throw new SendFailed('This installation has no sealing key, so the address cannot be read.')
  const to = openDestination(deps.keyring, orgId, m.channel_id, {
    ciphertext: m.ciphertext!, nonce: m.nonce!, key_version: m.key_version!,
  })
  const url = new URL(to.url)
  if (m.kind === 'slack') return deps.send({ url, body: slackPayload(m.body), signal: deps.stopping })
  const body = webhookPayload(m.id, new Date(m.created_at), m.body)
  return deps.send({
    url, body, signal: deps.stopping,
    headers: {
      'antifailure-message-id': m.id,
      'antifailure-signature': signatureOf(to.secret!, body, deps.clock.now()),
    },
  })
}

// ---------------------------------------------------------------------------
// The clock of the server
// ---------------------------------------------------------------------------

/** Starts both loops with a pass, so that what came due while the server was down
 *  does not wait. One server never runs two passes of the same loop at once, and
 *  the two loops never wait for each other. */
export function startAlertsWorker(deps: AlertDeps, pollMs = POLL_MS): { stop(): Promise<void> } {
  const stopping = new AbortController()
  const loops = [runTimersOnce, runAlertsOnce].map((pass) => {
    let active: Promise<void> | null = null
    const tick = (): void => {
      active ??= pass(deps, stopping.signal)
        .catch((err) => (deps.log ?? console.error)(`alerts: ${pass.name} could not finish`, err))
        .finally(() => { active = null })
    }
    const timer = setInterval(tick, pollMs)
    timer.unref()
    tick()
    return { timer, running: () => active }
  })
  return {
    async stop() {
      stopping.abort()
      for (const { timer } of loops) clearInterval(timer)
      await Promise.all(loops.map((loop) => loop.running()))
    },
  }
}
