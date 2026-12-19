// Who a membership sync thinks a member is.
//
// The rule at the top of auth/signin.ts is that a person is their GitHub
// numeric id and never their login, because a login can be renamed and then
// claimed by somebody else. Sign-in follows it. These are the things that
// happen to a sync that does not: somebody who only renamed their account is
// thrown out, or reported as joining, somebody who left keeps their place
// because a different account now answers to their old name, and an
// organization with a member who has no GitHub login at all cannot be synced.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { issueSession, resolveSession } from '../src/auth/session.ts'
import { syncMembership } from '../src/auth/signin.ts'
import type { GitHubUser } from '../src/auth/github.ts'
import {
  available, callProcedure, dropOrg, seedOrg, signInAs, startApi, type ApiHarness, type Org,
} from './harness.ts'

/** A member exactly as RealGitHubClient.membersOf reports one. */
function listed(person: { id: number; login: string }): GitHubUser {
  return { id: person.id, login: person.login, email: '', name: null, avatarUrl: null }
}

describe(
  'a membership sync identifies a member by GitHub id',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    const githubIds: number[] = []
    const accountIds: string[] = []
    // Accounts are shared by the whole instance and the GitHub id is unique
    // across them, so this file starts its ids where no other suite is likely
    // to be and counts up from there. Counting, rather than drawing each id,
    // means two people in one test can never be handed the same one, which in
    // the test about a reused login would quietly make them one person.
    let nextGitHubId = Math.floor(Math.random() * 1e9) * 1000

    before(async () => {
      h = await startApi()
    })
    after(async () => {
      // Accounts outlive an organization, so the ones a sync made here are
      // removed by hand rather than left for the next run to trip over.
      if (githubIds.length) await h.admin`DELETE FROM users WHERE github_id = ANY(${githubIds}::bigint[])`
      if (accountIds.length) await h.admin`DELETE FROM users WHERE id = ANY(${accountIds}::uuid[])`
      await h.close()
    })

    function person(label: string): { id: number; login: string } {
      const id = nextGitHubId++
      githubIds.push(id)
      return { id, login: `${label}-${randomUUID().slice(0, 6)}` }
    }

    function sync(org: Org) {
      return syncMembership(h.pool, h.clock, h.github, {
        orgId: org.orgId,
        installationId: 1,
        orgLogin: org.slug,
        actorLabel: 'system',
      })
    }

    async function membership(
      org: Org,
      githubId: number,
    ): Promise<{ user_id: string; role: string; github_login: string } | undefined> {
      const [row] = await h.admin<{ user_id: string; role: string; github_login: string }[]>`
        SELECT m.user_id, m.role, u.github_login FROM members m
        JOIN users u ON u.id = m.user_id
        WHERE m.org_id = ${org.orgId} AND u.github_id = ${githubId}`
      return row
    }

    it('somebody who renamed their GitHub account stays a member and stays signed in', async () => {
      const org = await seedOrg(h.admin, 'sync-rename')
      try {
        const ada = person('ada')
        const colleague = person('colleague')
        h.github.setMembers(org.slug, [
          { user: listed(ada), role: 'admin' },
          { user: listed(colleague), role: 'member' },
        ])
        await sync(org)
        const before = await membership(org, ada.id)
        assert.equal(before?.role, 'admin', 'the first sync did not add the member')
        const session = await issueSession(h.pool, h.clock, { userId: before.user_id, orgId: org.orgId })
        assert.ok(await resolveSession(h.pool, h.clock, session.token))

        // The same account, under a new name. Nothing about who is in the
        // organization has changed.
        const renamed = { id: ada.id, login: `renamed-${randomUUID().slice(0, 6)}` }
        h.github.setMembers(org.slug, [
          { user: listed(renamed), role: 'admin' },
          { user: listed(colleague), role: 'member' },
        ])
        const report = await sync(org)

        assert.deepEqual(report.removed, [], 'a rename was reported as somebody leaving')
        assert.deepEqual(report.added, [], 'a rename was reported as somebody joining')
        const after = await membership(org, ada.id)
        assert.equal(after?.role, 'admin', 'a member who only renamed their account was removed')
        assert.ok(
          await resolveSession(h.pool, h.clock, session.token),
          'a member who only renamed their account was signed out',
        )
        assert.equal(after.github_login, renamed.login, 'the member is still listed under the name they gave up')
      } finally {
        await dropOrg(h.admin, org.orgId)
      }
    })

    it('somebody promoted here by hand who renamed keeps their role and has the new name recorded', async () => {
      const org = await seedOrg(h.admin, 'sync-rename-manual')
      try {
        const grace = person('grace')
        h.github.setMembers(org.slug, [{ user: listed(grace), role: 'member' }])
        await sync(org)
        // Promoted in this application, which GitHub knows nothing about. A
        // membership marked manual is never removed by a sync, so the defect
        // here was quieter: the rename was reported as somebody joining.
        await h.admin`
          UPDATE members SET role = 'owner', source = 'manual'
          FROM users u WHERE u.id = members.user_id AND u.github_id = ${grace.id}
            AND members.org_id = ${org.orgId}`

        const renamed = { id: grace.id, login: `renamed-${randomUUID().slice(0, 6)}` }
        h.github.setMembers(org.slug, [{ user: listed(renamed), role: 'member' }])
        const report = await sync(org)

        assert.deepEqual(report, { added: [], removed: [], changed: [] }, 'a rename was reported as a change')
        const after = await membership(org, grace.id)
        assert.equal(after?.role, 'owner', 'GitHub demoted or removed somebody who was promoted here')
        assert.equal(
          after.github_login,
          renamed.login,
          'a member whose role was set by hand is still listed under the name they gave up',
        )
      } finally {
        await dropOrg(h.admin, org.orgId)
      }
    })

    it('somebody who left does not keep their place because another account took their login', async () => {
      const org = await seedOrg(h.admin, 'sync-reused')
      try {
        const leaver = person('shared')
        const colleague = person('colleague')
        h.github.setMembers(org.slug, [
          { user: listed(leaver), role: 'admin' },
          { user: listed(colleague), role: 'member' },
        ])
        await sync(org)
        const before = await membership(org, leaver.id)
        assert.equal(before?.role, 'admin', 'the first sync did not add the member')
        const session = await issueSession(h.pool, h.clock, { userId: before.user_id, orgId: org.orgId })
        assert.ok(await resolveSession(h.pool, h.clock, session.token))

        // They left and gave the name up, and a different account that now
        // holds it has joined as a plain member. Same login, different person.
        const newcomer = { id: person('newcomer').id, login: leaver.login }
        h.github.setMembers(org.slug, [
          { user: listed(newcomer), role: 'member' },
          { user: listed(colleague), role: 'member' },
        ])
        const report = await sync(org)

        assert.equal(
          await membership(org, leaver.id),
          undefined,
          'somebody who left the organization kept their membership because their old login is in use again',
        )
        assert.equal(
          await resolveSession(h.pool, h.clock, session.token),
          null,
          'somebody who left the organization kept a working session',
        )
        assert.equal(
          (await membership(org, newcomer.id))?.role,
          'member',
          'the account that now holds the login was not added, or was handed the role of the one that left',
        )
        assert.deepEqual(report.added, [newcomer.login])
        assert.deepEqual(report.removed, [leaver.login])
        assert.deepEqual(report.changed, [], 'the newcomer was treated as the leaver changing role')
      } finally {
        await dropOrg(h.admin, org.orgId)
      }
    })

    it('a member who came in through SSO neither stops the sync nor is removed by it', async () => {
      const org = await seedOrg(h.admin, 'sync-sso')
      try {
        // The rows SSO provisioning writes for somebody new: an account with no
        // GitHub id and no login, and a membership the directory owns.
        const [account] = await h.admin<{ id: string }[]>`
          INSERT INTO users (email, name, identity_source)
          VALUES (${`sso-${randomUUID().slice(0, 6)}@example.test`}, 'Directory Person', 'sso')
          RETURNING id`
        accountIds.push(account!.id)
        await h.admin`
          INSERT INTO members (org_id, user_id, role, source)
          VALUES (${org.orgId}, ${account!.id}, 'member', 'sso')`

        const ada = person('ada')
        const grace = person('grace')
        h.github.setMembers(org.slug, [{ user: listed(ada), role: 'admin' }])
        const first = await sync(org)
        assert.deepEqual(first.added, [ada.login], 'a sync beside an SSO member did not add anybody')

        // Ada leaves, so this sync has a removal to make and walks past the SSO
        // member while it makes it.
        h.github.setMembers(org.slug, [{ user: listed(grace), role: 'member' }])
        const second = await sync(org)
        assert.deepEqual(second.removed, [ada.login])
        assert.deepEqual(second.added, [grace.login])

        const [kept] = await h.admin<{ role: string; source: string }[]>`
          SELECT role::text AS role, source FROM members
          WHERE org_id = ${org.orgId} AND user_id = ${account!.id}`
        assert.deepEqual(kept, { role: 'member', source: 'sso' }, 'a sync from GitHub removed an SSO member')
      } finally {
        await dropOrg(h.admin, org.orgId)
      }
    })

    it('the sync route records one member joining, with their own role, when a kept member had the same login', async () => {
      const org = await seedOrg(h.admin, 'sync-route-reused')
      try {
        await h.admin`
          INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
          VALUES (${org.orgId}, ${Math.floor(Math.random() * 1e12)}, ${org.slug}, 'Organization')`
        const caller = await signInAs(h, org, 'admin', 'syncer')

        // Somebody GitHub added, then made an owner here by hand, so a sync
        // keeps them after GitHub stops listing them.
        const kept = person('shared')
        h.github.setMembers(org.slug, [{ user: listed(kept), role: 'member' }])
        await sync(org)
        await h.admin`
          UPDATE members SET role = 'owner', source = 'manual'
          FROM users u WHERE u.id = members.user_id AND u.github_id = ${kept.id}
            AND members.org_id = ${org.orgId}`

        // They renamed and left, and a different account took the old login.
        const newcomer = { id: person('newcomer').id, login: kept.login }
        h.github.setMembers(org.slug, [{ user: listed(newcomer), role: 'member' }])

        const joined: unknown[] = []
        const record = h.analytics.record.bind(h.analytics)
        h.analytics.record = (async (db, event) => {
          if (event.name === 'identity.member_joined' && event.orgId === org.orgId) joined.push(event.payload)
          return record(db, event)
        }) as typeof h.analytics.record
        try {
          const { status, body } = await callProcedure(h, caller, 'members.sync', 'mutation', {})
          assert.equal(status, 200, JSON.stringify(body).slice(0, 300))
        } finally {
          h.analytics.record = record
        }

        assert.deepEqual(
          joined,
          [{ role: 'member' }],
          'the member who was kept was counted as joining again, with their own role',
        )
      } finally {
        await dropOrg(h.admin, org.orgId)
      }
    })
  },
)
