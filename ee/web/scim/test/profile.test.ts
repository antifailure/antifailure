// What a directory may write to somebody's account.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { sql } from '@antifailure/db'
import { createHash, randomBytes, randomInt, randomUUID } from 'node:crypto'
import { available, dropTenant, patch, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'
import { beginEmailSignIn, redeemEmailSignIn } from '../../../../web/apps/api/src/auth/email.ts'
import { openOrganization } from '../../../../web/apps/api/src/auth/organization.ts'
import { acceptInvitation, hashInvitationToken } from '../../../../web/apps/api/src/enterprise/invitations.ts'
import { issueSession, resolveSession } from '../../../../web/apps/api/src/auth/session.ts'
import { identify } from '../../../../web/apps/api/src/auth/device.ts'
import { authenticateEngine } from '../../../../web/apps/api/src/ingest.ts'

const hasDatabase = await available()

describe('what a directory may write to an account', { skip: hasDatabase ? false : 'no Postgres' }, () => {
  let h: Harness
  let acme: Tenant
  let other: Tenant
  const made: string[] = []
  const unique = (domain: string) => `t-${randomUUID().slice(0, 8)}@${domain}`

  before(async () => { h = await start() })
  after(async () => { await h.close() })
  beforeEach(async () => {
    acme = await seedTenant(h, 'acme')
    other = await seedTenant(h, 'other')
  })
  afterEach(async () => {
    const orgs = [acme.orgId, other.orgId]
    const used = await h.admin<{ id: string }[]>`
      SELECT user_id AS id FROM scim_resources WHERE org_id = ANY(${orgs}) AND user_id IS NOT NULL
      UNION SELECT user_id FROM members WHERE org_id = ANY(${orgs})
      UNION SELECT id FROM users WHERE provisioned_by = ANY(${orgs})`
    for (const id of orgs) await dropTenant(h, id)
    for (const id of new Set([...used.map((u) => u.id), ...made.splice(0)])) {
      await h.admin`DELETE FROM users WHERE id = ${id}`
    }
  })

  /** An account as GitHub sign-in makes one. */
  async function github(email = unique('home.test')) {
    const [row] = await h.admin<{ id: string }[]>`
      INSERT INTO users (github_id, github_login, email, name)
      VALUES (${randomInt(1e9, 2e9)}, ${email.split('@')[0]!}, ${email}, 'Test Person') RETURNING id`
    made.push(row!.id)
    return { id: row!.id, email }
  }
  const join = (t: Tenant, id: string, role = 'member') => h.admin`
    INSERT INTO members (org_id, user_id, role, source) VALUES (${t.orgId}, ${id}, ${role}, 'manual')`
  async function domain(t: Tenant, name: string, verifiedAt: Date | null = new Date()) {
    const has = await h.admin<{ id: string }[]>`SELECT id FROM sso_connections WHERE org_id = ${t.orgId}`
    const [c] = has.length ? has : await h.admin<{ id: string }[]>`
      INSERT INTO sso_connections (org_id, handle, kind, display_name)
      VALUES (${t.orgId}, ${randomBytes(32).toString('base64url')}, 'saml', 'Test directory') RETURNING id`
    await h.admin`
      INSERT INTO sso_domains (org_id, connection_id, domain, verification_token, verified_at)
      VALUES (${t.orgId}, ${c!.id}, ${name}, 'token', ${verifiedAt})`
  }
  const create = (t: Tenant, email: string, extra: Record<string, unknown> = {}) =>
    h.scim(t.token, '/scim/v2/Users', { method: 'POST', body: user(email, extra) })
  /** A directory entry, and the account behind it. */
  async function provision(t: Tenant, email: string, extra: Record<string, unknown> = {}) {
    const answer = await create(t, email, extra)
    assert.equal(answer.status, 201)
    const { id } = (await answer.json()) as { id: string }
    return { id, account: (await behind(id))! }
  }
  const behind = async (id: string) =>
    (await h.admin<{ user_id: string | null }[]>`SELECT user_id FROM scim_resources WHERE id = ${id}`)[0]!.user_id
  const change = (t: Tenant, id: string, value: Record<string, unknown>) => h.scim(t.token, `/scim/v2/Users/${id}`, {
    method: 'PATCH', body: patch([{ op: 'replace', value }]) })
  async function changed(t: Tenant, id: string, value: Record<string, unknown>) {
    const answer = await change(t, id, value)
    if (answer.status !== 200) assert.fail(`${answer.status}: ${await answer.text()}`)
    return (await answer.json()) as { userName: string }
  }
  const remove = (t: Tenant, id: string) => h.scim(t.token, `/scim/v2/Users/${id}`, { method: 'DELETE' })
  const account = async (id: string) =>
    (await h.admin<{ email: string; name: string }[]>`SELECT email, name FROM users WHERE id = ${id}`)[0]!
  const isMember = async (t: Tenant, id: string) =>
    (await h.admin`SELECT 1 FROM members WHERE org_id = ${t.orgId} AND user_id = ${id}`).length === 1
  const lastDetail = async (t: Tenant, action: string) =>
    (await h.admin<{ detail: Record<string, unknown> }[]>`
      SELECT detail FROM audit_entries WHERE org_id = ${t.orgId} AND action = ${action}
      ORDER BY seq DESC LIMIT 1`)[0]?.detail
  async function invite(t: Tenant, by: string, role = 'member') {
    const token = randomBytes(32).toString('base64url')
    await h.admin`
      INSERT INTO invitations (org_id, email, role, token_hash, invited_by, invited_by_label, expires_at)
      VALUES (${t.orgId}, ${unique('home.test')}, ${role}, ${hashInvitationToken(token)}, ${by}, 'x',
              ${new Date(h.clock.now().getTime() + 86_400_000)})`
    return token
  }

  /** The token of a sign-in link, or null when no link is sent. */
  async function sendLink(address: string) {
    let text = ''
    const { send } = await beginEmailSignIn(h.pool, h.clock, {
      baseUrl: 'https://x.test', mailer: { send: async (m: { text: string }) => { text = m.text } } as never,
    }, { email: address })
    if (!send) return null
    await send()
    return decodeURIComponent(/token=(\S+)/.exec(text)![1]!)
  }
  const openLink = (token: string) => redeemEmailSignIn(h.pool, h.clock, token)
  const shut = (token: string) => assert.rejects(openLink(token), /no longer valid/)
  /** The account and organization a sign-in link opens, or null when no link is sent. */
  async function link(address: string, prefer?: Tenant) {
    const token = await sendLink(address)
    if (!token) return null
    const found = await openLink(token)
    if (!prefer) return { account: found.userId, org: found.orgId }
    const issued = await issueSession(h.pool, h.clock, { userId: found.userId, orgId: found.orgId, method: 'email_link' })
    const opened = await openOrganization(h.pool, h.clock, (await resolveSession(h.pool, h.clock, issued.token))!, prefer.orgId)
    return { account: found.userId, org: 'issued' in opened ? opened.orgId : found.orgId }
  }

  /** Runs `during` while `lock` holds rows, and lets go once `waiting` requests wait. */
  async function together<T>(lock: string, waiting: number, during: () => Promise<T>): Promise<T> {
    let result!: Promise<T>
    await h.admin.begin(async (tx) => {
      await tx.unsafe(lock)
      result = during()
      for (let i = 0; ; i++) {
        const [w] = await h.admin`SELECT count(*)::int AS n FROM pg_stat_activity
          WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`
        if (w!.n >= waiting) break
        assert.ok(i < 200, 'the requests never waited')
        await new Promise((r) => setTimeout(r, 25))
      }
    })
    return result
  }

  describe('the address', () => {
    for (const leaves of [false, true]) {
      it(`stays on a GitHub account in two organizations${leaves ? ', also after it is removed here' : ''}`, async () => {
        await domain(acme, 'acme.test')
        const person = await github()
        await join(acme, person.id)
        await join(other, person.id)
        const { id } = await provision(acme, person.email)
        const next = unique('acme.test')
        assert.equal((await changed(acme, id, { userName: next, displayName: 'New Name' })).userName, next)
        if (leaves) assert.equal((await remove(acme, id)).status, 204)
        assert.deepEqual({ ...(await account(person.id)) }, { email: person.email, name: 'Test Person' })
        assert.equal(await link(next), null)
        assert.deepEqual(await link(person.email, other), { account: person.id, org: other.orgId })
      })
    }

    it('stays on a GitHub account that is only here', async () => {
      await domain(acme, 'acme.test')
      const person = await github(unique('acme.test'))
      await join(acme, person.id)
      const { id } = await provision(acme, person.email)
      await changed(acme, id, { userName: unique('acme.test'), displayName: 'New Name' })
      assert.deepEqual({ ...(await account(person.id)) }, { email: person.email, name: 'Test Person' })
      assert.deepEqual(await lastDetail(acme, 'scim.user.updated').then((d) => [d!.account, d!.address]), ['kept', 'kept'])
    })

    it('moves between two verified domains on an account the directory made', async () => {
      await domain(acme, 'acme.test')
      await domain(acme, 'acme-two.test')
      const { id, account: who } = await provision(acme, unique('acme.test'))
      const next = unique('acme-two.test')
      await changed(acme, id, { userName: next, displayName: 'New Name' })
      assert.deepEqual({ ...(await account(who)) }, { email: next, name: 'New Name' })
      assert.deepEqual(await lastDetail(acme, 'scim.user.updated').then((d) => [d!.account, d!.address]), ['changed', 'changed'])
      assert.deepEqual(await link(next), { account: who, org: acme.orgId })
    })

    for (const [name, from, to] of [
      ['the present domain is not verified', 'home.test', 'acme.test'],
      ['the new domain is not verified', 'acme.test', 'home.test'],
      ['the new domain is below a verified one', 'acme.test', 'sub.acme.test'],
      ['the new domain ends like a verified one', 'acme.test', 'notacme.test'],
      ['the new domain is still being checked', 'acme.test', 'pending.test'],
      ['another organization verified the new domain', 'acme.test', 'other.test'],
      ['no domain is verified', 'home.test', 'home-two.test'],
    ] as const) {
      it(`stays when ${name}, while the name and the entry change`, async () => {
        if (name !== 'no domain is verified') await domain(acme, 'acme.test')
        await domain(acme, 'pending.test', null)
        await domain(other, 'other.test')
        const email = unique(from)
        const { id, account: who } = await provision(acme, email)
        const next = unique(to)
        assert.equal((await changed(acme, id, { userName: next, displayName: 'New Name' })).userName, next)
        assert.deepEqual({ ...(await account(who)) }, { email, name: 'New Name' })
        assert.deepEqual(await lastDetail(acme, 'scim.user.updated').then((d) => [d!.account, d!.address]), ['changed', 'kept'])
      })
    }

    it('stays once the account has joined another organization, and so does everything else', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const { id, account: who } = await provision(acme, email)
      const host = await github()
      await join(other, host.id, 'owner')
      await acceptInvitation(h.pool, h.clock, { token: await invite(other, host.id), userId: who })
      await changed(acme, id, { userName: unique('acme.test'), displayName: 'New Name' })
      assert.deepEqual({ ...(await account(who)) }, { email, name: 'Ada Lovelace' })
      assert.equal((await remove(acme, id)).status, 204)
      assert.equal(await isMember(acme, who), false)
      assert.equal(await isMember(other, who), true, 'the other organization is not this directory\'s')
      // The directory moved them to another address, and this one can be somebody
      // else's by now.
      assert.equal(await link(email), null)
    })

    it('stays while the entry of another directory points at the account', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const { id, account: who } = await provision(acme, email)
      await h.admin`INSERT INTO scim_resources (org_id, user_id, user_name, active)
        VALUES (${other.orgId}, ${who}, ${email}, false)`
      await changed(acme, id, { userName: unique('acme.test'), displayName: 'New Name' })
      assert.deepEqual({ ...(await account(who)) }, { email, name: 'Ada Lovelace' })
    })

    it('stays on an account another organization made, also when it is only here now', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const first = await provision(other, email)
      await join(acme, first.account)
      assert.equal((await remove(other, first.id)).status, 204)
      const { id, account: who } = await provision(acme, email)
      assert.equal(who, first.account, 'a member with this address is linked')
      await changed(acme, id, { userName: unique('acme.test'), displayName: 'New Name' })
      assert.deepEqual({ ...(await account(who)) }, { email, name: 'Ada Lovelace' })
    })

    it('follows for somebody who has been deactivated', async () => {
      await domain(acme, 'acme.test')
      const { id, account: who } = await provision(acme, unique('acme.test'))
      await changed(acme, id, { active: false })
      const next = unique('acme.test')
      await changed(acme, id, { userName: next })
      assert.equal((await account(who)).email, next)
    })

    it('changes or stays as a whole when an invitation is accepted at the same moment', async () => {
      await domain(acme, 'acme.test')
      const host = await github()
      await join(other, host.id, 'owner')
      const { id, account: who } = await provision(acme, unique('acme.test'))
      const next = unique('acme.test')
      const token = await invite(other, host.id)
      const [renamed, accepted] = await together(`SELECT 1 FROM users WHERE id = '${who}' FOR UPDATE`, 2, () => Promise.all([
        change(acme, id, { userName: next }), acceptInvitation(h.pool, h.clock, { token, userId: who })]))
      assert.equal(renamed.status, 200)
      assert.equal(accepted.orgId, other.orgId)
      assert.equal(await isMember(other, who), true)
      const now = (await account(who)).email
      const said = (await lastDetail(acme, 'scim.user.updated'))!.address
      assert.equal(said, now === next ? 'changed' : 'kept', 'the audit log says what happened')
      // From here on the account is in two organizations, whichever came first.
      await changed(acme, id, { userName: unique('acme.test') })
      assert.equal((await account(who)).email, now)
    })
  })

  describe('finding an account by its address', () => {
    it('does not find one a company made for an address it has not proven', async () => {
      const email = unique('acme.test')
      const foreign = await provision(other, email)
      assert.equal(await isMember(other, foreign.account), true)
      assert.equal(await link(email), null)
      const person = await github(email)
      await join(acme, person.id)
      assert.deepEqual(await link(email), { account: person.id, org: acme.orgId })
    })

    it('opens the account of the company that proved the address, whichever was made first', async () => {
      const email = unique('acme.test')
      const foreign = await provision(other, email)
      await domain(acme, 'acme.test')
      const own = await provision(acme, email)
      assert.notEqual(own.account, foreign.account)
      assert.deepEqual(await link(email), { account: own.account, org: acme.orgId })
    })

    it('does not adopt an account another company made and dropped', async () => {
      const email = unique('acme.test')
      const foreign = await provision(other, email)
      assert.equal((await remove(other, foreign.id)).status, 204)
      await domain(acme, 'acme.test')
      assert.notEqual((await provision(acme, email)).account, foreign.account)
    })

    it('finds it as soon as the domain is verified, and not before', async () => {
      const email = unique('acme.test')
      const { account: who } = await provision(acme, email)
      assert.equal((await lastDetail(acme, 'scim.user.created'))!.domainVerified, false)
      assert.equal(await link(email), null)
      await domain(acme, 'acme.test')
      assert.deepEqual(await link(email), { account: who, org: acme.orgId })
    })

    it('opens the account of a member of the company before an older one elsewhere', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      await join(other, (await github(email)).id)
      const here = await github(email)
      await join(acme, here.id)
      assert.deepEqual(await link(email), { account: here.id, org: acme.orgId })
    })

    it('is not opened by an address the directory moved to somebody else or took back', async () => {
      await domain(acme, 'acme.test')
      for (const how of ['renamed', 'removed', 'other account'] as const) {
        const email = unique('acme.test')
        const person = await github(email)
        for (const t of [acme, other]) await join(t, person.id)
        const { id } = await provision(acme, email)
        const second = await github(email)
        for (const t of [acme, other]) await join(t, second.id)
        if (how === 'other account') await h.admin`DELETE FROM members WHERE user_id = ${person.id} AND org_id = ${other.orgId}`
        else await h.admin`DELETE FROM users WHERE id = ${second.id}`
        assert.equal((await link(email))!.account, person.id)
        if (how === 'removed') assert.equal((await remove(acme, id)).status, 204)
        else await changed(acme, id, { userName: unique('acme.test') })
        assert.equal(await link(email), null, how)
        const next = await provision(acme, email)
        assert.deepEqual(await link(email), { account: next.account, org: acme.orgId }, how)
      }
    })

    for (const how of ['DELETE', 'deactivate', 'created inactive'] as const) {
      it(`does not open an account that was only removed by its address (${how})`, async () => {
        await domain(acme, 'acme.test')
        const email = unique('acme.test')
        const second = await github(email)
        await join(other, second.id)
        if (how === 'created inactive') {
          await join(acme, second.id)
          // Somebody else is linked first, so this account is found by its address.
          const [older] = await h.admin<{ id: string }[]>`
            INSERT INTO users (github_id, github_login, email, name, created_at)
            VALUES (${randomInt(1e9, 2e9)}, ${unique('x').slice(0, 9)}, ${email}, 'x', '2020-01-01') RETURNING id`
          made.push(older!.id)
          await join(acme, older!.id)
          const answer = await create(acme, email, { active: false })
          assert.equal(answer.status, 201)
          assert.equal(await behind(((await answer.json()) as { id: string }).id), older!.id)
        } else {
          const { id } = await provision(acme, email, { externalId: 'one' })
          await join(acme, second.id)
          if (how === 'DELETE') assert.equal((await remove(acme, id)).status, 204)
          else {
            await changed(acme, id, { active: false })
            await changed(acme, id, { userName: unique('acme.test') })
          }
        }
        assert.equal(await isMember(acme, second.id), false)
        assert.equal(await link(email), null)
        // GitHub finds the account by its number, and the other organization is still theirs.
        assert.equal(await isMember(other, second.id), true)
        const issued = await issueSession(h.pool, h.clock, { userId: second.id, orgId: other.orgId, method: 'github' })
        assert.equal((await resolveSession(h.pool, h.clock, issued.token))!.orgId, other.orgId)
        const [record] = await h.admin`SELECT person_ref FROM scim_accounts
          WHERE org_id = ${acme.orgId} AND user_id = ${second.id}`
        assert.deepEqual({ ...record }, { person_ref: null })
        const [notes] = await h.admin`SELECT count(*)::int AS n FROM scim_resources
          WHERE org_id = ${acme.orgId} AND earlier_accounts <> '{}'`
        assert.equal(notes!.n, 0)
      })
    }

    it('opens the account the directory names, and none in its place when that one is out', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const stray = await github(email)
      await join(other, stray.id)
      assert.equal((await link(email))!.account, stray.id, 'the directory has no word on it yet')
      const { id, account: who } = await provision(acme, email)
      assert.notEqual(who, stray.id)
      assert.equal((await link(email))!.account, who)
      await changed(acme, id, { active: false })
      assert.equal(await link(email), null)
    })

    for (const from of ['GitHub', 'the directory'] as const) {
      it(`does not open the account of somebody who was deactivated, also not in another organization (${from})`, async () => {
        await domain(acme, 'acme.test')
        const email = unique('acme.test')
        if (from === 'GitHub') await join(acme, (await github(email)).id)
        const { id, account: who } = await provision(acme, email, { externalId: 'one' })
        await join(other, who)
        assert.deepEqual(await link(email, other), { account: who, org: other.orgId })
        await changed(acme, id, { active: false })
        assert.equal(await link(email), null)
        assert.equal(await isMember(other, who), true)
        await changed(acme, id, { active: true })
        assert.equal((await link(email))!.account, who)
      })
    }

    for (const how of ['created inactive', 'created and deactivated', 'a member, created and deactivated'] as const) {
      it(`stays open when an organization without the domain switches it off (${how})`, async () => {
        await domain(acme, 'acme.test')
        const ours = await provision(acme, unique('acme.test'), { externalId: 'one' })
        const person = await github()
        await join(acme, person.id)
        for (const [email, who] of [[(await account(ours.account)).email, ours.account], [person.email, person.id]] as const) {
          if (how.startsWith('a member')) await join(other, who)
          const answer = await create(other, email, { active: how !== 'created inactive' })
          assert.equal(answer.status, 201)
          const { id } = (await answer.json()) as { id: string }
          if (how.startsWith('a member')) assert.equal(await behind(id), who)
          if (how !== 'created inactive') await changed(other, id, { active: false })
          assert.deepEqual(await link(email), { account: who, org: acme.orgId })
        }
      })
    }

    for (const who of ['single sign-on', 'GitHub', 'GitHub, and no member any more'] as const) {
      it(`does not open the account of somebody the directory never had, once it creates and deactivates the address (${who})`, async () => {
        await domain(acme, 'acme.test')
        const email = unique('acme.test')
        let id = randomUUID() as string
        if (who === 'single sign-on') {
          made.push(id)
          await h.pool.withTenant({ orgId: acme.orgId }, (db) => db.execute(sql`
            INSERT INTO users (id, email, identity_source) VALUES (${id}, ${email}, 'sso')`))
        } else id = (await github(email)).id
        if (!who.endsWith('any more')) await join(acme, id)
        await join(other, id)
        assert.equal((await link(email))!.account, id)
        const entry = await provision(acme, email, { externalId: 'one' })
        await changed(acme, entry.id, { active: false })
        assert.deepEqual([await link(email), await isMember(acme, id), await isMember(other, id)], [null, false, true])
        await changed(acme, entry.id, { active: true, externalId: 'two' })
        const now = (await link(email))!.account
        assert.equal(now, await behind(entry.id))
        assert.notEqual(now, id)
      })
    }

    describe('a link that was sent', () => {
      beforeEach(() => domain(acme, 'acme.test'))
      /** A link as the version before 0058 writes one. */
      async function written(email: string) {
        const token = randomBytes(32).toString('base64url')
        const hash = createHash('sha256').update(token, 'utf8').digest()
        const now = h.clock.now().getTime()
        await h.pool.withoutTenant((db) => db.execute(sql`
          INSERT INTO email_signin_tokens (token_hash, email, redirect_to, ip, user_agent, created_at, expires_at)
          VALUES (${hash}, ${email}, NULL, NULL, NULL, ${new Date(now).toISOString()}, ${new Date(now + 600_000).toISOString()})`),
        { emailTokenHash: hash })
        return token
      }

      it('stays shut when there was no account, also when one is made later', async () => {
        const email = unique('acme.test')
        const token = await written(email)
        await shut(token)
        await provision(acme, email)
        await shut(token)
      })

      it('opens when the version before sent it', async () => {
        const email = unique('acme.test')
        const { account: who } = await provision(acme, email)
        assert.equal((await openLink(await written(email))).userId, who)
      })

      for (const [what, between] of [
        ['their address changes', (id: string) => changed(acme, id, { userName: unique('acme.test') })],
        ['they are deactivated', (id: string) => changed(acme, id, { active: false })],
        ['they are deleted', (id: string) => remove(acme, id)],
      ] as const) {
        for (const reused of [false, true]) {
          it(`stays shut when ${what} before it is opened${reused ? ' and somebody new has the address' : ''}`, async () => {
            const email = unique('acme.test')
            const { id, account: old } = await provision(acme, email, { externalId: 'one' })
            await join(other, old)
            const token = (await sendLink(email))!
            await between(id)
            if (reused) {
              if (what === 'they are deactivated') await changed(acme, id, { externalId: 'two', active: true })
              else await provision(acme, email, { externalId: 'two' })
              const now = await link(email)
              assert.ok(now && now.account !== old, 'a new link opens the new account')
            }
            await shut(token)
          })
        }
      }

      it('keeps its account whatever a statement says', async () => {
        const [a, b] = [unique('acme.test'), unique('acme.test')]
        const first = await provision(acme, a)
        const second = await provision(acme, b)
        const token = (await sendLink(a))!
        const hash = createHash('sha256').update(token, 'utf8').digest()
        await h.pool.withoutTenant((db) => db.execute(sql`
          UPDATE email_signin_tokens SET account_id = ${second.account}, email = ${b} WHERE token_hash = ${hash}`),
        { emailTokenHash: hash })
        await shut(token)
        const [row] = await h.admin`SELECT account_id FROM email_signin_tokens WHERE token_hash = ${hash}`
        assert.equal(row!.account_id, first.account)
      })
    })

    it('opens again after its maker is deleted, once an organization of theirs verifies the domain', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const { account: who } = await provision(acme, email)
      made.push(who)
      await join(other, who)
      await dropTenant(h, acme.orgId)
      assert.equal(await link(email), null)
      await domain(other, 'acme.test')
      assert.deepEqual(await link(email), { account: who, org: other.orgId })
      // Not for an organization they are no member of.
      await h.admin`UPDATE members SET org_id = ${(acme = await seedTenant(h, 'acme')).orgId} WHERE user_id = ${who}`
      assert.equal(await link(email), null)
    })

    it('stays shut while its maker is there and has not verified the domain, whoever else has', async () => {
      const email = unique('acme.test')
      const { account: who } = await provision(acme, email)
      await join(other, who)
      await domain(other, 'acme.test')
      assert.equal(await link(email), null)
    })

    it('opens the company\'s account rather than one a former colleague still has elsewhere', async () => {
      await domain(acme, 'acme.test')
      const email = unique('acme.test')
      const old = await provision(acme, email, { externalId: 'one' })
      await h.admin`UPDATE users SET created_at = created_at - interval '1 year' WHERE id = ${old.account}`
      await join(other, old.account)
      assert.equal((await remove(acme, old.id)).status, 204)
      const next = await provision(acme, email, { externalId: 'two' })
      assert.notEqual(next.account, old.account)
      assert.deepEqual(await link(email), { account: next.account, org: acme.orgId })
    })
  })

  describe('an address that is used again', () => {
    beforeEach(() => domain(acme, 'acme.test'))

    it('is the same account when the same person is removed and comes back', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email, { externalId: 'one' })
      assert.equal((await remove(acme, first.id)).status, 204)
      const again = await provision(acme, email, { externalId: 'one' })
      assert.equal(again.account, first.account)
      assert.equal(await isMember(acme, first.account), true)
    })

    it('is a new account when the directory sends no identifier', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email)
      assert.equal((await remove(acme, first.id)).status, 204)
      const next = await provision(acme, email)
      assert.notEqual(next.account, first.account)
      assert.deepEqual(await link(email), { account: next.account, org: acme.orgId })
    })

    // With the same identifier each time, so only the named reason decides.
    it('is a new account when the old one is still used in another organization', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email, { externalId: 'one' })
      await join(other, first.account)
      assert.equal((await remove(acme, first.id)).status, 204)
      assert.notEqual((await provision(acme, email, { externalId: 'one' })).account, first.account)
    })

    it('is a new account where nobody has proven the address', async () => {
      const email = unique('home.test')
      const first = await provision(acme, email, { externalId: 'one' })
      assert.equal((await remove(acme, first.id)).status, 204)
      assert.notEqual((await provision(acme, email, { externalId: 'one' })).account, first.account)
    })

    it('is a new account when another organization made the old one', async () => {
      const email = unique('acme.test')
      const theirs = await provision(other, email)
      await join(acme, theirs.account)
      const first = await provision(acme, email, { externalId: 'one' })
      assert.equal(first.account, theirs.account)
      for (const [t, id] of [[other, theirs.id], [acme, first.id]] as const) {
        assert.equal((await remove(t, id)).status, 204)
      }
      assert.notEqual((await provision(acme, email, { externalId: 'one' })).account, first.account)
    })

    it('is a new account while the entry of the person who left still has the old one', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email)
      await changed(acme, first.id, { active: false })
      await changed(acme, first.id, { userName: unique('home.test') })
      assert.equal((await account(first.account)).email, email, 'the new domain is not verified')
      assert.notEqual((await provision(acme, email)).account, first.account)
      assert.equal((await change(acme, first.id, { active: true })).status, 200)
    })

    it('is a new account also when the provider left its identifier out in between', async () => {
      const email = unique('acme.test')
      const { id, account: old } = await provision(acme, email, { externalId: 'one' })
      const put = (extra: Record<string, unknown>) => h.scim(acme.token, `/scim/v2/Users/${id}`, {
        method: 'PUT', body: user(email, extra) })
      assert.equal((await put({ active: false })).status, 200)
      assert.equal((await put({ externalId: 'two' })).status, 200)
      assert.notEqual(await behind(id), old)
    })

    it('is the same account when the provider changes its identifier for somebody who is here', async () => {
      const { id, account: who } = await provision(acme, unique('acme.test'), { externalId: 'one' })
      await changed(acme, id, { externalId: 'two' })
      assert.equal(await behind(id), who)
      await changed(acme, id, { active: false })
      await changed(acme, id, { active: true, externalId: 'two' })
      assert.equal(await behind(id), who)
    })

    it('is the same account when identifier and address change at once for somebody who is here', async () => {
      const { id, account: who } = await provision(acme, unique('acme.test'), { externalId: 'one' })
      await changed(acme, id, { externalId: 'two', userName: unique('acme.test') })
      assert.equal(await behind(id), who)
    })

    it('is a new account when an entry without one meets a person another entry has', async () => {
      const email = unique('acme.test')
      const empty = await provision(acme, email)
      const taken = await provision(acme, unique('acme.test'))
      await h.admin`UPDATE scim_resources SET user_id = NULL WHERE id = ${empty.id}`
      await h.admin`DELETE FROM users WHERE id = ${empty.account}`
      await h.admin`UPDATE users SET email = ${email} WHERE id = ${taken.account}`
      await changed(acme, empty.id, { displayName: 'New' })
      const now = await behind(empty.id)
      assert.ok(now && now !== taken.account)
      assert.equal(await behind(taken.id), taken.account)
    })

    it('is a new account when the old entry was deleted and somebody new arrives', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email, { externalId: 'one' })
      await changed(acme, first.id, { active: false })
      assert.equal((await remove(acme, first.id)).status, 204)
      const next = await provision(acme, email, { externalId: 'two' })
      assert.notEqual(next.account, first.account)
      assert.equal(await isMember(acme, first.account), false)
      assert.deepEqual(await link(email), { account: next.account, org: acme.orgId })
    })

    for (const how of ['one request', 'two requests', 'PUT'] as const) {
      it(`is a new account when the old entry is used again for somebody new (${how})`, async () => {
        const email = unique('acme.test')
        const { id, account: old } = await provision(acme, email, { externalId: 'one' })
        await changed(acme, id, { active: false })
        if (how === 'PUT') {
          const answer = await h.scim(acme.token, `/scim/v2/Users/${id}`, {
            method: 'PUT', body: user(email, { externalId: 'two' }) })
          assert.equal(answer.status, 200)
        } else if (how === 'two requests') {
          await changed(acme, id, { externalId: 'two' })
          await changed(acme, id, { active: true })
        } else await changed(acme, id, { externalId: 'two', active: true })
        const now = await behind(id)
        assert.ok(now && now !== old)
        assert.equal(await isMember(acme, now), true)
        assert.equal(await isMember(acme, old), false)
        assert.deepEqual(await link(email), { account: now, org: acme.orgId })
      })
    }

    for (const [what, first, linked] of [
      ['an account the directory made', undefined, false],
      ['a GitHub account', undefined, true],
      ['a GitHub account of somebody else', 'one', true],
    ] as const) {
      it(`is a new account when nothing shows that it is the same person (${what})`, async () => {
        const person = linked ? await github(unique('acme.test')) : null
        if (person) await join(acme, person.id)
        const email = person?.email ?? unique('acme.test')
        const { id, account: old } = await provision(acme, email, first ? { externalId: first } : {})
        if (person) assert.equal(old, person.id)
        await changed(acme, id, { active: false })
        const put = await h.scim(acme.token, `/scim/v2/Users/${id}`, { method: 'PUT', body: user(email, { active: false }) })
        assert.equal(put.status, 200)
        await changed(acme, id, { externalId: 'two', active: true })
        const now = await behind(id)
        assert.ok(now && now !== old)
        assert.deepEqual([await isMember(acme, now), await isMember(acme, old)], [true, false])
      })
    }

    it('is the same account after the provider left its identifier out and sends it again', async () => {
      const email = unique('home.test')
      const { id, account: who } = await provision(acme, email, { externalId: 'one' })
      const put = (extra: Record<string, unknown>) => h.scim(acme.token, `/scim/v2/Users/${id}`, {
        method: 'PUT', body: user(email, extra) })
      assert.equal((await put({ active: false })).status, 200)
      assert.equal((await put({ active: false })).status, 200)
      assert.equal((await put({ externalId: 'one' })).status, 200)
      assert.equal(await behind(id), who)
    })

    it('is a new account when the old entry was deleted and only one of the two had an identifier', async () => {
      for (const [before, after] of [[{}, { externalId: 'two' }], [{ externalId: 'one' }, {}]]) {
        const email = unique('acme.test')
        const first = await provision(acme, email, before)
        assert.equal((await remove(acme, first.id)).status, 204)
        assert.notEqual((await provision(acme, email, after)).account, first.account)
      }
    })

    it('never hands on an account that got back in another way after it was deactivated', async () => {
      const email = unique('acme.test')
      const { id, account: old } = await provision(acme, email, { externalId: 'one' })
      await changed(acme, id, { active: false })
      await join(acme, old)
      await changed(acme, id, { externalId: 'two', active: true })
      assert.notEqual(await behind(id), old)
      assert.equal(await isMember(acme, old), false)
    })

    it('is the same account when the same person is reactivated', async () => {
      const { id, account: who } = await provision(acme, unique('acme.test'), { externalId: 'one' })
      await changed(acme, id, { active: false })
      await changed(acme, id, { externalId: 'one', active: true })
      assert.equal(await behind(id), who)
    })

    it('is free after the person who left was renamed', async () => {
      const email = unique('acme.test')
      const old = await provision(acme, email, { externalId: 'one' })
      await changed(acme, old.id, { active: false })
      await changed(acme, old.id, { userName: unique('acme.test') })
      const next = await provision(acme, email, { externalId: 'two' })
      assert.notEqual(next.account, old.account)
      await changed(acme, old.id, { active: true })
      assert.equal(await isMember(acme, old.account), true)
    })

    it('is a new account while the person who had it was only renamed', async () => {
      const email = unique('home.test')
      const { id, account: who } = await provision(acme, email)
      await changed(acme, id, { userName: unique('home.test') })
      assert.equal((await account(who)).email, email, 'the account kept the address')
      const next = await provision(acme, email)
      assert.notEqual(next.account, who)
      const second = await provision(acme, unique('home.test'))
      await remove(acme, next.id)
      await changed(acme, second.id, { userName: email })
      assert.deepEqual([await behind(id), await behind(second.id)], [who, second.account])
    })

    it('is the same account when the identifier was changed before the entry was deleted', async () => {
      const email = unique('acme.test')
      const first = await provision(acme, email, { externalId: 'one' })
      await changed(acme, first.id, { externalId: 'two' })
      assert.equal((await remove(acme, first.id)).status, 204)
      assert.equal((await provision(acme, email, { externalId: 'two' })).account, first.account)
    })

    it('is a new account while an entry has the old one, also with the same identifier', async () => {
      const email = unique('acme.test')
      const { id, account: old } = await provision(acme, email, { externalId: 'one' })
      const put = await h.scim(acme.token, `/scim/v2/Users/${id}`, {
        method: 'PUT', body: user(unique('home.test'), { active: false }) })
      assert.equal(put.status, 200)
      assert.deepEqual([await behind(id), (await account(old)).email], [old, email])
      assert.notEqual((await provision(acme, email, { externalId: 'one' })).account, old)
    })

    it('goes to somebody who is renamed to it after the person before was removed and let in again', async () => {
      const email = unique('home.test')
      const old = await provision(acme, email)
      await remove(acme, old.id)
      await join(acme, old.account)
      const next = await provision(acme, unique('home.test'))
      await changed(acme, next.id, { userName: email })
      assert.equal(await behind(next.id), next.account)
    })

    it('does not make one person out of two when the second is renamed', async () => {
      const email = unique('home.test')
      const old = await provision(acme, email, { externalId: 'one' })
      await remove(acme, old.id)
      await join(acme, old.account)
      const next = await provision(acme, email, { externalId: 'two' })
      await changed(acme, next.id, { userName: unique('home.test') })
      await remove(acme, next.id)
      await join(acme, old.account)
      const third = await provision(acme, email, { externalId: 'two' })
      assert.notEqual(third.account, old.account)
      // And the first is still known by their own identifier.
      await remove(acme, third.id)
      await join(acme, old.account)
      assert.equal((await provision(acme, email, { externalId: 'one' })).account, old.account)
    })

    it('is refused for somebody else while a member the directory has not named signs in with it', async () => {
      const person = await github()
      await join(acme, person.id)
      const { id } = await provision(acme, unique('home.test'))
      const answer = await change(acme, id, { userName: person.email })
      assert.equal(answer.status, 409)
      assert.equal(((await answer.json()) as { scimType: string }).scimType, 'uniqueness')
    })

    for (const [what, first, next, same] of [
      ['the same identifier', { externalId: 'one' }, { externalId: 'one' }, true],
      ['another identifier', { externalId: 'one' }, { externalId: 'two' }, false],
      ['no identifier now', { externalId: 'one' }, {}, false],
      ['no identifier before', {}, { externalId: 'two' }, false],
      ['no identifier at all', {}, {}, false],
    ] as const) {
      for (const from of ['GitHub', 'another organization'] as const) {
        it(`is ${same ? 'the same' : 'a new'} account for somebody from ${from} who was removed and let in again (${what})`, async () => {
          const email = unique('acme.test')
          const who = from === 'GitHub' ? (await github(email)).id : (await provision(other, email)).account
          await join(acme, who)
          const entry = await provision(acme, email, first)
          assert.equal(entry.account, who, 'the directory names them for the first time')
          assert.equal((await remove(acme, entry.id)).status, 204)
          await join(acme, who)
          assert.equal((await provision(acme, email, next)).account === who, same)
        })
      }
    }

    describe('when an inactive entry becomes active', () => {
      const put = (id: string, email: string, extra: Record<string, unknown> = {}) =>
        h.scim(acme.token, `/scim/v2/Users/${id}`, { method: 'PUT', body: user(email, extra) })
      const clear = async (id: string, ...more: Record<string, unknown>[]) => {
        const answer = await h.scim(acme.token, `/scim/v2/Users/${id}`, {
          method: 'PATCH', body: patch([{ op: 'remove', path: 'externalId' }, ...more]) })
        assert.equal(answer.status, 200)
      }
      const steps: Record<string, (id: string, email: string) => Promise<unknown>> = {
        'PUT without the identifier': async (id, email) => assert.equal((await put(id, email)).status, 200),
        'PUT with an empty identifier': async (id, email) =>
          assert.equal((await put(id, email, { externalId: '' })).status, 200),
        'PUT with spaces': async (id, email) => assert.equal((await put(id, email, { externalId: ' \t' })).status, 200),
        'one request clears it and activates': (id) => clear(id, { op: 'replace', value: { active: true } }),
        'one request clears it, the next activates': async (id) => {
          await clear(id)
          await changed(acme, id, { active: true })
        },
        'only active': (id) => changed(acme, id, { active: true }),
        'PUT with the identifier': async (id, email) =>
          assert.equal((await put(id, email, { externalId: 'one' })).status, 200),
        'cleared, sent again, then active': async (id) => {
          await clear(id)
          await changed(acme, id, { externalId: 'one' })
          await changed(acme, id, { active: true })
        },
      }
      for (const [how, had, same, at = 'acme.test'] of [
        ['PUT without the identifier', 'one', false],
        ['PUT with an empty identifier', 'one', false],
        ['one request clears it and activates', 'one', false],
        ['one request clears it, the next activates', 'one', false],
        ['only active', 'one', true],
        ['PUT with the identifier', 'one', true],
        ['cleared, sent again, then active', 'one', true],
        ['only active', null, false],
        ['PUT without the identifier', null, false],
        ['PUT with an empty identifier', '', false],
        ['PUT with spaces', 'one', false],
        ['PUT with spaces', '  ', false],
        ['only active', '  ', false],
        ['only active', null, true, 'home.test'],
        ['PUT without the identifier', null, true, 'home.test'],
        ['PUT with an empty identifier', '', true, 'home.test'],
        ['PUT with spaces', '  ', true, 'home.test'],
        ['PUT without the identifier', 'one', false, 'home.test'],
      ] as [string, string | null, boolean, string?][]) {
        it(`it ${same ? 'keeps its account' : 'gets a new account'} (${how}, had ${had === null ? 'none' : JSON.stringify(had)}${at === 'home.test' ? ', domain not verified' : ''})`, async () => {
          const email = unique(at)
          const { id, account: old } = await provision(acme, email, had === null ? {} : { externalId: had })
          await changed(acme, id, { active: false })
          await steps[how]!(id, email)
          const now = (await behind(id))!
          assert.equal(now === old, same)
          assert.deepEqual([await isMember(acme, now), await isMember(acme, old)], [true, same])
          assert.deepEqual(await link(email), at === 'home.test' ? null : { account: now, org: acme.orgId })
          // The next return is decided by the same rule, and can be taken back.
          const [entry] = await h.admin`SELECT person_ref FROM scim_resources WHERE id = ${id}`
          await changed(acme, id, { active: false })
          await changed(acme, id, { active: true })
          const again = (await behind(id))!
          assert.equal(again === now, entry!.person_ref !== null || at === 'home.test')
          assert.equal((await remove(acme, id)).status, 204)
          assert.equal(await isMember(acme, again), false)
        })
      }

      it('it keeps its account when its first identifier came while it was active', async () => {
        const { id, account: who } = await provision(acme, unique('acme.test'))
        await changed(acme, id, { externalId: 'one' })
        await changed(acme, id, { active: false })
        await changed(acme, id, { active: true })
        assert.equal(await behind(id), who)
      })

      for (const [from, to, same] of [['acme.test', 'home.test', true], ['home.test', 'acme.test', false]] as const) {
        it(`it ${same ? 'keeps its account' : 'gets a new account'} when it never had an identifier and moves from ${from} to ${to}`, async () => {
          const { id, account: old } = await provision(acme, unique(from))
          await changed(acme, id, { active: false })
          await changed(acme, id, { active: true, userName: unique(to) })
          assert.equal(await behind(id) === old, same)
        })
      }

      for (const [where, at] of [['the domain is verified', 'acme.test'],
        ['the account is also in another organization', 'home.test'], ['neither', 'home.test']] as const) {
        for (const had of where === 'neither' ? [null] : [null, 'one']) {
          it(`leaves nothing of the earlier account here, or all of it (${where}, had ${had ?? 'none'})`, async () => {
            const person = await github(unique(at))
            for (const t of where.startsWith('the account') ? [acme, other] : [acme]) await join(t, person.id)
            const { id, account: who } = await provision(acme, person.email, had ? { externalId: had } : {})
            assert.equal(who, person.id)
            const colleague = await github()
            await join(acme, colleague.id)
            const client = `test-${randomUUID()}`
            await h.admin`INSERT INTO mcp_clients (client_id, client_name, redirect_uris) VALUES (${client}, 'Test', ARRAY['https://x.test'])`
            const token = async (t: Tenant, kind: string, user: string | null) => {
              const text = `afc_${randomBytes(24).toString('base64url')}`
              const mcp = kind === 'mcp'
              await h.admin`INSERT INTO engine_tokens
                  (org_id, name, token_hash, prefix, kind, user_id, scopes, expires_at, mcp_client_id, mcp_resource)
                VALUES (${t.orgId}, 'Test', ${createHash('sha256').update(text, 'utf8').digest()}, 'afc_x', ${kind}, ${user}, '{}',
                  ${new Date(h.clock.now().getTime() + 86_400_000)}, ${mcp ? client : null}, ${mcp ? 'https://x.test' : null})`
              return text
            }
            const terminal = await token(acme, 'cli', who)
            await token(acme, 'mcp', who)
            await token(acme, 'engine', null)
            const theirs = await token(acme, 'cli', colleague.id)
            const elsewhere = await token(other, 'cli', who)
            assert.ok(await identify(h.pool, h.clock, terminal))
            await changed(acme, id, { active: false })
            assert.equal(await identify(h.pool, h.clock, terminal), null)

            // Back in some other way before the entry is used again.
            await join(acme, who)
            const session = await issueSession(h.pool, h.clock, { userId: who, orgId: acme.orgId, method: 'github' })
            await (had ? put(id, person.email) : changed(acme, id, { active: true, displayName: 'New Name' }))
            const stays = where === 'neither'
            assert.equal(await behind(id) === who, stays)
            assert.equal(await isMember(acme, who), stays)
            assert.equal(await resolveSession(h.pool, h.clock, session.token) !== null, stays)
            const later = await issueSession(h.pool, h.clock, { userId: who, orgId: acme.orgId, method: 'github' })
            assert.equal((await resolveSession(h.pool, h.clock, later.token))!.role, stays ? 'member' : null)
            assert.equal(await identify(h.pool, h.clock, terminal) !== null, stays)
            assert.equal(await authenticateEngine(h.pool, h.clock, terminal) !== null, stays)
            const live = await h.admin<{ kind: string; user_id: string | null }[]>`SELECT kind, user_id FROM engine_tokens
              WHERE org_id = ${acme.orgId} AND revoked_at IS NULL ORDER BY kind, user_id = ${who}`
            assert.deepEqual(live.map((t) => [t.kind, t.user_id]), [
              ['cli', colleague.id], ...(stays ? [['cli', who]] : []), ['engine', null], ...(stays ? [['mcp', who]] : [])])
            assert.ok(await identify(h.pool, h.clock, theirs))
            if (where.startsWith('the account')) assert.ok(await identify(h.pool, h.clock, elsewhere))
            const detail = await lastDetail(acme, 'scim.user.activated')
            assert.equal(detail!.earlierAccountLeft, stays ? undefined
              : had ? 'the entry came back without its externalId' : 'the entry never had an externalId')
            // Letting the earlier account in again does not bring its terminal back.
            if (!stays) {
              await join(acme, who)
              assert.equal(await identify(h.pool, h.clock, terminal), null)
              assert.equal(await authenticateEngine(h.pool, h.clock, terminal), null)
            }
            await h.admin`DELETE FROM mcp_clients WHERE client_id = ${client}`
          })
        }
      }

      it('says in the audit log why the earlier account was left, and nothing when it was not', async () => {
        for (const [had, extra, why] of [
          ['one', {}, 'the entry came back without its externalId'],
          ['one', { externalId: 'two' }, 'the entry came back with another externalId'],
          [null, { externalId: 'two' }, 'the entry had no externalId before'],
          [null, {}, 'the entry never had an externalId'],
          ['one', { externalId: 'one' }, undefined],
        ] as const) {
          const email = unique('acme.test')
          const own = (ref: string) => ({ externalId: `${ref}-${email}` })
          const { id } = await provision(acme, email, had ? own(had) : {})
          await changed(acme, id, { active: false })
          assert.equal((await put(id, email, 'externalId' in extra ? own(extra.externalId) : {})).status, 200)
          assert.deepEqual(await lastDetail(acme, 'scim.user.activated'), why
            ? { userName: email, active: true, account: 'new', earlierAccountLeft: why }
            : { userName: email, active: true, account: 'changed' })
          const [entry] = await h.admin`SELECT target_id FROM audit_entries
            WHERE org_id = ${acme.orgId} AND action = 'scim.user.activated' ORDER BY seq DESC LIMIT 1`
          assert.equal(entry!.target_id, id)
        }
      })

      it('reads an empty identifier that was stored before as none', async () => {
        for (const stored of ['', ' ']) {
          const { id, account: old } = await provision(acme, unique('home.test'))
          await h.admin`UPDATE scim_resources SET external_id = ${stored} WHERE id = ${id}`
          const [entry] = await h.admin`SELECT person_ref FROM scim_resources WHERE id = ${id}`
          assert.equal(entry!.person_ref, null)
          await changed(acme, id, { active: false })
          await changed(acme, id, { active: true })
          assert.equal(await behind(id), old)
          const email = unique('acme.test')
          const next = await provision(acme, email)
          await h.admin`UPDATE scim_resources SET external_id = ${stored} WHERE id = ${next.id}`
          await remove(acme, next.id)
          assert.notEqual((await provision(acme, email, { externalId: stored })).account, next.account)
        }
      })

      it('takes several people whose provider sends an empty identifier', async () => {
        for (const _ of [1, 2]) await provision(acme, unique('acme.test'), { externalId: '' })
      })
    })

    it('is refused while a deactivated entry still has it', async () => {
      const email = unique('home.test')
      const { id } = await provision(acme, email)
      await changed(acme, id, { active: false })
      const second = await provision(acme, unique('home.test'))
      for (const answer of [await create(acme, email), await change(acme, second.id, { userName: email })]) {
        assert.equal(answer.status, 409)
        assert.equal(((await answer.json()) as { scimType: string }).scimType, 'uniqueness')
      }
    })

    it('leaves one account per entry in the database too', async () => {
      const { account: who } = await provision(acme, unique('acme.test'))
      await assert.rejects(h.admin`
        INSERT INTO scim_resources (org_id, user_id, user_name) VALUES (${acme.orgId}, ${who}, ${unique('acme.test')})`,
      /scim_resources_account_key/)
    })

    it('makes one account when two requests create the same person at once', async () => {
      const email = unique('acme.test')
      const answers = await Promise.all([create(acme, email), create(acme, email)])
      assert.deepEqual(answers.map((a) => a.status).sort(), [201, 409])
      const [n] = await h.admin`SELECT count(*)::int AS n FROM users WHERE email = ${email}`
      assert.equal(n!.n, 1)
    })
  })

  describe('removing somebody', () => {
    it('removes a member while there is one owner', async () => {
      const boss = await github()
      await join(acme, boss.id, 'owner')
      const { id, account: who } = await provision(acme, unique('acme.test'))
      assert.equal((await remove(acme, id)).status, 204)
      assert.deepEqual([await isMember(acme, boss.id), await isMember(acme, who)], [true, false])
    })

    for (const how of ['deactivate', 'deactivate again', 'DELETE'] as const) {
      it(`removes whoever is here under the address of an entry without an account (${how})`, async () => {
        const person = await github()
        await join(acme, person.id)
        const { id } = await provision(acme, person.email)
        await h.admin`UPDATE scim_resources SET user_id = NULL, active = ${how !== 'deactivate again'} WHERE id = ${id}`
        if (how === 'DELETE') assert.equal((await remove(acme, id)).status, 204)
        else await changed(acme, id, { active: false })
        assert.equal(await isMember(acme, person.id), false)
      })
    }

    for (const how of ['deactivate', 'DELETE'] as const) {
      it(`says so when the account is shared with another entry, until that one is removed (${how})`, async () => {
        const kept = await provision(acme, unique('home.test'))
        const own = await provision(acme, unique('home.test'))
        // As migration 0058 leaves two entries on one account.
        await h.admin`UPDATE scim_resources SET user_id = NULL, shared_user_id = ${kept.account} WHERE id = ${own.id}`
        const stop = () => how === 'DELETE' ? remove(acme, own.id) : change(acme, own.id, { active: false })
        const answer = await stop()
        assert.equal(answer.status, 403)
        assert.match(await answer.text(), /shared an account with/)
        assert.equal(await isMember(acme, kept.account), true)
        const [still] = await h.admin`SELECT active FROM scim_resources WHERE id = ${own.id}`
        assert.equal(still!.active, true)

        await changed(acme, kept.id, { active: false })
        assert.equal((await stop()).status, how === 'DELETE' ? 204 : 200)
        await changed(acme, kept.id, { active: true })
        assert.equal(await isMember(acme, kept.account), true)
      })
    }

    it('removes an account it once shared when no entry has it any more', async () => {
      const kept = await provision(acme, unique('home.test'))
      const own = await provision(acme, unique('home.test'))
      await h.admin`UPDATE scim_resources SET shared_user_id = ${kept.account} WHERE id = ${own.id}`
      await h.admin`DELETE FROM scim_resources WHERE id = ${kept.id}`
      await changed(acme, own.id, { active: false })
      assert.deepEqual([await isMember(acme, kept.account), await isMember(acme, own.account)], [false, false])
    })

    it('removes them under the old address and the new one when both come in one request', async () => {
      const before = unique('home.test')
      const { id, account: who } = await provision(acme, before)
      const second = await github(before)
      await join(acme, second.id)
      const colleague = await provision(acme, unique('home.test'))
      await h.admin`UPDATE users SET email = ${before} WHERE id = ${colleague.account}`
      await changed(acme, id, { active: false, userName: unique('home.test') })
      assert.deepEqual([await isMember(acme, who), await isMember(acme, second.id)], [false, false])
      assert.equal(await isMember(acme, colleague.account), true, 'another entry has that account')
    })

    for (const how of ['deactivate', 'DELETE', 'renamed twice', 'deactivate twice'] as const) {
      it(`removes their other account when they were renamed before (${how})`, async () => {
        const before = unique('home.test')
        const { id, account: who } = await provision(acme, before, { externalId: 'one' })
        const second = await github(before)
        await join(acme, second.id)
        await changed(acme, id, { userName: unique('home.test') })
        if (how === 'renamed twice') await changed(acme, id, { userName: unique('home.test') })
        if (how === 'DELETE') assert.equal((await remove(acme, id)).status, 204)
        else await changed(acme, id, { active: false })
        assert.deepEqual([await isMember(acme, who), await isMember(acme, second.id)], [false, false])
        if (how !== 'deactivate twice') return
        await changed(acme, id, { active: true })
        assert.deepEqual([await isMember(acme, who), await isMember(acme, second.id)], [true, false])
        // An administrator lets the other account in for a reason of their own.
        await join(acme, second.id)
        await changed(acme, id, { active: false })
        assert.deepEqual([await isMember(acme, who), await isMember(acme, second.id)], [false, true])
      })
    }

    it('keeps the note when the removal was refused', async () => {
      const before = unique('home.test')
      const boss = await github(before)
      await join(acme, boss.id, 'owner')
      const { id } = await provision(acme, before)
      const second = await github(before)
      await join(acme, second.id)
      await changed(acme, id, { userName: unique('home.test') })
      assert.equal((await change(acme, id, { active: false })).status, 403)
      await join(acme, (await github()).id, 'owner')
      await changed(acme, id, { active: false })
      assert.equal(await isMember(acme, second.id), false)
    })

    it('tells a renamed person and the next one with their old address apart, whoever leaves first', async () => {
      for (const first of ['the renamed one', 'the next one']) {
        const email = unique('home.test')
        const old = await provision(acme, email)
        const second = await github(email)
        await join(acme, second.id)
        await changed(acme, old.id, { userName: unique('home.test') })
        const next = await provision(acme, email)
        assert.ok(![old.account, second.id].includes(next.account))
        await changed(acme, first === 'the next one' ? next.id : old.id, { active: false })
        const stay = first === 'the next one'
        assert.deepEqual([await isMember(acme, old.account), await isMember(acme, second.id), await isMember(acme, next.account)],
          [stay, stay, !stay], first)
      }
    })

    for (const how of ['DELETE', 'deactivate'] as const) {
      it(`${how === 'DELETE' ? 'ends' : 'only stops'} the terminals they signed in here (${how})`, async () => {
        const { id, account: who } = await provision(acme, unique('home.test'), { externalId: 'one' })
        await join(other, who)
        const terminal = async (t: Tenant, user: string) => {
          const text = `afc_${randomBytes(24).toString('base64url')}`
          await h.admin`INSERT INTO engine_tokens (org_id, name, token_hash, prefix, kind, user_id, scopes) VALUES
            (${t.orgId}, 'Test', ${createHash('sha256').update(text, 'utf8').digest()}, 'afc_x', 'cli', ${user}, '{}')`
          return async () => [await identify(h.pool, h.clock, text) !== null, await authenticateEngine(h.pool, h.clock, text) !== null]
        }
        const colleague = await provision(acme, unique('home.test'))
        const [here, elsewhere, theirs] = [await terminal(acme, who), await terminal(other, who), await terminal(acme, colleague.account)]
        assert.deepEqual(await here(), [true, true])
        if (how === 'DELETE') assert.equal((await remove(acme, id)).status, 204)
        else await changed(acme, id, { active: false })
        assert.deepEqual(await here(), [false, false])
        await join(acme, who)
        assert.deepEqual(await here(), how === 'DELETE' ? [false, false] : [true, true])
        assert.deepEqual([await elsewhere(), await theirs()], [[true, true], [true, true]])
      })
    }

    it('notes nobody who had an entry of their own at the rename', async () => {
      const email = unique('home.test')
      const colleague = await provision(acme, email)
      await changed(acme, colleague.id, { userName: unique('home.test') })
      const { id } = await provision(acme, email)
      await changed(acme, id, { userName: unique('home.test') })
      await remove(acme, colleague.id)
      await join(acme, colleague.account)
      await changed(acme, id, { active: false })
      assert.equal(await isMember(acme, colleague.account), true)
    })

    it('leaves out an account that has an entry of its own by then', async () => {
      const before = unique('home.test')
      const { id } = await provision(acme, before)
      const second = await github(before)
      await join(acme, second.id)
      await changed(acme, id, { userName: unique('home.test') })
      await h.admin`INSERT INTO scim_resources (org_id, user_id, user_name) VALUES (${acme.orgId}, ${second.id}, ${before})`
      await changed(acme, id, { active: false })
      assert.equal(await isMember(acme, second.id), true)
    })

    it('leaves somebody new alone when the entry of the person who left is renamed later', async () => {
      const email = unique('home.test')
      const { id } = await provision(acme, email)
      await changed(acme, id, { active: false })
      const next = await github(email)
      await join(acme, next.id)
      await changed(acme, id, { active: false, userName: unique('home.test') })
      assert.equal(await isMember(acme, next.id), true)
    })

    it('removes everybody under the address when an entry is created inactive', async () => {
      const email = unique('home.test')
      const people = [await github(email), await github(email)]
      for (const p of people) await join(acme, p.id)
      assert.equal((await create(acme, email, { active: false })).status, 201)
      assert.deepEqual([await isMember(acme, people[0]!.id), await isMember(acme, people[1]!.id)], [false, false])
    })

    it('also removes the account they made by signing in under a new address', async () => {
      await domain(acme, 'acme.test')
      const { id, account: who } = await provision(acme, unique('acme.test'))
      await join(other, who)
      const next = unique('acme.test')
      await changed(acme, id, { userName: next })
      const second = await github(next)
      await join(acme, second.id)
      await changed(acme, id, { active: false })
      assert.deepEqual([await isMember(acme, who), await isMember(acme, second.id)], [false, false])
      assert.equal(await isMember(other, who), true)
    })

    for (const how of ['DELETE', 'deactivate'] as const) {
      it(`keeps the only owner and says so (${how})`, async () => {
        const boss = await github()
        await join(acme, boss.id, 'owner')
        const { id } = await provision(acme, boss.email)
        const attempt = () => how === 'DELETE' ? remove(acme, id) : change(acme, id, { active: false })
        for (let i = 0; i < 2; i++) {
          const answer = await attempt()
          assert.equal(answer.status, 403)
          assert.match(await answer.text(), /only owner/)
        }
        const [left] = await h.admin`
          SELECT active, removal_refused_at IS NOT NULL AS refused FROM scim_resources WHERE id = ${id}`
        assert.deepEqual({ ...left }, { active: true, refused: true })
        assert.equal(await isMember(acme, boss.id), true)
        const said = await h.admin`SELECT detail FROM audit_entries
          WHERE org_id = ${acme.orgId} AND action = 'scim.user.removal_refused'`
        assert.equal(said.length, 1, 'once, however often the directory asks')
        assert.deepEqual(said[0]!.detail, { userName: boss.email, reason: 'only owner' })

        const next = await github()
        await join(acme, next.id, 'owner')
        assert.equal((await attempt()).status, how === 'DELETE' ? 204 : 200)
        assert.equal(await isMember(acme, boss.id), false)
        const after = await h.admin`SELECT 1 FROM scim_resources WHERE id = ${id} AND removal_refused_at IS NOT NULL`
        assert.equal(after.length, 0)
      })
    }

    it('forgets the refusal when the directory says the person stays', async () => {
      const boss = await github()
      await join(acme, boss.id, 'owner')
      const { id } = await provision(acme, boss.email)
      assert.equal((await remove(acme, id)).status, 403)
      const refused = async () =>
        (await h.admin`SELECT 1 FROM scim_resources WHERE id = ${id} AND removal_refused_at IS NOT NULL`).length
      await changed(acme, id, { displayName: 'New Name' })
      assert.equal(await refused(), 1, 'a change of name is not an answer')
      await changed(acme, id, { active: true })
      assert.equal(await refused(), 0)
    })

    it('leaves one owner when both are removed at the same moment', async () => {
      const [a, b] = [await github(), await github()]
      const first = await provision(acme, a.email)
      const second = await provision(acme, b.email)
      await h.admin`UPDATE members SET role = 'owner' WHERE org_id = ${acme.orgId}`
      const answers = await together(`SELECT 1 FROM members WHERE org_id = '${acme.orgId}' FOR UPDATE`, 2,
        () => Promise.all([remove(acme, first.id), remove(acme, second.id)]))
      assert.deepEqual(answers.map((r) => r.status).sort(), [204, 403])
      const [left] = await h.admin`SELECT count(*)::int AS n FROM members WHERE org_id = ${acme.orgId} AND role = 'owner'`
      assert.equal(left!.n, 1)
    })
  })

  describe('the database, whatever the code asks', () => {
    const write = (orgId: string | null, statement: ReturnType<typeof sql>, opts: { githubIds?: number[] } = {}) =>
      orgId
        ? h.pool.withTenant({ orgId }, (db) => db.execute(sql`${statement} RETURNING id`), opts)
        : h.pool.withoutTenant((db) => db.execute(sql`${statement} RETURNING id`), opts)

    it('lets GitHub sign-in write only the accounts GitHub just named', async () => {
      const [a, b] = [await github(), await github()]
      const [row] = await h.admin<{ github_id: string }[]>`SELECT github_id FROM users WHERE id = ${a.id}`
      const ids = [Number(row!.github_id)]
      const rename = (id: string) => sql`UPDATE users SET name = 'Changed' WHERE id = ${id}`
      assert.equal((await write(null, rename(a.id), { githubIds: ids })).length, 1)
      assert.equal((await write(null, rename(b.id), { githubIds: ids })).length, 0)
      assert.equal((await write(null, rename(a.id))).length, 0)
      await join(acme, b.id)
      assert.equal((await write(acme.orgId, rename(b.id))).length, 0, 'membership is not permission')
      assert.equal((await account(b.id)).name, 'Test Person')
    })

    it('records an entry that the version before writes, without help from it', async () => {
      const row = async (id: string) => {
        const [r] = await h.admin`SELECT r.person_ref AS entry, a.person_ref AS account FROM scim_resources r
          LEFT JOIN scim_accounts a ON a.org_id = r.org_id AND a.user_id = r.user_id WHERE r.id = ${id}`
        return [r!.entry, r!.account]
      }
      // The columns the version before 0058 names, and no others.
      const old = (statement: ReturnType<typeof sql>) => h.pool.withTenant({ orgId: acme.orgId }, (db) => db.execute(statement))
      const { account: who, id: made } = await provision(acme, unique('acme.test'))
      await remove(acme, made)
      const id = randomUUID()
      await old(sql`INSERT INTO scim_resources (id, org_id, user_id, external_id, user_name, active)
        VALUES (${id}, ${acme.orgId}, ${who}, 'one', ${unique('acme.test')}, true)`)
      assert.deepEqual(await row(id), ['one', 'one'])
      await old(sql`UPDATE scim_resources SET external_id = 'two' WHERE id = ${id}`)
      assert.deepEqual(await row(id), ['two', 'two'])
      await old(sql`UPDATE scim_resources SET external_id = NULL, active = false WHERE id = ${id}`)
      assert.deepEqual(await row(id), ['two', 'two'], 'an identifier left out is not a new one')
      // For somebody else, perhaps: this version decides when the entry is active.
      await old(sql`UPDATE scim_resources SET external_id = 'three' WHERE id = ${id}`)
      assert.deepEqual(await row(id), ['two', 'two'])
      await changed(acme, id, { active: true })
      assert.notEqual(await behind(id), who)
    })

    it('keeps only ids of an account, and nothing once it or the organization is closed', async () => {
      const columns = await h.admin`SELECT column_name FROM information_schema.columns
        WHERE table_name = 'scim_accounts' ORDER BY 1`
      assert.deepEqual(columns.map((c) => c.column_name), ['org_id', 'person_ref', 'user_id'])
      const person = await github()
      for (const t of [acme, other]) await join(t, person.id)
      const entries = [await provision(acme, person.email, { externalId: 'a' }), await provision(other, person.email)]
      const noted = await provision(acme, unique('home.test'))
      await h.admin`UPDATE scim_resources SET shared_user_id = ${person.id}, earlier_accounts = ARRAY[${person.id}::uuid]
        WHERE id = ${noted.id}`
      const count = async () => (await h.admin`SELECT
        (SELECT count(*)::int FROM scim_accounts WHERE user_id = ${person.id}) AS rows,
        (SELECT count(*)::int FROM scim_resources WHERE user_id = ${person.id} OR shared_user_id = ${person.id}
          OR ${person.id}::uuid = ANY(earlier_accounts)) AS entries`)[0]
      assert.deepEqual({ ...await count() }, { rows: 2, entries: 3 })
      // As closing an account writes it, for the person themselves.
      await h.pool.withTenant({ orgId: acme.orgId, userId: person.id }, (db) => db.execute(sql`
        UPDATE users SET github_id = NULL, github_login = NULL, name = NULL, email = ${`closed+${person.id}@invalid`},
          closed_at = now() WHERE id = ${person.id}`))
      assert.deepEqual({ ...await count() }, { rows: 0, entries: 0 })
      // The directory still has them, and does not write on the closed account.
      await changed(acme, entries[0]!.id, { displayName: 'New Name' })
      assert.notEqual(await behind(entries[0]!.id), person.id)
      const [closed] = await h.admin`SELECT name FROM users WHERE id = ${person.id}`
      assert.equal(closed!.name, null)
      assert.deepEqual({ ...await count() }, { rows: 0, entries: 0 })

      await h.admin`DELETE FROM audit_entries WHERE org_id = ${acme.orgId}`
      await h.admin`DELETE FROM organizations WHERE id = ${acme.orgId}`
      const [left] = await h.admin`SELECT count(*)::int AS n FROM scim_accounts WHERE org_id = ${acme.orgId}`
      assert.equal(left!.n, 0)
    })

    it('lets nobody write which accounts a directory has stood for', async () => {
      const { account: who } = await provision(acme, unique('acme.test'), { externalId: 'one' })
      const seen = (t: Tenant) => h.pool.withTenant({ orgId: t.orgId }, async (db) =>
        [...await db.execute(sql`SELECT person_ref FROM scim_accounts WHERE user_id = ${who}`)].map((r) => ({ ...r })))
      assert.deepEqual([await seen(acme), await seen(other)], [[{ person_ref: 'one' }], []])
      for (const write of [sql`UPDATE scim_accounts SET person_ref = NULL`, sql`DELETE FROM scim_accounts`,
        sql`INSERT INTO scim_accounts (org_id, user_id) VALUES (${acme.orgId}, ${who})`]) {
        await assert.rejects(h.pool.withTenant({ orgId: acme.orgId }, (db) => db.execute(write)),
          (err: Error) => /permission denied for table scim_accounts/.test(`${err.message} ${(err.cause as Error)?.message}`))
      }
    })

    it('lets an organization write only an account it made that is nowhere else', async () => {
      await domain(acme, 'acme.test')
      const { account: who } = await provision(acme, unique('acme.test'))
      const rename = sql`UPDATE users SET name = 'Changed' WHERE id = ${who}`
      assert.equal((await write(other.orgId, rename)).length, 0)
      assert.equal((await write(null, rename)).length, 0)
      assert.equal((await write(acme.orgId, rename)).length, 1)
      await join(other, who)
      assert.equal((await write(acme.orgId, rename)).length, 0)
      assert.equal((await write(other.orgId, rename)).length, 0)
    })

    it('holds an address to verified domains and an origin to what it was', async () => {
      await domain(acme, 'acme.test')
      const { account: who } = await provision(acme, unique('acme.test'))
      const refused = (statement: ReturnType<typeof sql>, why: RegExp) =>
        assert.rejects(write(acme.orgId, statement), (e: Error) => why.test(String((e as { cause?: Error }).cause ?? e)))
      // The address stays and the rest of the statement goes on, which is what the
      // version before 0058 needs: it does not ask about the domains.
      const kept = async (id: string, to: string) => {
        const { email } = await account(id)
        await write(acme.orgId, sql`UPDATE users SET email = ${to}, name = 'Changed' WHERE id = ${id}`)
        assert.deepEqual({ ...await account(id) }, { email, name: 'Changed' })
      }
      await kept(who, unique('home.test'))
      await refused(sql`UPDATE users SET identity_source = 'sso' WHERE id = ${who}`, /came from/)
      await refused(sql`UPDATE users SET provisioned_by = NULL WHERE id = ${who}`, /came from/)
      const loose = await provision(acme, unique('home.test'))
      await kept(loose.account, unique('acme.test'))
    })

    it('records who made an account from the transaction and not from the statement', async () => {
      const id = randomUUID()
      made.push(id)
      await h.pool.withTenant({ orgId: acme.orgId }, (db) => db.execute(sql`
        INSERT INTO users (id, email, identity_source, provisioned_by)
        VALUES (${id}, ${unique('acme.test')}, 'scim', ${other.orgId}::uuid)`))
      const [row] = await h.admin`SELECT provisioned_by FROM users WHERE id = ${id}`
      assert.equal(row!.provisioned_by, acme.orgId)
    })
  })
})
