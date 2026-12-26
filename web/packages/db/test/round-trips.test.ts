// Each trip to the database is a wait with the connection held, and a page waits
// for all of them. A pool has ten connections, so the trips before the first
// question decide how many pages it can serve at once.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import net from 'node:net'
import { sql } from 'drizzle-orm'
import { appUrl, available, setup, type Harness } from './harness.ts'
import { createPool, type Pool } from '../src/client.ts'

const skip = (await available()) ? false : 'no database'

describe('what a transaction costs before its first question', { skip }, () => {
  let h: Harness
  let pool: Pool
  let between: net.Server
  let sent = 0

  before(async () => {
    h = await setup()
    const target = new URL(appUrl())
    const real = { port: Number(target.port || 5432), host: target.hostname }
    between = net.createServer((client) => {
      const server = net.connect(real)
      client.setNoDelay(true)
      client.on('data', () => (sent += 1))
      client.pipe(server).pipe(client)
      client.on('error', () => server.destroy())
      server.on('error', () => client.destroy())
    })
    await new Promise<void>((resolve) => between.listen(0, '127.0.0.1', resolve))
    target.hostname = '127.0.0.1'
    target.port = String((between.address() as net.AddressInfo).port)
    pool = createPool({ url: target.toString(), max: 1 })
    await pool.withoutTenant((db) => db.execute(sql`SELECT 1`))
  })
  after(async () => {
    await pool?.close()
    between?.close()
    await h?.close()
  })

  it('is a few trips, whatever the number of settings', async () => {
    const org = '00000000-0000-4000-8000-000000000001'
    sent = 0
    const [row] = await pool.withTenant({ orgId: org }, (db) =>
      db.execute<{ org: string; timeout: string }>(sql`
        SELECT current_setting('antifailure.org_id') AS org, current_setting('statement_timeout') AS timeout`),
    )
    assert.deepEqual({ ...row }, { org, timeout: '15s' })
    // Begin, the settings, the question and the commit. A question with values
    // takes two trips, one to ask for their types.
    assert.ok(sent >= 4, `only ${sent} trips were seen, so this test is not counting them`)
    assert.ok(sent <= 7, `${sent} trips for one question`)
  })
})
