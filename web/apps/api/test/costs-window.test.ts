// Only the hours inside the window are counted, on the page and in the cap.
//
// The failure that earned this file: replacing GREATEST(created_at, since) with
// created_at in costs.ts counts an environment's whole life, and every test on
// usage and cost stayed green. Each environment those tests made either began
// inside the window or began exactly as it opened, where the two readings
// agree. The one that began earlier had also ended earlier, so it was left out
// before its length was ever measured. A customer whose environment has been up
// for three days would have been shown 72 hours of use in the last 24.
//
// Every environment here is reported by events at /v1/events, the only way a
// real engine has, and each case has an organization of its own, so a wrong
// number names the case that is wrong. Each case is read in all three places
// that show or use it: the sum the cap is checked against, the line on the
// bill, and the answer the costs page is given.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'

import { checkCostCap, costAttribution, environmentHoursSince } from '../src/costs.ts'
import {
  available, startApi, seedOrg, dropOrg, signInAs, callProcedure,
  type ApiHarness, type Org,
} from './harness.ts'

const hasDatabase = await available()

const HOUR = 60 * 60 * 1000
const WINDOW = 24

interface Life {
  /** The branch, which is how a line on the bill is found again. */
  branch: string
  /** Hours before now. */
  began: number
  /** Hours before now, or null while it is still running. */
  ended: number | null
}

/** One case: what ran, and the hours of each that belong to the last 24. A
 *  null means the environment has no line on the bill at all. */
interface Case {
  name: string
  lives: Life[]
  counted: Record<string, number | null>
}

const CASES: Case[] = [
  {
    name: 'began before the window and ended inside it: only the part inside',
    lives: [{ branch: 'crossing', began: 30, ended: 20 }],
    counted: { crossing: 4 },
  },
  {
    name: 'began before the window and is still running: the whole window and no more',
    lives: [{ branch: 'long-lived', began: 72, ended: null }],
    counted: { 'long-lived': 24 },
  },
  {
    name: 'began inside the window and is still running: from its start to now',
    lives: [{ branch: 'recent', began: 5, ended: null }],
    counted: { recent: 5 },
  },
  {
    name: 'began and ended inside the window: its whole life',
    lives: [{ branch: 'inside', began: 9, ended: 6 }],
    counted: { inside: 3 },
  },
  {
    name: 'ended as the window opened: nothing',
    lives: [{ branch: 'just-gone', began: 40, ended: 24 }],
    counted: { 'just-gone': null },
  },
  {
    name: 'all of them at once: the sum of the parts inside',
    lives: [
      { branch: 'crossing', began: 30, ended: 20 },
      { branch: 'long-lived', began: 72, ended: null },
      { branch: 'recent', began: 5, ended: null },
      { branch: 'inside', began: 9, ended: 6 },
      { branch: 'just-gone', began: 40, ended: 24 },
    ],
    counted: { crossing: 4, 'long-lived': 24, recent: 5, inside: 3, 'just-gone': null },
  },
]

describe('only the hours inside the window are counted', {
  skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let h: ApiHarness
  const orgs: Org[] = []

  before(async () => { h = await startApi() })
  after(async () => {
    for (const org of orgs) await dropOrg(h.admin, org.orgId)
    await h.close()
  })

  /** An organization whose environments are exactly the ones given. */
  async function orgThatRan(lives: readonly Life[]): Promise<Org> {
    const org = await seedOrg(h.admin, 'costs-window')
    orgs.push(org)
    // seedOrg brings an environment of its own, which would add hours that no
    // case here names.
    await h.admin`DELETE FROM environments WHERE org_id = ${org.orgId}`
    await h.admin`DELETE FROM environment_usage WHERE org_id = ${org.orgId}`
    const token = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${org.orgId}, 'ci', ${createHash('sha256').update(token).digest()}, 'aft_test')`

    const now = h.clock.now().getTime()
    const events = lives.flatMap((life) => {
      const envId = `env-${life.branch}-${randomUUID().slice(0, 8)}`
      const event = (type: string, sequence: number, hoursAgo: number) => ({
        id: randomUUID(), type, envId, sequence,
        occurredAt: new Date(now - hoursAgo * HOUR).toISOString(),
        payload: { repository: org.repository, branch: life.branch, ttl_seconds: 7 * 24 * 3600 },
      })
      return [
        event('environment.creating', 1, life.began),
        ...(life.ended === null ? [] : [event('environment.torn_down', 2, life.ended)]),
      ]
    })
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events }),
    })
    const body = (await res.json()) as { accepted: number }
    assert.equal(body.accepted, events.length, 'the events that make this case were not all taken')
    return org
  }

  const twoPlaces = (n: number): number => Math.round(n * 100) / 100

  /** Every branch the case names, with the hours a bill gives it. */
  function onTheBill(c: Case, lines: ReadonlyArray<{ branch: string; hours: number }>) {
    assert.ok(lines.every((l) => l.branch in c.counted), `a line nobody ran: ${JSON.stringify(lines)}`)
    return Object.fromEntries(Object.keys(c.counted).map((branch) =>
      [branch, lines.find((l) => l.branch === branch)?.hours ?? null]))
  }

  for (const c of CASES) {
    describe(c.name, () => {
      const total = Object.values(c.counted).reduce<number>((sum, n) => sum + (n ?? 0), 0)
      let org: Org
      let now: Date
      let since: Date

      before(async () => {
        org = await orgThatRan(c.lives)
        now = h.clock.now()
        since = new Date(now.getTime() - WINDOW * HOUR)
      })

      it('in the sum the daily cap is checked against', async () => {
        const used = await h.pool.withTenant({ orgId: org.orgId }, (db) =>
          environmentHoursSince(db, org.orgId, since, now))
        assert.equal(twoPlaces(used), total)
      })

      it('in the line on the bill', async () => {
        const lines = await h.pool.withTenant({ orgId: org.orgId }, (db) =>
          costAttribution(db, org.orgId, since, now))
        assert.deepEqual(onTheBill(c, lines), c.counted)
      })

      it('in what the costs page is given', async () => {
        const viewer = await signInAs(h, org, 'admin')
        const res = await callProcedure(h, viewer, 'environments.costs', 'query', { hours: WINDOW })
        assert.equal(res.status, 200)
        const data = (res.body as {
          result: { data: {
            usedHours: number
            remainingDayHours: number
            caps: { perDayHours: number }
            environments: Array<{ branch: string; hours: number }>
          } }
        }).result.data
        assert.equal(data.usedHours, total)
        assert.equal(data.remainingDayHours, data.caps.perDayHours - total)
        assert.deepEqual(onTheBill(c, data.environments), c.counted)
      })
    })
  }

  it('one environment left up for days does not use up the daily cap by itself', async () => {
    // What the wrong sum does to a person: 80 hours of life is over the free
    // plan's 72, so every new environment would be refused until this one goes.
    const org = await orgThatRan([{ branch: 'forgotten', began: 80, ended: null }])
    const now = h.clock.now()
    const used = await h.pool.withTenant({ orgId: org.orgId }, (db) =>
      environmentHoursSince(db, org.orgId, new Date(now.getTime() - WINDOW * HOUR), now))
    assert.equal(checkCostCap('free', 24, used).allowed, true,
      `one environment counted as ${used} hours of the last ${WINDOW}`)
  })

  it('a longer window counts more of the same environment', async () => {
    // So that the numbers above come from the window asked for, and not from a
    // limit of 24 hours that happens to be right for a day.
    const org = await orgThatRan([{ branch: 'long-lived', began: 72, ended: null }])
    const now = h.clock.now()
    const used = await h.pool.withTenant({ orgId: org.orgId }, (db) =>
      environmentHoursSince(db, org.orgId, new Date(now.getTime() - 48 * HOUR), now))
    assert.equal(twoPlaces(used), 48)
  })
})
