// Whose profile a directory may write.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// A directory owns the accounts it provisions, and it links a resource to a
// person who is already a member under the same address rather than making a
// second account for them. Linking is not ownership. The profile is the
// directory's to write only while the account is a directory account and this
// organization is the only one that holds it: a GitHub identity's address is
// GitHub's, and an account a second organization holds is how that person
// signs in there as well. Each of those two conditions has a case of its own
// here, because a check that kept only one of them would pass a case that
// broke both. What is asserted is the account row itself, read over the
// administrative connection, because the SCIM response describes the resource
// and says nothing about the account behind it.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { available, dropTenant, patch, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'

const hasDatabase = await available()

describe(
  'the profile a directory may write',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    let acme: Tenant
    let other: Tenant
    const extraUsers: string[] = []

    before(async () => {
      h = await start()
      acme = await seedTenant(h, 'acme')
      other = await seedTenant(h, 'other')
    })
    after(async () => {
      await dropTenant(h, acme.orgId)
      await dropTenant(h, other.orgId)
      for (const id of extraUsers) await h.admin`DELETE FROM users WHERE id = ${id}`
      await h.close()
    })

    const address = (name: string) => `${name}@${acme.slug}.test`

    async function expect(response: Response, status: number): Promise<Record<string, any>> {
      if (response.status !== status) {
        assert.fail(`expected ${status}, got ${response.status}: ${await response.text()}`)
      }
      return (await response.json()) as Record<string, any>
    }

    async function account(id: string): Promise<{ email: string; name: string | null }> {
      const rows = await h.admin<{ email: string; name: string | null }[]>`
        SELECT email, name FROM users WHERE id = ${id}`
      return rows[0]!
    }

    /** Somebody who signed in with GitHub, a member of each organization named. */
    async function githubIdentity(name: string, orgIds: string[]): Promise<string> {
      const [person] = await h.admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${Math.floor(Math.random() * 1e12)}, ${`${name}-${acme.slug}`}, ${address(name)}, ${name})
        RETURNING id`
      extraUsers.push(person!.id)
      for (const orgId of orgIds) {
        await h.admin`INSERT INTO members (org_id, user_id, role) VALUES (${orgId}, ${person!.id}, 'member')`
      }
      return person!.id
    }

    /** Creates a resource for the address and returns it with the account it was linked to. */
    async function provision(userName: string): Promise<{ id: string; userId: string }> {
      const created = await expect(
        await h.scim(acme.token, '/scim/v2/Users', { method: 'POST', body: user(userName) }), 201)
      const linked = await h.admin<{ user_id: string }[]>`
        SELECT user_id FROM scim_resources WHERE id = ${created.id}`
      return { id: created.id as string, userId: linked[0]!.user_id }
    }

    async function rename(id: string, userName: string, displayName: string): Promise<Record<string, any>> {
      return expect(
        await h.scim(acme.token, `/scim/v2/Users/${id}`, {
          method: 'PATCH',
          body: patch([
            { op: 'replace', path: 'userName', value: userName },
            { op: 'replace', path: 'displayName', value: displayName },
          ]),
        }),
        200,
      )
    }

    it('does not rename a GitHub identity that other organizations hold too', async () => {
      // Somebody who signed in with GitHub and is a member of both
      // organizations, which is ordinary for a contractor or a consultant.
      const person = await githubIdentity('linus', [acme.orgId, other.orgId])

      // One organization's directory links a resource to them by address, then
      // renames it to an address its administrator reads.
      const resource = await provision(address('linus'))
      assert.equal(resource.userId, person, 'the directory did not link the existing member')

      const renamed = await rename(resource.id, address('mallory'), 'Mallory')
      assert.equal(renamed.userName, address('mallory'), 'the resource is the organization\'s own and did not take the change')

      assert.deepEqual(
        await account(person), { email: address('linus'), name: 'linus' },
        'one organization\'s directory rewrote the address of a GitHub identity that another ' +
          'organization also holds, and a sign-in link for that person now goes wherever it said',
      )
    })

    it('does not rename a GitHub identity even when only this organization holds it', async () => {
      // The GitHub half of the rule on its own. This person belongs to nobody
      // else, so the exclusivity check passes, and the address is still the one
      // GitHub reports for them, which a directory does not get to replace.
      // Through PUT, which reaches the same write as PATCH.
      const person = await githubIdentity('dennis', [acme.orgId])
      const resource = await provision(address('dennis'))
      assert.equal(resource.userId, person, 'the directory did not link the existing member')

      const replaced = await expect(
        await h.scim(acme.token, `/scim/v2/Users/${resource.id}`, {
          method: 'PUT',
          body: user(address('trudy'), { displayName: 'Trudy' }),
        }),
        200,
      )
      assert.equal(replaced.userName, address('trudy'), 'the resource is the organization\'s own and did not take the change')

      assert.deepEqual(
        await account(person), { email: address('dennis'), name: 'dennis' },
        'a directory rewrote the address of a GitHub identity',
      )
    })

    it('does not rename an account it provisioned once another organization holds it too', async () => {
      // The exclusivity half of the rule on its own: a directory account, so
      // the GitHub check passes. The person then joined a second organization,
      // which accepting an invitation there does, and from then on this
      // directory renaming the account would be choosing where the other
      // organization's sign-in link for them goes.
      const resource = await provision(address('barbara'))
      extraUsers.push(resource.userId)
      await h.admin`INSERT INTO members (org_id, user_id, role) VALUES (${other.orgId}, ${resource.userId}, 'member')`

      const renamed = await rename(resource.id, address('oscar'), 'Oscar')
      assert.equal(renamed.userName, address('oscar'), 'the resource is the organization\'s own and did not take the change')

      assert.deepEqual(
        await account(resource.userId), { email: address('barbara'), name: 'Ada Lovelace' },
        'one organization\'s directory rewrote the address of an account another organization holds',
      )
    })

    it('still renames an account the directory provisioned itself', async () => {
      // The control. A check that refused every write would pass every case above.
      const resource = await provision(address('grace'))
      extraUsers.push(resource.userId)

      await rename(resource.id, address('grace.hopper'), 'Grace Hopper')
      assert.deepEqual(await account(resource.userId), { email: address('grace.hopper'), name: 'Grace Hopper' })
    })
  },
)
