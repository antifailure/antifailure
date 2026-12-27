// What a channel is told, and when.
//
// A CHANNEL IS TOLD ABOUT A DIFFERENCE. `currentState` reads what is true now, the
// newest answer of each workflow, of each rule and of the timer's run itself.
// `evaluate` compares it with what the channel was last told, writes one message
// for everything that differs, and records the new state in the same
// transaction. Nothing here reacts to an event, so there is no order of events to
// get wrong: a result that arrives twice changes nothing, a result that was there
// before the channel is found, and two failures of one workflow are one message.
//
// AN ANSWER IS A PASS OR A FAIL. A workflow that was blocked, that could not be
// judged, or that passed only on a second try leaves the state as it is. Nobody is
// told that something is good because nobody looked.

import { HOSTED_ACCESS_MESSAGE, hasHostedAccess, type HostedRequiredPlan } from '../hosted.ts'
import { sql } from 'drizzle-orm'
import type { Db } from '@antifailure/db'
import { open, seal, type Keyring } from '../providers/seal.ts'
import { hostOf, readWebhookAddress } from './address.ts'
import type { AlertBody, Change } from './message.ts'
import { newSigningSecret } from './send.ts'

/** Timers and addresses one organization may have, over all its repositories. */
export const MAX_ORG_TIMERS = 50
export const MAX_ORG_CHANNELS = 50

/**
 * Makes everything that adds or takes away an organization's timers and addresses
 * wait for each other, until the transaction ends. Two people who add the last
 * allowed one at the same moment both see room for it without this, and one that is
 * added while a deletion takes them away would be left behind.
 */
export async function lockAlerts(db: Db, orgId: string): Promise<void> {
  await db.execute(sql`SELECT pg_advisory_xact_lock(hashtextextended(${`alerts:${orgId}`}, 0))`)
}

/** Why nothing may start or be sent for an organization, or null. A suspension
 *  can be lifted, so the settings stay and nothing uses them. A deletion that is
 *  under way is the same until it takes them away. */
export async function stoppedBecause(
  db: Db, orgId: string, requiredPlan: HostedRequiredPlan | null,
): Promise<string | null> {
  const [row] = await db.execute<{ suspended: boolean; leaving: boolean; plan: string }>(sql`
    SELECT o.suspended_at IS NOT NULL AS suspended, o.plan,
           EXISTS (SELECT 1 FROM organization_deletions d
                   WHERE d.org_id = o.id AND d.cancelled_at IS NULL AND d.purged_at IS NULL) AS leaving
    FROM organizations o WHERE o.id = ${orgId}::uuid`)
  if (!row) return 'This organization is gone.'
  if (row.leaving) return 'This organization is being deleted.'
  if (row.suspended) return 'This organization is suspended.'
  return hasHostedAccess(row.plan, requiredPlan) ? null : HOSTED_ACCESS_MESSAGE
}

/** Takes away every timer and every address, with what waits to be sent there. */
export async function removeAlerts(db: Db, orgId: string): Promise<{ timers: number; channels: number }> {
  await lockAlerts(db, orgId)
  const timers = await db.execute(sql`
    DELETE FROM check_schedules WHERE org_id = ${orgId}::uuid RETURNING id`)
  const channels = await db.execute(sql`
    DELETE FROM alert_channels WHERE org_id = ${orgId}::uuid RETURNING id`)
  // A run that was written and not yet started must not start.
  await db.execute(sql`
    UPDATE scheduled_check_runs SET state = 'not_started', detail = 'This organization is being deleted.'
    WHERE org_id = ${orgId}::uuid AND state = 'starting'`)
  return { timers: timers.length, channels: channels.length }
}

export type ChannelKind = 'slack' | 'webhook' | 'mail'

// ---------------------------------------------------------------------------
// The address of a channel
// ---------------------------------------------------------------------------

interface Destination {
  url: string
  /** Signs what is sent to a plain webhook. Slack has no use for one. */
  secret?: string
}

/** What a sealed address is bound to: this row. A sealed value copied into
 *  another row, or into another organization, does not open. The prefix is
 *  repeated in providers/reseal.ts. */
const boundTo = (orgId: string, channelId: string): { orgId: string; provider: string } =>
  ({ orgId, provider: `alert:${channelId}` })

export function sealDestination(
  keyring: Keyring, orgId: string, channelId: string, kind: 'slack' | 'webhook', address: string,
) {
  const url = readWebhookAddress(kind, address)
  const secret = kind === 'webhook' ? newSigningSecret() : undefined
  const { ciphertext, nonce, keyVersion, fingerprint } =
    seal(keyring, JSON.stringify({ url: url.href, secret } satisfies Destination), boundTo(orgId, channelId))
  return {
    ciphertext, nonce, keyVersion, fingerprint,
    host: hostOf(url), last4: url.href.slice(-4), secret: secret ?? null,
  }
}

export function openDestination(
  keyring: Keyring, orgId: string, channelId: string,
  row: { ciphertext: Buffer; nonce: Buffer; key_version: string },
): Destination {
  return JSON.parse(open(
    keyring,
    { ciphertext: row.ciphertext, nonce: row.nonce, keyVersion: row.key_version },
    boundTo(orgId, channelId),
  )) as Destination
}

/** Whether a saved address is this one. One that does not open is no address that
 *  anything can be sent to, so it is not. */
export function sendsTo(
  keyring: Keyring, orgId: string,
  row: { id: string; ciphertext: Buffer; nonce: Buffer; key_version: string }, address: string,
): boolean {
  try {
    return openDestination(keyring, orgId, row.id, row).url === new URL(address.trim()).href
  } catch {
    return false
  }
}

// ---------------------------------------------------------------------------
// What is true now
// ---------------------------------------------------------------------------

/** How far back an answer counts. */
const WINDOW_DAYS = 30
/** How long a failed run may take to name what failed. Its verdicts come on
 *  another stream than its end. */
const NAMING_MS = 5 * 60 * 1000

interface Answer {
  kind: Change['kind']
  /** The project a workflow is of. Null for the others. */
  project: string | null
  name: string | null
  failing: boolean
  detail: string | null
  since: string
  /** When this answer was given. */
  at: Date
  /** Whether it comes from the newest run there is. */
  newest: boolean
}

/** `failedAt` is when it last failed, also when it has passed since. */
type WorkflowAnswer = Answer & { failedAt: Date | null }

/** The name an answer has in alert_states. A project has no colon in it, and a
 *  workflow may. */
const subjectOf = (a: Pick<Answer, 'kind' | 'project' | 'name'>): string =>
  [a.kind, a.project, a.name].filter((part) => part !== null).join(':')

function subjectFrom(subject: string): Pick<Answer, 'kind' | 'project' | 'name'> {
  const [kind, ...rest] = subject.split(':') as [Change['kind'], ...string[]]
  const project = kind === 'workflow' ? rest.shift() ?? null : null
  return { kind, project, name: kind === 'run' ? null : rest.join(':') }
}

const iso = (value: Date | string): string => new Date(value).toISOString()

/** Two projects in one repository can both have a workflow called sign-up. Each has
 *  its own answers and its own newest run. */
async function workflowAnswers(db: Db, repositoryId: string, branch: string, from: string): Promise<WorkflowAnswer[]> {
  const rows = await db.execute<{
    project: string; workflow: string; value: string; finished_at: Date | string; since: Date | string; newest: boolean
    failed_at: Date | string | null
  }>(sql`
    WITH ended AS (
      -- What GitHub signed for. A pull request from a fork whose branch is called
      -- main, and a run on somebody's laptop, say nothing about the main branch.
      SELECT id, finished_at, coalesce(of_project, '') AS project FROM runs
      WHERE of_repository = ${repositoryId}::uuid AND of_branch = ${branch}
        AND finished_at > ${from}::timestamptz
    ), answers AS (
      SELECT ended.project, v.workflow, v.value::text AS value, ended.finished_at, ended.id AS run_id
      FROM verdicts v JOIN ended ON ended.id = v.run_id WHERE v.value IN ('pass', 'fail')
    ), latest AS (
      SELECT DISTINCT ON (project, workflow) * FROM answers ORDER BY project, workflow, finished_at DESC, run_id
    )
    SELECT l.project, l.workflow, l.value, l.finished_at,
           -- The first failure after the last pass.
           (SELECT min(f.finished_at) FROM answers f
             WHERE f.project = l.project AND f.workflow = l.workflow AND f.value = 'fail' AND f.finished_at > coalesce(
               (SELECT max(p.finished_at) FROM answers p
                 WHERE p.project = l.project AND p.workflow = l.workflow AND p.value = 'pass'), '-infinity')) AS since,
           (SELECT max(f.finished_at) FROM answers f
             WHERE f.project = l.project AND f.workflow = l.workflow AND f.value = 'fail') AS failed_at,
           l.finished_at = (SELECT max(e.finished_at) FROM ended e WHERE e.project = l.project) AS newest
    FROM latest l ORDER BY l.project, l.workflow`)
  return rows.map((r) => ({
    kind: 'workflow', project: r.project, name: r.workflow, failing: r.value === 'fail', detail: null,
    since: iso(r.since ?? r.finished_at), at: new Date(r.finished_at), newest: r.newest,
    failedAt: r.failed_at === null ? null : new Date(r.failed_at),
  }))
}

interface ScheduledRow extends Record<string, unknown> {
  state: string
  verdict: string | null
  rules: { name: string; value: string }[]
  detail: string | null
  due_at: Date | string
  started_at: Date | string | null
  finished_at: Date | string
}

/** What went wrong with a run as a whole, or null when it did its work. */
function troubleOf(run: ScheduledRow): string | null {
  const due = `${iso(run.due_at).slice(0, 16).replace('T', ' ')} UTC`
  switch (run.state) {
    case 'not_started':
      return `The checks due at ${due} did not start. ${run.detail ?? ''}`.trim()
    case 'no_report':
      return run.started_at === null
        ? `The checks due at ${due} never reported. GitHub was asked to start them, and no job reported on the commit it was started for. The job needs the permission id-token: write.`
        : `The checks due at ${due} started and went silent. Nobody knows how they ended.`
    default:
      if (run.verdict === null) return `The checks due at ${due} stopped before they finished.`
      if (run.verdict === 'blocked' || run.verdict === 'unverified') {
        return `The checks due at ${due} finished and left a workflow or a data check without an answer.`
      }
      return null
  }
}

async function scheduledAnswers(
  db: Db, repositoryId: string, branch: string, from: string, now: Date, workflows: WorkflowAnswer[],
): Promise<Answer[]> {
  const runs = await db.execute<ScheduledRow>(sql`
    SELECT state, verdict, rules, detail, due_at, started_at,
           coalesce(finished_at, due_at) AS finished_at
    FROM scheduled_check_runs
    WHERE repository_id = ${repositoryId}::uuid AND branch = ${branch} AND due_at > ${from}::timestamptz
    ORDER BY due_at DESC LIMIT ${WINDOW_DAYS + 2}`)
  const answers: Answer[] = []

  const rules = new Map<string, Answer>()
  for (const [i, run] of runs.entries()) {
    for (const rule of run.rules) {
      const seen = rules.get(rule.name)
      const failing = rule.value === 'fail'
      if (!failing && rule.value !== 'pass') continue
      if (!seen) {
        rules.set(rule.name, {
          kind: 'rule', project: null, name: rule.name, failing, detail: null,
          since: iso(run.finished_at), at: new Date(run.finished_at), newest: i === 0,
        })
      }
    }
  }
  answers.push(...rules.values())

  // The run as a whole. One that is still going has no answer yet, and the one
  // before it stands: after an outage the late run is on while the missed one has
  // not been told yet.
  const [run, ...older] = runs.filter((r) => ['finished', 'not_started', 'no_report'].includes(r.state))
  if (!run) return answers
  let trouble = troubleOf(run)
  if (trouble === null && run.verdict === 'fail') {
    const began = new Date(run.started_at ?? run.due_at).getTime()
    // A push can have mended the workflow since, and the run named it all the same.
    const named = workflows.some((a) => a.failedAt !== null && a.failedAt.getTime() >= began) ||
      answers.some((a) => a.failing && a.at.getTime() >= began)
    if (!named) {
      if (now.getTime() - new Date(run.finished_at).getTime() < NAMING_MS) return answers
      trouble = `The checks due at ${iso(run.due_at).slice(0, 16).replace('T', ' ')} UTC failed, ` +
        'and the run did not say which workflow.'
    }
  }
  // One word is all a run says, and failed and flaky come before a missing answer. So
  // such a run can hide that one is still missing, and only a pass shows that none is.
  // Any run that ended clears one that did not start, went silent or was stopped.
  if (trouble === null && run.verdict !== 'pass') {
    const decided = older.find((r) => r.verdict !== null && r.verdict !== 'fail' && r.verdict !== 'flaky')
    if (decided ? decided.verdict !== 'pass' : !older.some((r) => troubleOf(r) !== null)) return answers
  }
  answers.push({
    kind: 'run', project: null, name: null, failing: trouble !== null, detail: trouble,
    since: iso(run.due_at), at: new Date(run.finished_at), newest: true,
  })
  return answers
}

// ---------------------------------------------------------------------------
// The difference
// ---------------------------------------------------------------------------

export interface ChannelRow extends Record<string, unknown> {
  id: string
  repository_id: string
  repository: string
  branch: string
  created_at: Date | string
}

/** Writes the message one channel is owed, if it is owed one. */
export async function evaluate(
  db: Db, orgId: string, channel: ChannelRow, now: Date, url: string | null,
): Promise<boolean> {
  const from = new Date(now.getTime() - WINDOW_DAYS * 24 * 60 * 60 * 1000).toISOString()
  const workflows = await workflowAnswers(db, channel.repository_id, channel.branch, from)
  const answers = [
    ...workflows,
    ...await scheduledAnswers(db, channel.repository_id, channel.branch, from, now, workflows),
  ]
  const told = new Map((await db.execute<{ subject: string; failing: boolean; since: Date | string }>(sql`
    SELECT subject, failing, since FROM alert_states
    WHERE channel_id = ${channel.id}::uuid AND branch = ${channel.branch}`))
    .map((r) => [r.subject, r]))

  const started: Change[] = []
  const still: Change[] = []
  const good: Change[] = []
  for (const answer of answers) {
    const before = told.get(subjectOf(answer))
    const change = (since: string): Change =>
      ({ kind: answer.kind, project: answer.project, name: answer.name, detail: answer.detail, since })
    if (!answer.failing) {
      if (before?.failing) good.push(change(iso(before.since)))
      continue
    }
    if (before?.failing) {
      still.push(change(iso(before.since)))
      continue
    }
    // A failure from before this channel existed is told only when it is in the
    // newest run. Otherwise a workflow that was removed from the manifest while
    // it failed would be reported to everybody who sets this up later.
    if (before || answer.newest || answer.at.getTime() >= new Date(channel.created_at).getTime()) {
      started.push(change(answer.since))
    }
  }
  if (started.length === 0 && good.length === 0) return false

  // What was told as failing and has no answer now is not good again. Without
  // this the message about another workflow says that everything is.
  const answered = new Set(answers.map(subjectOf))
  for (const [subject, before] of told) {
    if (!before.failing || answered.has(subject)) continue
    still.push({ ...subjectFrom(subject), detail: null, since: iso(before.since) })
  }

  for (const [changes, failing] of [[started, true], [good, false]] as const) {
    for (const c of changes) {
      await db.execute(sql`
        INSERT INTO alert_states (org_id, channel_id, branch, subject, failing, since)
        VALUES (${orgId}, ${channel.id}::uuid, ${channel.branch}, ${subjectOf(c)}, ${failing},
                ${c.since}::timestamptz)
        ON CONFLICT (channel_id, branch, subject)
          DO UPDATE SET failing = EXCLUDED.failing, since = EXCLUDED.since`)
    }
  }
  // The project is said only where there is more than one.
  const projects = new Set([...answers, ...[...told.keys()].map(subjectFrom)].flatMap((a) => a.project ?? []))
  const said = (changes: Change[]): Change[] =>
    projects.size > 1 ? changes : changes.map((c) => ({ ...c, project: null }))
  await enqueue(db, orgId, channel.id, now, {
    type: 'checks.changed', repository: channel.repository, branch: channel.branch,
    started_failing: said(started), still_failing: said(still), good_again: said(good), url,
  })
  return true
}

export async function enqueue(
  db: Db, orgId: string, channelId: string, now: Date, body: AlertBody,
): Promise<string> {
  const rows = await db.execute<{ id: string }>(sql`
    INSERT INTO alert_messages (org_id, channel_id, body, look_at, created_at)
    VALUES (${orgId}, ${channelId}::uuid, ${JSON.stringify(body)}::jsonb,
            ${now.toISOString()}::timestamptz, ${now.toISOString()}::timestamptz)
    RETURNING id`)
  return rows[0]!.id
}

export function runsUrl(consoleBase: string | null | undefined): string | null {
  return consoleBase ? `${consoleBase.replace(/\/$/, '')}/runs` : null
}

