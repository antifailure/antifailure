// The pull request lifecycle: one generation per head commit, start to finish.
//
// READ THIS FIRST, BECAUSE EVERYTHING ELSE FOLLOWS FROM IT. A result belongs to
// a commit. A pull request is a moving target, and every ordering that breaks
// this feature is the same ordering wearing a different hat: two things are
// true at once about two different commits, and the one that wrote last wins.
// So nothing here is keyed on the pull request. The generation is keyed on
// (pull request, head SHA), the check run is created against that SHA, the
// comment carries that SHA in its first line, and a writer whose SHA is not the
// pull request's current head declines to touch the comment.
//
// THE STATE MACHINE, and the three ways in.
//
//   pull_request opened/reopened/synchronize/ready_for_review -> a generation
//   workflow_run in_progress/completed -> that generation advances
//   the job's own report -> that generation finishes
//
// and three ways out that are not the job finishing: the pull request closes,
// a newer commit supersedes it, or the deadline passes. All three are terminal
// and none of them is a pass.
//
// WHAT IT DELIBERATELY DOES NOT DO. It does not run anything, and it does not
// stop anything. The engine builds the environment inside the customer's own
// continuous integration, where their database and their credentials already
// are, and `af ci` tears it down when its job ends. GitHub can cancel a whole
// workflow run and not one job of it, so a cancel from here also ended the
// customer's tests, their build and perhaps a deploy, each time a check timed
// out in a long queue. It cannot be made safe by looking first either: a job that
// waits for another one need not be in the list of jobs yet. So a teardown waits
// for the job's own cleanup and says so. This service holds no cluster
// credential and no address, by design.

import { randomBytes, createHash } from 'node:crypto'
import { explorationIncomplete } from './exploration.ts'
import { sql } from 'drizzle-orm'
import type { Db, Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import { claimsOf, type SignedWorkflow } from '../checkhistory.ts'
import { suspensionReason } from '../ingest.ts'
import { GitHubApiError, GitHubPermissionError, type RepositoryApi } from './api.ts'
import { countPolicyAndLoad } from './findings.ts'
import { CONTROL_PLANE_VARIABLE, SETUP_DOCS_URL, WORKFLOW_NAME, WORKFLOW_PATH } from './setup.ts'
import {
  CHECK_NAME,
  COMMENT_MARKER,
  answerInComment,
  checkOutputFor,
  commentBody,
  shaOfComment,
  shortSha,
  type TeardownState,
} from './render.ts'
import { storable } from '../storable.ts'
import { trimTrailingSlashes } from '../trailingslash.ts'
import {
  checkShapeFor,
  stateFromReport,
  type GenerationState,
  type ReportCounts,
} from './states.ts'

/**
 * The label a maintainer adds to let a fork's commit be checked.
 *
 * The manifest's `github.fork_policy` names `label` as the default and this is
 * the label it means. It is spelled here rather than read from the manifest,
 * because the control plane does not have the manifest: it lives in the
 * customer's repository and this service never reads a line of their code.
 * See docs/reference/manifest.md, which now says which half of that setting the
 * engine reads and which half this does.
 */
export const FORK_APPROVAL_LABEL = 'antifailure:allow'

/** How long a generation may say nothing before it is unverified. Counted from
 *  when it was queued until a run claims it, and from the claim after that. */
export const DEFAULT_DEADLINE_MS = 45 * 60 * 1000

/**
 * What the deadline sweeper writes, and the only way to tell a timeout apart
 * from a run that reported `unverified` itself.
 *
 * A constant rather than a sentence written in two places. The check's
 * conclusion differs between the two, `timed_out` against `action_required`,
 * and a comparison against a prose prefix would silently stop distinguishing
 * them the first time somebody reworded the sentence.
 */
export const TIMED_OUT_DETAIL =
  'Nothing reported before the deadline, so nothing was verified. The workflow may never have ' +
  'started, or it may have failed before Antifailure ran.'

/** How long a job's callback credential is good for. Above the deadline, so a
 *  run that reports right at its limit is not refused for being late by a
 *  second, and far below anything worth stealing. */
export const CALLBACK_TTL_MS = 60 * 60 * 1000

/** How many times a teardown is attempted before it is given up on and said so. */
export const TEARDOWN_ATTEMPTS = 5

/** How long one sweeper holds a teardown request. Longer than a GitHub call and
 *  much shorter than a person noticing, so a process that dies holding one
 *  costs a minute rather than the request. */
export const TEARDOWN_LEASE_MS = 60 * 1000

/** How often a run that still holds an environment, or that still waits for a
 *  machine, is looked at again. */
export const LOOK_AGAIN_MS = 5 * 60 * 1000

/** How long either of them is waited for. GitHub ends a job that has waited a day
 *  for one of its machines, so nothing here waits longer than that. */
export const LONGEST_WAIT_MS = 24 * 60 * 60 * 1000

export interface LifecycleDeps {
  pool: Pool
  clock: Clock
  api: RepositoryApi
  /** Where the console lives, for the links in the comment. Null means no link
   *  is offered, which is what a deployment without a console should say. */
  consoleBase: string | null
  deadlineMs?: number
  /** Names this process in a teardown lease, so a stuck request says who has
   *  it. Any stable string; the hostname is what production passes. */
  holder?: string
}

export interface DeliveryResult {
  handled: boolean
  detail: string
  orgId: string | null
}

// ---------------------------------------------------------------------------
// Rows
// ---------------------------------------------------------------------------

interface RepositoryRow extends Record<string, unknown> {
  id: string
  org_id: string
  full_name: string
}

interface InstallationRow extends Record<string, unknown> {
  installation_id: string
}

interface PullRequestRow extends Record<string, unknown> {
  id: string
  org_id: string
  repository_id: string
  number: number
  head_sha: string
  head_ref: string
  base_ref: string
  head_repository: string
  from_fork: boolean
  draft: boolean
  state: string
  approved_sha: string | null
  comment_id: string | null
  comment_sha: string | null
}

interface GenerationRow extends Record<string, unknown> {
  id: string
  org_id: string
  pull_request_id: string
  head_sha: string
  attempt: number
  state: GenerationState
  detail: string | null
  check_run_id: string | null
  workflow_run_id: string | null
  env_id: string | null
  verdict: Record<string, unknown> | null
  deadline_at: Date | string
  finished_at: Date | string | null
}

// ---------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------

async function repositoryByName(db: Db, fullName: string): Promise<RepositoryRow | null> {
  const rows = await db.execute<RepositoryRow>(sql`
    SELECT id, org_id, full_name FROM repositories WHERE full_name = ${fullName}`)
  return rows[0] ?? null
}

/**
 * The installation that covers a repository's owner.
 *
 * By owner rather than "the organization's first installation", because an
 * organization can have more than one and a token minted for the wrong one is a
 * 404 on every call. The owner is the first segment of the full name, which is
 * how GitHub spells it and how the repositories table stores it.
 */
async function installationFor(db: Db, fullName: string): Promise<number | null> {
  const owner = fullName.split('/')[0] ?? ''
  const rows = await db.execute<InstallationRow>(sql`
    SELECT installation_id FROM github_installations
    WHERE lower(account_login) = ${owner.toLowerCase()} AND suspended_at IS NULL
    ORDER BY created_at ASC LIMIT 1`)
  const row = rows[0]
  return row ? Number(row.installation_id) : null
}

/**
 * The GitHub account an organization's installation is on.
 *
 * Needed wherever work starts on a connection that has a tenant but no account:
 * the job's own report, and the two sweepers. Everything the lifecycle writes
 * goes through the account scope, because that is the scope the delivery
 * policies are written against, so this is the bridge between the two.
 */
async function accountLoginFor(deps: LifecycleDeps, orgId: string): Promise<string | null> {
  return deps.pool.withTenant({ orgId }, async (db) => {
    const rows = await db.execute<{ account_login: string }>(sql`
      SELECT account_login FROM github_installations
      WHERE suspended_at IS NULL ORDER BY created_at ASC LIMIT 1`)
    return rows[0]?.account_login ?? null
  })
}

async function pullRequestById(db: Db, id: string): Promise<PullRequestRow | null> {
  const rows = await db.execute<PullRequestRow>(sql`
    SELECT id, org_id, repository_id, number, head_sha, head_ref, base_ref,
           head_repository, from_fork, draft, state, approved_sha,
           comment_id::text AS comment_id, comment_sha
    FROM pull_requests WHERE id = ${id}`)
  return rows[0] ?? null
}

async function generationById(db: Db, id: string): Promise<GenerationRow | null> {
  const rows = await db.execute<GenerationRow>(sql`
    SELECT id, org_id, pull_request_id, head_sha, attempt, state::text AS state, detail,
           check_run_id::text AS check_run_id, workflow_run_id::text AS workflow_run_id,
           env_id, verdict, deadline_at, finished_at
    FROM pr_generations WHERE id = ${id}`)
  return rows[0] ?? null
}

// ---------------------------------------------------------------------------
// The delivery entry point
// ---------------------------------------------------------------------------

/**
 * Handles the pull request half of a delivery.
 *
 * Returns `handled: false` for an event this does not act on, so the caller can
 * pass it to the installation handler instead. Nothing here throws for a
 * payload shaped in a way it did not expect: GitHub retries a 5xx, so answering
 * 500 to a delivery that will be refused identically forever is a retry storm
 * against an endpoint that cannot do anything with it.
 */
export async function handleLifecycleDelivery(
  deps: LifecycleDeps,
  login: string,
  event: string,
  payload: Record<string, unknown>,
): Promise<DeliveryResult> {
  switch (event) {
    case 'pull_request':
      return handlePullRequest(deps, login, payload)
    case 'workflow_run':
      return handleWorkflowRun(deps, login, payload)
    case 'check_run':
    case 'check_suite':
      return handleRerequest(deps, login, payload)
    default:
      return {
        handled: false,
        detail: 'not a pull request event',
        orgId: null,
      }
  }
}

// ---------------------------------------------------------------------------
// pull_request
// ---------------------------------------------------------------------------

interface PullRequestPayload {
  action: string
  number?: number
  pull_request?: {
    number?: number
    title?: string
    draft?: boolean
    state?: string
    merged?: boolean
    head?: { sha?: string; ref?: string; repo?: { full_name?: string } | null }
    base?: { ref?: string; repo?: { full_name?: string } | null }
  }
  repository?: { full_name?: string }
  label?: { name?: string }
  sender?: { login?: string }
}

async function handlePullRequest(
  deps: LifecycleDeps,
  login: string,
  raw: Record<string, unknown>,
): Promise<DeliveryResult> {
  const payload = raw as unknown as PullRequestPayload
  const action = typeof payload.action === 'string' ? payload.action : ''
  const pr = payload.pull_request
  const repository = payload.repository?.full_name
  const number = pr?.number ?? payload.number
  const headSha = pr?.head?.sha

  if (!repository || typeof number !== 'number' || !headSha) {
    return {
      handled: false,
      detail: 'no pull request in the payload',
      orgId: null,
    }
  }

  const stored = await deps.pool.withGitHubAccount(login, async (db) => {
    const repo = await repositoryByName(db, repository)
    if (!repo) return null
    // The head repository is what says whether this is a fork. GitHub sends
    // `head.repo: null` for a pull request whose fork has since been deleted,
    // and that case is a fork rather than an unknown: treating a missing head
    // repository as "same repository" would run a deleted fork's code with the
    // base repository's trust.
    const headRepository = pr?.head?.repo?.full_name ?? null
    const fromFork = headRepository === null || headRepository !== repository
    const state = pr?.merged ? 'merged' : pr?.state === 'closed' ? 'closed' : 'open'
    const now = deps.clock.now().toISOString()

    const rows = await db.execute<{ id: string }>(sql`
      INSERT INTO pull_requests (
        org_id, repository_id, number, title, head_sha, head_ref, base_ref,
        head_repository, from_fork, draft, state, opened_at, closed_at, updated_at)
      VALUES (
        ${repo.org_id}::uuid, ${repo.id}::uuid, ${number}, ${pr?.title ?? null},
        ${headSha}, ${pr?.head?.ref ?? ''}, ${pr?.base?.ref ?? ''},
        ${headRepository ?? `${repository} (fork deleted)`}, ${fromFork},
        ${pr?.draft ?? false}, ${state}, ${now}::timestamptz,
        ${state === 'open' ? null : now}::timestamptz, ${now}::timestamptz)
      ON CONFLICT (repository_id, number) DO UPDATE SET
        title = EXCLUDED.title,
        head_sha = EXCLUDED.head_sha,
        head_ref = EXCLUDED.head_ref,
        base_ref = EXCLUDED.base_ref,
        head_repository = EXCLUDED.head_repository,
        from_fork = EXCLUDED.from_fork,
        draft = EXCLUDED.draft,
        state = EXCLUDED.state,
        -- Only ever set, never cleared: a reopened pull request keeps the
        -- record of when it closed, and "closed_at in the past on an open pull
        -- request" is answerable by reading state rather than by losing the
        -- timestamp.
        closed_at = CASE WHEN EXCLUDED.state = 'open' THEN pull_requests.closed_at
                         ELSE coalesce(pull_requests.closed_at, EXCLUDED.closed_at) END,
        -- THE FORK APPROVAL IS VOID THE MOMENT THE HEAD MOVES. A maintainer
        -- approved one commit after reading it; the next push is code nobody
        -- looked at, and carrying the approval forward would be the whole
        -- attack this column exists to stop. Kept only while the head is
        -- unchanged.
        approved_sha = CASE WHEN pull_requests.approved_sha = EXCLUDED.head_sha
                            THEN pull_requests.approved_sha ELSE NULL END,
        approved_by = CASE WHEN pull_requests.approved_sha = EXCLUDED.head_sha
                           THEN pull_requests.approved_by ELSE NULL END,
        approved_at = CASE WHEN pull_requests.approved_sha = EXCLUDED.head_sha
                           THEN pull_requests.approved_at ELSE NULL END,
        updated_at = EXCLUDED.updated_at
      RETURNING id`)
    return { id: rows[0]!.id, orgId: repo.org_id, repository, fromFork }
  })

  if (!stored) {
    return {
      handled: false,
      detail: `${repository} is not a repository this control plane knows about`,
      orgId: null,
    }
  }

  switch (action) {
    case 'opened':
    case 'reopened':
    case 'synchronize':
    case 'ready_for_review': {
      const outcome = await startGeneration(deps, login, stored.id, headSha)
      return { handled: true, detail: outcome, orgId: stored.orgId }
    }
    case 'labeled':
    case 'unlabeled': {
      const label = payload.label?.name ?? ''
      if (label !== FORK_APPROVAL_LABEL) {
        return {
          handled: true,
          detail: `${label || 'a label'} is not the approval label`,
          orgId: stored.orgId,
        }
      }
      if (action === 'labeled') {
        await approveFork(deps, login, stored.id, headSha, payload.sender?.login ?? null)
        const outcome = await startGeneration(deps, login, stored.id, headSha)
        return {
          handled: true,
          detail: `${shortSha(headSha)} approved, ${outcome}`,
          orgId: stored.orgId,
        }
      }
      await withdrawFork(deps, login, stored.id)
      await stopWork(deps, login, stored.id, 'the approval label was removed')
      return {
        handled: true,
        detail: 'approval withdrawn',
        orgId: stored.orgId,
      }
    }
    case 'converted_to_draft': {
      await stopWork(deps, login, stored.id, 'the pull request went back to draft')
      return {
        handled: true,
        detail: 'draft, so nothing is running',
        orgId: stored.orgId,
      }
    }
    case 'closed': {
      await stopWork(
        deps,
        login,
        stored.id,
        payload.pull_request?.merged
          ? 'the pull request was merged'
          : 'the pull request was closed',
      )
      return {
        handled: true,
        detail: 'closed, work stopped and teardown asked for',
        orgId: stored.orgId,
      }
    }
    default:
      return {
        handled: true,
        detail: `${action} recorded`,
        orgId: stored.orgId,
      }
  }
}

async function approveFork(
  deps: LifecycleDeps,
  login: string,
  pullRequestId: string,
  headSha: string,
  by: string | null,
): Promise<void> {
  await deps.pool.withGitHubAccount(login, async (db) => {
    // Fenced on the head. A label delivery that arrives after a push would
    // otherwise approve a commit whose contents the labeller never saw, which
    // is the ordering an attacker would arrange on purpose.
    await db.execute(sql`
      UPDATE pull_requests
      SET approved_sha = ${headSha}, approved_by = ${by}, approved_at = ${deps.clock.now().toISOString()},
          updated_at = ${deps.clock.now().toISOString()}
      WHERE id = ${pullRequestId}::uuid AND head_sha = ${headSha}`)
  })
}

async function withdrawFork(
  deps: LifecycleDeps,
  login: string,
  pullRequestId: string,
): Promise<void> {
  await deps.pool.withGitHubAccount(login, async (db) => {
    await db.execute(sql`
      UPDATE pull_requests
      SET approved_sha = NULL, approved_by = NULL, approved_at = NULL,
          updated_at = ${deps.clock.now().toISOString()}
      WHERE id = ${pullRequestId}::uuid`)
  })
}

// ---------------------------------------------------------------------------
// Starting and stopping work
// ---------------------------------------------------------------------------

/**
 * Makes sure there is exactly one generation for this head, and supersedes any
 * older one.
 *
 * The superseding is the important half and it happens BEFORE the new row
 * exists, so that at no point are two generations of one pull request open. An
 * old generation that finishes after this still writes its own check run, which
 * is correct: that check belongs to that commit. What it may not do is touch
 * the comment, and the fence in publishComment is what stops it.
 */
async function startGeneration(
  deps: LifecycleDeps,
  login: string,
  pullRequestId: string,
  headSha: string,
): Promise<string> {
  const deadlineMs = deps.deadlineMs ?? DEFAULT_DEADLINE_MS
  const now = deps.clock.now()

  type Started = {
    generationId: string
    superseded: { id: string; workflow_run_id: string | null }[]
    blocked: string | null
    repositoryId: string
  }
  const decision: { skip: string } | Started | null = await deps.pool.withGitHubAccount(
    login,
    async (db) => {
      const pr = await pullRequestById(db, pullRequestId)
      if (!pr) return null

      if (pr.draft) {
        return { skip: 'the pull request is a draft, so nothing was started' }
      }
      if (pr.state !== 'open') {
        return { skip: 'the pull request is not open, so nothing was started' }
      }

      // Anything open on another commit is finished as cancelled, and its
      // environment is asked for.
      const superseded = await db.execute<{
        id: string
        workflow_run_id: string | null
      }>(sql`
      UPDATE pr_generations
      SET state = 'cancelled',
          detail = ${`Superseded by ${shortSha(headSha)}.`},
          finished_at = ${now.toISOString()},
          updated_at = ${now.toISOString()},
          -- The callback dies with the generation. A job still running against
          -- the old commit cannot report a result for work nobody is waiting
          -- for, which is the same fence as the comment's, one layer down.
          callback_hash = NULL,
          callback_expires_at = NULL
      WHERE pull_request_id = ${pullRequestId}::uuid
        AND head_sha <> ${headSha}
        AND state IN ('queued', 'running')
      RETURNING id, workflow_run_id::text AS workflow_run_id`)

      // The fork gate. Blocked rather than refused, because refusing the delivery
      // would leave the pull request with no check at all and nothing saying why.
      const blocked =
        pr.from_fork && pr.approved_sha !== headSha
          ? `This pull request is from a fork, and ${shortSha(headSha)} has not been approved. ` +
            `A maintainer who has read this exact commit adds the \`${FORK_APPROVAL_LABEL}\` label, ` +
            `and the approval covers that commit alone: the next push withdraws it. ` +
            `A fork's own job cannot report a result whatever is granted, because GitHub gives ` +
            `it a read-only token and no workflow identity, so after approving, start a run from ` +
            `the console or from the Actions tab.`
          : null

      const rows = await db.execute<{
        id: string
        state: string
        attempt: number
      }>(sql`
      INSERT INTO pr_generations (
        org_id, pull_request_id, head_sha, state, detail, deadline_at, queued_at, updated_at)
      VALUES (
        ${pr.org_id}::uuid, ${pullRequestId}::uuid, ${headSha},
        ${blocked ? 'blocked' : 'queued'}::pr_generation_state, ${blocked},
        ${new Date(now.getTime() + deadlineMs).toISOString()}::timestamptz,
        ${now.toISOString()}::timestamptz, ${now.toISOString()}::timestamptz)
      -- A second delivery about the same head is the ordinary case, not an
      -- error: GitHub sends synchronize twice for one push often enough that
      -- treating it as a conflict would double every check.
      --
      -- Two states move back to queued here and no others. Blocked, because a
      -- fork approval arrives as a second delivery about the same commit, and
      -- an arm that did nothing would change the pull request row and leave the
      -- check saying blocked forever. Cancelled, because reopening a closed
      -- pull request is GitHub about to start a new run on the same commit, and
      -- a check that stayed cancelled would contradict it.
      --
      -- A generation that already has a VERDICT is left alone. Re-running one
      -- of those is the Re-run button, which bumps the attempt; quietly
      -- re-queueing a recorded pass or failure from an ordinary delivery would
      -- lose an answer somebody may already have read.
      ON CONFLICT (pull_request_id, head_sha) DO UPDATE SET
        state = CASE
          WHEN pr_generations.state IN ('blocked', 'cancelled') AND EXCLUDED.state = 'queued'
          THEN 'queued'::pr_generation_state
          ELSE pr_generations.state END,
        detail = CASE
          WHEN pr_generations.state IN ('blocked', 'cancelled') AND EXCLUDED.state = 'queued'
          THEN NULL ELSE pr_generations.detail END,
        finished_at = CASE
          WHEN pr_generations.state IN ('blocked', 'cancelled') AND EXCLUDED.state = 'queued'
          THEN NULL ELSE pr_generations.finished_at END,
        deadline_at = CASE
          WHEN pr_generations.state IN ('blocked', 'cancelled') AND EXCLUDED.state = 'queued'
          THEN EXCLUDED.deadline_at ELSE pr_generations.deadline_at END,
        updated_at = ${now.toISOString()}
      RETURNING id, state::text AS state, attempt`)

      return {
        generationId: rows[0]!.id,
        superseded,
        blocked,
        repositoryId: pr.repository_id,
      }
    },
  )

  if (!decision) return 'the pull request vanished between two statements'
  if ('skip' in decision) return decision.skip

  // The stopping happens outside the transaction, because it reaches GitHub.
  for (const old of decision.superseded) {
    await requestTeardownFor(deps, login, old.id, 'superseded by a newer commit')
    await publish(deps, login, old.id)
  }

  await publish(deps, login, decision.generationId)
  return decision.blocked ? 'blocked pending a fork approval' : 'a check is queued'
}

/**
 * Ends every open generation of a pull request, and asks for the environments.
 *
 * One function for close, merge, draft and withdrawal, because they are the
 * same action with a different sentence, and four copies of it is four places
 * to forget the teardown.
 */
async function stopWork(
  deps: LifecycleDeps,
  login: string,
  pullRequestId: string,
  reason: string,
): Promise<void> {
  const now = deps.clock.now()
  const stopped = await deps.pool.withGitHubAccount(login, async (db) =>
    db.execute<{ id: string }>(sql`
      UPDATE pr_generations
      SET state = 'cancelled',
          detail = ${`Stopped because ${reason}.`},
          finished_at = ${now.toISOString()},
          updated_at = ${now.toISOString()},
          callback_hash = NULL,
          callback_expires_at = NULL
      -- EVERY open generation of this pull request, not one commit's. There
      -- is only ever one open at a time, because starting a generation
      -- supersedes the others, but a pull request closing has to stop whatever
      -- is running rather than whatever the delivery happened to name: the
      -- close payload carries the head at close time, and a run started
      -- against an earlier commit is exactly the one nobody would think to
      -- stop.
      WHERE pull_request_id = ${pullRequestId}::uuid
        AND state IN ('queued', 'running')
      RETURNING id`),
  )

  for (const generation of stopped) {
    await requestTeardownFor(deps, login, generation.id, reason)
    await publish(deps, login, generation.id)
  }
}

// ---------------------------------------------------------------------------
// workflow_run
// ---------------------------------------------------------------------------

interface WorkflowRunPayload {
  action: string
  workflow_run?: {
    id?: number
    head_sha?: string
    status?: string
    conclusion?: string | null
    /** The workflow's `name:`. */
    name?: string
    /** The workflow file, such as `.github/workflows/antifailure.yml`. */
    path?: string
    /** What started the run: `pull_request`, `workflow_dispatch`, `push`. */
    event?: string
    /** Which attempt of this run, 1 on the first and one higher on each re-run
     *  of it from the Actions tab. Read tolerantly: a delivery without it is
     *  read as saying nothing about the attempt rather than as saying "the
     *  first", because acting on a guessed 1 would throw away the delivery of
     *  the attempt that is actually running. */
    run_attempt?: number
  }
  repository?: { full_name?: string }
}

/**
 * Whether a run is the customer's own Antifailure workflow answering a pull
 * request, as opposed to any of the other workflows a repository has.
 *
 * By the file the App commits or by the name the file declares, and only on a
 * `pull_request` event: the same file runs on `workflow_dispatch` when the
 * console asks for an environment, and that run is never the check.
 */
export function isTheAntifailureWorkflow(run: {
  name?: string
  path?: string
  event?: string
}): boolean {
  if (run.event !== 'pull_request') return false
  return run.path === WORKFLOW_PATH || run.name === WORKFLOW_NAME
}

async function handleWorkflowRun(
  deps: LifecycleDeps,
  login: string,
  raw: Record<string, unknown>,
): Promise<DeliveryResult> {
  const payload = raw as unknown as WorkflowRunPayload
  const run = payload.workflow_run
  const repository = payload.repository?.full_name
  if (!repository || typeof run?.id !== 'number' || !run.head_sha) {
    return {
      handled: false,
      detail: 'no workflow run in the payload',
      orgId: null,
    }
  }
  const headSha = run.head_sha

  const found = await deps.pool.withGitHubAccount(login, async (db) => {
    const repo = await repositoryByName(db, repository)
    if (!repo) return null
    const rows = await db.execute<{
      id: string
      state: GenerationState
      workflow_run_id: string | null
      reported_by: string | null
    }>(sql`
      SELECT g.id, g.state::text AS state, g.workflow_run_id::text AS workflow_run_id,
             g.reported_by
      FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id
      WHERE p.repository_id = ${repo.id}::uuid AND g.head_sha = ${headSha}
      ORDER BY g.queued_at DESC LIMIT 1`)
    const generation = rows[0]
    if (!generation) return { orgId: repo.org_id, generation: null }
    return { orgId: repo.org_id, generation }
  })

  if (!found) {
    return {
      handled: false,
      detail: `${repository} is not connected`,
      orgId: null,
    }
  }
  if (!found.generation) {
    // A run for a commit with no generation: a push to a branch with no pull
    // request, or a workflow this control plane did not ask for. Recorded and
    // ignored rather than treated as an error.
    return {
      handled: true,
      detail: `no generation for ${shortSha(headSha)}`,
      orgId: found.orgId,
    }
  }
  const generationId = found.generation.id

  // A RUN THIS CONTROL PLANE WAS NEVER TOLD ABOUT HAS NO STANDING TO SAY
  // ANYTHING ABOUT THE COMMIT, AND THIS IS THE DEFECT THIS GUARD EXISTS FOR.
  //
  // A GitHub App is delivered `workflow_run` for EVERY workflow in the
  // repository, and this handler used to bind the first one it saw and then
  // let it end the generation. A repository with one workflow gets away with
  // that. This one has seventeen, and on commit ada5644 the run that ended the
  // generation was `Security`, which finished green fifty seconds in, while
  // the job that actually runs `af ci` was still building its database. The
  // check therefore said "Nothing was verified" about a check that was at that
  // moment running, which is the same class of lie as a green gate that
  // checked nothing: the state was correct about its own knowledge and wrong
  // about the world, because it had bound itself to a stranger.
  //
  // The only party that knows which run is the check is the run itself, and it
  // says so by asking for a callback credential, which proves through a
  // workflow identity token that it is a job on this commit. `issueCallback`
  // records the run id it names, so from here a bound run is the check and an
  // unbound one is somebody else's workflow.
  //
  // The cost is deliberate and is not silence. A check whose job dies before
  // it ever introduces itself is left to the deadline sweeper, which writes
  // `timed_out` and "Nothing reported before the deadline", and that sentence
  // is true. The sentence this replaces was not.
  //
  // ONE EXCEPTION, AND IT IS NARROWER THAN THE GUESS IT REPLACES. When the
  // run that finished is the customer's own Antifailure workflow, on this
  // pull request, and nothing has claimed the commit, the check is told now
  // rather than forty five minutes from now. That run is not a stranger: it
  // is the one file this App commits, running on the event this check is
  // about, and its finishing without a word is the finding. On a new
  // customer's first pull request this was a green job named Antifailure
  // beside a check named Antifailure that read "Waiting for a runner" for
  // the whole deadline and then "Nothing was verified", and nothing on the
  // way said the workflow had never been told where to report.
  const bound = found.generation.workflow_run_id
  if (bound !== String(run.id)) {
    if (
      bound === null &&
      payload.action === 'completed' &&
      isTheAntifailureWorkflow(run) &&
      run.conclusion !== 'skipped' &&
      run.conclusion !== 'cancelled'
    ) {
      return concludeUnclaimed(deps, login, found.orgId, generationId, headSha, run)
    }
    return {
      handled: true,
      detail: bound
        ? `run ${run.id} is not the run reporting on ${shortSha(headSha)}`
        : `no run has claimed ${shortSha(headSha)} yet, so run ${run.id} is not it`,
      orgId: found.orgId,
    }
  }

  // A DELIVERY ABOUT THE ATTEMPT THAT WAS REPLACED IS NOT ABOUT THE ATTEMPT
  // RUNNING NOW, AND IT ARRIVES AFTER IT OFTEN ENOUGH TO MATTER.
  //
  // A re-run from the Actions tab keeps the run id and increments the attempt,
  // so both attempts of one run pass the binding check above: the id is the
  // same. GitHub delivers attempt 1's `completed` whenever it delivers it, and
  // a redelivery can be minutes late, by which time attempt 2 may be running
  // and holding the credential. Acting on that delivery writes "the run
  // finished and reported nothing" over a check that is running and withdraws
  // the credential the running attempt is about to report with, so the re-run
  // is refused at /v1/pr/report and the check ends up saying nothing was
  // verified about a run that verified plenty.
  //
  // The attempt that claimed is in `reported_by`, out of the identity token
  // GitHub signed, and the delivery names its own. Lower means older. Both
  // sides are read tolerantly, so a delivery or a row that does not say turns
  // this guard off rather than guessing.
  const claimedAttempt = attemptIn(found.generation.reported_by)
  const deliveredAttempt =
    typeof run.run_attempt === 'number' && Number.isSafeInteger(run.run_attempt)
      ? run.run_attempt
      : null
  if (claimedAttempt !== null && deliveredAttempt !== null && deliveredAttempt < claimedAttempt) {
    return {
      handled: true,
      detail:
        `run ${run.id} attempt ${deliveredAttempt} is an earlier attempt than the one checking ` +
        `${shortSha(headSha)}, which is attempt ${claimedAttempt}`,
      orgId: found.orgId,
    }
  }

  if (payload.action === 'in_progress' || payload.action === 'requested') {
    await markRunning(deps, login, generationId)
    await publish(deps, login, generationId)
    return { handled: true, detail: 'the run started', orgId: found.orgId }
  }

  if (payload.action !== 'completed') {
    return {
      handled: true,
      detail: `${payload.action} recorded`,
      orgId: found.orgId,
    }
  }

  // The run is over. If the job never reported, this is the moment the check
  // has to say so, and the answer is never `passed`.
  //
  // THIS IS THE DEFECT THIS WHOLE FEATURE EXISTS DOWNSTREAM OF. A green
  // workflow run means the job exited zero, and `af ci` exits zero on a run
  // that verified nothing. Pull request 49 demonstrated six blocked workflows
  // inside a successful job. Reading GitHub's conclusion as the verdict is
  // reading the exit code, one layer up.
  const conclusion = run.conclusion ?? 'unknown'
  const outcome = await deps.pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ id: string; state: GenerationState }>(sql`
      SELECT id, state::text AS state FROM pr_generations WHERE id = ${generationId}::uuid`)
    const current = rows[0]
    if (!current) return 'the generation vanished'
    if (current.state !== 'queued' && current.state !== 'running') {
      // The job reported first, which is the ordinary ordering. What GitHub
      // says about the job does not overwrite what the job said about the code.
      return `already ${current.state}`
    }

    const { state, detail } = unreportedOutcome(conclusion)
    await db.execute(sql`
      UPDATE pr_generations
      SET state = ${state}::pr_generation_state, detail = ${detail},
          finished_at = ${deps.clock.now().toISOString()},
          updated_at = ${deps.clock.now().toISOString()},
          callback_hash = NULL, callback_expires_at = NULL
      WHERE id = ${generationId}::uuid`)
    return `the run ended ${conclusion} and reported nothing: ${state}`
  })

  await requestTeardownFor(deps, login, generationId, 'the workflow run finished')
  await publish(deps, login, generationId)
  return { handled: true, detail: outcome, orgId: found.orgId }
}

/**
 * The customer's own Antifailure workflow finished on this pull request and
 * never introduced itself, so it reported to some other address or to none.
 *
 * `skipped` and `cancelled` never reach here. A `labeled` event that is not
 * the approval label skips the job by design, and a push cancels the run it
 * supersedes; neither says anything about whether the workflow can report.
 * Everything else does: a run that exited zero without a word is `unverified`
 * with the sentence that names the variable and the page, and a run that
 * failed first is `blocked`, because a job that died is not a finding about
 * the change.
 */
async function concludeUnclaimed(
  deps: LifecycleDeps,
  login: string,
  orgId: string,
  generationId: string,
  headSha: string,
  run: { id?: number; conclusion?: string | null },
): Promise<DeliveryResult> {
  const conclusion = run.conclusion ?? 'unknown'
  const outcome = await deps.pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{ id: string; state: GenerationState }>(sql`
      SELECT id, state::text AS state FROM pr_generations WHERE id = ${generationId}::uuid`)
    const current = rows[0]
    if (!current) return 'the generation vanished'
    if (current.state !== 'queued' && current.state !== 'running') return `already ${current.state}`

    const { state, detail } =
      conclusion === 'success'
        ? { state: 'unverified' as const, detail: unclaimedDetail(deps.consoleBase) }
        : {
            state: 'blocked' as const,
            detail:
              `The workflow run ended ${conclusion} before it introduced itself to this control ` +
              'plane, so the code was never checked. Read the job log: this is a failure of the ' +
              'run rather than a finding about the change.',
          }
    await db.execute(sql`
      UPDATE pr_generations
      SET state = ${state}::pr_generation_state, detail = ${detail},
          finished_at = ${deps.clock.now().toISOString()},
          updated_at = ${deps.clock.now().toISOString()},
          callback_hash = NULL, callback_expires_at = NULL
      WHERE id = ${generationId}::uuid AND state IN ('queued', 'running')`)
    return `the Antifailure workflow run ${run.id} ended ${conclusion} without claiming ${shortSha(headSha)}: ${state}`
  })
  await requestTeardownFor(deps, login, generationId, 'the workflow run finished')
  await publish(deps, login, generationId)
  return { handled: true, detail: outcome, orgId }
}

/**
 * The sentence for a workflow that ran and reported nowhere this control
 * plane could hear. It names the variable, the address, and the page, because
 * the reader is somebody whose file predates the default or whose variable
 * points elsewhere, and "nothing was verified" alone sends them to the wrong
 * log.
 */
export function unclaimedDetail(consoleBase: string | null): string {
  const here = consoleBase
    ? `\`${trimTrailingSlashes(consoleBase)}\``
    : "this control plane's address"
  return (
    'The Antifailure workflow finished and never reported to this control plane, so nothing ' +
    `was verified. The run reports wherever the workflow's \`control-plane\` input points, ` +
    `which is the repository variable \`${CONTROL_PLANE_VARIABLE}\` or its default in the file: ` +
    `set the variable to ${here}, or leave it unset with a file that carries that address as ` +
    `the default. ${SETUP_DOCS_URL} has the file.`
  )
}

/** What a finished run that never reported means. Never `passed`. */
function unreportedOutcome(conclusion: string): {
  state: GenerationState
  detail: string
} {
  switch (conclusion) {
    case 'cancelled':
      return {
        state: 'cancelled',
        detail: 'The workflow run was cancelled before Antifailure reported anything.',
      }
    case 'success':
      return {
        state: 'unverified',
        detail:
          'The workflow run finished successfully and Antifailure never reported a result, so ' +
          'nothing was verified. A job that exits zero without running the check is the failure ' +
          'this state exists to make visible. Check that the workflow runs `af ci` and posts its ' +
          'report.',
      }
    default:
      return {
        state: 'blocked',
        detail:
          `The workflow run ended ${conclusion} before Antifailure reported anything, so the ` +
          'code was never checked. Read the job log: this is a failure of the run rather than a ' +
          'finding about the change.',
      }
  }
}

/**
 * How the run that claimed a commit is recorded, and how it is read back.
 *
 * ONE PLACE, because two now depend on the attempt inside this string: the
 * claim, which has to tell a re-run from the attempt it replaces, and the
 * `workflow_run` handler, which has to tell a late delivery about the attempt
 * that was replaced from one about the attempt running now. A format written in
 * one file and parsed in another drifts, and the drift here is silent: the
 * parse returns null, the guard turns itself off, and everything goes on
 * looking correct.
 *
 * The workflow reference comes first because it is what a reader wants, and the
 * attempt is last because that is what makes it cheap to read back.
 */
export function reportedByFor(jobWorkflowRef: string, runAttempt: number): string {
  return `${jobWorkflowRef} attempt ${runAttempt}`.slice(0, 400)
}

/** Which attempt a recorded `reported_by` names, or null when it names none.
 *
 *  Tolerant on purpose: this reads a column that may hold a row written by an
 *  older version of this file, and null means "do not know", which every caller
 *  treats as "do not act on it" rather than as an attempt number. */
export function attemptIn(reportedBy: string | null): number | null {
  if (!reportedBy) return null
  const match = / attempt (\d+)$/.exec(reportedBy)
  if (!match) return null
  const attempt = Number(match[1])
  return Number.isSafeInteger(attempt) && attempt > 0 ? attempt : null
}

async function markRunning(
  deps: LifecycleDeps,
  login: string,
  generationId: string,
): Promise<void> {
  await deps.pool.withGitHubAccount(login, async (db) => {
    await db.execute(sql`
      UPDATE pr_generations
      SET state = 'running', started_at = coalesce(started_at, ${deps.clock.now().toISOString()}),
          updated_at = ${deps.clock.now().toISOString()}
      WHERE id = ${generationId}::uuid AND state = 'queued'`)
  })
}

// ---------------------------------------------------------------------------
// check_run: the Re-run button
// ---------------------------------------------------------------------------

interface CheckRunPayload {
  action: string
  check_run?: { id?: number; head_sha?: string }
  check_suite?: { id?: number; head_sha?: string }
  repository?: { full_name?: string }
}

/**
 * The Re-run button, in both of its shapes.
 *
 * GitHub has two. Re-run on one check sends `check_run` rerequested, and
 * "Re-run all checks" on the checks page sends `check_suite` rerequested.
 * Handling only the first leaves the button most people press doing nothing at
 * all, with no error anywhere, which is the shape of defect this repository
 * keeps finding. Both carry the head commit and that is all this needs.
 */
async function handleRerequest(
  deps: LifecycleDeps,
  login: string,
  raw: Record<string, unknown>,
): Promise<DeliveryResult> {
  const payload = raw as unknown as CheckRunPayload
  if (payload.action !== 'rerequested') {
    return {
      handled: true,
      detail: `${payload.action} is not acted on`,
      orgId: null,
    }
  }
  const repository = payload.repository?.full_name
  // Either shape. check_run carries the commit for one check, check_suite for
  // all of them, and both name the same commit.
  const headSha = payload.check_run?.head_sha ?? payload.check_suite?.head_sha
  if (!repository || !headSha) {
    return {
      handled: false,
      detail: 'no check run in the payload',
      orgId: null,
    }
  }

  const reopened = await deps.pool.withGitHubAccount(login, async (db) => {
    const repo = await repositoryByName(db, repository)
    if (!repo) return null
    const rows = await db.execute<{
      id: string
      workflow_run_id: string | null
      attempt: number
    }>(sql`
      UPDATE pr_generations g
      SET state = 'queued', detail = NULL, verdict = NULL, env_id = NULL,
          attempt = g.attempt + 1,
          -- A COMPLETED CHECK RUN CANNOT BE MOVED BACK OUT OF COMPLETED AT
          -- GITHUB, so the attempt this queues needs a check run of its own and
          -- this is where it stops inheriting the one it was re-run from. Left
          -- pointing at that run, the next publish PATCHes a completed check
          -- run with a status of in_progress and no conclusion, which GitHub does
          -- not apply: the pull request would go on showing the tick from the
          -- attempt that had been replaced for as long as the new one ran.
          -- publishCheck creates the new one, keyed on this generation and this
          -- attempt, and GitHub shows the most recent check run of a name.
          check_run_id = NULL,
          started_at = NULL, finished_at = NULL,
          deadline_at = ${new Date(
            deps.clock.now().getTime() + (deps.deadlineMs ?? DEFAULT_DEADLINE_MS),
          ).toISOString()}::timestamptz,
          updated_at = ${deps.clock.now().toISOString()},
          callback_hash = NULL, callback_expires_at = NULL
      FROM pull_requests p
      WHERE p.id = g.pull_request_id
        AND p.repository_id = ${repo.id}::uuid
        AND g.head_sha = ${headSha}
      RETURNING g.id, g.workflow_run_id::text AS workflow_run_id, g.attempt`)
    return {
      orgId: repo.org_id,
      row: rows[0] ?? null,
      installationId: await installationFor(db, repository),
    }
  })

  if (!reopened)
    return {
      handled: false,
      detail: `${repository} is not connected`,
      orgId: null,
    }
  if (!reopened.row) {
    return {
      handled: true,
      detail: `nothing to re-run for ${shortSha(headSha)}`,
      orgId: reopened.orgId,
    }
  }

  let detail = `attempt ${reopened.row.attempt} queued`
  const runId = reopened.row.workflow_run_id
  if (runId && reopened.installationId) {
    // Re-running the RUN, not dispatching the workflow. A dispatch names a ref
    // and a ref moves, so somebody pressing Re-run on an older commit's check
    // would get a run against whatever the branch points at now, reported under
    // the commit they asked about.
    try {
      await deps.api.rerunWorkflowRun(reopened.installationId, repository, Number(runId))
    } catch (err) {
      detail = describeApiFailure(err, `ask GitHub to re-run workflow run ${runId}`)
    }
  } else {
    detail =
      'this commit has no workflow run to re-run, so the check is queued and nothing was started'
  }

  await publish(deps, login, reopened.row.id)
  return { handled: true, detail, orgId: reopened.orgId }
}

// ---------------------------------------------------------------------------
// The job reporting back
// ---------------------------------------------------------------------------

export interface IncomingReport {
  headSha: string
  /** The Markdown `af ci --report` wrote, for the comment. */
  markdown: string | null
  /** The run as `af ci --report-json` wrote it. Decoded tolerantly. */
  report: unknown
}

export interface ReportOutcome {
  state: GenerationState
  detail: string
}

/**
 * Records what a job said about one commit.
 *
 * The generation is found by the callback credential rather than by anything in
 * the body, so a job cannot report about a commit it was not issued a
 * credential for. The head SHA in the body is checked anyway, because a job
 * reporting a different commit from the one it was given is a bug worth naming
 * rather than a request worth serving.
 */
export async function recordReport(
  deps: LifecycleDeps,
  callbackHash: Buffer,
  incoming: IncomingReport,
): Promise<{
  status: 'recorded' | 'refused'
  detail: string
  state?: GenerationState
}> {
  const now = deps.clock.now()
  const decoded = decodeReport(incoming.report, incoming.markdown)
  const state = stateFromReport(decoded.counts)

  // ONE TABLE ON THIS CONNECTION. The callback declaration in migration 0021
  // makes exactly the generation row reachable, and nothing else: pull_requests
  // and repositories carry no policy keyed on a callback, so a join to them
  // here would return no rows and read as "that credential is not valid",
  // which is the most misleading possible answer to a correct credential.
  // Everything past this point runs scoped to the tenant the generation names.
  const found = await deps.pool.withPullRequestCallback(callbackHash, async (db) => {
    const rows = await db.execute<{
      id: string
      org_id: string
      head_sha: string
      state: GenerationState
      callback_expires_at: Date | string | null
    }>(sql`
      SELECT id, org_id, head_sha, state::text AS state, callback_expires_at
      FROM pr_generations WHERE callback_hash = ${callbackHash}`)
    return rows[0] ?? null
  })

  if (!found) {
    return {
      status: 'refused',
      detail:
        'That credential does not belong to any commit this control plane is waiting on. It was ' +
        'issued for one commit and is withdrawn when the head moves, the pull request closes, or ' +
        'the run is superseded.',
    }
  }
  if (found.state !== 'queued' && found.state !== 'running') {
    // One report per commit. A second one is either a leaked credential being
    // used to rewrite a result somebody has already read, or a job retrying
    // after its answer was recorded, and neither may overwrite the first.
    return {
      status: 'refused',
      detail: `${shortSha(found.head_sha)} already has a result: ${found.state}.`,
    }
  }
  if (found.callback_expires_at && new Date(found.callback_expires_at).getTime() <= now.getTime()) {
    return {
      status: 'refused',
      detail: 'That credential has expired. Ask for a new one.',
    }
  }
  if (found.head_sha !== incoming.headSha) {
    return {
      status: 'refused',
      detail:
        `That credential was issued for ${shortSha(found.head_sha)} and the report is about ` +
        `${shortSha(incoming.headSha)}. A result belongs to one commit.`,
    }
  }

  await deps.pool.withPullRequestCallback(callbackHash, async (db) => {
    await db.execute(sql`
      UPDATE pr_generations
      SET state = ${state}::pr_generation_state,
          detail = ${decoded.headline},
          env_id = ${storable(decoded.environment)},
          verdict = ${JSON.stringify(storable({
            counts: decoded.counts,
            environment: decoded.environment,
            url: decoded.url,
            duration: decoded.duration,
            // Cut first: the cut can go through the middle of an emoji.
            markdown: (incoming.markdown ?? '').slice(0, 60_000),
          }))}::jsonb,
          finished_at = ${now.toISOString()},
          updated_at = ${now.toISOString()},
          -- SPENT BY EXPIRY, not by clearing the hash. Clearing it is what a
          -- superseded generation does, on a connection scoped to the account,
          -- and it cannot be done from HERE: this connection reaches this row
          -- only because the stored hash matches the credential it declared, so
          -- a statement that removed the hash would be writing a row its own
          -- policy can no longer admit. Expiring it refuses a second report
          -- just as firmly, and the state check above refuses it first.
          callback_expires_at = ${now.toISOString()}
      WHERE id = ${found.id}::uuid`)
  })

  const login = await accountLoginFor(deps, found.org_id)
  if (login) await publish(deps, login, found.id)
  return { status: 'recorded', detail: `recorded as ${state}`, state }
}

interface DecodedReport {
  counts: ReportCounts
  environment: string | null
  url: string | null
  duration: string | null
  headline: string | null
}

/**
 * Reads an engine report tolerantly.
 *
 * It crosses a version boundary: the engine that wrote it may be older or newer
 * than this control plane. So one element that does not decode is skipped and
 * the rest is kept, rather than the whole report being discarded, because a
 * report discarded over one malformed field is a pull request with no answer
 * on it. A verdict word this control plane does not know counts as unverified,
 * never as passed.
 */
export function decodeReport(value: unknown, markdown?: string | null): DecodedReport {
  const run = (value ?? {}) as Record<string, unknown>
  const counts: ReportCounts = {
    passed: 0,
    failed: 0,
    flaky: 0,
    blocked: 0,
    unverified: 0,
  }

  const workflows = Array.isArray(run.Workflows) ? run.Workflows : []
  if (run.Workflows != null && !Array.isArray(run.Workflows)) counts.unverified += 1
  if (explorationIncomplete(run.Exploration)) counts.blocked += 1
  for (const item of workflows) {
    const workflow = item as { Verdict?: unknown }
    switch (workflow?.Verdict) {
      case 'pass':
        counts.passed += 1
        break
      case 'fail':
        counts.failed += 1
        break
      case 'flaky':
        counts.flaky += 1
        break
      case 'blocked':
        counts.blocked += 1
        break
      default:
        // Including `unverified`, and including anything this control plane has
        // never heard of. The safe direction for an unknown answer about
        // whether software works is "we do not know".
        counts.unverified += 1
    }
  }

  countPolicyAndLoad(run, counts, answerInComment(markdown))
  // Not on a run that was refused, or that stopped: those checked nothing for a
  // reason that is not the change.
  if (text(run.nothing_to_check) && !text(run.Skipped) && !text(run.Stopped)) {
    counts.nothingToCheck = true
  }
  return {
    counts,
    environment: text(run.Environment),
    url: text(run.URL),
    duration: text(run.Duration),
    headline: headlineFor(counts),
  }
}

function headlineFor(counts: ReportCounts): string {
  if (counts.nothingToCheck && stateFromReport(counts) === 'passed' && counts.passed === 0) {
    return 'Nothing in this change is read by a check.'
  }
  const parts = [
    `${counts.passed} passed`,
    `${counts.failed} failed`,
    `${counts.flaky} flaky`,
    `${counts.blocked} blocked`,
    `${counts.unverified} unverified`,
  ]
  let line = parts.join(', ') + '.'
  const n = counts.acceptedFailures ?? 0
  if (n > 0) line += ` ${n} failed ${n === 1 ? 'check' : 'checks'} accepted by policy.`
  const m = counts.unchecked ?? 0
  if (m > 0) line += ` ${m} not checked, accepted by policy.`
  // The counts alone would read as a pass, so say whose answer this is.
  if (counts.answer !== undefined && counts.answer !== 'ready') {
    const { answer: _, ...own } = counts
    if (stateFromReport(own) !== stateFromReport(counts)) {
      line +=
        counts.answer === 'not_ready'
          ? ' The run itself says that this is not ready to merge.'
          : ' The run itself could not tell if this is ready to merge.'
    }
  }
  return line
}

function text(value: unknown): string | null {
  return typeof value === 'string' && value !== '' ? value : null
}

// ---------------------------------------------------------------------------
// Publishing
// ---------------------------------------------------------------------------

interface PublishState {
  generation: GenerationRow
  pullRequest: PullRequestRow
  repository: string
  installationId: number | null
  teardown: TeardownState
}

/**
 * Puts the current state of one generation on GitHub: the check, then the
 * comment.
 *
 * The check first, because it is the thing a branch rule blocks on and the
 * comment is the thing a person reads. If the installation does not hold
 * `checks: write`, the check is skipped and the comment says so, rather than
 * the whole publish failing: `pull-requests: write` IS granted today and a
 * pull request with an explanation on it beats a pull request with silence.
 *
 * Nothing here throws. A publish that failed would fail the delivery, GitHub
 * would retry it, and the retry would be refused by the delivery ledger as a
 * replay, so a transient GitHub error would turn into a permanently
 * unpublished result.
 */
export async function publish(
  deps: LifecycleDeps,
  login: string,
  generationId: string,
): Promise<{ published: boolean; detail: string }> {
  const state = await loadPublishState(deps, login, generationId)
  if (!state) return { published: false, detail: 'no such generation' }
  if (state.installationId === null) {
    return {
      published: false,
      detail: 'this account has no active installation',
    }
  }

  const timedOut = timedOutFor(state.generation)
  const verdict = (state.generation.verdict ?? {}) as Record<string, unknown>
  const input = {
    state: state.generation.state,
    timedOut,
    headSha: state.generation.head_sha,
    attempt: state.generation.attempt,
    detail: state.generation.detail,
    reportMarkdown:
      typeof verdict.markdown === 'string' && verdict.markdown ? verdict.markdown : null,
    envId: state.generation.env_id,
    teardown: state.teardown,
    consoleBase: deps.consoleBase,
    checksUnavailable: null as string | null,
    ...titleFacts(verdict.counts),
  }

  let checksUnavailable: string | null = null
  try {
    await publishCheck(deps, login, state, input)
  } catch (err) {
    if (err instanceof GitHubPermissionError) {
      checksUnavailable = err.remedy
    } else {
      checksUnavailable = `GitHub refused: ${describeApiFailure(err, 'publish a check run')}`
    }
  }

  const comment = await publishComment(deps, login, state, {
    ...input,
    checksUnavailable,
  })
  return {
    published: true,
    detail: checksUnavailable ? `comment only (${comment})` : `check and comment (${comment})`,
  }
}

async function loadPublishState(
  deps: LifecycleDeps,
  login: string,
  generationId: string,
): Promise<PublishState | null> {
  return deps.pool.withGitHubAccount(login, async (db) => {
    const generation = await generationById(db, generationId)
    if (!generation) return null
    const pullRequest = await pullRequestById(db, generation.pull_request_id)
    if (!pullRequest) return null
    const repos = await db.execute<{ full_name: string }>(sql`
      SELECT full_name FROM repositories WHERE id = ${pullRequest.repository_id}::uuid`)
    const repository = repos[0]?.full_name
    if (!repository) return null

    const teardownRows = await db.execute<{ state: string }>(sql`
      SELECT state FROM teardown_requests
      WHERE generation_id = ${generationId}::uuid
      ORDER BY requested_at DESC LIMIT 1`)
    const teardown = (teardownRows[0]?.state ?? 'none') as TeardownState

    return {
      generation,
      pullRequest,
      repository,
      installationId: await installationFor(db, repository),
      teardown,
    }
  })
}

/** What the title of the check needs from a stored result, beside its state. */
export function titleFacts(counts: unknown): {
  accepted: boolean
  comesAndGoes: number
  somePassed: boolean
} {
  const c = (counts ?? {}) as Partial<ReportCounts>
  return {
    accepted: Number(c.acceptedFailures ?? 0) > 0 || Number(c.unchecked ?? 0) > 0,
    // Only when that is the reason: anything unverified has the general title.
    comesAndGoes: Number(c.unverified ?? 0) > 0 ? 0 : Number(c.flaky ?? 0),
    somePassed: Number(c.passed ?? 0) > 0 && !(Number(c.failed ?? 0) > 0),
  }
}

function timedOutFor(generation: GenerationRow): boolean {
  return generation.state === 'unverified' && generation.detail === TIMED_OUT_DETAIL
}

async function publishCheck(
  deps: LifecycleDeps,
  login: string,
  state: PublishState,
  input: Parameters<typeof checkOutputFor>[0],
): Promise<void> {
  const installationId = state.installationId!
  const shape = checkShapeFor(state.generation.state, input.timedOut)
  // ONE CHECK RUN PER ATTEMPT, named so that GitHub can be asked which one is
  // this attempt's. A check run that has concluded cannot be moved back out of
  // completed, so a re-run's check cannot be the run whose tick is already on
  // the pull request; it is a new one, and GitHub shows the most recent run of a
  // name. This is also what GitHub Actions does with its own jobs on a re-run.
  const externalId = `${state.generation.id}:attempt-${state.generation.attempt}`
  const payload = {
    name: CHECK_NAME,
    headSha: state.generation.head_sha,
    status: shape.status,
    externalId,
    ...(shape.conclusion ? { conclusion: shape.conclusion } : {}),
    // The pull request number rather than the commit alone. A run is keyed
    // to its environment and the environment to the pull request; nothing on
    // the runs page could resolve a bare commit, so every Details click landed
    // on the generic list. The commit stays in the URL for a reader.
    ...(deps.consoleBase
      ? {
          detailsUrl: `${trimTrailingSlashes(deps.consoleBase)}/runs?pr=${state.pullRequest.number}&commit=${encodeURIComponent(
            state.generation.head_sha,
          )}`,
        }
      : {}),
    ...(shape.status === 'completed' ? { completedAt: deps.clock.now().toISOString() } : {}),
    output: checkOutputFor(input),
  }

  // Cached id, then GitHub's own answer, then create. The middle step is what
  // makes two concurrent publishes converge on one run instead of creating two,
  // and it is also what recovers after a database restore that lost the id.
  let checkRunId = state.generation.check_run_id ? Number(state.generation.check_run_id) : null
  if (checkRunId === null) {
    checkRunId = await deps.api.findCheckRun(
      installationId,
      state.repository,
      state.generation.head_sha,
      CHECK_NAME,
      externalId,
    )
  }

  if (checkRunId === null) {
    checkRunId = await deps.api.createCheckRun(installationId, state.repository, payload)
  } else {
    await deps.api.updateCheckRun(installationId, state.repository, checkRunId, payload)
  }

  await deps.pool.withGitHubAccount(login, async (db) => {
    await db.execute(sql`
      UPDATE pr_generations SET check_run_id = ${checkRunId}, updated_at = ${deps.clock.now().toISOString()}
      WHERE id = ${state.generation.id}::uuid`)
  })
}

/**
 * The one comment, and the fence that keeps it about the current head.
 *
 * A generation whose head is not the pull request's head does not write. That
 * is the whole compare-and-set, and it is the difference between a comment that
 * is occasionally wrong in a way nobody can detect and one that is right.
 */
async function publishComment(
  deps: LifecycleDeps,
  login: string,
  state: PublishState,
  input: Parameters<typeof commentBody>[0],
): Promise<string> {
  if (state.generation.head_sha !== state.pullRequest.head_sha) {
    return `not written: ${shortSha(state.generation.head_sha)} is no longer the head`
  }
  const installationId = state.installationId!
  const body = commentBody(input)

  try {
    const existing = await deps.api.findComment(
      installationId,
      state.repository,
      state.pullRequest.number,
      COMMENT_MARKER,
    )

    if (existing) {
      // The comment on GitHub carries the head it reports. A writer whose head
      // is older than what is already there does not overwrite it, even though
      // the check above said this generation IS the head: the two reads are not
      // atomic, and between them somebody can push.
      const published = shaOfComment(existing.body)
      if (published && published !== state.generation.head_sha) {
        const fresher = await deps.pool.withGitHubAccount(login, async (db) => {
          const rows = await db.execute<{ head_sha: string }>(sql`
            SELECT head_sha FROM pull_requests WHERE id = ${state.pullRequest.id}::uuid`)
          return rows[0]?.head_sha ?? null
        })
        if (fresher && fresher !== state.generation.head_sha) {
          return `not written: the head moved to ${shortSha(fresher)} while this was being written`
        }
      }
      await deps.api.updateComment(installationId, state.repository, existing.id, body)
      await rememberComment(deps, login, state, existing.id)
      return 'updated'
    }

    const id = await deps.api.createComment(
      installationId,
      state.repository,
      state.pullRequest.number,
      body,
    )
    await rememberComment(deps, login, state, id)
    return 'created'
  } catch (err) {
    return `not written: ${describeApiFailure(err, 'write the comment')}`
  }
}

async function rememberComment(
  deps: LifecycleDeps,
  login: string,
  state: PublishState,
  commentId: number,
): Promise<void> {
  await deps.pool.withGitHubAccount(login, async (db) => {
    // Fenced in the statement, so two writers racing cannot leave the row
    // claiming an older head than the comment actually reports.
    await db.execute(sql`
      UPDATE pull_requests
      SET comment_id = ${commentId}, comment_sha = ${state.generation.head_sha},
          comment_updated_at = ${deps.clock.now().toISOString()},
          updated_at = ${deps.clock.now().toISOString()}
      WHERE id = ${state.pullRequest.id}::uuid AND head_sha = ${state.generation.head_sha}`)
  })
}

// ---------------------------------------------------------------------------
// The callback credential
// ---------------------------------------------------------------------------

export function hashCallback(token: string): Buffer {
  return createHash('sha256').update(token, 'utf8').digest()
}

/** How long an engine credential minted from a workflow identity is good for.
 *
 *  Shorter than the callback credential, because this one is spent continuously
 *  through a run rather than once at the end, and a run that outlives it is a
 *  run that was going to be killed by the job timeout anyway. Long enough to
 *  cover the slowest honest `af ci` and nothing beyond it. */
export const WORKFLOW_ENGINE_TTL_MS = 6 * 60 * 60 * 1000

/**
 * Trades a verified workflow identity for a credential the ingestion endpoint
 * accepts.
 *
 * A separate credential from the callback one, because they answer different
 * questions and have different blast radii. The callback credential says "this
 * job may publish the result for this commit" and is bound to one generation.
 * This one says "this job may report events for this organization", because an
 * event stream is not about a commit: it is about an environment coming up and
 * going down again, and it starts before anybody knows what the result will be.
 *
 * The scope is the organization the repository belongs to, which is the same
 * scope a pasted AF_CONTROL_PLANE_TOKEN has. What makes it better than a pasted
 * one is not that it can reach less, it is that it expires, that nobody has to
 * store it, and that it cannot be minted at all by a fork's pull request.
 *
 * Refused when the repository is not connected here, which is the same refusal
 * `issueCallback` gives and for the same reason: a signed statement about a
 * repository this control plane has never heard of proves who the job is
 * without giving it anywhere to report to.
 */
export async function issueWorkflowEngineToken(
  deps: LifecycleDeps,
  login: string,
  claim: SignedWorkflow & { workflowRunId: number | null },
): Promise<{ token: string; expiresAt: Date } | { refused: string }> {
  const now = deps.clock.now()
  const expiresAt = new Date(now.getTime() + WORKFLOW_ENGINE_TTL_MS)

  // Two contexts, because the tenant is the answer to the first one. The
  // repository lookup runs under the GitHub account, which is the only handle a
  // request with no session and no token has; the insert runs under the
  // organization that lookup resolved, because engine_tokens is isolated by
  // organization and a write with no tenant is a write the policy refuses.
  const orgId = await deps.pool.withGitHubAccount(login, async (db) => {
    const repo = await repositoryByName(db, claim.repository)
    return repo?.org_id ?? null
  })
  if (!orgId) {
    return { refused: `${claim.repository} is not connected to this control plane` }
  }

  // The same width and shape as every other engine token, so an operator
  // looking at the token list sees one kind of thing. The name says where it
  // came from, because a row nobody can account for is worse than a long list.
  const token = `aft_${randomBytes(32).toString('base64url')}`
  const hash = createHash('sha256').update(token, 'utf8').digest()
  const prefix = token.slice(0, 12)
  const name = claim.workflowRunId === null
    ? `${claim.repository} workflow`
    : `${claim.repository} run ${claim.workflowRunId}`

  await deps.pool.withTenant({ orgId }, async (db) => {
    await db.execute(sql`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix, kind, created_at, expires_at, workflow)
      VALUES (${orgId}::uuid, ${name.slice(0, 200)}, ${hash}, ${prefix}, 'engine',
              ${now.toISOString()}, ${expiresAt.toISOString()}, ${claimsOf(claim)}::jsonb)`)
  })

  return { token, expiresAt }
}

/**
 * Issues a credential scoped to one generation.
 *
 * Refused for a fork commit nobody has approved. That refusal is the second
 * half of "a fork stays secretless"; the first half is GitHub's, which withholds
 * secrets and the workflow identity token from a fork's pull request job
 * entirely. Both are real and neither is sufficient alone: GitHub's covers the
 * repository's own secrets, and this covers the credential this control plane
 * would otherwise hand out.
 *
 * Neither covers the third thing, and this comment used to read as though there
 * were only two. Both halves above are about what GitHub hands a job. Neither
 * says anything about what is already sitting on the machine the job runs on: on
 * a self hosted runner the Docker daemon, an existing registry login and the
 * network are ambient, and GitHub withholds none of them from a fork's code. The
 * engine's own fork gate is what covers that, and it has to, because this control
 * plane never sees that machine.
 */
export async function issueCallback(
  deps: LifecycleDeps,
  login: string,
  claim: {
    repository: string
    headSha: string
    workflowRunId: number | null
    /** Which workflow, out of the verified identity. Recorded HERE rather than
     *  when the report arrives, because the report presents the credential this
     *  call issues and not the identity that earned it: a reader of the row
     *  learns who wrote it rather than who it claims to be. */
    jobWorkflowRef: string
    /** Which attempt of the run, out of the same identity. GitHub increments it
     *  for every re-run of a run and signs it, so it is the only thing that
     *  tells a re-run apart from the attempt it replaces, and the only thing
     *  that tells either apart from a replay of a token. */
    runAttempt: number
  },
): Promise<{ token: string; generationId: string } | { refused: string }> {
  const token = randomBytes(32).toString('base64url')
  const hash = hashCallback(token)
  const now = deps.clock.now()

  // A suspended organization is refused here, where the credential is minted,
  // rather than only at /v1/events where it was already refused. A customer
  // whose organization is stopped used to watch this call succeed and then
  // watch ingestion fail, which points them at the reporting path instead of at
  // their billing state.
  //
  // Its own read rather than a clause in the transaction below. That
  // transaction is scoped to the GitHub account, and from that scope the
  // organizations table is reachable only through the policy matching
  // organizations.github_login against the account, so an organization whose
  // installation sits on any other login reads back as zero rows: silence that
  // is indistinguishable from "not suspended", on the one question being asked.
  // suspensionReason runs under the tenant, where the ordinary policy covers it,
  // and it is the same function /v1/events calls, so the two paths cannot drift
  // apart on what counts as suspended.
  //
  // Missing repository is left to the transaction, which owns that sentence.
  const owner = await deps.pool.withGitHubAccount(login, (db) =>
    repositoryByName(db, claim.repository),
  )
  if (owner) {
    const suspended = await suspensionReason(deps.pool, owner.org_id)
    if (suspended !== null) {
      return {
        refused:
          `This organization is suspended, so no credential is issued for ` +
          `${shortSha(claim.headSha)}: ${suspended}. Checks that are already running are ` +
          `untouched.`,
      }
    }
  }

  const result: { refused: string } | { generationId: string } = await deps.pool.withGitHubAccount(
    login,
    async (db) => {
      const repo = await repositoryByName(db, claim.repository)
      if (!repo)
        return {
          refused: `${claim.repository} is not connected to this control plane`,
        }

      const rows = await db.execute<{
        id: string
        state: GenerationState
        from_fork: boolean
        approved_sha: string | null
        pr_head: string
        workflow_run_id: string | null
        reported_by: string | null
        never_started: boolean
      }>(sql`
      SELECT g.id, g.state::text AS state, p.from_fork, p.approved_sha, p.head_sha AS pr_head,
             g.workflow_run_id::text AS workflow_run_id, g.reported_by,
             (g.state = 'unverified' AND g.started_at IS NULL
              AND g.detail IS NOT DISTINCT FROM ${TIMED_OUT_DETAIL}) AS never_started
      FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id
      WHERE p.repository_id = ${repo.id}::uuid AND g.head_sha = ${claim.headSha}`)
      const generation = rows[0]
      if (!generation) {
        return { refused: `no check is waiting on ${shortSha(claim.headSha)}` }
      }
      if (generation.from_fork && generation.approved_sha !== claim.headSha) {
        return {
          refused:
            `${shortSha(claim.headSha)} is from a fork and has not been approved. A maintainer who ` +
            `has read this exact commit adds the \`${FORK_APPROVAL_LABEL}\` label.`,
        }
      }

      const reportedBy = reportedByFor(claim.jobWorkflowRef, claim.runAttempt)

      // A RE-RUN FROM THE ACTIONS TAB IS A SECOND ATTEMPT THAT COULD NOT REPORT,
      // AND THE JOB WENT GREEN SAYING SO TO NOBODY.
      //
      // GitHub has three Re-run buttons and this control plane heard two. The
      // two on a CHECK send `check_run` or `check_suite` rerequested, and
      // handleRerequest above reopens the generation for both. The one in the
      // Actions tab re-runs the WORKFLOW RUN: GitHub starts a second ATTEMPT of
      // the same run id and delivers `workflow_run`, and sends neither
      // rerequested event, because no check asked for anything. So nothing
      // reopened the generation, this call found it concluded, and it answered
      // 409 "the check on <sha> is already passed" to the one party that was at
      // that moment checking the commit.
      //
      // Every re-run done on this repository on 2026-09-04 hit it: six, on pull
      // requests 224 through 229, all six reporting `completed/success` with
      // their report step SKIPPED, because the workflow read the refusal as the
      // fork case. The check went on showing the verdict of the attempt that had
      // been replaced, and four of those six re-runs were done in order to
      // CONFIRM a fix and were each read as a confirmation. A check that reports
      // the result of a run whose result it refused is worse than no check.
      //
      // The party that knows a re-run is happening is the run itself, which is
      // the principle the `workflow_run` binding above already rests on. It says
      // so the same way it says which run it is, by trading a workflow identity
      // for a credential, and that identity names the attempt.
      //
      // NARROWLY THE SAME RUN, DELIBERATELY. A claim from a DIFFERENT run for a
      // commit whose check has concluded is still refused, and that is not an
      // oversight. The console's "start an environment" dispatch runs the same
      // workflow file on a pull request's head and claims with the same shape of
      // identity, and it never reports, because it runs `af up` rather than the
      // check. Reopening for any run would mean asking for an environment
      // silently discarded a recorded verdict and left the check running until
      // the deadline. What a person wanting another opinion from a fresh run
      // presses is Re-run, which sends rerequested and is handled above.
      const concluded = generation.state !== 'queued' && generation.state !== 'running'
      const sameRun =
        claim.workflowRunId !== null && generation.workflow_run_id === String(claim.workflowRunId)
      // `?? 1` rather than a refusal to act: a row whose reported_by this cannot
      // parse was written by an older version of this file, where the format was
      // the same and the first attempt was the only one recorded.
      const claimedAttempt = attemptIn(generation.reported_by) ?? 1
      const anotherAttempt = sameRun && claim.runAttempt > claimedAttempt

      // THE CHECK GAVE UP ON A RUN THAT WAS STILL IN GITHUB'S QUEUE. On
      // 2026-12-23 the check on pull request 975 timed out at 06:05 and its job
      // was given a machine at 06:40. The job was refused here, so it went red
      // with nothing wrong and the check kept saying nothing had come back.
      // Nobody started and nothing was verified, so there is no verdict to lose
      // and the first run to arrive is the one that was waited for. A check that
      // concluded in any other way is not this: only the sweeper writes that
      // sentence, and only a claim sets started_at.
      const lateStart = generation.never_started

      if (concluded && !anotherAttempt && !lateStart) {
        // Two refusals, and they are different facts. The same run at the same
        // attempt has had its turn: GitHub's identity token stays valid for
        // minutes after the report has landed, so a replayed one could otherwise
        // ask for a second credential and put a recorded verdict back to
        // running with nothing on the way. An EARLIER attempt is the same
        // replay one step out, from the token of the attempt that was replaced.
        // Anything else is another run, which the paragraph above leaves alone.
        return {
          refused: sameRun
            ? `this run's attempt ${claim.runAttempt} has already had its turn on ` +
              `${shortSha(claim.headSha)}. A credential is good for one report, and a re-run of ` +
              `the workflow run is a new attempt, which is issued its own.`
            : `the check on ${shortSha(claim.headSha)} is already ${generation.state}`,
        }
      }

      if (anotherAttempt || lateStart) {
        // The reset, and it DISCARDS a recorded verdict on purpose: a second
        // attempt is running, so the previous answer is no longer the answer,
        // which is exactly what the Re-run button already does.
        //
        // THE STATE IS COMPARED AND SET IN THE WHERE CLAUSE, not trusted from
        // the read above, because the read and this write are two statements and
        // anything holding an identity token can reach this endpoint. A job whose
        // first request timed out asks again, so one attempt can be inside that
        // window twice, and without this clause both requests are issued a
        // credential while the row holds only the second. The ordering "two
        // claims from the same re-run arrive together" in prlifecycle.test.ts
        // holds the row lock until both claims are waiting on it, so it is this
        // clause, not the comparison above, that the test measures. There was a
        // second clause here refusing the run and attempt already recorded; it
        // is gone, because the comparison above refuses that on a concluded
        // check and on a running one a job asking twice is a job whose first
        // request timed out, which has always been served.
        //
        // GREATEST rather than `attempt + 1`, because both routes to another
        // attempt can be taken for ONE press. The Re-run button reopens the
        // generation and asks GitHub to re-run the run, and the run GitHub then
        // starts claims here; counting both would tell a customer their first
        // re-run was attempt 3. GitHub's own attempt number is the one a person
        // can see in the Actions tab, so the count follows it and never goes
        // backwards.
        //
        // A CONCLUDED CHECK ALWAYS MOVES THE COUNT, whatever number GitHub gave
        // the run. A late first run is attempt 1 on a row that says 1, and
        // without this it would adopt the check run that already says timed out,
        // which GitHub does not move back out of completed.
        const attempt = concluded
          ? sql`GREATEST(attempt + 1, ${claim.runAttempt})`
          : sql`GREATEST(attempt, ${claim.runAttempt})`
        const reopened = await db.execute<{ id: string }>(sql`
        UPDATE pr_generations
        SET callback_hash = ${hash},
            callback_expires_at = ${new Date(now.getTime() + CALLBACK_TTL_MS).toISOString()}::timestamptz,
            reported_by = ${reportedBy},
            workflow_run_id = ${claim.workflowRunId},
            attempt = ${attempt},
            -- Cleared exactly when the attempt moves, because a check run
            -- belongs to one attempt: a completed one cannot be moved back out
            -- of completed at GitHub, so the attempt starting now needs its own
            -- and must not adopt the one whose tick is on the pull request.
            -- Unchanged when the count does not move, so the Re-run button's
            -- queued check run is the one this attempt then turns to
            -- in_progress rather than a third row.
            check_run_id = CASE WHEN ${attempt} = attempt
              THEN check_run_id ELSE NULL END,
            state = 'running',
            detail = NULL,
            verdict = NULL,
            env_id = NULL,
            started_at = ${now.toISOString()},
            finished_at = NULL,
            deadline_at = ${new Date(
              now.getTime() + (deps.deadlineMs ?? DEFAULT_DEADLINE_MS),
            ).toISOString()}::timestamptz,
            updated_at = ${now.toISOString()}
        WHERE id = ${generation.id}::uuid
          AND state = ${generation.state}::pr_generation_state
        RETURNING id`)
        if (!reopened[0]) {
          // The check moved between the read above and this write, which is the
          // only way this matches nothing. Worded as that rather than as a
          // refusal of the run, because the workflow now quotes this sentence
          // into its own failure and a run told it had had its turn when it had
          // not would send somebody looking in the wrong place.
          return {
            refused:
              `the check on ${shortSha(claim.headSha)} changed underneath this claim, so no ` +
              `credential was issued for attempt ${claim.runAttempt}. Something else reported or ` +
              `superseded it while this call was being served.`,
          }
        }
        return { generationId: generation.id }
      }

      const claimed = await db.execute<{ id: string }>(sql`
      UPDATE pr_generations
      SET callback_hash = ${hash},
          callback_expires_at = ${new Date(now.getTime() + CALLBACK_TTL_MS).toISOString()}::timestamptz,
          reported_by = ${reportedBy},
          -- THE RUN GETS THE WHOLE DEADLINE, FROM THE MOMENT IT STARTS. The one
          -- stamped when the commit was queued also counted the wait for a
          -- machine, so a run that waited forty minutes had five left. Not on a
          -- second request from the run that already holds the check, or asking
          -- again would keep a silent run alive.
          deadline_at = CASE
            WHEN state = 'queued'
              OR workflow_run_id IS DISTINCT FROM coalesce(${claim.workflowRunId}, workflow_run_id)
            THEN ${new Date(
              now.getTime() + (deps.deadlineMs ?? DEFAULT_DEADLINE_MS),
            ).toISOString()}::timestamptz
            ELSE deadline_at END,
          -- THE RUN THAT HOLDS THE CREDENTIAL IS THE RUN THAT IS REPORTING, and
          -- this used to coalesce the other way round, so a second run claiming
          -- a check that was still running took the credential and left the
          -- binding on the first. The first run's completion then ended the
          -- generation as "reported nothing" and withdrew the credential the
          -- second was about to report with. One row holds one hash, so the
          -- binding follows it.
          workflow_run_id = coalesce(${claim.workflowRunId}, workflow_run_id),
          -- What was said while it waited for a machine is over.
          detail = CASE WHEN state = 'queued' THEN NULL ELSE detail END,
          state = CASE WHEN state = 'queued' THEN 'running' ELSE state END,
          started_at = coalesce(started_at, ${now.toISOString()}),
          updated_at = ${now.toISOString()}
      WHERE id = ${generation.id}::uuid AND state IN ('queued', 'running')
      RETURNING id`)
      if (!claimed[0]) {
        // The sweeper or a newer commit concluded it after the read above.
        return {
          refused:
            `the check on ${shortSha(claim.headSha)} changed underneath this claim, so no ` +
            `credential was issued. Something else concluded it while this call was being served.`,
        }
      }
      return { generationId: generation.id }
    },
  )

  if ('refused' in result) return result

  // Published here, and it has to be. The transaction above moved the
  // generation from queued to running and bound it to the run that just proved
  // which run it is, and neither of those is a fact until GitHub has been told.
  // Without this the check reads "Waiting for a runner" for the whole twenty
  // minutes a runner is plainly working, which is the same complaint this
  // whole change is about one size smaller: a state that is correct about its
  // own knowledge and stale about the world.
  await publish(deps, login, result.generationId)
  return { token, generationId: result.generationId }
}

// ---------------------------------------------------------------------------
// Teardown
// ---------------------------------------------------------------------------

/** Asks for the environment behind a generation to be removed.
 *
 *  Not exported. The console's teardown verb writes its own row, because it
 *  runs on a connection scoped to the tenant and this one runs on a connection
 *  scoped to the GitHub account, and a function that had to work under both
 *  would take the scope as an argument, which is a seam nobody needs yet. */
async function requestTeardownFor(
  deps: LifecycleDeps,
  login: string,
  generationId: string,
  reason: string,
): Promise<void> {
  await deps.pool.withGitHubAccount(login, async (db) => {
    const rows = await db.execute<{
      org_id: string
      env_id: string | null
      workflow_run_id: string | null
      repository_id: string
    }>(sql`
      SELECT g.org_id, g.env_id, g.workflow_run_id::text AS workflow_run_id, p.repository_id
      FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id
      WHERE g.id = ${generationId}::uuid`)
    const row = rows[0]
    if (!row) return
    if (!row.env_id && !row.workflow_run_id) {
      // Nothing to reach. Recording a request nothing can act on would put
      // "teardown pending" on a pull request forever, which reads as a leak
      // rather than as there being nothing to remove.
      return
    }
    await db.execute(sql`
      INSERT INTO teardown_requests (
        org_id, env_id, repository_id, workflow_run_id, generation_id, reason, requested_at, updated_at)
      SELECT ${row.org_id}::uuid, ${row.env_id}, ${row.repository_id}::uuid,
             ${row.workflow_run_id}::bigint, ${generationId}::uuid, ${reason.slice(0, 200)},
             ${deps.clock.now().toISOString()}::timestamptz, ${deps.clock.now().toISOString()}::timestamptz
      -- One live request per generation. Four deliveries can each decide the
      -- work should stop, and four teardown requests for one environment is
      -- four cancels and three confusing rows.
      WHERE NOT EXISTS (
        SELECT 1 FROM teardown_requests t
        WHERE t.generation_id = ${generationId}::uuid AND t.state IN ('pending', 'leased'))`)
  })
}

export interface TeardownSweep {
  acknowledged: number
  retried: number
  abandoned: number
}

/**
 * Works through the teardown queue.
 *
 * A LEASE, not a flag, and the takeover is the point: a process that dies
 * holding a request leaves a row the next pass takes when the lease expires,
 * rather than a row nobody may touch again.
 *
 * ACKNOWLEDGED MEANS THE RUNTIME SAID SO. The workflow run reached a terminal
 * status at GitHub, or the engine reported the environment torn down. Until then
 * the request waits, and a run that is still going is not a failed attempt: it is
 * looked at again later and nothing is asked of it.
 */
export async function sweepTeardowns(deps: LifecycleDeps): Promise<TeardownSweep> {
  const now = deps.clock.now()
  const holder = deps.holder ?? 'control-plane'
  const sweep: TeardownSweep = { acknowledged: 0, retried: 0, abandoned: 0 }

  // Two steps, and the split is not tidiness. A sweeper has no tenant, so on
  // that connection the only policy that admits anything is the narrow read in
  // migration 0021: due rows, SELECT, nothing else. It cannot write, and it
  // cannot see the repository the request names. So it reads WHICH work is due
  // here and does everything else on a connection scoped to that work's own
  // organization, where the ordinary tenant policy applies.
  //
  // The precedent is migration 0016. sweepDeviceAuthorizations ran for the life
  // of the process and deleted zero rows, forever, because every policy on that
  // table keyed on a value the sweeper did not declare, and a DELETE that
  // matches nothing reports success.
  const due = await deps.pool.withSweeper(async (db) =>
    db.execute<{ id: string; org_id: string }>(sql`
      SELECT id, org_id FROM teardown_requests
      WHERE state IN ('pending', 'leased')
        AND (leased_until IS NULL OR leased_until < ${now.toISOString()}::timestamptz)
      -- The one that has waited longest since its last look, so that twenty long
      -- runs do not keep the others from ever being looked at.
      ORDER BY coalesce(leased_until, requested_at)
      LIMIT 20`),
  )

  const claimed: {
    id: string
    org_id: string
    env_id: string | null
    workflow_run_id: string | null
    attempts: number
    requested_at: Date | string
    repository: string | null
  }[] = []

  for (const candidate of due) {
    // The claim is a compare-and-set rather than a lock held across the work.
    // Two replicas sweeping at the same instant is the ordinary case, and the
    // one that loses this UPDATE gets no row back and moves on.
    const taken = await deps.pool.withTenant({ orgId: candidate.org_id }, async (db) => {
      const rows = await db.execute<{
        id: string
        org_id: string
        env_id: string | null
        workflow_run_id: string | null
        attempts: number
        requested_at: Date | string
        repository_id: string | null
      }>(sql`
        UPDATE teardown_requests
        SET state = 'leased', lease_holder = ${holder},
            leased_until = ${new Date(now.getTime() + TEARDOWN_LEASE_MS).toISOString()}::timestamptz,
            attempts = attempts + 1,
            updated_at = ${now.toISOString()}
        WHERE id = ${candidate.id}::uuid
          AND state IN ('pending', 'leased')
          AND (leased_until IS NULL OR leased_until < ${now.toISOString()}::timestamptz)
        RETURNING id, org_id, env_id, workflow_run_id::text AS workflow_run_id,
                  attempts, requested_at, repository_id::text AS repository_id`)
      const row = rows[0]
      if (!row) return null
      // The repository is read separately rather than joined into the UPDATE.
      // A LEFT JOIN there produces one row per repository when repository_id is
      // null, which is an ambiguous update and several RETURNING rows for one
      // request.
      let repository: string | null = null
      if (row.repository_id) {
        const repos = await db.execute<{ full_name: string }>(sql`
          SELECT full_name FROM repositories WHERE id = ${row.repository_id}::uuid`)
        repository = repos[0]?.full_name ?? null
      }
      return { ...row, repository }
    })
    if (taken) claimed.push(taken)
  }

  for (const request of claimed) {
    const outcome = await attemptTeardown(deps, request)
    if (outcome.done) {
      sweep.acknowledged += 1
      await finishTeardown(deps, request.id, request.org_id, request.env_id, 'acknowledged', null)
      continue
    }
    const waits =
      outcome.waiting === true &&
      now.getTime() - new Date(request.requested_at).getTime() < LONGEST_WAIT_MS
    if (!waits && (outcome.waiting || request.attempts >= TEARDOWN_ATTEMPTS)) {
      sweep.abandoned += 1
      await finishTeardown(
        deps,
        request.id,
        request.org_id,
        request.env_id,
        'abandoned',
        outcome.error,
      )
      continue
    }
    sweep.retried += 1
    // Scoped to the tenant, like every other write here. The sweeper's own
    // connection may only READ its queue: the policy in migration 0021 is FOR
    // SELECT, deliberately, so an UPDATE on it matches nothing and reports
    // success. This was written as withoutTenant and the lease was never given
    // back, which is migration 0016's defect exactly, one release later.
    await deps.pool.withTenant({ orgId: request.org_id }, async (db) => {
      await db.execute(sql`
        UPDATE teardown_requests
        SET state = 'pending', lease_holder = NULL,
            leased_until = ${waits ? new Date(now.getTime() + LOOK_AGAIN_MS).toISOString() : null}::timestamptz,
            attempts = attempts - ${waits ? 1 : 0},
            last_error = ${outcome.error}, updated_at = ${now.toISOString()}
        WHERE id = ${request.id}::uuid`)
    })
  }

  return sweep
}

async function attemptTeardown(
  deps: LifecycleDeps,
  request: {
    id: string
    org_id: string
    env_id: string | null
    workflow_run_id: string | null
    repository: string | null
  },
): Promise<{ done: boolean; error: string | null; waiting?: boolean }> {
  // The engine's own word first. An environment the engine has already reported
  // torn down is gone whatever GitHub says about the run, which can go on for a
  // long time with jobs that are not ours.
  if (request.env_id) {
    const alreadyGone = await deps.pool.withTenant({ orgId: request.org_id }, async (db) => {
      const rows = await db.execute<{ state: string }>(sql`
        SELECT state::text AS state FROM environments WHERE env_id = ${request.env_id}`)
      return rows[0]?.state === 'torn_down'
    })
    if (alreadyGone) return { done: true, error: null }
  }

  if (!request.workflow_run_id || !request.repository) {
    return {
      done: false,
      error:
        'There is no workflow run holding this environment, so this control plane has no route ' +
        'to the machine it is on. It holds no cluster credential and no address by design. Run ' +
        '`af down` on that branch, or `af env prune` on the machine that built it.',
    }
  }

  const installationId = await deps.pool.withTenant({ orgId: request.org_id }, async (db) =>
    installationFor(db, request.repository!),
  )
  if (installationId === null) {
    return {
      done: false,
      error: 'this account has no active GitHub App installation',
    }
  }

  try {
    const run = await deps.api.workflowRun(
      installationId,
      request.repository,
      Number(request.workflow_run_id),
    )
    if (run === null) {
      // GitHub has no such run. It was deleted along with its logs, and a run
      // that no longer exists is not running.
      return { done: true, error: null }
    }
    if (run.status === 'completed') {
      // The job ended, and `af ci` tears down on every exit including a
      // cancelled one. This is the acknowledgement.
      return { done: true, error: null }
    }
    // Never cancelled, whatever asked for this. See the top of this file.
    return {
      done: false,
      waiting: true,
      error:
        'The workflow run has not ended yet. It is not cancelled, because GitHub can only cancel ' +
        'every job of a run and the others are not ours. Antifailure removes the environment ' +
        'when its own job ends.',
    }
  } catch (err) {
    return {
      done: false,
      error: describeApiFailure(err, 'reach the workflow run'),
    }
  }
}

async function finishTeardown(
  deps: LifecycleDeps,
  id: string,
  orgId: string,
  envId: string | null,
  state: 'acknowledged' | 'abandoned',
  error: string | null,
): Promise<void> {
  const now = deps.clock.now()
  await deps.pool.withTenant({ orgId }, async (db) => {
    await db.execute(sql`
      UPDATE teardown_requests
      SET state = ${state}, lease_holder = NULL, leased_until = NULL,
          last_error = ${error}, acknowledged_at = ${state === 'acknowledged' ? now.toISOString() : null},
          updated_at = ${now.toISOString()}
      WHERE id = ${id}::uuid`)

    // The environments row moves ONLY on an acknowledgement. It used to move on
    // the request, which is how the console's teardown button changed a word on
    // a page while the containers kept running.
    if (state === 'acknowledged' && envId) {
      await db.execute(sql`
        UPDATE environments
        SET state = 'torn_down', torn_down_at = coalesce(torn_down_at, ${now.toISOString()}),
            updated_at = ${now.toISOString()}
        WHERE env_id = ${envId} AND state <> 'torn_down'`)
    }
  })
}

// ---------------------------------------------------------------------------
// The deadline
// ---------------------------------------------------------------------------

/**
 * Finishes generations that never said anything.
 *
 * A check that spins for a week is worse than one that gives up, because
 * nobody can tell it from a slow one, and a required check that never
 * concludes holds a merge forever with no explanation.
 */
export async function sweepGenerations(deps: LifecycleDeps): Promise<{ timedOut: number }> {
  const now = deps.clock.now()
  // Read on the connection with no tenant, write on the one scoped to the
  // account. The narrow policy in migration 0021 lets a sweeper SEE its own
  // queue and nothing else; everything the lifecycle writes goes through the
  // account scope the delivery policies are written against. Doing the UPDATE
  // here instead would match zero rows and report success, which is migration
  // 0016's defect exactly.
  const due = await deps.pool.withSweeper(async (db) =>
    db.execute<{ id: string; org_id: string }>(sql`
      SELECT id, org_id FROM pr_generations
      WHERE state IN ('queued', 'running') AND deadline_at < ${now.toISOString()}::timestamptz
      ORDER BY deadline_at
      LIMIT 50`),
  )

  let timedOut = 0
  for (const candidate of due) {
    const login = await accountLoginFor(deps, candidate.org_id)
    if (!login) continue
    if (await keptWaiting(deps, login, candidate.id)) continue
    const moved = await deps.pool.withGitHubAccount(login, async (db) =>
      db.execute<{ id: string }>(sql`
        UPDATE pr_generations
        SET state = 'unverified',
            detail = ${TIMED_OUT_DETAIL},
            finished_at = ${now.toISOString()},
            updated_at = ${now.toISOString()},
            callback_hash = NULL, callback_expires_at = NULL
        -- The deadline again, because a run can claim the check between the read
        -- above and this write, and the claim moves the deadline.
        WHERE id = ${candidate.id}::uuid AND state IN ('queued', 'running')
          AND deadline_at < ${now.toISOString()}::timestamptz
        RETURNING id`),
    )
    if (moved.length === 0) continue
    timedOut += 1
    await requestTeardownFor(deps, login, candidate.id, 'the check timed out')
    await publish(deps, login, candidate.id)
  }
  return { timedOut }
}

/**
 * Whether a check nobody has claimed is left open, because GitHub still has an
 * unfinished run for its commit.
 *
 * Forty five minutes without a word from a run that STARTED is silence. From one
 * that waits for a machine it is a long queue, and turning the check red for that
 * blames the change for how busy the runners are. Nobody has claimed the check,
 * so which run is ours is not known, and any unfinished one keeps it open.
 *
 * It ends all the same: when the runs end, after a day, or at once when GitHub
 * will not say. Then the check times out as before, and a run that starts later
 * opens it again.
 */
async function keptWaiting(
  deps: LifecycleDeps,
  login: string,
  generationId: string,
): Promise<boolean> {
  const state = await loadPublishState(deps, login, generationId)
  if (state?.generation.state !== 'queued' || state.installationId === null) return false
  let since: Date | null
  try {
    since = await deps.api.unfinishedSince(
      state.installationId,
      state.repository,
      state.generation.head_sha,
    )
  } catch (err) {
    console.error(`the runs of ${shortSha(state.generation.head_sha)} could not be read`, err)
    return false
  }
  const now = deps.clock.now()
  if (since === null) return false
  const waitedMs = now.getTime() - since.getTime()
  if (waitedMs >= LONGEST_WAIT_MS) return false

  const kept = await deps.pool.withGitHubAccount(login, async (db) =>
    db.execute<{ id: string }>(sql`
      UPDATE pr_generations
      SET deadline_at = ${new Date(now.getTime() + LOOK_AGAIN_MS).toISOString()}::timestamptz,
          detail = ${waitingDetail(waitedMs)}, updated_at = ${now.toISOString()}
      -- A run can claim the check while GitHub is asked, and then this is late.
      WHERE id = ${generationId}::uuid AND state = 'queued'
        AND deadline_at < ${now.toISOString()}::timestamptz
      RETURNING id`),
  )
  if (kept.length > 0) await publish(deps, login, generationId)
  return true
}

/** What the check says while it waits longer than usual. */
export function waitingDetail(waitedMs: number): string {
  const minutes = Math.max(1, Math.floor(waitedMs / 60_000))
  const waited =
    minutes < 120 ? `${minutes} ${minutes === 1 ? 'minute' : 'minutes'}` : `${Math.floor(minutes / 60)} hours`
  return (
    `This check has not started. The workflow run on GitHub has been open for ${waited}, ` +
    'and is probably waiting for a free machine. Your change did not cause this.'
  )
}

// ---------------------------------------------------------------------------

/** One sentence about a GitHub failure, with no status code and no JSON body.
 *  Both of those reach a pull request comment, where they help nobody. */
function describeApiFailure(err: unknown, what: string): string {
  if (err instanceof GitHubPermissionError) return err.message
  if (err instanceof GitHubApiError) {
    return `GitHub would not ${what}. ${err.message}`
  }
  return `Could not ${what}: ${err instanceof Error ? err.message : String(err)}`
}
