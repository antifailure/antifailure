// A GitHub delivery that fails is asked for again, and coming back late it does
// not undo anything that happened since.
//
// THE TABLE THIS FILE IS. Down the side, every way a delivery can fail to be
// handled. Across, what brings it back. GitHub itself is never the answer: the
// fake here behaves like the real one and sends nothing again by itself.
//
//   the handler throws                  asked for again on the next pass
//   the database is away                asked for again on the next pass
//   nobody is listening                 asked for again on the next pass
//   the process is killed in a handler  asked for again once the claim is stale
//   GitHub stopped waiting, we did not  nothing to bring back, and not asked for
//   it fails every time                 given up on, and counted
//
// What must still be true when one comes back late is in late-delivery.test.ts.

import { after, before, beforeEach, describe, test } from 'node:test'
import assert from 'node:assert/strict'
import { spawn, type ChildProcess } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import type { Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { serve } from '@hono/node-server'
import { sql } from 'drizzle-orm'
import { appUrl, available, dropOrg, startApi, type ApiHarness } from './harness.ts'
import { FakeHooks, type FakeAttempt, type FakePull } from './fakehooks.ts'
import type { Clock } from '../src/clock.ts'
import { InstallationTokens, type AppConfig } from '../src/github/app.ts'
import { RealRepositoryApi } from '../src/github/api.ts'
import { CLAIM_TAKEOVER_MS } from '../src/github/deliveries.ts'
import {
  ASKS_PER_INSTALLATION, ASK_AGAIN_AFTER_MS, DELIVERY_RETENTION_MS, PAGES_PER_PASS, RealAppHooks, decodeDeliveries, redeliverFrom,
  sweepFailedDeliveries, type AppHooks,
} from '../src/github/redeliver.ts'
import { unhandledDeliveries } from '../src/admin/health.ts'
import { createMetrics } from '../src/metrics.ts'

const MINUTE = 60 * 1000

describe('failed GitHub deliveries', {
  skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let h: ApiHarness
  let hub: FakeHooks
  let api: RealRepositoryApi
  let hooks: AppHooks
  let server: Server
  let here = ''
  let slug = ''
  let repository = ''
  let orgId = ''
  let installationId = 0
  let next = 0
  const orgs: string[] = []

  before(async () => {
    hub = new FakeHooks(() => h.clock.now())
    await hub.start()
    // The harness makes the clock, and needs these before it does.
    const clock: Clock = {
      now: () => h.clock.now(), monotonicMs: () => h.clock.monotonicMs(), sleep: (ms) => h.clock.sleep(ms),
    }
    const config: AppConfig = {
      appId: hub.appId, privateKey: hub.privateKey, webhookSecret: hub.secret, apiBase: hub.base,
    }
    api = new RealRepositoryApi({ tokens: new InstallationTokens(config, clock), apiBase: hub.base })
    hooks = new RealAppHooks(config, clock)
    h = await startApi({ githubWebhookSecret: hub.secret, githubApi: api })
    server = serve({ fetch: h.app.fetch, port: 0 }) as Server
    await new Promise<void>((resolve) => (server.listening ? resolve() : server.once('listening', resolve)))
    here = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  })

  beforeEach(async () => {
    await hub.settled()
    hub.log.length = 0
    hub.asked.length = 0
    hub.intercept = null
    hub.timeoutMs = 10_000
    hub.target = here
    await h.admin`DELETE FROM github_redeliveries`
    await h.admin`UPDATE github_redelivery_sweep SET leased_until = NULL, holder = NULL,
      read_through = NULL, cursor = NULL, reading_since = NULL, last_finished_at = NULL, last_error = NULL,
      asking = 'new', asks_from = ${h.clock.now()}`
    await h.admin`DELETE FROM github_deliveries`
    slug = `redeliver-${randomUUID().slice(0, 8)}`
    repository = `${slug}/app`
    installationId = 640_000_000 + Math.floor(Math.random() * 100_000_000)
    const [org] = await h.admin<{ id: string }[]>`
      INSERT INTO organizations (slug, name, github_login) VALUES (${slug}, 'redeliver', ${slug}) RETURNING id`
    orgId = org!.id
    orgs.push(orgId)
    await h.admin`INSERT INTO repositories (org_id, full_name, github_id) VALUES (${orgId}, ${repository}, ${installationId + 1})`
    await h.admin`INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
      VALUES (${orgId}, ${installationId}, ${slug}, 'Organization')`
    hub.installations.set(installationId, {
      login: slug, suspended: false,
      repos: [{ id: installationId + 1, full_name: repository, private: true, default_branch: 'main', archived: false }],
    })
  })

  after(async () => {
    await h.admin`DELETE FROM github_deliveries`
    await h.admin`DELETE FROM github_redeliveries`
    for (const id of orgs) await dropOrg(h.admin, id)
    server.closeAllConnections()
    await new Promise<void>((resolve) => server.close(() => resolve()))
    await hub.stop()
    await h.close()
  })

  const sha = () => randomUUID().replaceAll('-', '') + 'abcdef01'
  const sweep = async (extra: Partial<Parameters<typeof sweepFailedDeliveries>[0]> = {}) => {
    const out = await sweepFailedDeliveries({ asking: 'new', pool: h.pool, clock: h.clock, hooks, ...extra })
    await hub.settled()
    return out
  }

  function opened(extra: Partial<FakePull> = {}): FakePull {
    const pr: FakePull = {
      number: (next += 1), title: 'a change', state: 'open', merged: false, draft: false,
      sha: sha(), ref: 'feature', headRepository: repository, labels: [], ...extra,
    }
    hub.pulls.set(`${repository}#${pr.number}`, pr)
    return pr
  }
  const event = (action: string, pr: FakePull, extra: Record<string, unknown> = {}) =>
    hub.pullEvent(action, repository, installationId, pr.number, extra)
  /** An event that happens while nobody is listening. */
  async function missed(name: string, payload: Record<string, unknown>): Promise<FakeAttempt> {
    hub.target = 'http://127.0.0.1:9'
    const attempt = await hub.emit(name, payload)
    hub.target = here
    assert.equal(attempt.statusCode, 0)
    return attempt
  }
  async function heard(name: string, payload: Record<string, unknown>): Promise<FakeAttempt> {
    const attempt = await hub.emit(name, payload)
    assert.equal(attempt.statusCode, 200)
    return attempt
  }
  /** The next pass, a minute later, and the outcome it left in the ledger. */
  async function returns(attempt: FakeAttempt): Promise<string> {
    h.clock.advance(MINUTE + 1000)
    await sweep()
    const [row] = await h.admin<{ outcome: string }[]>`
      SELECT outcome FROM github_deliveries WHERE delivery_id = ${attempt.guid} AND handled_at IS NOT NULL`
    assert.ok(row, `the delivery did not come back: ${JSON.stringify(hub.attemptsOf(attempt.guid).map((a) => [a.statusCode, a.status]))}`)
    return row!.outcome
  }

  const kept = async (guid: string) =>
    (await h.admin<{ state: string; asks: number; reason: string | null; attempt_id: string }[]>`
      SELECT state, asks, reason, attempt_id FROM github_redeliveries WHERE delivery_id = ${guid}`)[0]!
  const health = () =>
    h.adminPool.withOperator({ adminUserId: randomUUID(), label: 'ops@antifailure.test' }, (db) =>
      unhandledDeliveries(db, h.clock.now()))
  const checkOf = (headSha: string) => hub.checks.filter((c) => c.head_sha === headSha).at(-1)

  // -------------------------------------------------------------------------
  // What brings each failure back
  // -------------------------------------------------------------------------

  const lookups = () => hub.requests.filter((r) => r === `GET /app/installations/${installationId}`).length

  test('an account with a new name at GitHub: its events are answered at once, however many, and health stays ok', async () => {
    hub.installations.get(installationId)!.createdAt = new Date(h.clock.now().getTime() - 30 * 24 * 60 * MINUTE)
    await h.admin`UPDATE organizations SET github_login = ${slug + '-before'} WHERE id = ${orgId}`
    await h.admin`UPDATE github_installations SET account_login = ${slug + '-before'} WHERE org_id = ${orgId}`
    await h.admin`UPDATE repositories SET full_name = ${slug + '-before/app'} WHERE org_id = ${orgId}`
    const before = lookups()
    for (let i = 0; i < 8; i += 1) {
      const attempt = await hub.emit('pull_request', event('opened', opened()))
      assert.equal(attempt.statusCode, 200, `failed, though no news about it is on its way: ${attempt.answer}`)
    }
    assert.equal(lookups() - before, 8)
    for (let i = 0; i < 10; i += 1) {
      h.clock.advance(MINUTE + 1000)
      await sweep()
      assert.equal((await health()).verdict, 'ok')
    }
    assert.equal(hub.asked.length, 0)
  })

  test('an account with a new name and a failed repository event: its pull requests do not fail with it', async () => {
    hub.installations.get(installationId)!.createdAt = new Date(h.clock.now().getTime() - 30 * 24 * 60 * MINUTE)
    await h.admin`UPDATE organizations SET github_login = ${slug + '-before'} WHERE id = ${orgId}`
    await h.admin`UPDATE github_installations SET account_login = ${slug + '-before'} WHERE org_id = ${orgId}`
    await h.admin`UPDATE repositories SET full_name = ${slug + '-before/app'} WHERE org_id = ${orgId}`
    await h.admin`INSERT INTO github_redeliveries (delivery_id, attempt_id, installation_id, event, action, first_failed_at, next_ask_at)
      VALUES (${randomUUID()}, '1', ${installationId}, 'repository', 'edited', ${h.clock.now()}, ${new Date(h.clock.now().getTime() + 24 * 60 * MINUTE)})`
    for (let i = 0; i < 6; i += 1) {
      const attempt = await hub.emit('pull_request', event('opened', opened()))
      assert.equal(attempt.statusCode, 200, `failed along with an event that cannot help it: ${attempt.answer}`)
    }
    for (let i = 0; i < 10; i += 1) {
      h.clock.advance(MINUTE + 1000)
      await sweep()
    }
    assert.equal(hub.asked.length, 0)
    assert.notEqual((await health()).verdict, 'failing')
  })

  test('news about a repository that never comes: three tries, and nothing is given up on', async () => {
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const before = lookups()
    const attempt = await hub.emit('pull_request', event('opened', opened()))
    assert.equal(attempt.statusCode, 500)
    for (let i = 0; i < 8; i += 1) {
      h.clock.advance(MINUTE + 1000)
      await sweep()
    }
    assert.deepEqual(hub.attemptsOf(attempt.guid).map((a) => a.statusCode).sort(), [200, 500, 500])
    assert.equal(lookups() - before, 2)
    assert.equal((await kept(attempt.guid)).state, 'recovered')
    assert.equal((await health()).verdict, 'ok')
  })

  for (const named of [true, false]) {
    test(`GitHub does not answer for eight minutes: a new customer's first pull request waits for the installation (${named ? 'known by its number' : 'known by its account'})`, async () => {
      await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
      await h.admin`DELETE FROM github_installations WHERE org_id = ${orgId}`
      const held = hub.installations.get(installationId)!
      held.createdAt = h.clock.now()
      hub.intercept = (method, path, res) => {
        if (method !== 'GET' || path !== `/app/installations/${installationId}`) return false
        res.writeHead(502).end('bad gateway')
        return true
      }
      const created = await hub.emit('installation', {
        action: 'created', repositories: held.repos, sender: { id: 1, login: 'nobody-here' },
        installation: { id: installationId, account: { login: slug, type: 'Organization' } },
      })
      const pr = opened()
      const first = await hub.emit('pull_request', event('opened', pr))
      assert.deepEqual([created.statusCode, first.statusCode], [500, 500])
      // Both are sent again in the same moment. When the pull request is the faster
      // one there, it is the next try, an hour later, that brings the check.
      for (let minute = 1; minute <= 90; minute += 1) {
        h.clock.advance(MINUTE + 1000)
        if (minute === 8) hub.intercept = null
        await sweep()
        if (!named) await h.admin`UPDATE github_redeliveries SET installation_id = NULL WHERE delivery_id = ${created.guid}`
      }
      assert.equal((await kept(created.guid)).state, 'recovered')
      assert.ok(checkOf(pr.sha), 'the first pull request never got its check')
      assert.equal((await health()).verdict, 'ok')
    })
  }

  test('nobody was listening for hours: the time to wait begins when the event is first heard', async () => {
    const pr = opened()
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    await h.admin`DELETE FROM github_installations WHERE org_id = ${orgId}`
    hub.installations.get(installationId)!.createdAt = h.clock.now()
    const lost = await missed('pull_request', event('opened', pr))
    h.clock.advance(3 * 60 * MINUTE)
    assert.equal((await hub.redeliver(lost.id)!).statusCode, 500, 'dropped before the news of the installation could come')
  })

  test('a handler that throws: the event is asked for again and gets its check', async () => {
    const pr = opened()
    await h.admin`ALTER TABLE pr_generations RENAME TO pr_generations_away`
    let attempt: FakeAttempt
    try {
      attempt = await hub.emit('pull_request', event('opened', pr))
    } finally {
      await h.admin`ALTER TABLE pr_generations_away RENAME TO pr_generations`
    }
    assert.equal(attempt.statusCode, 500)
    assert.equal(checkOf(pr.sha), undefined)

    await returns(attempt)
    assert.ok(checkOf(pr.sha), 'the pull request never got its check')
    assert.deepEqual(hub.asked, [attempt.id], 'asked for under another number than the one GitHub gave')
    await sweep()
    assert.equal((await kept(attempt.guid)).state, 'recovered')
    h.clock.advance(ASK_AGAIN_AFTER_MS[0] + MINUTE)
    await sweep()
    assert.equal(hub.asked.length, 1, 'a delivery that was handled was asked for again')
  })

  test('the database away: the event is asked for again and gets its check', async () => {
    const pr = opened()
    await h.admin`ALTER ROLE antifailure_app NOLOGIN`
    let attempt: FakeAttempt
    try {
      await h.admin`SELECT pg_terminate_backend(pid, 10000) FROM pg_stat_activity WHERE usename = 'antifailure_app'`
      attempt = await hub.emit('pull_request', event('opened', pr))
    } finally {
      await h.admin`ALTER ROLE antifailure_app LOGIN`
    }
    assert.equal(attempt.statusCode, 500)
    await returns(attempt)
    assert.ok(checkOf(pr.sha))
  })

  test('nobody listening: the event is asked for again and gets its check', async () => {
    const pr = opened()
    await returns(await missed('pull_request', event('opened', pr)))
    assert.ok(checkOf(pr.sha))
  })

  test('a deploy that kills the process inside the handler loses nothing', { timeout: 120_000 }, async () => {
    // The real server in a process of its own, killed while GitHub is answering
    // it. What is left is half of the work and a claim nobody will ever stamp.
    const pr = opened()
    const child = await boot()
    let attempt: FakeAttempt
    try {
      let reached!: () => void
      const inside = new Promise<void>((resolve) => { reached = resolve })
      hub.intercept = (method, path) => {
        if (method !== 'POST' || !path.endsWith('/check-runs')) return false
        reached()
        return true
      }
      const sending = hub.emit('pull_request', event('opened', pr))
      await inside
      child.kill('SIGKILL')
      attempt = await sending
    } finally {
      child.kill('SIGKILL')
      hub.intercept = null
      hub.target = here
    }
    assert.equal(attempt.statusCode, 0)
    // The child ran on the real clock and this one did not.
    await h.admin`UPDATE github_deliveries SET received_at = ${h.clock.now()} WHERE delivery_id = ${attempt.guid}`

    await sweep()
    assert.deepEqual(hub.asked, [], 'asked for while the claim might still be somebody at work')
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    await sweep()
    assert.equal(hub.attemptsOf(attempt.guid).at(-1)!.statusCode, 200)
    assert.ok(checkOf(pr.sha), 'the deploy cost the pull request its check')
  })

  test('GitHub stopped waiting and the handler finished: it is not asked for', async () => {
    const pr = opened()
    hub.timeoutMs = 300
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    hub.intercept = async (method, path) => {
      if (method === 'POST' && path.endsWith('/check-runs')) await gate
      return false
    }
    const attempt = await hub.emit('pull_request', event('opened', pr))
    assert.equal(attempt.status, 'timed out')
    release()
    await eventually(async () =>
      (await h.admin`SELECT 1 FROM github_deliveries WHERE delivery_id = ${attempt.guid} AND handled_at IS NOT NULL`).length === 1)
    h.clock.advance(MINUTE)
    await sweep()
    assert.deepEqual(hub.asked, [])
    assert.equal((await kept(attempt.guid)).state, 'recovered')
  })

  test('it fails every time: it ends as given up on, is asked for no more, and is counted', async () => {
    const pr = opened()
    const attempt = await missed('pull_request', event('opened', pr))
    hub.target = 'http://127.0.0.1:9'
    const metrics = createMetrics('test')
    let passes = 0
    while ((passes += 1) < 400) {
      await sweep({ metrics })
      if ((await kept(attempt.guid)).state !== 'waiting') break
      h.clock.advance(15 * MINUTE)
    }
    const row = await kept(attempt.guid)
    assert.equal(row.state, 'given_up')
    assert.equal(hub.asked.length, ASK_AGAIN_AFTER_MS.length)
    assert.match(row.reason!, /failed every time/)
    assert.equal(metrics.githubDeliveries.get({ state: 'given_up' }), 1)

    const check = await health()
    assert.equal(check.verdict, 'failing')
    assert.match(check.detail, /1 delivery was given up on/)
    h.clock.advance(DELIVERY_RETENTION_MS)
    await sweep()
    assert.equal(hub.asked.length, ASK_AGAIN_AFTER_MS.length, 'one that was given up on was asked for again')
    assert.equal((await health()).verdict, 'failing', 'a loss left the health page')
  })

  // -------------------------------------------------------------------------
  // The pass itself
  // -------------------------------------------------------------------------

  test('several replicas: one of them asks, and each delivery once', async () => {
    const lost: FakeAttempt[] = []
    for (let i = 0; i < ASKS_PER_INSTALLATION; i += 1) lost.push(await missed('pull_request', event('opened', opened())))
    const listed = hub.requests.filter((r) => r === 'GET /app/hook/deliveries').length
    const runs = await Promise.all([1, 2, 3, 4].map((n) => sweepFailedDeliveries({ asking: 'new', pool: h.pool, clock: h.clock, hooks, holder: `replica-${n}` })))
    await hub.settled()
    assert.equal(runs.filter((r) => r.ran).length, 1, 'more than one replica had the lease')
    assert.equal(hub.requests.filter((r) => r === 'GET /app/hook/deliveries').length, listed + 1)
    assert.deepEqual([...hub.asked].sort(), lost.map((a) => a.id).sort())
  })

  test('the offline Oracle lease leaves every column unchanged across minute ticks', async () => {
    await h.admin`UPDATE github_redelivery_sweep SET leased_until = 'infinity' WHERE leased_until IS NULL`
    const snapshot = async () =>
      (await h.admin`SELECT to_jsonb(s) AS state FROM github_redelivery_sweep s`)[0]!.state
    const before = await snapshot()
    const lists = () => hub.requests.filter((r) => r === 'GET /app/hook/deliveries').length
    const listed = lists()
    for (let tick = 0; tick < 2; tick++) {
      h.clock.advance(MINUTE)
      assert.equal((await sweep()).ran, false)
      assert.deepEqual(await snapshot(), before)
    }
    assert.equal(lists(), listed)
    await h.admin`UPDATE github_redelivery_sweep SET leased_until = NULL`
    assert.equal((await sweep()).ran, true)
    assert.equal(lists(), listed + 1)
  })

  test('a replica that died holding the lease does not stop the others for good', async () => {
    const attempt = await missed('pull_request', event('opened', opened()))
    await h.admin`UPDATE github_redelivery_sweep SET holder = 'dead', leased_until = ${new Date(h.clock.now().getTime() + 5 * MINUTE)}`
    assert.equal((await sweep()).ran, false)
    h.clock.advance(5 * MINUTE)
    await returns(attempt)
  })

  test('two passes whose leases overlap still ask for a delivery once', async () => {
    const lost = [
      await missed('pull_request', event('opened', opened())),
      await missed('pull_request', event('opened', opened())),
    ]
    let other: Promise<unknown> | null = null
    const slow: AppHooks = {
      deliveries: (cursor) => hooks.deliveries(cursor),
      redeliver: async (id) => {
        // The lease runs out while this one asks for the first of the two. The
        // other replica then asks for the second, which this one has listed too.
        await h.admin`UPDATE github_redelivery_sweep SET leased_until = NULL`
        other ??= sweepFailedDeliveries({ asking: 'new', pool: h.pool, clock: h.clock, hooks })
        await other
        return hooks.redeliver(id)
      },
    }
    await sweep({ hooks: slow })
    assert.deepEqual([...hub.asked].sort(), lost.map((a) => a.id).sort())
  })

  test('more failures than one pass reads: the rest is read by the next, and none is skipped', async () => {
    const attempts: FakeAttempt[] = []
    for (let i = 0; i < PAGES_PER_PASS * 2 + 5; i += 1) {
      attempts.push(await missed('ping', { zen: String(i), installation: { id: installationId } }))
      // Far enough apart that reading ten minutes twice does not hide a gap.
      h.clock.advance(MINUTE)
    }
    hub.pageSize = 1
    try {
      for (let i = 0; i < 4; i += 1) await sweep()
    } finally {
      hub.pageSize = 100
    }
    const [row] = await h.admin<{ n: number }[]>`SELECT count(*)::int AS n FROM github_redeliveries`
    assert.equal(row!.n, attempts.length)
  })

  test('a place in the log GitHub no longer knows starts the reading again', async () => {
    const attempt = await missed('pull_request', event('opened', opened()))
    await h.admin`UPDATE github_redelivery_sweep SET cursor = 'v1_1', reading_since = ${h.clock.now()}`
    await returns(attempt)
  })

  test('GitHub not answering costs a delivery none of its attempts', async () => {
    const attempt = await missed('pull_request', event('opened', opened()))
    hub.intercept = (_method, path, res) => {
      if (!path.endsWith('/attempts')) return false
      res.writeHead(502).end('bad gateway')
      return true
    }
    await assert.rejects(sweep(), /502/)
    assert.equal((await kept(attempt.guid)).asks, 0)
    hub.intercept = null
    h.clock.advance(ASK_AGAIN_AFTER_MS[0])
    await returns(attempt)
  })

  test('GitHub refusing the App is a pass that did not finish, and health says it does not know', async () => {
    await heard('pull_request', event('opened', opened()))
    await sweep()
    assert.equal((await health()).verdict, 'ok')
    hub.intercept = (_method, path, res) => {
      if (!path.startsWith('/app/hook')) return false
      res.writeHead(401).end('{}')
      return true
    }
    h.clock.advance(20 * MINUTE)
    await assert.rejects(sweep(), /401/)
    const check = await health()
    assert.equal(check.verdict, 'degraded')
    assert.match(check.detail, /is not known/)
  })

  test('one older than GitHub keeps is given up on without asking', async () => {
    const attempt = await missed('pull_request', event('opened', opened()))
    await sweep({ hooks: { ...hooks, deliveries: (c) => hooks.deliveries(c), redeliver: async () => { throw new Error('away') } } }).catch(() => {})
    h.clock.advance(DELIVERY_RETENTION_MS + MINUTE)
    await sweep()
    assert.deepEqual(hub.asked, [])
    const row = await kept(attempt.guid)
    assert.equal(row.state, 'given_up')
    assert.match(row.reason!, /no longer keeps it/)
  })

  test('one a person brings back after it was given up on stops being counted', async () => {
    const pr = opened()
    const attempt = await missed('pull_request', event('opened', pr))
    await sweep({ hooks: { deliveries: (c) => hooks.deliveries(c), redeliver: async () => 'gone' } })
    assert.equal((await health()).verdict, 'failing')
    await hub.redeliver(attempt.id)
    await sweep()
    assert.equal((await kept(attempt.guid)).state, 'recovered')
    assert.equal((await health()).verdict, 'ok')
  })

  test('an id past what a number holds is read whole, and a broken entry hides nothing', () => {
    const page = decodeDeliveries(
      '[{"id":3839993231035072513,"guid":"a","delivered_at":"2026-01-01T00:00:00Z","status":"OK","status_code":200,"event":"x","action":null},' +
        'null,{"id":7},{"id":3839993231035072515,"guid":"b","delivered_at":"2026-01-01T00:00:00Z","status_code":500}]',
    )
    assert.deepEqual(page.map((d) => d.id), ['3839993231035072513', '3839993231035072515'])
  })

  test('turned off, it counts what it would ask for and asks for nothing', async () => {
    const lost = [
      await missed('pull_request', event('opened', opened())),
      await missed('pull_request', event('opened', opened())),
      await missed('ping', { zen: 'x', installation: { id: installationId } }),
    ]
    for (let i = 0; i < 3; i += 1) { h.clock.advance(ASK_AGAIN_AFTER_MS[0] + MINUTE); await sweep({ asking: 'none' }) }
    assert.deepEqual(hub.asked, [])
    assert.equal((await kept(lost[0]!.guid)).asks, 0)
    const seen = await health()
    assert.equal(seen.verdict, 'degraded')
    assert.equal(seen.value, 3)
    assert.match(seen.detail, /2 pull_request, 1 ping/)
    assert.match(seen.detail, /only counted/)

    // With nothing set, it asks for what it had counted.
    await sweep()
    assert.deepEqual([...hub.asked].sort(), lost.map((a) => a.id).sort())
  })

  test('turned off, one that GitHub stops keeping is counted as lost and says why', async () => {
    const attempt = await missed('pull_request', event('opened', opened()))
    await sweep({ asking: 'none' })
    h.clock.advance(DELIVERY_RETENTION_MS + MINUTE)
    await sweep({ asking: 'none' })
    assert.match((await kept(attempt.guid)).reason!, /only counted/)
    assert.equal((await health()).verdict, 'failing')
  })

  test('nothing set asks for what is new, 1 for all of it, 0 for nothing, and anything else is refused', () => {
    for (const unset of [undefined, null, '', ' ']) assert.equal(redeliverFrom(unset), 'new')
    for (const on of ['1', 'true', ' TRUE ']) assert.equal(redeliverFrom(on), 'all')
    for (const off of ['0', 'false']) assert.equal(redeliverFrom(off), 'none')
    for (const no of ['yes', 'new', '2']) assert.throws(() => redeliverFrom(no), /AF_GITHUB_REDELIVER/)
  })

  /** As many old failures as one installation has turns, then the moment this
   *  began here, then one new failure. */
  async function beforeAndAfter() {
    const old: FakeAttempt[] = []
    for (let i = 0; i < ASKS_PER_INSTALLATION; i += 1) {
      old.push(await missed('pull_request', event('opened', opened())))
      h.clock.advance(1000)
    }
    await h.admin`UPDATE github_redelivery_sweep SET asks_from = ${h.clock.now()}`
    h.clock.advance(1000)
    return { old, fresh: await missed('pull_request', event('opened', opened())) }
  }

  test('with nothing set, what failed since this began is asked for, and what failed before is only counted', async () => {
    const { old, fresh } = await beforeAndAfter()
    await sweep()
    assert.deepEqual(hub.asked, [fresh.id])
    h.clock.advance(ASK_AGAIN_AFTER_MS[0] + MINUTE)
    await sweep()
    assert.deepEqual(hub.asked, [fresh.id])
    for (const one of old) assert.equal((await kept(one.guid)).asks, 0)
    const seen = await health()
    assert.equal(seen.value, old.length)
    assert.match(seen.detail, /3 of them are only counted, because they failed before/)
    assert.match(seen.remedy!, /AF_GITHUB_REDELIVER=1/)

    h.clock.advance(DELIVERY_RETENTION_MS)
    await sweep()
    assert.match((await kept(old[0]!.guid)).reason!, /only counted, because it failed before/)
  })

  test('a new failure that is waiting is not said to be only counted', async () => {
    await missed('pull_request', event('opened', opened()))
    await sweep({ hooks: { deliveries: (c) => hooks.deliveries(c), redeliver: async () => 'accepted' } })
    h.clock.advance(6 * MINUTE)
    const seen = await health()
    assert.equal(seen.value, 1)
    assert.doesNotMatch(seen.detail, /only counted/)
    assert.match(seen.remedy!, /Nothing to do yet/)
  })

  test('it begins at the migration, and asks for what is new without being told to', async () => {
    // The row as the migration makes it, and nothing of it is kept.
    await assert.rejects(
      h.admin.begin(async (tx) => {
        await tx`DELETE FROM github_redelivery_sweep`
        const [row] = await tx<{ asking: string; now: boolean }[]>`
          INSERT INTO github_redelivery_sweep DEFAULT VALUES RETURNING asking, asks_from = now() AS now`
        assert.deepEqual({ ...row }, { asking: 'new', now: true })
        throw new Error('undo')
      }),
      /^Error: undo$/,
    )
  })

  test('set to 1, what failed before this began is asked for as well', async () => {
    const { old, fresh } = await beforeAndAfter()
    await sweep({ asking: 'all' })
    await sweep({ asking: 'all' })
    assert.deepEqual(hub.asked, [...old, fresh].map((a) => a.id))
  })

  test('a restart does not move the moment this began, and says what it will ask for', { timeout: 120_000 }, async () => {
    const lost = await missed('pull_request', event('opened', opened()))
    const began = async () =>
      (await h.admin<{ t: string }[]>`SELECT asks_from::text AS t FROM github_redelivery_sweep`)[0]!.t
    const first = await began()
    const wanted = [
      [undefined, /asked for again, and those from before this began are only counted/],
      ['1', /asked for again, also those from before this began/],
      ['0', /counted and not asked for again/],
    ] as const
    for (const [value, says] of wanted) {
      const child = await boot(value === undefined ? {} : { AF_GITHUB_REDELIVER: value })
      child.kill('SIGKILL')
      hub.target = here
      assert.match(said.get(child)!, says)
      assert.equal(await began(), first)
    }
    // Failed before those restarts, and still asked for with nothing set.
    await returns(lost)
    assert.equal(await began(), first)
  })

  test('the App is installed while the API of GitHub is down: it is counted, comes back, and is recorded', async () => {
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const recorded = () => h.admin<{ org_id: string; suspended_at: Date | null }[]>`
      SELECT org_id, suspended_at FROM github_installations WHERE installation_id = ${installationId}`
    hub.intercept = (_method, _path, res) => {
      res.writeHead(502).end('bad gateway')
      return true
    }
    const attempt = await hub.emit('installation', {
      action: 'created',
      installation: { id: installationId, account: { login: slug, type: 'Organization' } },
      repositories: hub.installations.get(installationId)!.repos,
    })
    assert.equal(attempt.statusCode >= 500, true, `answered ${attempt.statusCode}`)
    assert.equal((await recorded()).length, 0, 'it was believed without asking GitHub')
    await assert.rejects(sweep(), /502/)
    h.clock.advance(6 * MINUTE)
    const during = await health()
    assert.equal(during.verdict, 'degraded')
    assert.equal(during.value, 1)

    hub.intercept = null
    await returns(attempt)
    assert.deepEqual(hub.asked, [attempt.id])
    assert.deepEqual((await recorded()).map((r) => [r.org_id, r.suspended_at]), [[orgId, null]])
    const [repo] = await h.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM repositories WHERE org_id = ${orgId} AND full_name = ${repository}`
    assert.equal(repo!.n, 1)
    await sweep()
    const after = await health()
    assert.deepEqual([after.verdict, after.value], ['ok', 0])
  })

  test('the App is installed and GitHub answers, but does not know of it yet: it comes back and is recorded', async () => {
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const recorded = () => h.admin<{ org_id: string; suspended_at: Date | null }[]>`
      SELECT org_id, suspended_at FROM github_installations WHERE installation_id = ${installationId}`
    const held = hub.installations.get(installationId)!
    hub.installations.delete(installationId)
    const attempt = await hub.emit('installation', {
      action: 'created',
      installation: { id: installationId, account: { login: slug, type: 'Organization' } },
      repositories: held.repos,
    })
    assert.equal(attempt.statusCode, 500, 'a customer who installed a second ago was turned away')
    assert.equal(hub.requests.filter((r) => r === `GET /app/installations/${installationId}`).length, 3)
    assert.equal((await recorded()).length, 0)

    hub.installations.set(installationId, held)
    await returns(attempt)
    assert.deepEqual((await recorded()).map((r) => [r.org_id, r.suspended_at]), [[orgId, null]])
    const names = await h.admin<{ full_name: string }[]>`SELECT full_name FROM repositories WHERE org_id = ${orgId}`
    assert.deepEqual(names.map((r) => r.full_name), [repository])
    await sweep()
    const after = await health()
    assert.deepEqual([after.verdict, after.value], ['ok', 0])
  })

  test('a tenant cannot read what failed, and the sweep reads no other part of the ledger', async () => {
    const fine = await heard('pull_request', event('opened', opened()))
    const attempt = await missed('pull_request', event('opened', opened()))
    await sweep()
    const seen = await h.pool.withTenant({ orgId }, (db) => db.execute(sql`SELECT 1 FROM github_redeliveries`))
    assert.equal(seen.length, 0)
    const ledger = await h.pool.withSweeper((db) => db.execute<{ delivery_id: string }>(sql`SELECT delivery_id FROM github_deliveries`))
    assert.deepEqual(ledger.map((r) => r.delivery_id), [attempt.guid])
    assert.notEqual(fine.guid, attempt.guid)
  })

  test('a suspension that was lost and lifted since does not lock the organization out when it comes back', async () => {
    // A suspension that is on time acts without asking GitHub, and nothing in this
    // payload says when it happened. Only the row of the failure does.
    const payload = { installation: { id: installationId, account: { login: slug, type: 'Organization' } } }
    const lost = await missed('installation', { ...payload, action: 'suspend' })
    await heard('installation', { ...payload, action: 'unsuspend' })
    await returns(lost)
    const [row] = await h.admin<{ s: boolean }[]>`
      SELECT suspended_at IS NOT NULL AS s FROM github_installations WHERE installation_id = ${installationId}`
    assert.equal(row!.s, false)
  })

  test('one organization with many failures does not spend its allowance at once, or hold up the others', async () => {
    const mine: FakeAttempt[] = []
    for (let i = 0; i < ASKS_PER_INSTALLATION + 2; i += 1) {
      mine.push(await missed('pull_request', event('opened', opened())))
      h.clock.advance(1000)
    }
    const other = await missed('ping', { zen: 'x', installation: { id: installationId + 9 } })
    await sweep()
    assert.deepEqual([...hub.asked].sort(), [...mine.slice(0, ASKS_PER_INSTALLATION), other].map((a) => a.id).sort())
    await sweep()
    assert.equal(hub.asked.length, mine.length + 1)
  })

  /** What a child said until it listened. */
  const said = new Map<ChildProcess, string>()

  async function boot(set: Record<string, string> = {}): Promise<ChildProcess> {
    const env: Record<string, string> = {}
    for (const [key, value] of Object.entries(process.env)) if (!key.startsWith('AF_') && value) env[key] = value
    const child = spawn('node', ['src/main.ts'], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...env, AF_DATABASE_URL: appUrl(), AF_PORT: '0', AF_APP_BASE_URL: 'http://app.test/', AF_INSECURE_COOKIES: '1',
        AF_GITHUB_CLIENT_ID: 'redeliver-test', AF_GITHUB_CLIENT_SECRET: 'not-a-real-secret',
        AF_GITHUB_REDIRECT_URI: 'http://app.test/auth/github/callback',
        AF_GITHUB_APP_ID: hub.appId, AF_GITHUB_APP_PRIVATE_KEY: hub.privateKey,
        AF_GITHUB_APP_WEBHOOK_SECRET: hub.secret, AF_GITHUB_API_BASE: hub.base, ...set,
      },
    })
    let heardFrom = ''
    const port = await new Promise<string>((resolve, reject) => {
      const read = (chunk: Buffer) => {
        heardFrom += chunk
        said.set(child, heardFrom)
        const at = /listening on :(\d+)/.exec(heardFrom)?.[1]
        if (at) resolve(at)
      }
      child.stdout!.on('data', read)
      child.stderr!.on('data', read)
      child.once('exit', () => reject(new Error(`the server did not start: ${heardFrom}`)))
    })
    hub.target = `http://127.0.0.1:${port}`
    return child
  }

  async function eventually(check: () => Promise<boolean>): Promise<void> {
    const until = Date.now() + 20_000
    while (!(await check())) {
      assert.ok(Date.now() < until, 'waited twenty seconds for something that did not happen')
      await new Promise((resolve) => setTimeout(resolve, 20))
    }
  }
})
