// The seam between single sign-on and SCIM.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// EVERY OTHER SUITE IN THIS PACKAGE TESTS ONE SUBSYSTEM AT A TIME, and that is
// exactly how the defect below survived. The SCIM suite provisions and
// deprovisions the same identity in every ordering it can think of. The single
// sign-on suite signs people in and out in every ordering it can think of.
// Both were green. The fault needed the two of them ALTERNATING, and neither
// file could express that because neither registered the other extension.
//
// The defect, measured against a real Microsoft Entra tenant before it was
// fixed: SCIM provisions somebody, SCIM deprovisions them (which DELETES the
// membership, deliberately), they then sign in through SAML before SCIM has
// re-provisioned them, and single sign-on writes a SECOND users row because its
// lookup joins THROUGH members and finds nothing. From then on the directory
// manages one row and sign-in manages the other, so the next deprovision
// revokes a row nobody uses. Entra reported action=Disable status=Success while
// the person kept a membership and a live session.
//
// Migration 0014 carries the fix and the reason it has to be SECURITY DEFINER.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomBytes, randomInt, randomUUID } from 'node:crypto'
import { acsPost, available, cookieFrom, dropOrg, seedOrg, start, type Harness, type Org } from './harness.ts'
import { signInAs } from '../../../../web/apps/api/test/harness.ts'
import { acceptInvitation } from '../../../../web/apps/api/src/enterprise/invitations.ts'
import { issueSession } from '../../../../web/apps/api/src/auth/session.ts'
import { buildResponse, cleanupIdps, sign } from './idp.ts'

const hasDatabase = await available()
after(() => cleanupIdps())

/**
 * Asserts a status and reads the body ONLY when it is wrong.
 *
 * `assert.equal(res.status, 201, await res.text())` evaluates its message
 * eagerly, so it consumes the body on the happy path and the next `.json()`
 * throws "Body is unusable". Same trap this package already hit once.
 */
async function expect(response: Response, status: number): Promise<Response> {
  if (response.status !== status) {
    assert.fail(`expected ${status}, got ${response.status}: ${await response.text()}`)
  }
  return response
}

describe('the seam between single sign-on and SCIM', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: Harness
  let org: Org
  let token: string

  before(async () => {
    h = await start({ scim: true })
    org = await seedOrg(h, 'seam')
    // Assembled at run time. There is no token in the repository.
    token = `afs_${randomBytes(24).toString('base64url')}`
    await h.admin`
      INSERT INTO scim_tokens (org_id, name, token_hash, prefix)
      VALUES (${org.orgId}, 'seam', ${createHash('sha256').update(token, 'utf8').digest()},
              ${token.slice(0, 10)})`
  })
  after(async () => {
    await dropOrg(h, org.orgId)
    await h.close()
  })

  const scim = (path: string, init: RequestInit = {}) => {
    const headers = new Headers(init.headers)
    headers.set('authorization', `Bearer ${token}`)
    if (init.body && !headers.has('content-type')) headers.set('content-type', 'application/scim+json')
    headers.set('x-forwarded-for', '198.51.100.9')
    return h.request(path, { ...init, headers })
  }

  const deactivate = (id: string) => setActive(id, false)
  const setActive = (id: string, active: boolean) =>
    scim(`/scim/v2/Users/${id}`, {
      method: 'PATCH',
      body: JSON.stringify({
        schemas: ['urn:ietf:params:scim:api:messages:2.0:PatchOp'],
        Operations: [{ op: 'replace', path: 'active', value: active }],
      }),
    })

  /** A signed assertion for this organisation's connection. */
  function assertionFor(email: string): string {
    return sign(
      buildResponse({
        issuer: 'https://idp.test/metadata',
        audience: `https://antifailure.test/sso/saml/${org.handle}/metadata`,
        destination: `https://antifailure.test/sso/saml/${org.handle}/acs`,
        inResponseTo: null,
        nameId: email,
        issueInstant: h.clock.now(),
      }),
      h.idp,
    )
  }

  async function rows(email: string) {
    const users = await h.admin<{ id: string; identity_source: string }[]>`
      SELECT id, identity_source FROM users WHERE lower(email) = ${email}`
    const members = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM members WHERE org_id = ${org.orgId}
        AND user_id IN (SELECT id FROM users WHERE lower(email) = ${email})`
    const live = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM sessions WHERE revoked_at IS NULL
        AND user_id IN (SELECT id FROM users WHERE lower(email) = ${email})`
    return { users, members: Number(members[0]!.n), live: Number(live[0]!.n) }
  }

  it('refuses a sign-in while the directory says the person is inactive', async () => {
    // The authority question. A SAML assertion says who is holding the
    // password; SCIM says who still works here. When they disagree the
    // directory wins, or an offboarding lasts only until the person's next
    // sign-in.
    const email = `seam-one@${org.domain}`
    const created = await expect(await scim('/scim/v2/Users', {
      method: 'POST',
      body: JSON.stringify({
        schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'],
        userName: email,
        emails: [{ value: email, primary: true }],
        active: true,
      }),
    }), 201)
    const resourceId = ((await created.json()) as { id: string }).id
    const first = await rows(email)
    assert.equal(first.users.length, 1)

    await expect(await deactivate(resourceId), 200)
    assert.equal((await rows(email)).members, 0, 'the membership should be gone')

    const refused = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email)))
    assert.equal(refused.status, 403, await refused.text())

    const after = await rows(email)
    assert.equal(after.users.length, 1, 'the refused sign-in still forked the account')
    assert.equal(after.members, 0, 'a refused sign-in granted a membership')
    assert.equal(after.live, 0, 'a refused sign-in issued a session')
  })

  it('reuses the same account when the directory brings them back', async () => {
    // The ordering that used to fork the row: deprovision, then a sign-in.
    // Legitimate this time, because the directory has reactivated them, and its
    // identifier says that it is the same person.
    const email = `seam-two@${org.domain}`
    const created = await expect(await scim('/scim/v2/Users', {
      method: 'POST',
      body: JSON.stringify({
        schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'],
        userName: email,
        externalId: 'seam-two',
        emails: [{ value: email, primary: true }],
        active: true,
      }),
    }), 201)
    const resourceId = ((await created.json()) as { id: string }).id
    const original = (await rows(email)).users[0]!.id

    await expect(await deactivate(resourceId), 200)
    await expect(await setActive(resourceId, true), 200)

    const acs = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email)))
    await expect(acs, 302)
    assert.ok(cookieFrom(acs), 'no session was issued')

    const after = await rows(email)
    assert.equal(
      after.users.length,
      1,
      `signing in forked the account into ${after.users.length} rows: ${JSON.stringify(after.users)}`,
    )
    assert.equal(after.users[0]!.id, original, 'a different account was used')
    assert.equal(after.live, 1)

    // And the directory can still take it away, which is the property the
    // whole defect was about.
    await expect(await deactivate(resourceId), 200)
    const revoked = await rows(email)
    assert.equal(revoked.members, 0, 'the membership survived a deprovision')
    assert.equal(revoked.live, 0, 'the person still holds a live session after being deprovisioned')
  })

  it('signs in to the new account of an entry that never had an identifier and came back', async () => {
    const email = `seam-three@${org.domain}`
    const created = await expect(await scim('/scim/v2/Users', { method: 'POST', body: JSON.stringify({
      schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, active: true }) }), 201)
    const { id } = (await created.json()) as { id: string }
    const old = (await rows(email)).users[0]!.id
    await expect(await deactivate(id), 200)
    await expect(await setActive(id, true), 200)
    const [entry] = await h.admin<{ user_id: string }[]>`SELECT user_id FROM scim_resources WHERE id = ${id}`
    assert.notEqual(entry!.user_id, old)
    await expect(await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email))), 302)
    const sessions = await h.admin<{ user_id: string }[]>`
      SELECT user_id FROM sessions WHERE user_id IN (${old}, ${entry!.user_id}) AND revoked_at IS NULL`
    assert.deepEqual(sessions.map((s) => s.user_id), [entry!.user_id])
    const after = await rows(email)
    assert.deepEqual([after.users.length, after.members], [2, 1])
  })

  it('gives somebody new with a used address their own account when they sign in before the directory names them', async () => {
    const email = `seam-reused@${org.domain}`
    const create = async (externalId: string) => {
      const answer = await expect(await scim('/scim/v2/Users', { method: 'POST', body: JSON.stringify({
        schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, externalId, active: true }) }), 201)
      const { id } = (await answer.json()) as { id: string }
      const [entry] = await h.admin<{ user_id: string }[]>`SELECT user_id FROM scim_resources WHERE id = ${id}`
      return { id, account: entry!.user_id }
    }
    const old = await create('one')
    await expect(await scim(`/scim/v2/Users/${old.id}`, { method: 'DELETE' }), 204)
    await expect(await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email))), 302)
    const [here] = await h.admin<{ user_id: string }[]>`
      SELECT m.user_id FROM members m JOIN users u ON u.id = m.user_id WHERE m.org_id = ${org.orgId} AND u.email = ${email}`
    assert.notEqual(here!.user_id, old.account)
    // The directory comes second and finds the account that is in use.
    assert.equal((await create('two')).account, here!.user_id)
    assert.equal((await rows(email)).members, 1)
  })

  it('lets somebody work whose entry came back without its identifier, and get their GitHub account back', async () => {
    const boss = await signInAs(h as never, org as never, 'owner')
    const email = `seam-${randomUUID().slice(0, 8)}@${org.domain}`
    const [person] = await h.admin<{ id: string }[]>`
      INSERT INTO users (github_id, github_login, email, name)
      VALUES (${randomInt(1e9, 2e9)}, ${email.split('@')[0]!}, ${email}, 'Person') RETURNING id`
    await h.admin`INSERT INTO members (org_id, user_id, role, source) VALUES (${org.orgId}, ${person!.id}, 'member', 'manual')`
    const seats = async () => Number((await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM members WHERE org_id = ${org.orgId}`)[0]!.n)
    const here = async () => (await h.admin<{ id: string }[]>`
      SELECT u.id FROM users u JOIN members m ON m.user_id = u.id
      WHERE m.org_id = ${org.orgId} AND u.email = ${email} ORDER BY u.created_at`).map((r) => r.id)
    const body = (extra: object) => JSON.stringify({
      schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, active: true, ...extra })
    const before = await seats()
    const created = await expect(await scim('/scim/v2/Users', { method: 'POST', body: body({ externalId: 'one' }) }), 201)
    const { id } = (await created.json()) as { id: string }
    assert.deepEqual(await here(), [person!.id])
    await expect(await deactivate(id), 200)
    await expect(await scim(`/scim/v2/Users/${id}`, { method: 'PUT', body: body({}) }), 200)
    const [own, ...more] = await here()
    assert.ok(own && own !== person!.id)
    assert.deepEqual([more.length, await seats()], [0, before])

    const acs = await expect(await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email))), 302)
    const [session] = await h.admin<{ user_id: string }[]>`
      SELECT user_id FROM sessions WHERE user_id IN (${own}, ${person!.id}) AND revoked_at IS NULL`
    assert.equal(session!.user_id, own)
    assert.ok(cookieFrom(acs))
    assert.deepEqual([await here(), await seats()], [[own], before], 'signing in adds nobody')

    const ask = (route: string, input: object) => h.request(`/trpc/${route}`, { method: 'POST',
      headers: { 'content-type': 'application/json', cookie: boss.cookie, 'x-antifailure-csrf': boss.csrfToken },
      body: JSON.stringify(input) })
    const invite = async (address: string) => {
      const answer = await ask('invitations.create', { email: address, role: 'member' })
      return (await answer.json()) as { result?: { data: { link: string } }; error?: { message: string } }
    }
    const bringBack = async () => {
      const sent = await invite(`other-${randomUUID().slice(0, 8)}@home.test`)
      const link = new URL(sent.result!.data.link)
      const token = link.searchParams.get('token')!
      const accepted = await acceptInvitation(h.pool, h.clock, { token, userId: person!.id })
      assert.equal(accepted.alreadyMember, false)
      assert.deepEqual((await here()).sort(), [person!.id, own].sort())
      assert.equal(await seats(), before + 1, 'two members take two seats')
    }
    const update = async () =>
      expect(await scim(`/scim/v2/Users/${id}`, { method: 'PUT', body: body({ displayName: 'Person' }) }), 200)
    assert.match((await invite(email)).error!.message, /already a member/)

    // An administrator can take the GitHub account out again, and it stays out.
    await bringBack()
    await expect(await ask('members.remove', { githubLogin: email.split('@')[0]! }), 200)
    await update()
    assert.deepEqual([await here(), await seats()], [[own], before])

    // The directory goes on without an error, and takes both away when they leave.
    await bringBack()
    await issueSession(h.pool, h.clock, { method: 'github', userId: person!.id, orgId: org.orgId })
    await update()
    assert.equal((await here()).length, 2)
    await expect(await deactivate(id), 200)
    assert.deepEqual([await here(), await seats()], [[], before - 1])
    const [open] = await h.admin<{ n: string }[]>`SELECT count(*) AS n FROM sessions
      WHERE user_id IN (${own}, ${person!.id}) AND org_id = ${org.orgId} AND revoked_at IS NULL`
    assert.equal(Number(open!.n), 0)
  })

  for (const how of ['renamed', 'removed and let in again'] as const) {
    it(`does not sign anybody in to the account of somebody who had the address before (${how})`, async () => {
      const email = `seam-${randomUUID().slice(0, 8)}@${org.domain}`
      const moved = `seam-${randomUUID().slice(0, 8)}@${org.domain}`
      const [old] = await h.admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${randomInt(1e9, 2e9)}, ${email.split('@')[0]!}, ${email}, 'Old') RETURNING id`
      const join = () => h.admin`
        INSERT INTO members (org_id, user_id, role, source) VALUES (${org.orgId}, ${old!.id}, 'member', 'manual')`
      const signIn = (address: string) => h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(address)))
      const accounts = async (address: string) => (await h.admin<{ id: string }[]>`
        SELECT u.id FROM users u JOIN members m ON m.user_id = u.id
        WHERE m.org_id = ${org.orgId} AND u.email = ${address} ORDER BY u.created_at`).map((r) => r.id)
      const sessions = async (id: string) => Number((await h.admin<{ n: string }[]>`
        SELECT count(*) AS n FROM sessions WHERE user_id = ${id}`)[0]!.n)
      const create = async () => {
        const answer = await expect(await scim('/scim/v2/Users', { method: 'POST', body: JSON.stringify({
          schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, active: true }) }), 201)
        return ((await answer.json()) as { id: string }).id
      }
      await join()
      const entry = await create()
      await expect(await signIn(email), 302)
      assert.equal(await sessions(old!.id), 1, 'the entry points at the account')

      if (how === 'renamed') {
        await expect(await scim(`/scim/v2/Users/${entry}`, { method: 'PATCH', body: JSON.stringify({
          schemas: ['urn:ietf:params:scim:api:messages:2.0:PatchOp'],
          Operations: [{ op: 'replace', path: 'userName', value: moved }] }) }), 200)
      } else {
        await expect(await scim(`/scim/v2/Users/${entry}`, { method: 'DELETE' }), 204)
        await join()
      }
      const refused = await signIn(email)
      assert.equal(refused.status, 403)
      const body = (await refused.json()) as { code: string; error: string }
      assert.equal(body.code, 'AF-EE-SSO-004')
      assert.match(body.error, /ask an administrator to add/)

      if (how === 'renamed') {
        // Somebody else gets the address, and their account keeps its own.
        const from = `seam-${randomUUID().slice(0, 8)}@home.test`
        const [other] = await h.admin<{ id: string }[]>`
          INSERT INTO users (github_id, github_login, email, name)
          VALUES (${randomInt(1e9, 2e9)}, ${from.split('@')[0]!}, ${from}, 'Other') RETURNING id`
        const [theirs] = await h.admin<{ id: string }[]>`
          INSERT INTO scim_resources (org_id, user_id, user_name) VALUES (${org.orgId}, ${other!.id}, ${email}) RETURNING id`
        await expect(await signIn(email), 302)
        assert.deepEqual([await sessions(old!.id), await sessions(other!.id)], [1, 0])
        const [own] = (await accounts(email)).filter((id) => id !== old!.id)
        await expect(await scim(`/scim/v2/Users/${theirs!.id}`, { method: 'DELETE' }), 204)
        await h.admin`DELETE FROM users WHERE id IN (${own!}, ${other!.id})`
      }

      await create()
      await expect(await signIn(email), 302)
      const next = (await accounts(email)).filter((id) => id !== old!.id)
      assert.equal(next.length, 1)
      assert.deepEqual([await sessions(old!.id), await sessions(next[0]!)], [1, 1])

      if (how !== 'renamed') return
      // The renamed person gets in with their new address, and out with their entry.
      await expect(await signIn(moved), 302)
      const [own] = await accounts(moved)
      assert.ok(own && own !== old!.id)
      await expect(await deactivate(entry), 200)
      assert.deepEqual([await accounts(moved), await accounts(email)], [[], next])
    })
  }

  it('signs in to the account the directory names when another one has the address too', async () => {
    const email = `seam-${randomUUID().slice(0, 8)}@${org.domain}`
    const created = await expect(await scim('/scim/v2/Users', { method: 'POST', body: JSON.stringify({
      schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, active: true }) }), 201)
    const { id } = (await created.json()) as { id: string }
    const [stray] = await h.admin<{ id: string }[]>`
      INSERT INTO users (github_id, github_login, email, name, created_at)
      VALUES (${randomInt(1e9, 2e9)}, ${email.split('@')[0]!}, ${email}, 'Stray', '2020-01-01') RETURNING id`
    await h.admin`INSERT INTO members (org_id, user_id, role, source) VALUES (${org.orgId}, ${stray!.id}, 'member', 'manual')`
    await expect(await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email))), 302)
    const used = await h.admin<{ user_id: string }[]>`
      SELECT user_id FROM sessions WHERE user_id IN (SELECT id FROM users WHERE email = ${email})`
    const [entry] = await h.admin<{ user_id: string }[]>`SELECT user_id FROM scim_resources WHERE id = ${id}`
    assert.deepEqual(used.map((r) => r.user_id), [entry!.user_id])
  })

  it('gives somebody who comes back without an entry an account of their own', async () => {
    const email = `seam-${randomUUID().slice(0, 8)}@${org.domain}`
    const signIn = () => h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email)))
    await expect(await signIn(), 302)
    const [first] = (await rows(email)).users
    await h.admin`DELETE FROM members WHERE org_id = ${org.orgId} AND user_id = ${first!.id}`
    await expect(await signIn(), 302)
    const after = await rows(email)
    assert.deepEqual([after.users.length, after.members], [2, 1])
  })

  it('leaves one owner when one steps down and the directory removes the other at the same moment', async () => {
    const [made] = await h.admin<{ id: string }[]>`
      INSERT INTO organizations (slug, name, plan) SELECT ${`owners-${randomUUID().slice(0, 8)}`}, 'Owners', plan
      FROM organizations WHERE id = ${org.orgId} RETURNING id`
    const team = { orgId: made!.id }
    try {
      const steps = await signInAs(h as never, team as never, 'owner')
      const leaves = await signInAs(h as never, team as never, 'owner')
      const bearer = `afs_${randomBytes(24).toString('base64url')}`
      await h.admin`INSERT INTO scim_tokens (org_id, name, token_hash, prefix)
        VALUES (${team.orgId}, 'owners', ${createHash('sha256').update(bearer, 'utf8').digest()}, ${bearer.slice(0, 10)})`
      const [entry] = await h.admin<{ id: string }[]>`INSERT INTO scim_resources (org_id, user_id, user_name)
        VALUES (${team.orgId}, ${leaves.userId}, 'leaves@home.test') RETURNING id`
      const [self] = await h.admin`SELECT github_login FROM users WHERE id = ${steps.userId}`
      let both!: Promise<Response[]>
      await h.admin.begin(async (tx) => {
        await tx`SELECT 1 FROM members WHERE org_id = ${team.orgId} FOR UPDATE`
        both = Promise.all([
          h.request('/trpc/members.setRole', { method: 'POST',
            headers: { 'content-type': 'application/json', cookie: steps.cookie, 'x-antifailure-csrf': steps.csrfToken },
            body: JSON.stringify({ githubLogin: self!.github_login, role: 'member' }) }),
          h.request(`/scim/v2/Users/${entry!.id}`, { method: 'DELETE', headers: { authorization: `Bearer ${bearer}` } }),
        ])
        for (let i = 0; ; i++) {
          const [w] = await h.admin`SELECT count(*)::int AS n FROM pg_stat_activity
            WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`
          if (w!.n >= 2) break
          assert.ok(i < 200, 'the two never waited')
          await new Promise((r) => setTimeout(r, 25))
        }
      })
      const [stepped, removed] = (await both).map((r) => r.status)
      assert.ok((stepped === 200 && removed === 403) || (stepped === 400 && removed === 204), `${stepped} ${removed}`)
      const [left] = await h.admin`SELECT count(*)::int AS n FROM members WHERE org_id = ${team.orgId} AND role = 'owner'`
      assert.equal(left!.n, 1)
    } finally {
      await dropOrg(h, team.orgId)
    }
  })

  it('makes one account when a sign-in and the directory name somebody new at the same moment', async () => {
    const email = `seam-both@${org.domain}`
    let both!: Promise<Response[]>
    // Neither can write an account before both have looked for one.
    await h.admin.begin(async (tx) => {
      await tx`LOCK TABLE users IN SHARE MODE`
      both = Promise.all([
        h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email))),
        scim('/scim/v2/Users', { method: 'POST', body: JSON.stringify({
          schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'], userName: email, active: true }) }),
      ])
      for (let i = 0; ; i++) {
        const [w] = await h.admin`SELECT count(*)::int AS n FROM pg_stat_activity
          WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`
        if (w!.n >= 2) break
        assert.ok(i < 200, 'the two never waited')
        await new Promise((r) => setTimeout(r, 25))
      }
    })
    const [signedIn, created] = await both
    await expect(signedIn!, 302)
    await expect(created!, 201)
    const { users, members } = await rows(email)
    assert.deepEqual([users.length, members], [1, 1])
  })

  it('does not adopt an account that belongs to another organisation', async () => {
    // The safety boundary of adoptable_directory_user. A user with a membership
    // anywhere is not an orphan, and adopting one on the strength of an emailed
    // claim would turn a verified domain into a way to take over accounts.
    const email = `shared-${randomUUID().slice(0, 8)}@${org.domain}`
    const userId = randomUUID()
    const [elsewhere] = await h.admin<{ id: string }[]>`
      INSERT INTO organizations (slug, name)
      VALUES (${`elsewhere-${randomUUID().slice(0, 8)}`}, 'Elsewhere') RETURNING id`
    try {
      await h.admin`
        INSERT INTO users (id, email, name, identity_source)
        VALUES (${userId}, ${email}, 'Shared', 'sso')`
      await h.admin`
        INSERT INTO members (org_id, user_id, role, source)
        VALUES (${elsewhere!.id}, ${userId}, 'member', 'sso')`

      const acs = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(assertionFor(email)))
      await expect(acs, 302)

      const all = await h.admin<{ id: string }[]>`
        SELECT id FROM users WHERE lower(email) = ${email}`
      assert.equal(all.length, 2, "the other organisation's account was adopted")
      const mine = await h.admin<{ n: string }[]>`
        SELECT count(*) AS n FROM members WHERE org_id = ${elsewhere!.id} AND user_id = ${userId}`
      assert.equal(Number(mine[0]!.n), 1, "the other organisation's membership was disturbed")
    } finally {
      await h.admin`DELETE FROM audit_entries WHERE org_id = ${elsewhere!.id}`
      await h.admin`DELETE FROM organizations WHERE id = ${elsewhere!.id}`
    }
  })
})
