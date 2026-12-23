// The conflicts the database catches, answered as conflicts.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// orderings.test.ts covers the one duplicate the store looks for before it
// writes, a userName on create. Every other unique value is caught by a
// constraint, and what a constraint raises is not a SCIM error until something
// makes it one. A provider treats 409 with `uniqueness` as "reconcile with what
// is there" and treats 500 as "try again later", forever, so the status is the
// whole behaviour and it is what each case reads.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { available, dropTenant, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'

const hasDatabase = await available()

describe(
  'SCIM uniqueness conflicts',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    let acme: Tenant
    let other: Tenant

    before(async () => {
      h = await start()
      acme = await seedTenant(h, 'acme')
      other = await seedTenant(h, 'other')
    })
    after(async () => {
      await dropTenant(h, acme.orgId)
      await dropTenant(h, other.orgId)
      await h.close()
    })

    const address = (name: string) => `${name}@${acme.slug}.test`

    async function conflict(response: Response, attribute: string): Promise<void> {
      const text = await response.text()
      assert.equal(response.status, 409, `expected a conflict, got ${response.status}: ${text}`)
      const body = JSON.parse(text) as { scimType?: string; detail?: string }
      assert.equal(body.scimType, 'uniqueness')
      assert.match(body.detail ?? '', new RegExp(attribute), 'the answer does not say which value is taken')
    }

    function group(displayName: string, extra: Record<string, unknown> = {}): string {
      return JSON.stringify({
        schemas: ['urn:ietf:params:scim:schemas:core:2.0:Group'],
        displayName,
        ...extra,
      })
    }

    it('a second user with an externalId already in use', async () => {
      const first = await h.scim(acme.token, '/scim/v2/Users', {
        method: 'POST',
        body: user(address('ada'), { externalId: 'directory-id-1' }),
      })
      assert.equal(first.status, 201, await first.text())

      const second = await h.scim(acme.token, '/scim/v2/Users', {
        method: 'POST',
        body: user(address('grace'), { externalId: 'directory-id-1' }),
      })
      await conflict(second, 'externalId')

      // The refusal left nothing half made: no resource and no membership.
      const members = await h.admin<{ email: string }[]>`
        SELECT u.email FROM members m JOIN users u ON u.id = m.user_id WHERE m.org_id = ${acme.orgId}`
      assert.deepEqual(members.map((m) => m.email), [address('ada')])
    })

    it('a group renamed onto a displayName another group has', async () => {
      const apollo = await h.scim(acme.token, '/scim/v2/Groups', { method: 'POST', body: group('Apollo') })
      assert.equal(apollo.status, 201, await apollo.text())
      const gemini = await h.scim(acme.token, '/scim/v2/Groups', { method: 'POST', body: group('Gemini') })
      assert.equal(gemini.status, 201)
      const id = ((await gemini.json()) as { id: string }).id

      const renamed = await h.scim(acme.token, `/scim/v2/Groups/${id}`, { method: 'PUT', body: group('Apollo') })
      await conflict(renamed, 'displayName')
    })

    it('a second group with an externalId already in use', async () => {
      const first = await h.scim(acme.token, '/scim/v2/Groups', {
        method: 'POST',
        body: group('Mercury', { externalId: 'group-id-1' }),
      })
      assert.equal(first.status, 201, await first.text())
      const second = await h.scim(acme.token, '/scim/v2/Groups', {
        method: 'POST',
        body: group('Vostok', { externalId: 'group-id-1' }),
      })
      await conflict(second, 'externalId')
    })

    it('the same values in another organization are not a conflict', async () => {
      // The control. Uniqueness is per organization, and an answer that turned
      // every failure into a conflict would pass the three cases above.
      const elsewhere = await h.scim(other.token, '/scim/v2/Users', {
        method: 'POST',
        body: user(`ada@${other.slug}.test`, { externalId: 'directory-id-1' }),
      })
      assert.equal(elsewhere.status, 201, await elsewhere.text())
    })
  },
)
