// The history of each check: what a run said, and what that means beside the
// runs before it.
//
// This file is the one place that decides whether a problem is new, was already
// there, is back again or is fixed. The console asks it, and so does the engine
// before it writes the report on a pull request, so the two cannot disagree.
//
// THE RULE UNDER ALL OF IT: nobody looking is not a pass. A finding has a row
// only while it is there, so its absence from a run says something only when
// that run looked at the place it was in. See migration 0053 for `looked`.

import { createHash } from 'node:crypto'
import { sql } from 'drizzle-orm'
import type { Db } from '@antifailure/db'
import { storable } from './storable.ts'
import { anotherRepository } from './runwriter.ts'

/** The most checks one run may record. The engine cuts at the same number and
 *  says so with `truncated`. */
export const MAX_CHECKS = 500
/** The most places one run may say it looked at. */
export const MAX_LOOKED = 1000
/** How many runs a strip shows, and how many are read to find where a failure
 *  began. A failure older than the second is said to be older, never dated. */
export const STRIP_RUNS = 30
export const HISTORY_RUNS = 100
/** How long a run may say nothing before it is shown as one that never ended. */
export const SILENT_AFTER_MS = 3 * 60 * 60 * 1000

export const CHECK_KINDS = ['workflow', 'invariant', 'check', 'finding'] as const
export type CheckKind = (typeof CHECK_KINDS)[number]
export type CheckResult = 'pass' | 'fail' | 'warn' | 'flaky' | 'none'

export interface RecordedCheck {
  key: string
  kind: CheckKind
  name: string
  place: string
  title: string
  result: CheckResult
  reason: string | null
  /** A run that looked here and has no such finding did not have it. */
  newScope: string
  /** A run that looked here and has no such finding no longer has it. */
  goneScope: string
}

export interface CheckRun {
  id: string
  branch: string
  commit: string | null
  pullRequest: number | null
  /** What started it, in the CI system's own word, and null when it did not say. */
  trigger: string | null
  /** It is an answer about its branch, and not a laptop's or a pull request's. */
  ofBranch: boolean
  /** GitHub signed for it as a run of its pull request. The commit is what the job
   *  says: GitHub signs the merge commit, and that names no head. */
  ofPullRequest: boolean
  state: 'running' | 'complete' | 'incomplete'
  reason: string | null
  truncated: boolean
  looked: ReadonlySet<string>
  startedAt: string
  finishedAt: string | null
  /** The row of the workflows it drove, which is the run the console lists. */
  listed: string | null
  checks: ReadonlyMap<string, RecordedCheck>
}

/** What one run said about one check. `gap` is no answer, whatever the cause. */
export type Mark = CheckResult | 'gap'

/**
 * new: the base branch was checked for it and does not have it.
 * known: the base branch has it.
 * worse: it comes and goes on the base branch, and fails every time here.
 * returned: the base branch had it before and did not have it last time.
 * fixed: the base branch has it every time, and this run looked and it is gone.
 * quiet: the same, for one that comes and goes on the base branch, where one
 *   good run says very little.
 * unknown: the base branch has never been checked for it.
 */
export type Relation = 'new' | 'known' | 'returned' | 'worse' | 'fixed' | 'quiet' | 'unknown'

export function isBad(mark: Mark): boolean {
  return mark === 'fail' || mark === 'warn' || mark === 'flaky'
}

/**
 * What `run` said about the check `check` describes.
 *
 * `scope` is which question is being asked of an absence. A run that did not
 * finish may still have rows, and a row is an answer; its silence is not.
 */
export function markOf(run: CheckRun, check: RecordedCheck, scope: 'newScope' | 'goneScope'): Mark {
  const row = run.checks.get(check.key)
  if (row) return row.result === 'none' ? 'gap' : row.result
  if (check.kind !== 'finding' || run.state !== 'complete' || run.truncated) return 'gap'
  const place = check[scope]
  return place !== '' && run.looked.has(place) ? 'pass' : 'gap'
}

export interface Comparison {
  relations: Record<string, Relation>
  /** What the base branch has and this run looked for and did not find. */
  fixed: RecordedCheck[]
  /** The same, for what does not fail every time there either. */
  quiet: RecordedCheck[]
  /** The run that had the last answer about a check, as its place in `base`. */
  decidedBy: Record<string, number>
}

/** One good run after a failure that shows in a share of the runs is luck this
 *  often. Under one time in twenty it counts as gone. */
const LUCK = 0.05

/**
 * How often one good run would be luck, from the runs since the failure was
 * first seen. A run where it passed only sometimes is half a failure.
 */
export function chanceOfLuck(marks: readonly Mark[]): number {
  const answers = marks.filter((m) => m !== 'gap')
  let first = -1
  answers.forEach((m, i) => { if (isBad(m)) first = i })
  const since = answers.slice(0, first + 1)
  if (since.length === 0) return 1
  const failed = since.reduce((n, m) => n + (m === 'flaky' ? 0.5 : isBad(m) ? 1 : 0), 0)
  return 1 - failed / since.length
}

/**
 * Compares one run with the base branch's completed runs, newest first.
 *
 * The newest of them that has an answer about a check decides, because the last
 * run may not have looked at everything. Anything older only tells a problem
 * nobody has seen from one that was there before.
 */
export function compareWithBase(run: CheckRun, base: readonly CheckRun[]): Comparison {
  const relations: Record<string, Relation> = {}
  const decidedBy: Record<string, number> = {}
  for (const check of run.checks.values()) {
    if (!isBad(check.result)) continue
    // A finding whose absence can never be read has only the last run to go by.
    // An older one may have been repaired since without anybody being able to say.
    const asked = check.kind === 'finding' && check.newScope === '' ? base.slice(0, 1) : base
    const all = asked.map((b) => markOf(b, check, 'newScope'))
    const marks = all.filter((m) => m !== 'gap')
    if (marks.length > 0) decidedBy[check.key] = all.findIndex((m) => m !== 'gap')
    if (marks.length === 0) relations[check.key] = 'unknown'
    // Only sometimes there and every time here is not the same problem.
    else if (marks[0] === 'flaky' && check.result === 'fail') relations[check.key] = 'worse'
    else if (isBad(marks[0]!)) relations[check.key] = 'known'
    else relations[check.key] = marks.some(isBad) ? 'returned' : 'new'
  }

  const fixed: RecordedCheck[] = []
  const quiet: RecordedCheck[] = []
  const seen = new Set<string>()
  for (const b of base) {
    for (const check of b.checks.values()) {
      if (seen.has(check.key) || !isBad(check.result)) continue
      seen.add(check.key)
      const marks = base.map((x) => markOf(x, check, 'goneScope'))
      const last = marks.findIndex((m) => m !== 'gap')
      if (last === -1 || !isBad(marks[last]!)) continue
      if (markOf(run, check, 'goneScope') !== 'pass') continue
      decidedBy[check.key] = last
      ;(chanceOfLuck(marks) < LUCK ? fixed : quiet).push(check)
    }
  }
  return { relations, fixed, quiet, decidedBy }
}

/** Where something began. `orEarlier` is true when no run before it has another
 *  answer, so it was already there the first time anybody looked. */
export interface Since {
  run: string
  orEarlier: boolean
  /** What that run said, which need not be what the newest one says. */
  mark: Mark
}

export interface CheckHistory {
  check: RecordedCheck
  /** The newest answer, and `gap` when no run that was read has one. */
  current: Mark
  /** Oldest first, one for each run in the strip. */
  strip: Mark[]
  /** The first run of the failure that is still there. */
  failingSince: Since | null
  /** The first run it failed in, of the runs that were read. */
  firstFailed: Since | null
  /** The newest two answers differ about whether there is a problem. */
  changed: boolean
  /** The last finished run has no such workflow, invariant or command. It was
   *  renamed or taken out, and that is not the same as repaired. */
  absent: boolean
}

/** The history of every check in `runs`, which are newest first. */
export function historyOf(runs: readonly CheckRun[]): CheckHistory[] {
  const checks = new Map<string, RecordedCheck>()
  for (const run of runs) {
    for (const check of run.checks.values()) if (!checks.has(check.key)) checks.set(check.key, check)
  }

  const latest = runs.find((run) => run.state === 'complete' && !run.truncated)
  const out: CheckHistory[] = []
  for (const check of checks.values()) {
    const marks = runs.map((run) => markOf(run, check, 'goneScope'))
    const answers = marks.flatMap((mark, at) => (mark === 'gap' ? [] : [{ mark, at }]))
    // A place nobody could ever read, such as a column of bytes. There is no
    // problem in it to follow.
    if (check.kind === 'finding' && answers.length === 0) continue
    const current = answers[0]?.mark ?? 'gap'

    let failingSince: Since | null = null
    if (isBad(current)) {
      const stop = answers.findIndex((a) => !isBad(a.mark))
      const first = answers[(stop === -1 ? answers.length : stop) - 1]!
      failingSince = { run: runs[first.at]!.id, orEarlier: stop === -1, mark: first.mark }
    }
    const failed = answers.filter((a) => isBad(a.mark))
    const oldest = failed[failed.length - 1]
    out.push({
      check,
      current,
      strip: marks.slice(0, STRIP_RUNS).reverse(),
      failingSince,
      firstFailed: oldest
        ? { run: runs[oldest.at]!.id, orEarlier: oldest.at === answers[answers.length - 1]!.at, mark: oldest.mark }
        : null,
      changed: answers.length > 1 && isBad(answers[0]!.mark) !== isBad(answers[1]!.mark),
      absent: check.kind !== 'finding' && latest !== undefined && !latest.checks.has(check.key),
    })
  }

  const rank = (h: CheckHistory) =>
    h.absent ? 5 : h.current === 'fail' ? 0 : h.current === 'flaky' ? 1 : h.current === 'warn' ? 2 : h.current === 'gap' ? 3 : 4
  return out.sort(
    (a, b) =>
      rank(a) - rank(b) ||
      CHECK_KINDS.indexOf(a.check.kind) - CHECK_KINDS.indexOf(b.check.kind) ||
      (a.check.key < b.check.key ? -1 : 1),
  )
}

// ---------------------------------------------------------------------------
// Reading what an engine sent
// ---------------------------------------------------------------------------

const RESULTS: ReadonlySet<string> = new Set(['pass', 'fail', 'warn', 'flaky', 'none'])

function words(value: unknown, max: number): string {
  // Cut and then made whole: a cut can fall inside an emoji, and Postgres
  // refuses the half that is left, as it refuses a NUL, and the batch with it.
  return typeof value === 'string' ? storable(value.trim().slice(0, max)) : ''
}

/** Reads the list one check at a time, so one this control plane cannot read
 *  does not take the others with it. It is counted, because a check that was
 *  dropped here must not look like one that is gone. */
export function decodeChecks(value: unknown): { checks: RecordedCheck[]; dropped: number } {
  const checks: RecordedCheck[] = []
  const keys = new Set<string>()
  let dropped = 0
  for (const item of Array.isArray(value) ? value : []) {
    const c = (item ?? {}) as Record<string, unknown>
    const key = words(c.key, 600)
    const name = words(c.name, 300)
    const kind = words(c.kind, 20) as CheckKind
    if (key === '' || name === '' || !CHECK_KINDS.includes(kind) || checks.length >= MAX_CHECKS) {
      dropped += 1
      continue
    }
    if (keys.has(key)) continue
    keys.add(key)
    checks.push({
      key,
      kind,
      name,
      place: words(c.place, 300),
      title: words(c.title, 300),
      // A word this version does not know is not a pass.
      result: (typeof c.result === 'string' && RESULTS.has(c.result) ? c.result : 'none') as CheckResult,
      reason: words(c.reason, 500) || null,
      newScope: words(c.new_scope, 300),
      goneScope: words(c.gone_scope, 300),
    })
  }
  return { checks, dropped }
}

export function decodeLooked(value: unknown): string[] {
  const out = new Set<string>()
  for (const item of Array.isArray(value) ? value : []) {
    const place = words(item, 300)
    if (place !== '' && out.size < MAX_LOOKED) out.add(place)
  }
  return [...out]
}

/** What GitHub signed about the job an engine token was given to. */
export interface SignedWorkflow {
  repository: string
  /** GitHub's own number for it, which a new name does not change. */
  repositoryId: string
  event: string
  ref: string
  sha: string
  runId: number
  runAttempt: number
}

/** The same out of the database, and null for anything that is not all of it. */
export function signedWorkflow(value: unknown): SignedWorkflow | null {
  if (typeof value !== 'object' || value === null) return null
  const { repository, repositoryId, event, ref, sha, runId, runAttempt } = value as Record<string, unknown>
  if (typeof repository !== 'string' || typeof event !== 'string') return null
  if (typeof ref !== 'string' || typeof sha !== 'string' || event === '') return null
  if (typeof repositoryId !== 'string' || repositoryId === '') return null
  if (!Number.isSafeInteger(runId) || !Number.isSafeInteger(runAttempt)) return null
  return { repository, repositoryId, event, ref, sha, runId: runId as number, runAttempt: runAttempt as number }
}

/** The events of GitHub whose ref and commit are the branch's own.
 *  pull_request_target, workflow_run and issue_comment name the default branch
 *  as well. engine/internal/env/trigger.go has the same list. */
const BRANCH_EVENTS: ReadonlySet<string> = new Set(['push', 'schedule', 'workflow_dispatch'])

/** What a verified identity says about its job, as a token keeps it. */
export function claimsOf(identity: SignedWorkflow): string {
  const { repository, repositoryId, event, ref, sha, runId, runAttempt } = identity
  return JSON.stringify({
    repository, repositoryId, event, ref, sha, runId, runAttempt,
  } satisfies SignedWorkflow)
}

/**
 * What started a run, and whether it is a run of its branch or of its pull
 * request. A pull request is compared with the runs that are.
 *
 * Only what GitHub signed decides. An engine can say that it is main, and so can
 * anybody who holds a token, so without a signature a run is kept and shown and
 * never compared with. That holds for a token somebody pasted, for a person's
 * terminal, and for a workflow's token from before the signature was kept.
 *
 * `run` is the name the run is kept under, and the signature has to be for exactly
 * that name. The environment's row is not asked. Any token of the organization
 * can have made it, so all it could add is a false no to a run of main.
 *
 * `otherCommit` is the sender's word, and can only take a run out of the
 * comparison. A job started for main can check out something else.
 */
export function startOf(
  engine: { kind: string; workflow: SignedWorkflow | null },
  repository: string,
  run: { branch: string; pullRequest: number | null; commit: string | null },
  payload: Record<string, unknown>,
): { trigger: string | null; ofBranch: boolean; ofPullRequest: boolean; otherCommit: boolean } {
  const said = engine.kind === 'cli' ? 'local' : words(payload.trigger, 100) || null
  const signed = engine.workflow
  if (signed === null) return { trigger: said, ofBranch: false, ofPullRequest: false, otherCommit: false }
  const here = signed.sha !== '' && !anotherRepository(engine, repository)
  const out = payload.checked_out
  return {
    // A timer of ours starts the workflow by hand, and the engine knows which.
    trigger: signed.event === 'workflow_dispatch' && said === 'timer' ? said : signed.event,
    ofBranch:
      here && BRANCH_EVENTS.has(signed.event) &&
      signed.ref === `refs/heads/${run.branch}`,
    ofPullRequest:
      here && signed.event === 'pull_request' && run.pullRequest !== null &&
      signed.ref === `refs/pull/${run.pullRequest}/merge`,
    // A pull request is checked as GitHub would merge it, or at its own head.
    otherCommit: out !== signed.sha &&
      !(signed.event === 'pull_request' && typeof out === 'string' && out === run.commit),
  }
}

/** The row one run is recorded under, whichever of its events arrives first. */
export function checkRunRowFor(orgId: string, repositoryId: string, runId: string): string {
  const hash = createHash('sha1').update(`check-run ${orgId} ${repositoryId} ${runId}`).digest()
  hash[6] = (hash[6]! & 0x0f) | 0x50
  hash[8] = (hash[8]! & 0x3f) | 0x80
  const hex = hash.toString('hex')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`
}

/** The project a run is of, which is its manifest's name. Empty when the run did
 *  not say, and then it is of no project that has a name. */
export function projectOf(payload: Record<string, unknown>): string {
  return words(payload.project, 200)
}

export interface IncomingChecks {
  runId: string
  /** See projectOf. */
  project: string
  envId: string | null
  branch: string
  baseBranch: string | null
  pullRequest: number | null
  commit: string | null
  /** What started the run, and whether it is an answer about its branch. */
  trigger: string | null
  ofBranch: boolean
  ofPullRequest: boolean
  otherCommit: boolean
  /** Who sends this. See writerOf. */
  writer: string
  startedAt: string
  /** When this server received it. */
  receivedAt: string
  /** When the event was sent. A run did not begin after that, whatever it says,
   *  or it would stay the newest one until that day came. */
  reportedAt: string
}

/**
 * Records that a run began, or how it ended.
 *
 * The end wins in either order. A start that arrives second changes nothing,
 * and an end that arrives alone is the whole run. A run that is never heard of
 * again stays `running`, which is read as a gap.
 *
 * Whoever began it is the only one who may end it. False when somebody else
 * tried, and then nothing has changed. Whether it is a run of its branch or of
 * its pull request was decided when the row was written, and stays so.
 */
export async function recordCheckRun(
  db: Db,
  orgId: string,
  repositoryId: string,
  run: IncomingChecks,
  end: null | {
    complete: boolean
    reason: string | null
    truncated: boolean
    looked: string[]
    finishedAt: string
    checks: RecordedCheck[]
  },
): Promise<boolean> {
  const id = checkRunRowFor(orgId, repositoryId, run.runId)
  const state = end === null ? 'running' : end.complete ? 'complete' : 'incomplete'
  const written = await db.execute<{ id: string }>(sql`
    INSERT INTO check_runs (
      id, org_id, repository_id, project, env_id, branch, base_branch, pull_request, commit_sha, trigger, of_branch,
      of_pull_request, other_commit, began_by, reported_at,
      state, reason, truncated, looked, started_at, finished_at)
    VALUES (
      ${id}::uuid, ${orgId}, ${repositoryId}::uuid, ${run.project}, ${run.envId}, ${run.branch},
      ${run.baseBranch}, ${run.pullRequest}, ${run.commit}, ${run.trigger}, ${run.ofBranch},
      ${run.ofPullRequest}, ${run.otherCommit}, ${run.writer}, ${end === null ? null : run.receivedAt}::timestamptz,
      ${state}, ${end?.reason ?? null}, ${end?.truncated ?? false},
      ARRAY(SELECT jsonb_array_elements_text(${JSON.stringify(end?.looked ?? [])}::jsonb)),
      LEAST(${run.startedAt}::timestamptz, ${run.reportedAt}::timestamptz),
      ${end?.finishedAt ?? null}::timestamptz)
    ON CONFLICT (id) DO UPDATE SET
      state = EXCLUDED.state,
      reason = EXCLUDED.reason,
      truncated = EXCLUDED.truncated,
      looked = EXCLUDED.looked,
      base_branch = COALESCE(EXCLUDED.base_branch, check_runs.base_branch),
      -- The job's own word, so it is given once and not changed at the end.
      commit_sha = COALESCE(check_runs.commit_sha, EXCLUDED.commit_sha),
      trigger = COALESCE(check_runs.trigger, EXCLUDED.trigger),
      other_commit = check_runs.other_commit OR EXCLUDED.other_commit,
      reported_at = EXCLUDED.reported_at,
      started_at = LEAST(check_runs.started_at, EXCLUDED.started_at),
      finished_at = EXCLUDED.finished_at
    WHERE check_runs.began_by = EXCLUDED.began_by
      AND check_runs.state = 'running' AND EXCLUDED.state <> 'running'
    RETURNING id`)
  if (written.length === 0) {
    // Its own second report changes nothing either, and is not somebody else's.
    const [row] = await db.execute<{ own: boolean }>(sql`
      SELECT began_by = ${run.writer} AS own FROM check_runs WHERE id = ${id}::uuid`)
    return row?.own === true
  }
  if (end === null || end.checks.length === 0) return true

  await db.execute(sql`
    INSERT INTO check_results (
      org_id, check_run_id, key, kind, name, place, title, result, reason, new_scope, gone_scope)
    SELECT ${orgId}, ${id}::uuid, c.key, c.kind, c.name, c.place, c.title, c.result, c.reason,
           c."newScope", c."goneScope"
    FROM jsonb_to_recordset(${JSON.stringify(end.checks)}::jsonb) AS c(
      key text, kind text, name text, place text, title text, result text, reason text,
      "newScope" text, "goneScope" text)
    ON CONFLICT (check_run_id, key) DO NOTHING`)
  return true
}

// ---------------------------------------------------------------------------
// Reading it back
// ---------------------------------------------------------------------------

interface RunRow extends Record<string, unknown> {
  id: string
  branch: string
  base_branch: string | null
  pull_request: number | null
  commit_sha: string | null
  trigger: string | null
  of_branch: boolean
  of_pull_request: boolean
  other_commit: boolean
  state: CheckRun['state']
  reason: string | null
  truncated: boolean
  looked: string[]
  started_at: string | Date
  finished_at: string | Date | null
  listed?: string | null
}

const iso = (v: string | Date) => new Date(v).toISOString()

async function withResults(db: Db, rows: readonly RunRow[]): Promise<CheckRun[]> {
  const results = rows.length === 0 ? [] : await db.execute<{
    check_run_id: string; key: string; kind: CheckKind; name: string; place: string; title: string
    result: CheckResult; reason: string | null; new_scope: string; gone_scope: string
  }>(sql`
    SELECT check_run_id, key, kind, name, place, title, result, reason, new_scope, gone_scope
    FROM check_results
    WHERE check_run_id IN (${sql.join(rows.map((r) => sql`${r.id}::uuid`), sql`, `)})
    ORDER BY key`)
  const byRun = new Map<string, Map<string, RecordedCheck>>()
  for (const r of results) {
    let of = byRun.get(r.check_run_id)
    if (!of) byRun.set(r.check_run_id, (of = new Map()))
    of.set(r.key, {
      key: r.key, kind: r.kind, name: r.name, place: r.place, title: r.title, result: r.result,
      reason: r.reason, newScope: r.new_scope, goneScope: r.gone_scope,
    })
  }
  return rows.map((r) => ({
    id: r.id,
    branch: r.branch,
    commit: r.commit_sha,
    pullRequest: r.pull_request,
    trigger: r.trigger,
    ofBranch: r.of_branch && !r.other_commit,
    ofPullRequest: r.of_pull_request && !r.other_commit,
    state: r.state,
    reason: r.reason,
    truncated: r.truncated,
    looked: new Set(r.looked),
    startedAt: iso(r.started_at),
    finishedAt: r.finished_at === null ? null : iso(r.finished_at),
    listed: r.listed ?? null,
    checks: byRun.get(r.id) ?? new Map(),
  }))
}

export interface Base {
  /** The branch it is compared with. */
  branch: string
  /** `branch` when the branch itself was checked. `merged` when it never was,
   *  and the pull requests merged into it stand in for it. */
  source: 'branch' | 'merged'
  /** Completed runs, newest first. Empty when there is nothing to compare with. */
  runs: CheckRun[]
}

/**
 * The completed runs a run is compared with: those of the branch it would merge
 * into, that ended before it did, of the same project.
 *
 * The workflow a customer copies checks pull requests and never the branch they
 * merge into. Such a branch has no run of its own, and its last known state is
 * what the last pull request merged into it was checked as.
 */
export async function baseFor(
  db: Db,
  repositoryId: string,
  run: { id: string | null; project: string; branch: string; baseBranch: string | null; pullRequest: number | null; before: string },
): Promise<Base> {
  const [repo] = await db.execute<{ default_branch: string }>(sql`
    SELECT default_branch FROM repositories WHERE id = ${repositoryId}::uuid`)
  const branch = run.baseBranch ?? repo?.default_branch ?? 'main'

  const own = await db.execute<RunRow>(sql`
    SELECT * FROM check_runs
    WHERE org_id = current_org() AND repository_id = ${repositoryId}::uuid AND project = ${run.project}
      AND branch = ${branch} AND of_branch AND NOT other_commit AND state = 'complete'
      AND finished_at < ${run.before}::timestamptz
      AND (${run.id}::uuid IS NULL OR id <> ${run.id}::uuid)
    ORDER BY started_at DESC LIMIT ${STRIP_RUNS}`)
  if (own.length > 0) return { branch, source: 'branch', runs: await withResults(db, own) }

  const merged = await db.execute<RunRow>(sql`
    SELECT c.* FROM check_runs c
    JOIN pull_requests p ON p.repository_id = c.repository_id AND p.number = c.pull_request
    WHERE c.org_id = current_org() AND c.repository_id = ${repositoryId}::uuid AND c.project = ${run.project}
      AND c.state = 'complete' AND p.state = 'merged' AND p.base_ref = ${branch}
      -- Checked before the merge and by the pull request's own workflow. A run
      -- of the same commit from a laptop, or one sent in later, is neither. The
      -- commit is what the job says. A job can say another one only about its own
      -- pull request, whose code it runs and which could report anything anyway.
      AND c.of_pull_request AND NOT c.other_commit AND c.reported_at <= p.closed_at
      AND c.commit_sha = p.head_sha
      AND p.closed_at < ${run.before}::timestamptz
      AND (${run.pullRequest}::integer IS NULL OR c.pull_request <> ${run.pullRequest}::integer)
    ORDER BY p.closed_at DESC, c.started_at DESC LIMIT ${STRIP_RUNS}`)
  return { branch, source: 'merged', runs: await withResults(db, merged) }
}

/** The comparison as it leaves this server. `base` is null when there is no
 *  completed run to compare with, and then nothing is called new or fixed. */
export function comparisonOf(run: CheckRun, base: Base) {
  const last = base.runs[0]
  if (!last) return { base: null, branch: base.branch, relations: {}, fixed: [], quiet: [], decided: {} }
  const { relations, fixed, quiet, decidedBy } = compareWithBase(run, base.runs)
  const named = ({ key, kind, name, place, title }: RecordedCheck) => ({ key, kind, name, place, title })
  return {
    base: {
      branch: base.branch,
      source: base.source,
      commit: last.commit,
      pull_request: last.pullRequest,
      finished_at: last.finishedAt,
    },
    branch: base.branch,
    relations,
    fixed: fixed.map(named),
    quiet: quiet.map(named),
    // Only where it is not the run named above, which is what a reader assumes.
    decided: Object.fromEntries(Object.entries(decidedBy).flatMap(([key, at]) =>
      at === 0 ? [] : [[key, { commit: base.runs[at]!.commit, pull_request: base.runs[at]!.pullRequest }]])),
  }
}

/** The row `r` of the workflows that the run `c` drove. An environment is named
 *  after its branch and used again, so the time says which run it was, and the
 *  job that began both says that it is the same one's. A run from before that was
 *  kept names nobody, is older than every run here, and is never the evidence. */
const droveBy = sql.raw(`
  e.org_id = c.org_id AND e.env_id = c.env_id AND e.repository_id = c.repository_id
  AND r.began_by = c.began_by
  AND r.started_at >= c.started_at
  AND (c.finished_at IS NULL OR r.started_at <= c.finished_at)`)

/** One recorded run, by its own row, by the row of the workflows it ran, or by
 *  the commit of a pull request and the environment that checked it. Two projects
 *  of a repository check the same commit, and only the environment tells them
 *  apart. */
export async function findCheckRun(
  db: Db,
  by: { runId: string } | { pr: number; commit: string; environment: string },
): Promise<(CheckRun & { repositoryId: string; project: string; baseBranch: string | null }) | null> {
  const rows = 'runId' in by
    ? await db.execute<RunRow & { repository_id: string; project: string }>(sql`
        SELECT c.* FROM check_runs c
        WHERE c.org_id = current_org() AND (c.id = ${by.runId}::uuid OR EXISTS (
          SELECT 1 FROM runs r JOIN environments e ON e.id = r.environment_id
          WHERE r.id = ${by.runId}::uuid AND ${droveBy}))
        ORDER BY c.started_at DESC LIMIT 1`)
    : await db.execute<RunRow & { repository_id: string; project: string }>(sql`
        SELECT c.* FROM check_runs c
        WHERE c.org_id = current_org() AND c.pull_request = ${by.pr}
          AND c.commit_sha = ${by.commit} AND c.env_id = ${by.environment}
          -- Of the repository the report is about, chosen as runs.report chooses it.
          AND c.repository_id = (
            SELECT p.repository_id FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id
            WHERE p.number = ${by.pr} AND g.head_sha = ${by.commit}
            ORDER BY g.queued_at DESC LIMIT 1)
        -- Anybody with a token can write a row that names this pull request. What
        -- GitHub signed for it comes first, however old it is.
        ORDER BY (c.of_pull_request AND NOT c.other_commit) DESC, c.started_at DESC LIMIT 1`)
  if (!rows[0]) return null
  const [run] = await withResults(db, [rows[0]])
  return { ...run!, repositoryId: rows[0].repository_id, project: rows[0].project, baseBranch: rows[0].base_branch }
}

/** What a reader is told about a run in a strip. */
export function describeRun(run: CheckRun, now: Date) {
  const silent = now.getTime() - new Date(run.startedAt).getTime() > SILENT_AFTER_MS
  return {
    id: run.id,
    branch: run.branch,
    commit: run.commit,
    pullRequest: run.pullRequest,
    trigger: run.trigger,
    ofBranch: run.ofBranch,
    ofPullRequest: run.ofPullRequest,
    state: run.state === 'running' && silent ? ('silent' as const) : run.state,
    reason: run.reason,
    startedAt: run.startedAt,
    listed: run.listed,
  }
}

/** The newest runs of one project, on one branch or on all of them. `own`
 *  leaves out every run that is not an answer about its branch: a laptop's, and
 *  a pull request's from a fork's branch that is called main too. */
export async function recentCheckRuns(
  db: Db,
  repositoryId: string,
  project: string,
  branch: string | null,
  own: boolean,
): Promise<CheckRun[]> {
  const rows = await db.execute<RunRow>(sql`
    SELECT c.*, (
      SELECT r.id FROM runs r JOIN environments e ON e.id = r.environment_id
      WHERE ${droveBy}
      ORDER BY r.started_at LIMIT 1) AS listed
    FROM check_runs c
    WHERE c.org_id = current_org() AND c.repository_id = ${repositoryId}::uuid AND c.project = ${project}
      AND (${branch}::text IS NULL OR c.branch = ${branch})
      AND (NOT ${own}::boolean OR (c.of_branch AND NOT c.other_commit))
    ORDER BY c.started_at DESC LIMIT ${HISTORY_RUNS}`)
  return withResults(db, rows)
}

/** The runs of a branch that are not answers about it, by what started them. */
export async function leftOutRuns(db: Db, repositoryId: string, project: string, branch: string): Promise<{ trigger: string | null; runs: number }[]> {
  const rows = await db.execute<{ trigger: string | null; runs: number }>(sql`
    SELECT trigger, count(*)::int AS runs FROM (
      SELECT trigger FROM check_runs
      WHERE org_id = current_org() AND repository_id = ${repositoryId}::uuid AND project = ${project}
        AND branch = ${branch} AND (NOT of_branch OR other_commit) AND pull_request IS NULL
      ORDER BY started_at DESC LIMIT ${HISTORY_RUNS}) recent
    GROUP BY trigger ORDER BY runs DESC, trigger`)
  return rows.map((r) => ({ trigger: r.trigger, runs: r.runs }))
}
