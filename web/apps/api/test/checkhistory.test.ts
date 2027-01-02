// The history of each check, from the event an engine sends to the answer the
// console and the report are given.
//
// The orders are enumerated, because every one of them is an ordinary day: a
// failure that is repaired, one that arrives, one that nobody looked at in
// between, a project's very first run, and the two events of one run arriving
// the wrong way round or not at all.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import {
  available, startApi, seedOrg, dropOrg, signInAs, callProcedure,
  type ApiHarness, type Org, type SignedIn,
} from './harness.ts'
import {
  SILENT_AFTER_MS, HISTORY_RUNS, STRIP_RUNS, historyOf, chanceOfLuck, decodeChecks, markOf, signedWorkflow, startOf, type CheckRun, type RecordedCheck,
} from '../src/checkhistory.ts'

const hasDatabase = await available()

interface Sent {
  key: string; kind: string; name: string; place?: string; title?: string; result: string
  reason?: string; new_scope?: string; gone_scope?: string
}

const workflow = (result: string, name = 'sign-up'): Sent =>
  ({ key: `workflow|${name}`, kind: 'workflow', name, result })
const finding = (scope = 'ui:/orders'): Sent => ({
  key: 'finding|ui.server_error|/orders', kind: 'finding', name: 'ui.server_error', place: '/orders',
  title: 'Server error on /orders', result: 'fail', new_scope: scope, gone_scope: scope,
})

it('an empty place is no place, whatever a run says it looked at', () => {
  const check: RecordedCheck = {
    key: 'finding|x', kind: 'finding', name: 'x', place: '', title: '', result: 'fail', reason: null,
    newScope: '', goneScope: '',
  }
  const run: CheckRun = {
    id: 'r', branch: 'main', commit: null, pullRequest: null, state: 'complete', reason: null,
    truncated: false, looked: new Set(['']), trigger: null, ofBranch: false, ofPullRequest: false, startedAt: '', finishedAt: null, listed: null, checks: new Map(),
  }
  assert.equal(markOf(run, check, 'goneScope'), 'gap')
  assert.equal(markOf(run, { ...check, goneScope: 'ui:/a' }, 'goneScope'), 'gap')
  assert.equal(markOf({ ...run, looked: new Set(['ui:/a']) }, { ...check, goneScope: 'ui:/a' }, 'goneScope'), 'pass')
})

it('a failure before the strip and a later relapse have separate starting points', () => {
  const runs: CheckRun[] = Array.from({ length: STRIP_RUNS + 2 }, (_, i) => {
    const check: RecordedCheck = {
      key: 'x', kind: 'workflow', name: 'x', place: '', title: '', reason: null, newScope: '', goneScope: '',
      result: i > STRIP_RUNS ? 'warn' : i === STRIP_RUNS ? 'pass' : i === 1 ? 'flaky' : 'none',
    }
    return {
      id: String(i), branch: 'main', commit: null, pullRequest: null, state: 'complete', reason: null,
      truncated: false, looked: new Set<string>(), trigger: null, ofBranch: false, ofPullRequest: false,
      startedAt: '', finishedAt: null, listed: null, checks: new Map([[check.key, check]]),
    }
  })
  const [history] = historyOf(runs)
  assert.ok(history)
  assert.deepEqual(history.firstFailed, { run: String(STRIP_RUNS + 1), orEarlier: true, mark: 'warn' })
  assert.deepEqual(history.failingSince, { run: '1', orEarlier: false, mark: 'flaky' })
  assert.equal(history.changed, true)
  assert.deepEqual(history.strip, [...Array(STRIP_RUNS - 2).fill('gap'), 'flaky', 'gap'])
})

it('one good run is luck as often as the failure stays away, and nobody looking is no evidence', () => {
  assert.equal(chanceOfLuck(['fail', 'fail', 'fail']), 0)
  assert.equal(chanceOfLuck(['fail', 'gap', 'fail', 'pass', 'pass']), 0, 'what was before the failure does not count')
  assert.ok(Math.abs(chanceOfLuck(['fail', 'pass', 'fail']) - 1 / 3) < 1e-9)
  assert.equal(chanceOfLuck(['flaky']), 0.5)
  assert.equal(chanceOfLuck(['gap', 'pass']), 1)
})

it('words that Postgres cannot hold are made whole and not refused', () => {
  const [c] = decodeChecks([{ key: 'k', kind: 'finding', name: 'n', title: 'a\0b' + 'x'.repeat(297) + '\u{1F600}', result: 'fail' }]).checks
  assert.equal(Buffer.from(c!.title, 'utf8').toString('utf8'), c!.title)
  assert.ok(!c!.title.includes('\0'))
  assert.equal(c!.title.length, 300)
})

it('only what GitHub signed makes a run one of its branch or of its pull request', () => {
  const sha = 'a'.repeat(40)
  const push = { repository: 'acme/app', repositoryId: '7', event: 'push', ref: 'refs/heads/main', sha, runId: 1, runAttempt: 1 }
  const pull = { ...push, event: 'pull_request', ref: 'refs/pull/5/merge' }
  const says = { trigger: 'push', of_branch: true, checked_out: sha }
  const start = (workflow: any, payload: any = says, over: any = {}) =>
    startOf({ kind: over.kind ?? 'engine', workflow }, over.repo ?? 'Acme/App',
      { branch: 'main', pullRequest: 5, commit: 'head', ...over }, payload)
  /** What a comparison takes it for. */
  const of = (...args: Parameters<typeof start>) => {
    const { trigger, ofBranch, ofPullRequest, otherCommit } = start(...args)
    return { trigger, ofBranch: ofBranch && !otherCommit, ofPullRequest: ofPullRequest && !otherCommit }
  }

  assert.deepEqual(of(push), { trigger: 'push', ofBranch: true, ofPullRequest: false })
  assert.deepEqual(of(pull), { trigger: 'pull_request', ofBranch: false, ofPullRequest: true })
  assert.equal(of(pull, { ...says, checked_out: 'head' }).ofPullRequest, true, 'its own head was checked out')

  assert.equal(of({ ...push, ref: 'refs/heads/other' }).ofBranch, false, 'the job was for another branch')
  assert.equal(of({ ...push, repository: 'acme/other' }).ofBranch, false, 'the job was in another repository')
  assert.equal(of(push, { ...says, checked_out: 'b'.repeat(40) }).ofBranch, false, 'a step checked out something else')
  assert.equal(of({ ...push, sha: '' }, { ...says, checked_out: '' }).ofBranch, false)

  assert.equal(of({ ...pull, ref: 'refs/pull/6/merge' }).ofPullRequest, false, 'the job was for another pull request')
  assert.equal(of(pull, says, { pullRequest: null }).ofPullRequest, false)
  assert.equal(of({ ...pull, repository: 'acme/other' }).ofPullRequest, false)
  assert.equal(of({ ...pull, event: 'pull_request_target' }).ofPullRequest, false)
  assert.equal(of(pull, { ...says, checked_out: 'b'.repeat(40) }).ofPullRequest, false)
  assert.equal(of(pull, { ...says, checked_out: undefined }, { commit: null }).ofPullRequest, false)

  // Nothing the sender says moves these two. What it checked out is kept apart.
  for (const payload of [{}, { checked_out: 'b'.repeat(40) }, { of_branch: false, of_pull_request: true, trigger: 'x' }]) {
    const { ofBranch, ofPullRequest, otherCommit } = start(push, payload)
    assert.deepEqual([ofBranch, ofPullRequest, otherCommit], [true, false, true])
  }

  assert.deepEqual(signedWorkflow(push), push)
  for (const bad of [null, 'x', {}, { ...push, event: '' }, { ...push, sha: 7 }, { ...push, repositoryId: '' },
    { ...push, repositoryId: 7 }, { ...push, runId: undefined }, { ...push, runAttempt: '1' }]) {
    assert.equal(signedWorkflow(bad), null, JSON.stringify(bad))
  }
})

describe('the history of each check', {
  skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let h: ApiHarness
  let org: Org
  let other: Org
  let token: string
  let otherToken: string
  let viewer: SignedIn
  let stranger: SignedIn
  let n = 0

  async function engineToken(o: Org): Promise<string> {
    const t = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
      VALUES (${o.orgId}, 'ci', ${createHash('sha256').update(t).digest()}, 'aft_test')`
    return t
  }

  before(async () => {
    h = await startApi()
    org = await seedOrg(h.admin, 'checkhist')
    other = await seedOrg(h.admin, 'checkhist-other')
    token = await engineToken(org)
    otherToken = await engineToken(other)
    viewer = await signInAs(h, org, 'viewer')
    stranger = await signInAs(h, other, 'owner')
  })

  after(async () => {
    await dropOrg(h.admin, org.orgId)
    await dropOrg(h.admin, other.orgId)
    await h.close()
  })

  const HEAD = 'e'.repeat(40)
  /** The token a job of GitHub holds, with what GitHub signed about the job. */
  async function jobToken(o: Org, repo: string, event: string, ref: string, runId = 1): Promise<string> {
    const t = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix, workflow)
      VALUES (${o.orgId}, 'job', ${createHash('sha256').update(t).digest()}, 'aft_job',
              ${h.admin.json({ repository: repo, repositoryId: '7', event, ref, sha: HEAD, runId, runAttempt: 1 })})`
    return t
  }

  /** A repository of its own for each case, so no case reads another's runs. */
  const repository = (label: string) => `checkhist/${label}-${++n}`

  interface RunOptions {
    checks?: unknown[]; looked?: string[]; state?: string; branch?: string; pr?: number
    commit?: string; truncated?: boolean; minute: number; base?: string; envId?: string
    only?: 'started' | 'finished'; reversed?: boolean; token?: string; runId?: string
    /** What started it. A laptop has a token somebody pasted, and no signature. */
    trigger?: string; checkedOut?: string; as?: Org; project?: string
  }

  /** Sends one run, which began `minute` minutes after the clock's hour. */
  async function run(repo: string, o: RunOptions): Promise<any[]> {
    const start = new Date(h.clock.now().getTime() - 600 * 60_000 + o.minute * 60_000)
    const identity = {
      repository: repo, branch: o.branch ?? 'main', run_id: o.runId ?? `run-${o.minute}`,
      started_at: start.toISOString(), commit: o.commit ?? `c${o.minute}`,
      trigger: o.trigger ?? 'push', checked_out: o.checkedOut ?? HEAD,
      ...(o.project === undefined ? {} : { project: o.project }),
      ...(o.pr ? { pull_request: o.pr } : {}), ...(o.base ? { base_branch: o.base } : {}),
    }
    const envId = o.envId ?? (o.pr ? `pr-${o.pr}` : null)
    const event = (type: string, at: Date, payload: Record<string, unknown>) => ({
      id: randomUUID(), type, ...(envId ? { envId } : {}), sequence: 1,
      occurredAt: at.toISOString(), payload: { ...identity, ...payload },
    })
    const started = event('checks.started', start, {})
    const finished = event('checks.finished', new Date(start.getTime() + 30_000), {
      state: o.state ?? 'complete', checks: o.checks ?? [], looked: o.looked ?? [],
      ...(o.truncated ? { truncated: true } : {}),
    })
    const trigger = o.trigger ?? (o.pr ? 'pull_request' : 'push')
    const bearer = o.token ?? (trigger === 'local' ? token : await jobToken(o.as ?? org, repo, trigger,
      trigger === 'pull_request' ? `refs/pull/${o.pr}/merge` : `refs/heads/${o.branch ?? 'main'}`, 1000 + o.minute))
    const events = o.only === 'started' ? [started] : o.only === 'finished' ? [finished]
      : o.reversed ? [finished, started] : [started, finished]
    const outcomes: any[] = []
    // One request for each, so an order here is an order of arrival.
    for (const e of events) {
      const res = await h.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${bearer}`, 'content-type': 'application/json' },
        body: JSON.stringify({ events: [e] }),
      })
      assert.equal(res.status, 202, await res.clone().text())
      outcomes.push(...((await res.json()) as any).outcomes)
    }
    return outcomes
  }

  /** The report GitHub's check on a pull request has, which the page is opened from. */
  async function reported(repo: string, pr: number, commit: string, at = '2026-01-01T00:00:00Z'): Promise<void> {
    await h.admin`
      WITH pull AS (
        INSERT INTO pull_requests (org_id, repository_id, number, head_sha, head_ref, base_ref, head_repository)
        SELECT org_id, id, ${pr}, ${commit}, 'feature', 'main', full_name
        FROM repositories WHERE org_id = ${org.orgId} AND full_name = ${repo}
        ON CONFLICT (repository_id, number) DO UPDATE SET head_sha = EXCLUDED.head_sha RETURNING id)
      INSERT INTO pr_generations (org_id, pull_request_id, head_sha, deadline_at, queued_at)
      SELECT ${org.orgId}, id, ${commit}, now(), ${at}::timestamptz FROM pull`
  }

  const data = (r: { body: any }) => r.body.result.data
  const checks = async (repo: string, branch?: string, who = viewer) => data(await callProcedure(
    h, who, 'runs.checks', 'query', { repository: repo, ...(branch === undefined ? {} : { branch }) }))
  const changes = async (input: Record<string, unknown>, who = viewer) =>
    data(await callProcedure(h, who, 'runs.changes', 'query', input))
  const compare = async (body: Record<string, unknown>, as = token) => {
    const res = await h.fetch('/v1/checks/compare', {
      method: 'POST',
      headers: { authorization: `Bearer ${as}`, 'content-type': 'application/json' },
      body: JSON.stringify({ state: 'complete', ...body }),
    })
    return { status: res.status, body: (await res.json()) as any }
  }
  const commitOf = (page: any, id: string | undefined) =>
    page.runs.find((r: any) => r.id === id)?.commit

  it('two projects of one repository, with a check of the same name, have a history each', async () => {
    const repo = repository('projects')
    const leak = { key: 'finding|masking|public.customers.email', kind: 'finding', name: 'masking',
      place: 'public.customers.email', title: 'open', result: 'fail', new_scope: 'masking', gone_scope: 'masking' }
    for (const minute of [1, 2, 3]) {
      await run(repo, { minute, project: 'shop', envId: 'shop-main', checks: [workflow('fail'), leak], looked: ['masking'] })
    }
    const ask = (project?: string) => compare({
      repository: repo, branch: 'fix', pull_request: 7, ...(project === undefined ? {} : { project }),
      looked: ['masking'], checks: [workflow('fail')],
    })
    // It has never run on main, so nobody knows what it had there.
    assert.deepEqual((await ask('admin')).body, { base: null, branch: 'main', relations: {}, fixed: [], quiet: [], decided: {} })
    // One that does not say which it is, is not shop either.
    assert.equal((await ask()).body.base, null)
    assert.deepEqual((await ask('shop')).body.relations, { 'workflow|sign-up': 'known' })
    assert.deepEqual((await ask('shop')).body.fixed.map((f: any) => f.key), [leak.key])

    // Admin passes on main, and shop is still the one that ran last.
    await run(repo, { minute: 4, project: 'admin', envId: 'admin-main', checks: [workflow('pass')], looked: ['masking'] })
    await run(repo, { minute: 5, project: 'shop', envId: 'shop-main', checks: [workflow('fail'), leak], looked: ['masking'] })
    const admin = (await ask('admin')).body
    assert.deepEqual([admin.relations, admin.fixed, admin.quiet], [{ 'workflow|sign-up': 'new' }, [], []])

    // The strip of each, and the one that ran last when nobody chose.
    const page = async (project?: string) => data(await callProcedure(
      h, viewer, 'runs.checks', 'query', { repository: repo, ...(project === undefined ? {} : { project }) }))
    const first = await page()
    assert.deepEqual([first.projects, first.project, first.runs.length], [['shop', 'admin'], 'shop', 4])
    const second = await page('admin')
    assert.deepEqual(second.checks.map((c: any) => [c.key, c.strip]), [['workflow|sign-up', ['pass']]])
    assert.equal((await page('gone')).project, 'shop', 'the answer names the project it is about')
    await run(repo, { minute: 6, project: 'admin', branch: 'only-admins', trigger: 'local' })
    await run(repo, { minute: 6, project: 'admin', trigger: 'local', runId: 'laptop' })
    assert.deepEqual((await page('shop')).branches, ['main'])
    assert.deepEqual([(await page('shop')).leftOut, (await page('admin')).leftOut], [[], [{ trigger: 'local', runs: 1 }]])

    // One commit of one pull request, checked by both.
    const pull = { pr: 7, branch: 'fix', commit: 'f'.repeat(40), looked: ['masking'] }
    await run(repo, { ...pull, minute: 7, project: 'admin', envId: 'admin-fix', checks: [workflow('fail')] })
    await run(repo, { ...pull, minute: 8, project: 'shop', envId: 'shop-fix', checks: [workflow('pass')] })
    await reported(repo, 7, pull.commit)
    const of = (environment: string) => changes({ pr: 7, commit: pull.commit, environment })
    const [a, s] = [await of('admin-fix'), await of('shop-fix')]
    assert.deepEqual([a.problems.map((p: any) => p.relation), a.fixed], [['new'], []])
    assert.deepEqual([s.problems, s.fixed.length], [[], 2])
    // Shop had its answer from its own runs, also by the row of the run.
    assert.deepEqual((await changes({ runId: s.run.id })).fixed, s.fixed)
    assert.equal(await of('somebody-elses'), null)
  })

  it('what stands in for a branch that was never checked is of the same project', async () => {
    const repo = repository('projects-merged')
    await run(repo, { minute: 1, pr: 5, branch: 'a', commit: 'a'.repeat(40), project: 'shop', checks: [workflow('fail')] })
    h.clock.advance(120_000)
    await h.admin`
      INSERT INTO pull_requests (org_id, repository_id, number, head_sha, head_ref, base_ref, head_repository, state, closed_at)
      SELECT org_id, id, 5, ${'a'.repeat(40)}, 'a', 'main', full_name, 'merged', ${new Date(h.clock.now().getTime() - 60_000).toISOString()}
      FROM repositories WHERE org_id = ${org.orgId} AND full_name = ${repo}`
    const ask = async (project: string) => (await compare({ repository: repo, branch: 'b', pull_request: 6, project, checks: [workflow('fail')] })).body
    await run(repo, { minute: 2, project: 'shop', state: 'incomplete', checks: [workflow('pass', 'selected')] })
    assert.equal((await ask('shop')).base?.source, 'merged')
    assert.equal((await ask('admin')).base, null)
  })

  it('the first run ever: a failure is a failure, and nobody is told that it is new', async () => {
    const repo = repository('first')
    await run(repo, { minute: 1, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    const page = await checks(repo)
    assert.deepEqual(page.checks.map((c: any) => [c.key, c.current, c.strip, c.changed]), [
      ['workflow|sign-up', 'fail', ['fail'], false],
      ['finding|ui.server_error|/orders', 'fail', ['fail'], false],
    ])
    assert.deepEqual(page.checks[0].failingSince, { run: page.runs[0].id, orEarlier: true, mark: 'fail' },
      'it was there the first time anybody looked, so nobody knows when it began')

    const of = await changes({ runId: page.runs[0].id })
    assert.equal(of.base, null, 'there was no earlier run, so there is nothing to compare with')
    assert.deepEqual(of.problems.map((p: any) => p.relation), ['unknown', 'unknown'])
    assert.deepEqual(of.fixed, [])
  })

  it('failing then passing: fixed, and the strip shows both', async () => {
    const repo = repository('repaired')
    await run(repo, { minute: 1, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    await run(repo, { minute: 2, checks: [workflow('pass')], looked: ['ui:/orders'] })
    const page = await checks(repo)
    for (const c of page.checks) {
      assert.deepEqual(c.strip, ['fail', 'pass'], c.key)
      assert.equal(c.current, 'pass', c.key)
      assert.equal(c.changed, true, c.key)
      assert.equal(c.failingSince, null, c.key)
      assert.equal(commitOf(page, c.firstFailed.run), 'c1', c.key)
    }
    assert.equal(page.checks.length, 2)
    const of = await changes({ runId: page.runs[0].id })
    assert.deepEqual(of.fixed.map((f: any) => f.key).sort(), ['finding|ui.server_error|/orders', 'workflow|sign-up'])
    assert.deepEqual(of.problems, [])
  })

  it('passing then failing: new, and failing since the run it began in', async () => {
    const repo = repository('broken')
    await run(repo, { minute: 1, checks: [workflow('pass')], looked: ['ui:/orders'] })
    await run(repo, { minute: 2, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    await run(repo, { minute: 3, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    const page = await checks(repo)
    for (const c of page.checks) {
      assert.deepEqual(c.strip, ['pass', 'fail', 'fail'], c.key)
      assert.equal(commitOf(page, c.failingSince.run), 'c2', c.key)
      assert.equal(c.failingSince.orEarlier, false)
      assert.equal(c.changed, false, 'the last two runs agree')
    }
    const second = await changes({ runId: page.runs[1].id })
    assert.deepEqual(second.problems.map((p: any) => p.relation), ['new', 'new'])
    const third = await changes({ runId: page.runs[0].id })
    assert.deepEqual(third.problems.map((p: any) => p.relation), ['known', 'known'])
    assert.equal(third.base.commit, 'c2')
  })

  it('where something began is said in the words of that run, not of a later one', async () => {
    const repo = repository('words')
    await run(repo, { minute: 1, checks: [workflow('pass')] })
    await run(repo, { minute: 2, checks: [workflow('warn')] })
    await run(repo, { minute: 3, checks: [workflow('fail')] })
    const failing = await checks(repo)
    assert.equal(failing.checks[0].current, 'fail')
    assert.deepEqual(failing.checks[0].failingSince, { run: failing.runs[1].id, orEarlier: false, mark: 'warn' })
    await run(repo, { minute: 4, checks: [workflow('pass')] })
    const repaired = await checks(repo)
    assert.deepEqual(repaired.checks[0].firstFailed, { run: repaired.runs[2].id, orEarlier: false, mark: 'warn' })
  })

  it('a gap between two failures is not a pass, and does not start the failure again', async () => {
    const repo = repository('gap')
    await run(repo, { minute: 1, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    // Blocked, cancelled, never heard of again, and one that looked elsewhere.
    await run(repo, { minute: 2, checks: [workflow('none')], looked: [] })
    await run(repo, { minute: 3, state: 'cancelled', checks: [], looked: ['ui:/orders'] })
    await run(repo, { minute: 4, only: 'started' })
    await run(repo, { minute: 5, checks: [], looked: ['ui:/members'] })
    const during = await checks(repo)
    for (const c of during.checks) {
      assert.deepEqual(c.strip, ['fail', 'gap', 'gap', 'gap', 'gap'], c.key)
      assert.equal(c.current, 'fail', `${c.key} was called something else because nobody looked`)
      assert.equal(c.changed, false, c.key)
    }
    for (const r of during.runs) {
      assert.deepEqual((await changes({ runId: r.id })).fixed, [], `${r.commit} was said to have fixed something`)
    }
    await run(repo, { minute: 6, checks: [workflow('fail'), finding()], looked: ['ui:/orders'] })
    const page = await checks(repo)
    for (const c of page.checks) {
      assert.deepEqual(c.strip, ['fail', 'gap', 'gap', 'gap', 'gap', 'fail'], c.key)
      assert.equal(commitOf(page, c.failingSince.run), 'c1', c.key)
    }
    const last = await changes({ runId: page.runs[0].id })
    assert.deepEqual(last.problems.map((p: any) => p.relation), ['known', 'known'],
      'the last run with an answer is the one that decides')
  })

  it('a run cut short, or whose checks did not all fit, fixes nothing by its silence', async () => {
    const repo = repository('short')
    await run(repo, { minute: 1, checks: [finding()], looked: ['ui:/orders'] })
    await run(repo, { minute: 2, checks: [], looked: ['ui:/orders'], truncated: true })
    const page = await checks(repo)
    assert.deepEqual(page.checks[0].strip, ['fail', 'gap'])
    assert.deepEqual((await changes({ runId: page.runs[0].id })).fixed, [])
  })

  it('a finding no run can prove gone is never fixed and never new', async () => {
    const repo = repository('unprovable')
    await run(repo, { minute: 1, checks: [finding('')], looked: ['ui:/orders', ''] })
    await run(repo, { minute: 2, checks: [], looked: ['ui:/orders', ''] })
    const page = await checks(repo)
    assert.deepEqual(page.checks[0].strip, ['fail', 'gap'])
    assert.deepEqual((await changes({ runId: page.runs[0].id })).fixed, [])
    const asked = await compare({ repository: `${repo}`, branch: 'pr', checks: [{ ...finding(''), key: 'finding|other' }] })
    assert.deepEqual(asked.body.relations, { 'finding|other': 'unknown' })
    // Main had this one two runs ago and may have repaired it since.
    const older = await compare({ repository: repo, branch: 'pr', checks: [finding('')] })
    assert.deepEqual(older.body.relations, { [finding('').key]: 'unknown' })
    await run(repo, { minute: 3, checks: [finding('')] })
    const last = await compare({ repository: repo, branch: 'pr', checks: [finding('')] })
    assert.deepEqual(last.body.relations, { [finding('').key]: 'known' })
  })

  it('comes and goes: a problem main had before and not last time is back again, not new', async () => {
    const repo = repository('flicker')
    await run(repo, { minute: 1, checks: [workflow('fail')] })
    await run(repo, { minute: 2, checks: [workflow('pass')] })
    const asked = await compare({ repository: repo, branch: 'feature', checks: [workflow('fail')] })
    assert.deepEqual(asked.body.relations, { 'workflow|sign-up': 'returned' })
    await run(repo, { minute: 3, checks: [workflow('flaky')] })
    const page = await checks(repo)
    assert.deepEqual(page.checks[0].strip, ['fail', 'pass', 'flaky'])
    assert.equal(page.checks[0].changed, true)
    assert.equal(commitOf(page, page.checks[0].failingSince.run), 'c3')
    assert.equal(commitOf(page, page.checks[0].firstFailed.run), 'c1')
  })

  it('ORDER an older engine, then one that words a title differently: the same checks, still there since then', async () => {
    const repo = repository('retitled')
    const hosts = ['a.example', 'b.example']
    const at = (name: string, result: string, title: (host: string) => string): Sent[] => hosts.map((host) => ({
      key: `finding|${name}|${host}`, kind: 'finding', name, place: host, title: title(host), result, new_scope: 'egress',
    }))
    const older = [
      ...at('egress_surprise', 'warn', () => 'A page asked for 2 hosts.'), ...at('egress_other', 'pass', () => '2 hosts.')]
    const newer = [
      ...at('egress_surprise', 'warn', (host) => `A page asked for ${host}.`), ...at('egress_other', 'pass', (host) => `${host}.`)]
    await run(repo, { minute: 1, checks: older, looked: ['egress'] })
    await run(repo, { minute: 2, checks: older, looked: ['egress'] })
    await run(repo, { minute: 3, checks: newer, looked: ['egress'] })

    const page = await checks(repo)
    assert.equal(page.checks.length, 4, 'a new title is not a new check')
    for (const c of page.checks) {
      const bad = c.name === 'egress_surprise'
      assert.deepEqual(c.strip, Array(3).fill(bad ? 'warn' : 'pass'), c.key)
      assert.equal(c.changed, false, c.key)
      assert.equal(commitOf(page, c.failingSince?.run), bad ? 'c1' : undefined, c.key)
      assert.ok(c.title.includes(c.place), `${c.key} is shown with the newest title: ${c.title}`)
    }
    const of = await changes({ runId: page.runs[0].id })
    assert.deepEqual(of.problems.map((p: any) => [p.key, p.relation]),
      hosts.map((host) => [`finding|egress_surprise|${host}`, 'known']))
    assert.deepEqual([of.fixed, of.quiet], [[], []])

    // A pull request with the newer engine, and a base branch that has only the older one.
    const base = repository('retitled-base')
    await run(base, { minute: 1, checks: older, looked: ['egress'] })
    const asked = (await compare({ repository: base, branch: 'pr', checks: newer, looked: ['egress'] })).body
    assert.deepEqual(asked.relations, Object.fromEntries(hosts.map((host) => [`finding|egress_surprise|${host}`, 'known'])))
    assert.deepEqual(asked.fixed, [])
  })

  it('a pull request is compared with the branch it merges into, as that was at the time', async () => {
    const repo = repository('pull')
    await run(repo, { minute: 1, checks: [workflow('pass'), workflow('fail', 'pay')] })
    await run(repo, { minute: 2, branch: 'feature', pr: 7, base: 'main', checks: [workflow('fail'), workflow('pass', 'pay')] })
    // Main breaks the same way afterwards. The pull request was still first.
    await run(repo, { minute: 3, checks: [workflow('fail'), workflow('fail', 'pay')] })
    await reported(repo, 7, 'c2')
    const of = await changes({ pr: 7, commit: 'c2', environment: 'pr-7' })
    assert.equal(of.base.commit, 'c1')
    assert.equal(of.base.source, 'branch')
    assert.deepEqual(of.problems.map((p: any) => [p.key, p.relation]), [['workflow|sign-up', 'new']])
    assert.deepEqual(of.fixed.map((f: any) => f.key), ['workflow|pay'])

    const page = await checks(repo)
    assert.equal(page.branch, 'main', 'the default branch is what is shown first')
    assert.deepEqual(page.branches, ['main', 'feature'])
    assert.equal(page.runs.length, 2, 'the pull request is in the history of main')
    assert.equal((await checks(repo, '')).runs.length, 3)
    assert.equal((await checks(repo, 'feature')).runs.length, 1)
  })

  it('a failure that comes and goes on main is not fixed by one good run', async () => {
    const repo = repository('luck')
    for (const [i, result] of (['fail', 'pass', 'fail', 'fail'] as const).entries()) {
      await run(repo, { minute: i, checks: [workflow(result), workflow('fail', 'always')] })
    }
    await run(repo, { minute: 9, branch: 'feature', pr: 21, base: 'main', checks: [workflow('pass'), workflow('pass', 'always')] })
    await reported(repo, 21, 'c9')
    const of = await changes({ pr: 21, commit: 'c9', environment: 'pr-21' })
    assert.deepEqual(of.fixed.map((f: any) => f.key), ['workflow|always'])
    assert.deepEqual(of.quiet.map((f: any) => f.key), ['workflow|sign-up'])
  })

  it('the run that had the last answer is named, and only when it was not the last run', async () => {
    const repo = repository('decided')
    await run(repo, { minute: 1, checks: [workflow('fail'), workflow('pass', 'pay')] })
    await run(repo, { minute: 2, checks: [workflow('none'), workflow('pass', 'pay')] })
    const asked = (await compare({ repository: repo, branch: 'pr', checks: [workflow('fail'), workflow('fail', 'pay')] })).body
    assert.equal(asked.base.commit, 'c2')
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'known', 'workflow|pay': 'new' })
    assert.deepEqual(asked.decided, { 'workflow|sign-up': { commit: 'c1', pull_request: null } })
    const gone = (await compare({ repository: repo, branch: 'pr', checks: [workflow('pass')] })).body
    assert.deepEqual(gone.fixed.map((f: any) => f.key), ['workflow|sign-up'])
    assert.equal(gone.decided['workflow|sign-up'].commit, 'c1')
  })

  it('a finding the project has silenced is there without an answer, and not fixed', async () => {
    const repo = repository('silenced')
    await run(repo, { minute: 1, checks: [finding()], looked: ['ui:/orders'] })
    await run(repo, { minute: 2, checks: [{ ...finding(), result: 'none', reason: 'accepted under ui.ignore' }], looked: ['ui:/orders'] })
    const page = await checks(repo)
    assert.deepEqual(page.checks[0].strip, ['fail', 'gap'])
    const of = await changes({ runId: page.runs[0].id })
    assert.deepEqual([of.fixed, of.quiet], [[], []])
  })

  it('a check that was renamed is absent, and not fixed', async () => {
    const repo = repository('renamed')
    await run(repo, { minute: 1, checks: [workflow('fail', 'old-name')] })
    await run(repo, { minute: 2, checks: [workflow('fail', 'new-name')] })
    const page = await checks(repo)
    assert.deepEqual(page.checks.map((c: any) => [c.name, c.absent]), [['new-name', false], ['old-name', true]])
    assert.deepEqual((await changes({ runId: page.runs[0].id })).fixed, [])
  })

  it("a fork's branch called main is not part of the history of main", async () => {
    const repo = repository('fork')
    await run(repo, { minute: 1, branch: 'main', pr: 66, commit: 'fork', base: 'main', checks: [workflow('fail')] })
    const before = await checks(repo)
    assert.equal(before.branch, null, 'main has no run of its own yet')
    assert.deepEqual(before.branches, [])
    await run(repo, { minute: 2, checks: [workflow('pass')] })
    await run(repo, { minute: 3, branch: 'main', pr: 66, commit: 'fork2', base: 'main', checks: [workflow('fail')] })
    const page = await checks(repo)
    assert.equal(page.branch, 'main')
    assert.deepEqual(page.runs.map((r: any) => r.commit), ['c2'])
    assert.deepEqual(page.checks[0].strip, ['pass'])
    assert.equal((await checks(repo, '')).runs.length, 3)
  })

  it('a run that says it began in the year 2099 does not stay the newest one', async () => {
    const repo = repository('clock')
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${await jobToken(org, repo, 'push', 'refs/heads/main')}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events: [{
        id: randomUUID(), type: 'checks.finished', occurredAt: new Date(h.clock.now().getTime() - 600 * 60_000).toISOString(),
        payload: { repository: repo, branch: 'main', run_id: 'wrong', commit: 'wrong', state: 'complete', looked: [],
          started_at: '2099-01-01T00:00:00Z', checks: [workflow('fail')], checked_out: HEAD },
      }] }),
    })
    assert.equal(res.status, 202)
    await run(repo, { minute: 5, checks: [workflow('pass')] })
    assert.deepEqual((await checks(repo)).runs.map((r: any) => r.commit), ['c5', 'wrong'])
  })

  it('a NUL and half a character in one check do not lose the batch', async () => {
    const repo = repository('nul')
    await run(repo, { minute: 1, checks: [{ ...finding(), title: 'x\0y \uD83D' }, workflow('pass')] })
    const page = await checks(repo)
    assert.equal(page.checks.length, 2)
    assert.equal(page.checks[0].title, 'x\uFFFDy \uFFFD')
  })

  it('what is only flaky on main and fails every time here is worse, and not already there', async () => {
    const repo = repository('worse')
    await run(repo, { minute: 1, checks: [workflow('flaky'), workflow('flaky', 'both'), workflow('fail', 'broken')] })
    const asked = (await compare({ repository: repo, branch: 'pr',
      checks: [workflow('fail'), workflow('flaky', 'both'), workflow('fail', 'broken')] })).body
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'worse', 'workflow|both': 'known', 'workflow|broken': 'known' })
  })

  it('a column nobody could read is not fixed, and one that never had an answer has no line', async () => {
    const repo = repository('unread')
    const leak = (column: string, result: string) => ({ key: `finding|masking|${column}`, kind: 'finding', name: 'masking',
      place: column, title: column, result, new_scope: 'masking', gone_scope: 'masking' })
    await run(repo, { minute: 1, checks: [leak('a.b.c', 'fail'), leak('a.b.d', 'fail'), leak('a.b.bytes', 'none')], looked: ['masking'] })
    await run(repo, { minute: 2, branch: 'feature', pr: 31, base: 'main', looked: ['masking'],
      checks: [leak('a.b.c', 'none'), leak('a.b.e', 'fail'), leak('a.b.bytes', 'none')] })
    await reported(repo, 31, 'c2')
    const of = await changes({ pr: 31, commit: 'c2', environment: 'pr-31' })
    assert.deepEqual(of.fixed.map((f: any) => f.key), ['finding|masking|a.b.d'])
    assert.deepEqual(of.problems.map((p: any) => [p.key, p.relation]), [['finding|masking|a.b.e', 'new']])
    assert.deepEqual((await checks(repo)).checks.map((c: any) => c.key).sort(), ['finding|masking|a.b.c', 'finding|masking|a.b.d'])
  })

  it('a run on a laptop with main checked out is kept, named, and is not main', async () => {
    const repo = repository('laptop')
    await run(repo, { minute: 1, checks: [workflow('fail')] })
    await run(repo, { minute: 2, checks: [workflow('pass')], trigger: 'local' })
    await run(repo, { minute: 3, checks: [workflow('pass')], trigger: 'pull_request_target' })
    const asked = (await compare({ repository: repo, branch: 'pr', checks: [workflow('fail')] })).body
    assert.equal(asked.base.commit, 'c1')
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'known' })
    const main = await checks(repo)
    assert.deepEqual(main.checks[0].strip, ['fail'])
    assert.deepEqual(main.leftOut, [{ trigger: 'local', runs: 1 }, { trigger: 'pull_request_target', runs: 1 }])
    const all = await checks(repo, '')
    assert.deepEqual(all.runs.map((r: any) => [r.commit, r.trigger, r.ofBranch]),
      [['c3', 'pull_request_target', false], ['c2', 'local', false], ['c1', 'push', true]])
  })

  it('a branch with only laptop runs has no run of its own, and the page says why', async () => {
    const repo = repository('onlylaptop')
    await run(repo, { minute: 1, checks: [workflow('fail')], trigger: 'local' })
    assert.equal((await compare({ repository: repo, branch: 'pr', checks: [workflow('fail')] })).body.base, null)
    const page = await checks(repo)
    assert.deepEqual([page.branch, page.branches, page.defaultBranch], [null, [], 'main'])
    assert.deepEqual(page.leftOut, [{ trigger: 'local', runs: 1 }])
  })

  it('one event that says no is enough, in either order', async () => {
    for (const [i, order] of [[HEAD, 'other'], ['other', HEAD]].entries()) {
      const repo = repository(`half${i}`)
      await run(repo, { minute: 1, only: 'started', checkedOut: order[0] })
      await run(repo, { minute: 1, only: 'finished', checkedOut: order[1], checks: [workflow('fail')] })
      const all = await checks(repo, '')
      assert.equal(all.runs.length, 1)
      assert.equal(all.runs[0].ofBranch, false)
      assert.equal(all.runs[0].state, 'complete')
    }
  })

  it('a job of main that checked out another commit is kept, and is not main', async () => {
    const repo = repository('elsewhere')
    await run(repo, { minute: 1, checks: [workflow('pass')], checkedOut: 'other' })
    const alone = await checks(repo)
    assert.deepEqual([alone.branch, alone.branches], [null, []], 'main has no run of its own yet')
    assert.deepEqual(alone.leftOut, [{ trigger: 'push', runs: 1 }])
    await run(repo, { minute: 2, checks: [workflow('fail')] })
    await run(repo, { minute: 3, checks: [workflow('pass')], checkedOut: 'other' })
    const page = await checks(repo)
    assert.deepEqual(page.runs.map((r: any) => r.commit), ['c2'])
    const asked = (await compare({ repository: repo, branch: 'pr', checks: [workflow('fail')] })).body
    assert.equal(asked.base.commit, 'c2')
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'known' })
  })

  it('what main repaired by itself is not something this run fixed', async () => {
    const repo = repository('main-repaired')
    await run(repo, { minute: 1, checks: [workflow('fail')] })
    await run(repo, { minute: 2, checks: [workflow('pass')] })
    await run(repo, { minute: 3, branch: 'feature', pr: 8, base: 'main', checks: [workflow('pass')] })
    await reported(repo, 8, 'c3')
    const of = await changes({ pr: 8, commit: 'c3', environment: 'pr-8' })
    assert.equal(of.base.commit, 'c2')
    assert.deepEqual(of.fixed, [])
    assert.deepEqual(of.quiet, [], 'main was already good, so this run changed nothing')
  })

  it('a run of main that was cut short is not what anything is compared with', async () => {
    const repo = repository('main-cut-short')
    await run(repo, { minute: 1, checks: [workflow('pass')] })
    await run(repo, { minute: 2, state: 'incomplete', checks: [workflow('fail')] })
    const asked = (await compare({ repository: repo, branch: 'feature', checks: [workflow('fail')] })).body
    assert.equal(asked.base.commit, 'c1')
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'new' })
  })

  it('when main is never checked itself, the last merged pull request stands in, and is named', async () => {
    const repo = repository('merged')
    await run(repo, { minute: 1, branch: 'one', pr: 1, base: 'main', commit: 'head-one', checks: [workflow('fail')] })
    await run(repo, { minute: 2, branch: 'two', pr: 2, base: 'main', commit: 'head-two', checks: [workflow('pass')] })
    const ask = () => compare({ repository: repo, branch: 'three', base_branch: 'main', pull_request: 3, checks: [workflow('fail')] })
    assert.equal((await ask()).body.base, null, 'neither is merged, so neither says anything about main')
    h.clock.advance(120_000)

    const [r] = await h.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE org_id = ${org.orgId} AND full_name = ${repo}`
    for (const [number, state] of [[1, 'merged'], [2, 'closed']] as const) {
      await h.admin`
        INSERT INTO pull_requests (org_id, repository_id, number, head_sha, head_ref, base_ref, head_repository, state, closed_at)
        VALUES (${org.orgId}, ${r!.id}, ${number}, ${number === 1 ? 'head-one' : 'head-two'}, 'x', 'main', ${repo}, ${state},
                ${new Date(h.clock.now().getTime() - 60_000).toISOString()})`
    }
    const asked = (await ask()).body
    assert.equal(asked.base.source, 'merged')
    assert.equal(asked.base.pull_request, 1, 'a pull request that was closed and not merged is not main')
    assert.deepEqual(asked.relations, { 'workflow|sign-up': 'known' })

    // The pull request's own run before the merge, and nothing else about its commit.
    await run(repo, { minute: 3, branch: 'one', pr: 1, base: 'main', commit: 'head-one', checks: [workflow('pass')] })
    assert.deepEqual((await ask()).body.relations, { 'workflow|sign-up': 'known' }, 'this one was sent in after the merge')
    await h.admin`UPDATE check_runs SET reported_at = started_at WHERE commit_sha = 'head-one' AND org_id = ${org.orgId}`
    assert.deepEqual((await ask()).body.relations, { 'workflow|sign-up': 'returned' }, 'before the merge it counts')
    await h.admin`UPDATE check_runs SET other_commit = true WHERE commit_sha = 'head-one' AND org_id = ${org.orgId}`
    assert.equal((await ask()).body.base, null, 'it checked out something else')
    await h.admin`UPDATE check_runs SET other_commit = false WHERE commit_sha = 'head-one' AND org_id = ${org.orgId}`
    await h.admin`UPDATE check_runs SET of_pull_request = false WHERE commit_sha = 'head-one' AND org_id = ${org.orgId}`
    assert.equal((await ask()).body.base, null, 'nobody signed for it')

    // Nothing of main to show, so every branch is shown together.
    const page = await checks(repo)
    assert.equal(page.branch, null)
    assert.equal(page.runs.length, 3)

    // The moment main has a run of its own, that is what decides.
    await run(repo, { minute: 4, checks: [workflow('pass')] })
    const own = (await ask()).body
    assert.equal(own.base.source, 'branch')
    assert.deepEqual(own.relations, { 'workflow|sign-up': 'new' })
  })

  describe('the two events of one run', () => {
    for (const [name, o, state] of [
      ['begin then end', {}, 'complete'],
      ['end then begin', { reversed: true }, 'complete'],
      ['end and no begin', { only: 'finished' }, 'complete'],
      ['begin and no end', { only: 'started' }, 'running'],
    ] as const) {
      it(`${name}: ${state}`, async () => {
        const repo = repository('order')
        await run(repo, { minute: 590, checks: [workflow('fail')], ...o })
        const page = await checks(repo)
        assert.equal(page.runs.length, 1)
        assert.equal(page.runs[0].state, state)
        assert.equal(page.checks.length, state === 'complete' ? 1 : 0)
      })
    }

    it('both at once write one run', async () => {
      const repo = repository('together')
      // The repository exists first, so what races is the run and nothing else.
      await run(repo, { minute: 1, checks: [] })
      await Promise.all([
        run(repo, { minute: 2, only: 'started' }),
        run(repo, { minute: 2, only: 'finished', checks: [workflow('fail')] }),
      ])
      const page = await checks(repo)
      assert.equal(page.runs.length, 2)
      assert.equal(page.runs[0].state, 'complete')
      assert.equal(page.checks.length, 1)
    })

    it('a second end does not rewrite the first', async () => {
      const repo = repository('twice')
      await run(repo, { minute: 1, checks: [workflow('fail')] })
      await run(repo, { minute: 1, checks: [workflow('pass')] })
      const page = await checks(repo)
      assert.deepEqual(page.checks.map((c: any) => c.strip), [['fail']])
    })

    it('a run that has said nothing for hours is shown as one that never ended', async () => {
      const repo = repository('silent')
      const minutes = 600 - SILENT_AFTER_MS / 60_000
      await run(repo, { minute: minutes - 1, only: 'started' })
      await run(repo, { minute: minutes + 1, only: 'started' })
      const page = await checks(repo)
      assert.deepEqual(page.runs.map((r: any) => r.state), ['running', 'silent'])
    })
  })

  it('one check that cannot be read keeps the others, and the run then fixes nothing', async () => {
    const repo = repository('malformed')
    await run(repo, { minute: 1, checks: [finding()], looked: ['ui:/orders'] })
    const outcomes = await run(repo, {
      minute: 2, looked: ['ui:/orders'],
      checks: [null, { kind: 'workflow' }, { ...workflow('pass'), kind: 'planet' }, workflow('splendid')],
    })
    assert.match(outcomes[1].note, /3 of its checks could not be read/)
    const page = await checks(repo)
    const by = Object.fromEntries(page.checks.map((c: any) => [c.key, c.strip]))
    assert.deepEqual(by['finding|ui.server_error|/orders'], ['fail', 'gap'])
    assert.deepEqual(by['workflow|sign-up'], ['gap', 'gap'], 'a word nobody knows is not a pass')
  })

  it('a failure older than what was read is said to be older, and the strip stays short', async () => {
    const repo = repository('long')
    // The first one passed, and is one more than is read.
    for (let i = 0; i <= HISTORY_RUNS; i++) {
      await run(repo, { minute: i, checks: [workflow(i === 0 ? 'pass' : 'fail')], only: 'finished' })
    }
    const [c] = (await checks(repo)).checks
    assert.equal(c.strip.length, STRIP_RUNS)
    assert.equal(c.failingSince.orEarlier, true)
    assert.equal(c.firstFailed.orEarlier, true)
  })

  /** The job whose checks `run` sends for that minute, with a token of its own. */
  const jobOf = (repo: string, minute: number) => jobToken(org, repo, 'push', 'refs/heads/main', 1000 + minute)

  /** A run of the workflows, begun `seconds` into the run of that minute. */
  async function drove(repo: string, envId: string, minute: number, seconds: number, bearer: string): Promise<string> {
    const start = new Date(h.clock.now().getTime() - 600 * 60_000 + minute * 60_000 + seconds * 1000).toISOString()
    const res = await h.fetch('/v1/events', {
      method: 'POST',
      headers: { authorization: `Bearer ${bearer}`, 'content-type': 'application/json' },
      body: JSON.stringify({ events: [{
        id: randomUUID(), type: 'run.started', envId, sequence: 5, occurredAt: start,
        payload: { repository: repo, branch: 'main', run_id: `agents-${randomUUID()}`, kind: 'workflows', started_at: start },
      }] }),
    })
    assert.equal(res.status, 202)
    const [row] = await h.admin<{ id: string }[]>`
      SELECT r.id FROM runs r JOIN environments e ON e.id = r.environment_id
      WHERE e.org_id = ${org.orgId} AND e.env_id = ${envId} AND r.started_at = ${start}`
    assert.ok(row, 'the run was stored')
    return row.id
  }

  it('a hosted Tasks finish alone supplies the saved run with results but no output', async () => {
    const repo = repository('tasks')
    const envId = `env-tasks-${randomUUID().slice(0, 8)}`
    await run(repo, { minute: 0, checks: [workflow('fail', 'unselected')] })
    const bearer = await jobOf(repo, 1)
    const id = await drove(repo, envId, 1, 0, bearer)
    const outcomes = [
      { key: 'check|fresh', kind: 'check', name: 'fresh', result: 'pass', source: 'ran' },
      { key: 'check|ledger', kind: 'check', name: 'ledger', result: 'fail', source: 'ran' },
      { key: 'check|old', kind: 'check', name: 'old', result: 'pass', source: null },
      { key: 'check|theme', kind: 'check', name: 'theme', result: 'pass', source: 'reused' },
    ]
    await run(repo, { minute: 1, envId, only: 'finished', token: bearer, state: 'incomplete',
      checks: outcomes.map(({ source, ...check }) => ({ ...check,
        reason: source === 'ran' ? 'Ran this time' : source === 'reused' ? 'Reused a saved result' : 'private output',
      })) })
    const saved = await changes({ runId: id })
    assert.deepEqual(saved.results.sort((a: Sent, b: Sent) => a.key.localeCompare(b.key)), outcomes)
    const reloaded = await changes({ runId: id })
    assert.deepEqual(reloaded.results.sort((a: Sent, b: Sent) => a.key.localeCompare(b.key)), outcomes)
    assert.deepEqual(saved.problems.map((p: Sent) => p.name), ['ledger'])
    assert.ok(!JSON.stringify(saved).includes('private output'))
    const page = await checks(repo)
    assert.equal(page.checks.find((c: Sent) => c.name === 'unselected').absent, false)
  })

  it('the row of the workflows a run drove leads to the run', async () => {
    const repo = repository('linked')
    const envId = `env-linked-${randomUUID().slice(0, 8)}`
    await run(repo, { minute: 1, envId, checks: [workflow('pass')] })
    await run(repo, { minute: 2, envId, checks: [workflow('fail')] })
    for (const minute of [1, 2]) await drove(repo, envId, minute, 10, await jobOf(repo, minute))
    const listed = await h.admin<{ id: string }[]>`
      SELECT r.id FROM runs r JOIN environments e ON e.id = r.environment_id
      WHERE e.env_id = ${envId} ORDER BY r.started_at`
    // Both, because the environment is the same one and only the time differs.
    assert.equal((await changes({ runId: listed[0]!.id })).run.commit, 'c1')
    const second = await changes({ runId: listed[1]!.id })
    assert.equal(second.run.commit, 'c2')
    assert.deepEqual(second.problems.map((p: any) => p.relation), ['new'])
    // And back, which is what the strip links to.
    assert.deepEqual((await checks(repo)).runs.map((r: any) => r.listed), [listed[1]!.id, listed[0]!.id])
  })

  it('a run that another job began in the same environment is not the evidence of a check', async () => {
    const repo = repository('evidence')
    const envId = `env-evidence-${randomUUID().slice(0, 8)}`
    await run(repo, { minute: 1, envId, checks: [workflow('fail')] })
    // All of them began before the run's own, so the first in time is a wrong one.
    const foreign = {
      'another job of the repository': await drove(repo, envId, 1, 1, await jobOf(repo, 77)),
      'a job of another repository': await drove(repo, envId, 1, 2, await jobToken(org, 'checkhist/elsewhere', 'push', 'refs/heads/main', 78)),
      'a token somebody pasted': await drove(repo, envId, 1, 3, token),
      'a run from before anybody was named': await drove(repo, envId, 1, 4, await jobOf(repo, 1)),
    }
    await h.admin`UPDATE runs SET began_by = NULL WHERE id = ${foreign['a run from before anybody was named']}`
    const listed = async () => (await checks(repo)).runs.map((r: any) => r.listed)
    assert.deepEqual(await listed(), [null], 'nothing is offered while its own run is missing')
    for (const [who, id] of Object.entries(foreign)) {
      assert.equal(await changes({ runId: id }), null, who)
    }

    const own = await drove(repo, envId, 1, 10, await jobOf(repo, 1))
    assert.deepEqual(await listed(), [own])
    assert.equal((await changes({ runId: own })).run.commit, 'c1')
  })

  // A token somebody pasted can name any pull request, commit and environment.
  for (const [order, signedAt, forgedAt] of [['before', 2, 3], ['after', 3, 2]] as const) {
    it(`ORDER the signed run of a pull request ${order} one that only says so: the signed one is shown`, async () => {
      const repo = repository(`signed-${order}`)
      await run(repo, { minute: 1, checks: [workflow('pass')] })
      const pull = { branch: 'feature', pr: 60 + signedAt, base: 'main', commit: 'same' }
      const says = [
        () => run(repo, { ...pull, minute: signedAt, checks: [workflow('fail')] }),
        () => run(repo, { ...pull, minute: forgedAt, trigger: 'local', checks: [workflow('pass')] }),
      ]
      for (const send of order === 'before' ? says : says.reverse()) await send()
      await reported(repo, pull.pr, 'same')
      const of = await changes({ pr: pull.pr, commit: 'same', environment: `pr-${pull.pr}` })
      assert.equal(of.run.trigger, 'pull_request')
      assert.equal(of.run.ofPullRequest, true)
      assert.deepEqual(of.problems.map((p: any) => [p.key, p.relation]), [['workflow|sign-up', 'new']])
    })
  }

  it('a signed run that checked out something else does not stand for the pull request', async () => {
    const repo = repository('signed-elsewhere')
    const pull = { branch: 'feature', pr: 71, base: 'main', commit: 'same' }
    await run(repo, { ...pull, minute: 1, checks: [workflow('fail')] })
    await run(repo, { ...pull, minute: 2, checkedOut: 'other', checks: [workflow('pass')] })
    await reported(repo, 71, 'same')
    assert.equal((await changes({ pr: 71, commit: 'same', environment: 'pr-71' })).problems.length, 1)
  })

  it('ORDER the end names another commit than the start: the run keeps the first one it named', async () => {
    const repo = repository('renamed')
    const pull = { branch: 'feature', pr: 75, base: 'main', minute: 1, checks: [workflow('fail')] }
    const job = await jobToken(org, repo, 'pull_request', 'refs/pull/75/merge', 75)
    await run(repo, { ...pull, token: job, only: 'started', commit: 'A' })
    await run(repo, { ...pull, token: job, only: 'finished', commit: 'B' })
    const rows = await h.admin`
      SELECT c.commit_sha, c.state FROM check_runs c JOIN repositories r ON r.id = c.repository_id WHERE r.full_name = ${repo}`
    assert.deepEqual(rows.map((r) => [r.commit_sha, r.state]), [['A', 'complete']])
  })

  it('ORDER the start names no commit and the end does: the run has it', async () => {
    const repo = repository('named-late')
    const job = await jobToken(org, repo, 'pull_request', 'refs/pull/76/merge', 76)
    const pull = { branch: 'feature', pr: 76, base: 'main', minute: 1, token: job }
    await run(repo, { ...pull, only: 'started', commit: '' })
    await run(repo, { ...pull, only: 'finished', commit: 'B' })
    const rows = await h.admin`
      SELECT c.commit_sha FROM check_runs c JOIN repositories r ON r.id = c.repository_id WHERE r.full_name = ${repo}`
    assert.deepEqual(rows.map((r) => r.commit_sha), ['B'])
  })

  it('a signed run of another commit, shown because there is no other, is not called confirmed', async () => {
    const repo = repository('only-elsewhere')
    await run(repo, { branch: 'feature', pr: 74, base: 'main', commit: 'same', minute: 1, checkedOut: 'other', checks: [workflow('fail')] })
    await reported(repo, 74, 'same')
    assert.equal((await changes({ pr: 74, commit: 'same', environment: 'pr-74' })).run.ofPullRequest, false)
  })

  it('without a signature the newest run is shown, for a repository that reports with a token', async () => {
    const repo = repository('unsigned')
    const pull = { branch: 'feature', pr: 72, commit: 'same', trigger: 'local' }
    await run(repo, { ...pull, minute: 1, checks: [workflow('fail')] })
    await run(repo, { ...pull, minute: 2, checks: [workflow('pass')] })
    await reported(repo, 72, 'same')
    const of = await changes({ pr: 72, commit: 'same', environment: 'pr-72' })
    assert.equal(of.problems.length, 0)
    assert.equal(of.run.ofPullRequest, false, 'the page says that GitHub did not confirm it')
  })

  it('a copy of the repository with the same number and commit is another one', async () => {
    const [mine, copy] = [repository('mine'), repository('copy')]
    const pull = { branch: 'feature', pr: 73, commit: 'same' }
    await run(mine, { ...pull, minute: 1, checks: [workflow('fail')] })
    await run(copy, { ...pull, minute: 2, checks: [workflow('pass')] })
    await reported(copy, 73, 'same', '2026-01-01T00:00:00Z')
    await reported(mine, 73, 'same', '2026-01-02T00:00:00Z')
    assert.equal((await changes({ pr: 73, commit: 'same', environment: 'pr-73' })).problems.length, 1)
  })

  it('a run nobody recorded is null, which is not a run that changed nothing', async () => {
    assert.equal(await changes({ runId: randomUUID() }), null)
    assert.equal(await changes({ pr: 987654, commit: 'c1', environment: 'pr-987654' }), null)
  })

  it("one organization never sees another's history, by name, by run or by token", async () => {
    const repo = repository('private')
    await run(repo, { minute: 1, pr: 4321, commit: 'secret-commit', checks: [workflow('fail', 'secret-workflow')] })
    await reported(repo, 4321, 'secret-commit')
    assert.equal((await changes({ pr: 4321, commit: 'secret-commit', environment: 'pr-4321' })).problems.length, 1, 'the control')
    const mine = await checks(repo)
    assert.equal(mine.checks.length, 1, 'the control: the organization it belongs to sees it')
    const id = mine.runs[0].id

    const theirs = await checks(repo, undefined, stranger)
    assert.equal(theirs.repository, null)
    assert.ok(!JSON.stringify(theirs).includes('secret'))
    assert.ok(!theirs.repositories.includes(repo))
    assert.equal(await changes({ runId: id }, stranger), null)
    assert.equal(await changes({ pr: 4321, commit: 'secret-commit', environment: 'pr-4321' }, stranger), null)

    // The same repository name in the other organization is another repository.
    await run(repo, { minute: 2, as: other, checks: [workflow('pass')] })
    const asked = await compare({ repository: repo, branch: 'feature', checks: [workflow('fail', 'secret-workflow')] }, otherToken)
    assert.equal(asked.body.base.commit, 'c2')
    assert.deepEqual(asked.body.relations, { 'workflow|secret-workflow': 'unknown' })
    assert.equal((await checks(repo)).runs.length, 1)

    assert.equal((await compare({ repository: repo, branch: 'x' }, 'aft_not_a_real_token_at_all')).status, 401)
  })
})
