// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { clearExtensions, registerExtension, setPermissionResolver } from '@antifailure/api'
import {
  available, dropOrg, seedOrg, signInAs, signInWithNoOrganization, startApi,
  type ApiHarness, type Org, type SignedIn,
} from '../../../../web/apps/api/test/harness.ts'
import { gatedByLicence, type GateOptions } from '../../server/src/gate.ts'
import { recordExtension } from '../src/routes.ts'
import { csv } from '../src/changes.ts'

it('quotes formula prefixes even when the cell needs CSV quoting too', () => {
  for (const prefix of ['=', '+', '-', '@', '\t', '\r']) {
    assert.ok(csv([{ id: 'test', updatedAt: '', title: prefix + 'a,"b' }]).includes(`"'${prefix}a,""b"`))
  }
})

describe('change records', { skip: await available() ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let other: Org
  let owner: SignedIn
  let viewer: SignedIn
  let outside: SignedIn
  const gate: GateOptions = { org: 'test', now: () => h.clock.now(), claims: {
    id: 'test', org: 'test', features: [], seats: 0, plan: 'enterprise', graceDays: 1,
    issuedAt: null, expiresAt: new Date('2099-01-01'), trial: false, keyId: 'test',
  } }
  const prefix = randomUUID().slice(0, -1)
  const first = prefix + '2'
  const second = prefix + '1'
  const users: string[] = []

  before(async () => {
    clearExtensions()
    registerExtension(gatedByLicence(recordExtension({
      get pool() { return h.pool }, get clock() { return h.clock },
    }), gate))
    h = await startApi()
    org = await seedOrg(h.admin, 'test-record')
    other = await seedOrg(h.admin, 'test-empty')
    await h.admin`UPDATE organizations SET plan = 'team' WHERE id IN (${org.orgId}, ${other.orgId})`
    owner = await signInAs(h, org, 'owner')
    viewer = await signInAs(h, org, 'viewer')
    outside = await signInAs(h, other, 'owner')
    users.push(owner.userId, viewer.userId, outside.userId)
    await h.admin`INSERT INTO pull_requests
      (id, org_id, repository_id, number, title, head_sha, head_ref, base_ref, head_repository,
       author_login, updated_at, approved_by, approved_sha, approved_at, from_fork)
      VALUES
      (${first}, ${org.orgId}, ${org.repoId}, 12, '=50%_off', 'abc123', 'sale', 'main', 'test-fork/app',
        'test-dev', '2026-01-02 10:00:00.000123Z', 'test-review', 'abc123', now(), true),
      (${second}, ${org.orgId}, ${org.repoId}, 13, 'Older', 'fff', 'other', 'main', ${org.repository},
        null, '2026-01-02 10:00:00.000123Z', null, null, null, false)`
    await h.admin`INSERT INTO pr_generations
      (org_id, pull_request_id, head_sha, state, deadline_at, queued_at, finished_at, verdict)
      VALUES (${org.orgId}, ${first}, 'abc123', 'failed', now(), now(), now(),
        '{"facts":{"answer":"not_ready","data":{},"ran":[null,{"name":"Buy","result":"fail","kind":"workflow"}],"broke":[{"title":"Buy","level":"fail"}],"notChecked":[]}}'),
      (${org.orgId}, ${first}, 'old', 'passed', now(), now() - interval '1 hour', now(), '{"markdown":"old report"}')`
  })

  after(async () => {
    clearExtensions()
    setPermissionResolver(null)
    for (const tenant of [org, other]) if (tenant) await dropOrg(h.admin, tenant.orgId)
    for (const id of users) await h.admin`DELETE FROM users WHERE id = ${id}`
    if (h) await h.close()
  })

  function get(path = '', who = owner) {
    h.clock.advance(2500)
    return h.fetch('/enterprise/changes' + path, { headers: { cookie: who.cookie } })
  }

  async function listAt(path: string, who = owner) {
    const res = await get(path, who)
    assert.equal(res.status, 200)
    return await res.json() as { rows: { id: string; broke: number }[]; next: string | null }
  }

  it('requires a session, an organization and an honoured licence with no named feature', async () => {
    assert.equal((await h.fetch('/enterprise/changes')).status, 401)
    const unassigned = await signInWithNoOrganization(h)
    users.push(unassigned.userId)
    assert.equal((await get('', unassigned)).status, 403)
    const claims = gate.claims
    gate.claims = null
    try {
      for (const path of ['', '/export.csv', '/' + first, '/' + first + '/export']) {
        assert.equal((await get(path)).status, 402)
      }
    } finally { gate.claims = claims }
    assert.equal((await get()).status, 200)
  })

  it('isolates all four reads', async () => {
    assert.deepEqual((await listAt('', outside)).rows, [])
    for (const suffix of ['', '/export']) {
      const res = await get('/' + first + suffix, outside)
      assert.equal(res.status, 404)
      assert.ok(!(await res.text()).includes(first))
    }
    const file = await get('/export.csv', outside)
    assert.equal(file.status, 200)
    assert.equal((await file.text()).trim().split('\n').length, 1)
  })

  it('searches literal text and commit history and pages over equal microseconds', async () => {
    for (const q of ['sale', 'test-dev', '#12', '%', '_', 'abc', 'old', '50%_off']) {
      const { rows } = await listAt('?q=' + encodeURIComponent(q) + '&result=failed')
      assert.deepEqual(rows.map((r: { id: string }) => r.id), [first], q)
    }
    for (const q of ['%', '_', 'bc123']) {
      const { rows } = await listAt('?q=' + encodeURIComponent(q))
      assert.equal(rows.length, q === 'bc123' ? 0 : 1)
    }
    const a = await listAt('?limit=1&from=2026-01-02&to=2026-01-02&state=open&repository=' + org.repository)
    assert.equal(a.rows[0]?.id, first)
    assert.equal(a.rows[0]?.broke, 1)
    assert.ok(a.next)
    const b = await listAt('?limit=1&cursor=' + encodeURIComponent(a.next))
    assert.equal(b.rows[0]?.id, second)
    assert.equal(b.next, null)
    for (const path of ['?limit=0', '?limit=101', '?state=no', '?result=no', '?from=2026-02-30',
      '?cursor=no', '?from=2026-01-02&to=2026-01-01', '/bad']) {
      assert.equal((await get(path)).status, 400, path)
    }
  })

  it('a free preview cannot be aimed at another record', async () => {
    const { next } = await listAt('?limit=1')
    assert.ok(next)
    await h.admin`UPDATE organizations SET plan = 'free' WHERE id = ${org.orgId}`
    // Newer, and still waiting for its first result.
    await h.admin`UPDATE pull_requests SET updated_at = '2026-01-03' WHERE id = ${second}`
    try {
      const res = await get('?q=Older&cursor=' + encodeURIComponent(next))
      assert.equal(res.status, 200)
      const data = await res.json() as {
        entitled: boolean; total: number; broke: number
        latest: { pullRequest: { id: string }; commits: unknown[] }
      }
      assert.deepEqual(Object.keys(data).sort(), ['broke', 'entitled', 'latest', 'total'])
      assert.equal(data.entitled, false)
      assert.equal(data.total, 1, 'a change with no result was counted as checked')
      assert.equal(data.broke, 1)
      assert.equal(data.latest.pullRequest.id, first)
      assert.equal(data.latest.commits.length, 2)
      assert.ok(!JSON.stringify(data).includes(second))
      assert.ok(!JSON.stringify(data).includes('Older'))
      for (const path of ['/export.csv', '/' + first, '/' + second + '/export']) {
        assert.equal((await get(path)).status, 402)
      }
    } finally {
      await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
      await h.admin`UPDATE pull_requests SET updated_at = '2026-01-02 10:00:00.000123Z' WHERE id = ${second}`
    }
  })

  it('says how many earlier commits failed, and never counts the current one', async () => {
    const failures = async () => (await listAt('?q=%2312')).rows.map((row) => (row as { failedEarlier?: number }).failedEarlier)
    assert.deepEqual(await failures(), [0])
    await h.admin`UPDATE pr_generations SET state = 'failed' WHERE pull_request_id = ${first} AND head_sha = 'old'`
    try {
      assert.deepEqual(await failures(), [1])
    } finally {
      await h.admin`UPDATE pr_generations SET state = 'passed' WHERE pull_request_id = ${first} AND head_sha = 'old'`
    }
  })

  it('checks permission, exports the current approval and old report, and audits both files', async () => {
    assert.equal((await get('/' + first, viewer)).status, 200)
    for (const path of ['/export.csv', '/' + first + '/export']) assert.equal((await get(path, viewer)).status, 403)
    const json = await get('/' + first + '/export')
    assert.match(json.headers.get('content-disposition') ?? '', /attachment/)
    const body = await json.json() as {
      exportedBy: { userId: string }; version: number; approval: { approved_by: string }
      commits: [{ facts: { ran: unknown[]; cut: boolean } }, { facts: null; markdown: string }]
    }
    assert.equal(body.commits[0].facts.cut, true)
    assert.equal(body.exportedBy.userId, owner.userId)
    assert.equal(body.version, 1)
    assert.equal(body.approval.approved_by, 'test-review')
    assert.equal(body.commits[0].facts.ran.length, 1)
    assert.equal(body.commits[1].facts, null)
    assert.equal(body.commits[1].markdown, 'old report')
    setPermissionResolver(req => req.userId === viewer.userId && req.permission === 'data.export')
    try {
      const file = await get('/export.csv?q=%2312', viewer)
      assert.equal(file.headers.get('x-antifailure-truncated'), 'false')
      const contents = await file.text()
      assert.match(contents, /"'=50%_off"/)
      assert.ok(!contents.includes(second))
    } finally { setPermissionResolver(null) }
    const rows = await h.admin`SELECT detail->>'format' AS format FROM audit_entries
      WHERE org_id = ${org.orgId} AND action = 'changes.exported' ORDER BY seq`
    assert.deepEqual(rows.map(row => row.format), ['json', 'csv'])
  })

  it('keeps records closed on a plane sold to one plan, and leaves the exports open', async () => {
    const gated = await startApi({ hostedRequiredPlan: 'enterprise' })
    const status = async (h: ApiHarness, path: string) => (
      await h.fetch('/enterprise/changes' + path, { headers: { cookie: owner.cookie } })).status
    const views = ['', '/' + first]
    const files = ['/export.csv', '/' + first + '/export']
    try {
      for (const [plan, open, sold, download] of [
        // Free opens its newest record in the list. A plane sold to Enterprise opens none.
        ['free', [200, 402], [402, 402], [402, 402]],
        ['team', [200, 200], [402, 402], [200, 200]],
        ['enterprise', [200, 200], [200, 200], [200, 200]],
      ] as const) {
        await h.admin`UPDATE organizations SET plan = ${plan} WHERE id = ${org.orgId}`
        h.clock.advance(5000)
        gated.clock.advance(5000)
        for (const [i, path] of views.entries()) {
          assert.equal(await status(h, path), open[i], plan + ' ' + path)
          assert.equal(await status(gated, path), sold[i], plan + ' gated ' + path)
        }
        for (const [i, path] of files.entries()) {
          assert.equal(await status(gated, path), download[i], plan + ' gated ' + path)
        }
      }
    } finally {
      await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${org.orgId}`
      await gated.close()
    }
  })

  it('shows the problems the target branch had too, outside what broke', async () => {
    const [before] = await h.admin`SELECT verdict FROM pr_generations WHERE pull_request_id = ${first} AND head_sha = 'abc123'`
    await h.admin`UPDATE pr_generations SET verdict = jsonb_set(verdict, '{facts,older}', '[{"title":"No label","count":2}]')
      WHERE pull_request_id = ${first} AND head_sha = 'abc123'`
    try {
      const body = await (await get('/' + first)).json() as {
        pullRequest: { broke: number }; commits: [{ facts: { older: unknown[]; broke: unknown[] } }]
      }
      assert.deepEqual(body.commits[0].facts.older, [{ title: 'No label', count: 2 }])
      assert.equal(body.commits[0].facts.broke.length, 1)
      assert.equal(body.pullRequest.broke, 1)
    } finally {
      await h.admin`UPDATE pr_generations SET verdict = ${h.admin.json(before!.verdict)}
        WHERE pull_request_id = ${first} AND head_sha = 'abc123'`
    }
  })

  it('shows no preview when the organization has no changes', async () => {
    await h.admin`UPDATE organizations SET plan = 'free' WHERE id = ${other.orgId}`
    try {
      const res = await get('', outside)
      assert.deepEqual(await res.json(), { entitled: false, total: 0, broke: 0, latest: null })
    } finally {
      await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${other.orgId}`
    }
  })

  it('reports a truncated CSV only when there is another match', async () => {
    const bulk = await seedOrg(h.admin, 'test-record-export')
    try {
      const user = await signInAs(h, bulk, 'owner')
      users.push(user.userId)
      await h.admin`UPDATE organizations SET plan = 'team' WHERE id = ${bulk.orgId}`
      await h.admin`INSERT INTO pull_requests
        (org_id, repository_id, number, head_sha, head_ref, base_ref, head_repository, state)
        SELECT ${bulk.orgId}, ${bulk.repoId}, n, n::text, 'test', 'main', ${bulk.repository},
          CASE WHEN n = 1 THEN 'closed' ELSE 'open' END FROM generate_series(1, 10001) AS n`
      for (const filter of ['', '?state=open']) {
        const file = await get('/export.csv' + filter, user)
        assert.equal(file.headers.get('x-antifailure-truncated'), String(!filter))
        assert.equal((await file.text()).trim().split('\n').length, 10001)
      }
    } finally { await dropOrg(h.admin, bulk.orgId) }
  })
})
