// The replay cache, at the edge of an assertion's life.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// flow.test.ts presents an assertion again the moment after it was used. This
// file covers the later moments: past the assertion's NotOnOrAfter and still
// inside the clock skew the consumer allows, after another sign-in has swept
// the cache, and after the connection's skew has been raised. The clock here
// is the harness's own and is moved by hand, so each moment is reached
// exactly and nothing waits.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import type { FakeClock } from '@antifailure/api'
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
import { ASSERTION_SWEEP_MARGIN_MS, sweepOrg } from '../src/store.ts'

const hasDatabase = await available()

after(() => cleanupIdps())

describe(
  'a replayed assertion inside the clock skew',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: Harness
    // A connection on the default skew of 300 seconds.
    let org: Org
    // A connection that allows the most skew the schema permits, 600 seconds,
    // so the cache is shown to follow the connection's own value and not the
    // default.
    let wide: Org
    // Its own issuer, because an entity id resolves exactly one connection.
    const wideIssuer = 'https://idp.test/replay-wide'
    // A connection that allows no skew when an assertion is used, and the
    // most the schema permits by the time it is presented again.
    let raised: Org
    const raisedIssuer = 'https://idp.test/replay-raised'

    before(async () => {
      h = await start()
      org = await seedOrg(h, 'replay')
      wide = await seedOrg(h, 'replay-wide', { entityId: wideIssuer })
      await h.admin`
        UPDATE sso_connections SET clock_skew_seconds = 600 WHERE id = ${wide.connectionId}`
      raised = await seedOrg(h, 'replay-raised', { entityId: raisedIssuer })
      await h.admin`
        UPDATE sso_connections SET clock_skew_seconds = 0 WHERE id = ${raised.connectionId}`
    })
    after(async () => {
      await dropOrg(h, org.orgId)
      await dropOrg(h, wide.orgId)
      await dropOrg(h, raised.orgId)
      await h.close()
    })

    // Provider initiated, so the assertion is the whole credential: there is
    // no login state and no request identifier to refuse a second use.
    function assertion(
      email: string,
      notOnOrAfter: Date,
      options: { to?: Org; issuer?: string; id?: string } = {},
    ): string {
      const to = options.to ?? org
      return sign(
        buildResponse({
          issuer: options.issuer ?? 'https://idp.test/metadata',
          audience: `${BASE_URL}/sso/saml/${to.handle}/metadata`,
          destination: `${BASE_URL}/sso/saml/${to.handle}/acs`,
          inResponseTo: null,
          assertionId: options.id,
          nameId: email,
          issueInstant: h.clock.now(),
          notOnOrAfter,
        }),
        h.idp,
      )
    }

    async function remembered(connectionId: string, assertionId: string): Promise<number> {
      const rows = await h.admin<{ n: string }[]>`
        SELECT count(*) AS n FROM sso_assertions_seen
        WHERE connection_id = ${connectionId} AND assertion_id = ${assertionId}`
      return Number(rows[0]!.n)
    }

    it('is refused for as long as the assertion itself would be accepted', async () => {
      const clock = h.clock as FakeClock
      const expires = new Date(clock.now().getTime() + 60_000)
      const captured = assertion(`ada@${org.domain}`, expires)

      const first = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(captured))
      assert.equal(first.status, 302, await first.text())

      // Past NotOnOrAfter, and well inside the five minutes of skew.
      clock.advance(90_000)

      // Somebody else signs in, which is what sweeps the cache, and the sweep
      // is awaited here as well because the route does not wait for its own.
      const second = await h.request(
        `/sso/saml/${org.handle}/acs`,
        acsPost(assertion(`grace@${org.domain}`, new Date(clock.now().getTime() + 60_000))),
      )
      assert.equal(second.status, 302, await second.text())
      await sweepOrg(h.pool, org.orgId, clock.now())

      const replayed = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(captured))
      assert.equal(
        cookieFrom(replayed), null,
        'a used assertion stays refused while it can still be accepted',
      )
      const answer = await replayed.text()
      assert.equal(replayed.status, 400, answer)
      assert.match(answer, /already been used/)
    })

    it('is forgotten once the assertion can no longer be accepted at all', async () => {
      const clock = h.clock as FakeClock
      const expires = new Date(clock.now().getTime() + 60_000)
      const id = '_a-replay-forgotten'
      const used = assertion(`alan@${org.domain}`, expires, { id })
      const first = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(used))
      assert.equal(first.status, 302, await first.text())

      // Past NotOnOrAfter and past the skew: the validity check refuses it on
      // its own. The sweep still keeps the row for its margin.
      clock.advance(60_000 + 300_000 + 1_000)
      await sweepOrg(h.pool, org.orgId, clock.now())
      assert.equal(await remembered(org.connectionId, id), 1, 'the margin keeps the row')
      const late = await h.request(`/sso/saml/${org.handle}/acs`, acsPost(used))
      const answer = await late.text()
      assert.equal(late.status, 400, answer)
      assert.match(answer, /expired/)

      // Past the margin as well, the row is housekeeping and the sweep takes it.
      clock.advance(ASSERTION_SWEEP_MARGIN_MS)
      await sweepOrg(h.pool, org.orgId, clock.now())
      assert.equal(
        await remembered(org.connectionId, id), 0,
        'the cache keeps a row only while an assertion could still be accepted, and a margin',
      )
    })

    it("is refused up to the last instant the connection's own skew allows", async () => {
      const clock = h.clock as FakeClock
      const expires = new Date(clock.now().getTime() + 60_000)
      const id = '_a-replay-boundary'
      const captured = assertion(`edsger@${wide.domain}`, expires, { to: wide, issuer: wideIssuer, id })
      const acs = `/sso/saml/${wide.handle}/acs`

      const first = await h.request(acs, acsPost(captured))
      assert.equal(first.status, 302, await first.text())

      // One millisecond before NotOnOrAfter plus 600 seconds: the validity
      // check still takes the assertion, so the cache must still hold it. The
      // sweep is called directly; the first case shows a sign-in runs it.
      clock.advance(60_000 + 600_000 - 1)
      await sweepOrg(h.pool, wide.orgId, clock.now())
      const replayed = await h.request(acs, acsPost(captured))
      assert.equal(
        cookieFrom(replayed), null,
        'a used assertion stays refused while it can still be accepted',
      )
      const answer = await replayed.text()
      assert.equal(replayed.status, 400, answer)
      assert.match(answer, /already been used/)

      // At that instant itself the validity check refuses the assertion on its
      // own. The row stays for the sweep's margin and goes after it.
      clock.advance(1)
      await sweepOrg(h.pool, wide.orgId, clock.now())
      const late = await h.request(acs, acsPost(captured))
      const lateAnswer = await late.text()
      assert.equal(late.status, 400, lateAnswer)
      assert.match(lateAnswer, /expired/)
      clock.advance(ASSERTION_SWEEP_MARGIN_MS)
      await sweepOrg(h.pool, wide.orgId, clock.now())
      assert.equal(
        await remembered(wide.connectionId, id), 0,
        'the cache keeps a row only while an assertion could still be accepted, and a margin',
      )
    })

    it("stays refused after the connection's skew is raised", async () => {
      const clock = h.clock as FakeClock
      const expires = new Date(clock.now().getTime() + 60_000)
      const id = '_a-replay-raised'
      const captured = assertion(`barbara@${raised.domain}`, expires, { to: raised, issuer: raisedIssuer, id })
      const acs = `/sso/saml/${raised.handle}/acs`

      const first = await h.request(acs, acsPost(captured))
      assert.equal(first.status, 302, await first.text())

      // Used with no skew, so the row's expiry is the bare NotOnOrAfter. The
      // skew is then raised to the most the schema permits, and a sweep runs
      // two minutes past NotOnOrAfter, well inside the new tolerance.
      await h.admin`
        UPDATE sso_connections SET clock_skew_seconds = 600 WHERE id = ${raised.connectionId}`
      clock.advance(60_000 + 120_000)
      await sweepOrg(h.pool, raised.orgId, clock.now())

      const replayed = await h.request(acs, acsPost(captured))
      assert.equal(
        cookieFrom(replayed), null,
        'a used assertion stays refused while it can still be accepted',
      )
      const answer = await replayed.text()
      assert.equal(replayed.status, 400, answer)
      assert.match(answer, /already been used/)
    })
  },
)
