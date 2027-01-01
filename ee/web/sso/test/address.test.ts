// A sign-in whose request crossed more than one proxy on its way here.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// Every other suite in this package sends `x-forwarded-for` as one address,
// because that is what a test writes. A request that crossed a forward proxy
// and then the ingress carries two, and the routes handed the whole header to
// an inet column. So the cases here send what production receives and read the
// row that was written, rather than asserting only that a redirect came back.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import {
  acsPost,
  available,
  cookieFrom,
  dropOrg,
  seedOrg,
  start,
  BASE_URL,
  type Harness,
  type Org,
} from './harness.ts'
import { buildResponse, cleanupIdps, sign } from './idp.ts'
import { callerAddress, trustedProxyHopsFrom } from '../src/address.ts'
import { enforce } from '../src/enforce.ts'
import { hashToken, csrfTokenFor, issueSession, CSRF_HEADER } from '@antifailure/api'
// By path, because the community package does not export it, and this suite is
// what holds the copy in src/address.ts to it.
import { clientAddress } from '../../../../web/apps/api/src/clientaddress.ts'

const hasDatabase = await available()

after(() => cleanupIdps())

describe('the caller address out of a forwarded header', () => {
  it('is the entry the trusted proxy appended, not the one the caller typed', () => {
    assert.equal(callerAddress('10.1.2.3, 203.0.113.77'), '203.0.113.77')
    assert.equal(callerAddress('203.0.113.77'), '203.0.113.77')
    // Two trusted proxies: the caller is the entry two from the end.
    assert.equal(callerAddress('192.0.2.66, 203.0.113.77, 10.0.0.9', 2), '203.0.113.77')
    // Fewer entries than proxies: every entry was written by a trusted one.
    assert.equal(callerAddress('203.0.113.77', 2), '203.0.113.77')
  })

  it('strips the port and the brackets some proxies add', () => {
    assert.equal(callerAddress('203.0.113.77:51234'), '203.0.113.77')
    assert.equal(callerAddress('[2001:db8::7]:443'), '2001:db8::7')
    assert.equal(callerAddress('[2001:db8::7]'), '2001:db8::7')
    assert.equal(callerAddress('2001:db8::7'), '2001:db8::7')
  })

  it('is nothing at all for a value an inet column would refuse', () => {
    for (const header of [
      undefined, '', ' , ', 'unknown', '999.1.1.1', 'fe80::1%eth0', ':::::', '1::2::3', '1.2.3.4; DROP',
      '203.0.113.77:', '203.0.113.0/24',
    ]) {
      assert.equal(callerAddress(header), undefined, `${String(header)} was passed on as an address`)
    }
  })

  it('counts one proxy when the count it is given is not a whole number above zero', () => {
    // Used as it is, a count like these indexes past the list, or for
    // infinity back to the entry the caller typed, so a setting alone would
    // fail the sign-in or choose the address the caller wrote.
    for (const hops of [0, -1, 1.5, Number.NaN, Number.POSITIVE_INFINITY]) {
      assert.equal(
        callerAddress('10.1.2.3, 203.0.113.77', hops), '203.0.113.77',
        `a count of ${String(hops)} did not fall back to one proxy`,
      )
    }
  })

  it('chooses the entry the community server chooses, for every header in the table', () => {
    // The limiter in front of these routes keys on the community function and
    // the session row is written from this package's. Every list of up to
    // three of these entries, under every count, has to come out of both the
    // same, or the two would name different callers for one request.
    const entries = ['203.0.113.7', '10.1.2.3:4711', '[2001:db8::7]:443', '2001:db8::9', 'unknown', '']
    let lists: string[][] = [[]]
    const headers: string[] = []
    for (let length = 1; length <= 3; length += 1) {
      lists = lists.flatMap((list) => entries.map((entry) => [...list, entry]))
      for (const list of lists) headers.push(list.join(', '))
    }

    let compared = 0
    for (const header of headers) {
      for (const hops of [1, 2, 3, 4]) {
        assert.equal(
          callerAddress(header, hops), clientAddress(header, hops),
          `${JSON.stringify(header)} with ${String(hops)} trusted proxies names two different callers`,
        )
        compared += 1
      }
    }
    // The control: a table that built nothing would compare nothing and pass.
    assert.equal(compared, (6 + 36 + 216) * 4, 'the table of headers was not the one described')
  })

  it('reads the hop count the community server was started with', () => {
    assert.equal(trustedProxyHopsFrom({}), 1)
    assert.equal(trustedProxyHopsFrom({ AF_TRUSTED_PROXY_HOPS: '' }), 1)
    assert.equal(trustedProxyHopsFrom({ AF_TRUSTED_PROXY_HOPS: ' 2 ' }), 2)
    assert.equal(trustedProxyHopsFrom({ AF_TRUSTED_PROXY_HOPS: '0' }), 1)
    assert.equal(trustedProxyHopsFrom({ AF_TRUSTED_PROXY_HOPS: '1.5' }), 1)
    assert.equal(trustedProxyHopsFrom({ AF_TRUSTED_PROXY_HOPS: 'two' }), 1)
  })
})

// The same two sign-ins on two installations. The first is the hosted shape,
// one ingress, where a second entry is one a forward proxy or the caller put
// in front. The second has another proxy in front of its ingress, so every
// request carries at least two entries and the caller is the one before last.
const installations = [
  {
    name: 'behind one trusted proxy',
    trustedProxyHops: undefined,
    saml: { header: '10.1.2.3, 203.0.113.77', caller: '203.0.113.77' },
    breakGlass: { header: '192.0.2.200, 203.0.113.78', caller: '203.0.113.78' },
  },
  {
    name: 'behind two trusted proxies',
    trustedProxyHops: 2,
    saml: { header: '192.0.2.200, 203.0.113.79, 10.0.0.9', caller: '203.0.113.79' },
    breakGlass: { header: '192.0.2.200, 203.0.113.80, 10.0.0.9', caller: '203.0.113.80' },
  },
]

for (const installation of installations) {
  describe(
    `a sign-in that crossed more than one proxy, ${installation.name}`,
    { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
    () => {
      let h: Harness
      let org: Org
      let codes: string[]
      // Its own, because the entity id is unique across the whole table and
      // the default one belongs to whichever suite seeded it first.
      const entityId = `https://idp.test/proxied-${randomUUID().slice(0, 8)}`

      before(async () => {
        h = await start({ trustedProxyHops: installation.trustedProxyHops })
        org = await seedOrg(h, 'proxied', { entityId })
        const result = await enforce({
          pool: h.pool,
          orgId: org.orgId,
          connectionId: org.connectionId,
          actorUserId: org.ownerUserId,
          actorLabel: 'owner',
          now: h.clock.now(),
        })
        codes = result.codes
      })

      after(async () => {
        await dropOrg(h, org.orgId)
        await h.close()
      })

      it('completes a SAML sign-in and records the address the trusted proxy saw', async () => {
        const xml = sign(
          buildResponse({
            issuer: entityId,
            audience: `${BASE_URL}/sso/saml/${org.handle}/metadata`,
            destination: `${BASE_URL}/sso/saml/${org.handle}/acs`,
            inResponseTo: null,
            nameId: `ada@${org.domain}`,
            issueInstant: h.clock.now(),
          }),
          h.idp,
        )
        const post = acsPost(xml)
        const headers = { ...(post.headers as Record<string, string>), 'x-forwarded-for': installation.saml.header }

        const response = await h.request(`/sso/saml/${org.handle}/acs`, { ...post, headers })
        assert.equal(
          response.status, 302,
          `a sign-in that crossed more than one proxy did not complete: ${await response.text()}`,
        )

        const cookie = cookieFrom(response)
        assert.ok(cookie, 'no session cookie was issued')
        const rows = await h.admin<{ ip: string | null }[]>`
          SELECT host(ip) AS ip FROM sessions WHERE token_hash = ${hashToken(cookie)}`
        assert.equal(
          rows[0]?.ip, installation.saml.caller,
          'the session does not carry the address the trusted proxy reported',
        )
      })

      it('spends a recovery code and audits the address the trusted proxy saw', async () => {
        const issued = await issueSession(h.pool, h.clock, { userId: org.ownerUserId, orgId: null, method: 'github' })

        const response = await h.request('/sso/break-glass', {
          method: 'POST',
          headers: {
            'content-type': 'application/json',
            cookie: `af_session=${issued.token}`,
            [CSRF_HEADER]: csrfTokenFor(issued.token),
            // The first entry is whatever the caller chose to send.
            'x-forwarded-for': installation.breakGlass.header,
          },
          body: JSON.stringify({ orgId: org.orgId, code: codes[0] }),
        })
        assert.equal(
          response.status, 200,
          `a recovery code spent across more than one proxy did not sign the owner in: ${await response.text()}`,
        )

        const cookie = cookieFrom(response)
        assert.ok(cookie, 'no new session was issued')
        const sessions = await h.admin<{ ip: string | null }[]>`
          SELECT host(ip) AS ip FROM sessions WHERE token_hash = ${hashToken(cookie)}`
        assert.equal(
          sessions[0]?.ip, installation.breakGlass.caller,
          'the session does not carry the address the trusted proxy reported',
        )

        const audit = await h.admin<{ detail: { ip?: string | null } }[]>`
          SELECT detail FROM audit_entries
          WHERE org_id = ${org.orgId} AND action = 'sso.break_glass.used'`
        assert.equal(audit.length, 1, 'the break-glass sign-in was not audited')
        assert.equal(
          audit[0]!.detail.ip, installation.breakGlass.caller,
          'the audit entry records an address the caller supplied rather than the one a trusted proxy saw',
        )
      })
    },
  )
}
