import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import { hashToken, issueSession, resolveSession } from '../src/auth/session.ts'
import { setSignInPolicy } from '../src/extensions.ts'
import {
  available, callProcedure, dropOrg, seedOrg, signInAs, startApi,
  type ApiHarness, type Org, type SignedIn,
} from './harness.ts'

interface Browser {
  cookie: string
  csrfToken: string
}

interface View {
  signedIn: boolean
  orgId: string | null
  csrfToken: string
  organizations: { id: string; name: string; slug: string; role: string; current: boolean }[]
}

describe('opening an organization', { skip: await available() ? false : 'no Postgres' }, () => {
  let h: ApiHarness
  let home: Org
  let team: Org
  let owner: SignedIn
  let person: SignedIn
  const orgs = new Set<string>()
  const users = new Set<string>()

  before(async () => {
    h = await startApi({ selfServeSignup: true })
  })
  after(async () => {
    await h.close()
  })
  beforeEach(async () => {
    h.clock.advance(60_000)
    home = await seedOrg(h.admin, 'test-home')
    team = await seedOrg(h.admin, 'test-team')
    orgs.add(home.orgId)
    orgs.add(team.orgId)
    owner = await signInAs(h, team, 'owner')
    person = await signInAs(h, home, 'owner', 'test-person')
    users.add(owner.userId)
    users.add(person.userId)
  })
  afterEach(async () => {
    setSignInPolicy(null)
    for (const id of orgs) await dropOrg(h.admin, id)
    for (const id of users) await h.admin`DELETE FROM users WHERE id = ${id}`
    orgs.clear()
    users.clear()
  })

  async function view(cookie: string): Promise<View> {
    const res = await h.fetch('/auth/session', { headers: { cookie } })
    assert.equal(res.status, 200)
    return await res.json() as View
  }

  function cookieOf(response: Response): string {
    const cookie = response.headers.get('set-cookie')?.split(';')[0]
    assert.ok(cookie?.startsWith('af_session='))
    return cookie!
  }

  function move(as: Browser, orgId = team.orgId) {
    return h.fetch('/auth/organization', {
      method: 'POST',
      headers: { cookie: as.cookie, 'x-antifailure-csrf': as.csrfToken, 'content-type': 'application/json' },
      body: JSON.stringify({ orgId }),
    })
  }

  async function join(as: Browser) {
    const { body } = await callProcedure(h, owner, 'invitations.create', 'mutation', {
      email: `test-${randomUUID()}@example.test`, role: 'viewer',
    })
    const link = (body as { result: { data: { link: string } } }).result.data.link
    const token = new URL(link).searchParams.get('token')
    assert.ok(token)
    return h.fetch('/auth/invitation/accept', {
      method: 'POST',
      headers: { cookie: as.cookie, 'x-antifailure-csrf': as.csrfToken, 'content-type': 'application/json' },
      body: JSON.stringify({ token }),
    })
  }

  async function addMember() {
    await h.admin`INSERT INTO members (org_id, user_id, role, source)
      VALUES (${team.orgId}, ${person.userId}, 'member', 'manual')`
  }

  async function rotated(previous: Browser, response: Response, orgId: string) {
    assert.equal(response.status, 200, await response.clone().text())
    const cookie = cookieOf(response)
    assert.notEqual(cookie, previous.cookie)
    const old = await h.admin`SELECT id FROM sessions
      WHERE token_hash = ${hashToken(previous.cookie.split('=')[1]!)}`
    assert.equal(old.length, 0)
    assert.equal((await view(previous.cookie)).signedIn, false)
    const next = await view(cookie)
    assert.equal(next.orgId, orgId)
    assert.notEqual(next.csrfToken, previous.csrfToken)
    assert.equal((await response.json() as View).csrfToken, next.csrfToken)
    assert.deepEqual(next.organizations.filter((o) => o.current).map((o) => o.id), [orgId])
    return { cookie, csrfToken: next.csrfToken }
  }

  it('joins from a personal account, chooses after signing in again and switches both ways', async () => {
    const login = `test-${randomUUID().slice(0, 8)}`
    const id = 800_000_000 + Math.floor(Math.random() * 1_000_000_000)
    h.github.addUser({ login, id, name: login, email: `${login}@example.test` })
    const path = '/runs?run=123&file=a%2Fb'
    async function signIn() {
      h.clock.advance(60_000)
      const start = await h.fetch(`/auth/github?redirect_to=${encodeURIComponent(path)}`)
      const state = new URL(start.headers.get('location')!).searchParams.get('state')
      const code = h.github.approve(login)
      const callback = await h.fetch(`/auth/github/callback?code=${code}&state=${state}`)
      assert.equal(callback.headers.get('location'), 'http://app.test' + path)
      const cookie = cookieOf(callback)
      return { cookie, ...await view(cookie) }
    }
    setSignInPolicy(async () => { throw new Error('test sign-in policy failure') })
    const first = await signIn()
    setSignInPolicy(null)
    assert.ok(first.orgId)
    orgs.add(first.orgId)
    const original = await resolveSession(h.pool, h.clock, first.cookie.split('=')[1]!)
    assert.ok(original)
    users.add(original.userId)
    const other = await signIn()
    const accepted = await join(first)
    assert.equal((await accepted.clone().json() as { opened: boolean }).opened, true)
    const joined = await rotated(first, accepted, team.orgId)
    const opened = await resolveSession(h.pool, h.clock, joined.cookie.split('=')[1]!)
    assert.equal(opened?.expiresAt.getTime(), original.expiresAt.getTime())
    assert.equal(opened?.method, 'github')
    assert.equal((await view(other.cookie)).orgId, first.orgId)
    const next = await signIn()
    assert.equal(next.orgId, null)
    assert.equal(next.organizations.length, 2)
    assert.ok(next.organizations.every((o) => !o.current))
    assert.deepEqual(next.organizations.find((o) => o.id === team.orgId), {
      id: team.orgId, slug: team.slug, name: 'test-team', role: 'viewer', current: false,
    })
    const unscoped = await resolveSession(h.pool, h.clock, next.cookie.split('=')[1]!)
    assert.ok(unscoped)
    const chosen = await rotated(next, await move(next), team.orgId)
    h.clock.advance(5000)
    const back = await rotated(chosen, await move(chosen, first.orgId), first.orgId)
    const again = await rotated(back, await move(back), team.orgId)
    const live = await resolveSession(h.pool, h.clock, again.cookie.split('=')[1]!)
    assert.equal(live?.expiresAt.getTime(), unscoped.expiresAt.getTime())
    const audit = await h.admin`SELECT action FROM audit_entries WHERE org_id = ${team.orgId}
      AND actor_user_id = ${original.userId} AND action = 'organization.opened'`
    assert.equal(audit.length, 3)
  })

  it('does not reveal foreign organizations or lose good rows to a damaged name', async () => {
    assert.deepEqual((await view(person.cookie)).organizations.map((o) => o.id), [home.orgId])
    const foreign = await move(person)
    const absent = await move(person, randomUUID())
    assert.equal(foreign.status, 404)
    assert.equal(absent.status, 404)
    assert.equal((await foreign.json() as { error: string }).error, (await absent.json() as { error: string }).error)
    await addMember()
    await h.admin`UPDATE organizations SET name = ' ' WHERE id = ${team.orgId}`
    assert.deepEqual((await view(person.cookie)).organizations.map((o) => o.id), [home.orgId])
  })

  for (const method of ['sso', 'recovery', 'github'] as const) {
    it(`a ${method} session ${method === 'github' ? 'sees both organizations' : 'is not told where else the person belongs'}`, async () => {
      await addMember()
      const session = await issueSession(h.pool, h.clock, { userId: person.userId, orgId: home.orgId, method })
      const seen = (await view(`af_session=${session.token}`)).organizations.map((o) => o.id).sort()
      assert.deepEqual(seen, method === 'github' ? [home.orgId, team.orgId].sort() : [home.orgId])
    })
  }

  it('consumes a cookie only once under concurrent switches', async () => {
    await addMember()
    const results = await Promise.all([move(person), move(person, home.orgId)])
    assert.deepEqual(results.map((r) => r.status).sort(), [200, 401])
    const rows = await h.admin`SELECT id FROM sessions WHERE user_id = ${person.userId}`
    assert.equal(rows.length, 1)
    const cookie = cookieOf(results.find((r) => r.status === 200)!)
    assert.equal((await view(cookie)).signedIn, true)
    assert.equal((await view(person.cookie)).signedIn, false)
  })

  for (const ending of ['members.remove', 'sessions.revokeForPerson']) for (const first of ['end', 'switch']) {
    it(`${ending} wins with ${first} queued first on the membership`, async () => {
      await addMember()
      const [user] = await h.admin<{ github_login: string }[]>`
        SELECT github_login FROM users WHERE id = ${person.userId}`
      let switching!: Promise<Response>
      let removing!: ReturnType<typeof callProcedure>
      await h.admin.begin(async (tx) => {
        const [holder] = await tx<{ pid: number }[]>`
          SELECT pg_backend_pid() AS pid FROM members
          WHERE org_id = ${team.orgId} AND user_id = ${person.userId} FOR UPDATE`
        assert.ok(holder)
        // Wait for the actual lock queue, including a waiter blocked by the first waiter.
        async function queued(count: number) {
          const until = performance.now() + 8000
          while (performance.now() < until) {
            const waiting = await h.admin`
              WITH RECURSIVE behind(pid) AS (
                SELECT pid FROM pg_stat_activity WHERE ${holder!.pid}::int = ANY(pg_blocking_pids(pid))
                UNION
                SELECT a.pid FROM pg_stat_activity a JOIN behind b ON b.pid = ANY(pg_blocking_pids(a.pid))
              ) SELECT pid FROM behind`
            if (waiting.length === count) return
          }
          assert.fail(`Expected ${count} requests waiting for the membership`)
        }
        for (const step of [first, first === 'switch' ? 'end' : 'switch']) {
          if (step === 'switch') switching = move(person)
          else removing = callProcedure(h, owner, ending, 'mutation', { githubLogin: user!.github_login })
          await queued(step === first ? 1 : 2)
        }
      })
      const [changed, removed] = await Promise.all([switching, removing])
      assert.equal(removed.status, 200)
      if (first === 'end') {
        assert.equal(changed.status, ending === 'members.remove' ? 404 : 403)
        assert.equal((await view(person.cookie)).orgId, home.orgId)
      } else {
        assert.equal(changed.status, 200)
        assert.equal((await view(cookieOf(changed))).signedIn, false)
      }
      const active = await h.admin`SELECT id FROM sessions WHERE user_id = ${person.userId}
        AND org_id = ${team.orgId} AND revoked_at IS NULL`
      assert.equal(active.length, 0)
    })
  }

  async function signOutEverywhere() {
    const [user] = await h.admin<{ github_login: string }[]>`
      SELECT github_login FROM users WHERE id = ${person.userId}`
    const { status } = await callProcedure(h, owner, 'sessions.revokeForPerson', 'mutation', {
      githubLogin: user!.github_login,
    })
    assert.equal(status, 200)
  }

  it('does not let a session from before the sign-out back in, from any side', async () => {
    await addMember()
    // Into the team and out again. The time of the sign-in has to survive both.
    const inside = await rotated(person, await move(person), team.orgId)
    h.clock.advance(5000)
    const back = await rotated(inside, await move(inside, home.orgId), home.orgId)
    // Signed in at the same moment as the sign-out, which still counts as before.
    const loose = await issueSession(h.pool, h.clock, { userId: person.userId, orgId: null, method: 'github' })
    await signOutEverywhere()
    await h.admin`UPDATE sessions s SET created_at = m.sessions_revoked_at FROM members m
      WHERE m.org_id = ${team.orgId} AND m.user_id = s.user_id AND s.token_hash = ${hashToken(loose.token)}`
    // Changing organization afterwards must not make the sign-in look new.
    h.clock.advance(5000)
    const turned = await rotated(back, await move(back, home.orgId), home.orgId)
    for (const browser of [turned, { cookie: `af_session=${loose.token}`, csrfToken: loose.csrfToken }]) {
      const refused = await move(browser)
      assert.equal(refused.status, 403)
      assert.match(await refused.text(), /signed you out/)
      assert.equal(refused.headers.get('set-cookie'), null)
    }
    // The other organization did not sign them out.
    assert.equal((await view(turned.cookie)).orgId, home.orgId)
    // A fresh invitation to somebody who is still a member changes nothing.
    const accepted = await join(turned)
    assert.equal(accepted.headers.get('set-cookie'), null)
    assert.equal((await accepted.json() as { opened: boolean }).opened, false)

    h.clock.advance(1000)
    const again = await issueSession(h.pool, h.clock, { userId: person.userId, orgId: home.orgId, method: 'github' })
    const fresh = { cookie: `af_session=${again.token}`, csrfToken: again.csrfToken }
    await rotated(fresh, await move(fresh), team.orgId)
  })

  it('ends the session that had already switched', async () => {
    await addMember()
    const inside = await rotated(person, await move(person), team.orgId)
    await signOutEverywhere()
    assert.equal((await view(inside.cookie)).signedIn, false)
  })

  it('signs out one member and nobody else', async () => {
    await addMember()
    const other = await signInAs(h, home, 'owner', 'test-other')
    users.add(other.userId)
    await h.admin`INSERT INTO members (org_id, user_id, role, source)
      VALUES (${team.orgId}, ${other.userId}, 'member', 'manual')`
    await signOutEverywhere()
    await rotated(other, await move(other), team.orgId)
    const marked = await h.admin`SELECT org_id, user_id FROM members WHERE sessions_revoked_at IS NOT NULL
      AND user_id IN (${person.userId}, ${other.userId})`
    assert.deepEqual(marked.map((m) => [m.org_id, m.user_id]), [[team.orgId, person.userId]])
  })

  it('opens again after a removal and a new invitation, with the role of today', async () => {
    await addMember()
    await signOutEverywhere()
    await h.admin`DELETE FROM members WHERE org_id = ${team.orgId} AND user_id = ${person.userId}`
    const accepted = await join(person)
    const inside = await rotated(person, accepted, team.orgId)
    const out = await rotated(inside, await move(inside, home.orgId), home.orgId)
    await h.admin`UPDATE members SET role = 'admin' WHERE org_id = ${team.orgId} AND user_id = ${person.userId}`
    const next = await rotated(out, await move(out), team.orgId)
    assert.equal((await view(next.cookie)).organizations.find((o) => o.current)?.role, 'admin')
  })

  for (const method of ['github', 'email_link'] as const) {
    it(`keeps membership when company sign-in is required for ${method}`, async () => {
      const session = await issueSession(h.pool, h.clock, { userId: person.userId, orgId: home.orgId, method })
      const browser = { cookie: `af_session=${session.token}`, csrfToken: session.csrfToken }
      const attempts: string[] = []
      setSignInPolicy(async (attempt) => {
        attempts.push(attempt.method)
        return { orgId: null, note: 'sso_required' }
      })
      const accepted = await join(browser)
      assert.equal(accepted.status, 200)
      assert.equal(accepted.headers.get('set-cookie'), null)
      const result = await accepted.json() as { opened: boolean; message: string }
      assert.equal(result.opened, false)
      assert.match(result.message, /company sign-in/)
      const refused = await move(browser)
      assert.equal(refused.status, 403)
      assert.match(await refused.text(), /company sign-in/)
      assert.deepEqual(attempts, [method, method])
      const current = await view(browser.cookie)
      assert.equal(current.orgId, home.orgId)
      assert.ok(current.organizations.some((o) => o.id === team.orgId))
    })
  }

  for (const method of ['sso', 'recovery', undefined] as const) {
    it(`cannot leave a ${method ?? 'legacy'} session even through an invitation`, async () => {
      const session = await issueSession(h.pool, h.clock, { userId: person.userId, orgId: home.orgId, method })
      const browser = { cookie: `af_session=${session.token}`, csrfToken: session.csrfToken }
      const accepted = await join(browser)
      assert.equal(accepted.status, 200)
      assert.equal((await accepted.json() as { opened: boolean }).opened, false)
      assert.equal(accepted.headers.get('set-cookie'), null)
      const refused = await move(browser)
      assert.equal(refused.status, 403)
      assert.match(await refused.text(), /sign in again/i)
      assert.equal((await view(browser.cookie)).orgId, home.orgId)
    })
  }

  it('rate limits a burst before another rotation', async () => {
    for (let i = 0; i < 10; i++) assert.equal((await move(person)).status, 404)
    assert.equal((await move(person)).status, 429)
    h.clock.advance(2000)
    assert.equal((await move(person)).status, 404)
  })

  it('refuses a missing CSRF token and a policy failure', async () => {
    await addMember()
    assert.equal((await h.fetch('/auth/organization', { method: 'POST' })).status, 401)
    assert.equal((await move({ ...person, csrfToken: '' })).status, 403)
    setSignInPolicy(async () => { throw new Error('test policy failure') })
    const refused = await move(person)
    assert.equal(refused.status, 503)
    assert.equal(refused.headers.get('set-cookie'), null)
    assert.equal((await view(person.cookie)).orgId, home.orgId)
  })

  for (const event of ['revoked', 'expired', 'idle', 'suspended']) {
    it(`rechecks a session ${event} during the policy decision`, async () => {
      await addMember()
      setSignInPolicy(async ({ orgId }) => {
        const past = new Date(h.clock.now().getTime() - 1000).toISOString()
        const lastYear = new Date(h.clock.now().getTime() - 365 * 86_400_000).toISOString()
        if (event === 'revoked') await h.admin`UPDATE sessions SET revoked_at = now() WHERE user_id = ${person.userId}`
        if (event === 'expired') await h.admin`UPDATE sessions SET expires_at = ${past} WHERE user_id = ${person.userId}`
        if (event === 'idle') await h.admin`UPDATE sessions SET last_seen_at = ${lastYear} WHERE user_id = ${person.userId}`
        if (event === 'suspended') await h.admin`UPDATE users SET suspended_at = now() WHERE id = ${person.userId}`
        return { orgId }
      })
      assert.equal((await move(person)).status, 401)
      assert.equal((await move(person)).status, 401)
      assert.equal((await view(person.cookie)).signedIn, false)
    })
  }
})
