// What listing groups costs, and that it still says who is in each.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// A directory reconciles by listing every group, a page of two hundred at a
// time, on a schedule. The list read each group's members with a statement of
// its own, so a page cost two hundred and two statements inside one
// transaction and every reconciliation of every tenant paid it. The cost is
// counted here rather than timed: the statements a request issues are a fact
// about the code, and a duration is a fact about the machine.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import type { Db, Pool } from '@antifailure/db'
import { available, dropTenant, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'

const hasDatabase = await available()

/** Counts the statements issued inside tenant transactions, until restored. */
function counting(pool: Pool): { taken(): number; restore(): void } {
  const original = pool.withTenant.bind(pool)
  let statements = 0
  const counted = (db: Db): Db =>
    new Proxy(db, {
      get(target, property, receiver) {
        const value: unknown = Reflect.get(target, property, receiver)
        if (property !== 'execute' || typeof value !== 'function') return value
        return (...args: unknown[]) => {
          statements += 1
          return Reflect.apply(value, target, args) as unknown
        }
      },
    })
  pool.withTenant = (tenant, fn, opts) => original(tenant, (db) => fn(counted(db)), opts)
  return {
    taken() {
      const n = statements
      statements = 0
      return n
    },
    restore() {
      pool.withTenant = original
    },
  }
}

describe(
  'listing SCIM groups',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    let acme: Tenant

    before(async () => {
      h = await start()
      acme = await seedTenant(h, 'acme')
    })
    after(async () => {
      await dropTenant(h, acme.orgId)
      await h.close()
    })

    async function createUser(name: string): Promise<string> {
      const response = await h.scim(acme.token, '/scim/v2/Users', {
        method: 'POST',
        body: user(`${name}@${acme.slug}.test`),
      })
      assert.equal(response.status, 201, await response.clone().text())
      return ((await response.json()) as { id: string }).id
    }

    async function createGroup(displayName: string, members: string[]): Promise<string> {
      const response = await h.scim(acme.token, '/scim/v2/Groups', {
        method: 'POST',
        body: JSON.stringify({
          schemas: ['urn:ietf:params:scim:schemas:core:2.0:Group'],
          displayName,
          members: members.map((value) => ({ value })),
        }),
      })
      assert.equal(response.status, 201, await response.clone().text())
      return ((await response.json()) as { id: string }).id
    }

    it('issues the same number of statements for six groups as for one, and puts each member in their own group', async () => {
      const ada = await createUser('ada')
      const grace = await createUser('grace')
      await createGroup('Apollo', [ada, grace])

      const meter = counting(h.pool)
      try {
        assert.equal((await h.scim(acme.token, '/scim/v2/Groups')).status, 200)
        const forOne = meter.taken()

        await createGroup('Gemini', [grace])
        await createGroup('Mercury', [])
        await createGroup('Vostok', [ada, 'not-here-yet'])
        await createGroup('Soyuz', [grace, ada])
        await createGroup('Skylab', ['not-here-yet'])
        meter.taken()

        const response = await h.scim(acme.token, '/scim/v2/Groups')
        const forSix = meter.taken()
        assert.equal(response.status, 200)
        assert.equal(
          forSix,
          forOne,
          `a list of six groups issued ${forSix} statements and a list of one issued ${forOne}: ` +
            'the members are being read once per group',
        )

        // The other half: one read for everybody still has to put each person
        // in the group they belong to, with a member the directory named
        // before they existed still reported. Compared as sets, because the
        // members of one request are written in one transaction and share a
        // timestamp, so the order among them was never something to rely on.
        const body = (await response.json()) as {
          totalResults: number
          Resources: { displayName: string; members: { value: string; display?: string }[] }[]
        }
        assert.equal(body.totalResults, 6)
        const members = Object.fromEntries(
          body.Resources.map((g) => [g.displayName, g.members.map((m) => m.value).sort()]),
        )
        assert.deepEqual(members, {
          Apollo: [ada, grace].sort(),
          Gemini: [grace],
          Mercury: [],
          Vostok: [ada, 'not-here-yet'].sort(),
          Soyuz: [ada, grace].sort(),
          Skylab: ['not-here-yet'],
        })
        const apollo = body.Resources.find((g) => g.displayName === 'Apollo')!
        assert.equal(
          apollo.members.find((m) => m.value === ada)?.display,
          `ada@${acme.slug}.test`,
        )
      } finally {
        meter.restore()
      }
    })

    // A group's id is a UUID, which a directory may write in capitals. The
    // database answers in lower case whatever case it was asked in, so the
    // members read for a group have to be matched to it the same way.
    it('reads the members of a group asked for by its id in capitals', async () => {
      const linus = await createUser('linus')
      const id = await createGroup('Voskhod', [linus])

      const response = await h.scim(acme.token, `/scim/v2/Groups/${id.toUpperCase()}`)
      assert.equal(response.status, 200)
      const body = (await response.json()) as { members: { value: string }[] }
      assert.deepEqual(
        body.members.map((m) => m.value),
        [linus],
      )
    })
  },
)
