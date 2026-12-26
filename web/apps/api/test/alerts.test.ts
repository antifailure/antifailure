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

  async function engineToken(o: Org): Promise<string> {
    const value = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${o.orgId}, 'ci', ${createHash('sha256').update(value).digest()}, 'aft_test')`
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
  afterEach(async () => {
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

  async function webhook(branch?: string): Promise<{ id: string; signingSecret: string }> {
    return ok('alerts.addChannel', {
      repository: org.repository, kind: 'webhook', address: `https://${RECEIVER_HOST}:${receiver.port}/hook-abcd`,
      ...(branch ? { branch } : {}),
    })
  }

  async function send(events: { type: string; payload: unknown; at?: Date }[], as = token): Promise<any> {
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${as}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        events: events.map((e, i) => ({
          id: randomUUID(), type: e.type, sequence: i + 1,
          // The engine names an environment after the project and the branch.
          envId: `af-${org.slug}-${(e.payload as { branch?: string }).branch ?? 'main'}`,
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
    verdicts: Record<string, string>, options: { branch?: string; at?: Date; runId?: string } = {},
  ): Promise<void> {
    const at = options.at ?? h.clock.now()
    const base = {
      repository: org.repository, branch: options.branch ?? 'main',
      run_id: options.runId ?? `run_${randomUUID()}`, kind: 'workflows',
    }
    await send([
      { type: 'run.started', payload: { ...base, started_at: at.toISOString() }, at },
      ...Object.entries(verdicts).map(([workflow, value]) =>
        ({ type: 'verdict.recorded', payload: { ...base, workflow, value }, at })),
      { type: 'run.finished', payload: { ...base, state: 'complete' }, at },
    ])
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
    assert.deepEqual(first.started_failing, [{ kind: 'workflow', name: 'sign-up', detail: null, since: failedAt }])
    assert.deepEqual([first.still_failing, first.good_again], [[], []])

    h.clock.advance(HOUR)
    await result({ 'sign-up': 'fail', pay: 'fail' })
    await pass()
    assert.deepEqual(namesIn(bodies()[1].started_failing), ['pay'])
    assert.deepEqual(namesIn(bodies()[1].still_failing), ['sign-up'])

    h.clock.advance(HOUR)
    await result({ 'sign-up': 'pass', pay: 'fail' })
    await pass()
    assert.deepEqual(bodies()[2].good_again, [{ kind: 'workflow', name: 'sign-up', detail: null, since: failedAt }])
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
    await webhook()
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
        verdict: 'pass', thresholds: [], ...payload,
      },
    }
  }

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

    await send([{ type: 'workload.started', payload: { workload_run_id: `scheduled-${run.id}` } }])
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

  it('ORDER the timer due while the server was restarting: one run when it is back, not one for each day', async () => {
    const due = await timer()
    until(new Date(due.getTime() + 3 * DAY + HOUR))
    // The first pass is the one a server makes when it starts.
    const worker = startAlertsWorker(deps)
    await eventually('the note of the missed run', async () => (await runs()).length > 0)
    await worker.stop()
    assert.equal(mine().length, 0, 'three days late is not run')
    assert.equal((await runs()).length, 1)

    until(new Date(due.getTime() + 4 * DAY + HOUR))
    const restarted = startAlertsWorker(deps)
    await eventually('the run', () => mine().length > 0)
    await restarted.stop()
    assert.equal(mine().length, 1, 'one hour late is run')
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
    assert.equal((await runs())[0].state, 'not_started')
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
    h.clock.advance(3 * MINUTE)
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
    await send([{ type: 'workload.started', payload: { workload_run_id: runId } }])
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
      { type: 'workload.started', payload: { workload_run_id: runId } }, report(runId, { verdict: 'fail' }),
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
    assert.match(bodies()[0].started_failing[0].detail, /without an answer for every workflow/)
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

  it('a failed run whose workflow is named says the workflow and nothing about the run', async () => {
    await webhook()
    until(await timer())
    await pass()
    await send([{ type: 'workload.started', payload: { workload_run_id: mine()[0].inputs.run_id } }])
    await result({ pay: 'fail' })
    await send([report(mine()[0].inputs.run_id, { verdict: 'fail' })])
    h.clock.advance(HOUR)
    await pass()
    assert.deepEqual(bodies().map((b) => namesIn(b.started_failing)), [['pay']])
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
    const worker = startAlertsWorker(dead.deps, 25)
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

  it('a receiver that never answers does not keep a message from another organization', async () => {
    await deadChannel()
    await result({ pay: 'fail' })
    org = await newOrg('neighbour')
    owner = await signInAs(h, org, 'owner')
    token = await engineToken(org)
    await webhook()
    await result({ pay: 'fail' })
    const dead = deadSender()
    const sending = runAlertsOnce(dead.deps)
    try {
      await dead.hanging
      await eventually('the message of the other organization', () => receiver.received.length === 1)
    } finally {
      dead.release()
      await sending
    }
  })

  it('an organization full of dead receivers is left after its time, and the next pass begins with the rest', async () => {
    const ids: string[] = []
    for (let i = 0; i < 8; i += 1) ids.push((await webhook()).id)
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
    const workers = [startAlertsWorker(deps, 10), startAlertsWorker(deps, 10)]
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
})
