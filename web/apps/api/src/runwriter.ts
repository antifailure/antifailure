// Who may write to a run, and which repository a job may speak for.
//
// THE FAILURE THIS EXISTS FOR. Every token of an organization can send events
// and files, and a run was found by the name the engine gave it and by nothing
// else. So a job of any branch could name main's run and say how it ended, what
// its workflows answered, and which recording belongs to them. Each path that
// writes to a run asks here, so that no two of them have a rule of their own.

import { sql, type Db } from '@antifailure/db'
import type { SignedWorkflow } from './checkhistory.ts'

/** The part of an authenticated engine that says who it is. */
export interface Writer {
  tokenId: string
  workflow: SignedWorkflow | null
}

/**
 * Who began a run, in the words that are kept on its row. Only the same one may
 * write to that row again.
 *
 * For a job it is what GitHub signed and not the token, because one job can trade
 * its identity more than once and its late report comes with another token. A
 * job that is run again is another attempt, and so another writer. Where nobody
 * signed anything, the token is all there is to know a sender by.
 */
export function writerOf(engine: Writer): string {
  const job = engine.workflow
  return job === null
    ? `token ${engine.tokenId}`
    : `github ${job.repositoryId} ${job.runId} ${job.runAttempt}`
}

/**
 * The rule on a row of `runs`, as a condition. Whoever began a run is the only
 * one who may write to it, to its verdicts or to its artifacts. A run from
 * before this was kept names nobody, and the first one to go on with it is taken
 * for the one who began it, for as long as it has not ended.
 */
export function mayWriteRun(engine: Writer) {
  return sql`(runs.began_by = ${writerOf(engine)} OR (runs.began_by IS NULL AND runs.state = 'running'))`
}

/**
 * The same question, inside the transaction that is about to write what hangs
 * off the run. A run that names nobody is taken here, so that two writers cannot
 * both be told yes. A run that names somebody never changes hands, so reading it
 * is enough and its own reports are not kept waiting.
 */
export async function holdRun(db: Db, engine: Writer, runRow: string): Promise<boolean> {
  await db.execute(sql`
    UPDATE runs SET began_by = ${writerOf(engine)}
    WHERE id = ${runRow}::uuid AND began_by IS NULL AND ${mayWriteRun(engine)}`)
  const rows = await db.execute<{ id: string }>(sql`
    SELECT id FROM runs WHERE id = ${runRow}::uuid AND began_by = ${writerOf(engine)}`)
  return rows.length > 0
}

/** Says in the log that a report was not applied, because the one who sent it
 *  may be the one who should not have. */
export function logForeignWrite(engine: Writer & { orgId: string }, run: string, what: string): void {
  console.warn('a report on a run that somebody else began was not applied', {
    orgId: engine.orgId, run, event: what, from: writerOf(engine),
  })
}

/** A job speaks for the repository GitHub started it in, and for no other. */
export function anotherRepository(engine: { workflow: SignedWorkflow | null }, repository: string): boolean {
  return engine.workflow !== null && engine.workflow.repository.toLowerCase() !== repository.toLowerCase()
}
