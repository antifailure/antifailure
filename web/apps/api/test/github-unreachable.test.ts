// What a person is told when GitHub cannot be reached, or will not have the App.
//
// Through the real routes, the real client and the real fetch. GitHub is a
// socket on this machine that refuses, hangs up or answers badly, rather than a
// stub that throws, because the defect was about what fetch actually throws: a
// TypeError reading "fetch failed" with the reason two causes down. A stub
// would have thrown whatever its author believed that looked like.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { generateKeyPairSync, randomUUID } from 'node:crypto'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'
import { GitHubUnavailable, RealGitHubClient } from '../src/auth/github.ts'
import { GitHubAppError, InstallationTokens } from '../src/github/app.ts'
import { FakeClock } from '../src/clock.ts'
import type { Clock } from '../src/clock.ts'
import {
  available, startApi, seedOrg, signInAs, callProcedure, errorCode, dropOrg,
  type ApiHarness, type Org, type SignedIn,
} from './harness.ts'

const hasDatabase = await available()

const { privateKey } = generateKeyPairSync('rsa', {
  modulusLength: 2048,
  publicKeyEncoding: { type: 'spki', format: 'pem' },
  privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
})

type Handler = (req: IncomingMessage, res: ServerResponse) => void

/** A real client pointed at one address, minting its own tokens. */
function clientAt(apiBase: string, clock: Clock): RealGitHubClient {
  const tokens = new InstallationTokens(
    { appId: '1', privateKey, webhookSecret: 'test', apiBase },
    clock,
  )
  return new RealGitHubClient({
    clientId: 'test', clientSecret: 'test', redirectUri: 'http://api.test/', apiBase,
    installationTokens: tokens,
  })
}

/** Runs one body against a GitHub made of a real listening socket. */
async function withServer<T>(handler: Handler, run: (base: string) => Promise<T>): Promise<T> {
  const server = createServer((req, res) => {
    // Read to the end before answering, so a test that hangs up on a request
    // is hanging up on one that definitely arrived.
    req.resume()
    req.on('end', () => handler(req, res))
  })
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done))
  try {
    return await run(`http://127.0.0.1:${(server.address() as AddressInfo).port}`)
  } finally {
    server.closeAllConnections()
    await new Promise<void>((done) => server.close(() => done()))
  }
}

/** An address nothing is listening on: a port that was open and is closed. */
async function deadAddress(): Promise<string> {
  return withServer(() => {}, async (base) => base)
}

function answer(res: ServerResponse, status: number, body: unknown, headers = {}): void {
  res.writeHead(status, { 'content-type': 'application/json', ...headers })
  res.end(status === 204 ? undefined : typeof body === 'string' ? body : JSON.stringify(body))
}

/** Hands out a token and passes everything else on. */
function minting(next: Handler): Handler {
  return (req, res) => {
    if (req.url!.endsWith('/access_tokens')) {
      answer(res, 201, { token: 'ghs_test', expires_at: '2099-01-01T00:00:00Z' })
    } else next(req, res)
  }
}

const hangUp: Handler = (req) => void req.socket.destroy()

/** The body GitHub really sends with a refused JWT, which must stay off screen. */
const badKey = {
  message: 'A JSON web token could not be decoded',
  documentation_url: 'https://docs.github.com/rest',
}

/** Collects what is logged while one body runs. */
async function logging<T>(run: () => Promise<T>): Promise<{ value: T; lines: unknown[][] }> {
  const original = console.error
  const lines: unknown[][] = []
  console.error = (...args: unknown[]) => void lines.push(args)
  try {
    return { value: await run(), lines }
  } finally {
    console.error = original
  }
}

/** Every message in an error's cause chain, which is what a log line renders. */
function reasons(err: unknown): string {
  const out: string[] = []
  for (let at = err; at instanceof Error && out.length < 6; at = at.cause) {
    out.push(`${(at as { code?: string }).code ?? ''} ${at.message}`)
  }
  return out.join('\n')
}

describe('the GitHub client against a connection that fails', () => {
  const dispatch = (base: string, signal?: AbortSignal) =>
    clientAt(base, new FakeClock())
      .dispatchWorkflow(9, 'acme/storefront', 'antifailure.yml', 'main', {}, signal)

  it('an aborted request stays an abort, whichever request it interrupts', async () => {
    const silent: Handler = () => {}
    for (const handler of [silent, minting(silent)]) {
      await withServer(handler, async (base) => {
        const stop = new AbortController()
        const reason = new Error('the caller gave up')
        setTimeout(() => stop.abort(reason), 100)
        await assert.rejects(dispatch(base, stop.signal), (err) => err === reason)
      })
    }
  })

  it('an abort half way through a body stays an abort', async () => {
    await withServer((_req, res) => {
      res.writeHead(201, { 'content-type': 'application/json' })
      res.write('{"token":')
    }, async (base) => {
      const stop = new AbortController()
      setTimeout(() => stop.abort(), 150)
      await assert.rejects(dispatch(base, stop.signal), (err: Error) => {
        assert.ok(!(err instanceof GitHubUnavailable), `an abort was reported as: ${err.message}`)
        return err.name === 'AbortError'
      })
    })
  })

  it('a token answer cut off half way is GitHub failing, and starts nothing', async () => {
    await withServer((req, res) => {
      res.writeHead(201, { 'content-type': 'application/json', 'content-length': '500' })
      res.write('{"token":', () => setTimeout(() => req.socket.destroy(), 50))
    }, async (base) => {
      await assert.rejects(dispatch(base), (err) => {
        assert.ok(err instanceof GitHubUnavailable, String(err))
        assert.equal(err.mayHaveActed, false)
        assert.match(err.message, /was not started/)
        return true
      })
    })
  })

  it('a rate limit on the token is GitHub being busy, not a wrong key', async () => {
    const limited: [number, unknown, Record<string, string>][] = [
      [429, {}, {}],
      [403, { message: 'API rate limit exceeded' }, {}],
      [403, {}, { 'x-ratelimit-remaining': '0' }],
      [403, {}, { 'retry-after': '60' }],
      [503, '<html>', {}],
    ]
    for (const [status, body, headers] of limited) {
      await withServer((_req, res) => answer(res, status, body, headers), async (base) => {
        await assert.rejects(dispatch(base), (err) => {
          assert.ok(err instanceof GitHubUnavailable, `${status} ${JSON.stringify(headers)}: ${String(err)}`)
          assert.doesNotMatch(err.message, /AF_GITHUB_APP/)
          return true
        })
      })
    }
    // And a 403 that says none of those things is the App being refused, which
    // is what a suspended installation answers.
    await withServer(
      (_req, res) => answer(res, 403, { message: 'This installation has been suspended' }),
      (base) => assert.rejects(dispatch(base), GitHubAppError),
    )
  })

  it('a dispatch that never connected is known not to have started, token in hand', async () => {
    // With no token cached the first request to fail is the token's, which
    // starts nothing whatever happened to it. An hour of every token's life is
    // spent the other way round, with the dispatch as the first request.
    let arrived = 0
    const client = await withServer(minting((_req, res) => {
      arrived += 1
      answer(res, 204, '')
    }), async (base) => {
      const held = clientAt(base, new FakeClock())
      await held.dispatchWorkflow(9, 'acme/storefront', 'antifailure.yml', 'main', {})
      return held
    })
    // The pooled connection has to have been seen to close, or the next request
    // is written into it, and that one really is an unknown.
    await new Promise((done) => setTimeout(done, 100))
    await assert.rejects(
      client.dispatchWorkflow(9, 'acme/storefront', 'antifailure.yml', 'main', {}),
      (err) => {
        assert.ok(err instanceof GitHubUnavailable, String(err))
        assert.match(reasons(err), /ECONNREFUSED/)
        assert.match(err.message, /was not started/)
        return true
      },
    )
    assert.equal(arrived, 1)
  })

  it('a token refreshed after a 401 and then a dropped retry is still unknown', async () => {
    let asked = 0
    await withServer(minting((req, res) => {
      if (asked++ === 0) answer(res, 401, { message: 'Bad credentials' })
      else hangUp(req, res)
    }), async (base) => {
      await assert.rejects(dispatch(base), (err) =>
        err instanceof GitHubUnavailable && err.mayHaveActed)
    })
    assert.equal(asked, 2, 'the retry on a 401 did not happen exactly once')
  })
})

describe('the routes when GitHub cannot be reached', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let owner: SignedIn

  before(async () => {
    h = await startApi()
    org = await seedOrg(h.admin, 'ghdown')
    owner = await signInAs(h, org, 'owner')
    await h.admin`
      INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
      VALUES (${org.orgId}, ${Math.floor(Math.random() * 1e9)}, ${org.slug}, 'Organization')`
  })

  after(async () => {
    if (org) await dropOrg(h.admin, org.orgId)
    if (h) await h.close()
  })

  /** Points the server's GitHub at an address, with nothing cached. */
  function pointAt(base: string): void {
    const real = clientAt(base, h.clock)
    h.github.dispatchWorkflow = real.dispatchWorkflow.bind(real)
    h.github.dispatchBlocker = real.dispatchBlocker.bind(real)
    h.github.membersOf = real.membersOf.bind(real)
  }

  /** The three buttons that dispatch, called as the console calls them. */
  const buttons = (): [string, Record<string, unknown>, string][] => [
    ['environments.create', { repository: org.repository }, 'environment.requested'],
    ['agents.run', { envId: org.envId }, 'agents.run_requested'],
    ['load.run', { envId: org.envId }, 'load.run_requested'],
  ]

  async function press(procedure: string, input: Record<string, unknown>) {
    const { value, lines } = await logging(() =>
      callProcedure(h, owner, procedure, 'mutation', input))
    const body = value.body as { error?: { message?: string } }
    return { code: errorCode(value.body), said: body.error?.message ?? '', body: value.body, lines }
  }

  /** The cause reached the log, beside the id that finds it. */
  function logged(lines: unknown[][], reason: RegExp): void {
    const line = lines.find((l) => l[0] === 'a GitHub call failed')
    assert.ok(line, `nothing was logged: ${JSON.stringify(lines)}`)
    assert.match((line[1] as { requestId: string }).requestId, /^[0-9a-f-]{20,}$/)
    assert.match(reasons(line[2]), reason)
  }

  async function recorded(action: string): Promise<number> {
    const [row] = await h.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM audit_entries WHERE org_id = ${org.orgId} AND action = ${action}`
    return row!.n
  }

  it('nothing listening: says nothing was started, and the next press works', async () => {
    for (const [procedure, input, action] of buttons()) {
      pointAt(await deadAddress())
      const down = await press(procedure, input)
      assert.equal(down.code, 'BAD_GATEWAY', `${procedure}: ${JSON.stringify(down.body)}`)
      assert.match(down.said, /GitHub did not answer, so antifailure\.yml was not started/)
      assert.match(down.said, /Try again/)
      assert.doesNotMatch(down.said, /fetch failed|ECONNREFUSED|127\.0\.0\.1/)
      logged(down.lines, /ECONNREFUSED/)
      assert.equal(await recorded(action), 0, `${procedure} recorded a request it never made`)

      await withServer(minting((_req, res) => answer(res, 204, '')), async (base) => {
        pointAt(base)
        const up = await press(procedure, input)
        assert.equal(up.code, null, `${procedure}: ${JSON.stringify(up.body)}`)
      })
      assert.equal(await recorded(action), 1)
    }
  })

  it('a dispatch that arrived and lost its answer is not called a failure to start', async () => {
    const lost: [string, Handler][] = [
      ['a dropped connection', hangUp],
      ['a gateway error', (_req, res) => answer(res, 502, '<html>bad gateway</html>')],
    ]
    for (const [what, handler] of lost) {
      for (const [procedure, input] of buttons()) {
        let arrived = 0
        await withServer(minting((req, res) => {
          if (req.url!.endsWith('/dispatches')) arrived += 1
          handler(req, res)
        }), async (base) => {
          pointAt(base)
          const got = await press(procedure, input)
          assert.equal(got.code, 'BAD_GATEWAY', `${what}, ${procedure}: ${JSON.stringify(got.body)}`)
          assert.match(got.said, /not known whether antifailure\.yml started/)
          assert.match(got.said, /Actions tab/)
          assert.doesNotMatch(got.said, /was not started|html/)
          logged(got.lines, what === 'a gateway error' ? /502: <html>/ : /fetch failed/)
        })
        assert.equal(arrived, 1, 'the dispatch did not arrive exactly once, so this proved nothing')
      }
    }
  })

  it('a refused token names the App settings and keeps the raw answer for the log', async () => {
    for (const status of [401, 404]) {
      await withServer((_req, res) => answer(res, status, badKey), async (base) => {
        pointAt(base)
        for (const [procedure, input] of [
          ...buttons(), ['members.sync', {}] as [string, Record<string, unknown>],
        ]) {
          const got = await press(procedure, input)
          assert.equal(got.code, 'PRECONDITION_FAILED', `${procedure}: ${JSON.stringify(got.body)}`)
          assert.match(got.said, /App's settings need looking at/)
          assert.match(got.said, /AF_GITHUB_APP_ID/)
          assert.doesNotMatch(JSON.stringify(got.body), /JSON web token|documentation_url/)
          logged(got.lines, /JSON web token could not be decoded/)
        }
      })
    }
  })

  it('a sync that loses GitHub at any point changes nobody', async () => {
    const members = () => h.admin`
      SELECT user_id, role, source FROM members WHERE org_id = ${org.orgId} ORDER BY user_id`
    const before = await members()
    assert.ok(before.length > 0)
    const page = Array.from({ length: 100 }, (_, i) => ({ id: 9_000_000 + i, login: `ghdown-${i}` }))
    let pages = 0
    const secondPageDrops = minting((req, res) => {
      if (req.url!.includes('/memberships/')) return answer(res, 200, { role: 'member' })
      if (/[?&]page=1&/.test(req.url!)) { pages += 1; return answer(res, 200, page) }
      hangUp(req, res)
    })
    const attempts: ((run: (base: string) => Promise<void>) => Promise<void>)[] = [
      async (run) => run(await deadAddress()),
      (run) => withServer(secondPageDrops, run),
      (run) => withServer(minting((_req, res) => answer(res, 200, '<html>a proxy</html>')), run),
      (run) => withServer(minting((_req, res) => answer(res, 503, '<html>')), run),
      (run) => withServer(minting((_req, res) =>
        answer(res, 403, { message: 'You have exceeded a secondary rate limit' })), run),
    ]
    for (const attempt of attempts) {
      await attempt(async (base) => {
        pointAt(base)
        const got = await press('members.sync', {})
        assert.equal(got.code, 'BAD_GATEWAY', JSON.stringify(got.body))
        assert.match(got.said, /^GitHub .*Try again in a few minutes\. No membership was changed\.$/)
      })
      assert.deepEqual([...await members()], [...before])
    }
    assert.equal(pages, 1, 'the second page was never reached, so the partial read went untested')
  })

  it('a member list GitHub refuses is a refusal, in whole sentences', async () => {
    await withServer(minting((_req, res) =>
      answer(res, 403, { message: 'Resource not accessible by integration' })), async (base) => {
      pointAt(base)
      const got = await press('members.sync', {})
      assert.equal(got.code, 'PRECONDITION_FAILED', JSON.stringify(got.body))
      assert.equal(
        got.said,
        `GitHub refused the member list for ${org.slug} (403). No membership was changed.`,
      )
      logged(got.lines, /Resource not accessible by integration/)
    })
  })

  it('readiness still answers unknown, for an outage and for a refused App', async () => {
    const ask = async () => (await callProcedure(h, owner, 'environments.readiness', 'query', {
      repository: org.repository,
    })).body as { result?: { data: { status: string } } }
    pointAt(await deadAddress())
    assert.equal((await ask()).result?.data.status, 'unknown')
    await withServer((_req, res) => answer(res, 401, badKey), async (base) => {
      pointAt(base)
      assert.equal((await ask()).result?.data.status, 'unknown')
    })
  })

  it('the operator can still count these, by class and by driver code', async () => {
    // As a 500 this reached the failure store. An answer a person can read must
    // not be the reason an operator stops seeing that GitHub is down.
    const counted = async (kind: string) => {
      await h.failures.flush()
      return h.admin<{ provider_code: string | null; last_request_id: string | null }[]>`
        SELECT provider_code, last_request_id FROM control_plane_failures
        WHERE route = 'agents.run' AND kind = ${kind}`
    }
    await h.failures.flush()
    await h.admin`DELETE FROM control_plane_failures`

    pointAt(await deadAddress())
    await press('agents.run', { envId: org.envId })
    const down = await counted('GitHubUnavailable')
    assert.equal(down.length, 1)
    assert.equal(down[0]!.provider_code, 'ECONNREFUSED')
    assert.ok(down[0]!.last_request_id)

    await withServer((_req, res) => answer(res, 401, badKey), async (base) => {
      pointAt(base)
      await press('agents.run', { envId: org.envId })
    })
    assert.equal((await counted('GitHubAppError')).length, 1)

    // A missing workflow file is the customer's to add and nobody's incident.
    await h.admin`DELETE FROM control_plane_failures`
    await withServer(minting((req, res) =>
      req.url!.endsWith('/installation')
        ? answer(res, 200, { id: 1, permissions: { actions: 'write' } })
        : answer(res, 404, { message: 'Not Found' })), async (base) => {
      pointAt(base)
      const got = await press('agents.run', { envId: org.envId })
      assert.equal(got.code, 'PRECONDITION_FAILED')
      assert.match(got.said, /no workflow file/)
    })
    await h.failures.flush()
    assert.equal((await h.admin`SELECT 1 FROM control_plane_failures`).length, 0)
  })

  it('a workload that got no answer is recorded as that, without advice about its workflow file', async () => {
    const slug = `gh-${randomUUID().slice(0, 8)}`
    const made = await callProcedure(h, owner, 'workloads.create', 'mutation', {
      repository: org.repository, slug, name: slug, kind: 'http_scenario',
      body: { select: ['checkout'], seed: 3 },
    })
    assert.equal(errorCode(made.body), null, JSON.stringify(made.body))
    const detail = async (envId: string) => (await h.admin<{ detail: string }[]>`
      SELECT wr.detail FROM workload_runs wr JOIN environments e ON e.id = wr.environment_id
      WHERE e.env_id = ${envId}`)[0]?.detail ?? ''
    const start = async (base: string) => {
      const envId = `env-${randomUUID().slice(0, 8)}`
      await h.admin`
        INSERT INTO environments (org_id, repository_id, env_id, branch, state)
        VALUES (${org.orgId}, ${org.repoId}, ${envId}, 'main', 'running')`
      pointAt(base)
      return { envId, ...(await press('workloads.start', { slug, envId })) }
    }

    const down = await start(await deadAddress())
    assert.equal(down.code, 'BAD_GATEWAY', JSON.stringify(down.body))
    assert.doesNotMatch(down.said, /copy the current/)
    assert.match(await detail(down.envId), /^the dispatch got no answer: GitHub did not answer/)

    await withServer((_req, res) => answer(res, 401, badKey), async (base) => {
      const refused = await start(base)
      assert.equal(refused.code, 'PRECONDITION_FAILED', JSON.stringify(refused.body))
      assert.doesNotMatch(refused.said, /copy the current/)
      assert.match(await detail(refused.envId), /^the dispatch was refused: /)
    })
  })

  it('a teardown is still recorded and still left for the sweeper', async () => {
    pointAt(await deadAddress())
    const { value, lines } = await logging(() =>
      callProcedure(h, owner, 'environments.teardown', 'mutation', { envId: org.envId }))
    const got = (value.body as { result: { data: { dispatched: boolean; teardown: string; detail: string } } }).result.data
    assert.equal(got.dispatched, false)
    assert.equal(got.teardown, 'pending')
    assert.match(got.detail, /^the dispatch got no answer: GitHub did not answer/)
    logged(lines, /ECONNREFUSED/)
    const [row] = await h.admin<{ state: string; last_error: string }[]>`
      SELECT state, last_error FROM teardown_requests WHERE env_id = ${org.envId}`
    assert.equal(row!.state, 'pending')
    assert.equal(row!.last_error, got.detail)
  })
})
