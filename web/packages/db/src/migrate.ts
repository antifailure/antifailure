// Applying migrations.
//
// Each file runs inside its own transaction and is recorded in the same
// transaction that applied it, so a file either applied and is recorded or did
// neither. A migration that half-applied and was recorded as done is the worst
// state a schema can be in, because every later deploy believes the work
// happened. A migration that applied and was NOT recorded is the next worst:
// the next deploy applies it again, a CREATE fails on what already exists and
// refuses every deploy after it, and an UPDATE runs twice.
//
// THAT SECOND STATE IS WHAT THIS RUNNER USED TO PRODUCE, while this paragraph
// claimed otherwise. It sent the file, whose own COMMIT made the work
// permanent, and wrote the record afterwards as a separate statement, so the
// bootstrap job killed at its timeout, a dropped connection or a cancelled
// INSERT between the two left the work applied and the file unrecorded.
//
// The files open with BEGIN and close with COMMIT, which makes each one
// runnable by hand against a database with psql when something has gone wrong
// at three in the morning, and that stays true: the file on disk and its digest
// are untouched. What the runner SENDS is the file with one statement added,
// the INSERT that records it, placed immediately before the file's final
// COMMIT. postgres.js sends that as one simple query, and a simple query
// containing BEGIN and COMMIT is one transaction, so the record commits with
// the work or not at all.
//
// Why inside the file's own transaction and not inside sql.begin() with the
// file's BEGIN and COMMIT taken out: that would send a different program from
// the one a person runs by hand, drop whatever the file's BEGIN says about
// isolation, and fail open. A COMMIT the stripping missed would commit the
// work inside the wrapper and leave the record outside it again, silently.
// Here a COMMIT the reader cannot place is a refusal, before anything is sent.
//
// Three files predate the convention and have no BEGIN or COMMIT at all: 0015,
// 0016 and 0046. For a file like that the record is sent as its last
// statement. Postgres runs a simple query holding several statements and no
// transaction control as one implicit transaction, so the same guarantee
// holds. A file with any other shape of transaction control is refused by name
// and nothing in it is sent; see recordInside.

import { readdir, readFile } from 'node:fs/promises'
import { createHash } from 'node:crypto'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import type postgres from 'postgres'

const here = path.dirname(fileURLToPath(import.meta.url))
export const migrationsDir = path.join(here, '..', 'migrations')

export interface AppliedMigration {
  name: string
  digest: string
  appliedAt: Date
}

export interface MigrateResult {
  applied: string[]
  alreadyApplied: string[]
}

/**
 * How long a migration may WAIT for a lock before giving up. Not how long it
 * may run: `lock_timeout` bounds the wait for each lock acquisition and has
 * nothing to say about the work that follows, so a file that takes a minute of
 * honest work is unaffected by a three second value.
 *
 * THREE SECONDS, AND THE NUMBER IS ABOUT CONTENTION RATHER THAN SIZE.
 *
 * The failure this exists for is not slowness. `0018` takes ACCESS EXCLUSIVE on
 * `network_rules` and SHARE ROW EXCLUSIVE on `users`, and the revision that is
 * still serving writes to both. A lock request that cannot be granted
 * immediately QUEUES, and every later request queues behind the request rather
 * than behind the table, so one transaction holding a row lock on `users` at
 * the wrong moment stops every sign-in for as long as it lives. The server
 * offers nothing to bound that: `lock_timeout`, `statement_timeout` and
 * `idle_in_transaction_session_timeout` are all 0 on the flexible server, read
 * back with `az postgres flexible-server parameter show`.
 *
 * So the value has to separate two populations, not measure one:
 *
 *   granted immediately   no conflicting transaction, which is every deploy
 *                         that is not unlucky. Milliseconds.
 *   never granted         a transaction that is stuck, idle in transaction, or
 *                         simply longer than anybody expected. Unbounded, and
 *                         it is the whole hazard.
 *
 * Three seconds is far above the first and far below anything a person would
 * call an outage. Deliberately NOT tied to the migration's own duration: `0018`
 * takes 2.7 seconds against 200,000 rows and would take 27 at ten times that,
 * and neither number belongs in this constant, because neither is a wait.
 *
 * THE TRADE, STATED. A deploy that is genuinely unlucky fails and rolls back
 * rather than blocking sign-in. That is the intended direction: a failed deploy
 * is visible and reversible in one command, and a deploy that succeeds while
 * nobody can log in looks healthy from /readyz.
 */
export const LOCK_TIMEOUT_MS = 3000

/**
 * How long any ONE statement in a migration may run.
 *
 * `lock_timeout` covers being blocked by somebody else and says nothing about a
 * migration that blocks everybody else on its own. Those are the same outage
 * from the other end: a `CREATE INDEX` or an unindexed `UPDATE` on a large table
 * holds ACCESS EXCLUSIVE for as long as it runs, and every request behind it
 * waits. `lock_timeout` cannot see that, because the lock was granted.
 *
 * PER STATEMENT, NOT PER FILE, and that was measured rather than assumed. A
 * migration file is sent as one simple query, so it is reasonable to expect the
 * budget to cover the file. It does not: against Postgres 17, with
 * `statement_timeout` at 2000, a simple query of three `pg_sleep(1.2)` calls
 * completed in 3616ms. Each statement gets the whole budget. That makes this
 * safer than a shared one, because a long file of honest statements is not
 * capped in aggregate, and it is why the number can be generous.
 *
 * FIVE MINUTES, against two numbers:
 *
 *   above  `0018` is 2.7 seconds against 200,000 rows and about 27 at ten times
 *          that, and those are whole-file figures, so its slowest single
 *          statement is well under either. 300 seconds is a hundredfold margin
 *          on the case we have actually measured.
 *   below  the bootstrap job's `replicaTimeout` of 900 seconds. It has to be,
 *          or it never fires. And the difference matters more than it looks:
 *          when the job is killed, Postgres does not learn the client is gone
 *          until a TCP keepalive says so, and the ACCESS EXCLUSIVE lock is held
 *          for the whole of that. Ending the statement from inside the server
 *          is deterministic; waiting for a dead client to be noticed is not.
 *
 * A migration that genuinely needs longer than five minutes for one statement is
 * a backfill, and a backfill that takes the schema's locks for five minutes
 * should be a decision somebody makes on purpose. Pass `statementTimeoutMs` to
 * make it, rather than editing this.
 */
export const MIGRATION_STATEMENT_TIMEOUT_MS = 300_000

/**
 * Applies every migration not yet recorded, in filename order.
 *
 * The connection must be one that can create tables and roles: migrations are
 * the one thing the application role is deliberately not allowed to do, because
 * a role that can ALTER TABLE can disable the policies that isolate tenants.
 */
export async function migrate(
  sql: postgres.Sql,
  opts: {
    dir?: string
    log?: (line: string) => void
    lockTimeoutMs?: number
    statementTimeoutMs?: number
  } = {},
): Promise<MigrateResult> {
  const dir = opts.dir ?? migrationsDir
  const log = opts.log ?? (() => {})
  const lockTimeoutMs = opts.lockTimeoutMs ?? LOCK_TIMEOUT_MS
  const statementTimeoutMs = opts.statementTimeoutMs ?? MIGRATION_STATEMENT_TIMEOUT_MS

  // One connection for the whole run, held for its duration. A migration file
  // opens its own transaction, and a transaction spread across a pool is not a
  // transaction: the COMMIT can land on a different connection from the BEGIN.
  // Reserving also means two deploys racing each other queue on the advisory
  // lock below instead of interleaving statements.
  const conn = await sql.reserve()
  try {
    return await run(conn, dir, log, lockTimeoutMs, statementTimeoutMs)
  } finally {
    conn.release()
  }
}

async function run(
  sql: postgres.ReservedSql,
  dir: string,
  log: (line: string) => void,
  lockTimeoutMs: number,
  statementTimeoutMs: number,
): Promise<MigrateResult> {
  // Two replicas starting at once both want to apply the same file. The lock
  // makes the second wait and then find the work already recorded, rather than
  // both running CREATE TABLE and one of them failing the deploy.
  await sql`SELECT pg_advisory_lock(hashtext('antifailure.migrations'))`
  try {
    // AFTER the advisory lock, and the order is the whole point.
    //
    // lock_timeout applies to pg_advisory_lock too. That was checked rather
    // than assumed, against Postgres 17: with lock_timeout at 1000, a second
    // session's pg_advisory_lock failed with 55P03 after 1005ms. Setting it
    // before the line above would therefore turn two deploys racing each other
    // into a failed deploy, when waiting is the correct and finite answer to
    // that race and is exactly what the lock is for.
    //
    // Session scope on the reserved connection rather than SET LOCAL, so it
    // covers every file: a migration file commits its own transaction, and a
    // LOCAL setting would be reverted by that COMMIT and cover only the first.
    //
    // Not a role level `ALTER ROLE af_migrator SET lock_timeout`, which would
    // also reach a person at a psql prompt doing something deliberately slow,
    // and break-glass. Not the bootstrap job either: `migrate` has seven
    // callers and the bootstrap is one. main.ts runs it under AF_MIGRATE=1 and
    // backup-scratch runs it against a restored copy, so a guard in the job
    // would leave the deploy path main.ts owns unprotected. The runner is the
    // narrowest thing that actually covers all of them.
    //
    // Zero disables it, which is Postgres's own meaning for the setting.
    await sql`SELECT set_config('lock_timeout', ${String(lockTimeoutMs)}, false)`
    // Beside it and for the other half of the same outage: lock_timeout bounds
    // being blocked, this bounds blocking everybody else. Also after the
    // advisory lock, because waiting for another deploy is not a runaway
    // statement and must not be cancelled as one.
    await sql`SELECT set_config('statement_timeout', ${String(statementTimeoutMs)}, false)`
    return await apply(sql, dir, log, lockTimeoutMs)
  } finally {
    // THIS IS WHY A FAILED MIGRATION USED TO BE UNDIAGNOSABLE, and it is worth
    // the paragraph because the symptom names nothing useful.
    //
    // A migration file is one transaction. When a statement in it fails, the
    // connection is left in an aborted transaction, and EVERY subsequent
    // statement on that connection is refused with 25P02, "current transaction
    // is aborted". The unlock below is such a statement. An exception thrown
    // from a finally block REPLACES the exception being propagated, so the
    // caller was told "current transaction is aborted" and never told which
    // statement aborted it. The real error had already happened and was
    // discarded on the way out.
    //
    // It cost an hour on a real deploy: `CREATE EXTENSION pgcrypto` was refused
    // by a managed Postgres that had not allow-listed it, and the operator saw
    // only 25P02 with a stack trace pointing at this unlock.
    //
    // Rolling back first puts the connection back in a usable state so the
    // unlock succeeds and nothing is masked. The rollback is separately
    // guarded because on the success path there is no open transaction and
    // ROLLBACK there is a warning, not an error.
    try {
      await sql`ROLLBACK`
    } catch {
      // No transaction was open, which is the successful path.
    }
    // Put the two settings back, because this connection is about to be
    // returned to the pool and a session setting survives that.
    //
    // Checked rather than assumed, which is the only reason it is here: after
    // a migrate() on a pool, `SHOW lock_timeout` on the same pool answered
    // "3s" and `SHOW statement_timeout` answered "5min". Whoever borrowed that
    // connection next would silently inherit a five minute statement budget it
    // never asked for. src/client.ts carries the same warning about tenant
    // settings for the same reason, and that one is a cross-tenant read.
    //
    // After the ROLLBACK above, so the connection is out of any aborted
    // transaction and RESET is not refused with 25P02. Reset by name rather
    // than RESET ALL, which would also discard whatever the caller set on
    // purpose before handing the pool over.
    try {
      await sql`RESET lock_timeout`
      await sql`RESET statement_timeout`
    } catch (err) {
      // Reported, not thrown, for the same reason as the unlock below: if we
      // are unwinding, the migration failure is the error worth having.
      log(`could not reset the migration timeouts: ${String(err)}`)
    }
    try {
      await sql`SELECT pg_advisory_unlock(hashtext('antifailure.migrations'))`
    } catch (err) {
      // Reported and not thrown. If we are unwinding, the migration failure is
      // the useful error and this one would replace it again; if we are not,
      // the connection is about to be released and a session-scoped advisory
      // lock goes with it.
      log(`could not release the migration lock: ${String(err)}`)
    }
  }
}

/**
 * Turns 55P03 into a sentence that names the migration, the wait and the fix.
 *
 * A lock timeout that reads as a generic deploy failure sends the next person
 * to the wrong place. The database's own message is "canceling statement due to
 * lock timeout", which says nothing about which file, nothing about what it was
 * waiting for, and nothing about whether it is safe to run again. All three are
 * the questions actually being asked at that moment.
 *
 * Everything else is rethrown untouched. A migration that failed on a syntax
 * error is not improved by being wrapped in advice about locks.
 */
function explainLockTimeout(err: unknown, name: string, lockTimeoutMs: number): unknown {
  // 55P03 is lock_not_available, which Postgres raises for exactly this. Read
  // from the error's own code rather than matched against its text, because
  // the text is localised and the code is not.
  if (!(err instanceof Error) || (err as { code?: string }).code !== '55P03') return err

  return new Error(
    `migration ${name} gave up waiting for a lock after ${lockTimeoutMs}ms.
` +
      `
` +
      `Something else was holding a conflicting lock on a table this migration
` +
      `alters. That is usually the revision still serving traffic: it writes to
` +
      `the same tables, and an ALTER TABLE queues behind it while every later
` +
      `request queues behind the ALTER rather than behind the table, which is
` +
      `how a two second migration becomes a sign-in outage.
` +
      `
` +
      `NOTHING WAS APPLIED. The file is one transaction, so it rolled back whole
` +
      `and was not recorded. Running the deploy again is safe and is usually all
` +
      `it takes, because the transaction that was in the way has since ended.
` +
      `
` +
      `If it happens twice, find the holder before retrying a third time:
` +
      `  SELECT pid, state, wait_event_type, xact_start, left(query, 120)
` +
      `  FROM pg_stat_activity
` +
      `  WHERE state <> 'idle' OR state = 'idle in transaction'
` +
      `  ORDER BY xact_start;`,
    { cause: err },
  )
}

/**
 * Turns 25001 into a sentence that says why a file the database refused as a
 * whole cannot be a migration here.
 *
 * CREATE INDEX CONCURRENTLY, VACUUM and their kind refuse to run inside a
 * transaction block, and a file is always sent as one transaction with its
 * record. The database's own message names the statement and not the file, and
 * a file with no BEGIN in it reads as if it had no transaction to be inside.
 */
function explainTransactionBlock(err: unknown, name: string): unknown {
  if (!(err instanceof Error) || (err as { code?: string }).code !== '25001') return err
  return new Error(
    `migration ${name} holds a statement that cannot run inside a transaction: ${err.message}.\n` +
      `\n` +
      `The runner applies every file and its row in schema_migrations as one\n` +
      `transaction, so that a file is either applied and recorded or neither, and\n` +
      `a statement like this would commit on its own and could be applied twice.\n` +
      `NOTHING WAS APPLIED. Write it in a form that runs in a transaction (CREATE\n` +
      `INDEX without CONCURRENTLY, for example), or run it by hand and ship a\n` +
      `migration that only checks it is there.`,
    { cause: err },
  )
}

async function apply(
  sql: postgres.ReservedSql,
  dir: string,
  log: (line: string) => void,
  lockTimeoutMs: number,
): Promise<MigrateResult> {

  await sql`
    CREATE TABLE IF NOT EXISTS schema_migrations (
      name        text PRIMARY KEY,
      digest      text NOT NULL,
      applied_at  timestamptz NOT NULL DEFAULT now()
    )`

  // The ledger by schema and name, for the record that runs inside each file.
  // Inside the transaction a file's own SET LOCAL search_path is in force, so
  // an unqualified name could reach another table or none. Resolved here, on
  // the same search_path as the SELECT below, so the record goes to the table
  // the runner read. format('%I.%I') is Postgres quoting its own identifiers.
  const [resolved] = await sql<{ ledger: string }[]>`
    SELECT format('%I.%I', n.nspname, c.relname) AS ledger
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.oid = 'schema_migrations'::regclass`
  const ledger = resolved!.ledger

  const files = (await readdir(dir)).filter((f) => f.endsWith('.sql')).sort()
  const rows = await sql<{ name: string; digest: string }[]>`
    SELECT name, digest FROM schema_migrations`
  const applied = new Map(rows.map((r) => [r.name, r.digest]))

  const result: MigrateResult = { applied: [], alreadyApplied: [] }

  // Every pending file is read and planned before the first one is sent, so a
  // file the runner would refuse stops the deploy before anything changes,
  // rather than after the files in front of it have applied.
  const pending: { name: string; text: string }[] = []
  for (const name of files) {
    const body = await readFile(path.join(dir, name), 'utf8')
    // The digest is of the file as read, exactly as it always was, and never
    // of the text sent with the record in it. Every database that has applied
    // a file holds this value and refuses the file if it changes.
    const digest = createHash('sha256').update(body).digest('hex')
    const previous = applied.get(name)

    if (previous !== undefined) {
      if (previous !== digest) {
        // Editing a migration that already ran means every database that ran
        // the old version now differs from every database that ran the new
        // one, and nothing will ever tell them apart again. The fix is a new
        // file, so this refuses rather than warns.
        throw new Error(
          `migration ${name} has changed since it was applied.\n` +
            `A migration that already ran cannot be edited: databases that ran the\n` +
            `old text will never receive the new text. Add a new migration instead.`,
        )
      }
      result.alreadyApplied.push(name)
      continue
    }
    pending.push({ name, text: recordInside(body, name, digest, ledger) })
  }

  for (const { name, text } of pending) {
    log(`applying ${name}`)
    // simple() sends the file and its record as one query, which is what lets
    // a single file contain several statements inside one BEGIN, and what
    // puts the record in the same transaction as the work.
    try {
      await sql.unsafe(text).simple()
    } catch (err) {
      const explained = explainTransactionBlock(err, name)
      throw lockTimeoutMs > 0 && explained === err ? explainLockTimeout(err, name, lockTimeoutMs) : explained
    }
    result.applied.push(name)
  }

  return result
}

/**
 * The names the record may carry, which is the shape test/migration-order.test.ts
 * already demands of every shipped file. The name goes into the sent text as a
 * literal, so it is held to characters that cannot end one; the digest is hex.
 */
const MIGRATION_NAME = /^\d{4}_[a-z0-9_]+\.sql$/

/**
 * The text the runner sends for one file: the file exactly as read, with the
 * INSERT that records it inside the file's own transaction.
 *
 * Two shapes can be made atomic, and every shipped file is one of them:
 *
 *   one transaction    BEGIN (or START TRANSACTION) is the first statement and
 *                      COMMIT (or END) the last, with no other transaction
 *                      control between. The record goes immediately before
 *                      that COMMIT. Everything in front of it keeps its offset,
 *                      so a position in a database error still points into the
 *                      file.
 *   no control at all  0015, 0016 and 0046. The record is appended as the last
 *                      statement, and Postgres runs a simple query holding no
 *                      transaction control as one implicit transaction.
 *
 * Anything else is refused, naming the file and the lines, before any of it is
 * sent: a second transaction, work before BEGIN or after COMMIT, a BEGIN never
 * committed, ROLLBACK, SAVEPOINT, COMMIT AND CHAIN, a SQL-standard function body
 * whose semicolons this cannot tell from the file's own, and a quote or comment
 * that never closes.
 */
export function recordInside(body: string, name: string, digest: string, ledger = 'schema_migrations'): string {
  if (!MIGRATION_NAME.test(name)) {
    throw new Error(
      `migration file ${JSON.stringify(name)} is not named NNNN_lower_snake_case.sql, so nothing was applied.\n` +
        `The runner writes the name into the statement that records the file. Rename the file.`,
    )
  }
  if (!/^[0-9a-f]{64}$/.test(digest)) {
    throw new Error(`the digest of migration ${name} is not a sha256 in hex, so nothing was applied`)
  }

  const read = statementsOf(body)
  if (!Array.isArray(read)) {
    throw new Error(
      `migration ${name} has ${read.what} starting on line ${read.line} that never closes, so the\n` +
        `runner cannot tell where its statements end, and nothing in it was applied. Close it.`,
    )
  }
  const atomic = read.find((s) => s.atomic)
  if (atomic) {
    throw new Error(
      `migration ${name} defines a function with a SQL-standard body (BEGIN ATOMIC) on line\n` +
        `${lineOf(body, atomic.start)}, and nothing in it was applied. Semicolons inside such a body do not\n` +
        `end a statement, and the runner reads the file's statements to put its record\n` +
        `inside the file's transaction. Write the body in dollar quotes, AS $$ ... $$.`,
    )
  }

  const record = `INSERT INTO ${ledger} (name, digest) VALUES ('${name}', '${digest}');\n`
  const control = read.filter((s) => transactionKind(s) !== 'work')

  if (control.length === 0) {
    // The newline ends a line comment the file may finish on, and the
    // semicolon ends a last statement the file left open.
    const final = read[read.length - 1]
    return body + (final && !final.terminated ? '\n;\n' : '\n') + record
  }

  // Not empty: control holds at least one of them.
  const first = read[0]!
  const last = read[read.length - 1]!
  // BEGIN first, a plain COMMIT last, and those two the only control. AND
  // CHAIN would open a second transaction the record is not in.
  if (
    control.length === 2 &&
    transactionKind(first) === 'begin' &&
    /^(COMMIT|END)( WORK| TRANSACTION)?( AND NO CHAIN)?$/.test(last.words.join(' '))
  ) {
    return body.slice(0, last.start) + record + body.slice(last.start)
  }

  // Every piece of transaction control, and the work that sits outside it.
  const named = new Set(control)
  if (transactionKind(first) !== 'begin') named.add(first)
  if (transactionKind(last) !== 'commit') named.add(last)
  const lines = [...named]
    .sort((a, b) => a.start - b.start)
    .map((s) => `  line ${lineOf(body, s.start)}: ${body.slice(s.start).split(/\r?\n|\r/)[0]!.slice(0, 60)}`)
  throw new Error(
    `migration ${name} is not one transaction, so the runner cannot record it in the\n` +
      `transaction that applies it, and nothing in it was applied.\n` +
      `\n` +
      `A file the runner can record either opens with BEGIN as its first statement\n` +
      `and closes with COMMIT as its last, with no other transaction control between\n` +
      `them, or holds no transaction control at all, and is then run as one\n` +
      `transaction. In this file:\n` +
      `${lines.join('\n')}\n` +
      `Move its statements inside one BEGIN and COMMIT, or split it into one\n` +
      `migration per transaction.`,
  )
}

interface Statement {
  /** Offset of the statement's first token. */
  start: number
  /** Whether a semicolon ended it, rather than the end of the file. */
  terminated: boolean
  /** Its leading keywords in upper case, up to the first token that is not one. */
  words: string[]
  /** Whether it holds BEGIN ATOMIC, a body whose semicolons do not end it. */
  atomic: boolean
}

function transactionKind(s: Statement): 'begin' | 'commit' | 'control' | 'work' {
  const [a, b] = s.words
  if (a === 'BEGIN' || (a === 'START' && b === 'TRANSACTION')) return 'begin'
  if (a === 'COMMIT' && b === 'PREPARED') return 'control'
  if (a === 'COMMIT' || a === 'END') return 'commit'
  if (a === 'ROLLBACK' || a === 'ABORT' || a === 'SAVEPOINT' || a === 'RELEASE') return 'control'
  if (a === 'PREPARE' && b === 'TRANSACTION') return 'control'
  return 'work'
}

function lineOf(body: string, offset: number): number {
  let line = 1
  for (let i = 0; i < offset; i += 1) if (body.charCodeAt(i) === 10) line += 1
  return line
}

const IDENT_START = /[A-Za-z_\u0080-\uffff]/
const IDENT_CONT = /[A-Za-z0-9_$\u0080-\uffff]/
const DOLLAR_TAG = /\$(?:[A-Za-z_\u0080-\uffff][A-Za-z0-9_\u0080-\uffff]*)?\$/y

/**
 * The file's top-level statements, read the way the server's lexer reads
 * them: a semicolon ends a statement unless it is inside a comment (line or
 * nested block), a string (standard, with '' doubled, or E'' with backslash
 * escapes), a quoted name or a dollar-quoted body.
 *
 * Only as much as the runner needs: where each statement starts, whether it
 * was terminated, and its leading keywords. It does not parse SQL, and the
 * server still decides whether the file is valid. The one place SQL keeps a
 * semicolon outside all of those is between CREATE RULE's parenthesised
 * actions, and splitting there changes nothing: a rule's action cannot begin
 * with BEGIN, COMMIT or any other transaction control.
 */
function statementsOf(body: string): Statement[] | { what: string; line: number } {
  const out: Statement[] = []
  let cur: (Statement & { wordsDone: boolean; prev: string }) | null = null
  let i = 0
  const n = body.length
  const unclosed = (what: string, at: number) => ({ what, line: lineOf(body, at) })

  while (i < n) {
    const c = body[i]!
    const next = body[i + 1]

    if (c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === '\f' || c === '\v') {
      i += 1
      continue
    }
    if (c === '-' && next === '-') {
      while (i < n && body[i] !== '\n' && body[i] !== '\r') i += 1
      continue
    }
    if (c === '/' && next === '*') {
      const at = i
      let nest = 1
      i += 2
      while (i < n && nest > 0) {
        if (body[i] === '/' && body[i + 1] === '*') {
          nest += 1
          i += 2
        } else if (body[i] === '*' && body[i + 1] === '/') {
          nest -= 1
          i += 2
        } else {
          i += 1
        }
      }
      if (nest > 0) return unclosed('a block comment', at)
      continue
    }
    if (c === ';') {
      if (cur) {
        cur.terminated = true
        out.push(cur)
        cur = null
      }
      i += 1
      continue
    }

    cur ??= { start: i, terminated: false, words: [], atomic: false, wordsDone: false, prev: '' }
    const s = cur
    const at = i
    if (IDENT_START.test(c) && !((c === 'E' || c === 'e') && next === "'")) {
      let j = i + 1
      while (j < n && IDENT_CONT.test(body[j]!)) j += 1
      const word = body.slice(i, j).toUpperCase()
      if (word === 'ATOMIC' && s.prev === 'BEGIN') s.atomic = true
      if (!s.wordsDone && s.words.length < 8) s.words.push(word)
      s.prev = word
      i = j
      continue
    }

    s.wordsDone = true
    s.prev = ''
    if (c === "'" || c === 'E' || c === 'e') {
      // A standard string, or E'...' where a backslash escapes the next
      // character. Both double a quote to escape it.
      const escapes = c !== "'"
      i += escapes ? 2 : 1
      for (;;) {
        if (i >= n) return unclosed('a quoted string', at)
        if (escapes && body[i] === '\\') i += 2
        else if (body[i] === "'" && body[i + 1] === "'") i += 2
        else if (body[i] === "'") break
        else i += 1
      }
      i += 1
    } else if (c === '"') {
      i += 1
      for (;;) {
        if (i >= n) return unclosed('a quoted name', at)
        if (body[i] === '"' && body[i + 1] === '"') i += 2
        else if (body[i] === '"') break
        else i += 1
      }
      i += 1
    } else if (c === '$') {
      // A tag starts with a letter or an underscore, so $1 is not one.
      DOLLAR_TAG.lastIndex = i
      const tag = DOLLAR_TAG.exec(body)
      if (tag) {
        const close = body.indexOf(tag[0], i + tag[0].length)
        if (close < 0) return unclosed(`a dollar-quoted body (${tag[0]})`, at)
        i = close + tag[0].length
      } else {
        // $1, or a dollar sign on its own.
        i += 1
        while (i < n && /[0-9]/.test(body[i]!)) i += 1
      }
    } else {
      i += 1
    }
  }
  if (cur) out.push(cur)
  return out.map(({ start, terminated, words, atomic }) => ({ start, terminated, words, atomic }))
}
