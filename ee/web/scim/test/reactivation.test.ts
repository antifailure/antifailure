// Reactivation, when the account the resource remembers is no longer this
// organization's alone.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// orderings.test.ts proves that a deactivated person who is reactivated is a
// member again. It does so with one organization, and with one organization
// the account a resource remembers cannot have gone anywhere in between. The
// ordering that matters needs two: deactivated here, taken up there, and then
// reactivated here. Every directory request below is a real SCIM call with a
// real token, so the state the last one meets is the state the product
// produces. The rows written by hand stand for the two ordinary ways an account
// comes to belong to several organizations, a shared GitHub identity and an
// accepted invitation, and neither of those goes through SCIM.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { available, dropTenant, patch, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'

const hasDatabase = await available()

describe(
  'SCIM reactivation across two organizations',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    let acme: Tenant
    let other: Tenant
    const extraTenants: string[] = []
    const extraUsers: string[] = []

    before(async () => {
      h = await start()
      acme = await seedTenant(h, 'acme')
      other = await seedTenant(h, 'other')
    })
    after(async () => {
      await dropTenant(h, acme.orgId)
      await dropTenant(h, other.orgId)
      for (const id of extraTenants) await dropTenant(h, id)
      for (const id of new Set(extraUsers)) await h.admin`DELETE FROM users WHERE id = ${id}`
      await h.close()
    })

    async function expect(response: Response, status: number): Promise<Record<string, any>> {
      if (response.status !== status) {
        assert.fail(`expected ${status}, got ${response.status}: ${await response.text()}`)
      }
      return (await response.json()) as Record<string, any>
    }

    async function provision(tenant: Tenant, userName: string): Promise<Record<string, any>> {
      return expect(
        await h.scim(tenant.token, '/scim/v2/Users', { method: 'POST', body: user(userName) }), 201)
    }

    async function change(tenant: Tenant, id: string, operations: Record<string, unknown>[]): Promise<void> {
      const response = await h.scim(tenant.token, `/scim/v2/Users/${id}`, {
        method: 'PATCH',
        body: patch(operations),
      })
      await expect(response, 200)
    }

    async function setActive(tenant: Tenant, id: string, active: boolean): Promise<void> {
      await change(tenant, id, [{ op: 'replace', path: 'active', value: active }])
    }

    /** The account a resource points at. */
    async function accountOf(resourceId: string): Promise<string | null> {
      const rows = await h.admin<{ user_id: string | null }[]>`
        SELECT user_id FROM scim_resources WHERE id = ${resourceId}`
      const id = rows[0]?.user_id ?? null
      if (id) extraUsers.push(id)
      return id
    }

    /** Who is in an organization, as account and address. */
    async function members(orgId: string): Promise<{ id: string; email: string }[]> {
      const rows = await h.admin<{ id: string; email: string }[]>`
        SELECT u.id, u.email FROM members m JOIN users u ON u.id = m.user_id
        WHERE m.org_id = ${orgId} ORDER BY u.email, u.id`
      return rows.map((r) => ({ id: r.id, email: r.email }))
    }

    /** The accounts that are members here under one address. */
    async function membersUnder(orgId: string, address: string): Promise<string[]> {
      return (await members(orgId)).filter((m) => m.email === address).map((m) => m.id)
    }

    /**
     * Deactivated here, then provisioned under the same address there.
     *
     * Returns this organization's resource, the other organization's, and the
     * account they both name. The assertion inside is the precondition: the
     * second organization must have adopted the very account this one still
     * remembers, or none of the cases built on this prove anything.
     */
    async function takenOver(address: string) {
      const mine = await provision(acme, address)
      const account = await accountOf(mine.id)
      assert.ok(account, 'the resource was created with no account behind it')
      await setActive(acme, mine.id, false)

      const theirs = await provision(other, address)
      assert.equal(
        await accountOf(theirs.id), account,
        'the second organization was given an account of its own, so the state this case is ' +
          'about did not arise: it needs another way to put one account in two organizations',
      )
      return { mine, theirs, account: account! }
    }

    it('does not take back an account another organization has since made its own', async () => {
      const ada = `ada@${acme.slug}.test`
      const elsewhere = `someone@${other.slug}.test`
      const { mine, theirs, account } = await takenOver(ada)

      // The ordering under test: reactivated here while it is theirs.
      await setActive(acme, mine.id, true)

      const here = await members(acme.orgId)
      assert.ok(
        !here.some((m) => m.id === account),
        'reactivation put an account another organization controls into this one: ' +
          JSON.stringify(here),
      )
      const linked = await accountOf(mine.id)
      assert.notEqual(linked, account, 'the resource still points at the account that was taken')
      assert.deepEqual(
        await membersUnder(acme.orgId, ada), [linked],
        'the reactivated person is not a member under the address the directory provisioned, ' +
          'on the account the resource names',
      )

      // What the other organization can do with the account from then on. Its
      // directory renames it, and the address is where a sign-in link is sent.
      await change(other, theirs.id, [{ op: 'replace', path: 'userName', value: elsewhere }])
      assert.deepEqual(
        await membersUnder(acme.orgId, elsewhere), [],
        "another organization's directory chose the address of a member of this one",
      )
      assert.deepEqual(await membersUnder(acme.orgId, ada), [linked])

      // And the other organization letting go leaves nothing behind here.
      const removed = await h.scim(other.token, `/scim/v2/Users/${theirs.id}`, { method: 'DELETE' })
      assert.equal(removed.status, 204)
      assert.deepEqual(
        await members(acme.orgId), here,
        'the other organization letting go changed who is a member here',
      )
    })

    it('links the account a new user under the address would get, and writes the profile to it', async () => {
      const ada = `ada.king@${acme.slug}.test`
      const { mine, account } = await takenOver(ada)

      // A third organization provisioned the address while the account was
      // the second one's, so it was given an account of its own, and then let
      // go of it. That account is now unclaimed, which is exactly the account
      // a fresh resource here would be linked to.
      const third = await seedTenant(h, 'third')
      extraTenants.push(third.orgId)
      const theirs = await provision(third, ada)
      const unclaimed = await accountOf(theirs.id)
      assert.ok(unclaimed && unclaimed !== account, 'the third organization adopted a held account')
      const removed = await h.scim(third.token, `/scim/v2/Users/${theirs.id}`, { method: 'DELETE' })
      assert.equal(removed.status, 204)

      await change(acme, mine.id, [
        { op: 'replace', path: 'active', value: true },
        { op: 'replace', path: 'displayName', value: 'Ada King' },
      ])

      assert.equal(
        await accountOf(mine.id), unclaimed,
        'the resource is not linked to the unclaimed account under its address, which is the ' +
          'account a new user here would have been given',
      )
      assert.deepEqual(await membersUnder(acme.orgId, ada), [unclaimed])
      const [profile] = await h.admin<{ name: string | null }[]>`
        SELECT name FROM users WHERE id = ${unclaimed}`
      assert.equal(
        profile?.name, 'Ada King',
        'the profile in the reactivating request was written to an account the resource no longer names',
      )
    })

    it('leaves alone a membership this organization gave the account some other way', async () => {
      const ada = `ada.byron@${acme.slug}.test`
      const { mine, account } = await takenOver(ada)

      // Accepted an invitation here while the directory had them deactivated.
      // That membership is not the directory's, and reactivating the resource
      // gives nothing back that is not already here.
      await h.admin`
        INSERT INTO members (org_id, user_id, role, source)
        VALUES (${acme.orgId}, ${account}, 'member', 'invitation')`

      await setActive(acme, mine.id, true)

      assert.equal(await accountOf(mine.id), account, 'reactivation moved the resource off a member of this organization')
      assert.deepEqual(
        await membersUnder(acme.orgId, ada), [account],
        'reactivation removed a membership the directory never granted',
      )
    })

    it('gives the same account back when nobody else has touched it', async () => {
      const grace = `grace@${acme.slug}.test`
      const created = await provision(acme, grace)
      const account = await accountOf(created.id)

      await setActive(acme, created.id, false)
      await setActive(acme, created.id, true)

      assert.equal(
        await accountOf(created.id), account,
        'an ordinary reactivation moved the person to a second account, which splits their ' +
          'history and is what lets a later offboard revoke the wrong one',
      )
      assert.ok((await members(acme.orgId)).some((m) => m.id === account))
    })

    it('gives a GitHub identity its membership back though it belongs to two organizations', async () => {
      // A person who signed in with GitHub, is a member of both organizations,
      // and is then managed by this one's directory. Sharing a GitHub identity
      // is ordinary, and adoption by address never takes one.
      //
      // The GitHub id is the start of the organization's own id read as a
      // number, so it is as unique as the tenant is and the test draws no
      // randomness of its own.
      const address = `linus@${acme.slug}.test`
      const githubId = Number.parseInt(acme.orgId.slice(0, 8), 16)
      const [person] = await h.admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${githubId}, ${`linus-${acme.slug}`}, ${address}, 'Linus')
        RETURNING id`
      extraUsers.push(person!.id)
      await h.admin`INSERT INTO members (org_id, user_id, role) VALUES (${acme.orgId}, ${person!.id}, 'member')`
      await h.admin`INSERT INTO members (org_id, user_id, role) VALUES (${other.orgId}, ${person!.id}, 'member')`

      const created = await provision(acme, address)
      assert.equal(await accountOf(created.id), person!.id, 'the directory did not link the existing member')

      await setActive(acme, created.id, false)
      await setActive(acme, created.id, true)

      assert.equal(await accountOf(created.id), person!.id, 'reactivation replaced a GitHub identity with a new account')
      assert.ok(
        (await members(acme.orgId)).some((m) => m.id === person!.id),
        'the GitHub identity did not get its membership back',
      )
    })
  },
)
