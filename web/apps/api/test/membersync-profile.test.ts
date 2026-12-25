// What a membership sync is allowed to do to an account it did not create.
//
// The real client reads GitHub's member list for an id and a login and for
// nothing else: it reports every member with an empty email and no name, and
// leaves both for sign-in to fill in from the person's own token. The fake
// client hands back whatever a test gave it, and every sync test gave it whole
// people, so nothing here had ever synced a member the way the real client
// reports one.
//
// These do. The member list below is the shape the real client returns.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { syncMembership } from '../src/auth/signin.ts'
import type { GitHubUser } from '../src/auth/github.ts'
import { available, dropOrg, seedOrg, startApi, type ApiHarness, type Org } from './harness.ts'

/** A member exactly as RealGitHubClient.membersOf reports one. */
function listed(id: number, login: string): GitHubUser {
  return { id, login, email: '', name: null, avatarUrl: null }
}

describe(
  'a membership sync and the profile of an account that already exists',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let org: Org
    const created: string[] = []

    before(async () => {
      h = await startApi()
      org = await seedOrg(h.admin, 'sync-profile')
    })
    after(async () => {
      await dropOrg(h.admin, org.orgId)
      // Accounts outlive an organization, so the ones made here are removed by
      // hand rather than left for the next run to trip over.
      if (created.length) await h.admin`DELETE FROM users WHERE id = ANY(${created}::uuid[])`
      await h.close()
    })

    /** Somebody who has signed in before, so their profile came from their own
     *  token: a verified address and the name they go by. */
    async function account(label: string): Promise<{ id: string; githubId: number; login: string; email: string }> {
      const login = `${label}-${randomUUID().slice(0, 6)}`
      const githubId = Math.floor(Math.random() * 1e9)
      const email = `${login}@example.test`
      const [row] = await h.admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${githubId}, ${login}, ${email}, 'Ada Lovelace') RETURNING id`
      created.push(row!.id)
      return { id: row!.id, githubId, login, email }
    }

    type Profile = { id: string; login: string; email: string; name: string | null }

    async function profile(githubId: number): Promise<Profile | undefined> {
      const [row] = await h.admin<Profile[]>`
        SELECT id, github_login AS login, email, name FROM users WHERE github_id = ${githubId}`
      return row
    }

    function sync() {
      return syncMembership(h.pool, h.clock, h.github, {
        orgId: org.orgId,
        installationId: 1,
        orgLogin: org.slug,
        actorLabel: 'system',
      })
    }

    it('keeps the address and the name of somebody who already had an account', async () => {
      const ada = await account('ada')
      h.github.setMembers(org.slug, [{ user: listed(ada.githubId, ada.login), role: 'member' }])

      const report = await sync()

      // Proof that the sync acted on this person. Without it a sync that did
      // nothing at all would leave the profile alone and pass.
      assert.deepEqual(report.added, [ada.login])
      const [membership] = await h.admin<{ role: string }[]>`
        SELECT role FROM members WHERE org_id = ${org.orgId} AND user_id = ${ada.id}`
      assert.equal(membership?.role, 'member', 'the sync did not add the member it reported adding')

      const kept = await profile(ada.githubId)
      assert.equal(
        kept?.email,
        ada.email,
        'the sync replaced a verified address with the empty one the member list carries',
      )
      assert.equal(
        kept?.name,
        'Ada Lovelace',
        'the sync replaced a name with the missing one the member list carries',
      )
    })

    it('still creates somebody it has never seen, with the address left for sign-in to fill', async () => {
      const login = `newcomer-${randomUUID().slice(0, 6)}`
      const githubId = Math.floor(Math.random() * 1e9)
      h.github.setMembers(org.slug, [{ user: listed(githubId, login), role: 'member' }])

      const report = await sync()

      const made = await profile(githubId)
      assert.ok(made, 'the sync did not create the account for a member GitHub listed')
      created.push(made.id)
      assert.deepEqual(report.added, [login])
      assert.equal(made.email, '')
      assert.equal(made.name, null)
    })

    it('takes an address and a name when the list does carry them', async () => {
      // The interface lets a client report a whole person, and the fake one
      // does. What arrives is used: it is only an absence that must not
      // overwrite.
      const ada = await account('moved')
      const fresh = `moved-${randomUUID().slice(0, 6)}@example.test`
      h.github.setMembers(org.slug, [
        {
          user: { id: ada.githubId, login: ada.login, email: fresh, name: 'A. Lovelace', avatarUrl: null },
          role: 'member',
        },
      ])

      await sync()

      const taken = await profile(ada.githubId)
      assert.equal(taken?.email, fresh)
      assert.equal(taken?.name, 'A. Lovelace')
    })

    it('takes the login, which the list always carries', async () => {
      // The one field that is never absent, so the one that is always taken.
      // Somebody who renamed their GitHub account since they last signed in
      // arrives under the login GitHub reports now, with the address and the
      // name they already had.
      const ada = await account('renamed')
      const current = `${ada.login}-now`
      h.github.setMembers(org.slug, [{ user: listed(ada.githubId, current), role: 'member' }])

      const report = await sync()

      assert.deepEqual(report.added, [current])
      const renamed = await profile(ada.githubId)
      assert.equal(renamed?.login, current, 'the sync kept a login GitHub no longer reports')
      assert.equal(renamed?.email, ada.email, 'taking the new login emptied the address')
      assert.equal(renamed?.name, 'Ada Lovelace', 'taking the new login emptied the name')
    })

    it('decides the address and the name separately', async () => {
      // One present and the other absent, both ways round. A rule that kept or
      // replaced the pair together would lose the half that was there.
      const named = await account('named')
      const readdressed = await account('readdressed')
      const fresh = `readdressed-${randomUUID().slice(0, 6)}@example.test`
      h.github.setMembers(org.slug, [
        {
          user: { id: named.githubId, login: named.login, email: '', name: 'A. Lovelace', avatarUrl: null },
          role: 'member',
        },
        {
          user: { id: readdressed.githubId, login: readdressed.login, email: fresh, name: null, avatarUrl: null },
          role: 'member',
        },
      ])

      await sync()

      const nameOnly = await profile(named.githubId)
      assert.equal(nameOnly?.email, named.email, 'a member listed with a name and no address lost their address')
      assert.equal(nameOnly?.name, 'A. Lovelace')

      const addressOnly = await profile(readdressed.githubId)
      assert.equal(addressOnly?.email, fresh)
      assert.equal(addressOnly?.name, 'Ada Lovelace', 'a member listed with an address and no name lost their name')
    })
  },
)
