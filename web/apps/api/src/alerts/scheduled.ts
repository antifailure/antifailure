// What an engine says about a run the timer started.
//
// The timer hands its run to the engine as `scheduled-` and the id of the row, in
// the run_id input that the workflow file has. The engine sends the same three
// events it sends for a workload and names that id in them, so
// workloads/projection.ts passes them here.
//
// Every write names the states it may leave. So the same report twice writes
// once, and a start that arrives after the end changes nothing. A report that
// comes after the deadline is still taken, because it is the truth and what was
// said before it was only that nobody had heard.
//
// The run belongs to the first job that reports on it, and only a job that GitHub
// signed for this repository and this branch can be that one. The id is an input
// of the workflow and no secret, so another job or a laptop may know it. A job that
// is run again is another job, as it is for a row of `runs`.
//
// That job must also have checked out the commit it was started for, and say so in
// `checked_out`. One that says another commit, or none, is not an answer about the
// branch and does not get the run. No engine that can do a run of the timer leaves it
// out, except where there is no git checkout. A heartbeat has nothing to say it in, so
// it never takes a run: it keeps the one that a job already has.

import { sql } from 'drizzle-orm'
import type { Db } from '@antifailure/db'
import { startOf } from '../checkhistory.ts'
import { logForeignWrite, writerOf, type Writer } from '../runwriter.ts'
import { decodeReport, ReportRefused } from '../workloads/results.ts'

const PREFIX = 'scheduled-'
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

/** How long GitHub has to begin the run and the engine to say so. The job of the
 *  workflow file ends after thirty minutes, and a queue can be long. */
export const START_WAIT_MS = 2 * 60 * 60 * 1000
/** How long a run that began may be silent. The engine is heard every minute. */
export const SILENCE_MS = 30 * 60 * 1000

export function engineRunId(id: string): string {
  return `${PREFIX}${id}`
}

/** The row an engine's run id names, or null when it is not one of the timer's. */
export function scheduledRunIdOf(runId: string): string | null {
  if (!runId.startsWith(PREFIX)) return null
  const id = runId.slice(PREFIX.length)
  return UUID.test(id) ? id.toLowerCase() : null
}

/** Who reports, as authenticateEngine knows them. */
export type Reporter = Writer & { orgId: string; kind: string }

/** The states a report may still change. */
const OPEN = sql`('starting', 'asked', 'running', 'no_report')`

/** Whether this one may report on the run, and holds its row when it may. `first` is
 *  that no job has the run yet. `said` is null for a heartbeat. */
async function mayReport(
  db: Db, engine: Reporter, id: string, what: string, said: Record<string, unknown> | null,
): Promise<{ first: boolean } | null> {
  const [run] = await db.execute<{ began_by: string | null; branch: string; repository: string }>(sql`
    SELECT s.began_by, s.branch, r.full_name AS repository
    FROM scheduled_check_runs s JOIN repositories r ON r.id = s.repository_id
    WHERE s.id = ${id}::uuid FOR UPDATE OF s`)
  if (!run) return null
  const first = run.began_by === null
  let may = run.began_by === writerOf(engine)
  if (first) {
    const start = startOf(engine, run.repository, { branch: run.branch, pullRequest: null, commit: null }, said ?? {})
    may = start.ofBranch && (said === null || !start.otherCommit)
  }
  if (!may) logForeignWrite(engine, id, what)
  return may ? { first } : null
}

/** Whether the job may go on. A refusal makes the engine stop its work. */
export async function scheduledHeartbeat(db: Db, engine: Reporter, id: string, now: Date): Promise<boolean> {
  const may = await mayReport(db, engine, id, 'heartbeat', null)
  if (may === null) return false
  // The start can be late or lost, and that is no reason to stop the job. Its end
  // says everything.
  const rows = may.first
    ? await db.execute(sql`
        SELECT 1 FROM scheduled_check_runs WHERE id = ${id}::uuid AND state IN ${OPEN}`)
    : await goesOn(db, engine, id, now)
  return rows.length > 0
}

const goesOn = (db: Db, engine: Reporter, id: string, now: Date) => db.execute(sql`
  UPDATE scheduled_check_runs SET
    state = 'running', began_by = ${writerOf(engine)},
    started_at = COALESCE(started_at, ${now.toISOString()}::timestamptz),
    look_at = ${new Date(now.getTime() + SILENCE_MS).toISOString()}::timestamptz
  WHERE id = ${id}::uuid AND state IN ${OPEN}
  RETURNING id`)

export async function projectScheduledEvent(
  db: Db, engine: Reporter, now: Date, id: string, event: { type: string; payload: Record<string, unknown> },
): Promise<string | null> {
  if (await mayReport(db, engine, id, event.type, event.payload) === null) return NOT_THIS_JOBS_RUN
  if (event.type === 'workload.started') {
    return (await goesOn(db, engine, id, now)).length > 0 ? null : ENDED
  }

  // A run that was cancelled, ran out of time or never had an environment has no
  // verdict here. The engine says blocked for all three, which is also its word
  // for a workflow that could not be judged, and those are two messages.
  let verdict: string | null = null
  let rules: { name: string; value: string }[] = []
  if (event.type === 'workload.finished' && event.payload.state === 'succeeded') {
    try {
      const report = decodeReport('browser_workflow', event.payload)
      verdict = report.verdict
      rules = report.thresholds
        .filter((t) => t.measure === 'invariant')
        .map((t) => ({ name: t.name, value: t.value }))
    } catch (err) {
      if (err instanceof ReportRefused) return `Stored, and nothing was applied: ${err.message}.`
      throw err
    }
  }
  const moved = await db.execute(sql`
    UPDATE scheduled_check_runs SET
      state = 'finished', began_by = ${writerOf(engine)}, verdict = ${verdict}, rules = ${JSON.stringify(rules)}::jsonb,
      -- This server's clock, because it is compared with this server's deadlines.
      finished_at = ${now.toISOString()}::timestamptz
    WHERE id = ${id}::uuid AND state IN ${OPEN}
    RETURNING id`)
  return moved.length > 0 ? null : ENDED
}

const ENDED = 'Stored, and this run has already ended, so nothing was updated.'

const NOT_THIS_JOBS_RUN =
  'Stored, and nothing was updated. A run of the timer is reported by the one job that GitHub ' +
  'started for it on its branch, on the commit it was started for, and this is not that job.'
