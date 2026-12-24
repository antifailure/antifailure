// A database restarts, a failover moves it, an administrator ends a session.
// Whatever was inside a transaction at that moment fails, and nothing else may.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { setTimeout as wait } from 'node:timers/promises'
import { sql } from 'drizzle-orm'
import { adminUrl, appUrl, available, setup, type Harness } from './harness.ts'
import { createAdminPool } from '../src/admin-pool.ts'
import { createPool, type Db, type Pool } from '../src/client.ts'

const skip = (await available()) ? false : 'no database'

describe('a transaction that loses its connection', { skip }, () => {
  let h: Harness
  let pool: Pool

  before(async () => {
    h = await setup()
    // One connection, so that whoever comes next gets the one that was lost.
    pool = createPool({ url: appUrl(), max: 1 })
  })
  after(async () => {
    await pool?.close()
    await h?.close()
  })

  const pidOf = async (db: Db) => (await db.execute<{ pid: number }>(sql`SELECT pg_backend_pid() AS pid`))[0]!.pid
  // Awaited, because a query of this client is sent only when somebody waits.
  const end = async (pid: number) => {
    await h.admin`SELECT pg_terminate_backend(${pid})`
  }

  it('fails while a query is running, and the process and the pool live on', async () => {
    await assert.rejects(
      pool.withoutTenant(async (db) => {
        const pid = await pidOf(db)
        setTimeout(() => void end(pid), 100)
        await db.execute(sql`SELECT pg_sleep(20)`)
      }),
    )
    await wait(300)
    assert.ok(await pool.withoutTenant(pidOf))
  })

  it('sends nothing afterwards, not into the transaction that has the connection next', async () => {
    let goOn = () => {}
    const paused = new Promise<void>((resolve) => (goOn = resolve))
    let pid = 0
    let late: unknown
    let ranOn = 0
    let finished = () => {}
    const done = new Promise<void>((resolve) => (finished = resolve))

    const lost = pool.withoutTenant(async (db) => {
      pid = await pidOf(db)
      // Busy with something else, a call to GitHub for one.
      await paused
      try {
        await db.execute(sql`SELECT set_config('antifailure.org_id', 'from the lost one', true)`)
        ranOn = await pidOf(db)
      } catch (error) {
        late = error
      } finally {
        finished()
      }
    })
    const failed = assert.rejects(lost)
    while (pid === 0) await wait(5)
    await end(pid)
    await failed

    await pool.withoutTenant(async (db) => {
      const next = await pidOf(db)
      assert.notEqual(next, pid)
      goOn()
      await done
      assert.notEqual(ranOn, next, 'a statement of the lost transaction ran inside this one')
      const [row] = await db.execute<{ org: string }>(sql`SELECT current_setting('antifailure.org_id', true) AS org`)
      assert.notEqual(row!.org, 'from the lost one')
    })
    assert.equal(ranOn, 0)
    assert.match(String((late as Error).cause ?? late), /connection to the database closed/i)
  })

  it('fails inside a savepoint too', async () => {
    await assert.rejects(
      pool.withoutTenant((db) =>
        db.transaction(async (inner) => {
          const pid = await pidOf(inner as unknown as Db)
          setTimeout(() => void end(pid), 100)
          await inner.execute(sql`SELECT pg_sleep(20)`)
        }),
      ),
    )
    await wait(300)
    assert.ok(await pool.withoutTenant(pidOf))
  })

  it('fails the same way in the pool of the operators', async () => {
    const operators = createAdminPool({ url: adminUrl, max: 1 })
    try {
      await assert.rejects(
        operators.sql.begin(async (tx) => {
          const [row] = await tx<{ pid: number }[]>`SELECT pg_backend_pid() AS pid`
          setTimeout(() => void end(row!.pid), 100)
          await tx`SELECT pg_sleep(20)`
        }),
      )
      await wait(300)
      assert.equal((await operators.sql.begin((tx) => tx`SELECT 1 AS one`))[0]!['one'], 1)
    } finally {
      await operators.close()
    }
  })

  it('runs a transaction written as a list of queries', async () => {
    const both = await pool.sql.begin((tx) => [tx`SELECT 1 AS n`, tx`SELECT 2 AS n`])
    assert.deepEqual(both.map((rows) => (rows as unknown as { n: number }[])[0]!.n), [1, 2])
  })

  it('says that a transaction has ended, and not that its connection was lost', async () => {
    let late: unknown
    let finished = () => {}
    const done = new Promise<void>((resolve) => (finished = resolve))
    await assert.rejects(
      pool.sql.begin((tx) => {
        void wait(200)
          .then(() => tx`SELECT 1`)
          .catch((error: unknown) => (late = error))
          .finally(finished)
        return tx`SELECT 1/0`
      }),
      /division by zero/,
    )
    await done
    assert.match(String(late), /has ended/)
  })

  it('leaves an ordinary failure as it was', async () => {
    await assert.rejects(
      pool.withoutTenant(async (db) => {
        await db.execute(sql`SELECT 1`)
        throw new Error('the work itself failed')
      }),
      /the work itself failed/,
    )
    await assert.rejects(pool.withoutTenant((db) => db.execute(sql`SELECT 1/0`)))
    assert.ok(await pool.withoutTenant(pidOf))
  })
})
