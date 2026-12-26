// Which runs count as main, for every way of holding a token and everything
// that can start a run.
//
// The sender lies in every cell: it says that a push to main started it. The
// tokens are fetched the way an engine fetches them, from both places that trade
// an identity, because one of the two kept nothing of what GitHub had signed and
// believed the sender instead.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, createSign, generateKeyPairSync, randomUUID } from 'node:crypto'
import { FakeRepositoryApi } from '../src/github/fakeapi.ts'
import { ACTIONS_ISSUER, CALLBACK_AUDIENCE } from '../src/github/oidc.ts'
import { available, dropOrg, seedOrg, startApi, type ApiHarness, type Org } from './harness.ts'

const hasDatabase = await available()
const key = generateKeyPairSync('rsa', { modulusLength: 2048 })
const KID = 'trigger-key'
const SHA = 'e'.repeat(40)
const part = (v: unknown) => Buffer.from(JSON.stringify(v)).toString('base64url')

/** event and ref, as GitHub documents them for each event. */
const JOBS: Record<string, [event: string, ref: string]> = {
  'push to main': ['push', 'refs/heads/main'],
  'schedule': ['schedule', 'refs/heads/main'],
  'by hand on main': ['workflow_dispatch', 'refs/heads/main'],
  'push to another branch': ['push', 'refs/heads/other'],
  'push of a tag called main': ['push', 'refs/tags/main'],
  'pull request 5': ['pull_request', 'refs/pull/5/merge'],
  'pull request 6': ['pull_request', 'refs/pull/6/merge'],
  'pull_request_target': ['pull_request_target', 'refs/heads/main'],
  'issue_comment': ['issue_comment', 'refs/heads/main'],
  'workflow_run': ['workflow_run', 'refs/heads/main'],
  'merge queue': ['merge_group', 'refs/heads/gh-readonly-queue/main/pr-5-0123'],
}

// The table. main: counts as main. pr: counts as pull request 5, which is what
// the sender says it is. A dot is neither.
const TABLE: Record<string, [identity: string, noIdentity: string]> = {
  //                             GitHub signed    nobody signed
  'push to main':              ['main',          '.'],
  'schedule':                  ['main',          '.'],
  'by hand on main':           ['main',          '.'],
  'push to another branch':    ['.',             '.'],
  'push of a tag called main': ['.',             '.'],
  'pull request 5':            ['pr',            '.'],
  'pull request 6':            ['.',             '.'],
  'pull_request_target':       ['.',             '.'],
  'issue_comment':             ['.',             '.'],
  'workflow_run':              ['.',             '.'],
  'merge queue':               ['.',             '.'],
}

describe('which runs count as main', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let n = 0

  before(async () => {
    h = await startApi({
      githubWebhookSecret: 'trigger-secret', githubApi: new FakeRepositoryApi(),
      actionsJwks: () => JSON.stringify({ keys: [{ ...key.publicKey.export({ format: 'jwk' }), kid: KID, use: 'sig', alg: 'RS256' }] }),
    })
    org = await seedOrg(h.admin, 'trigger')
    await h.admin`
      INSERT INTO repositories (org_id, full_name) VALUES (${org.orgId}, ${org.repository}) ON CONFLICT DO NOTHING`
    await h.admin`
      INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
      VALUES (${org.orgId}, ${930_000_000 + Math.floor(Math.random() * 60_000_000)}, ${org.slug}, 'Organization')`
  })
  after(async () => {
    await dropOrg(h.admin, org.orgId)
    await h.close()
  })

  /** `run` and `attempt` are the job's, and a new job each time without them. */
  function identity(job: string, as: { run?: number; attempt?: number; repositoryId?: string } = {}): string {
    const [event_name, ref] = JOBS[job]!
    const seconds = Math.floor(h.clock.now().getTime() / 1000)
    const body = `${part({ alg: 'RS256', typ: 'JWT', kid: KID })}.${part({
      iss: ACTIONS_ISSUER, aud: CALLBACK_AUDIENCE, iat: seconds - 10, exp: seconds + 600,
      repository: org.repository, repository_id: as.repositoryId ?? '4711', repository_owner: org.slug,
      run_id: String(as.run ?? ++n), run_attempt: String(as.attempt ?? 1),
      ref, event_name, sha: SHA, job_workflow_ref: `${org.repository}/.github/workflows/a.yml@refs/heads/main`,
    })}`
    return `${body}.${createSign('RSA-SHA256').update(body).sign(key.privateKey).toString('base64url')}`
  }

  async function row(columns: { kind: string; workflow?: unknown; user?: string }): Promise<string> {
    const token = `aft_${randomUUID().replace(/-/g, '')}`
    await h.admin`
      INSERT INTO engine_tokens (org_id, name, token_hash, prefix, kind, user_id, expires_at, workflow)
      VALUES (${org.orgId}, 'x', ${createHash('sha256').update(token).digest()}, 'aft_x', ${columns.kind}, ${columns.user ?? null},
              ${new Date(h.clock.now().getTime() + 3_600_000).toISOString()},
              ${columns.workflow === undefined ? null : h.admin.json(columns.workflow as any)})`
    return token
  }

  async function trade(path: string, init: RequestInit): Promise<string> {
    // Both places count how often one repository asks.
    h.clock.advance(60_000)
    const res = await h.fetch(path, { method: 'POST', ...init })
    const body = (await res.json()) as { token?: string }
    assert.equal(res.status, 200, JSON.stringify(body))
    return body.token!
  }

  const WAYS: Record<string, { signed: boolean; get: (job: string) => Promise<string> }> = {
    'identity at /v1/engine/token': { signed: true, get: (job) =>
      trade('/v1/engine/token', { headers: { authorization: `Bearer ${identity(job)}` }, body: '{}' }) },
    'identity at /v1/auth/github-oidc': { signed: true, get: (job) =>
      trade('/v1/auth/github-oidc', { headers: { 'content-type': 'application/json' }, body: JSON.stringify({ token: identity(job) }) }) },
    'a pasted control plane token': { signed: false, get: () => row({ kind: 'engine' }) },
    'af login': { signed: false, get: async () => {
      const [user] = await h.admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${Math.floor(Math.random() * 1e12)}, ${`t-${randomUUID()}`}, ${`${randomUUID()}@example.test`}, 'x') RETURNING id`
      await h.admin`INSERT INTO members (org_id, user_id, role, source) VALUES (${org.orgId}, ${user!.id}, 'member', 'manual')`
      return row({ kind: 'cli', user: user!.id })
    } },
    'an identity whose token kept only a part of it': { signed: false, get: () =>
      row({ kind: 'engine', workflow: { repository: org.repository, event: 'push', ref: 'refs/heads/main' } }) },
    'an identity whose token does not say which job it was': { signed: false, get: () =>
      row({ kind: 'engine', workflow: { repository: org.repository, event: 'push', ref: 'refs/heads/main', sha: SHA } }) },
  }

  async function send(token: string, over: Record<string, unknown> = {}) {
    const at = h.clock.now().toISOString()
    const runId = `r${++n}`
    const outcomes: any[] = []
    for (const type of ['checks.started', 'checks.finished']) {
      const res = await h.fetch('/v1/events', {
        method: 'POST', headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({ events: [{ id: randomUUID(), type, occurredAt: at, payload: {
          repository: org.repository, branch: 'main', pull_request: 5, run_id: runId, started_at: at, commit: SHA,
          state: 'complete', checks: [], looked: [], trigger: 'push', of_branch: true, of_pull_request: true, checked_out: SHA, ...over,
        } }] }),
      })
      outcomes.push(...((await res.json()) as any).outcomes)
    }
    const rows = await h.admin<{ trigger: string; of_branch: boolean; of_pull_request: boolean }[]>`
      SELECT trigger, of_branch, of_pull_request FROM check_runs WHERE org_id = ${org.orgId} ORDER BY created_at DESC, id LIMIT 1`
    return { outcomes, row: rows[0] }
  }

  for (const [way, { signed, get }] of Object.entries(WAYS)) {
    it(`${way}`, async () => {
      const got: Record<string, string> = {}
      const want: Record<string, string> = {}
      for (const job of Object.keys(JOBS)) {
        await h.admin`DELETE FROM check_runs WHERE org_id = ${org.orgId}`
        const { outcomes, row: r } = await send(await get(job))
        assert.deepEqual(outcomes.map((o) => o.status), ['accepted', 'accepted'], JSON.stringify(outcomes))
        got[job] = r!.of_branch && r!.of_pull_request ? 'both' : r!.of_branch ? 'main' : r!.of_pull_request ? 'pr' : '.'
        want[job] = TABLE[job]![signed ? 0 : 1]
        if (signed) assert.equal(r!.trigger, JOBS[job]![0], 'the reader is told what GitHub signed, not what was said')
      }
      assert.deepEqual(got, want)
    })
  }

  it('the checks of another repository are refused, and nothing of them is kept', async () => {
    for (const way of ['identity at /v1/engine/token', 'identity at /v1/auth/github-oidc']) {
      await h.admin`DELETE FROM check_runs WHERE org_id = ${org.orgId}`
      const token = await WAYS[way]!.get('push to main')
      const { outcomes, row: r } = await send(token, { repository: `${org.slug}/other` })
      assert.deepEqual(outcomes.map((o) => o.status), ['rejected', 'rejected'])
      assert.match(outcomes[0].reason, /other, and the token was given to a job in/)
      assert.equal(r, undefined)
      const [kept] = await h.admin<{ n: number }[]>`
        SELECT count(*)::int AS n FROM events WHERE org_id = ${org.orgId} AND payload->>'repository' = ${`${org.slug}/other`}`
      assert.equal(kept!.n, 0)
      assert.equal((await send(token, { repository: org.repository.toUpperCase() })).outcomes[0].status, 'accepted',
        'GitHub does not tell capitals apart')
    }
  })

  // Every token of the organization can send events. The run is main's, begun by
  // attempt 1 of job run 100, and each of these then says how it ended.
  describe('only the job that began a run can go on with it', () => {
    const engineToken = (job: string, as: Parameters<typeof identity>[1]) =>
      trade('/v1/engine/token', { headers: { authorization: `Bearer ${identity(job, as)}` }, body: '{}' })
    const otherRoute = (job: string, as: Parameters<typeof identity>[1]) =>
      trade('/v1/auth/github-oidc', { headers: { 'content-type': 'application/json' }, body: JSON.stringify({ token: identity(job, as) }) })
    const begin = () => engineToken('push to main', { run: 100 })

    const SENDERS: Record<string, { own: boolean; get: (first: string) => Promise<string> }> = {
      'the same token': { own: true, get: async (first) => first },
      'the same job with another token, hours later': { own: true, get: () => {
        h.clock.advance(5 * 3_600_000)
        return otherRoute('push to main', { run: 100 })
      } },
      'a job of another branch': { own: false, get: () => engineToken('push to another branch', { run: 101 }) },
      'another job of main': { own: false, get: () => engineToken('push to main', { run: 102 }) },
      'the job run again': { own: false, get: () => engineToken('push to main', { run: 100, attempt: 2 }) },
      'a job with the same numbers in another repository': { own: false, get: () =>
        engineToken('push to main', { run: 100, repositoryId: '4712' }) },
      'a pasted token': { own: false, get: () => row({ kind: 'engine' }) },
    }

    async function post(token: string, type: string, payload: Record<string, unknown>, sequence = 1, envId?: string) {
      const at = h.clock.now().toISOString()
      const warned: unknown[][] = []
      const warn = console.warn
      console.warn = (...args) => { warned.push(args) }
      try {
        const res = await h.fetch('/v1/events', {
          method: 'POST', headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
          body: JSON.stringify({ events: [{ id: randomUUID(), type, occurredAt: at, sequence, ...(envId ? { envId } : {}),
            payload: { repository: org.repository, branch: 'main', ...payload } }] }),
        })
        const [outcome] = ((await res.json()) as any).outcomes
        assert.equal(outcome.status, 'accepted', JSON.stringify(outcome))
        return { note: outcome.note as string | undefined, warned }
      } finally {
        console.warn = warn
      }
    }

    /** Refused means told to the sender and written to the log, once each. */
    function answered(own: boolean, { note, warned }: Awaited<ReturnType<typeof post>>) {
      const said = warned.filter(([m]) => m === 'a report on a run that somebody else began was not applied')
      if (own) return assert.deepEqual([note, said.length], [undefined, 0])
      assert.match(note ?? '', /another job began this run/)
      assert.equal(said.length, 1)
      assert.ok(!JSON.stringify(said).includes('aft_'), 'a token is in the log')
    }

    const started = (token: string, runId: string, envId?: string) =>
      post(token, 'checks.started', { run_id: runId, commit: SHA, checked_out: SHA }, 1, envId)
    const finished = (token: string, runId: string, result: string) => post(token, 'checks.finished', {
      run_id: runId, commit: SHA, checked_out: SHA, state: 'complete', looked: [],
      checks: [{ key: 'workflow|pay', kind: 'workflow', name: 'pay', result }],
    })
    async function kept() {
      const rows = await h.admin<any[]>`
        SELECT c.state, c.of_branch, c.other_commit, c.finished_at,
               ARRAY(SELECT r.result FROM check_results r WHERE r.check_run_id = c.id) AS results
        FROM check_runs c WHERE c.org_id = ${org.orgId} ORDER BY c.created_at`
      return rows.map((r) => [r.state, r.of_branch, ...r.results])
    }
    const clear = () => h.admin`DELETE FROM check_runs WHERE org_id = ${org.orgId}`

    for (const [who, { own, get }] of Object.entries(SENDERS)) {
      it(`the checks: ${who} ${own ? 'ends it' : 'changes nothing'}`, async () => {
        await clear()
        const first = await begin()
        const run = `w${++n}`
        answered(true, await started(first, run))
        answered(own, await finished(await get(first), run, 'pass'))
        assert.deepEqual(await kept(), own ? [['complete', true, 'pass']] : [['running', true]])
        if (own) return
        answered(true, await finished(await otherRoute('push to main', { run: 100 }), run, 'fail'))
        assert.deepEqual(await kept(), [['complete', true, 'fail']], 'its own job could not end it any more')
      })

      it(`the checks, already ended: ${who} changes nothing`, async () => {
        await clear()
        const first = await begin()
        const run = `w${++n}`
        await finished(first, run, 'fail')
        const second = await get(first)
        answered(own, await finished(second, run, 'pass'))
        answered(own, await started(second, run))
        assert.deepEqual(await kept(), [['complete', true, 'fail']])
      })

      it(`the workflows and their verdicts: ${who} ${own ? 'goes on with them' : 'changes nothing'}`, async () => {
        const envId = `env-writer-${randomUUID().slice(0, 8)}`
        const read = async () => {
          const [r] = await h.admin<any[]>`
            SELECT r.state::text AS state, r.kind, r.last_sequence::int AS seq,
                   ARRAY(SELECT v.workflow || ' ' || v.value::text FROM verdicts v WHERE v.run_id = r.id ORDER BY 1) AS verdicts
            FROM runs r JOIN environments e ON e.id = r.environment_id WHERE e.env_id = ${envId}`
          return r
        }
        const first = await begin()
        const at = { run_id: 'agents', kind: 'workflows' }
        answered(true, await post(first, 'run.started', at, 1, envId))
        answered(true, await post(first, 'verdict.recorded', { ...at, workflow: 'pay', value: 'fail' }, 2, envId))
        const second = await get(first)
        answered(own, await post(second, 'verdict.recorded', { ...at, workflow: 'pay', value: 'pass' }, 3, envId))
        answered(own, await post(second, 'verdict.recorded', { ...at, workflow: 'extra', value: 'pass' }, 4, envId))
        answered(own, await post(second, 'run.finished', { ...at, state: 'complete' }, 5, envId))
        assert.deepEqual({ ...(await read()) }, own
          ? { state: 'complete', kind: 'workflows', seq: 5, verdicts: ['extra pass', 'pay pass'] }
          : { state: 'running', kind: 'workflows', seq: 1, verdicts: ['pay fail'] })
        answered(true, await post(first, 'run.finished', { ...at, state: 'failed' }, 6, envId))
        // The last verdict of a run can arrive after its end.
        answered(true, await post(first, 'verdict.recorded', { ...at, workflow: 'pay', value: 'fail' }, 7, envId))
        assert.equal((await read()).state, 'failed')
        assert.ok((await read()).verdicts.includes('pay fail'))
      })
    }

    it('whoever comes first has it: a run another branch began never becomes one of main', async () => {
      await clear()
      const other = await engineToken('push to another branch', { run: 101 })
      await finished(other, 'taken', 'pass')
      const main = await begin()
      answered(false, await started(main, 'taken'))
      answered(false, await finished(main, 'taken', 'fail'))
      assert.deepEqual(await kept(), [['complete', false, 'pass']])
    })

    it('both at once: what the other one says is never an answer of main', async () => {
      const [main, other] = [await begin(), await engineToken('push to another branch', { run: 101 })]
      for (let i = 0; i < 8; i++) {
        await clear()
        await Promise.all([started(main, `race${i}`), finished(other, `race${i}`, 'pass')])
        const [r, ...more] = await kept()
        assert.deepEqual(more, [])
        assert.ok(r!.join() === 'running,true' || r!.join() === 'complete,false,pass', r!.join())
      }
    })

    it('a job that is run again makes a run of its own, and the first one stays as it was', async () => {
      await clear()
      await finished(await begin(), 'attempt-1', 'fail')
      const again = await engineToken('push to main', { run: 100, attempt: 2 })
      answered(true, await started(again, 'attempt-2'))
      answered(true, await finished(again, 'attempt-2', 'pass'))
      assert.deepEqual((await kept()).sort(), [['complete', true, 'fail'], ['complete', true, 'pass']])
    })

    it('a pasted token goes on with its own run, and another pasted one does not', async () => {
      await clear()
      const [mine, another] = [await row({ kind: 'engine' }), await row({ kind: 'engine' })]
      await started(mine, 'pasted')
      answered(false, await finished(another, 'pasted', 'pass'))
      answered(true, await finished(mine, 'pasted', 'fail'))
      assert.deepEqual(await kept(), [['complete', false, 'fail']])
    })

    it('a run from before anybody was named goes to the first one to go on with it, while it runs', async () => {
      const [first, second] = [await begin(), await engineToken('push to another branch', { run: 101 })]
      for (const [state, own] of [['running', true], ['complete', false]] as const) {
        const envId = `env-before-${randomUUID().slice(0, 8)}`
        await post(first, 'run.started', { run_id: 'old' }, 1, envId)
        await h.admin`
          UPDATE runs SET began_by = NULL, state = ${state}::run_state
          WHERE environment_id = (SELECT id FROM environments WHERE env_id = ${envId})`
        answered(own, await post(first, 'verdict.recorded', { run_id: 'old', workflow: 'pay', value: 'pass' }, 2, envId))
        answered(false, await post(second, 'run.finished', { run_id: 'old', state: 'failed' }, 3, envId))
      }
    })

    it('an environment somebody else made does not take a run of main out of main, or put one in', async () => {
      const other = { 'a pasted token': await row({ kind: 'engine' }),
        'a job of another branch': await engineToken('push to another branch', { run: 101 }) }
      for (const [who, maker] of Object.entries(other)) {
        for (const [order, first] of [['before the run', true], ['after it began', false]] as const) {
          await clear()
          const envId = `env-made-${randomUUID().slice(0, 8)}`
          const make = (branch: string, id = envId) => post(maker, 'environment.ready', { branch }, 1, id)
          const main = await begin()
          if (first) await make('other')
          await started(main, 'made', envId)
          if (!first) await make('other')
          await finished(main, 'made', 'fail')
          assert.deepEqual(await kept(), [['complete', true, 'fail']], `${who}, ${order}`)
        }
        // And the row says main, for a job that is not.
        await clear()
        const envId = `env-made-${randomUUID().slice(0, 8)}`
        await post(maker, 'environment.ready', { branch: 'main' }, 1, envId)
        await started(other['a job of another branch'], 'made', envId)
        assert.deepEqual(await kept(), [['running', false]], who)
      }
    })

    // The files of a run are shown as its evidence, and the first of a kind stands.
    describe('its files', () => {
      before(() => h.admin`UPDATE organizations SET artifact_uploads_enabled = true WHERE id = ${org.orgId}`)

      const file = Buffer.concat([Buffer.from([0x1a, 0x45, 0xdf, 0xa3]), Buffer.from('a recording')])
      async function upload(token: string, envId: string, meanwhile?: () => Promise<unknown>) {
        // Nothing is read ahead, so `meanwhile` happens when the route asks for the
        // body, which is after it looked at the run for the first time.
        const body = new ReadableStream({ async pull(c) { await meanwhile?.(); c.enqueue(new Uint8Array(file)); c.close() } },
          { highWaterMark: 0 })
        const res = await h.fetch(`/v1/environments/${envId}/runs/agents/artifacts`, {
          method: 'POST', body, duplex: 'half',
          headers: { authorization: `Bearer ${token}`, 'content-length': String(file.length), 'content-type': 'video/webm',
            'x-artifact-kind': 'video', 'x-artifact-workflow': 'pay',
            'x-artifact-sha256': createHash('sha256').update(file).digest('hex') },
        } as RequestInit)
        return [res.status, ((await res.json()) as any).code]
      }
      const files = async (envId: string) => (await h.admin`
        SELECT a.id FROM artifacts a JOIN runs r ON r.id = a.run_id JOIN environments e ON e.id = r.environment_id
        WHERE e.env_id = ${envId}`).length
      const nobody = (envId: string, state: string) => h.admin`
        UPDATE runs SET began_by = NULL, state = ${state}::run_state
        WHERE environment_id = (SELECT id FROM environments WHERE env_id = ${envId})`

      for (const [who, { own, get }] of Object.entries(SENDERS)) {
        it(`${who} ${own ? 'adds one' : 'adds none, before and after the run has one'}`, async () => {
          const envId = `env-files-${randomUUID().slice(0, 8)}`
          const first = await begin()
          await post(first, 'run.started', { run_id: 'agents' }, 1, envId)
          await post(first, 'run.finished', { run_id: 'agents', state: 'complete' }, 2, envId)
          const second = await get(first)
          assert.deepEqual(await upload(second, envId), own ? [201, undefined] : [403, 'not_its_run'])
          assert.equal(await files(envId), own ? 1 : 0)
          if (own) return
          assert.deepEqual(await upload(await otherRoute('push to main', { run: 100 }), envId), [201, undefined])
          assert.deepEqual(await upload(second, envId), [403, 'not_its_run'])
          assert.equal(await files(envId), 1)
        })
      }

      it('a run that names nobody takes a file only while it runs, and then belongs to whoever sent it', async () => {
        const [first, second] = [await begin(), await engineToken('push to another branch', { run: 101 })]
        for (const [state, want] of [['running', [201, undefined]], ['complete', [403, 'not_its_run']]] as const) {
          const envId = `env-files-${randomUUID().slice(0, 8)}`
          await post(first, 'run.started', { run_id: 'agents' }, 1, envId)
          await nobody(envId, state)
          assert.deepEqual(await upload(first, envId), want)
          if (state === 'running') answered(false, await post(second, 'run.finished', { run_id: 'agents', state: 'failed' }, 3, envId))
        }
      })

      it('a run that somebody takes while the file is arriving does not get the file', async () => {
        const [first, second] = [await begin(), await engineToken('push to another branch', { run: 101 })]
        const envId = `env-files-${randomUUID().slice(0, 8)}`
        await post(first, 'run.started', { run_id: 'agents' }, 1, envId)
        await nobody(envId, 'running')
        let asked = 0
        const got = await upload(second, envId, () => {
          asked++
          return post(first, 'run.finished', { run_id: 'agents', state: 'complete' }, 2, envId)
        })
        assert.equal(asked, 1, 'the file was never asked for, so nothing happened meanwhile')
        assert.deepEqual(got, [403, 'not_its_run'])
        assert.equal(await files(envId), 0)
      })
    })
  })

  it('a job asks about the checks of its own repository, and of no other', async () => {
    const twin = `${org.slug}/private-twin`
    const theirs = await row({ kind: 'engine', workflow: { repository: twin, repositoryId: '4712', event: 'push',
      ref: 'refs/heads/main', sha: SHA, runId: 1, runAttempt: 1 } })
    const check = { key: 'workflow|pay', kind: 'workflow', name: 'pay', result: 'fail' }
    assert.equal((await send(theirs, { repository: twin, commit: SHA, checks: [check] })).outcomes[1].status, 'accepted')
    const ask = async (token: string, repository: string) => {
      const res = await h.fetch('/v1/checks/compare', {
        method: 'POST', headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({ repository, branch: 'pr', state: 'complete', checks: [check] }),
      })
      return { status: res.status, body: (await res.json()) as any }
    }
    h.clock.advance(60_000)
    const own = await ask(theirs, twin.toUpperCase())
    assert.equal(own.status, 200, 'GitHub does not tell capitals apart')
    const control = await ask(theirs, twin)
    assert.deepEqual(control.body.relations, { 'workflow|pay': 'known' }, 'the control: there is a history to read')
    for (const way of ['identity at /v1/engine/token', 'identity at /v1/auth/github-oidc']) {
      const { status, body } = await ask(await WAYS[way]!.get('push to main'), twin)
      assert.equal(status, 403, way)
      assert.deepEqual(Object.keys(body), ['error'])
    }
    // A token nobody signed for belongs to the organization, and asks as it.
    assert.equal((await ask(await row({ kind: 'engine' }), twin)).status, 200)
  })
})
