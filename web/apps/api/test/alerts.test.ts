// The timer and the alerts, against a real database and a receiver on this
// machine.
//
// THE ORDERINGS. A result, a setting, a timer and a receiver meet in any order,
// and each one below is a test of its own:
//
//   the result, then the setting            told once, on the next pass
//   the setting, then the result            told once
//   the setting removed while a run is on   nothing is sent and nothing breaks
//   the timer removed while its run is on   the run still ends and is told
//   the same result twice                   one message
//   two results at once, two servers        one message
//   an older result after a newer one       nothing
//   the receiver down for an hour           every message, in order, once each
//   the timer due while the server is down  one run, when it is back
//   the timer due long ago                  no run, and a message that says so
//   the run never starts                    a message
//   the run never reports                   a message
//   the run reports after that              a message that it is good again
//   the end before the start                the end stands
//   the server stops while it asks GitHub   it asks again, for the same run
//   a receiver never answers, a timer due   the timer starts in time
//   suspended while a message waits         nothing is sent until it is lifted
//   deleted while a message waits           nothing is sent, and it is taken away
//
// Results arrive the way an engine sends them, over /v1/events. Nothing here
// writes a verdict into the database.

import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, createHmac, randomBytes, randomUUID } from 'node:crypto'
import {
  adminUrl, available, callProcedure, dropOrg, errorCode, seedOrg, signInAs, startApi,
  type ApiHarness, type Org, type SignedIn,
} from './harness.ts'
import { setPermissionResolver } from '../src/permissions.ts'
import { claimsOf } from '../src/checkhistory.ts'
import { openApiDocument } from '../src/openapi.ts'
import { startReceiver, RECEIVER_HOST, type Receiver } from './alertreceiver.ts'
import { GitHubUnavailable } from '../src/auth/github.ts'
import { keyringFrom } from '../src/providers/seal.ts'
import { reseal } from '../src/providers/reseal.ts'
import {
  BUDGET_MS, KEEP_TRYING_MS, LATEST_START_MS, runAlertsOnce, runTimersOnce, startAlertsWorker, type AlertDeps,
} from '../src/alerts/worker.ts'
import { MAX_ORG_CHANNELS, MAX_ORG_TIMERS } from '../src/alerts/store.ts'
import { advanceDeletion } from '../src/enterprise/deletion.ts'
import { START_WAIT_MS } from '../src/alerts/scheduled.ts'

const hasDatabase = await available()
/** The commit the jobs here are started for, and check out. */
const SHA = 'e'.repeat(40)
const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

describe('the timer and the alerts', {
  skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let h: ApiHarness
  let receiver: Receiver
  let deps: AlertDeps
  let org: Org
  let owner: SignedIn
  let token: string
  const orgs: Org[] = []
  const secret = randomBytes(32).toString('base64')
  const keyring = keyringFrom({ AF_PROVIDER_KEY_SECRET: secret })!

  before(async () => {
    h = await startApi({ keyring })
    receiver = await startReceiver()
    deps = {
      pool: h.pool, clock: h.clock, github: h.github, send: receiver.localSender(), keyring,
      mailer: h.mailer, hostedRequiredPlan: null, consoleBase: 'https://console.test/',
      log: (message, error) => { throw new Error(message, { cause: error }) },
    }
  })
  after(async () => {
    await receiver.close()
    await h.close()
  })

  let jobs = 0
  /** A token as a job gets it. `event` is what GitHub signed, null for a token
   *  somebody typed into a file. Each call is another job, unless it names one. */
  async function engineToken(
    o: Org, event: string | null = 'push', ref = 'refs/heads/main', repository = o.repository, runId = (jobs += 1),
  ): Promise<string> {
    const value = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix, workflow)
      VALUES (${o.orgId}, 'ci', ${createHash('sha256').update(value).digest()}, 'aft_test',
              ${event === null ? null : claimsOf({ repository, repositoryId: '1', event, ref, sha: SHA, runId, runAttempt: 1 })}::text::jsonb)`
    return value
  }

  async function newOrg(label: string): Promise<Org> {
    const o = await seedOrg(h.admin, label)
    orgs.push(o)
    await h.admin`
      INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
      VALUES (${o.orgId}, ${Math.floor(Math.random() * 1e9)}, ${o.slug}, 'Organization')`
    h.github.addWorkflow(o.repository, 'antifailure.yml')
    return o
  }

  beforeEach(async () => {
    receiver.received.length = 0
    receiver.answer = 200
    org = await newOrg('alerts')
    owner = await signInAs(h, org, 'owner')
    token = await engineToken(org)
  })
  /** A worker that a test which fails does not leave running. */
  const working: ReturnType<typeof startAlertsWorker>[] = []
  function work(...args: Parameters<typeof startAlertsWorker>): ReturnType<typeof startAlertsWorker> {
    const worker = startAlertsWorker(...args)
    working.push(worker)
    return worker
  }
  afterEach(async () => {
    await Promise.all(working.splice(0).map((w) => w.stop()))
    h.github.reset()
    for (const o of orgs.splice(0)) await dropOrg(h.admin, o.orgId)
  })

  const pass = async (with_: AlertDeps = deps): Promise<void> => {
    await runTimersOnce(with_)
    await runAlertsOnce(with_)
  }

  async function ok(path: string, input: unknown, session = owner, type: 'query' | 'mutation' = 'mutation'): Promise<any> {
    const res = await callProcedure(h, session, path, type, input)
    assert.equal(res.status, 200, JSON.stringify(res.body))
    return (res.body as any).result.data
  }
  /** What the page shows. A new session each time, because the clock here jumps by
   *  days and a session ends. */
  const get = async (): Promise<any> => {
    owner = await signInAs(h, org, 'owner')
    return ok('alerts.get', { repository: org.repository }, owner, 'query')
  }

  async function webhook(branch?: string, path = 'hook-abcd'): Promise<{ id: string; signingSecret: string }> {
    return ok('alerts.addChannel', {
      repository: org.repository, kind: 'webhook', address: `https://${RECEIVER_HOST}:${receiver.port}/${path}`,
      ...(branch ? { branch } : {}),
    })
  }

  async function send(events: { type: string; payload: unknown; at?: Date; envId?: string }[], as = token): Promise<any> {
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${as}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        events: events.map((e, i) => ({
          id: randomUUID(), type: e.type, sequence: i + 1,
          // The engine names an environment after the project and the branch.
          envId: e.envId ?? `af-${org.slug}-${(e.payload as { branch?: string }).branch ?? 'main'}`,
          occurredAt: (e.at ?? h.clock.now()).toISOString(), payload: e.payload,
        })),
      }),
    })
    const body = await res.json() as any
    assert.equal(body.rejected, 0, JSON.stringify(body))
    return body
  }

  /** One run of the engine, as af test reports it. */
  async function result(
    verdicts: Record<string, string>, options: { branch?: string; at?: Date; runId?: string; as?: string; project?: string } = {},
  ): Promise<void> {
    const at = options.at ?? h.clock.now()
    const base = {
      repository: org.repository, branch: options.branch ?? 'main',
      run_id: options.runId ?? `run_${randomUUID()}`, kind: 'workflows', checked_out: SHA, project: options.project ?? 'shop',
    }
    await send([
      { type: 'run.started', payload: { ...base, started_at: at.toISOString() }, at },
      ...Object.entries(verdicts).map(([workflow, value]) =>
        ({ type: 'verdict.recorded', payload: { ...base, workflow, value }, at })),
      { type: 'run.finished', payload: { ...base, state: 'complete' }, at },
    ], options.as ?? (options.branch ? await engineToken(org, 'push', `refs/heads/${options.branch}`) : token))
  }

  const bodies = (): any[] => receiver.received.map((r) => JSON.parse(r.body))
  const namesIn = (changes: any[]): string[] => changes.map((c) => c.name ?? c.kind)

  // -------------------------------------------------------------------------
  // What is told
  // -------------------------------------------------------------------------

  it('tells when a workflow starts to fail and when it is good again, and nothing between', async () => {
    const { signingSecret } = await webhook()
    await result({ 'sign-up': 'pass', pay: 'pass' })
    await pass()
    assert.equal(receiver.received.length, 0, 'a pass is not news')

    h.clock.advance(HOUR)
    await result({ 'sign-up': 'fail', pay: 'pass' })
    const failedAt = h.clock.now().toISOString()
    await pass()
    h.clock.advance(HOUR)
    await result({ 'sign-up': 'fail', pay: 'pass' })
    await pass()
    assert.equal(receiver.received.length, 1, 'two failures of one workflow are one message')
    const [first] = bodies()
    assert.equal(first.type, 'checks.changed')
    assert.equal(first.repository, org.repository)
    assert.equal(first.branch, 'main')
    assert.equal(first.url, 'https://console.test/runs')
    assert.deepEqual(first.started_failing, [{ kind: 'workflow', project: null, name: 'sign-up', detail: null, since: failedAt }])
    assert.deepEqual([first.still_failing, first.good_again], [[], []])

    h.clock.advance(HOUR)
    await result({ 'sign-up': 'fail', pay: 'fail' })
    await pass()
    assert.deepEqual(namesIn(bodies()[1].started_failing), ['pay'])
    assert.deepEqual(namesIn(bodies()[1].still_failing), ['sign-up'])

    h.clock.advance(HOUR)
    await result({ 'sign-up': 'pass', pay: 'fail' })
    await pass()
    assert.deepEqual(bodies()[2].good_again, [{ kind: 'workflow', project: null, name: 'sign-up', detail: null, since: failedAt }])
    assert.deepEqual(namesIn(bodies()[2].still_failing), ['pay'])
    assert.deepEqual(bodies()[2].started_failing, [])

    // The receiver can prove who sent it.
    const { headers, body } = receiver.received[0]!
    const [, t, v1] = /^t=(\d+),v1=([0-9a-f]{64})$/.exec(String(headers['antifailure-signature']))!
    assert.equal(v1, createHmac('sha256', signingSecret).update(`${t}.${body}`).digest('hex'))
    assert.equal(headers['antifailure-message-id'], first.id)
  })

  it('a workflow that was blocked, unverified or flaky is not good again', async () => {
    await webhook()
    await result({ pay: 'fail' })
    await pass()
    for (const verdict of ['blocked', 'unverified', 'flaky']) {
      h.clock.advance(HOUR)
      await result({ pay: verdict })
      await pass()
    }
    assert.equal(receiver.received.length, 1)
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['pay'])
  })

  it('ORDER an older engine, then one that words a title differently: nothing is told again', async () => {
    await webhook()
    const run = async (title: (host: string) => string, pay: string): Promise<void> => {
      const id = `run_${randomUUID()}`
      const base = { repository: org.repository, branch: 'main', run_id: id, checked_out: SHA, project: 'shop' }
      await send([
        { type: 'checks.started', payload: base },
        { type: 'checks.finished', payload: {
          ...base, state: 'complete', looked: ['egress'],
          checks: ['a.example', 'b.example'].flatMap((host) => [['egress_surprise', 'fail'], ['egress_other', 'pass']].map(
            ([name, result]) => ({ key: `finding|${name}|${host}`, kind: 'finding', name, place: host, title: title(host), result }))),
        } },
      ])
      await result({ pay, 'sign-up': 'pass' }, { runId: id })
      await pass()
      h.clock.advance(HOUR)
    }
    await run(() => '2 hosts.', 'fail')
    await run((host) => `${host}.`, 'fail')
    assert.equal(receiver.received.length, 1)
    assert.deepEqual(namesIn(bodies()[0].started_failing), ['pay'], 'a finding is not in a message at all')
    await run((host) => `${host}.`, 'pass')
    assert.deepEqual([namesIn(bodies()[1].started_failing), namesIn(bodies()[1].good_again)], [[], ['pay']])
  })

  it('a channel hears about its own branch and no other', async () => {
    await webhook('release')
    await result({ pay: 'fail' })
    await pass()
    assert.equal(receiver.received.length, 0)
    await result({ pay: 'fail' }, { branch: 'release' })
    await pass()
    assert.equal(bodies()[0].branch, 'release')
  })

  // -------------------------------------------------------------------------
  // The orderings of a result and a setting
  // -------------------------------------------------------------------------

  it('ORDER result, then the setting: the failure that is there is told once', async () => {
    await result({ pay: 'fail' })
    await pass()
    h.clock.advance(HOUR)
    await webhook()
    await pass()
    await pass()
    assert.deepEqual(bodies().map((b) => namesIn(b.started_failing)), [['pay']])
  })

  it('a workflow that failed once and is no longer in the newest run is not news to a new channel', async () => {
    await result({ removed: 'fail' })
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    h.clock.advance(HOUR)
    await webhook()
    await pass()
    assert.equal(receiver.received.length, 0)
  })

  it('ORDER the setting removed while a result is on its way: nothing is sent and nothing breaks', async () => {
    const { id } = await webhook()
    receiver.answer = 503
    await result({ pay: 'fail' })
    await pass()
    assert.equal(receiver.received.length, 1)
    await ok('alerts.removeChannel', { id })
    receiver.answer = 200
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    assert.equal(receiver.received.length, 1)
    assert.equal((await h.admin`SELECT 1 FROM alert_messages WHERE org_id = ${org.orgId}`).length, 0)
  })

  it('ORDER the setting removed while a message is being sent', async () => {
    const { id } = await webhook()
    await result({ pay: 'fail' })
    await runAlertsOnce({
      ...deps,
      send: async (m) => { await ok('alerts.removeChannel', { id }); await deps.send(m) },
    })
    assert.equal(receiver.received.length, 1)
    await pass()
    assert.equal(receiver.received.length, 1)
  })

  it('ORDER the same result delivered twice: one message', async () => {
    await webhook()
    const at = h.clock.now()
    await result({ pay: 'fail' }, { runId: 'run_same', at })
    await pass()
    await result({ pay: 'fail' }, { runId: 'run_same', at })
    await pass()
    assert.equal(receiver.received.length, 1)
  })

  it('ORDER an older result after a newer one: nothing', async () => {
    await webhook()
    const old = h.clock.now()
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    await result({ pay: 'fail' }, { at: old })
    await pass()
    assert.equal(receiver.received.length, 0)
  })

  it('ORDER two servers at once: one message', async () => {
    await webhook()
    await result({ pay: 'fail' })
    await Promise.all([pass(), pass(), pass()])
    assert.equal(receiver.received.length, 1)
  })

  it('ORDER one server holds a channel while another looks at it: the second leaves it alone', async () => {
    const { id } = await webhook()
    await result({ pay: 'fail' })
    await h.admin.begin(async (held) => {
      await held`SELECT 1 FROM alert_channels WHERE id = ${id} FOR UPDATE`
      await pass()
      assert.equal((await h.admin`SELECT 1 FROM alert_messages WHERE channel_id = ${id}`).length, 0)
    })
    await pass()
    assert.equal(receiver.received.length, 1)
  })

  // -------------------------------------------------------------------------
  // The receiver
  // -------------------------------------------------------------------------

  it('ORDER the receiver down for an hour: every message, in order, once each', async () => {
    await webhook()
    receiver.answer = 503
    await result({ pay: 'fail' })
    await pass()
    assert.equal((await get()).channels[0].lastMessage.state, 'waiting')
    assert.match((await get()).channels[0].lastMessage.error, /answered 503/)
    h.clock.advance(10 * MINUTE)
    await result({ pay: 'pass' })
    for (let m = 0; m < 50; m += 5) {
      await pass()
      h.clock.advance(5 * MINUTE)
    }
    const triesWhileDown = receiver.received.length
    assert.ok(triesWhileDown > 1 && triesWhileDown < 12, `tried ${triesWhileDown} times in an hour`)
    assert.ok(bodies().every((b) => b.started_failing.length === 1), 'the second message did not overtake the first')

    receiver.received.length = 0
    receiver.answer = 200
    h.clock.advance(30 * MINUTE)
    await pass()
    await pass()
    assert.deepEqual(bodies().map((b) => [namesIn(b.started_failing), namesIn(b.good_again)]), [[['pay'], []], [[], ['pay']]])
    assert.equal(new Set(bodies().map((b) => b.id)).size, 2)
    assert.equal((await get()).channels[0].lastMessage.state, 'sent')
    assert.equal((await get()).channels[0].lastMessage.error, null)
  })

  it('a message nobody takes is given up after a day, and the next one still goes', async () => {
    await webhook()
    receiver.answer = 404
    await result({ pay: 'fail' })
    await pass()
    h.clock.advance(KEEP_TRYING_MS)
    await pass()
    assert.equal((await get()).channels[0].lastMessage.state, 'given_up')
    receiver.answer = 200
    receiver.received.length = 0
    await result({ pay: 'pass' })
    await pass()
    assert.deepEqual(namesIn(bodies()[0].good_again), ['pay'])
  })

  it('one channel that is down does not hold up another', async () => {
    await webhook()
    await webhook(undefined, 'another')
    await result({ pay: 'fail' })
    let calls = 0
    await runAlertsOnce({ ...deps, send: async (m) => { if (calls++ === 0) throw new Error('down'); await deps.send(m) }, log: () => {} })
    assert.equal(receiver.received.length, 1)
    assert.deepEqual((await get()).channels.map((c: any) => c.lastMessage.state).sort(), ['sent', 'waiting'])
  })

  it('Slack gets text, and a member gets a mail', async () => {
    await ok('alerts.addChannel', {
      repository: org.repository, kind: 'slack', address: 'https://hooks.slack.com/services/T0/B0/abcdefgh',
    })
    const member = await signInAs(h, org, 'member')
    await ok('alerts.addChannel', { repository: org.repository, kind: 'mail', userId: member.userId })
    const [{ email }] = await h.admin<{ email: string }[]>`SELECT email FROM users WHERE id = ${member.userId}` as any
    await result({ pay: 'fail' })
    await pass()
    assert.equal(receiver.received[0]!.path, '/services/T0/B0/abcdefgh')
    assert.match(bodies()[0].text, /pay failed/)
    assert.match(h.mailer.lastTo(email)!.subject, /pay failed/)

    // Nobody who has left the organization is told anything.
    const sent = h.mailer.sent.length
    await h.admin`DELETE FROM members WHERE org_id = ${org.orgId} AND user_id = ${member.userId}`
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    assert.equal(h.mailer.sent.length, sent)
    assert.equal((await get()).channels.length, 1)
  })

  it('the test button sends the way a real message goes', async () => {
    const { id } = await webhook()
    await ok('alerts.testChannel', { id })
    const again = await callProcedure(h, owner, 'alerts.testChannel', 'mutation', { id })
    assert.equal(errorCode(again.body), 'PRECONDITION_FAILED')
    await pass()
    assert.equal(bodies()[0].type, 'test')
  })

  // -------------------------------------------------------------------------
  // The timer
  // -------------------------------------------------------------------------

  const suspend = () => h.admin`
    UPDATE organizations SET suspended_at = now(), suspended_reason = 'testing' WHERE id = ${org.orgId}`
  const lift = () => h.admin`UPDATE organizations SET suspended_at = NULL WHERE id = ${org.orgId}`

  /** Sets a timer two minutes from now and returns when it is due. */
  async function timer(workflows: string[] = []): Promise<Date> {
    const due = new Date(Math.ceil((h.clock.now().getTime() + 2 * MINUTE) / MINUTE) * MINUTE)
    const { nextAt } = await ok('alerts.setTimer', {
      repository: org.repository, time: due.toISOString().slice(11, 16), timeZone: 'UTC', workflows,
    })
    assert.equal(nextAt, due.toISOString())
    return due
  }
  const mine = (): any[] => h.github.dispatches.filter((d) => d.repository === org.repository)
  const until = (at: Date): void => h.clock.advance(at.getTime() - h.clock.now().getTime())
  const runs = async (): Promise<any[]> => (await get()).runs

  /** What af workload run sends for a run the timer started. */
  function report(runId: string, payload: Record<string, unknown> = {}): { type: string; payload: unknown } {
    return {
      type: 'workload.finished',
      payload: {
        workload_run_id: runId, kind: 'browser_workflow', outcome: 'succeeded', state: 'succeeded',
        verdict: 'pass', thresholds: [], checked_out: SHA, ...payload,
      },
    }
  }

  const begin = (runId: string) =>
    ({ type: 'workload.started', payload: { workload_run_id: runId, checked_out: SHA } })

  it('fires once at its time, on the default branch, and the run ends as reported', async () => {
    await h.admin`UPDATE repositories SET default_branch = 'trunk' WHERE id = ${org.repoId}`
    const due = await timer(['sign-up', 'pay'])
    await pass()
    assert.equal(mine().length, 0, 'it is not time yet')
    until(due)
    await Promise.all([pass(), pass()])
    await pass()
    assert.equal(mine().length, 1)
    const [run] = await runs()
    assert.deepEqual(
      { workflow: mine()[0].workflow, ref: mine()[0].ref, inputs: mine()[0].inputs },
      {
        workflow: 'antifailure.yml', ref: 'trunk',
        inputs: { command: 'agents', workflows: 'sign-up,pay', duration: '', scale: '', run_id: `scheduled-${run.id}` },
      })
    assert.equal(run.state, 'asked')

    token = await engineToken(org, 'workflow_dispatch', 'refs/heads/trunk')
    await send([{ type: 'workload.started', payload: { workload_run_id: `scheduled-${run.id}`, checked_out: SHA } }])
    assert.equal((await runs())[0].state, 'running')
    await send([report(`scheduled-${run.id}`)])
    assert.deepEqual([(await runs())[0].state, (await runs())[0].verdict], ['finished', 'pass'])

    until(new Date(due.getTime() + DAY))
    await pass()
    assert.equal(mine().length, 2, 'and again the next day')
  })

  it('a timer that was removed does not fire', async () => {
    await timer()
    await ok('alerts.removeTimer', { repository: org.repository })
    h.clock.advance(DAY)
    await pass()
    assert.equal(mine().length, 0)
  })

  /** Each run of the timer as its time and whether it was started, oldest first. */
  const kept = async (): Promise<[string, boolean][]> => (await h.admin<{ due_at: Date; state: string }[]>`
    SELECT due_at, state FROM scheduled_check_runs WHERE org_id = ${org.orgId} ORDER BY due_at`)
    .map((r) => [new Date(r.due_at).toISOString(), r.state !== 'not_started'])
  const days = (due: Date, n: number): string => new Date(due.getTime() + n * DAY).toISOString()

  it('ORDER the server down for days and back an hour late: the missed time is noted and this one starts', async () => {
    const due = await timer()
    until(new Date(due.getTime() + 3 * DAY + HOUR))
    // The first pass is the one a server makes when it starts.
    const worker = work(deps)
    await eventually('the note of the missed time', async () => (await kept()).length > 0)
    await worker.stop()
    await pass()
    assert.equal(mine().length, 1, 'one hour late is run')
    assert.deepEqual(await kept(), [[days(due, 0), false], [days(due, 3), true]], 'one note and one run, not one for each day')

    await pass()
    await pass()
    assert.equal(mine().length, 1, 'a second pass starts nothing twice')
    const [next] = await h.admin`SELECT next_fire_at FROM check_schedules WHERE org_id = ${org.orgId}`
    assert.equal(new Date(next!.next_fire_at).toISOString(), days(due, 4), 'and the timer waits for the next day')
  })

  it('a run exactly six hours late starts', async () => {
    const due = await timer()
    until(new Date(due.getTime() + LATEST_START_MS))
    await pass()
    assert.deepEqual(await kept(), [[days(due, 0), true]])
    assert.equal(mine().length, 1)
  })

  it('ORDER the server down for days and back exactly six hours late: that run starts too', async () => {
    const due = await timer()
    until(new Date(due.getTime() + 2 * DAY + LATEST_START_MS))
    await pass()
    await pass()
    assert.deepEqual(await kept(), [[days(due, 0), false], [days(due, 2), true]])
  })

  it('ORDER suspended for days, and lifted an hour after the time: nothing from before is started', async () => {
    const due = await timer()
    await suspend()
    until(new Date(due.getTime() + 3 * DAY + HOUR))
    await pass()
    await lift()
    await pass()
    await pass()
    assert.deepEqual(await kept(), [])
    assert.equal(mine().length, 0)
  })

  it('ORDER the timer due long ago: no run, and a message that says so', async () => {
    await webhook()
    const due = await timer()
    until(new Date(due.getTime() + LATEST_START_MS + MINUTE))
    await pass()
    assert.equal(mine().length, 0)
    assert.equal(bodies()[0].started_failing[0].kind, 'run')
    assert.match(bodies()[0].started_failing[0].detail, /did not start\. Antifailure was not running/)
  })

  it('a run GitHub refuses is a message with the reason, once, and good again when one works', async () => {
    await webhook()
    h.github.refuseDispatches('inputs-refused')
    let due = await timer()
    until(due)
    await pass()
    due = new Date(due.getTime() + DAY)
    until(due)
    await pass()
    assert.equal(receiver.received.length, 1, 'two nights without a run are one message')
    assert.match(bodies()[0].started_failing[0].detail, /did not start\. .*antifailure\.yml/)
    h.github.reset()
    until(new Date(due.getTime() + DAY))
    await pass()
    assert.equal(receiver.received.length, 1, 'a run that is on is not good news yet')
    await send([report(mine()[0].inputs.run_id)])
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['run'])
  })

  it('a suspended organization does not start a run', async () => {
    const due = await timer()
    await suspend()
    until(due)
    await pass()
    assert.equal(mine().length, 0)
    assert.equal((await runs()).length, 0)
    // The day it is lifted, the timer goes on from there.
    await lift()
    await pass()
    assert.equal(mine().length, 0)
    until(new Date(due.getTime() + DAY))
    await pass()
    assert.equal(mine().length, 1)
  })

  it('a run that was written before the suspension does not start after it', async () => {
    const due = await timer()
    until(due)
    const real = h.github.dispatchWorkflow
    try {
      h.github.dispatchWorkflow = async () => { throw new GitHubUnavailable('down', { mayHaveActed: false }) }
      await pass()
    } finally {
      h.github.dispatchWorkflow = real
    }
    await suspend()
    h.clock.advance(HOUR)
    await pass()
    await lift()
    await pass()
    assert.equal(mine().length, 0)
    assert.deepEqual([(await runs())[0].state, (await runs())[0].detail], ['not_started', 'This organization is suspended.'])
  })

  it('a plan that does not include the hosted service does not start a run', async () => {
    const due = await timer()
    until(due)
    await pass({ ...deps, hostedRequiredPlan: 'enterprise' })
    assert.equal(mine().length, 0)
    assert.equal((await runs()).length, 0)
  })

  it('a plan that ends while a message waits: nothing is sent', async () => {
    await webhook()
    receiver.answer = 503
    await result({ pay: 'fail' })
    await pass()
    receiver.received.length = 0
    receiver.answer = 200
    h.clock.advance(HOUR)
    await pass({ ...deps, hostedRequiredPlan: 'enterprise' })
    assert.equal(receiver.received.length, 0)
    await pass()
    assert.equal(receiver.received.length, 1)
  })

  it('ORDER GitHub is down, then up: it is asked again for the same run', async () => {
    const due = await timer()
    until(due)
    const real = h.github.dispatchWorkflow
    try {
      h.github.dispatchWorkflow = async () => { throw new GitHubUnavailable('GitHub could not be reached', { mayHaveActed: false }) }
      await pass()
      assert.equal((await runs())[0].state, 'starting')
    } finally {
      h.github.dispatchWorkflow = real
    }
    h.clock.advance(MINUTE)
    await pass()
    assert.equal(mine().length, 1)
    assert.equal((await runs()).length, 1)
  })

  it('an answer from GitHub that was lost is not asked for twice', async () => {
    const due = await timer()
    until(due)
    const real = h.github.dispatchWorkflow
    let asked = 0
    try {
      h.github.dispatchWorkflow = async () => { asked += 1; throw new GitHubUnavailable('the connection dropped') }
      await pass()
      h.clock.advance(HOUR)
      await pass()
    } finally {
      h.github.dispatchWorkflow = real
    }
    assert.equal(asked, 1)
    assert.equal((await runs())[0].state, 'asked')
  })

  it('ORDER the server stops while it asks GitHub: the next one asks for the same run', async () => {
    const due = await timer()
    until(due)
    // The process ends inside the call: it neither returns nor throws.
    const real = h.github.dispatchWorkflow
    await new Promise<void>((asked) => {
      h.github.dispatchWorkflow = () => { asked(); return new Promise(() => {}) }
      void pass()
    })
    h.github.dispatchWorkflow = real
    await pass()
    assert.equal(mine().length, 0, 'the lease still holds')
    // The first server may still be waiting for GitHub this long after.
    h.clock.advance(10 * MINUTE)
    await pass()
    assert.equal(mine().length, 0, 'a slow start was asked for twice')
    h.clock.advance(6 * MINUTE)
    await pass()
    assert.equal(mine().length, 1)
    assert.equal(mine()[0].inputs.run_id, `scheduled-${(await runs())[0].id}`)
  })

  it('ORDER the run never reports, and then it does', async () => {
    await webhook()
    const due = await timer()
    until(due)
    await pass()
    h.clock.advance(START_WAIT_MS)
    await pass()
    await pass()
    assert.equal((await runs())[0].state, 'no_report')
    assert.equal(receiver.received.length, 1)
    assert.match(bodies()[0].started_failing[0].detail, /never reported/)
    const runId = mine()[0].inputs.run_id
    await send([{ type: 'workload.started', payload: { workload_run_id: runId, checked_out: SHA } }])
    await pass()
    assert.equal(receiver.received.length, 1, 'a late start is not an end')
    await send([report(runId)])
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['run'])
  })

  it('ORDER the end after the deadline, when the start was lost', async () => {
    await webhook()
    until(await timer())
    await pass()
    h.clock.advance(START_WAIT_MS)
    await pass()
    assert.equal((await runs())[0].state, 'no_report')
    const told = await send([report(mine()[0].inputs.run_id)])
    assert.equal(told.unprojected, 0)
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['run'])
  })

  it('a run that began and went silent says that, and a heartbeat keeps it alive', async () => {
    await webhook()
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    await send([begin(runId)])
    for (let i = 0; i < 10; i += 1) {
      const res = await h.fetch(`/v1/workloads/runs/${runId}/heartbeat`, {
        method: 'POST', headers: { authorization: `Bearer ${token}` },
      })
      assert.equal(res.status, 200)
      assert.deepEqual(await res.json(), { held: true, cancelRequested: false })
      h.clock.advance(20 * MINUTE)
      await pass()
    }
    assert.equal(receiver.received.length, 0)
    h.clock.advance(20 * MINUTE)
    await pass()
    assert.match(bodies()[0].started_failing[0].detail, /went silent/)
  })

  it('ORDER the end before the start, and the end twice: the first end stands', async () => {
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    await send([report(runId)])
    const late = await send([
      { type: 'workload.started', payload: { workload_run_id: runId, checked_out: SHA } }, report(runId, { verdict: 'fail' }),
    ])
    assert.equal(late.unprojected, 2)
    assert.deepEqual([(await runs())[0].state, (await runs())[0].verdict], ['finished', 'pass'])
  })

  it('ORDER the timer removed while its run is on: the run still ends and is told', async () => {
    await webhook()
    until(await timer())
    await pass()
    await ok('alerts.removeTimer', { repository: org.repository })
    await send([report(mine()[0].inputs.run_id, { state: 'cancelled', outcome: 'failed', verdict: 'blocked' })])
    await pass()
    assert.match(bodies()[0].started_failing[0].detail, /stopped before they finished/)
  })

  it('a run that ended without an answer is told, and it is not called a pass', async () => {
    await webhook()
    until(await timer())
    await pass()
    await send([report(mine()[0].inputs.run_id, { verdict: 'unverified' })])
    await pass()
    assert.match(bodies()[0].started_failing[0].detail, /left a workflow or a data check without an answer/)
  })

  // A run says one word, and flaky or failed can hide that an answer is still missing.
  // `unseen` is a run that ends while the messages are not being written.
  type Ended = string | { fails?: string; unseen?: true } | null
  const orders: [string, Ended[], [string[], string[]][]][] = [
    ['a missing answer, then flaky', ['unverified', 'flaky'], [[['run'], []]]],
    ['a blocked workflow, then flaky', ['blocked', 'flaky'], [[['run'], []]]],
    ['a missing answer, then a named failure', ['unverified', { fails: 'pay' }], [[['run'], []], [['pay'], []]]],
    ['a missing answer, flaky, pass', ['unverified', 'flaky', 'pass'], [[['run'], []], [[], ['run']]]],
    ['a missing answer, stopped, flaky', ['unverified', null, 'flaky'], [[['run'], []]]],
    ['stopped, then flaky', [null, 'flaky'], [[['run'], []], [[], ['run']]]],
    ['a missing answer, pass, stopped, flaky', ['unverified', 'pass', null, 'flaky'],
      [[['run'], []], [[], ['run']], [['run'], []], [[], ['run']]]],
    ['stopped, then flaky twice before anybody looked', [null, { unseen: true }, 'flaky'], [[['run'], []], [[], ['run']]]],
    ['stopped, then failed and flaky before anybody looked', [null, { fails: 'pay', unseen: true }, 'flaky'],
      [[['run'], []], [['pay'], ['run']]]],
    ['only flaky', ['flaky', 'flaky'], []],
  ]
  for (const [what, runs, told] of orders) {
    it(`ORDER ${what}: only a pass shows that no answer is missing`, async () => {
      await webhook()
      await timer()
      for (const [i, ended] of runs.entries()) {
        until(new Date((await get()).timer.nextAt))
        await runTimersOnce(deps)
        const runId = mine()[i].inputs.run_id
        if (ended === null) await send([report(runId, { state: 'cancelled', outcome: 'failed', verdict: 'blocked' })])
        else if (typeof ended === 'string') await send([report(runId, { verdict: ended })])
        else {
          if (ended.fails) await result({ [ended.fails]: 'fail' })
          await send([report(runId, { verdict: ended.fails ? 'fail' : 'flaky' })])
          if (ended.unseen) continue
        }
        await pass()
      }
      assert.deepEqual(bodies().map((b) => [namesIn(b.started_failing), namesIn(b.good_again)]), told)
    })
  }

  it('ORDER a run that did not start, then flaky: it is good again', async () => {
    await webhook()
    await timer()
    await h.admin`UPDATE members SET role = 'viewer' WHERE user_id = ${owner.userId} AND org_id = ${org.orgId}`
    until(new Date((await get()).timer.nextAt))
    await pass()
    assert.deepEqual(namesIn(bodies()[0].started_failing), ['run'])
    until(await timer())
    await pass()
    await send([report(mine()[0].inputs.run_id, { verdict: 'flaky' })])
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['run'])
  })

  it('a rule that broke is told by name, and good again when it holds', async () => {
    await webhook()
    const due = await timer()
    until(due)
    await pass()
    const rule = (value: string) => [{ name: 'no negative balance', measure: 'invariant', value }]
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail', thresholds: rule('fail') })])
    await pass()
    assert.deepEqual(bodies()[0].started_failing.map((c: any) => [c.kind, c.name]), [['rule', 'no negative balance']])
    until(new Date(due.getTime() + DAY))
    await pass()
    await send([report(mine()[1].inputs.run_id, { thresholds: rule('pass') })])
    await pass()
    assert.deepEqual(namesIn(bodies()[1].good_again), ['no negative balance'])
  })

  it('a failed run that never names what failed is told after five minutes, and one that does is told once', async () => {
    await webhook()
    until(await timer())
    await pass()
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail' })])
    await pass()
    assert.equal(receiver.received.length, 0, 'the names may still be on their way')
    h.clock.advance(6 * MINUTE)
    await pass()
    assert.match(bodies()[0].started_failing[0].detail, /did not say which workflow/)
  })

  it('ORDER the timer finds a failure and a push mends it: good again, and nothing about the run', async () => {
    await webhook()
    until(await timer())
    await pass()
    await send([{ type: 'workload.started', payload: { workload_run_id: mine()[0].inputs.run_id, checked_out: SHA } }])
    await result({ pay: 'fail' })
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail' })])
    await pass()
    assert.deepEqual(namesIn(bodies()[0].started_failing), ['pay'])
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    assert.equal(receiver.received.length, 2)
    assert.deepEqual([namesIn(bodies()[1].started_failing), namesIn(bodies()[1].good_again)], [[], ['pay']])
  })

  it('a failure from before the run does not name what failed in it', async () => {
    await webhook()
    await result({ pay: 'fail' })
    await pass()
    until(await timer())
    await pass()
    await result({ pay: 'pass' })
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail' })])
    h.clock.advance(6 * MINUTE)
    await pass()
    assert.match(bodies()[1].started_failing[0].detail, /did not say which workflow/)
  })

  // After an outage of days: the first pass of the timers notes the missed time, the
  // second starts the late run, and the alerts are looked at by a loop of their own.
  const look = () => runAlertsOnce(deps)
  const fire = () => runTimersOnce(deps)
  const job = () => send([{ type: 'workload.started', payload: { workload_run_id: mine()[0].inputs.run_id, checked_out: SHA } }])
  for (const [order, steps] of [
    ['noted, looked at, late run asked for', [fire, look, fire, look]],
    ['noted, late run asked for, looked at', [fire, fire, look, look]],
    ['looked at, noted, late run asked for, looked at', [look, fire, fire, look]],
    ['noted, late run asked for and begun, looked at', [fire, fire, job, look, look]],
  ] as const) {
    it(`ORDER ${order}: the missed time is told once, and good again when the late run ends well`, async () => {
      await webhook()
      const due = await timer()
      until(new Date(due.getTime() + 3 * DAY + HOUR))
      for (const step of steps) await step()
      assert.equal(mine().length, 1, 'the late run is on')
      assert.equal(receiver.received.length, 1)
      assert.match(bodies()[0].started_failing[0].detail, new RegExp(`${days(due, 0).slice(0, 10)}.*did not start`))
      await send([report(mine()[0].inputs.run_id)])
      await pass()
      assert.equal(receiver.received.length, 2)
      assert.deepEqual([namesIn(bodies()[1].started_failing), namesIn(bodies()[1].good_again)], [[], ['run']])
    })
  }

  it('a failed run whose workflow is named says the workflow and nothing about the run', async () => {
    await webhook()
    until(await timer())
    await pass()
    await send([{ type: 'workload.started', payload: { workload_run_id: mine()[0].inputs.run_id, checked_out: SHA } }])
    await result({ pay: 'fail' })
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail' })])
    h.clock.advance(HOUR)
    await pass()
    assert.deepEqual(bodies().map((b) => namesIn(b.started_failing)), [['pay']])
  })

  // -------------------------------------------------------------------------
  // Whose main branch it is
  // -------------------------------------------------------------------------

  const strangers: [string, () => Promise<string>][] = [
    ['a pull request from a fork whose branch is called main', () => engineToken(org, 'pull_request', 'refs/pull/7/merge')],
    ['pull_request_target, which has the ref of main', () => engineToken(org, 'pull_request_target')],
    ['workflow_run, which has the ref of main', () => engineToken(org, 'workflow_run')],
    ['a laptop, or a token nobody signed for', () => engineToken(org, null)],
    ['a push to another branch', () => engineToken(org, 'push', 'refs/heads/next')],
    ['a tag called main', () => engineToken(org, 'push', 'refs/tags/main')],
    ['another repository', () => engineToken(org, 'push', 'refs/heads/main', 'somebody/else')],
  ]
  for (const [who, tokenOf] of strangers) {
    it(`neither raises nor clears an alert of main: ${who}`, async () => {
      const as = await tokenOf()
      await webhook()
      await result({ pay: 'fail' }, { as })
      await pass()
      assert.equal(receiver.received.length, 0, 'it raised one')
      h.clock.advance(MINUTE)
      await result({ pay: 'fail' })
      await pass()
      assert.equal(receiver.received.length, 1)
      h.clock.advance(MINUTE)
      await result({ pay: 'pass' }, { as })
      await pass()
      assert.equal(receiver.received.length, 1, 'it cleared one')
    })
  }

  for (const event of ['push', 'schedule', 'workflow_dispatch']) {
    it(`a run that ${event} started on main is an answer about it`, async () => {
      await webhook()
      await result({ pay: 'fail' }, { as: await engineToken(org, event) })
      await pass()
      assert.equal(receiver.received.length, 1)
    })
  }

  it('ORDER the verdict before its run: it still counts for main, and a laptop\'s still does not', async () => {
    await webhook()
    const base = { repository: org.repository, branch: 'main', kind: 'workflows', checked_out: SHA }
    for (const [as, told] of [[await engineToken(org, null), 0], [token, 1]] as const) {
      const run_id = `run_${randomUUID()}`
      await send([{ type: 'verdict.recorded', payload: { ...base, run_id, workflow: 'pay', value: 'fail' } }], as)
      await send([{ type: 'run.finished', payload: { ...base, run_id, state: 'complete' } }], as)
      await pass()
      assert.equal(receiver.received.length, told)
    }
  })

  it('what was told as failing and has no answer any more is still failing', async () => {
    await webhook()
    await result({ pay: 'fail', cart: 'fail' })
    await pass()
    h.clock.advance(31 * DAY)
    await result({ cart: 'pass' })
    await pass()
    const body = JSON.parse(receiver.received.at(-1)!.body)
    assert.deepEqual(body.good_again.map((c: any) => c.name), ['cart'])
    assert.deepEqual(body.still_failing.map((c: any) => [c.kind, c.name]), [['workflow', 'pay']])
  })

  it('a message never says that everything is good, when only one thing is', async () => {
    // It failed before anybody asked to be told, so nobody was.
    await result({ cart: 'fail', pay: 'fail' })
    h.clock.advance(HOUR)
    await result({ pay: 'fail' })
    h.clock.advance(HOUR)
    await ok('alerts.addChannel', { repository: org.repository, kind: 'mail', userId: owner.userId })
    await pass()
    h.clock.advance(HOUR)
    await result({ pay: 'pass' })
    await pass()
    assert.equal(h.mailer.sent.at(-1)!.subject, `${org.repository}, main: pay good again`)
  })

  // The environment is a row that every token of the organization can make.
  it('a job of another branch that names the environment of main says nothing about main', async () => {
    await webhook()
    await result({ pay: 'pass' })
    h.clock.advance(HOUR)
    const base = { repository: org.repository, branch: 'next', run_id: 'run_x', kind: 'workflows', checked_out: SHA }
    const envId = `af-${org.slug}-main`
    await send([
      { type: 'verdict.recorded', payload: { ...base, workflow: 'pay', value: 'fail' }, envId },
      { type: 'run.finished', payload: { ...base, state: 'complete' }, envId },
    ], await engineToken(org, 'push', 'refs/heads/next'))
    await pass()
    assert.equal(receiver.received.length, 0)
  })

  it('the main branch of another repository of the organization is not this one\'s', async () => {
    await webhook()
    const repository = `${org.slug}/other`
    const base = { repository, branch: 'main', run_id: 'run_other', kind: 'workflows', checked_out: SHA }
    await send([
      { type: 'verdict.recorded', payload: { ...base, workflow: 'pay', value: 'fail' }, envId: `af-${org.slug}-other` },
      { type: 'run.finished', payload: { ...base, state: 'complete' }, envId: `af-${org.slug}-other` },
    ], await engineToken(org, 'push', 'refs/heads/main', repository))
    await pass()
    assert.equal(receiver.received.length, 0)
  })

  it('an environment somebody else made first does not keep main from being heard', async () => {
    await webhook()
    await send([{
      type: 'run.started', envId: `af-${org.slug}-main`,
      payload: { repository: 'somebody/else', branch: 'next', run_id: 'run_first', kind: 'workflows', checked_out: SHA },
    }], await engineToken(org, null))
    h.clock.advance(MINUTE)
    await result({ pay: 'fail' })
    await pass()
    assert.deepEqual(bodies().map((b) => namesIn(b.started_failing)), [['pay']])
  })

  it('what a run is of is decided once, and a later report does not change it', async () => {
    await webhook()
    const base = { repository: org.repository, run_id: 'run_once', kind: 'workflows', checked_out: SHA }
    const envId = `af-${org.slug}-main`
    await send([{ type: 'run.started', payload: { ...base, branch: 'next' }, envId }])
    await send([
      { type: 'verdict.recorded', payload: { ...base, branch: 'main', workflow: 'pay', value: 'fail' }, envId },
      { type: 'run.finished', payload: { ...base, branch: 'main', state: 'complete' }, envId },
    ])
    await pass()
    assert.equal(receiver.received.length, 0)
  })

  // -------------------------------------------------------------------------
  // Whose run of the timer it is
  // -------------------------------------------------------------------------

  async function beat(runId: string, as: string): Promise<number> {
    return (await h.fetch(`/v1/workloads/runs/${runId}/heartbeat`, {
      method: 'POST', headers: { authorization: `Bearer ${as}` },
    })).status
  }

  for (const [who, tokenOf] of strangers) {
    it(`cannot report on a run of the timer: ${who}`, async () => {
      until(await timer())
      await pass()
      const runId = mine()[0].inputs.run_id
      const as = await tokenOf()
      assert.equal(await beat(runId, as), 409)
      const told = await send([{ type: 'workload.started', payload: { workload_run_id: runId, checked_out: SHA } }, report(runId)], as)
      assert.equal(told.unprojected, 2)
      assert.equal((await runs())[0].state, 'asked')
      // And it did not take the run from the job that has it.
      await send([report(runId)])
      assert.deepEqual([(await runs())[0].state, (await runs())[0].verdict], ['finished', 'pass'])
    })
  }

  it('ORDER one job starts a run of the timer and another of the same branch ends it: only the first can', async () => {
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    const first = await engineToken(org, 'workflow_dispatch', 'refs/heads/main', org.repository, 7001)
    const again = await engineToken(org, 'workflow_dispatch', 'refs/heads/main', org.repository, 7001)
    const other = await engineToken(org, 'workflow_dispatch', 'refs/heads/main', org.repository, 7002)
    assert.equal((await send([begin(runId)], first)).unprojected, 0)
    assert.equal(await beat(runId, again), 200)
    assert.equal(await beat(runId, other), 409)
    assert.equal((await send([report(runId)], other)).unprojected, 1)
    assert.equal((await runs())[0].state, 'running')
    // The same job, with the next token it got for its identity.
    assert.equal((await send([report(runId, { verdict: 'fail' })], again)).unprojected, 0)
    assert.deepEqual([(await runs())[0].state, (await runs())[0].verdict], ['finished', 'fail'])
  })

  it('ORDER two jobs report on a run of the timer at once: one of them has it', async () => {
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    const tokens = await Promise.all(Array.from({ length: 4 }, () => engineToken(org, 'workflow_dispatch')))
    const answers = await Promise.all(tokens.map((as) => send([begin(runId)], as)))
    assert.deepEqual(answers.map((a) => a.unprojected).sort(), [0, 1, 1, 1])
    assert.deepEqual((await Promise.all(tokens.map((as) => beat(runId, as)))).sort(), [200, 409, 409, 409])
  })

  it('a job of main that checked out another commit, or does not say which, does not get the run', async () => {
    await webhook()
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    const as = await engineToken(org, 'workflow_dispatch')
    for (const checked_out of ['f'.repeat(40), undefined]) {
      const told = await send([
        { type: 'workload.started', payload: { workload_run_id: runId, checked_out } }, report(runId, { checked_out }),
      ], as)
      assert.equal(told.unprojected, 2, String(checked_out))
      assert.equal((await runs())[0].state, 'asked')
    }
    h.clock.advance(START_WAIT_MS + MINUTE)
    await pass()
    assert.match(bodies()[0].started_failing[0].detail, /no job reported on the commit it was started for/)
    // The right one is still heard after that.
    await send([report(runId)])
    assert.deepEqual([(await runs())[0].state, (await runs())[0].verdict], ['finished', 'pass'])
  })

  it('ORDER a heartbeat before the start: the job goes on, and the run is still nobody\'s', async () => {
    until(await timer())
    await pass()
    const runId = mine()[0].inputs.run_id
    const early = await engineToken(org, 'workflow_dispatch')
    assert.equal(await beat(runId, early), 200)
    assert.equal((await runs())[0].state, 'asked')
    assert.equal((await send([begin(runId)])).unprojected, 0, 'a heartbeat took the run')
    assert.equal(await beat(runId, early), 409)
    await send([report(runId)])
    assert.equal(await beat(runId, token), 409, 'a run that ended is not kept alive')
  })

  it('a heartbeat for a run that was never started is refused', async () => {
    await h.admin`
      INSERT INTO scheduled_check_runs (org_id, repository_id, due_at, branch, workflow_file, state, look_at)
      VALUES (${org.orgId}, ${org.repoId}, now(), 'main', 'antifailure.yml', 'not_started', now()),
             (${org.orgId}, ${org.repoId}, now(), 'main', 'antifailure.yml', 'asked', now())`
    const status = Object.fromEntries(await Promise.all((await h.admin<{ id: string; state: string }[]>`
      SELECT id, state FROM scheduled_check_runs WHERE org_id = ${org.orgId}`)
      .map(async (r) => [r.state, await beat(`scheduled-${r.id}`, token)])))
    assert.deepEqual(status, { not_started: 409, asked: 200 })
  })

  // -------------------------------------------------------------------------
  // Two projects in one repository
  // -------------------------------------------------------------------------

  it('a pass in one project does not clear a failure in the other', async () => {
    await webhook()
    await result({ pay: 'fail' }, { project: 'shop' })
    await pass()
    h.clock.advance(HOUR)
    await result({ pay: 'pass' }, { project: 'admin' })
    await pass()
    assert.equal(receiver.received.length, 1, 'admin cleared the failure of shop')
    h.clock.advance(HOUR)
    await result({ pay: 'fail' }, { project: 'admin' })
    await pass()
    const said = (changes: any[]): string[] => changes.map((c) => `${c.project} ${c.name}`)
    assert.deepEqual([said(bodies()[1].started_failing), said(bodies()[1].still_failing)], [['admin pay'], ['shop pay']])
    h.clock.advance(HOUR)
    await result({ pay: 'pass' }, { project: 'shop' })
    await pass()
    assert.deepEqual([said(bodies()[2].good_again), said(bodies()[2].still_failing)], [['shop pay'], ['admin pay']])
  })

  it('ORDER the verdict before its run: it is still of its own project', async () => {
    await webhook()
    for (const [project, value] of [['shop', 'fail'], ['admin', 'pass']] as const) {
      const base = { repository: org.repository, branch: 'main', kind: 'workflows', checked_out: SHA, project, run_id: `run_${project}` }
      await send([{ type: 'verdict.recorded', payload: { ...base, workflow: 'pay', value } }])
      await send([{ type: 'run.finished', payload: { ...base, state: 'complete' } }])
      await pass()
      assert.deepEqual(bodies().map((b) => [namesIn(b.started_failing), namesIn(b.good_again)]), [[['pay'], []]], project)
      h.clock.advance(HOUR)
    }
  })

  it('since when a workflow fails is asked of its own project', async () => {
    await result({ pay: 'fail' }, { project: 'admin' })
    h.clock.advance(HOUR)
    await result({ pay: 'fail' }, { project: 'shop' })
    const first = h.clock.now().toISOString()
    h.clock.advance(HOUR)
    await result({ pay: 'pass' }, { project: 'admin' })
    h.clock.advance(HOUR)
    await result({ pay: 'fail' }, { project: 'shop' })
    await ok('alerts.addChannel', { repository: org.repository, kind: 'mail', userId: owner.userId })
    await webhook()
    await pass()
    assert.equal(bodies()[0].started_failing[0].since, first)
    assert.equal(h.mailer.sent.at(-1)!.subject, `${org.repository}, main: pay of shop failed`)
  })

  it('the newest run of one project does not hide what fails in the other from a new channel', async () => {
    await result({ pay: 'fail' }, { project: 'shop' })
    h.clock.advance(HOUR)
    await result({ cart: 'pass' }, { project: 'admin' })
    await webhook()
    await pass()
    assert.deepEqual(bodies().map((b) => namesIn(b.started_failing)), [['pay']])
  })

  it('a workflow with a colon in its name keeps it', async () => {
    await webhook()
    await result({ 'pay: card': 'fail', cart: 'fail' })
    await pass()
    h.clock.advance(31 * DAY)
    await result({ cart: 'pass' })
    await pass()
    assert.deepEqual(namesIn(bodies()[1].still_failing), ['pay: card'])
  })

  // -------------------------------------------------------------------------
  // One organization and the others
  // -------------------------------------------------------------------------

  /** A sender that never comes back for this organization's receiver. */
  function deadSender(): { deps: AlertDeps; hanging: Promise<void>; release: () => void } {
    let begun = (): void => {}
    let release = (): void => {}
    const hanging = new Promise<void>((done) => { begun = done })
    const released = new Promise<void>((done) => { release = done })
    return {
      hanging, release: () => release(),
      deps: {
        ...deps,
        send: async (m) => {
          if (!m.url.pathname.startsWith('/dead')) return deps.send(m)
          begun()
          await released
          throw new Error('released')
        },
        log: () => {},
      },
    }
  }
  const deadChannel = () => ok('alerts.addChannel', {
    repository: org.repository, kind: 'webhook', address: `https://${RECEIVER_HOST}:${receiver.port}/dead-abcd`,
  })
  async function eventually(what: string, is: () => boolean | Promise<boolean>): Promise<void> {
    const end = Date.now() + 5_000
    while (!(await is())) {
      assert.ok(Date.now() < end, `${what} did not happen in five seconds`)
      await new Promise((r) => setTimeout(r, 20))
    }
  }

  it('ORDER a receiver that never answers, and a timer of another organization that is due: it starts in time', async () => {
    await deadChannel()
    await result({ pay: 'fail' })
    const dead = deadSender()
    const worker = work(dead.deps, 25)
    try {
      await dead.hanging
      org = await newOrg('neighbour')
      owner = await signInAs(h, org, 'owner')
      until(await timer())
      await eventually('the run of the other organization', () => mine().length === 1)
    } finally {
      dead.release()
      await worker.stop()
    }
  })

  it('ORDER a receiver that answers after 9 seconds, and a timer of another organization that is due: it starts at once', async () => {
    await webhook()
    await result({ pay: 'fail' })
    receiver.delayMs = 9_000
    const worker = work(deps, 25)
    try {
      await eventually('the slow message', () => receiver.received.length === 1)
      const asked = Date.now()
      const slow = org
      org = await newOrg('neighbour')
      owner = await signInAs(h, org, 'owner')
      until(await timer())
      await eventually('the run of the other organization', () => mine().length === 1)
      assert.ok(Date.now() - asked < 5_000)
      const state = async () => (await h.admin`
        SELECT state FROM alert_messages WHERE org_id = ${slow.orgId}`)[0]!.state
      assert.equal(await state(), 'waiting', 'the slow receiver had answered already')
      await new Promise((r) => setTimeout(r, 9_000))
      await eventually('the slow message is taken', async () => (await state()) === 'sent')
      assert.equal(receiver.received.length, 1)
    } finally {
      receiver.delayMs = 0
      await worker.stop()
    }
  })

  it('ORDER the server stops while a receiver is silent: it stops at once, and the next one sends it', async () => {
    await webhook()
    await result({ pay: 'fail' })
    receiver.answer = 'hang'
    const worker = work(deps, 25)
    await eventually('the message', () => receiver.received.length === 1)
    const asked = Date.now()
    await worker.stop()
    assert.ok(Date.now() - asked < 3_000, 'it waited for the receiver')
    const error = async () => (await h.admin`SELECT last_error FROM alert_messages WHERE org_id = ${org.orgId}`)[0]!.last_error
    assert.equal(await error(), null, 'our own stop was written down as the receiver\'s failure')
    receiver.answer = 200
    h.clock.advance(3 * MINUTE)
    await pass()
    assert.equal(receiver.received.length, 2)
    const [message] = await h.admin`SELECT state, last_error FROM alert_messages WHERE org_id = ${org.orgId}`
    assert.deepEqual([message!.state, message!.last_error], ['sent', null])
  })

  it('a receiver that never answers does not keep a message from another organization', async () => {
    // Each has a dead one, so whichever is served first would hold up the other.
    await deadChannel()
    await webhook()
    await result({ pay: 'fail' })
    org = await newOrg('neighbour')
    owner = await signInAs(h, org, 'owner')
    token = await engineToken(org)
    await deadChannel()
    await webhook()
    await result({ pay: 'fail' })
    const dead = deadSender()
    const sending = runAlertsOnce(dead.deps)
    try {
      await dead.hanging
      await eventually('the messages of both organizations', () => receiver.received.length === 2)
    } finally {
      dead.release()
      await sending
    }
  })

  it('an organization full of dead receivers is left after its time, and the next pass begins with the rest', async () => {
    const ids: string[] = []
    for (let i = 0; i < 8; i += 1) ids.push((await webhook(undefined, `hook-${i}`)).id)
    await result({ pay: 'fail' })
    let calls = 0
    const slow: AlertDeps = {
      ...deps, log: () => {},
      send: async () => { calls += 1; h.clock.advance(BUDGET_MS / 2); throw new Error('no answer') },
    }
    await runAlertsOnce(slow)
    assert.ok(calls >= 2 && calls < 8, `${calls} sends in one pass`)
    const tried = async (): Promise<number> => (await h.admin`
      SELECT 1 FROM alert_messages WHERE org_id = ${org.orgId} AND attempts > 0`).length
    for (let before = await tried(); before < 8; before = await tried()) {
      // By now the ones that failed are due again as well.
      h.clock.advance(HOUR)
      await runAlertsOnce(slow)
      assert.ok((await tried()) >= Math.min(8, before + 2), 'the pass began with the ones that had failed')
    }
  })

  it('ORDER two workers at once: one run and one message for each organization', async () => {
    const all: Org[] = []
    for (const label of ['one', 'two', 'three']) {
      org = await newOrg(label)
      all.push(org)
      owner = await signInAs(h, org, 'owner')
      token = await engineToken(org)
      await webhook()
      await result({ pay: 'fail' })
      await timer()
    }
    h.clock.advance(3 * MINUTE)
    const workers = [work(deps, 10), work(deps, 10)]
    const started = () => h.github.dispatches.filter((d) => all.some((o) => o.repository === d.repository)).length
    await eventually('three runs and three messages', () => started() >= 3 && receiver.received.length >= 3)
    await new Promise((r) => setTimeout(r, 300))
    await Promise.all(workers.map((w) => w.stop()))
    assert.equal(started(), 3)
    assert.equal(receiver.received.length, 3)
  })

  it('ORDER suspended while a message waits: nothing is sent, and it goes when the suspension is lifted', async () => {
    await webhook()
    receiver.answer = 503
    await result({ pay: 'fail' })
    await pass()
    receiver.received.length = 0
    receiver.answer = 200
    await suspend()
    h.clock.advance(HOUR)
    await pass()
    assert.equal(receiver.received.length, 0)
    const refused = await callProcedure(h, owner, 'alerts.addChannel', 'mutation',
      { repository: org.repository, kind: 'webhook', address: 'https://receiver.example/x' })
    assert.equal(errorCode(refused.body), 'PRECONDITION_FAILED')
    await lift()
    await pass()
    assert.equal(receiver.received.length, 1)
  })

  it('ORDER deleted while a message waits: nothing is sent, and the address and the timer are taken away and counted', async () => {
    await webhook()
    await webhook('release')
    const due = await timer()
    receiver.answer = 503
    await result({ pay: 'fail' })
    await pass()
    receiver.received.length = 0
    receiver.answer = 200
    // Not suspended, to show that the deletion alone is enough.
    await h.admin`
      INSERT INTO organization_deletions (org_id, org_slug, org_name, requested_by_label)
      VALUES (${org.orgId}, ${org.slug}, 'alerts', 'the test')`
    until(new Date(due.getTime() + HOUR))
    await pass()
    assert.equal(receiver.received.length, 0)
    assert.equal(mine().length, 0)

    const deletion = { pool: h.pool, clock: h.clock, github: h.github, stripe: null, log: () => {} }
    const revoked = async () => (await h.admin<{ detail: any }[]>`
      SELECT detail FROM audit_entries
      WHERE org_id = ${org.orgId} AND action = 'organization.deletion_revoked_credentials'`)[0]?.detail
    for (let i = 0; i < 4 && !(await revoked()); i += 1) await advanceDeletion(deletion, org.orgId)
    assert.equal((await revoked()).alertAddresses, 2)
    assert.equal((await revoked()).timers, 1)
    for (const table of ['alert_channels', 'alert_messages', 'check_schedules']) {
      assert.equal((await h.admin`SELECT 1 FROM ${h.admin(table)} WHERE org_id = ${org.orgId}`).length, 0, table)
    }
  })

  it('an organization has a limit, and two people who add the last one at once do not pass it', async () => {
    await h.admin`
      INSERT INTO repositories (org_id, full_name)
      SELECT ${org.orgId}, ${org.slug} || '/more-' || n FROM generate_series(1, ${MAX_ORG_TIMERS - 1}) n`
    await h.admin`
      INSERT INTO check_schedules (org_id, repository_id, at_minute, time_zone, next_fire_at)
      SELECT org_id, id, 0, 'UTC', '2100-01-01' FROM repositories WHERE org_id = ${org.orgId} AND id <> ${org.repoId}`
    await h.admin`
      INSERT INTO alert_channels (org_id, repository_id, kind, user_id)
      SELECT org_id, id, 'mail', ${owner.userId} FROM repositories
      WHERE org_id = ${org.orgId} AND id <> ${org.repoId} LIMIT ${MAX_ORG_CHANNELS - 1}`
    await h.admin`INSERT INTO repositories (org_id, full_name) VALUES (${org.orgId}, ${`${org.slug}/last`})`
    const codes = async (path: string, input: object) => (await Promise.all(
      [org.repository, `${org.slug}/last`].map((repository) =>
        callProcedure(h, owner, path, 'mutation', { repository, ...input }))))
      .map((r) => errorCode(r.body)).sort()
    assert.deepEqual(await codes('alerts.setTimer', { time: '02:30', timeZone: 'UTC' }), ['PRECONDITION_FAILED', null])
    assert.deepEqual(await codes('alerts.addChannel', { kind: 'webhook', address: 'https://receiver.example/x' }),
      ['PRECONDITION_FAILED', null])
    const [n] = await h.admin<{ timers: number; channels: number }[]>`
      SELECT (SELECT count(*)::int FROM check_schedules WHERE org_id = ${org.orgId}) AS timers,
             (SELECT count(*)::int FROM alert_channels WHERE org_id = ${org.orgId}) AS channels`
    assert.deepEqual({ ...n }, { timers: MAX_ORG_TIMERS, channels: MAX_ORG_CHANNELS })
  })

  it('a time zone is stored by its one name', async () => {
    await ok('alerts.setTimer', { repository: org.repository, time: '02:30', timeZone: 'eUROPE/bERLIN' })
    assert.equal((await get()).timer.timeZone, 'Europe/Berlin')
  })

  // -------------------------------------------------------------------------
  // Who may see and change it
  // -------------------------------------------------------------------------

  it('the address goes in and never comes out', async () => {
    const added = await webhook()
    const address = `https://${RECEIVER_HOST}:${receiver.port}/hook-abcd`
    const seen = await get()
    assert.deepEqual(
      [seen.channels[0].host, seen.channels[0].last4], [RECEIVER_HOST, 'abcd'])
    for (const text of [JSON.stringify(seen), JSON.stringify(await h.admin`
      SELECT to_jsonb(c) - 'ciphertext' AS c FROM alert_channels c WHERE org_id = ${org.orgId}`),
      JSON.stringify(await h.admin`SELECT to_jsonb(a) AS a FROM audit_entries a WHERE org_id = ${org.orgId}`)]) {
      assert.ok(!text.includes('hook-abcd') && !text.includes(added.signingSecret), text)
    }
    const [row] = await h.admin<{ ciphertext: Buffer }[]>`SELECT ciphertext FROM alert_channels WHERE org_id = ${org.orgId}`
    assert.ok(!row!.ciphertext.toString('latin1').includes('hook-abcd'))
  })

  it('a sealed address copied into another row does not open', async () => {
    const { id } = await webhook()
    const other = await webhook('release')
    await h.admin`
      UPDATE alert_channels SET (ciphertext, nonce) =
        (SELECT ciphertext, nonce FROM alert_channels WHERE id = ${id}) WHERE id = ${other.id}`
    await result({ pay: 'fail' }, { branch: 'release' })
    await pass({ ...deps, log: () => {} })
    assert.equal(receiver.received.length, 0)
  })

  it('a new sealing key moves the addresses, and mail rows are left alone', async () => {
    // Rows other suites sealed under their own keys, which this run cannot open.
    await h.admin`DELETE FROM audit_stream_destinations`
    await h.admin`DELETE FROM alert_channels`
    await webhook()
    await ok('alerts.addChannel', { repository: org.repository, kind: 'mail', userId: owner.userId })
    const second = randomBytes(32).toString('base64')
    const both = keyringFrom({ AF_PROVIDER_KEY_SECRETS: `v1=${secret},v2=${second}`, AF_PROVIDER_KEY_VERSION: 'v2' })!
    const report = await reseal({ adminUrl, keyring: both, to: 'v2' })
    assert.deepEqual(report.problems.filter((p) => p.table === 'alert_channels'), [])
    const rows = await h.admin<{ kind: string; key_version: string | null }[]>`
      SELECT kind, key_version FROM alert_channels WHERE org_id = ${org.orgId} ORDER BY kind`
    assert.deepEqual(rows.map((r) => [r.kind, r.key_version]), [['mail', null], ['webhook', 'v2']])
    // Opening every row, which is what an operator does before the old key goes.
    const check = (await reseal({ adminUrl, keyring: both, mode: 'check', to: 'v2' }))
    assert.deepEqual(check.problems.filter((p) => p.table === 'alert_channels'), [])
    const counted = check.tables.find((t) => t.table === 'alert_channels')!
    assert.deepEqual(Object.keys(counted.versionsBefore), ['v2'])
    // The old key is gone and the address still opens.
    await result({ pay: 'fail' })
    await runAlertsOnce({ ...deps, keyring: keyringFrom({ AF_PROVIDER_KEY_SECRETS: `v2=${second}`, AF_PROVIDER_KEY_VERSION: 'v2' })! })
    assert.equal(receiver.received.length, 1)
  })

  it('an address inside this network is refused when it is saved', async () => {
    for (const address of ['https://169.254.169.254/x', 'https://localhost/x', 'http://receiver.test/x']) {
      const res = await callProcedure(h, owner, 'alerts.addChannel', 'mutation', { repository: org.repository, kind: 'webhook', address })
      assert.equal(errorCode(res.body), 'BAD_REQUEST', address)
    }
    assert.equal((await get()).channels.length, 0)
  })

  it('mail goes to a member of this organization and to nobody else', async () => {
    const other = await newOrg('elsewhere')
    const stranger = await signInAs(h, other, 'owner')
    const res = await callProcedure(h, owner, 'alerts.addChannel', 'mutation',
      { repository: org.repository, kind: 'mail', userId: stranger.userId })
    assert.equal(errorCode(res.body), 'BAD_REQUEST')
  })

  it('another organization can read none of it, set none of it, and report against none of it', async () => {
    const { id } = await webhook()
    until(await timer())
    await pass()
    const other = await newOrg('elsewhere')
    const stranger = await signInAs(h, other, 'owner')
    const missing = 'nobody/nothing'
    for (const [path, type, input] of [
      ['alerts.get', 'query', {}],
      ['alerts.setTimer', 'mutation', { time: '02:30', timeZone: 'UTC' }],
      ['alerts.removeTimer', 'mutation', {}],
      ['alerts.addChannel', 'mutation', { kind: 'webhook', address: 'https://receiver.example/x' }],
    ] as const) {
      const theirs = await callProcedure(h, stranger, path, type, { repository: org.repository, ...input })
      const none = await callProcedure(h, stranger, path, type, { repository: missing, ...input })
      assert.equal(errorCode(theirs.body), 'NOT_FOUND', path)
      // The two answers differ in the name that was asked for and in nothing else.
      const said = (b: unknown): string => (b as any).error.message
      assert.equal(said(theirs.body).replace(org.repository, missing), said(none.body), path)
    }
    for (const path of ['alerts.removeChannel', 'alerts.testChannel']) {
      assert.equal(errorCode((await callProcedure(h, stranger, path, 'mutation', { id })).body), 'NOT_FOUND', path)
    }
    const runId = mine()[0].inputs.run_id
    const foreign = await engineToken(other)
    const told = await send([report(runId, { verdict: 'fail' })], foreign)
    assert.equal(told.unprojected, 1)
    const beat = await h.fetch(`/v1/workloads/runs/${runId}/heartbeat`, {
      method: 'POST', headers: { authorization: `Bearer ${foreign}` },
    })
    assert.equal(beat.status, 409)
    const now = await get()
    assert.equal(now.runs[0].state, 'asked')
    assert.equal(now.channels.length, 1)
    assert.ok(now.timer)
  })

  it('a member and a viewer can see it and cannot change it', async () => {
    const { id } = await webhook()
    for (const role of ['member', 'viewer'] as const) {
      const person = await signInAs(h, org, role)
      await ok('alerts.get', { repository: org.repository }, person, 'query')
      for (const [path, input] of [
        ['alerts.setTimer', { repository: org.repository, time: '02:30', timeZone: 'UTC' }],
        ['alerts.removeTimer', { repository: org.repository }],
        ['alerts.addChannel', { repository: org.repository, kind: 'webhook', address: 'https://receiver.example/x' }],
        ['alerts.removeChannel', { id }],
        ['alerts.testChannel', { id }],
      ] as const) {
        assert.equal(errorCode((await callProcedure(h, person, path, 'mutation', input)).body), 'FORBIDDEN', `${role} ${path}`)
      }
    }
  })

  // Two people have the page open. `seen` is what was saved when the caller looked.
  it('ORDER two people look, one saves, the other saves: the second is refused and nothing is written over', async () => {
    const at = (time: string) => ({ time, timeZone: 'UTC', workflows: ['pay'], workflowFile: 'antifailure.yml' })
    const save = async (time: string, seen?: unknown): Promise<string | null> => {
      const res = await callProcedure(h, owner, 'alerts.setTimer', 'mutation',
        { repository: org.repository, ...at(time), ...(seen === undefined ? {} : { seen }) })
      return res.status === 200 ? null : errorCode(res.body)
    }
    const now = async (): Promise<string | undefined> => (await get()).timer?.time
    assert.equal(await save('02:30', at('01:00')), 'CONFLICT', 'the timer this person saw was turned off')
    assert.equal(await now(), undefined)
    assert.equal(await save('02:30', null), null)
    assert.equal(await save('03:00', null), 'CONFLICT', 'somebody else turned it on')
    assert.equal(await save('04:00', at('02:30')), null)
    for (const stale of [at('02:30'), { ...at('04:00'), timeZone: 'Europe/Berlin' }, { ...at('04:00'), workflows: [] },
      { ...at('04:00'), workflowFile: 'other.yml' }]) {
      assert.equal(await save('05:00', stale), 'CONFLICT', JSON.stringify(stale))
    }
    assert.equal(await now(), '04:00')
    assert.equal(await save('05:00'), null, 'a caller that does not say what it saw saves')
    // Both saw the same, and both save at once.
    const both = await Promise.all([save('06:00', at('05:00')), save('07:00', at('05:00'))])
    assert.deepEqual(both.sort(), ['CONFLICT', null])
  })

  it('the same person or address is refused twice for one branch, and taken for another', async () => {
    const add = async (more: Record<string, unknown>): Promise<string | null> => {
      const res = await callProcedure(h, owner, 'alerts.addChannel', 'mutation', { repository: org.repository, ...more })
      return res.status === 200 ? null : errorCode(res.body)
    }
    for (const place of [
      { kind: 'mail', userId: owner.userId },
      { kind: 'webhook', address: 'https://receiver.example/hook-abcd' },
      { kind: 'slack', address: 'https://hooks.slack.com/services/T0/B0/abcd' },
    ]) {
      assert.equal(await add(place), null)
      assert.equal(await add(place), 'CONFLICT', place.kind)
      assert.equal(await add({ ...place, branch: 'main' }), 'CONFLICT', 'the default branch by its name')
      assert.equal(await add({ ...place, branch: 'release' }), null)
    }
    // The same host and the same last four characters are not the same address.
    assert.equal(await add({ kind: 'webhook', address: 'https://receiver.example/other-abcd' }), null)
    assert.equal((await get()).channels.length, 7)
  })

  // console/lib/alertshapes.ts reads this answer to say it beside the field.
  it('a value of the wrong shape is answered with the field it is about', async () => {
    for (const [field, path, input] of [
      ['workflowFile', 'alerts.setTimer', { time: '02:30', timeZone: 'UTC', workflowFile: '.github/workflows/antifailure.yml' }],
      ['workflows', 'alerts.setTimer', { time: '02:30', timeZone: 'UTC', workflows: ['x'.repeat(201)] }],
      ['address', 'alerts.addChannel', { kind: 'webhook', address: `https://receiver.example/${'x'.repeat(2000)}` }],
      ['branch', 'alerts.addChannel', { kind: 'webhook', address: 'https://receiver.example/x', branch: 'x'.repeat(256) }],
    ] as const) {
      const res = await callProcedure(h, owner, path, 'mutation', { repository: org.repository, ...input })
      assert.equal(errorCode(res.body), 'BAD_REQUEST')
      assert.equal(JSON.parse((res.body as any).error.message)[0].path[0], field)
    }
  })

  it('the page is told whether a run that never reported had begun', async () => {
    until(await timer())
    await pass()
    assert.equal((await runs())[0].started, false)
    await h.admin`UPDATE scheduled_check_runs SET started_at = now() WHERE org_id = ${org.orgId}`
    assert.equal((await runs())[0].started, true)
  })

  it('the published description names both permissions of the timer', () => {
    const post = (openApiDocument() as any).paths['/trpc/alerts.setTimer'].post
    assert.match(post.description, /organization\.settings.*agents\.run for the repository/)
    assert.match(JSON.stringify(post.responses['403']), /organization\.settings or agents\.run/)
  })

  // A custom role can have the settings of the organization without the runs.
  it('setting a timer needs the permission to start runs in that repository', async () => {
    const viewer = await signInAs(h, org, 'viewer')
    const set = async (): Promise<string | null> => {
      const res = await callProcedure(h, viewer, 'alerts.setTimer', 'mutation',
        { repository: org.repository, time: '02:30', timeZone: 'UTC' })
      return res.status === 200 ? null : errorCode(res.body)
    }
    try {
      setPermissionResolver((r) => r.permission === 'organization.settings' || undefined)
      assert.equal(await set(), 'FORBIDDEN')
      setPermissionResolver((r) => r.permission === 'organization.settings' ||
        (r.permission === 'agents.run' && r.repository === 'another/one') || undefined)
      assert.equal(await set(), 'FORBIDDEN', 'the permission is for another repository')
      assert.equal((await get()).timer, null)
      setPermissionResolver((r) => r.permission === 'organization.settings' ||
        (r.permission === 'agents.run' && r.repository === org.repository) || undefined)
      assert.equal(await set(), null)
      // The worker asks for the same repository, and starts it.
      until(new Date((await get()).timer.nextAt))
      await pass()
      assert.equal(mine().length, 1)
    } finally {
      setPermissionResolver(null)
    }
  })

  const losses: [string, () => Promise<unknown>][] = [
    ['has another role', () => h.admin`UPDATE members SET role = 'viewer' WHERE user_id = ${owner.userId} AND org_id = ${org.orgId}`],
    ['left the organization', () => h.admin`DELETE FROM members WHERE user_id = ${owner.userId} AND org_id = ${org.orgId}`],
  ]
  for (const [what, lose] of losses) {
    it(`ORDER the timer set, and then the person ${what}: nothing starts, and a message says why`, async () => {
      await webhook()
      const due = await timer()
      await lose()
      until(due)
      await pass()
      assert.equal(mine().length, 0)
      assert.match(bodies()[0].started_failing[0].detail, /The person who set this timer may no longer start agent runs/)
      // Somebody who may saves it again.
      owner = await signInAs(h, org, 'admin')
      until(await timer())
      await pass()
      assert.equal(mine().length, 1)
    })
  }

  // The page tells the next person to save it again, and that person changes nothing.
  it('ORDER the person who saved left, and another one saves the same timer unchanged: it starts again', async () => {
    until(await timer(['pay']))
    await losses[1]![1]()
    await pass()
    assert.equal(mine().length, 0)
    owner = await signInAs(h, org, 'admin')
    const { nextAt, ...seen } = (await get()).timer
    await ok('alerts.setTimer', { repository: org.repository, ...seen, seen })
    assert.equal((await get()).timer.nextAt, nextAt, 'nothing about the timer has changed')
    until(new Date(nextAt))
    await pass()
    assert.equal(mine().length, 1)
  })

  it('ORDER the timer set, and then the person suspended: nothing starts until that is lifted', async () => {
    const due = await timer()
    await h.admin`UPDATE users SET suspended_at = now() WHERE id = ${owner.userId}`
    until(due)
    await pass()
    assert.equal(mine().length, 0)
    const [run] = await h.admin<{ state: string; detail: string }[]>`
      SELECT state, detail FROM scheduled_check_runs WHERE org_id = ${org.orgId}`
    assert.equal(run!.state, 'not_started')
    assert.match(run!.detail, /may no longer start agent runs/)

    await h.admin`UPDATE users SET suspended_at = NULL WHERE id = ${owner.userId}`
    until(new Date(due.getTime() + DAY))
    await pass()
    assert.equal(mine().length, 1, 'the same person and the same timer, the next day')
  })

  it('ORDER the timer removed after it was due and before it started: it still starts', async () => {
    const due = await timer()
    until(due)
    const real = h.github.dispatchWorkflow
    try {
      h.github.dispatchWorkflow = async () => { throw new GitHubUnavailable('down', { mayHaveActed: false }) }
      await pass()
    } finally {
      h.github.dispatchWorkflow = real
    }
    await ok('alerts.removeTimer', { repository: org.repository })
    h.clock.advance(HOUR)
    await pass()
    assert.equal(mine().length, 1)
  })
})
