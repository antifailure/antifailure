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
// The second half is the orders. Between the failure and the return anything can
// have happened, and each case is one thing that must still be true afterwards.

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
import { claimDelivery, closeDelivery, releaseDelivery, CLAIM_TAKEOVER_MS } from '../src/github/deliveries.ts'
import {
  ASK_AGAIN_AFTER_MS, DELIVERY_RETENTION_MS, PAGES_PER_PASS, RealAppHooks, decodeDeliveries,
  sweepFailedDeliveries, type AppHooks,
} from '../src/github/redeliver.ts'
import { FORK_APPROVAL_LABEL, sweepTeardowns, type LifecycleDeps } from '../src/github/lifecycle.ts'
import { unhandledDeliveries } from '../src/admin/health.ts'
import { createMetrics } from '../src/metrics.ts'
import { WORKFLOW_PATH } from '../src/github/setup.ts'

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
      read_through = NULL, cursor = NULL, reading_since = NULL, last_finished_at = NULL, last_error = NULL`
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
    const out = await sweepFailedDeliveries({ pool: h.pool, clock: h.clock, hooks, ...extra })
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
  const account = () => ({ id: installationId, account: { login: slug, type: 'Organization' } })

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

  const generation = async (headSha: string) =>
    (await h.admin<{ id: string; state: string; attempt: number; detail: string | null; callback: boolean }[]>`
      SELECT id, state::text AS state, attempt, detail, callback_hash IS NOT NULL AS callback
      FROM pr_generations WHERE head_sha = ${headSha}`)[0] ?? null
  const pull = async (number: number) =>
    (await h.admin<{ state: string; head_sha: string; approved_sha: string | null }[]>`
      SELECT p.state, p.head_sha, p.approved_sha FROM pull_requests p
      JOIN repositories r ON r.id = p.repository_id WHERE r.org_id = ${orgId} AND p.number = ${number}`)[0]!
  const kept = async (guid: string) =>
    (await h.admin<{ state: string; asks: number; reason: string | null; attempt_id: string }[]>`
      SELECT state, asks, reason, attempt_id FROM github_redeliveries WHERE delivery_id = ${guid}`)[0]!
  const suspended = async () =>
    (await h.admin<{ s: boolean }[]>`
      SELECT suspended_at IS NOT NULL AS s FROM github_installations WHERE installation_id = ${installationId}`)[0]!.s
  const repos = async () =>
    (await h.admin<{ full_name: string; archived: boolean }[]>`
      SELECT full_name, archived_at IS NOT NULL AS archived FROM repositories WHERE org_id = ${orgId} ORDER BY full_name`)
      .map((r) => `${r.full_name.split('/')[1]}${r.archived ? ' archived' : ''}`)
  // As an operator, which is who reads it.
  const health = () =>
    h.adminPool.withOperator({ adminUserId: randomUUID(), label: 'ops@antifailure.test' }, (db) =>
      unhandledDeliveries(db, h.clock.now()))
  const checkOf = (headSha: string) => hub.checks.filter((c) => c.head_sha === headSha).at(-1)

  // -------------------------------------------------------------------------
  // What brings each failure back
  // -------------------------------------------------------------------------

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
      await h.admin`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'antifailure_app'`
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
    for (let i = 0; i < 5; i += 1) lost.push(await missed('pull_request', event('opened', opened())))
    const listed = hub.requests.filter((r) => r === 'GET /app/hook/deliveries').length
    const runs = await Promise.all([1, 2, 3, 4].map((n) => sweepFailedDeliveries({ pool: h.pool, clock: h.clock, hooks, holder: `replica-${n}` })))
    await hub.settled()
    assert.equal(runs.filter((r) => r.ran).length, 1, 'more than one replica had the lease')
    assert.equal(hub.requests.filter((r) => r === 'GET /app/hook/deliveries').length, listed + 1)
    assert.deepEqual([...hub.asked].sort(), lost.map((a) => a.id).sort())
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
        other ??= sweepFailedDeliveries({ pool: h.pool, clock: h.clock, hooks })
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

  // -------------------------------------------------------------------------
  // An old event after a newer one: pull requests
  // -------------------------------------------------------------------------

  test('order: opened comes back after closed, and the pull request stays closed', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    Object.assign(pr, { state: 'closed', merged: true })
    await heard('pull_request', event('closed', pr))
    assert.match(await returns(lost), /closed now/)
    assert.equal((await pull(pr.number)).state, 'merged')
    assert.equal(await generation(pr.sha), null, 'a check was started on a merged pull request')
  })

  test('order: closed comes back after reopened, and the work goes on', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    pr.state = 'closed'
    const lost = await missed('pull_request', event('closed', pr))
    pr.state = 'open'
    await heard('pull_request', event('reopened', pr))
    await returns(lost)
    assert.equal((await pull(pr.number)).state, 'open')
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('order: an older commit comes back after a newer one, and the check stays on the newer', async () => {
    const pr = opened()
    const first = pr.sha
    const lost = await missed('pull_request', event('synchronize', pr))
    pr.sha = sha()
    await heard('pull_request', event('synchronize', pr))
    await returns(lost)
    assert.equal((await pull(pr.number)).head_sha, pr.sha)
    assert.equal(await generation(first), null)
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('order: closed is handled between the question and the write', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const lost = await missed('pull_request', event('synchronize', pr))
    let once = true
    hub.intercept = async (method, path, res) => {
      if (!once || method !== 'GET' || !path.endsWith(`/pulls/${pr.number}`)) return false
      once = false
      const answer = event('x', pr).pull_request
      Object.assign(pr, { state: 'closed' })
      await heard('pull_request', event('closed', pr))
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(answer))
      return true
    }
    await returns(lost)
    assert.equal((await pull(pr.number)).state, 'closed', 'an answer that had gone old was written over a newer event')
    assert.equal((await generation(pr.sha))!.state, 'cancelled')
  })

  test('order: a check that was stopped after the event is not put back in the queue', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const lost = await missed('pull_request', event('synchronize', pr))
    h.clock.advance(10 * MINUTE)
    await h.admin`UPDATE pr_generations SET state = 'cancelled', finished_at = ${h.clock.now()} WHERE head_sha = ${pr.sha}`
    await returns(lost)
    assert.equal((await generation(pr.sha))!.state, 'cancelled')
  })

  test('order: a reopened that was lost still puts the stopped check back', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    pr.state = 'open'
    h.clock.advance(MINUTE)
    await returns(await missed('pull_request', event('reopened', pr)))
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('GitHub itself delivering an old event minutes late is treated the same', async () => {
    const pr = opened()
    const old = event('opened', pr)
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    h.clock.advance(5 * MINUTE)
    await heard('pull_request', old)
    assert.equal((await pull(pr.number)).state, 'closed')
  })

  // The approval of a fork is a security decision about one commit.
  const label = { label: { name: FORK_APPROVAL_LABEL } }
  const fork = () => opened({ headRepository: 'somebody/fork' })

  test('a lost approval still approves the commit it was given for', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    assert.equal((await generation(pr.sha))!.state, 'blocked')
    pr.labels = [FORK_APPROVAL_LABEL]
    await returns(await missed('pull_request', event('labeled', pr, label)))
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('a lost approval does not approve a commit that was pushed after it', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    const lost = await missed('pull_request', event('labeled', pr, label))
    pr.sha = sha()
    await heard('pull_request', event('synchronize', pr))
    assert.match(await returns(lost), /no longer the head/)
    assert.equal((await pull(pr.number)).approved_sha, null, 'code nobody had read was approved')
    assert.equal((await generation(pr.sha))!.state, 'blocked')
  })

  test('a lost approval that was withdrawn since approves nothing', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    const lost = await missed('pull_request', event('labeled', pr, label))
    pr.labels = []
    await heard('pull_request', event('unlabeled', pr, label))
    assert.match(await returns(lost), /gone again/)
    assert.equal((await pull(pr.number)).approved_sha, null)
  })

  test('a lost withdrawal withdraws, unless the label is back on', async () => {
    const pr = fork()
    pr.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', pr, label))
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    const again = await missed('pull_request', event('unlabeled', pr, label))
    assert.match(await returns(again), /back on/)
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    pr.labels = []
    await returns(await missed('pull_request', event('unlabeled', pr, label)))
    assert.equal((await pull(pr.number)).approved_sha, null)
  })

  // -------------------------------------------------------------------------
  // Runs
  // -------------------------------------------------------------------------

  const runEvent = (action: string, runId: number) => ({
    action,
    workflow_run: { ...hub.runs.get(runId)!, created_at: h.clock.now().toISOString() },
    repository: { full_name: repository, owner: { login: slug } },
    organization: { login: slug },
    installation: { id: installationId },
  })
  function run(headSha: string, extra: Record<string, unknown> = {}): number {
    const id = 8_000_000 + (next += 1)
    hub.runs.set(id, {
      id, head_sha: headSha, status: 'in_progress', conclusion: null, run_attempt: 1,
      name: 'Antifailure', path: WORKFLOW_PATH, event: 'pull_request', ...extra,
    })
    return id
  }
  const bind = (headSha: string, runId: number, attempt = 1) => h.admin`
    UPDATE pr_generations SET state = 'running', workflow_run_id = ${runId}, callback_hash = '\\x01',
      callback_expires_at = now() + interval '1 day', reported_by = ${`w@refs#attempt-${attempt}`}
    WHERE head_sha = ${headSha}`

  test('order: the end of a run comes back after the run was started again', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha)
    await bind(pr.sha, id)
    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'failure' })
    const lost = await missed('workflow_run', runEvent('completed', id))
    Object.assign(hub.runs.get(id)!, { status: 'in_progress', conclusion: null, run_attempt: 2 })
    assert.match(await returns(lost), /started again since/)
    const now = await generation(pr.sha)
    assert.equal(now!.state, 'running')
    assert.ok(now!.callback, 'the running attempt lost the credential it reports with')
  })

  test('a lost end of a run still ends its check', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha)
    await bind(pr.sha, id)
    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'failure' })
    await returns(await missed('workflow_run', runEvent('completed', id)))
    assert.notEqual((await generation(pr.sha))!.state, 'running')
  })

  test('a run that ended while its check did not exist is started again, once', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    assert.match(await returns(lost), /started again/)
    assert.equal(hub.runs.get(id)!.run_attempt, 2)

    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'success' })
    await returns(await missed('pull_request', event('synchronize', pr)))
    assert.equal(hub.runs.get(id)!.run_attempt, 2, 'the customer paid for a third run')
  })

  test('a run still going when its check comes back is started again when it ends, not blamed', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    const id = run(pr.sha)
    const end = runEvent('completed', id)
    await returns(lost)
    assert.equal(hub.runs.get(id)!.run_attempt, 1)
    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'success' })
    Object.assign(end.workflow_run, { status: 'completed', conclusion: 'success' })
    await heard('workflow_run', end)
    assert.equal(hub.runs.get(id)!.run_attempt, 2)
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  const rerun = (headSha: string) => ({
    action: 'rerequested',
    check_run: { id: 1, head_sha: headSha },
    repository: { full_name: repository, owner: { login: slug } },
    organization: { login: slug },
    installation: { id: installationId },
  })

  test('Re-run handled twice starts one attempt and keeps its credential', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    await bind(pr.sha, id)
    await h.admin`UPDATE pr_generations SET state = 'failed', finished_at = ${h.clock.now()} WHERE head_sha = ${pr.sha}`
    h.clock.advance(MINUTE)
    // The first run does everything and dies before the delivery is stamped.
    const attempt = await heard('check_run', rerun(pr.sha))
    assert.equal((await generation(pr.sha))!.attempt, 2)
    await h.admin`UPDATE github_deliveries SET handled_at = NULL WHERE delivery_id = ${attempt.guid}`
    await bind(pr.sha, id, 2)
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    assert.equal((await hub.redeliver(attempt.id)!).statusCode, 200)
    const now = await generation(pr.sha)
    assert.equal(now!.attempt, 2)
    assert.ok(now!.callback)
    assert.equal(hub.runs.get(id)!.run_attempt, 2)
  })

  test('a lost Re-run still runs, and not after the pull request moved on', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    await bind(pr.sha, id)
    await h.admin`UPDATE pr_generations SET state = 'failed', finished_at = ${h.clock.now()} WHERE head_sha = ${pr.sha}`
    h.clock.advance(MINUTE)
    await returns(await missed('check_run', rerun(pr.sha)))
    assert.equal((await generation(pr.sha))!.attempt, 2)

    const lost = await missed('check_run', rerun(pr.sha))
    const old = pr.sha
    pr.sha = sha()
    await heard('pull_request', event('synchronize', pr))
    assert.match(await returns(lost), /moved on/)
    assert.equal((await generation(old))!.attempt, 2)
  })

  // -------------------------------------------------------------------------
  // Half of the work done
  // -------------------------------------------------------------------------

  for (const [what, act] of [
    ['closing', (pr: FakePull) => { pr.state = 'closed'; return 'closed' }],
    ['a new commit', (pr: FakePull) => { pr.sha = sha(); return 'synchronize' }],
  ] as const) {
    test(`an attempt that died between stopping the work and asking for its teardown: ${what}`, async () => {
      const pr = opened()
      await heard('pull_request', event('opened', pr))
      const old = pr.sha
      const id = run(old)
      await bind(old, id)
      const payload = event(act(pr), pr)
      // Everything the first attempt wrote, up to the point where it died.
      await h.admin`UPDATE pr_generations SET state = 'cancelled', finished_at = ${h.clock.now()} WHERE head_sha = ${old}`
      await returns(await missed('pull_request', payload))
      const asked = await h.admin`SELECT 1 FROM teardown_requests t JOIN pr_generations g ON g.id = t.generation_id WHERE g.head_sha = ${old}`
      assert.equal(asked.length, 1, 'the run of the stopped check goes on, and nobody will stop it')
      assert.equal(checkOf(old)!.conclusion, 'cancelled', 'the stopped check still says it is running')
    })
  }

  test('a teardown that was carried out is not asked for a second time by a repeat', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha)
    await bind(pr.sha, id)
    pr.state = 'closed'
    const attempt = await heard('pull_request', event('closed', pr))
    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'cancelled' })
    const deps: LifecycleDeps = { pool: h.pool, clock: h.clock, api, consoleBase: null }
    h.clock.advance(MINUTE)
    await sweepTeardowns(deps)
    await h.admin`UPDATE github_deliveries SET handled_at = NULL WHERE delivery_id = ${attempt.guid}`
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    await hub.redeliver(attempt.id)
    const [row] = await h.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM teardown_requests t JOIN pr_generations g ON g.id = t.generation_id WHERE g.head_sha = ${pr.sha}`
    assert.equal(row!.n, 1)
  })

  // -------------------------------------------------------------------------
  // What an installation covers
  // -------------------------------------------------------------------------

  const hubRepo = (id: number, name: string, archived = false) =>
    ({ id, full_name: `${slug}/${name}`, private: true, default_branch: 'main', archived })
  const installed = (action: string, extra: Record<string, unknown> = {}) => ({
    action, installation: account(), sender: { id: 1, login: 'nobody-here' }, ...extra,
  })

  test('order: created comes back after a suspension, and the App stays suspended', async () => {
    const lost = await missed('installation', installed('created', { repositories: hub.installations.get(installationId)!.repos }))
    hub.installations.get(installationId)!.suspended = true
    await heard('installation', installed('suspend'))
    await returns(lost)
    assert.equal(await suspended(), true, 'an old event gave back access its owner had taken away')
  })

  test('order: created comes back after the App was removed, and it stays removed', async () => {
    const lost = await missed('installation', installed('created', { repositories: [] }))
    await heard('installation', installed('deleted'))
    hub.installations.delete(installationId)
    assert.match(await returns(lost), /no longer exists/)
    assert.equal(await suspended(), true)
  })

  test('order: suspend comes back after it was lifted, and the App stays in use', async () => {
    const lost = await missed('installation', installed('suspend'))
    await heard('installation', installed('unsuspend'))
    await returns(lost)
    assert.equal(await suspended(), false)
  })

  test('a lost suspend and a lost removal still take the access away', async () => {
    hub.installations.get(installationId)!.suspended = true
    await returns(await missed('installation', installed('suspend')))
    assert.equal(await suspended(), true)
    await h.admin`UPDATE github_installations SET suspended_at = NULL WHERE installation_id = ${installationId}`
    const lost = await missed('installation', installed('deleted'))
    hub.installations.delete(installationId)
    await returns(lost)
    assert.equal(await suspended(), true)
  })

  test('order: a suspension is handled between the question and the write', async () => {
    const lost = await missed('installation', installed('created', { repositories: [] }))
    let once = true
    hub.intercept = async (method, path, res) => {
      if (!once || method !== 'GET' || path !== `/app/installations/${installationId}`) return false
      once = false
      hub.installations.get(installationId)!.suspended = true
      await heard('installation', installed('suspend'))
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ id: installationId, suspended_at: null }))
      return true
    }
    await returns(lost)
    assert.equal(await suspended(), true)
  })

  test('order: added comes back after removed, and removed after added again', async () => {
    const held = hub.installations.get(installationId)!
    const docs = hubRepo(installationId + 2, 'docs')
    const change = (action: string, key: string) =>
      ({ action, installation: account(), repositories_added: [], repositories_removed: [], [key]: [docs] })
    held.repos.push(docs)
    const added = await missed('installation_repositories', change('added', 'repositories_added'))
    held.repos.pop()
    await heard('installation_repositories', change('removed', 'repositories_removed'))
    await returns(added)
    assert.deepEqual(await repos(), ['app'])

    held.repos.push(docs)
    await heard('installation_repositories', change('added', 'repositories_added'))
    const removed = await missed('installation_repositories', change('removed', 'repositories_removed'))
    await returns(removed)
    assert.deepEqual(await repos(), ['app', 'docs'])
    held.repos.pop()
    await returns(await missed('installation_repositories', change('removed', 'repositories_removed')))
    assert.deepEqual(await repos(), ['app', 'docs archived'])
  })

  const about = (action: string, name: string, changes?: Record<string, unknown>) => ({
    action, installation: { id: installationId }, organization: { login: slug },
    repository: { ...hubRepo(installationId + 1, name), owner: { login: slug, type: 'Organization' } },
    ...(changes ? { changes } : {}),
  })

  test('order: the first of two renames comes back after the second', async () => {
    const covered = hub.installations.get(installationId)!.repos[0]!
    const lost = await missed('repository', about('renamed', 'second', { repository: { name: { from: 'app' } } }))
    covered.full_name = `${slug}/third`
    await heard('repository', about('renamed', 'third', { repository: { name: { from: 'second' } } }))
    await returns(lost)
    assert.deepEqual(await repos(), ['third'])
  })

  test('order: archived comes back after it was undone, and a lost archive still archives', async () => {
    const covered = hub.installations.get(installationId)!.repos[0]!
    const lost = await missed('repository', about('archived', 'app'))
    await heard('repository', about('unarchived', 'app'))
    await returns(lost)
    assert.deepEqual(await repos(), ['app'])
    covered.archived = true
    await returns(await missed('repository', about('archived', 'app')))
    assert.deepEqual(await repos(), ['app archived'])
  })

  test('order: a transfer comes back after the repository was moved back', async () => {
    const lost = await missed('repository',
      about('transferred', 'app', { owner: { from: { organization: { login: slug } } } }))
    assert.match(await returns(lost), /is back with/)
    assert.deepEqual(await repos(), ['app'])
  })

  test('a pull request whose installation event was lost as well gets its check once that is back', async () => {
    const pr = opened()
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const created = await missed('installation', installed('created', { repositories: hub.installations.get(installationId)!.repos }))
    const lost = await missed('pull_request', event('opened', pr))
    // The pull request first, which is the order that loses it.
    assert.equal((await (async () => {
      await sweep({ hooks: { deliveries: (c) => hooks.deliveries(c), redeliver: async (id) => (id === lost.id ? hooks.redeliver(id) : 'accepted') } })
      return hub.attemptsOf(lost.guid).at(-1)!
    })()).statusCode, 500)
    await hub.redeliver(created.id)
    h.clock.advance(ASK_AGAIN_AFTER_MS[0])
    await returns(lost)
    assert.ok(checkOf(pr.sha), 'the first pull request of a new customer never got its check')
  })

  // -------------------------------------------------------------------------
  // The two orders #977 did not have, and the line it did not write
  // -------------------------------------------------------------------------

  const claimed = async (id: string) => {
    const claim = await claimDelivery(h.pool, h.clock, { deliveryId: id, login: null, event: 'ping', action: null })
    assert.equal(claim.status, 'claimed')
    return claim as Extract<typeof claim, { status: 'claimed' }>
  }
  const close = (id: string, heldSince: string, outcome: string) =>
    closeDelivery(h.pool, h.clock, { deliveryId: id, login: null, heldSince }, { orgId: null, outcome })
  async function warnings(work: () => Promise<void>): Promise<string[]> {
    const lines: string[] = []
    const real = console.warn
    console.warn = (...args: unknown[]) => { lines.push(args.join(' ')) }
    try { await work() } finally { console.warn = real }
    return lines
  }

  test('order: the retry fails and then the first attempt finishes, so the event is still missing', async () => {
    const id = randomUUID()
    const first = await claimed(id)
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    const retry = await claimed(id)
    await releaseDelivery(h.pool, { deliveryId: id, login: null, heldSince: retry.heldSince })
    const lines = await warnings(() => close(id, first.heldSince, 'the first attempt'))
    assert.equal(lines.filter((l) => l.includes(id)).length, 1, 'an attempt stamped nothing and did not say so')
    await claimed(id)
  })

  for (const first of ['the takeover', 'the end'] as const) {
    test(`order: the first attempt finishes at the moment of the takeover, and ${first} gets there first`, async () => {
      // Both have started and neither has written: the row is held until the two
      // are waiting for it, in the order this test is about.
      const id = randomUUID()
      const held = await claimed(id)
      h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
      const waiting = (n: number) => eventually(async () =>
        (await h.admin`SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
          AND wait_event_type = 'Lock' AND query LIKE '%UPDATE github_deliveries%'`).length === n)
      let takeover: ReturnType<typeof claimDelivery> | undefined
      let end: Promise<void> | undefined
      const lines = await warnings(async () => {
        await h.admin.begin(async (tx) => {
          await tx`SELECT 1 FROM github_deliveries WHERE delivery_id = ${id} FOR UPDATE`
          const start = {
            'the takeover': () => { takeover = claimDelivery(h.pool, h.clock, { deliveryId: id, login: null, event: 'ping', action: null }) },
            'the end': () => { end = close(id, held.heldSince, 'the first attempt') },
          }
          start[first]()
          await waiting(1)
          start[first === 'the end' ? 'the takeover' : 'the end']()
          await waiting(2)
        })
        await Promise.all([takeover, end])
      })
      const [row] = await h.admin<{ outcome: string | null; handled: boolean }[]>`
        SELECT outcome, handled_at IS NOT NULL AS handled FROM github_deliveries WHERE delivery_id = ${id}`
      if (first === 'the takeover') {
        assert.equal((await takeover!).status, 'claimed')
        assert.equal(row!.handled, false, 'stamped by an attempt that no longer held the claim')
        assert.equal(lines.filter((l) => l.includes(id)).length, 1)
      } else {
        assert.equal((await takeover!).status, 'in_flight', 'a delivery that was handled is handled again')
        assert.equal(row!.outcome, 'the first attempt')
        assert.equal(lines.filter((l) => l.includes(id)).length, 0)
      }
    })
  }

  async function boot(): Promise<ChildProcess> {
    const env: Record<string, string> = {}
    for (const [key, value] of Object.entries(process.env)) if (!key.startsWith('AF_') && value) env[key] = value
    const child = spawn('node', ['src/main.ts'], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...env, AF_DATABASE_URL: appUrl(), AF_PORT: '0', AF_APP_BASE_URL: 'http://app.test/', AF_INSECURE_COOKIES: '1',
        AF_GITHUB_CLIENT_ID: 'redeliver-test', AF_GITHUB_CLIENT_SECRET: 'not-a-real-secret',
        AF_GITHUB_REDIRECT_URI: 'http://app.test/auth/github/callback',
        AF_GITHUB_APP_ID: hub.appId, AF_GITHUB_APP_PRIVATE_KEY: hub.privateKey,
        AF_GITHUB_APP_WEBHOOK_SECRET: hub.secret, AF_GITHUB_API_BASE: hub.base,
      },
    })
    let said = ''
    const port = await new Promise<string>((resolve, reject) => {
      const read = (chunk: Buffer) => {
        said += chunk
        const at = /listening on :(\d+)/.exec(said)?.[1]
        if (at) resolve(at)
      }
      child.stdout!.on('data', read)
      child.stderr!.on('data', read)
      child.once('exit', () => reject(new Error(`the server did not start: ${said}`)))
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
