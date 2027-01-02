// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHmac, randomInt, randomUUID } from 'node:crypto'
import { clearExtensions, registerExtension, republishCurrent, setMergeRule } from '@antifailure/api'
import { sql } from '@antifailure/db'
import {
  available, dropOrg, seedOrg, signInAs, startApi, type ApiHarness, type Org, type SignedIn,
} from '../../../../web/apps/api/test/harness.ts'
import { FakeRepositoryApi } from '../../../../web/apps/api/src/github/fakeapi.ts'
import { sweepHeldChecks } from '../../../../web/apps/api/src/github/lifecycle.ts'
import { gatedByLicence, statusNow, type GateOptions } from '../../server/src/gate.ts'
import { mergeRuleFor, recordExtension } from '../src/routes.ts'

describe('approval before merge', { skip: await available() ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let owner: SignedIn
  let admin: SignedIn
  let member: SignedIn
  let viewer: SignedIn
  let id: string
  let head: string
  let installationId: number
  const secret = 'AF_FAKE_merge_webhook'
  const api = new FakeRepositoryApi()
  const claims = {
    id: 'test', org: 'test', features: [], seats: 0, plan: 'enterprise' as const, graceDays: 1,
    issuedAt: null, expiresAt: new Date('2099-01-01'), trial: false, keyId: 'test',
  }
  const gate: GateOptions = { org: 'test', now: () => h.clock.now(), claims }
  const deps = () => ({ pool: h.pool, clock: h.clock, api, consoleBase: 'https://app.example.test/' })
  const check = () => api.checks.filter(run => run.headSha === head && run.repository === org.repository).at(-1)!
  const publish = () => republishCurrent(deps(), org.orgId, id)
  const path = '/enterprise/merge-rule'
  const record = () => '/enterprise/changes/' + id
  function request(url: string, who = owner, method = 'GET', body?: unknown, csrf = true) {
    h.clock.advance(1100)
    return h.fetch(url, { method, body: JSON.stringify(body), headers: {
      cookie: who.cookie, 'content-type': 'application/json',
      ...(csrf ? { 'x-antifailure-csrf': who.csrfToken } : {}),
    } })
  }
  const put = (requiredRole: string, who = owner) =>
    request(path, who, 'PUT', { enabled: true, requiredRole })
  const approve = (who = owner, body: Record<string, unknown> = {}) =>
    request(record() + '/approve', who, 'POST', { headSha: head, baseRef: 'main', attempt: 1, ...body })
  const live = () => api.pullsNow.get(`${org.repository}#1`)!
  const activity = () => `${org.repository}@test:${head}`

  async function githubId(who: SignedIn) {
    const [row] = await h.admin`SELECT github_id FROM users WHERE id = ${who.userId}`
    return Number(row!.github_id)
  }

  async function deliver(action: string, options: {
    number?: number; sha?: string; base?: string; author?: number; sender?: number; draft?: boolean
    repository?: string; late?: boolean
  } = {}) {
    const { number = 1, sha = head, base = 'main', repository = org.repository } = options
    return webhook('pull_request', repository, {
      action, number, sender: { id: options.sender },
      pull_request: {
        number, user: { id: options.author ?? 101, login: 'test-author' },
        state: action === 'closed' ? 'closed' : 'open',
        draft: options.draft ?? action === 'converted_to_draft',
        updated_at: options.late ? '2000-01-01T00:00:00Z' : undefined,
        head: { sha, ref: number === 1 ? 'test' : 'second', repo: { full_name: repository } },
        base: { ref: base, repo: { full_name: repository } },
      },
    })
  }

  async function webhook(event: string, repository: string, payload: Record<string, unknown>) {
    const body = JSON.stringify({
      ...payload, installation: { id: installationId }, organization: { login: org.slug },
      repository: { full_name: repository, owner: { login: org.slug, type: 'Organization' } },
    })
    h.clock.advance(1100)
    const response = await h.fetch('/webhooks/github', {
      method: 'POST', body, headers: {
        'content-type': 'application/json', 'x-github-event': event,
        'x-github-delivery': `test-merge-${id}-${randomUUID()}`,
        'x-hub-signature-256': 'sha256=' + createHmac('sha256', secret).update(body).digest('hex'),
      },
    })
    return response.status
  }

  async function hold() {
    assert.equal((await put('member')).status, 200)
    await publish()
    assert.equal(check().conclusion, 'action_required')
  }

  async function denied(who: SignedIn, status: number, detail: string) {
    const response = await approve(who)
    assert.equal(response.status, status)
    assert.deepEqual(await response.json(), { error: detail, detail })
    assert.equal(check().conclusion, 'action_required')
  }

  async function openHead(sha: string, state = 'passed') {
    await h.admin`UPDATE pull_requests SET head_sha = ${sha} WHERE id = ${id}`
    api.pullsNow.set(`${org.repository}#1`, {
      number: 1, title: null, draft: false, state: 'open', merged: false, labels: [], authorId: 101,
      head: { sha, ref: 'test', repository: org.repository }, base: { ref: 'main', repository: org.repository },
    })
    api.headPushers.set(`${org.repository}@test:${sha}`, 102)
    await h.admin`INSERT INTO pr_generations (org_id, pull_request_id, head_sha, state, deadline_at)
      VALUES (${org.orgId}, ${id}, ${sha}, ${state}, now())`
  }
  before(async () => {
    clearExtensions()
    api.grant('checks: write', 'pull requests: write', 'contents: read')
    registerExtension(gatedByLicence(recordExtension({
      get pool() { return h.pool }, get clock() { return h.clock },
    }), gate))
    h = await startApi({ githubApi: api, githubWebhookSecret: secret })
    setMergeRule(mergeRuleFor(h.clock, () => statusNow(gate).honoured()))
  })
  beforeEach(async () => {
    gate.claims = claims
    org = await seedOrg(h.admin, 'test-merge')
    await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
    installationId = randomInt(1, 2 ** 40)
    await h.admin`INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
      VALUES (${org.orgId}, ${installationId}, ${org.slug}, 'Organization')`
    owner = await signInAs(h, org, 'owner')
    admin = await signInAs(h, org, 'admin')
    member = await signInAs(h, org, 'member')
    viewer = await signInAs(h, org, 'viewer')
    id = randomUUID()
    head = randomUUID().replaceAll('-', '') + '12345678'
    await h.admin`INSERT INTO pull_requests
      (id, org_id, repository_id, number, head_sha, head_ref, base_ref, head_repository, author_login, author_github_id)
      VALUES (${id}, ${org.orgId}, ${org.repoId}, 1, ${head}, 'test', 'main', ${org.repository}, 'test-author', 101)`
    await openHead(head)
  })
  afterEach(async () => {
    api.pushedBefore.clear()
    await h.admin`DELETE FROM github_deliveries WHERE delivery_id LIKE ${'test-merge-' + id + '-%'}`
    await dropOrg(h.admin, org.orgId)
    for (const who of [owner, admin, member, viewer]) await h.admin`DELETE FROM users WHERE id = ${who.userId}`
  })
  after(async () => {
    clearExtensions()
    await h.close()
  })

  it('defaults off, holds at the next publish, then releases the same check with one audit entry', async () => {
    assert.deepEqual(await (await request(path)).json(), { enabled: false, requiredRole: 'admin', entitled: true })
    await publish()
    const runId = check().id
    assert.equal(check().conclusion, 'success')
    assert.equal((await put('admin', admin)).status, 200)
    assert.equal(check().conclusion, 'success')
    await publish()
    assert.equal(check().status, 'completed')
    assert.equal(check().conclusion, 'action_required')
    assert.equal(check().output.title, 'Waiting for approval')
    assert.ok(check().output.summary.includes('admin or owner'))
    assert.ok(check().output.summary.includes('https://app.example.test/changes/record?id=' + id))
    const responses = await queued([async () => (await approve(admin)).status, async () => (await approve(owner)).status])
    assert.deepEqual(responses, [200, 409])
    assert.equal(check().id, runId)
    assert.equal(check().conclusion, 'success')
    assert.equal(check().output.title, 'Every check passed')
    const rows = await h.admin`SELECT action, detail FROM audit_entries WHERE org_id = ${org.orgId} ORDER BY seq`
    assert.deepEqual(rows.map(r => r.action), ['merge_rule.updated', 'changes.approved'])
    assert.deepEqual(rows[0]!.detail, {
      before: { enabled: false, requiredRole: 'admin' }, after: { enabled: true, requiredRole: 'admin' },
    })
    assert.deepEqual(rows[1]!.detail, { headSha: head, baseRef: 'main', attempt: 1 })
  })

  it('checks session, CSRF, settings permission and plan on the server', async () => {
    assert.equal((await h.fetch(path)).status, 401)
    assert.equal((await request(path, member)).status, 403)
    assert.equal((await put('admin', viewer)).status, 403)
    assert.equal((await request(path, owner, 'PUT', { enabled: false }, false)).status, 403)
    assert.equal((await request(record() + '/approve', owner, 'POST', { headSha: head }, false)).status, 403)
    assert.equal((await put('viewer')).status, 400)
    assert.equal((await approve()).status, 409)
    await h.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    assert.equal((await (await request(path)).json() as { entitled: boolean }).entitled, false)
    assert.equal((await put('owner')).status, 402)
    assert.equal((await approve()).status, 402)
  })

  it('keeps the default Free preview separate from a grant to require approvals', async () => {
    await h.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    await h.admin`INSERT INTO entitlement_overrides
      (scope, scope_id, org_id, feature, value, reason, created_by_label)
      VALUES ('organization', ${org.orgId}, ${org.orgId}, 'merge_rule', 'true'::jsonb,
              'Allow approvals on Free', 'ops@antifailure.test')`
    await put('admin')
    await publish()
    const preview = await request('/enterprise/changes')
    assert.equal(preview.status, 200)
    assert.equal((await preview.json() as { entitled: boolean }).entitled, false)
    assert.deepEqual(Object.keys(await (await request(record())).json() as object), ['approvalOnly'])
    assert.equal((await request(record() + '/export')).status, 402)
    assert.equal((await request('/enterprise/changes/export.csv')).status, 402)
  })

  it('offers only the current approval to eligible reviewers without history or exports', async () => {
    await h.admin`INSERT INTO entitlement_overrides
      (scope, scope_id, org_id, feature, value, reason, created_by_label)
      VALUES ('organization', ${org.orgId}, ${org.orgId}, 'change_record', 'false'::jsonb,
              'No change history for this team', 'ops@antifailure.test')`
    await put('admin')
    await publish()
    assert.equal(check().conclusion, 'action_required')
    for (const url of ['/enterprise/changes', '/enterprise/changes/export.csv', record() + '/export']) {
      assert.equal((await request(url)).status, 402)
    }
    assert.equal((await request(record(), member)).status, 402)
    api.pushedBefore.set(`${org.repository}@test`, [{ by: await githubId(admin), at: h.clock.now().toISOString() }])
    assert.equal((await request(record(), admin)).status, 402)
    api.pushedBefore.clear()
    assert.deepEqual(await (await request(record(), admin)).json(), {
      approvalOnly: { id, repository: org.repository, number: 1, headSha: head, baseRef: 'main', attempt: 1 },
    })
    assert.equal((await approve(member)).status, 403)
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await approve(admin)).status, 200)
    assert.equal(check().conclusion, 'success')
    assert.equal((await request(record(), admin)).status, 402)
  })

  it('uses the current role, never accepts a viewer and explains a refusal on the record', async () => {
    await put('owner')
    assert.equal((await approve(admin)).status, 403)
    await put('admin')
    assert.equal((await approve(member)).status, 403)
    assert.match(await (await request(record(), member)).text(), /requires an admin/)
    await put('member')
    assert.equal((await approve(viewer)).status, 403)
    await h.admin`UPDATE members SET role = 'viewer' WHERE user_id = ${member.userId}`
    assert.equal((await approve(member, { headSha: head, role: 'owner' })).status, 403)
    await h.admin`UPDATE members SET role = 'member' WHERE user_id = ${member.userId}`
    assert.equal((await approve(member)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  it('refuses an unknown author or reviewer even when a login is available', async () => {
    await hold()
    await h.admin`UPDATE pull_requests SET author_github_id = NULL WHERE id = ${id}`
    live().authorId = null
    const preview = await request(record())
    assert.equal(preview.status, 200)
    assert.deepEqual((await preview.json() as { review: unknown }).review, { headSha: head, attempt: 1, baseRef: 'main' })
    await denied(owner, 409, 'The author is unknown. Approval must wait until GitHub identifies the author.')
    live().authorId = 101
    await h.admin`UPDATE users SET github_id = NULL WHERE id = ${owner.userId}`
    await denied(owner, 403, 'A GitHub login is required to approve.')
  })

  it('identifies the author across renames before and after sign-in and allows the old login', async () => {
    await hold()
    const author = await githubId(owner)
    await h.admin`UPDATE pull_requests SET author_github_id = ${author}, author_login = 'old-login' WHERE id = ${id}`
    live().authorLogin = 'old-login'
    live().authorId = author
    const reason = 'Another person must approve your pull request.'
    await denied(owner, 403, reason)
    live().authorLogin = 'renamed-after-sign-in'
    await denied(owner, 403, reason)
    assert.ok((await (await request(record())).text()).includes(reason))
    await h.admin`UPDATE users SET github_login = 'OLD-LOGIN' WHERE id = ${admin.userId}`
    assert.equal((await approve(admin)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  const pushed = 'You pushed to this pull request, so another person must approve it.'
  it('checks both identities even when only GitHub knows the opener and pusher', async () => {
    await hold()
    await h.admin`UPDATE pull_requests SET author_github_id = NULL WHERE id = ${id}`
    live().authorId = await githubId(owner)
    api.headPushers.set(activity(), await githubId(admin))
    await denied(owner, 403, 'Another person must approve your pull request.')
    await denied(admin, 403, pushed)
    assert.equal((await approve(member)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  for (const late of [false, true]) {
    it(`keeps the sender of a ${late ? 'late' : 'fresh'} synchronize across an edit`, async () => {
      await hold()
      api.headPushers.delete(activity())
      const sender = await githubId(admin)
      assert.equal(await deliver('synchronize', { sender, late, author: await githubId(owner) }), 200)
      assert.equal(await deliver('edited', { author: await githubId(owner) }), 200)
      assert.ok((await (await request(record(), admin)).text()).includes(pushed))
      await denied(admin, 403, pushed)
      live().authorId = 101
      await denied(owner, 403, 'Another person must approve your pull request.')
      assert.equal((await approve(member)).status, 200)
      assert.equal(check().conclusion, 'success')
    })
  }

  it('refuses both pushers when the delivery and activity disagree', async () => {
    await hold()
    assert.equal(await deliver('synchronize', { sender: await githubId(admin) }), 200)
    api.headPushers.set(activity(), await githubId(owner))
    await denied(admin, 403, pushed)
    await denied(owner, 403, pushed)
    assert.equal((await approve(member)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  for (const by of ['a person', 'a bot']) {
    it(`still refuses an earlier pusher after ${by} pushes the new head`, async () => {
      await hold()
      assert.equal(await deliver('synchronize', { sender: await githubId(admin) }), 200)
      await denied(admin, 403, pushed)
      head = 'b'.repeat(40)
      const next = by === 'a bot' ? 9001 : await githubId(member)
      // Twice, as GitHub may send it, and each pusher is kept once.
      for (let i = 0; i < 2; i++) assert.equal(await deliver('synchronize', { sender: next }), 200)
      await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${id} AND head_sha = ${head}`
      await publish()
      const [row] = await h.admin`SELECT pusher_github_ids::text[] AS ids FROM pull_requests WHERE id = ${id}`
      assert.deepEqual(row!.ids, [String(await githubId(admin)), String(next)])
      assert.ok((await (await request(record(), admin)).text()).includes(pushed))
      await denied(admin, 403, pushed)
      if (by === 'a person') await denied(member, 403, pushed)
      assert.equal((await approve(owner)).status, 200)
      assert.equal(check().conclusion, 'success')
    })
  }

  it('stops counting a reviewer who pushed before the approved commit returned', async () => {
    await hold()
    assert.equal((await approve(admin)).status, 200)
    assert.equal(check().conclusion, 'success')
    assert.equal(await deliver('synchronize', { sha: '7'.repeat(40), sender: await githubId(admin) }), 200)
    assert.equal(await deliver('synchronize', { sender: 9001 }), 200)
    await publish()
    assert.equal(check().conclusion, 'action_required')
    const history = await (await request(record())).json() as { pullRequest: { approvals: { counts: boolean }[] } }
    assert.equal(history.pullRequest.approvals[0]!.counts, false)
    const file = (await (await request('/enterprise/changes/export.csv')).text()).split('\r\n')
    const at = file[0]!.split(',').indexOf('approvedBy')
    assert.deepEqual(file[1]!.slice(1, -1).split('","').slice(at, at + 3), ['', '', 'true'], file[1])
    await denied(admin, 403, pushed)
    assert.equal((await approve(owner)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  it('refuses the sender of a push that arrives after its commit was replaced', async () => {
    await hold()
    const old = head
    head = '7'.repeat(40)
    const delivery = deliver('synchronize', { sha: old, sender: await githubId(admin), late: true })
    live().head.sha = head
    assert.equal(await delivery, 200)
    api.headPushers.set(activity(), 102)
    await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${id} AND head_sha = ${head}`
    await publish()
    await denied(admin, 403, pushed)
    assert.equal((await approve(owner)).status, 200)
  })

  it('refuses somebody whose push only GitHub knows, from the day the pull request was opened', async () => {
    await hold()
    live().createdAt = '2026-01-02T00:00:00Z'
    api.pushedBefore.set(`${org.repository}@test`, [
      { by: await githubId(admin), at: '2026-01-02T00:00:01Z' }, { by: await githubId(member), at: '2026-01-01T00:00:00Z' },
    ])
    await denied(admin, 403, pushed)
    assert.equal((await approve(member)).status, 200)
  })

  it('forgets a pusher when an edit brings a different commit and no sender can vouch for it', async () => {
    await hold()
    assert.equal(await deliver('synchronize', { sender: await githubId(admin) }), 200)
    head = 'c'.repeat(40)
    assert.equal(await deliver('edited', { sender: await githubId(member) }), 200)
    await h.admin`INSERT INTO pr_generations (org_id, pull_request_id, head_sha, state, deadline_at)
      VALUES (${org.orgId}, ${id}, ${head}, 'passed', now())`
    await publish()
    const preview = await request(record())
    assert.equal(preview.status, 200)
    assert.deepEqual((await preview.json() as { review: unknown }).review, { headSha: head, attempt: 1, baseRef: 'main' })
    await denied(owner, 409, 'GitHub does not say who pushed this commit. Push once more, then approve.')
  })

  it('looks up the pusher in the head repository of a fork', async () => {
    await hold()
    const fork = 'test-fork/app'
    live().head.repository = fork
    await h.admin`UPDATE pull_requests SET from_fork = true, head_repository = ${fork} WHERE id = ${id}`
    api.headPushers.set(`${fork}@test:${head}`, await githubId(admin))
    await denied(admin, 403, pushed)
    assert.equal((await approve(owner)).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  it('ignores the sender of a late push when GitHub reports a different head', async () => {
    await hold()
    const old = head
    head = '9'.repeat(40)
    const delivery = deliver('synchronize', { sha: old, sender: await githubId(admin), late: true })
    // The harness records the payload before the handler asks for the current head.
    live().head.sha = head
    assert.equal(await delivery, 200)
    await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${id} AND head_sha = ${head}`
    await publish()
    await denied(owner, 409, 'GitHub does not say who pushed this commit. Push once more, then approve.')
  })

  it('refuses approval without a GitHub client', async () => {
    await hold()
    const offline = await startApi({ githubApi: null })
    try {
      const response = await offline.fetch(record() + '/approve', {
        method: 'POST', headers: {
          cookie: owner.cookie, 'x-antifailure-csrf': owner.csrfToken, 'content-type': 'application/json',
        },
        body: JSON.stringify({ headSha: head, baseRef: 'main', attempt: 1 }),
      })
      assert.equal(response.status, 409)
      assert.match(await response.text(), /GitHub could not be asked/)
      assert.equal(check().conclusion, 'action_required')
    } finally {
      await offline.close()
    }
  })

  it('stores nothing when GitHub cannot answer either question', async () => {
    await hold()
    const reason = 'GitHub could not be asked who wrote this change. Try again.'
    api.breakWith('offline')
    await denied(owner, 409, reason)
    api.revoke('contents: read')
    try {
      await denied(owner, 409, reason)
    } finally {
      api.grant('contents: read')
    }
    assert.equal((await h.admin`SELECT 1 FROM change_approvals WHERE pull_request_id = ${id}`).length, 0)
  })

  it('rejects early approval, then binds each approval to a head and attempt across all exports', async () => {
    await put('member')
    await h.admin`UPDATE pr_generations SET state = 'running' WHERE pull_request_id = ${id}`
    assert.equal((await approve()).status, 409)
    await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${id}`
    assert.equal((await approve(owner, { headSha: head, note: 'x'.repeat(501) })).status, 400)
    assert.equal((await approve(owner, { headSha: head, note: 'test-note' })).status, 200)
    await h.admin`UPDATE pr_generations SET attempt = 2, check_run_id = NULL WHERE pull_request_id = ${id}`
    await publish()
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await approve(owner, { headSha: head, attempt: 1 })).status, 409)
    assert.equal((await approve(owner, { attempt: undefined })).status, 400)
    assert.equal((await approve(owner, { attempt: 2 })).status, 200)
    const old = head
    head = 'd'.repeat(40)
    await openHead(head)
    await publish()
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await approve(owner, { headSha: old })).status, 409)
    assert.equal((await approve()).status, 200)
    const label = (await h.admin`SELECT label FROM change_approvals WHERE pull_request_id = ${id} LIMIT 1`)[0]!.label
    const file = await (await request('/enterprise/changes/export.csv')).text()
    assert.match(file.split('\r\n')[0]!, /approvedBy,approvedAt,waitingForApproval,baseRef$/)
    assert.ok(file.split('\r\n')[1]!.includes(`"${label}","20`) && !file.includes('test-note'), file)
    for (const url of [record(), record() + '/export', '/enterprise/changes']) {
      const res = await request(url)
      assert.equal(res.status, 200)
      const text = await res.text()
      assert.ok(text.includes('test-note') && text.includes(old) && text.includes(head), url)
      assert.equal((text.match(/approvedBy/g) ?? []).length, 3)
    }
  })

  // Wait for PostgreSQL to confirm the order before releasing the head.
  async function queued(steps: (() => Promise<number>)[]) {
    const started: Promise<number>[] = []
    await h.admin.begin(async tx => {
      const [holder] = await tx`SELECT pg_backend_pid() AS pid FROM pull_requests WHERE id = ${id} FOR UPDATE`
      for (const step of steps) {
        started.push(step())
        const until = performance.now() + 8000
        for (;;) {
          const [waiting] = await h.admin`
            WITH RECURSIVE blocked(pid) AS (
              SELECT pid FROM pg_stat_activity WHERE ${holder!.pid}::int = ANY(pg_blocking_pids(pid))
              UNION
              SELECT a.pid FROM pg_stat_activity a JOIN blocked b ON b.pid = ANY(pg_blocking_pids(a.pid))
            ) SELECT count(*) AS n FROM blocked`
          if (Number(waiting!.n) >= started.length) break
          assert.ok(performance.now() < until, 'the requests did not queue on the head lock')
        }
      }
    })
    return Promise.all(started)
  }

  it('holds a successful check on a new target and restores it on the approved target', async () => {
    await hold()
    assert.equal((await approve()).status, 200)
    assert.equal(check().conclusion, 'success')
    assert.equal(await deliver('edited', { base: 'release' }), 200)
    assert.equal(check().conclusion, 'action_required')
    const exported = await request(record() + '/export')
    assert.equal(exported.status, 200)
    const { pullRequest } = await exported.json() as {
      pullRequest: { baseRef: string; approvals: { baseRef: string }[] }
    }
    assert.equal(pullRequest.baseRef, 'release')
    assert.deepEqual(pullRequest.approvals.map(a => a.baseRef), ['main'])
    const file = await request('/enterprise/changes/export.csv')
    assert.equal(file.status, 200)
    const [columns, row] = (await file.text()).split('\r\n')
    assert.match(columns!, /,baseRef$/)
    assert.match(row!, /,"","","true","release"$/)
    assert.equal(await deliver('edited'), 200)
    assert.equal(check().conclusion, 'success')
  })

  it('rejects missing and stale targets, including changes GitHub has yet to deliver', async () => {
    await hold()
    assert.equal((await approve(owner, { baseRef: undefined })).status, 400)
    assert.equal(check().conclusion, 'action_required')
    live().head.sha = 'f'.repeat(40)
    await denied(owner, 409, 'The commit changed. Open the latest record.')
    live().head.sha = head
    live().base.ref = 'release'
    const reason = 'The target branch changed. Open the latest record.'
    await denied(owner, 409, reason)
    assert.equal(await deliver('edited', { base: 'release' }), 200)
    await denied(owner, 409, reason)
    assert.equal((await approve(owner, { baseRef: 'release' })).status, 200)
    assert.equal(check().conclusion, 'success')
    assert.equal(await deliver('edited'), 200)
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await approve()).status, 200)
    assert.equal(check().conclusion, 'success')
    const rows = await h.admin`SELECT base_ref FROM change_approvals WHERE pull_request_id = ${id} ORDER BY base_ref`
    assert.deepEqual(rows.map(row => row.base_ref), ['main', 'release'])
  })

  for (const editFirst of [true, false]) {
    it(`queues the ${editFirst ? 'retarget' : 'approval'} first on the head lock`, async () => {
      await hold()
      const edit = () => deliver('edited', { base: 'release' })
      const review = async () => {
        // GitHub can still answer with the old target while the edit waits.
        if (editFirst) live().base.ref = 'main'
        return (await approve()).status
      }
      const results = await queued(editFirst ? [edit, review] : [review, edit])
      assert.deepEqual(results, editFirst ? [200, 409] : [200, 200])
      assert.equal(check().conclusion, 'action_required')
      const rows = await h.admin`SELECT base_ref FROM change_approvals WHERE pull_request_id = ${id}`
      assert.deepEqual(rows.map(row => row.base_ref), editFirst ? [] : ['main'])
      live().base.ref = 'release'
      assert.equal((await approve(owner, { baseRef: 'release' })).status, 200)
      assert.equal(check().conclusion, 'success')
    })
  }

  async function secondPassed() {
    assert.equal(await deliver('opened', { number: 12 }), 200)
    const [second] = await h.admin`SELECT id FROM pull_requests WHERE repository_id = ${org.repoId} AND number = 12`
    await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${second!.id}`
    api.headPushers.set(`${org.repository}@second:${head}`, 103)
    await republishCurrent(deps(), org.orgId, second!.id)
    return second!.id as string
  }

  /** The run each pull request at this commit has now, with what GitHub shows. */
  async function runs() {
    const rows = await h.admin`SELECT g.pull_request_id AS pr, g.check_run_id::text AS id
      FROM pr_generations g JOIN pull_requests p ON p.id = g.pull_request_id
      WHERE p.repository_id = ${org.repoId} AND g.head_sha = ${head} ORDER BY p.number`
    return rows.map(row => ({ pr: row.pr as string, ...api.checks.find(run => run.id === Number(row.id))! }))
  }

  it('holds a draft for its own approval, so it is not green when it stops being one', async () => {
    await put('admin')
    await h.admin`UPDATE pull_requests SET draft = true WHERE id = ${id}`
    await publish()
    assert.equal(check().conclusion, 'action_required')
  })

  it('keeps both checks held until both approve and holds both again on a new attempt', async () => {
    await hold()
    const first = check()
    const secondId = await secondPassed()
    const second = check()
    assert.notEqual(first.id, second.id)
    assert.equal(first.conclusion, 'action_required')
    assert.equal(second.conclusion, 'action_required')
    assert.equal((await approve()).status, 200)
    assert.equal(first.conclusion, 'action_required')
    assert.match(first.output.summary, /Pull request #12 has the same commit.*until #12 is approved or closed/)
    assert.equal(second.conclusion, 'action_required')
    const response = await request('/enterprise/changes/' + secondId + '/approve', admin, 'POST',
      { headSha: head, baseRef: 'main', attempt: 1 })
    assert.equal(response.status, 200)
    // Both pull requests get a run of their own that is newer than every held one.
    const released = await runs()
    assert.deepEqual(released.map(run => run.conclusion), ['success', 'success'])
    assert.equal(check().conclusion, 'success')
    const last = released.find(run => run.pr === secondId)!
    assert.equal(await webhook('check_run', org.repository, {
      action: 'rerequested', check_run: { id: last.id, head_sha: head },
    }), 200)
    assert.notEqual(check().id, last.id)
    await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${secondId} AND attempt = 2`
    await republishCurrent(deps(), org.orgId, secondId)
    const again = await runs()
    assert.deepEqual(again.map(run => run.conclusion), ['action_required', 'action_required'])
    assert.match(again.find(run => run.pr === id)!.output.summary, /#12/)
    assert.equal(check().conclusion, 'action_required')
  })

  it('publishes a newer hold after the sibling with the latest success closes', async () => {
    await hold()
    const secondId = await secondPassed()
    assert.equal((await approve()).status, 200)
    assert.equal((await request('/enterprise/changes/' + secondId + '/approve', admin, 'POST',
      { headSha: head, baseRef: 'main', attempt: 1 })).status, 200)
    const latest = check()
    assert.equal(latest.conclusion, 'success')
    const newest = (await runs()).find(run => run.id === latest.id)!
    const number = newest.pr === id ? 1 : 12
    assert.equal(await deliver('closed', { number }), 200)
    assert.equal(await deliver('edited', { number: number === 1 ? 12 : 1, base: 'release' }), 200)
    assert.equal(check().conclusion, 'action_required')
    assert.notEqual(check().id, latest.id)
  })

  it('counts both failed releases and the sweeper retries each check', async () => {
    await hold()
    const first = check()
    const secondId = await secondPassed()
    const second = check()
    assert.equal((await approve()).status, 200)
    api.revoke('checks: write')
    try {
      const response = await request('/enterprise/changes/' + secondId + '/approve', admin, 'POST',
        { headSha: head, baseRef: 'main', attempt: 1 })
      assert.equal(response.status, 200)
      assert.equal((await response.json() as { pending: number }).pending, 2)
      assert.equal(first.conclusion, 'action_required')
      assert.equal(second.conclusion, 'action_required')
    } finally {
      api.grant('checks: write')
    }
    h.clock.advance(301_000)
    await sweepHeldChecks(deps())
    assert.deepEqual((await runs()).map(run => run.conclusion), ['success', 'success'])
    assert.equal(check().conclusion, 'success')
  })

  for (const action of ['closed', 'synchronize']) {
    it(`holds an approved check when another request opens and releases it on ${action}`, async () => {
      await hold()
      const first = check()
      assert.equal((await approve()).status, 200)
      assert.equal(first.conclusion, 'success')
      assert.equal(await deliver('opened', { number: 12 }), 200)
      const held = (await runs()).find(run => run.pr === id)!
      assert.equal(held.conclusion, 'action_required')
      assert.match(held.output.summary, /#12/)
      assert.equal(await deliver(action, { number: 12, sha: action === 'synchronize' ? 'a'.repeat(40) : head }), 200)
      // GitHub counts the newest run, and the other request left one behind.
      assert.equal(check().conclusion, 'success')
      assert.notEqual(check().id, held.id)
    })
  }

  it('holds an approved check when news of another request arrives late', async () => {
    await hold()
    const first = check()
    assert.equal((await approve()).status, 200)
    assert.equal(await deliver('opened', { number: 12 }), 200)
    assert.equal(await deliver('closed', { number: 12 }), 200)
    assert.equal(check().conclusion, 'success')
    assert.equal(await deliver('reopened', { number: 12, late: true }), 200)
    const current = (await runs()).find(run => run.pr === id)!
    assert.notEqual(current.id, first.id)
    assert.equal(current.conclusion, 'action_required')
    assert.match(current.output.summary, /#12/)
  })

  it('an operator acting as the owner cannot approve or change the rule', async () => {
    await hold()
    const [operator] = await h.admin`INSERT INTO admin_users (email, name, role)
      VALUES (${'test-' + id + '@example.test'}, 'Test operator', 'support') RETURNING id`
    const [entry] = await h.admin`INSERT INTO admin_audit_entries
      (actor_label, action, target_type, origin, entry_hash) VALUES ('test', 'test', 'test', 'test', 'test') RETURNING seq`
    await h.admin`UPDATE sessions SET impersonated_by = ${operator!.id}, impersonator_label = 'test-operator', impersonation_reason = 'test',
      impersonation_audit_seq = ${entry!.seq} WHERE user_id = ${owner.userId}`
    assert.equal((await request(record())).status, 200)
    for (const response of [await approve(), await put('admin')]) {
      assert.equal(response.status, 403)
      assert.match(await response.text(), /Sign in with your own account/)
    }
    await h.admin`DELETE FROM sessions WHERE impersonated_by = ${operator!.id}`
    await h.admin`DELETE FROM admin_audit_entries WHERE seq = ${entry!.seq}`
    await h.admin`DELETE FROM admin_users WHERE id = ${operator!.id}`
    assert.equal(check().conclusion, 'action_required')
  })

  it('a sibling without a run waits, and the lowest waiting number appears first', async () => {
    await hold()
    const first = check()
    assert.equal((await approve()).status, 200)
    for (const number of [12, 7]) {
      assert.equal(await deliver('edited', { number }), 200)
      assert.equal(first.conclusion, 'action_required')
      assert.ok(first.output.summary.includes('#' + number))
    }
    assert.equal(await deliver('closed', { number: 7 }), 200)
    assert.equal(first.conclusion, 'action_required')
    assert.match(first.output.summary, /#12/)
  })

  it('blocks an approved sibling while a new draft has no run to approve', async () => {
    await hold()
    assert.equal((await approve()).status, 200)
    assert.equal(await deliver('opened', { number: 12, draft: true }), 200)
    assert.equal(check().conclusion, 'action_required')
    assert.match(check().output.summary, /#12/)
    await publish()
    assert.equal(check().conclusion, 'action_required')
    assert.equal(await deliver('closed', { number: 12 }), 200)
    assert.equal(check().conclusion, 'success')
  })

  it('holds both checks through draft retargeting, republication and readiness', async () => {
    await hold()
    const secondId = await secondPassed()
    assert.equal((await approve()).status, 200)
    const approveSecond = (baseRef: string) => request('/enterprise/changes/' + secondId + '/approve',
      admin, 'POST', { headSha: head, baseRef, attempt: 1 })
    assert.equal((await approveSecond('main')).status, 200)
    assert.equal(await deliver('converted_to_draft', { number: 12 }), 200)
    assert.equal(check().conclusion, 'success')
    assert.equal(await deliver('edited', { number: 12, draft: true, base: 'release' }), 200)
    const bothHeld = async () => {
      assert.deepEqual((await runs()).map(run => run.conclusion), ['action_required', 'action_required'])
      assert.equal(check().conclusion, 'action_required')
    }
    await bothHeld()
    await republishCurrent(deps(), org.orgId, secondId)
    await bothHeld()
    assert.equal(await deliver('ready_for_review', { number: 12, base: 'release' }), 200)
    await bothHeld()
    assert.equal(await deliver('converted_to_draft', { number: 12, base: 'release' }), 200)
    await bothHeld()
    assert.equal(await deliver('closed', { number: 1 }), 200)
    assert.equal(check().conclusion, 'action_required')
    assert.equal(await deliver('ready_for_review', { number: 12, base: 'release' }), 200)
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await approveSecond('release')).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  it('ignores pull requests in another repository', async () => {
    await hold()
    assert.equal((await approve()).status, 200)
    const first = check()
    const updates = first.updates
    const repository = org.slug + '/other'
    await h.admin`INSERT INTO repositories (org_id, full_name) VALUES (${org.orgId}, ${repository})`
    assert.equal(await deliver('opened', { number: 13, repository }), 200)
    assert.equal(first.conclusion, 'success')
    assert.equal(first.updates, updates)
    await publish()
    assert.equal(first.conclusion, 'success')
  })

  it('leaves the first check untouched when the rule is off', async () => {
    await publish()
    const first = check()
    const updates = first.updates
    assert.equal(await deliver('opened', { number: 12 }), 200)
    assert.equal(first.conclusion, 'success')
    assert.equal(first.updates, updates)
  })

  it('retries the first hold after check writing becomes available', async () => {
    await put('admin')
    api.revoke('checks: write')
    try {
      await publish()
    } finally {
      api.grant('checks: write')
    }
    h.clock.advance(5 * 60_000)
    await sweepHeldChecks(deps())
    assert.equal(check().conclusion, 'action_required')
  })

  it('asks for a retry when GitHub refuses a new hold', async () => {
    await hold()
    assert.equal((await approve()).status, 200)
    api.revoke('checks: write')
    try {
      assert.equal(await deliver('edited', { base: 'release' }), 500)
      assert.equal(check().conclusion, 'success')
    } finally {
      api.grant('checks: write')
    }
    assert.equal(await deliver('edited', { base: 'release', late: true }), 200)
    assert.equal(check().conclusion, 'action_required')
  })

  for (const pushFirst of [true, false]) {
    it(`a push and an approval together, ${pushFirst ? 'push' : 'approval'} first`, async () => {
      await put('member')
      await publish()
      const next = 'e'.repeat(40)
      const push = async () => { await openHead(next); return 200 }
      const review = async () => (await approve()).status
      const results = await queued(pushFirst ? [push, review] : [review, push])
      assert.deepEqual(results, pushFirst ? [200, 409] : [200, 200])
      const rows = await h.admin`SELECT head_sha FROM change_approvals WHERE pull_request_id = ${id}`
      assert.deepEqual(rows.map(row => row.head_sha), pushFirst ? [] : [head])
      head = next
      await publish()
      assert.equal(check().conclusion, 'action_required')
    })
  }

  it('an approval queued behind a passing report sees the committed result', async () => {
    await put('member')
    await h.admin`UPDATE pr_generations SET state = 'running' WHERE pull_request_id = ${id}`
    const results = await queued([
      async () => {
        await h.admin.begin(async tx => {
          await tx`SELECT id FROM pull_requests WHERE id = ${id} FOR UPDATE`
          await tx`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${id}`
        })
        return 200
      },
      async () => (await approve(member)).status,
    ])
    assert.deepEqual(results, [200, 200])
    assert.equal(check().conclusion, 'success')
  })

  it('closing a request keeps it out of the release and approval paths', async () => {
    await put('admin')
    await publish()
    await h.admin`UPDATE pull_requests SET state = 'closed' WHERE id = ${id}`
    assert.equal((await approve()).status, 409)
    await request(path, owner, 'PUT', { enabled: false })
    await sweepHeldChecks(deps())
    assert.equal(check().conclusion, 'action_required')
  })

  it('keeps a held check visible until GitHub accepts the saved approval', async () => {
    await put('member')
    await publish()
    api.revoke('checks: write')
    try {
      const response = await approve()
      assert.equal(response.status, 200)
      assert.equal((await response.json() as { pending: number }).pending, 1)
      assert.equal(check().conclusion, 'action_required')
    } finally {
      api.grant('checks: write')
    }
    await sweepHeldChecks(deps())
    assert.equal(check().conclusion, 'success')
  })

  it('an approval stops counting when the rule is raised, and a second person can approve', async () => {
    await hold()
    assert.equal((await approve(member)).status, 200)
    assert.equal(check().conclusion, 'success')

    assert.equal((await put('owner')).status, 200)
    assert.equal(check().conclusion, 'action_required')
    const read = async () => (await (await request(record())).json() as {
      pullRequest: { approvals: { label: string; counts: boolean }[] } }).pullRequest.approvals.map(a => a.counts)
    assert.deepEqual(await read(), [false])
    await denied(member, 403, 'Approval requires an owner.')
    assert.equal((await approve(owner)).status, 200)
    assert.equal(check().conclusion, 'success')
    assert.deepEqual(await read(), [true, false])

    // Lowered again, the first approval is enough by itself.
    await h.admin`DELETE FROM change_approvals WHERE approved_by = ${owner.userId}`
    await publish()
    assert.equal(check().conclusion, 'action_required')
    assert.equal((await put('member')).status, 200)
    assert.equal(check().conclusion, 'success')
  })

  for (const [what, end] of Object.entries({
    removed: () => h.admin`DELETE FROM members WHERE org_id = ${org.orgId} AND user_id = ${admin.userId}`,
    demoted: () => h.admin`UPDATE members SET role = 'member' WHERE org_id = ${org.orgId} AND user_id = ${admin.userId}`,
    suspended: () => h.admin`UPDATE users SET suspended_at = now() WHERE id = ${admin.userId}`,
    deleted: () => h.admin`UPDATE change_approvals SET approved_by = NULL WHERE approved_by = ${admin.userId}`,
  })) {
    it(`an approval stops counting once the approver is ${what}`, async () => {
      assert.equal((await put('admin')).status, 200)
      await publish()
      assert.equal((await approve(admin)).status, 200)
      await publish()
      assert.equal(check().conclusion, 'success')
      const calls = api.calls.length
      h.clock.advance(301_000)
      await sweepHeldChecks(deps())
      assert.equal(api.calls.length, calls, 'an approval that still counts is left alone')
      await end()
      await sweepHeldChecks(deps())
      assert.equal(check().conclusion, 'success', 'revisited every five minutes')
      h.clock.advance(301_000)
      await sweepHeldChecks(deps())
      assert.equal(check().conclusion, 'action_required')
      assert.equal((await approve(owner)).status, 200)
      assert.equal(check().conclusion, 'success')
    })
  }

  it('only an owner lowers or ends a rule that asks for an owner', async () => {
    const rule = async () => {
      const [row] = await h.admin`SELECT enabled, required_role FROM merge_rules WHERE org_id = ${org.orgId}`
      return [row!.enabled, row!.required_role]
    }
    assert.equal((await put('admin', admin)).status, 200)
    assert.equal((await put('owner', admin)).status, 200)
    for (const body of [{ enabled: false }, { enabled: false, requiredRole: 'member' }, { enabled: true, requiredRole: 'admin' }]) {
      const response = await request(path, admin, 'PUT', body)
      assert.equal(response.status, 403)
      assert.match(await response.text(), /Only an owner can lower this rule or turn it off/)
      assert.deepEqual(await rule(), [true, 'owner'])
    }
    assert.equal((await put('owner', admin)).status, 200)
    // The role that counts is the one in the database, inside the same transaction.
    await h.admin`UPDATE members SET role = 'owner' WHERE org_id = ${org.orgId} AND user_id = ${admin.userId}`
    assert.equal((await put('admin', admin)).status, 200)
    await h.admin`UPDATE members SET role = 'admin' WHERE org_id = ${org.orgId} AND user_id = ${admin.userId}`
    assert.equal((await put('member', admin)).status, 200)
    assert.equal((await put('owner')).status, 200)
    assert.equal((await request(path, owner, 'PUT', { enabled: false })).status, 200)
    // A rule that is off asks for nothing.
    assert.equal((await put('member', admin)).status, 200)
    const audit = await h.admin`SELECT detail FROM audit_entries
      WHERE org_id = ${org.orgId} AND action = 'merge_rule.updated' ORDER BY seq`
    assert.deepEqual(audit.map(a => [a.detail.after.enabled, a.detail.after.requiredRole]), [
      [true, 'admin'], [true, 'owner'], [true, 'owner'], [true, 'admin'], [true, 'member'],
      [true, 'owner'], [false, 'owner'], [true, 'member'],
    ])
  })

  it('isolates rules and approvals and leaves report writes to GitHub', async () => {
    await put('owner')
    await approve()
    const other = await seedOrg(h.admin, 'test-outside')
    const outside = await signInAs(h, other, 'owner')
    try {
      await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${other.orgId}`
      assert.equal((await (await request(path, outside)).json() as { enabled: boolean }).enabled, false)
      await put('member', outside)
      await h.pool.withGitHubAccount(org.slug, async db => {
        const rows = await db.execute(sql`SELECT org_id FROM merge_rules`)
        assert.deepEqual(rows.map(row => row.org_id), [org.orgId])
        assert.equal((await db.execute(sql`SELECT 1 FROM change_approvals`)).length, 1)
      })
      assert.equal((await approve(outside)).status, 404)
      await h.pool.withTenant({ orgId: other.orgId }, async db => {
        assert.equal((await db.execute(sql`SELECT * FROM change_approvals`)).length, 0)
      })
      await assert.rejects(h.pool.withTenant({ orgId: org.orgId }, async db => {
        await db.execute(sql`UPDATE pr_generations SET state = 'failed' WHERE pull_request_id = ${id}`)
      }))
    } finally {
      await dropOrg(h.admin, other.orgId)
      await h.admin`DELETE FROM users WHERE id = ${outside.userId}`
    }
  })

  for (const cause of ['off', 'free', 'expired']) {
    it('releases a held check when the rule becomes ' + cause, async () => {
      await put('owner')
      await publish()
      assert.equal(check().conclusion, 'action_required')
      if (cause === 'off') {
        assert.equal((await request(path, owner, 'PUT', { enabled: false })).status, 200)
      } else {
        if (cause === 'free') {
          await h.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
        } else {
          gate.claims = { ...claims, expiresAt: new Date('2000-01-01') }
          assert.equal((await request(path)).status, 402)
        }
        await sweepHeldChecks(deps())
      }
      assert.equal(check().conclusion, 'success')
    })
  }
})
