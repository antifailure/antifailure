// A page that starts past the end of everything.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// A provider pages until a page comes back short, and a provider with a bug
// asks for a page nobody has. Both are requests this server has an honest
// answer to: no resources, and the real total. The cases here ask for pages
// further out than a database offset can express.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { pageFrom } from '../src/scim.ts'
import { available, dropTenant, seedTenant, start, user, type Harness, type Tenant } from './harness.ts'

const hasDatabase = await available()

describe('reading the page a list request asks for', () => {
  it('keeps startIndex a whole number a database offset can hold', () => {
    for (const asked of ['1e30', '9007199254740993', '99999999999999999999999', 'Infinity']) {
      const page = pageFrom(new URLSearchParams({ startIndex: asked }))
      assert.ok(
        Number.isSafeInteger(page.startIndex) && page.startIndex >= 1,
        `startIndex=${asked} became ${String(page.startIndex)}, which is not a row position`,
      )
    }
  })

  it('takes a startIndex too large for a number as a page past the end, not the first page', () => {
    for (const asked of ['Infinity', '1e400', '1e30']) {
      assert.equal(
        pageFrom(new URLSearchParams({ startIndex: asked })).startIndex,
        Number.MAX_SAFE_INTEGER,
        `startIndex=${asked} was read as a page nearer the start`,
      )
    }
  })

  it('leaves an ordinary page exactly as asked', () => {
    assert.deepEqual(pageFrom(new URLSearchParams({ startIndex: '201', count: '50' })), { startIndex: 201, count: 50 })
    assert.deepEqual(pageFrom(new URLSearchParams()), { startIndex: 1, count: 100 })
    assert.deepEqual(pageFrom(new URLSearchParams({ count: '5000' })), { startIndex: 1, count: 200 })
  })
})

describe(
  'SCIM lists asked for a page past the end',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    let acme: Tenant

    before(async () => {
      h = await start()
      acme = await seedTenant(h, 'acme')
      const created = await h.scim(acme.token, '/scim/v2/Users', {
        method: 'POST',
        body: user(`ada@${acme.slug}.test`),
      })
      assert.equal(created.status, 201, await created.text())
    })
    after(async () => {
      await dropTenant(h, acme.orgId)
      await h.close()
    })

    for (const path of ['/scim/v2/Users', '/scim/v2/Groups']) {
      it(`${path} answers an empty page and the real total`, async () => {
        for (const asked of ['1e30', '1e400']) {
          const response = await h.scim(acme.token, `${path}?startIndex=${asked}`)
          const text = await response.text()
          assert.equal(response.status, 200, `a page past the end was answered ${response.status}: ${text}`)
          const body = JSON.parse(text) as { Resources?: unknown[]; totalResults: number }
          assert.deepEqual(body.Resources ?? [], [], `startIndex=${asked} answered resources`)
          assert.equal(body.totalResults, path.endsWith('Users') ? 1 : 0)
        }
      })
    }
  },
)
