// What a download link says about an export that has not been written yet.
//
// The row behind the link is made when the deletion is requested, with an
// expiry counted from then. The sweep moves that expiry on while the export
// is still waiting, but it runs every few minutes, so for a while after the
// first date passes the row still carries it. The link must answer that the
// export is not ready, not that it has expired. No database: the decision is
// made from the one row the query returns, so a pool that returns that row
// is enough.

import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import type { Pool } from '@antifailure/db'
import { FakeClock } from '../src/clock.ts'
import { readHeldExport } from '../src/enterprise/deletion.ts'

const DAY = 24 * 60 * 60 * 1000

function poolReturning(row: Record<string, unknown>): Pool {
  const db = { execute: async () => [row] }
  return {
    withoutTenant: async (fn: (db: unknown) => unknown) => fn(db),
  } as unknown as Pool
}

function heldRow(over: Record<string, unknown>): Record<string, unknown> {
  return {
    deletion_id: '00000000-0000-0000-0000-000000000001',
    document: null,
    size_bytes: '0',
    expires_at: '2026-01-08T00:00:00.000Z',
    destroyed_at: null,
    org_name: 'Example',
    org_slug: 'example',
    exported_at: null,
    ...over,
  }
}

describe('the state a download link reports before and after the export is written', () => {
  it('says not ready, not expired, for an unwritten export past its first expiry', async () => {
    const clock = new FakeClock(new Date(Date.parse('2026-01-08T00:00:00.000Z') + 60_000))
    const got = await readHeldExport(poolReturning(heldRow({})), clock, 'token', 'describe')
    assert.equal(got.found, false)
    assert.equal(got.found === false && got.state, 'not_ready')
  })

  it('still says expired for a written export past its expiry', async () => {
    const clock = new FakeClock(new Date(Date.parse('2026-01-08T00:00:00.000Z') + 60_000))
    const row = heldRow({ exported_at: '2026-01-01T00:00:00.000Z', document: {} })
    const got = await readHeldExport(poolReturning(row), clock, 'token', 'describe')
    assert.equal(got.found === false && got.state, 'expired')
  })

  it('still says destroyed for a destroyed row that was never written', async () => {
    const clock = new FakeClock(new Date(Date.parse('2026-01-08T00:00:00.000Z') + 9 * DAY))
    const row = heldRow({ destroyed_at: '2026-01-05T00:00:00.000Z' })
    const got = await readHeldExport(poolReturning(row), clock, 'token', 'describe')
    assert.equal(got.found === false && got.state, 'destroyed')
  })
})
