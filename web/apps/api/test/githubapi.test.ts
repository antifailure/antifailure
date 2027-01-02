// The real client, against a GitHub that answers the way GitHub answers.
//
// FakeRepositoryApi is what the lifecycle suite drives, and it deliberately
// enforces the RULES rather than the wire: which permission each call needs,
// that a check run's head commit is immutable, that a cancel is recorded and
// the run stops later. What it cannot exercise is the half that is only wrong
// on the wire, and that half is where this kind of code actually breaks: a path
// assembled with the wrong number of slashes, a 409 read as a failure, a body
// whose one malformed element throws away the page it arrived in.
//
// So this drives RealRepositoryApi over real HTTP against a server that answers
// the shapes GitHub answers, including the ones that are easy to get wrong:
//
//   403 Resource not accessible by integration   a permission, not a 404
//   404 on a cancel                              a run whose logs were deleted
//   409 on a cancel                              already finished, which is done
//   409 on a re-run                              still going, which is not
//
// The 403 is the one worth the whole file. GitHub checks the permission BEFORE
// it looks for the resource, so a missing permission and a missing workflow
// file are indistinguishable from the status code alone, and reading one as the
// other cost most of an evening on this repository already.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { GitHubApiError, GitHubPermissionError, RealRepositoryApi } from '../src/github/api.ts'
import { COMMENT_MARKER, reachable, shaOfComment, commentBody } from '../src/github/render.ts'
import { decodeReport } from '../src/github/lifecycle.ts'
import { checkShapeFor, stateFromReport } from '../src/github/states.ts'

interface Recorded {
  method: string
  path: string
  body: string
  authorization: string | undefined
}

describe('the GitHub repository client', () => {
  let server: Server
  let base: string
  const seen: Recorded[] = []
  /** What the next matching request is answered with. */
  const answers = new Map<string, { status: number; body: unknown; link?: string }>()

  before(async () => {
    server = createServer((req, res) => {
      let body = ''
      req.on('data', (chunk) => (body += chunk))
      req.on('end', () => {
        seen.push({
          method: req.method ?? '',
          path: req.url ?? '',
          body,
          authorization: req.headers.authorization,
        })
        const answer =
          answers.get(`${req.method} ${req.url}`) ?? answers.get(`${req.method} *`) ?? null
        if (!answer) {
          // 501 rather than 404, for the reason the Stripe harness gives: 404
          // is a real answer here, and a missing ROUTE must never be mistaken
          // for a missing OBJECT.
          res.writeHead(501, { 'content-type': 'application/json' })
          res.end(JSON.stringify({ message: `no route for ${req.method} ${req.url}` }))
          return
        }
        if (answer.link) res.setHeader('link', answer.link)
        res.writeHead(answer.status, { 'content-type': 'application/json' })
        res.end(JSON.stringify(answer.body))
      })
    })
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  })

  after(async () => {
    await new Promise<void>((resolve) => server.close(() => resolve()))
  })

  function client(): RealRepositoryApi {
    return new RealRepositoryApi({
      tokens: { for: async () => 'ghs_installation_token' },
      apiBase: base,
    })
  }

  function answer(route: string, status: number, body: unknown): void {
    answers.set(route, { status, body })
  }

  it('reads the newest matching push on the encoded branch and never borrows an older actor', async () => {
    answers.clear()
    const route = 'GET /repos/acme/app/activity?ref=refs%2Fheads%2Ffix%2Fa%26b&per_page=100'
    const read = async () => (await client().pushers(7, 'acme/app', 'fix/a&b', 'abc', null)).head
    const older = { after: 'abc', actor: { id: 41 } }
    answer(route, 200, [null, {}, { after: 'def' }, { after: 'abc', actor: { id: 42 } }, older])
    assert.equal(await read(), 42)
    for (const entries of [[], [{ after: 'abc', actor: null }, older], [{ after: 'abc', actor: { id: '42' } }]]) {
      answer(route, 200, entries)
      assert.equal(await read(), null)
    }
    const at = (id: number, timestamp?: string) => ({ after: 'def', actor: { id }, timestamp })
    answer(route, 200, [at(5, '2026-01-03T00:00:00Z'), at(4), at(5, '2026-01-02T00:00:00Z'), at(3, '2026-01-01T00:00:00Z'), null])
    const all = async (since: string | null) => (await client().pushers(7, 'acme/app', 'fix/a&b', 'abc', since)).all
    assert.deepEqual(await all('2026-01-02T00:00:00Z'), [5, 4])
    assert.deepEqual(await all(null), [5, 4, 3])
    answers.set(route, { status: 200, body: [at(5)], link: '<https://api.github.com/activity?after=a%2Fb>; rel="next"' })
    answer(route + '&after=a%2Fb', 200, [older])
    assert.deepEqual(await all(null), [5, 41])
    answer(route + '&after=a%2Fb', 404, {})
    await assert.rejects(read())
    answer(route, 404, {})
    assert.equal(await read(), null)
    assert.deepEqual(await all(null), [])
    answer(route, 403, { message: 'Resource not accessible by integration' })
    await assert.rejects(read(), (error: unknown) =>
      error instanceof GitHubPermissionError && error.permission === 'contents: read')
  })

  it('reads who opened a pull request, and never guesses at a damaged answer', async () => {
    answers.clear()
    const head = { sha: 'abc', ref: 'fix', repo: null }
    for (const [user, id] of [[{ id: 42, login: 'test' }, 42], [{ id: '42' }, null], [{ id: 0 }, null], [null, null]] as const) {
      answer('GET /repos/acme/app/pulls/5', 200, { state: 'open', head, user })
      assert.equal((await client().pullRequestNow(7, 'acme/app', 5))!.authorId, id)
    }
  })

  const checkInput = {
    name: 'Antifailure',
    headSha: 'a'.repeat(40),
    status: 'completed' as const,
    externalId: 'gen-1:attempt-1',
    conclusion: 'action_required',
    output: { title: 'Nothing was verified', summary: 'Commit `aaaaaaa`.' },
  }

  it('creates a check run at the path GitHub serves, with the installation token', async () => {
    answers.clear()
    seen.length = 0
    answer('POST /repos/acme/app/check-runs', 201, { id: 42 })

    const id = await client().createCheckRun(7, 'acme/app', checkInput)
    assert.equal(id, 42)

    const request = seen.at(-1)!
    assert.equal(request.authorization, 'Bearer ghs_installation_token')
    const sent = JSON.parse(request.body) as Record<string, unknown>
    // snake_case on the wire and camelCase in the code, which is exactly the
    // kind of thing a fake agrees with its author about.
    assert.equal(sent.head_sha, 'a'.repeat(40))
    assert.equal(sent.conclusion, 'action_required')
    assert.equal(sent.name, 'Antifailure')
    // Which attempt this run is, on the wire under the name GitHub stores it
    // under. Without it GitHub gives nothing back that tells one attempt's run
    // from another's, so a re-run would adopt the completed run whose tick is on
    // the pull request and its conclusion would stand while the re-run ran.
    assert.equal(sent.external_id, 'gen-1:attempt-1')
  })

  it('reads a 403 as the permission it is, rather than as a missing resource', async () => {
    answers.clear()
    answer('POST /repos/acme/app/check-runs', 403, {
      message: 'Resource not accessible by integration',
    })

    await assert.rejects(
      () => client().createCheckRun(7, 'acme/app', checkInput),
      (err: unknown) => {
        assert.ok(err instanceof GitHubPermissionError, 'a 403 was not read as a permission')
        assert.equal(err.permission, 'checks: write')
        // The remedy names the step people miss. An App's settings page can
        // read the permission while every installation still holds none of it.
        assert.match(err.remedy, /Accept new permissions/)
        return true
      },
    )
  })

  it('does not read a rate limit as a missing permission', async () => {
    // A secondary rate limit is a 403 too. Reporting it as a missing grant
    // sends somebody to an App settings page to look for something that is
    // already there, which is the same wrong-page failure as reading a
    // still-running re-run as a permission problem.
    answers.clear()
    answer('POST /repos/acme/app/check-runs', 403, {
      message: 'You have exceeded a secondary rate limit. Please wait a few minutes.',
    })
    await assert.rejects(
      () => client().createCheckRun(7, 'acme/app', checkInput),
      (err: unknown) => {
        assert.ok(err instanceof GitHubApiError)
        assert.ok(
          !(err instanceof GitHubPermissionError),
          'a rate limit was reported as a missing grant',
        )
        assert.match(err.message, /secondary rate limit/)
        return true
      },
    )
  })

  it('finds an existing check run for a commit rather than creating a second one', async () => {
    answers.clear()
    answer(
      `GET /repos/acme/app/commits/${'a'.repeat(40)}/check-runs?check_name=Antifailure&per_page=100`,
      200,
      {
        check_runs: [
          // A malformed entry first. One bad element must not make this
          // conclude there is no check run and put a second one on the commit.
          { id: 'not a number', name: 'Antifailure' },
          { id: 99, name: 'somebody else' },
          { id: 77, name: 'Antifailure' },
        ],
      },
    )
    assert.equal(await client().findCheckRun(7, 'acme/app', 'a'.repeat(40), 'Antifailure', null), 77)
  })

  it('does not adopt another attempt\u2019s check run for the attempt it was asked about', async () => {
    // THE RENDERING HALF OF THE RE-RUN DEFECT. A completed check run cannot be
    // moved back out of completed at GitHub, so the attempt starting now needs
    // its own run. Adopting the previous attempt's, which is what matching on
    // the NAME alone does, means PATCHing a completed run with a status of
    // in_progress: the conclusion on the pull request stays exactly as it was,
    // and the check goes on reporting the attempt that was replaced for as long
    // as the new one runs.
    answers.clear()
    answer(
      `GET /repos/acme/app/commits/${'a'.repeat(40)}/check-runs?check_name=Antifailure&per_page=100`,
      200,
      {
        check_runs: [
          { id: 77, name: 'Antifailure', external_id: 'gen-1:attempt-1' },
          { id: 78, name: 'Antifailure', external_id: 'gen-1:attempt-2' },
        ],
      },
    )
    const find = (externalId: string | null) =>
      client().findCheckRun(7, 'acme/app', 'a'.repeat(40), 'Antifailure', externalId)
    assert.equal(await find('gen-1:attempt-2'), 78)
    assert.equal(
      await find('gen-1:attempt-3'),
      null,
      'a third attempt adopted a check run belonging to an attempt that has concluded',
    )
    // And a run written before external ids were sent carries none, so it is
    // not adopted either. One extra check run, once, beats a check that cannot
    // move.
    answers.clear()
    answer(
      `GET /repos/acme/app/commits/${'a'.repeat(40)}/check-runs?check_name=Antifailure&per_page=100`,
      200,
      { check_runs: [{ id: 77, name: 'Antifailure' }] },
    )
    assert.equal(await find('gen-1:attempt-1'), null)
    // Asked without an attempt, the newest run of the name is still the answer.
    assert.equal(await find(null), 77)
  })

  it('finds the comment it maintains by its marker, and skips what does not decode', async () => {
    answers.clear()
    answer('GET /repos/acme/app/issues/12/comments?per_page=100&sort=created&direction=desc', 200, [
      { id: 1, body: null },
      { id: 2, body: 'somebody else said this' },
      { id: 3, body: `${COMMENT_MARKER} sha=${'b'.repeat(40)} attempt=1 -->\nours` },
    ])
    const found = await client().findComment(7, 'acme/app', 12, COMMENT_MARKER)
    assert.equal(found?.id, 3)
    assert.equal(shaOfComment(found!.body), 'b'.repeat(40))
  })

  it('says since when the oldest unfinished pull request run is open, and skips what it cannot read', async () => {
    answers.clear()
    const path = 'GET /repos/acme/app/actions/runs?head_sha=abc&per_page=100'
    const run = (status: string, at: string, event = 'pull_request') => ({ status, event, run_started_at: at })
    answer(path, 200, {
      workflow_runs: [
        null,
        { status: 7 },
        run('completed', '2026-01-01T01:00:00Z'),
        run('queued', '2026-01-01T02:00:00Z', 'push'),
        run('queued', 'not a date'),
        run('in_progress', '2026-01-01T04:00:00Z'),
        run('queued', '2026-01-01T03:00:00Z'),
      ],
    })
    assert.equal((await client().unfinishedSince(7, 'acme/app', 'abc'))?.toISOString(), '2026-01-01T03:00:00.000Z')
    answers.clear()
    answer(path, 200, { workflow_runs: [run('completed', '2026-01-01T01:00:00Z')] })
    assert.equal(await client().unfinishedSince(7, 'acme/app', 'abc'), null)
  })

  it('does not read a re-run refused for being still going as a permission problem', async () => {
    answers.clear()
    answer('POST /repos/acme/app/actions/runs/8/rerun', 409, { message: 'still running' })
    await assert.rejects(
      () => client().rerunWorkflowRun(7, 'acme/app', 8),
      (err: unknown) => {
        assert.ok(err instanceof GitHubApiError)
        assert.ok(
          !(err instanceof GitHubPermissionError),
          'a run that is still going was reported as a missing grant, which sends somebody to the wrong page',
        )
        assert.match(err.message, /still going/)
        return true
      },
    )
  })

  it('reads an unrecognised run status as still running rather than as finished', async () => {
    answers.clear()
    // The safe direction. Teardown waits rather than declaring a live run over.
    answer('GET /repos/acme/app/actions/runs/9', 200, {
      id: 9,
      status: 42,
      head_sha: 'c'.repeat(40),
    })
    const run = await client().workflowRun(7, 'acme/app', 9)
    assert.equal(run?.status, 'unknown')
    assert.notEqual(run?.status, 'completed')
  })

  it('answers null for a run GitHub does not have, rather than throwing', async () => {
    answers.clear()
    answer('GET /repos/acme/app/actions/runs/10', 404, { message: 'Not Found' })
    assert.equal(await client().workflowRun(7, 'acme/app', 10), null)
  })

  // The setup pull request. Five calls that between them are the first thing
  // this control plane writes into a customer's repository, so the wire shape
  // of each is asserted rather than trusted to a fake.

  it('reads a missing workflow file as absent, and a refusal as the read permission', async () => {
    answers.clear()
    seen.length = 0
    answer('GET /repos/acme/app/contents/.github/workflows/antifailure.yml?ref=main', 404, {
      message: 'Not Found',
    })
    assert.equal(
      await client().fileExists(7, 'acme/app', '.github/workflows/antifailure.yml', 'main'),
      false,
    )
    answer('GET /repos/acme/app/contents/.github/workflows/antifailure.yml?ref=main', 200, {
      sha: 'blob',
    })
    assert.equal(
      await client().fileExists(7, 'acme/app', '.github/workflows/antifailure.yml', 'main'),
      true,
    )
    answer('GET /repos/acme/app/contents/.github/workflows/antifailure.yml?ref=main', 403, {
      message: 'Resource not accessible by integration',
    })
    await assert.rejects(
      () => client().fileExists(7, 'acme/app', '.github/workflows/antifailure.yml', 'main'),
      (err: unknown) => err instanceof GitHubPermissionError && err.permission === 'contents: read',
    )
  })

  it('reads a branch head from the ref object, and refuses one that names no commit', async () => {
    answers.clear()
    answer('GET /repos/acme/app/git/ref/heads/main', 200, { object: { sha: 'c'.repeat(40) } })
    assert.equal(await client().branchHead(7, 'acme/app', 'main'), 'c'.repeat(40))
    answer('GET /repos/acme/app/git/ref/heads/main', 200, { object: {} })
    await assert.rejects(
      () => client().branchHead(7, 'acme/app', 'main'),
      (err: unknown) => err instanceof GitHubApiError && /named no commit/.test(err.message),
    )
  })

  it('creates a branch as a fully qualified ref, and reuses one that already exists', async () => {
    answers.clear()
    seen.length = 0
    answer('POST /repos/acme/app/git/refs', 201, { ref: 'refs/heads/antifailure/setup' })
    await client().createBranch(7, 'acme/app', 'antifailure/setup', 'c'.repeat(40))
    const sent = JSON.parse(seen.at(-1)!.body) as Record<string, unknown>
    assert.equal(sent.ref, 'refs/heads/antifailure/setup')
    assert.equal(sent.sha, 'c'.repeat(40))

    // 422 with this body is a dead sweeper's branch, and it is the branch that
    // was asked for. Any other 422 is a refusal.
    answer('POST /repos/acme/app/git/refs', 422, { message: 'Reference already exists' })
    await client().createBranch(7, 'acme/app', 'antifailure/setup', 'c'.repeat(40))
    answer('POST /repos/acme/app/git/refs', 422, { message: 'Object does not exist' })
    await assert.rejects(
      () => client().createBranch(7, 'acme/app', 'antifailure/setup', 'c'.repeat(40)),
      (err: unknown) => err instanceof GitHubApiError && err.status === 422,
    )
    // And a missing write permission is named as such.
    answer('POST /repos/acme/app/git/refs', 403, { message: 'Resource not accessible by integration' })
    await assert.rejects(
      () => client().createBranch(7, 'acme/app', 'antifailure/setup', 'c'.repeat(40)),
      (err: unknown) => err instanceof GitHubPermissionError && err.permission === 'contents: write',
    )
  })

  it('setup recovery: a lost workflow write response does not cause a second push', async () => {
    answers.clear()
    seen.length = 0
    const path = '.github/workflows/antifailure.yml'
    const file = { path, branch: 'antifailure/setup', message: 'Add workflow', content: 'name: Antifailure\n' }
    const read = `GET /repos/acme/app/contents/${path}?ref=antifailure%2Fsetup`
    answer(read, 404, { message: 'Not Found' })
    answer(`PUT /repos/acme/app/contents/${path}`, 502, { message: 'Connection lost' })
    await assert.rejects(() => client().putFile(7, 'acme/app', file), GitHubApiError)

    // GitHub saved the file before the connection dropped.
    answer(read, 200, {
      sha: 'saved', encoding: 'base64', content: Buffer.from(file.content).toString('base64') + '\n',
    })
    await client().putFile(7, 'acme/app', file)
    assert.equal(seen.filter((call) => call.method === 'PUT').length, 1)
  })

  it('writes the file base64 encoded on the branch, with the blob sha when replacing one', async () => {
    answers.clear()
    seen.length = 0
    const path = '.github/workflows/antifailure.yml'
    answer(`GET /repos/acme/app/contents/${path}?ref=antifailure%2Fsetup`, 404, { message: 'Not Found' })
    answer(`PUT /repos/acme/app/contents/${path}`, 201, { content: { sha: 'new' } })
    await client().putFile(7, 'acme/app', {
      path,
      branch: 'antifailure/setup',
      message: 'Add the Antifailure workflow',
      content: 'name: Antifailure\n',
    })
    let sent = JSON.parse(seen.at(-1)!.body) as Record<string, unknown>
    assert.equal(sent.branch, 'antifailure/setup')
    assert.equal(sent.message, 'Add the Antifailure workflow')
    assert.equal(Buffer.from(sent.content as string, 'base64').toString('utf8'), 'name: Antifailure\n')
    assert.equal('sha' in sent, false, 'a fresh file was sent with a sha')

    // The file is already on the branch, from a dead sweeper. GitHub refuses a
    // PUT that replaces content without naming the blob it replaces.
    answer(`GET /repos/acme/app/contents/${path}?ref=antifailure%2Fsetup`, 200, { sha: 'oldblob' })
    answer(`PUT /repos/acme/app/contents/${path}`, 200, { content: { sha: 'newer' } })
    await client().putFile(7, 'acme/app', {
      path,
      branch: 'antifailure/setup',
      message: 'Add the Antifailure workflow',
      content: 'name: Antifailure\n',
    })
    sent = JSON.parse(seen.at(-1)!.body) as Record<string, unknown>
    assert.equal(sent.sha, 'oldblob')
  })

  it('opens the pull request, and finds the open one when GitHub says it already exists', async () => {
    answers.clear()
    seen.length = 0
    answer('POST /repos/acme/app/pulls', 201, {
      number: 12,
      html_url: 'https://github.com/acme/app/pull/12',
    })
    const input = { title: 'T', head: 'antifailure/setup', base: 'main', body: 'B' }
    assert.deepEqual(await client().createPullRequest(7, 'acme/app', input), {
      number: 12,
      url: 'https://github.com/acme/app/pull/12',
    })
    const sent = JSON.parse(seen.at(-1)!.body) as Record<string, unknown>
    assert.equal(sent.head, 'antifailure/setup')
    assert.equal(sent.base, 'main')

    // The last holder died after opening it. GitHub answers 422 and the open
    // one is found by its head, so the row records the pull request that
    // exists rather than failing five times over one that does.
    answer('POST /repos/acme/app/pulls', 422, {
      message: 'Validation Failed',
      errors: [{ message: 'A pull request already exists for acme:antifailure/setup.' }],
    })
    answer('GET /repos/acme/app/pulls?state=open&head=acme%3Aantifailure%2Fsetup&per_page=1', 200, [
      { number: 12, html_url: 'https://github.com/acme/app/pull/12' },
    ])
    assert.deepEqual(await client().createPullRequest(7, 'acme/app', input), {
      number: 12,
      url: 'https://github.com/acme/app/pull/12',
    })

    // A 422 for any other reason, or one where nothing open is found, is a
    // refusal and not a silent success.
    answer('GET /repos/acme/app/pulls?state=open&head=acme%3Aantifailure%2Fsetup&per_page=1', 200, [])
    await assert.rejects(
      () => client().createPullRequest(7, 'acme/app', input),
      (err: unknown) => err instanceof GitHubApiError && err.status === 422,
    )
  })
})

describe('what reaches a pull request comment', () => {
  it('does not offer an address only the runner can reach as a link', () => {
    // GitHub-flavoured Markdown auto-links a bare URL, so an environment at
    // http://127.0.0.1:46001 in a comment is a clickable link to whoever is
    // READING it, on their own machine. Wrapping it stops the auto-link.
    const rewritten = reachable('Environment `af-1` is at http://127.0.0.1:46001\n')
    assert.match(rewritten, /`http:\/\/127\.0\.0\.1:46001` \(on the runner\)/)
    assert.doesNotMatch(rewritten, /[^`]http:\/\/127\.0\.0\.1:46001[^`]/)
  })

  it('says a trace is on the runner rather than offering a path that does not exist', () => {
    const rewritten = reachable('Trace: `/home/runner/work/app/trace.zip`\n')
    assert.match(rewritten, /on the runner/)
    assert.match(rewritten, /upload-artifact/)
  })

  it('leaves an address a reader can actually reach alone', () => {
    // A negative control. A rewrite that caught everything would be a rewrite
    // that made every real link unusable, and nobody would notice from the
    // positive cases alone.
    const untouched = 'Open https://preview.example.com/orders in a browser\n'
    assert.equal(reachable(untouched), untouched)
  })

  it('carries the commit, the teardown state and a way to run it yourself', () => {
    const body = commentBody({
      state: 'failed',
      timedOut: false,
      headSha: 'd'.repeat(40),
      attempt: 1,
      detail: '1 passed, 1 failed, 0 flaky, 0 blocked, 0 unverified.',
      reportMarkdown: '<!-- antifailure:report -->\n### Antifailure: a check failed\n',
      envId: 'af-orders-9c1a',
      teardown: 'acknowledged',
      consoleBase: 'https://app.antifailure.dev',
      checksUnavailable: null,
    })

    assert.equal(shaOfComment(body), 'd'.repeat(40))
    assert.match(body, /Teardown: done/)
    assert.match(body, /git checkout d{40}/)
    assert.match(body, /https:\/\/app\.antifailure\.dev\/environments\?env=af-orders-9c1a/)
    // The engine's own marker is stripped. Two markers in one comment means the
    // workflow's fallback step finds THIS comment and updates it, and the
    // commit fence is gone on the next push.
    assert.doesNotMatch(body, /antifailure:report/)
  })

  it('says which grant is missing when there is no check to look at', () => {
    const body = commentBody({
      state: 'queued',
      timedOut: false,
      headSha: 'e'.repeat(40),
      attempt: 1,
      detail: null,
      reportMarkdown: null,
      envId: null,
      teardown: 'none',
      consoleBase: null,
      checksUnavailable: 'Open the App settings and grant checks: write.',
    })
    assert.match(body, /There is no check run for this commit/)
    // And no console link is offered when there is no console, because a link
    // to one that is not there is worse than a sentence.
    assert.doesNotMatch(body, /\]\(http/)
  })
})

// ---------------------------------------------------------------------------

describe('reading an engine report', () => {
  // The report crosses a version boundary: the engine that wrote it may be
  // older or newer than the control plane reading it. So one element that does
  // not decode is skipped and the rest is kept, because a report discarded over
  // one malformed field is a pull request with no answer on it, and an outcome
  // word this build has never heard of counts as unverified rather than as a
  // pass.

  it('counts every workflow verdict by name, not by position', () => {
    const decoded = decodeReport({
      Environment: 'af-1',
      Workflows: [
        { Name: 'a', Verdict: 'pass' },
        { Name: 'b', Verdict: 'fail' },
        { Name: 'c', Verdict: 'flaky' },
        { Name: 'd', Verdict: 'blocked' },
        { Name: 'e', Verdict: 'unverified' },
      ],
    })
    assert.deepEqual(decoded.counts, {
      passed: 1,
      failed: 1,
      flaky: 1,
      blocked: 1,
      unverified: 1,
    })
    assert.equal(decoded.environment, 'af-1')
  })

  it('reads a verdict it has never heard of as unverified, never as a pass', () => {
    const decoded = decodeReport({ Workflows: [{ Name: 'a', Verdict: 'brilliant' }] })
    assert.equal(decoded.counts.unverified, 1)
    assert.equal(decoded.counts.passed, 0)
    assert.equal(stateFromReport(decoded.counts), 'unverified')
  })

  it('keeps the workflows around an element that does not decode', () => {
    // The failure this shape exists to prevent: one malformed element throwing
    // away the whole collection, so a broken pull request reads as an empty
    // one.
    const decoded = decodeReport({
      Workflows: [{ Name: 'a', Verdict: 'fail' }, null, 'not an object', { Verdict: 'pass' }],
    })
    assert.equal(decoded.counts.failed, 1)
    assert.equal(decoded.counts.passed, 1)
    assert.equal(stateFromReport(decoded.counts), 'failed')
  })

  it('a violated invariant fails a run whose every workflow passed', () => {
    // The product leads with this. A report where the agents were happy and the
    // data is broken must not read as a pass.
    const decoded = decodeReport({
      Workflows: [{ Name: 'a', Verdict: 'pass' }],
      Invariants: [{ Name: 'no-orphaned-orders', Held: false }],
    })
    assert.equal(decoded.counts.failed, 1)
    assert.equal(stateFromReport(decoded.counts), 'failed')
  })

  it('an invariant that could not be asked is unverified, not violated', () => {
    // Held and Error are separate for the same reason failed and blocked are:
    // an invariant that could not be asked has found nothing, and reporting it
    // as a violation blames the change for our own gap.
    const decoded = decodeReport({
      Workflows: [{ Name: 'a', Verdict: 'pass' }],
      Invariants: [{ Name: 'no-orphaned-orders', Held: false, Error: 'no connection' }],
    })
    assert.equal(decoded.counts.failed, 0)
    assert.equal(decoded.counts.unverified, 1)
    assert.equal(stateFromReport(decoded.counts), 'unverified')
  })

  it('a change no check reads passes, and only while nothing else was recorded', () => {
    // What af ci writes for a pull request that changes only a README, captured
    // from the engine. TestCI_ADocumentationChangeIsReadyToMerge holds its shape.
    const report = {
      Environment: '',
      URL: '',
      Branch: 'attack',
      Workflows: null,
      Checks: null,
      Exploration: null,
      Declared: 0,
      Findings: null,
      Invariants: null,
      Notes: null,
      Skipped: '',
      nothing_to_check:
        'Nothing was run, because this change touches only documentation, which no check reads.',
    }
    const state = (more: object) => stateFromReport(decodeReport({ ...report, ...more }).counts)
    assert.equal(state({}), 'passed')
    assert.equal(checkShapeFor(state({})).passes, true)
    assert.equal(decodeReport(report).headline, 'Nothing in this change is read by a check.')

    assert.equal(state({ Findings: [{ Rule: 'leaked_key', Level: 'fail' }] }), 'failed')
    assert.equal(state({ Findings: [{ Rule: 'x', Level: 'warn' }] }), 'passed')
    assert.equal(state({ Workflows: [{ Name: 'a', Verdict: 'blocked' }] }), 'blocked')
    assert.equal(state({ Skipped: 'a fork without the label' }), 'blocked')
    assert.equal(state({ Stopped: 'no golden' }), 'blocked')
    assert.equal(state({ nothing_to_check: '' }), 'unverified')
    assert.equal(state({ nothing_to_check: true }), 'unverified')
  })

  it('a run that reached no workflow at all verified nothing', () => {
    // Two of this repository's own examples declared no workflows, the report
    // headline was literally "Antifailure: Nothing ran", and the leg was green.
    assert.equal(stateFromReport(decodeReport({ Workflows: [] }).counts), 'unverified')
    assert.equal(stateFromReport(decodeReport({}).counts), 'unverified')
  })
})
