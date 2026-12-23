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

import { sql } from 'drizzle-orm'
import type { Db } from '@antifailure/db'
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

export async function scheduledHeartbeat(db: Db, id: string, now: Date): Promise<boolean> {
  const rows = await db.execute(sql`
    UPDATE scheduled_check_runs SET
      state = 'running',
      started_at = COALESCE(started_at, ${now.toISOString()}::timestamptz),
      look_at = ${new Date(now.getTime() + SILENCE_MS).toISOString()}::timestamptz
    WHERE id = ${id}::uuid AND state IN ('starting', 'asked', 'running', 'no_report')
    RETURNING id`)
  return rows.length > 0
}

export async function projectScheduledEvent(
  db: Db, now: Date, id: string, event: { type: string; payload: Record<string, unknown> },
): Promise<string | null> {
  if (event.type === 'workload.started') {
    return (await scheduledHeartbeat(db, id, now))
      ? null
      : 'Stored, and this run is not waiting for a start, so nothing was updated.'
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
      state = 'finished', verdict = ${verdict}, rules = ${JSON.stringify(rules)}::jsonb,
      -- This server's clock, because it is compared with this server's deadlines.
      finished_at = ${now.toISOString()}::timestamptz
    WHERE id = ${id}::uuid AND state IN ('starting', 'asked', 'running', 'no_report')
    RETURNING id`)
  return moved.length > 0
    ? null
    : 'Stored, and this run has already ended or is not one this organization has, so nothing was updated.'
}
