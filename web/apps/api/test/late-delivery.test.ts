// An event that arrives late does not undo anything that happened since.
//
// GitHub does not promise an order, and a delivery that failed can be sent again
// days later with the payload it had the first time. So each case here loses an
// event, lets something else happen, brings the lost one back, and says what must
// still be true: what GitHub says NOW, and never what the old payload says.
//
// Lost means that the process died with it: the claim is in the ledger and nobody
// stamped it, which is what a deploy in the middle of a delivery leaves.

import { after, before, beforeEach, describe, test } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import type { Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import type postgres from 'postgres'
import { serve } from '@hono/node-server'
import { available, dropOrg, startApi, type ApiHarness } from './harness.ts'
import { FakeHooks, type FakeAttempt, type FakePull } from './fakehooks.ts'
import type { Clock } from '../src/clock.ts'
import { InstallationTokens, type AppConfig } from '../src/github/app.ts'
import { RealRepositoryApi } from '../src/github/api.ts'
import { claimDelivery, closeDelivery, releaseDelivery, CLAIM_TAKEOVER_MS } from '../src/github/deliveries.ts'
import { FORK_APPROVAL_LABEL, sweepTeardowns, type LifecycleDeps } from '../src/github/lifecycle.ts'
import { handleDelivery } from '../src/github/webhook.ts'
import { WORKFLOW_PATH } from '../src/github/setup.ts'

const MINUTE = 60 * 1000

describe('GitHub events that arrive late', {
  skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let h: ApiHarness
  let hub: FakeHooks
  let api: RealRepositoryApi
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
    h = await startApi({ githubWebhookSecret: hub.secret, githubApi: api })
    server = serve({ fetch: h.app.fetch, port: 0 }) as Server
    await new Promise<void>((resolve) => (server.listening ? resolve() : server.once('listening', resolve)))
    here = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  })

  beforeEach(async () => {
    await hub.settled()
    hub.log.length = 0
    hub.intercept = null
    hub.timeoutMs = 10_000
    hub.target = here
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
    for (const id of orgs) await dropOrg(h.admin, id)
    server.closeAllConnections()
    await new Promise<void>((resolve) => server.close(() => resolve()))
    await hub.stop()
    await h.close()
  })

  const sha = () => randomUUID().replaceAll('-', '') + 'abcdef01'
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

  /** An event the process died with, before it wrote anything but the claim. */
  async function missed(name: string, payload: Record<string, unknown>): Promise<FakeAttempt> {
    hub.target = 'http://127.0.0.1:9'
    const attempt = await hub.emit(name, payload)
    hub.target = here
    assert.equal(attempt.statusCode, 0)
    await h.admin`INSERT INTO github_deliveries (delivery_id, event, received_at)
      VALUES (${attempt.guid}, ${name}, ${h.clock.now()})`
    return attempt
  }
  async function heard(name: string, payload: Record<string, unknown>): Promise<FakeAttempt> {
    const attempt = await hub.emit(name, payload)
    assert.equal(attempt.statusCode, 200)
    return attempt
  }
  /** Sent again once the claim is free, with the outcome it left in the ledger. */
  async function returns(attempt: FakeAttempt): Promise<string> {
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    const again = await hub.redeliver(attempt.id)!
    assert.equal(again.statusCode, 200, `the event failed again: ${again.answer}`)
    const [row] = await h.admin<{ outcome: string }[]>`
      SELECT outcome FROM github_deliveries WHERE delivery_id = ${attempt.guid} AND handled_at IS NOT NULL`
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
  const suspended = async () =>
    (await h.admin<{ s: boolean }[]>`
      SELECT suspended_at IS NOT NULL AS s FROM github_installations WHERE installation_id = ${installationId}`)[0]!.s
  const repos = async () =>
    (await h.admin<{ full_name: string; archived: boolean }[]>`
      SELECT full_name, archived_at IS NOT NULL AS archived FROM repositories WHERE org_id = ${orgId} ORDER BY full_name`)
      .map((r) => `${r.full_name.split('/')[1]}${r.archived ? ' archived' : ''}`)
  // As an operator, which is who reads it.
  const checkOf = (headSha: string) => hub.checks.filter((c) => c.head_sha === headSha).at(-1)

  // -------------------------------------------------------------------------
  // An old event after a newer one: pull requests
  // -------------------------------------------------------------------------

  for (const late of [false, true]) {
    test(`author and merge survive missing fields after a ${late ? 'late' : 'fresh'} delivery`, async () => {
      const pr = opened()
      const lost = late ? await missed('pull_request', event('opened', pr)) : null
      const stamp = h.clock.now().toISOString()
      Object.assign(pr, { state: 'closed', merged: true, merged_at: stamp,
        user: { login: 'test-author' }, merged_by: { login: 'test-merger' } })
      if (lost) await returns(lost)
      else await heard('pull_request', event('closed', pr))
      delete pr.user
      delete pr.merged_by
      delete pr.merged_at
      await heard('pull_request', event('edited', pr))
      const [row] = await h.admin`
        SELECT author_login, merged_by, merged_at = ${stamp}::timestamptz AS same_time
        FROM pull_requests WHERE org_id = ${orgId} AND number = ${pr.number}`
      assert.equal(row?.author_login, 'test-author')
      assert.equal(row?.merged_by, 'test-merger')
      assert.equal(row?.same_time, true)
    })
  }

  test('order: opened comes back after closed, and the pull request stays closed', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    Object.assign(pr, { state: 'closed', merged: true })
    await heard('pull_request', event('closed', pr))
    assert.match(await returns(lost), /merged now/)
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
  const fork = (extra: Partial<FakePull> = {}) => opened({ headRepository: 'somebody/fork', ...extra })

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
    assert.match(await returns(lost), /not approved/)
    assert.equal((await pull(pr.number)).approved_sha, null)
  })

  test('a lost withdrawal withdraws, unless the label is back on', async () => {
    const pr = fork()
    pr.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', pr, label))
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    const again = await missed('pull_request', event('unlabeled', pr, label))
    await returns(again)
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    pr.labels = []
    await returns(await missed('pull_request', event('unlabeled', pr, label)))
    assert.equal((await pull(pr.number)).approved_sha, null)
  })

  // Every pair of things that can happen to the pull request of a fork, in both
  // orders, with either of the two lost or both, and both coming back in either
  // order. What is asserted is never the event: it is what GitHub says now.
  type World = { on: string | null; whileOpen?: boolean }
  const HAPPENS: Record<string, {
    can: (pr: FakePull) => boolean
    does: (pr: FakePull, w: World) => Record<string, unknown>
  }> = {
    labeled: { can: (p) => !p.labels.length, does: (p, w) => { p.labels = [FORK_APPROVAL_LABEL]; w.on = p.sha; w.whileOpen = p.state === 'open'; return label } },
    unlabeled: { can: (p) => p.labels.length > 0, does: (p, w) => { p.labels = []; w.on = null; return label } },
    synchronize: { can: (p) => p.state === 'open', does: (p) => { p.sha = sha(); return {} } },
    closed: { can: (p) => p.state === 'open', does: (p) => { p.state = 'closed'; return {} } },
    reopened: { can: (p) => p.state === 'closed', does: (p) => { p.state = 'open'; return {} } },
    converted_to_draft: { can: (p) => !p.draft, does: (p) => { p.draft = true; return {} } },
    ready_for_review: { can: (p) => p.draft, does: (p) => { p.draft = false; return {} } },
  }

  test('every pair of events on a fork, lost and coming late, ends at what GitHub says now', { timeout: 600_000 }, async (t) => {
    const wrong: string[] = []
    let cases = 0
    for (const first of Object.keys(HAPPENS)) for (const second of Object.keys(HAPPENS)) {
      for (const labelled of [false, true]) for (const closed of [false, true]) for (const draft of [false, true]) {
        // Only where one of the two is about it.
        const about = (...names: string[]) => names.includes(first) || names.includes(second)
        if (closed && !about('closed', 'reopened')) continue
        if (draft && !about('converted_to_draft', 'ready_for_review')) continue
        // Can these two happen, in this order, from here?
        const probe: FakePull = { number: 0, title: '', state: closed ? 'closed' : 'open', merged: false, draft, sha: 'x', ref: '', headRepository: null, labels: labelled ? ['x'] : [] }
        if (!HAPPENS[first]!.can(probe)) continue
        HAPPENS[first]!.does(probe, { on: null })
        if (!HAPPENS[second]!.can(probe)) continue
        for (const [lost, order] of [['first', [0]], ['second', [1]], ['both', [0, 1]], ['both', [1, 0]]] as const) {
          cases += 1
          const pr = fork()
          const world: World = { on: null }
          const happens = async (name: string, heardNow: boolean) => {
            const extra = HAPPENS[name]!.does(pr, world)
            h.clock.advance(1000)
            return (heardNow ? heard : missed)('pull_request', event(name, pr, extra))
          }
          await heard('pull_request', event('opened', pr))
          if (labelled) await happens('labeled', true)
          if (draft) await happens('converted_to_draft', true)
          if (closed) await happens('closed', true)
          const attempts = [
            await happens(first, lost === 'second'),
            await happens(second, lost === 'first'),
          ]
          for (const which of order) await returns(attempts[which]!)

          const row = await pull(pr.number)
          const check = await generation(pr.sha)
          const approved = pr.labels.length > 0 && world.on === pr.sha
          const name = `${first}, ${second}, lost ${lost} [${order}] from${labelled ? ' labelled' : ''}${closed ? ' closed' : ''}${draft ? ' draft' : ''}`
          const say = (what: string) => wrong.push(`${name}: ${what}`)
          if (row.state !== pr.state) say(`stored as ${row.state}`)
          if (row.head_sha !== pr.sha) say('stored at an old commit')
          if (row.approved_sha && !approved) say('an approval outlived its label or its commit')
          if (check && ['queued', 'running'].includes(check.state) && !(approved && pr.state === 'open' && !pr.draft)) {
            say(`a check is ${check.state} on a commit that may not run`)
          }
          // A label put on a closed pull request approves nothing, so after a
          // reopen the maintainer is asked for it again.
          const stands = approved && world.whileOpen === true
          if (pr.state === 'open' && stands && !row.approved_sha) say('the approval was lost')
          if (pr.state === 'open' && !pr.draft && stands && check?.state !== 'queued') say(`approved, and its check is ${check?.state}`)
          if (pr.state === 'open' && !pr.draft && !check) say('no check at all')
        }
      }
    }
    t.diagnostic(`${cases} orders`)
    assert.ok(cases > 200, `only ${cases} cases were run`)
    assert.deepEqual(wrong, [], `${wrong.length} of ${cases} orders`)
  })

  test('a lost approval that comes back after the pull request was closed is not written', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    const lost = await missed('pull_request', event('labeled', pr, label))
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    await returns(lost)
    assert.equal((await pull(pr.number)).approved_sha, null)
  })

  test('a withdrawal that never arrives does not leave an approval for later', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', pr, label))
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    pr.labels = []
    // Nobody hears the label come off, and nobody ever will.
    pr.state = 'open'
    await heard('pull_request', event('reopened', pr))
    assert.equal((await pull(pr.number)).approved_sha, null)
    assert.notEqual((await generation(pr.sha))!.state, 'queued')
  })

  test('order: the label comes off between the question and the approval', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    const lost = await missed('pull_request', event('labeled', pr, label))
    let once = true
    hub.intercept = async (method, path, res) => {
      if (!once || method !== 'GET' || !path.endsWith(`/pulls/${pr.number}`)) return false
      once = false
      const answer = event('x', pr).pull_request
      pr.labels = []
      await heard('pull_request', event('unlabeled', pr, label))
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(answer))
      return true
    }
    await returns(lost)
    assert.equal((await pull(pr.number)).approved_sha, null, 'the approval outlived the label')
    assert.equal((await generation(pr.sha))!.state, 'blocked')
  })

  test('GitHub not answering fails the event, and nothing of the old payload is written', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const lost = await missed('pull_request', event('synchronize', pr))
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    hub.intercept = (method, path, res) => {
      if (method !== 'GET' || !/\/pulls\/\d+$/.test(path)) return false
      res.writeHead(502).end('bad gateway')
      return true
    }
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    assert.equal((await hub.redeliver(lost.id)!).statusCode, 500)
    assert.equal((await pull(pr.number)).state, 'closed')
    const left = await h.admin`SELECT 1 FROM github_deliveries WHERE delivery_id = ${lost.guid} AND handled_at IS NOT NULL`
    assert.equal(left.length, 0, 'an event that was not handled reads as handled')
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

  test('approving a fork on time does not start its refused run again beside the one the label starts', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    const refused = run(pr.sha, { status: 'completed', conclusion: 'failure' })
    pr.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', pr, label))
    assert.equal((await generation(pr.sha))!.state, 'queued')
    assert.equal(hub.runs.get(refused)!.run_attempt, 1, 'the customer paid for a run that is refused again')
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

  test('a run is not started again for a check nobody may run', async () => {
    // The question which runs the commit has is asked first. Whatever happens
    // before the answer is used has to count.
    const store = (pr: FakePull, change: postgres.PendingQuery<postgres.Row[]>) => h.admin`
      UPDATE pull_requests SET ${change} WHERE number = ${pr.number} AND repository_id IN (
        SELECT id FROM repositories WHERE org_id = ${orgId})`
    const cases: [string, Partial<FakePull>, (pr: FakePull) => Promise<unknown>][] = [
      ['closed', {}, (pr) => { pr.state = 'closed'; return heard('pull_request', event('closed', pr)) }],
      ['pushed', {}, (pr) => { pr.sha = sha(); return heard('pull_request', event('synchronize', pr)) }],
      ['made a draft', {}, (pr) => { pr.draft = true; return heard('pull_request', event('converted_to_draft', pr)) }],
      ['claimed', {}, (pr) => bind(pr.sha, 1)],
      ['a fork that lost its approval', { headRepository: 'somebody/fork', labels: [FORK_APPROVAL_LABEL] },
        (pr) => { pr.labels = []; return heard('pull_request', event('unlabeled', pr, label)) }],
      // The same, stored by an attempt that died before it stopped the check,
      // so the check still says that it is waiting.
      ['closed, half done', {}, (pr) => store(pr, h.admin`state = 'closed'`)],
      ['pushed, half done', {}, (pr) => store(pr, h.admin`head_sha = 'newer'`)],
      ['made a draft, half done', {}, (pr) => store(pr, h.admin`draft = true`)],
      ['a fork that lost its approval, half done', { headRepository: 'somebody/fork', labels: [FORK_APPROVAL_LABEL] },
        (pr) => store(pr, h.admin`approved_sha = NULL`)],
    ]
    for (const [what, extra, then] of cases) {
      const pr = opened(extra)
      const lost = await missed('pull_request', pr.labels.length ? event('labeled', pr, label) : event('opened', pr))
      const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
      let once = true
      hub.intercept = async (method, path) => {
        if (once && method === 'GET' && path.endsWith('/actions/runs')) { once = false; await then(pr) }
        return false
      }
      await returns(lost)
      hub.intercept = null
      assert.equal(once, false, `${what}: the runs were never asked for`)
      assert.equal(hub.runs.get(id)!.run_attempt, 1, `${what}, and the customer's workflow was started again`)
    }
  })

  test('a second attempt that reported nothing ends the check instead of running a third time', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success', run_attempt: 2 })
    await returns(lost)
    assert.equal(hub.runs.get(id)!.run_attempt, 2)
    assert.equal((await generation(pr.sha))!.state, 'unverified')
  })

  test('GitHub refusing a second start leaves the check to the attempt that is running', async () => {
    const pr = opened()
    const lost = await missed('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    hub.intercept = (method, path) => {
      // Another late event started it after this one had read the list.
      if (method === 'POST' && path.endsWith('/rerun')) Object.assign(hub.runs.get(id)!, { status: 'in_progress', conclusion: null, run_attempt: 2 })
      return false
    }
    assert.match(await returns(lost), /running again already/)
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('a fork whose label came off without a word is not run again when its run ends', async () => {
    const pr = fork({ labels: [FORK_APPROVAL_LABEL] })
    const lost = await missed('pull_request', event('labeled', pr, label))
    const id = run(pr.sha)
    const end = runEvent('completed', id)
    await returns(lost)
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    pr.labels = []
    Object.assign(hub.runs.get(id)!, { status: 'completed', conclusion: 'success' })
    Object.assign(end.workflow_run, { status: 'completed', conclusion: 'success', updated_at: h.clock.now().toISOString() })
    await heard('workflow_run', end)
    assert.equal(hub.runs.get(id)!.run_attempt, 1)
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

  test('Re-run on a fork needs the approval of exactly that commit, and our own branch needs none', async () => {
    const press = async (pr: FakePull, on = pr.sha) => {
      const id = run(on, { status: 'completed', conclusion: 'success' })
      await h.admin`UPDATE pr_generations SET workflow_run_id = ${id}, finished_at = ${h.clock.now()},
        state = CASE WHEN state = 'blocked' THEN state ELSE 'failed' END WHERE head_sha = ${on}`
      await heard('check_run', rerun(on))
      return { state: (await generation(on))!.state, detail: (await generation(on))!.detail, runs: hub.runs.get(id)!.run_attempt }
    }
    const approve = async (pr: FakePull) => {
      pr.labels = [FORK_APPROVAL_LABEL]
      await heard('pull_request', event('labeled', pr, label))
    }

    const bare = fork()
    await heard('pull_request', event('opened', bare))
    const without = await press(bare)
    assert.equal(without.state, 'blocked')
    assert.equal(without.runs, 1, 'a stranger\'s code was run and nobody had approved it')
    assert.match(without.detail!, new RegExp(FORK_APPROVAL_LABEL))

    const pushed = fork()
    await heard('pull_request', event('opened', pushed))
    await approve(pushed)
    const older = pushed.sha
    pushed.sha = sha()
    await heard('pull_request', event('synchronize', pushed))
    assert.deepEqual([(await press(pushed)).state, (await press(pushed)).runs], ['blocked', 1], 'the label was for an older commit')
    const old = await press(pushed, older)
    assert.deepEqual([old.state, old.runs], ['blocked', 1], 'the older commit is not the one the label is on now')

    const silent = fork()
    await heard('pull_request', event('opened', silent))
    await approve(silent)
    silent.labels = []
    const gone = await press(silent)
    assert.deepEqual([gone.state, gone.runs], ['blocked', 1], 'the label came off and nobody told us')

    const right = fork()
    await heard('pull_request', event('opened', right))
    await approve(right)
    const good = await press(right)
    assert.deepEqual([good.state, good.runs], ['queued', 2])

    const ours = opened()
    await heard('pull_request', event('opened', ours))
    const own = await press(ours)
    assert.deepEqual([own.state, own.runs], ['queued', 2])
  })

  /** The check of one pull request, which another can share its commit with. */
  const checkOn = async (number: number) =>
    (await h.admin<{ id: string; check: string; state: string; attempt: number; detail: string | null }[]>`
      SELECT g.id, g.check_run_id::text AS check, g.state::text AS state, g.attempt, g.detail
      FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id JOIN repositories r ON r.id = p.repository_id
      WHERE r.org_id = ${orgId} AND p.number = ${number}`)[0]!
  const failedRun = async (pr: FakePull) => {
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    await h.admin`UPDATE pr_generations SET state = 'failed', workflow_run_id = ${id}, finished_at = ${h.clock.now()}
      WHERE id = ${(await checkOn(pr.number)).id}::uuid`
    return hub.runs.get(id)!
  }
  const pressOn = async (pr: FakePull) => {
    const payload = rerun(pr.sha)
    payload.check_run.id = Number((await checkOn(pr.number)).check)
    await heard('check_run', payload)
  }
  const pressAll = (pr: FakePull) => {
    const { check_run: { head_sha }, ...rest } = rerun(pr.sha)
    return heard('check_suite', { ...rest, check_suite: { id: 1, head_sha } })
  }

  for (const first of ['ours', 'the fork']) {
    test(`a stranger's fork at our commit does not stop Re-run on ours, and its own check still waits: ${first} opened first`, async () => {
      const commit = sha()
      const ours = opened({ sha: commit })
      const theirs = fork({ sha: commit })
      for (const pr of first === 'ours' ? [ours, theirs] : [theirs, ours]) {
        await heard('pull_request', event('opened', pr))
        h.clock.advance(1000)
      }
      const started = await failedRun(ours)
      const strangers = await failedRun(theirs)
      assert.notEqual((await checkOn(ours.number)).check, (await checkOn(theirs.number)).check)

      await pressOn(theirs)
      assert.deepEqual([(await checkOn(theirs.number)).state, strangers.run_attempt], ['blocked', 1])
      assert.match((await checkOn(theirs.number)).detail!, new RegExp(FORK_APPROVAL_LABEL))
      assert.deepEqual([(await checkOn(ours.number)).state, started.run_attempt], ['failed', 1])

      await pressOn(ours)
      assert.deepEqual([(await checkOn(ours.number)).state, started.run_attempt], ['queued', 2])

      const again = await failedRun(ours)
      await pressAll(ours)
      assert.deepEqual([(await checkOn(ours.number)).state, again.run_attempt], ['queued', 2])
      assert.deepEqual([(await checkOn(theirs.number)).state, strangers.run_attempt], ['blocked', 1])
    })
  }

  for (const first of ['ours', 'the fork']) {
    test(`Re-run on our old check, after GitHub failed while the new one was made, starts ours again: ${first} opened first`, async () => {
      const commit = sha()
      const ours = opened({ sha: commit })
      const theirs = fork({ sha: commit })
      for (const pr of first === 'ours' ? [ours, theirs] : [theirs, ours]) {
        await heard('pull_request', event('opened', pr))
        h.clock.advance(1000)
      }
      const strangers = await failedRun(theirs)
      const started = await failedRun(ours)
      const old = rerun(commit)
      old.check_run.id = Number((await checkOn(ours.number)).check)

      hub.intercept = (method, path, res) => {
        if (method !== 'POST' || !path.endsWith('/check-runs')) return false
        res.writeHead(503).end('unavailable')
        return true
      }
      await hub.emit('check_run', old)
      hub.intercept = null
      // Ours has no check of its own now, and the pull request still shows the old one.
      assert.equal((await checkOn(ours.number)).check, null)
      assert.notEqual((await checkOn(theirs.number)).check, null)
      assert.deepEqual([(await checkOn(ours.number)).attempt, started.run_attempt], [2, 2])

      started.status = 'completed'
      await heard('check_run', old)
      assert.deepEqual([(await checkOn(ours.number)).attempt, started.run_attempt], [3, 3])
      assert.deepEqual([(await checkOn(theirs.number)).attempt, (await checkOn(theirs.number)).state, strangers.run_attempt], [1, 'failed', 1])
    })
  }

  test('Re-run all on a commit of ours and of an approved fork starts ours, and leaves the other as it is', async () => {
    const commit = sha()
    const theirs = fork({ sha: commit })
    await heard('pull_request', event('opened', theirs))
    theirs.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', theirs, label))
    const ours = opened({ sha: commit })
    await heard('pull_request', event('opened', ours))
    const other = await failedRun(theirs)
    const started = await failedRun(ours)
    await pressAll(ours)
    assert.deepEqual([(await checkOn(ours.number)).state, started.run_attempt], ['queued', 2])
    assert.deepEqual([(await checkOn(theirs.number)).state, other.run_attempt], ['failed', 1], 'queued with nothing started for it')

    // Ours is closed, and the fork is the one still open.
    await failedRun(ours)
    ours.state = 'closed'
    await heard('pull_request', event('closed', ours))
    await pressAll(ours)
    assert.deepEqual([(await checkOn(theirs.number)).state, other.run_attempt], ['queued', 2])
  })

  test('Re-run on a closed fork leaves its check as it ended', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.state = 'closed'
    await heard('pull_request', event('closed', pr))
    const ended = await failedRun(pr)
    await pressOn(pr)
    assert.deepEqual([(await checkOn(pr.number)).state, ended.run_attempt], ['failed', 1])
  })

  test('an approval label GitHub does not show yet is not taken as done, and approves when it does', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    const attempt = await hub.emit('pull_request', event('labeled', pr, label))
    assert.equal(attempt.statusCode, 500)
    assert.equal((await pull(pr.number)).approved_sha, null)
    pr.labels = [FORK_APPROVAL_LABEL]
    await returns(attempt)
    assert.equal((await pull(pr.number)).approved_sha, pr.sha)
    assert.equal((await generation(pr.sha))!.state, 'queued')
  })

  test('the label comes off between the question and the Re-run', async () => {
    const pr = fork()
    await heard('pull_request', event('opened', pr))
    pr.labels = [FORK_APPROVAL_LABEL]
    await heard('pull_request', event('labeled', pr, label))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    await h.admin`UPDATE pr_generations SET state = 'failed', workflow_run_id = ${id} WHERE head_sha = ${pr.sha}`
    let once = true
    hub.intercept = async (method, path, res) => {
      if (!once || method !== 'GET' || !path.endsWith(`/pulls/${pr.number}`)) return false
      once = false
      const answer = event('x', pr).pull_request
      pr.labels = []
      await heard('pull_request', event('unlabeled', pr, label))
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(answer))
      return true
    }
    await heard('check_run', rerun(pr.sha))
    assert.equal(hub.runs.get(id)!.run_attempt, 1)
    assert.notEqual((await generation(pr.sha))!.state, 'queued')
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
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ id: installationId, account: { login: slug }, suspended_at: null }))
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

  // What takes a repository away, and who can be asked about it.
  const LEAVES: Record<string, { name: string; payload: () => Record<string, unknown>; at: () => void }> = {
    removed: {
      name: 'installation_repositories',
      payload: () => ({ action: 'removed', installation: account(), repositories_added: [], repositories_removed: [hubRepo(installationId + 1, 'app')] }),
      at: () => { covers().repos.length = 0 },
    },
    deleted: { name: 'repository', payload: () => about('deleted', 'app'), at: () => { covers().repos.length = 0 } },
    archived: { name: 'repository', payload: () => about('archived', 'app'), at: () => { covers().repos[0]!.archived = true } },
  }
  for (const [what, it] of Object.entries(LEAVES)) {
    test(`a repository is ${what} while GitHub's API is down: on time it is archived at once, without a key as well`, async () => {
      it.at()
      hub.intercept = away
      const before = hub.requests.length
      await heard(it.name, it.payload())
      assert.deepEqual(await repos(), ['app archived'])
      assert.equal(hub.requests.length, before, 'GitHub was asked before access was taken away')

      await h.admin`UPDATE repositories SET archived_at = NULL WHERE org_id = ${orgId}`
      await handleDelivery(h.pool, h.clock, it.name, it.payload(), { analytics: h.analytics, api: null })
      assert.deepEqual(await repos(), ['app archived'])
    })

    test(`a repository was ${what} and the event comes late while GitHub's API is down: it fails, and archives when it comes again`, async () => {
      it.at()
      const lost = await missed(it.name, it.payload())
      hub.intercept = away
      h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
      assert.equal((await hub.redeliver(lost.id)!).statusCode, 500)
      assert.deepEqual(await repos(), ['app'])
      hub.intercept = null
      await returns(lost)
      assert.deepEqual(await repos(), ['app archived'])
    })
  }

  test('a repository removed from an installation that is not recorded here makes no organization', async () => {
    const login = `${slug}-stranger`
    await handleDelivery(h.pool, h.clock, 'installation_repositories', {
      action: 'removed', installation: { id: installationId + 9, account: { login, type: 'Organization' } },
      repositories_added: [], repositories_removed: [hubRepo(installationId + 1, 'app')],
    }, { analytics: h.analytics, api: null })
    assert.equal(await tenants(login), 0)
    assert.deepEqual(await repos(), ['app'])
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

  const moved = (to: string, newInstallation: number) => ({
    action: 'transferred', installation: { id: newInstallation }, organization: { login: to },
    repository: { ...hubRepo(installationId + 1, 'app'), full_name: `${to}/app`, owner: { login: to, type: 'Organization' } },
    changes: { owner: { from: { organization: { login: slug } } } },
  })
  const tenants = async (login: string) =>
    (await h.admin`SELECT 1 FROM organizations WHERE github_login = ${login}`).length

  test('a late transfer makes no tenant for an owner nobody verified', async () => {
    const to = `${slug}-new`
    const theirs = installationId + 7
    const [repo] = hub.installations.get(installationId)!.repos.splice(0)
    // At GitHub the installation in the event belongs to somebody else.
    hub.installations.set(theirs, { login: 'somebody-else', suspended: false, repos: [{ ...repo!, full_name: `${to}/app` }] })
    await returns(await missed('repository', moved(to, theirs)))
    assert.equal(await tenants(to), 0)
    assert.deepEqual(await repos(), ['app archived'])
    hub.installations.delete(theirs)
  })

  test('order: a transfer comes back after the repository was moved back', async () => {
    const lost = await missed('repository', moved(`${slug}-new`, installationId + 8))
    assert.match(await returns(lost), /is back with/)
    assert.deepEqual(await repos(), ['app'])
    assert.equal(await tenants(`${slug}-new`), 0)
  })

  test('an installation that is on another account at GitHub writes nothing for the one in the event', async () => {
    const lost = await missed('installation', installed('created', { repositories: [] }))
    hub.installations.get(installationId)!.login = 'somebody-else'
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    assert.equal((await hub.redeliver(lost.id)!).statusCode, 500)
    assert.equal((await h.admin`SELECT 1 FROM github_installations WHERE installation_id = ${installationId}`).length, 0)
  })

  test('a public repository the installation does not cover is not recorded', async () => {
    const docs = { ...hubRepo(installationId + 3, 'docs'), private: false }
    hub.elsewhere.push(docs)
    await returns(await missed('installation_repositories', {
      action: 'added', installation: account(), repositories_added: [docs], repositories_removed: [],
    }))
    assert.deepEqual(await repos(), ['app'])
  })

  // Without the token, which is good for an hour. Four of the six for a pull
  // request are the check and the comment, which an event on time costs as well.
  test('what one late event costs an organization with a thousand repositories', async () => {
    const held = hub.installations.get(installationId)!
    for (let i = 0; i < 1000; i += 1) held.repos.push(hubRepo(installationId + 100 + i, `r${i}`))
    const cost = async (name: string, payload: Record<string, unknown>) => {
      const lost = await missed(name, payload)
      const before = hub.requests.length
      await returns(lost)
      return hub.requests.slice(before).filter((r) => !r.endsWith('/access_tokens')).length
    }
    const change = (repos: unknown[]) => ({ action: 'added', installation: account(), repositories_added: repos, repositories_removed: [] })
    assert.equal(await cost('repository', about('edited', 'app')), 3)
    assert.equal(await cost('installation_repositories', change(held.repos.slice(0, 10))), 21)
    assert.equal(await cost('installation_repositories', change(held.repos.slice(0, 500))), 12)
    const pr = opened()
    assert.equal(await cost('pull_request', event('opened', pr)), 6)
    assert.equal(await cost('pull_request', event('edited', pr)), 5)
  })

  test('a pull request whose installation event was lost as well fails until that one is back', async () => {
    const pr = opened()
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const created = await missed('installation', installed('created', { repositories: hub.installations.get(installationId)!.repos }))
    const lost = await missed('pull_request', event('opened', pr))
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    // The pull request first, which is the order that would lose it for good.
    assert.equal((await hub.redeliver(lost.id)!).statusCode, 500)
    assert.equal((await hub.redeliver(created.id)!).statusCode, 200)
    // Nothing remembers that this one is late, and by its own time it is.
    assert.equal((await hub.redeliver(lost.id)!).statusCode, 200)
    assert.ok(checkOf(pr.sha), 'the first pull request of a new customer never got its check')
  })

  for (const { what, installation, repositories } of [
    { what: 'of a new customer', installation: false, repositories: false },
    { what: 'of a customer who installed the App again', installation: false, repositories: true },
    { what: 'in a repository that was just added', installation: true, repositories: false },
  ]) {
    test(`a pull request ${what} that is heard before that is recorded, gets its check`, async () => {
      const pr = opened()
      const all = hub.installations.get(installationId)!.repos
      if (!repositories) await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
      if (!installation) await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
      const recorded = installation
        ? { name: 'installation_repositories', payload: { action: 'added', installation: account(), repositories_added: all, repositories_removed: [] } }
        : { name: 'installation', payload: installed('created', { repositories: all }) }
      // On time and for the first time, so nothing says that it is late.
      const early = await hub.emit('pull_request', event('opened', pr))
      assert.equal(early.statusCode, 500, 'GitHub was told that the event was taken, so nobody can ask for it again')
      await heard(recorded.name, recorded.payload)
      assert.equal((await hub.redeliver(early.id)!).statusCode, 200)
      assert.ok(checkOf(pr.sha), 'the pull request never got its check')
    })
  }

  test('a pull request heard before the new name of its repository gets its check at once', async () => {
    const old = repository
    const renamed = `${slug}/renamed`
    hub.installations.get(installationId)!.repos[0]!.full_name = renamed
    repository = renamed
    const pr = opened()
    // As GitHub sends it: the number of the repository stays, only the name moves.
    const body = event('opened', pr)
    ;(body.repository as Record<string, unknown>).id = installationId + 1
    // The old name leads to the same repository at GitHub.
    hub.pulls.set(`${old}#${pr.number}`, pr)
    await heard('pull_request', body)
    assert.ok(checkOf(pr.sha), 'the pull request never got its check')
  })

  for (const { what, number } of [
    { what: 'has one with the same number', number: true },
    { what: 'has none with that number', number: false },
  ]) {
    test(`a new repository took over the old name and ${what}: only the right one gets a check`, async () => {
      const old = repository
      const renamed = `${slug}/renamed`
      const [ours] = hub.installations.get(installationId)!.repos
      ours!.full_name = renamed
      hub.installations.get(installationId)!.repos.push(hubRepo(installationId + 9, 'app'))
      const other = opened()
      if (!number) hub.pulls.delete(`${old}#${other.number}`)
      repository = renamed
      const pr = opened({ number: other.number })
      const body = event('opened', pr)
      ;(body.repository as Record<string, unknown>).id = installationId + 1
      const early = await hub.emit('pull_request', body)
      assert.equal(checkOf(other.sha), undefined, 'a check was started on a pull request nobody sent an event about')
      assert.equal(early.statusCode, 500, 'the new name is on its way, and this event was taken as done')
      await heard('repository', { ...about('renamed', 'renamed'), changes: { repository: { name: { from: 'app' } } } })
      assert.equal((await hub.redeliver(early.id)!).statusCode, 200)
      assert.ok(checkOf(pr.sha), 'the pull request never got its check')
      assert.equal(checkOf(other.sha), undefined)
    })
  }

  test('a pull request in a repository the App was taken off is still answered, and not asked for again', async () => {
    const pr = opened()
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const body = event('opened', pr)
    hub.installations.delete(installationId)
    await heard('pull_request', body)
    assert.equal(checkOf(pr.sha), undefined)
  })

  // -------------------------------------------------------------------------
  // Nothing is given on the word of an event, whether or not we know that it is old
  // -------------------------------------------------------------------------

  type Gives = {
    /** What GitHub was like when the event happened, and the event. */
    event: () => { name: string; payload: Record<string, unknown> }
    /** What happens at GitHub before anybody handles it. */
    then: () => Promise<unknown>
    /** What it must not give any more. */
    given: () => Promise<boolean>
  }
  const covers = () => hub.installations.get(installationId)!
  const suspendAtGitHub = async () => {
    covers().suspended = true
    await h.admin`UPDATE github_installations SET suspended_at = now() WHERE installation_id = ${installationId}`
  }
  let current: FakePull
  const GIVES: Record<string, Gives> = {
    created: {
      event: () => ({ name: 'installation', payload: installed('created', { repositories: covers().repos }) }),
      then: suspendAtGitHub, given: async () => !(await suspended()),
    },
    unsuspend: {
      event: () => ({ name: 'installation', payload: installed('unsuspend') }),
      then: suspendAtGitHub, given: async () => !(await suspended()),
    },
    new_permissions_accepted: {
      event: () => ({ name: 'installation', payload: installed('new_permissions_accepted') }),
      then: suspendAtGitHub, given: async () => !(await suspended()),
    },
    'a repository added': {
      event: () => {
        const docs = hubRepo(installationId + 2, 'docs')
        return { name: 'installation_repositories', payload: { action: 'added', installation: account(), repositories_added: [docs], repositories_removed: [] } }
      },
      then: async () => {}, given: async () => (await repos()).includes('docs'),
    },
    'a repository unarchived': {
      event: () => ({ name: 'repository', payload: about('unarchived', 'app') }),
      then: async () => {
        covers().repos[0]!.archived = true
        await h.admin`UPDATE repositories SET archived_at = now() WHERE org_id = ${orgId}`
      },
      given: async () => (await repos()).includes('app'),
    },
    'the approval of a fork': {
      event: () => {
        current = fork({ labels: [FORK_APPROVAL_LABEL] })
        return { name: 'pull_request', payload: event('labeled', current, label) }
      },
      then: async () => { current.labels = [] },
      given: async () => (await pull(current.number))?.approved_sha != null,
    },
  }
  /** GitHub out of reach for the questions, and not for its deliveries. */
  const away = (method: string, path: string, res: import('node:http').ServerResponse) => {
    if (method !== 'GET' || !/\/pulls\/\d+$|^\/app\/installations\/|^\/repositories\/|^\/installation\/repositories/.test(path)) return false
    res.writeHead(502).end('bad gateway')
    return true
  }

  for (const [what, it] of Object.entries(GIVES)) {
    test(`failed, sent again, failed, sent again, and GitHub changed in between: ${what}`, async () => {
      const { name, payload } = it.event()
      hub.intercept = away
      const attempt = await hub.emit(name, payload)
      assert.equal(attempt.statusCode, 500)
      await it.then()
      assert.equal((await hub.redeliver(attempt.id)!).statusCode, 500)
      assert.equal(await it.given(), false, 'given by an attempt that failed')
      hub.intercept = null
      const last = await hub.redeliver(attempt.id)!
      assert.equal(last.statusCode, 200, last.answer)
      assert.equal(await it.given(), false, 'given on the word of an old event')
    })

    test(`held back by GitHub and heard for the first time after the opposite: ${what}`, async () => {
      const { name, payload } = it.event()
      await it.then()
      await hub.emit(name, payload)
      assert.equal(await it.given(), false, 'given on the word of an old event')
    })

    test(`without an App key it fails: ${what}`, async () => {
      if (name(what) === 'pull_request') return
      const { name: kind, payload } = it.event()
      await it.then()
      await assert.rejects(
        handleDelivery(h.pool, h.clock, kind, payload, { analytics: h.analytics, api: null }), /no GitHub App key/)
      assert.equal(await it.given(), false)
    })
  }
  function name(what: string): string {
    return what === 'the approval of a fork' ? 'pull_request' : 'installation'
  }

  test('GitHub answering a moment behind its own event does not turn a new customer away', async () => {
    await h.admin`DELETE FROM github_installations WHERE installation_id = ${installationId}`
    await h.admin`DELETE FROM repositories WHERE org_id = ${orgId}`
    const held = covers()
    const all = held.repos.splice(0)
    hub.installations.delete(installationId)
    let asked = 0
    hub.intercept = (method, path) => {
      if (method === 'GET' && path === `/app/installations/${installationId}` && (asked += 1) === 2) hub.installations.set(installationId, held)
      if (method === 'GET' && path.startsWith('/repositories/')) setImmediate(() => { if (!held.repos.length) held.repos.push(...all) })
      return false
    }
    await heard('installation', installed('created', { repositories: all }))
    assert.equal(await suspended(), false)
    assert.deepEqual(await repos(), ['app'])
  })

  test('a repository added while the App was suspended is recorded when it is resumed', async () => {
    await suspendAtGitHub()
    const docs = hubRepo(installationId + 2, 'docs')
    covers().repos.push(docs)
    await returns(await missed('installation_repositories', {
      action: 'added', installation: account(), repositories_added: [docs], repositories_removed: [],
    }))
    assert.deepEqual(await repos(), ['app'])
    covers().suspended = false
    await heard('installation', installed('unsuspend'))
    assert.deepEqual(await repos(), ['app', 'docs'])
  })

  test('order: two copies of an event that failed arrive together, and one of them runs', async () => {
    hub.intercept = away
    const attempt = await hub.emit('installation', installed('unsuspend'))
    assert.equal(attempt.statusCode, 500)
    hub.intercept = null
    const before = hub.requests.length
    let both: Promise<FakeAttempt>[] = []
    // Both have read the free claim before either takes it.
    await h.admin.begin(async (tx) => {
      await tx`SELECT 1 FROM github_deliveries WHERE delivery_id = ${attempt.guid} FOR UPDATE`
      both = [hub.redeliver(attempt.id)!, hub.redeliver(attempt.id)!]
      await eventually(async () =>
        (await h.admin`SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
          AND wait_event_type = 'Lock' AND query LIKE '%UPDATE github_deliveries SET received_at%'`).length === 2)
    })
    assert.deepEqual((await Promise.all(both)).map((a) => a.statusCode).sort(), [200, 503])
    const asked = hub.requests.slice(before).filter((r) => r === `GET /app/installations/${installationId}`)
    assert.equal(asked.length, 1, 'both copies ran')
  })

  test('one repository GitHub does not confirm costs the others nothing, and the event is not taken as done', async () => {
    const docs = hubRepo(installationId + 2, 'docs')
    const gone = hubRepo(installationId + 3, 'gone')
    covers().repos.push(docs)
    const attempt = await hub.emit('installation_repositories', {
      action: 'added', installation: account(), repositories_added: [docs, gone], repositories_removed: [],
    })
    assert.equal(attempt.statusCode, 500)
    assert.deepEqual(await repos(), ['app', 'docs'])
    // Sent again it is known to be late, and what GitHub says is the end of it.
    assert.equal((await hub.redeliver(attempt.id)!).statusCode, 200)
    assert.deepEqual(await repos(), ['app', 'docs'])
  })

  test('order: a rename is heard after the next one, and the newest name stands', async () => {
    covers().repos[0]!.full_name = `${slug}/third`
    await heard('repository', about('renamed', 'second', { repository: { name: { from: 'app' } } }))
    assert.deepEqual(await repos(), ['third'])
  })

  test('an event that failed twice is still as old as its first arrival', async () => {
    const pr = opened()
    await heard('pull_request', event('opened', pr))
    const id = run(pr.sha, { status: 'completed', conclusion: 'success' })
    await bind(pr.sha, id)
    // Nothing in a Re-run says when it was pressed, so only the ledger knows.
    const fails = (method: string, path: string, res: import('node:http').ServerResponse) => {
      if (method !== 'GET' || !path.includes('/actions/runs/')) return false
      res.writeHead(502).end('bad gateway')
      return true
    }
    hub.target = 'http://127.0.0.1:9'
    const pressed = await hub.emit('check_run', rerun(pr.sha))
    hub.target = here
    await h.admin`INSERT INTO github_deliveries (delivery_id, event, received_at, first_received_at)
      VALUES (${pressed.guid}, 'check_run', ${h.clock.now()}, ${h.clock.now()})`
    h.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    hub.intercept = fails
    assert.equal((await hub.redeliver(pressed.id)!).statusCode, 500)
    h.clock.advance(MINUTE)
    // The check has finished since the button was pressed, and before the second failure.
    await h.admin`UPDATE pr_generations SET state = 'failed', finished_at = ${h.clock.now()} WHERE head_sha = ${pr.sha}`
    h.clock.advance(MINUTE)
    await h.admin`UPDATE github_deliveries SET received_at = ${h.clock.now()} WHERE delivery_id = ${pressed.guid}`
    hub.intercept = null
    assert.equal((await hub.redeliver(pressed.id)!).statusCode, 200)
    assert.equal((await generation(pr.sha))!.attempt, 1, 'an old press started a new attempt')
  })

  test('a repository that was removed does not archive another that has its name by now', async () => {
    const old = hubRepo(installationId + 5, 'app')
    await returns(await missed('installation_repositories', {
      action: 'removed', installation: account(), repositories_added: [], repositories_removed: [old],
    }))
    assert.deepEqual(await repos(), ['app'])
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
    await releaseDelivery(h.pool, h.clock, { deliveryId: id, login: null, heldSince: retry.heldSince })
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

  async function eventually(check: () => Promise<boolean>): Promise<void> {
    const until = Date.now() + 20_000
    while (!(await check())) {
      assert.ok(Date.now() < until, 'waited twenty seconds for something that did not happen')
      await new Promise((resolve) => setTimeout(resolve, 20))
    }
  }
})
