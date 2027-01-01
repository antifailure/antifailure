// The timer of a repository, and where its results are sent.
//
// Everything is about one repository, and the repository is looked up inside the
// caller's organization before anything else happens. One that belongs to somebody
// else gets the answer that one that does not exist gets.
//
// An address goes in and never comes out. `get` selects its columns by name and
// the sealed ones are not among them. The secret that signs a plain webhook is
// answered once, by the call that made it.

import { randomUUID } from 'node:crypto'
import { z } from 'zod'
import { TRPCError } from '@trpc/server'
import { sql } from 'drizzle-orm'
import type { Db } from '@antifailure/db'
import { router, orgProcedure, audit, type OrgContext } from '../trpc.ts'
import { permits } from '../permissions.ts'
import { AddressRefused } from '../alerts/address.ts'
import { canonicalTimeZone, nextFireAt } from '../alerts/schedule.ts'
import {
  enqueue, lockAlerts, MAX_ORG_CHANNELS, MAX_ORG_TIMERS, runsUrl, sealDestination, sendsTo, stoppedBecause,
} from '../alerts/store.ts'
import { workflowFile } from './dispatch.ts'

/** Channels one repository may have. */
const MAX_CHANNELS = 10

const repository = z.string().min(1).max(255)

const refuse = (code: 'BAD_REQUEST' | 'CONFLICT' | 'NOT_FOUND' | 'PRECONDITION_FAILED', message: string): TRPCError =>
  new TRPCError({ code, message })

/** Before anything is added or sent: one at a time for an organization, and not
 *  while it is suspended or being deleted. */
async function openForChanges(db: Db, c: OrgContext): Promise<void> {
  const { orgId } = c.actor
  await lockAlerts(db, orgId)
  const why = await stoppedBecause(db, orgId, c.hostedRequiredPlan)
  if (why !== null) throw refuse('PRECONDITION_FAILED', `${why} Its timers and alerts cannot be changed.`)
}

async function repositoryNamed(db: Db, fullName: string): Promise<{ id: string; default_branch: string }> {
  const [row] = await db.execute<{ id: string; default_branch: string }>(sql`
    SELECT id, default_branch FROM repositories WHERE full_name = ${fullName}`)
  if (!row) throw refuse('NOT_FOUND', `No repository named ${fullName} in this organization.`)
  return row
}

export interface AlertSettings {
  repository: string
  defaultBranch: string
  /** False when this installation has no sealing key, so no address can be kept. */
  canStoreAddress: boolean
  canSendMail: boolean
  timer: {
    time: string
    timeZone: string
    workflows: string[]
    workflowFile: string
    nextAt: string
  } | null
  runs: {
    id: string
    dueAt: string
    state: string
    verdict: string | null
    detail: string | null
    /** Whether its job reported that it began. */
    started: boolean
  }[]
  channels: {
    id: string
    kind: 'slack' | 'webhook' | 'mail'
    /** The branch it was set to, or null for the default branch. */
    branch: string | null
    host: string | null
    last4: string | null
    person: string | null
    lastMessage: { state: string; error: string | null; at: string } | null
  }[]
  /** Workflows this repository has reported, to choose from. */
  knownWorkflows: string[]
}

const iso = (value: Date | string): string => new Date(value).toISOString()

/** A minute of the day on a clock, such as 02:30. */
const clock = (minute: number): string =>
  `${String(Math.floor(minute / 60)).padStart(2, '0')}:${String(minute % 60).padStart(2, '0')}`

export const alertsRouter = router({
  get: orgProcedure('environments.view')
    .input(z.object({ repository }))
    .query(async ({ ctx, input }): Promise<AlertSettings> => {
      const c = ctx as OrgContext
      return c.pool.withTenant(c.tenant, async (db) => {
        const repo = await repositoryNamed(db, input.repository)
        const [timer] = await db.execute<{
          at_minute: number; time_zone: string; workflows: string[]; workflow_file: string
          next_fire_at: Date | string
        }>(sql`
          SELECT at_minute, time_zone, workflows, workflow_file, next_fire_at
          FROM check_schedules WHERE repository_id = ${repo.id}`)
        const runs = await db.execute<{
          id: string; due_at: Date | string; state: string; verdict: string | null; detail: string | null
          started: boolean
        }>(sql`
          SELECT id, due_at, state, verdict, detail, started_at IS NOT NULL AS started FROM scheduled_check_runs
          WHERE repository_id = ${repo.id} ORDER BY due_at DESC LIMIT 7`)
        const channels = await db.execute<{
          id: string; kind: 'slack' | 'webhook' | 'mail'; branch: string | null; host: string | null
          last4: string | null; person: string | null; message_state: string | null
          last_error: string | null; message_at: Date | string | null
        }>(sql`
          SELECT c.id, c.kind, c.branch, c.host, c.last4,
                 coalesce(u.name, u.github_login) AS person,
                 m.state AS message_state, m.last_error, coalesce(m.sent_at, m.created_at) AS message_at
          FROM alert_channels c
          LEFT JOIN users u ON u.id = c.user_id
          LEFT JOIN LATERAL (
            SELECT state, last_error, sent_at, created_at FROM alert_messages
            WHERE channel_id = c.id AND (state <> 'waiting' OR attempts > 0)
            ORDER BY seq DESC LIMIT 1
          ) m ON true
          WHERE c.repository_id = ${repo.id} ORDER BY c.created_at, c.id`)
        const known = await db.execute<{ workflow: string }>(sql`
          SELECT DISTINCT v.workflow FROM verdicts v
          JOIN runs r ON r.id = v.run_id JOIN environments e ON e.id = r.environment_id
          WHERE e.repository_id = ${repo.id}
            AND v.created_at > ${new Date(c.clock.now().getTime() - 90 * 86_400_000).toISOString()}::timestamptz
          ORDER BY v.workflow LIMIT 50`)
        return {
          repository: input.repository,
          defaultBranch: repo.default_branch,
          canStoreAddress: Boolean(c.keyring),
          canSendMail: c.mailer !== null,
          timer: timer ? {
            time: clock(timer.at_minute),
            timeZone: timer.time_zone,
            workflows: timer.workflows,
            workflowFile: timer.workflow_file,
            nextAt: iso(timer.next_fire_at),
          } : null,
          runs: runs.map((r) => ({
            id: r.id, dueAt: iso(r.due_at), state: r.state, verdict: r.verdict, detail: r.detail, started: r.started,
          })),
          channels: channels.map((ch) => ({
            id: ch.id, kind: ch.kind, branch: ch.branch, host: ch.host, last4: ch.last4, person: ch.person,
            lastMessage: ch.message_state === null ? null
              : { state: ch.message_state, error: ch.last_error, at: iso(ch.message_at!) },
          })),
          knownWorkflows: known.map((k) => k.workflow),
        }
      })
    }),

  setTimer: orgProcedure('organization.settings').meta({ alsoInRepository: 'agents.run' })
    .input(z.object({
      repository,
      /** On the clock of timeZone, such as 02:30. */
      time: z.string().regex(/^([01]\d|2[0-3]):[0-5]\d$/, 'a time such as 02:30'),
      timeZone: z.string().max(64).refine(
        (name) => canonicalTimeZone(name) !== null, 'the name of a time zone, such as Europe/Berlin'),
      /** Names out of the manifest. Empty means all of them. The workflow file
       *  takes them as one list with commas, so a name cannot have one in it. */
      workflows: z.array(z.string().trim().min(1).max(200).regex(/^[^,]*$/, 'a name without a comma')).max(50).default([]),
      workflowFile: workflowFile,
      seen: z.object({
        time: z.string().max(5), timeZone: z.string().max(64),
        workflows: z.array(z.string().max(200)).max(50), workflowFile: z.string().max(100),
      }).nullable().optional().describe(
        'What was saved when you looked, or null for no timer. If something else is saved by now, ' +
        'the call is refused with CONFLICT. Leave it out to save anyway.'),
    }))
    .mutation(async ({ ctx, input }) => {
      const c = ctx as OrgContext
      // The timer starts what the button on the Runs page starts, and a custom role
      // can have the settings without that. The worker asks again each time.
      const { orgId, userId, role } = c.actor
      if (!await permits({ orgId, userId, role, permission: 'agents.run', repository: input.repository })) {
        throw new TRPCError({
          code: 'FORBIDDEN', message: 'This needs the agents.run permission, which your role does not have.',
        })
      }
      const atMinute = Number(input.time.slice(0, 2)) * 60 + Number(input.time.slice(3))
      const now = c.clock.now()
      const timeZone = canonicalTimeZone(input.timeZone)!
      const nextAt = nextFireAt(atMinute, timeZone, now)
      return c.pool.withTenant(c.tenant, async (db) => {
        await openForChanges(db, c)
        const repo = await repositoryNamed(db, input.repository)
        if (input.seen !== undefined) {
          const [now] = await db.execute<{
            at_minute: number; time_zone: string; workflows: string[]; workflow_file: string
          }>(sql`
            SELECT at_minute, time_zone, workflows, workflow_file
            FROM check_schedules WHERE repository_id = ${repo.id} FOR UPDATE`)
          const { seen } = input
          const same = !now || !seen ? !now && !seen
            : clock(now.at_minute) === seen.time && now.time_zone === seen.timeZone &&
              now.workflow_file === seen.workflowFile &&
              JSON.stringify(now.workflows) === JSON.stringify(seen.workflows)
          if (!same) {
            throw refuse('CONFLICT', 'Somebody changed this timer after you opened it, so nothing was saved. Look at what is saved now.')
          }
        }
        const [others] = await db.execute<{ n: number }>(sql`
          SELECT count(*)::int AS n FROM check_schedules
          WHERE org_id = ${c.actor.orgId} AND repository_id <> ${repo.id}`)
        if (others!.n >= MAX_ORG_TIMERS) {
          throw refuse('PRECONDITION_FAILED', `An organization can have ${MAX_ORG_TIMERS} timers. Turn one off first.`)
        }
        await db.execute(sql`
          INSERT INTO check_schedules
            (org_id, repository_id, at_minute, time_zone, workflows, workflow_file,
             next_fire_at, created_by)
          VALUES (${c.actor.orgId}, ${repo.id}, ${atMinute}, ${timeZone},
                  ${sql.param(input.workflows)}::text[], ${input.workflowFile},
                  ${nextAt.toISOString()}::timestamptz, ${c.actor.userId})
          ON CONFLICT (repository_id) DO UPDATE SET
            at_minute = EXCLUDED.at_minute, time_zone = EXCLUDED.time_zone,
            workflows = EXCLUDED.workflows, workflow_file = EXCLUDED.workflow_file,
            next_fire_at = EXCLUDED.next_fire_at,
            created_by = EXCLUDED.created_by, updated_at = ${now.toISOString()}::timestamptz`)
        await audit(db, c, {
          action: 'alerts.timer_set', targetType: 'repository', targetId: input.repository,
          detail: {
            time: input.time, timeZone, workflows: input.workflows,
          },
        })
        return { nextAt: nextAt.toISOString(), timeZone }
      })
    }),

  removeTimer: orgProcedure('organization.settings')
    .input(z.object({ repository }))
    .mutation(async ({ ctx, input }) => {
      const c = ctx as OrgContext
      return c.pool.withTenant(c.tenant, async (db) => {
        const repo = await repositoryNamed(db, input.repository)
        const gone = await db.execute(sql`
          DELETE FROM check_schedules WHERE repository_id = ${repo.id} RETURNING id`)
        if (gone.length > 0) {
          await audit(db, c, {
            action: 'alerts.timer_removed', targetType: 'repository', targetId: input.repository,
          })
        }
        return { removed: gone.length > 0 }
      })
    }),

  addChannel: orgProcedure('organization.settings')
    .input(z.object({
      repository,
      kind: z.enum(['slack', 'webhook', 'mail']),
      /** For slack and webhook. */
      address: z.string().max(2000).optional(),
      /** For mail: a member of this organization. */
      userId: z.string().uuid().optional(),
      /** Absent means the default branch. */
      branch: z.string().trim().min(1).max(255).optional(),
    }))
    .mutation(async ({ ctx, input }) => {
      const c = ctx as OrgContext
      const id = randomUUID()
      let sealed: ReturnType<typeof sealDestination> | null = null
      if (input.kind === 'mail') {
        if (!c.mailer) {
          throw refuse('PRECONDITION_FAILED', 'This installation cannot send mail. Set AF_MAIL_FROM on the server first.')
        }
        if (!input.userId) throw refuse('BAD_REQUEST', 'Choose the person who gets the mail.')
      } else {
        if (!c.keyring) {
          throw refuse('PRECONDITION_FAILED',
            'This installation cannot keep an address safely. Set AF_PROVIDER_KEY_SECRET on the server first.')
        }
        if (!input.address?.trim()) throw refuse('BAD_REQUEST', 'Enter the address to send to.')
        try {
          sealed = sealDestination(c.keyring, c.actor.orgId, id, input.kind, input.address)
        } catch (err) {
          if (err instanceof AddressRefused) throw refuse('BAD_REQUEST', err.message)
          throw err
        }
      }
      return c.pool.withTenant(c.tenant, async (db) => {
        await openForChanges(db, c)
        const repo = await repositoryNamed(db, input.repository)
        const [count] = await db.execute<{ here: number; all: number }>(sql`
          SELECT count(*) FILTER (WHERE repository_id = ${repo.id})::int AS here, count(*)::int AS all
          FROM alert_channels WHERE org_id = ${c.actor.orgId}`)
        if (count!.here >= MAX_CHANNELS) {
          throw refuse('PRECONDITION_FAILED', `A repository can have ${MAX_CHANNELS} places to send results. Remove one first.`)
        }
        if (count!.all >= MAX_ORG_CHANNELS) {
          throw refuse('PRECONDITION_FAILED', `An organization can have ${MAX_ORG_CHANNELS} places to send results. Remove one first.`)
        }
        if (input.kind === 'mail') {
          const member = await db.execute(sql`SELECT 1 FROM members WHERE user_id = ${input.userId!}::uuid`)
          if (member.length === 0) throw refuse('BAD_REQUEST', 'This person is not a member of this organization.')
        }
        // Twice the same would get every message twice.
        const there = await db.execute<{
          id: string; ciphertext: Buffer; nonce: Buffer; key_version: string
        }>(sql`
          SELECT id, ciphertext, nonce, key_version FROM alert_channels
          WHERE repository_id = ${repo.id} AND kind = ${input.kind}
            AND coalesce(branch, ${repo.default_branch}) = ${input.branch ?? repo.default_branch}
            AND CASE WHEN kind = 'mail' THEN user_id = ${input.userId ?? null}::uuid
                     ELSE host = ${sealed?.host ?? null} AND last4 = ${sealed?.last4 ?? null} END`)
        if (there.some((row) => input.kind === 'mail' || sendsTo(c.keyring!, c.actor.orgId, row, input.address!))) {
          throw refuse('CONFLICT', input.kind === 'mail'
            ? 'This person already gets the results of this branch.'
            : 'This address already gets the results of this branch.')
        }
        await db.execute(sql`
          INSERT INTO alert_channels
            (id, org_id, repository_id, kind, branch, user_id, host, last4,
             ciphertext, nonce, key_version, fingerprint, created_by, created_at)
          VALUES (${id}, ${c.actor.orgId}, ${repo.id}, ${input.kind}, ${input.branch ?? null},
                  ${input.kind === 'mail' ? input.userId! : null}, ${sealed?.host ?? null},
                  ${sealed?.last4 ?? null}, ${sealed?.ciphertext ?? null}, ${sealed?.nonce ?? null},
                  ${sealed?.keyVersion ?? null}, ${sealed?.fingerprint ?? null}, ${c.actor.userId},
                  ${c.clock.now().toISOString()}::timestamptz)`)
        await audit(db, c, {
          action: 'alerts.channel_added', targetType: 'alert_channel', targetId: id,
          detail: { repository: input.repository, kind: input.kind, host: sealed?.host ?? null, branch: input.branch ?? null },
        })
        return { id, signingSecret: sealed?.secret ?? null, host: sealed?.host ?? null, last4: sealed?.last4 ?? null }
      })
    }),

  removeChannel: orgProcedure('organization.settings')
    .input(z.object({ id: z.string().uuid() }))
    .mutation(async ({ ctx, input }) => {
      const c = ctx as OrgContext
      return c.pool.withTenant(c.tenant, async (db) => {
        // What waits to be sent to it goes with it.
        const [gone] = await db.execute<{ kind: string; host: string | null }>(sql`
          DELETE FROM alert_channels WHERE id = ${input.id}::uuid RETURNING kind, host`)
        if (!gone) throw refuse('NOT_FOUND', 'There is no such place to send results in this organization.')
        await audit(db, c, {
          action: 'alerts.channel_removed', targetType: 'alert_channel', targetId: input.id,
          detail: { kind: gone.kind, host: gone.host },
        })
        return { removed: true }
      })
    }),

  /** Puts a test message in the queue, behind whatever waits there. So it goes the
   *  way a real one goes and proves the same things. */
  testChannel: orgProcedure('organization.settings')
    .input(z.object({ id: z.string().uuid() }))
    .mutation(async ({ ctx, input }) => {
      const c = ctx as OrgContext
      return c.pool.withTenant(c.tenant, async (db) => {
        await openForChanges(db, c)
        const [channel] = await db.execute<{ repository: string; branch: string; waiting: boolean }>(sql`
          SELECT r.full_name AS repository, coalesce(c.branch, r.default_branch) AS branch,
                 EXISTS (SELECT 1 FROM alert_messages m
                         WHERE m.channel_id = c.id AND m.state = 'waiting') AS waiting
          FROM alert_channels c JOIN repositories r ON r.id = c.repository_id
          WHERE c.id = ${input.id}::uuid
          FOR UPDATE OF c`)
        if (!channel) throw refuse('NOT_FOUND', 'There is no such place to send results in this organization.')
        if (channel.waiting) {
          throw refuse('PRECONDITION_FAILED', 'A message is already waiting to be sent there. Wait for that one.')
        }
        await enqueue(db, c.actor.orgId, input.id, c.clock.now(), {
          type: 'test', repository: channel.repository, branch: channel.branch,
          started_failing: [], still_failing: [], good_again: [], url: runsUrl(c.appBaseUrl),
        })
        await audit(db, c, {
          action: 'alerts.channel_tested', targetType: 'alert_channel', targetId: input.id,
        })
        return { queued: true }
      })
    }),
})
