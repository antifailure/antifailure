// The cross-site guard on operator mutations, over real HTTP, under BOTH
// cookie configurations.
//
// A separate file from adminrouters.test.ts because it is a different layer:
// that one asks whether a route does the right thing for the right operator,
// with `createCaller` and no transport at all. This one asks whether the
// transport lets the request reach the route, and the only way to ask that is
// to make an actual request with actual headers.
//
// WHY IT IS PARAMETERISED, which is the whole reason this file was rewritten.
//
// `adminSessionCookie` writes `__Host-af_admin_session` when the cookie is
// Secure and the bare `af_admin_session` when it is not. `startApi` defaults
// `secureCookies` to FALSE. So this suite used to build the bare name by hand
// against a plain HTTP server, which is the one configuration nobody ships.
//
// Under that configuration the middleware's `readCookie(cookie, 'af_admin_session')`
// found the cookie and the guard ran, and five assertions passed. Under Secure
// it found nothing, skipped the block entirely, and the request reached a fully
// authenticated mutation with no origin check and no token check. The tRPC
// context resolved the operator regardless, because it reads the cookie with
// `readAdminSessionCookie`, which knows both names.
//
// It was found by driving a real browser at a real control plane and watching a
// revoke succeed with no `x-antifailure-admin-csrf` header, then reproducing it
// with curl. Measured independently from the other direction against a server
// booted with Secure cookies: a POST to `/trpc/admin.flags.kill` with a valid
// operator cookie and NO token answered 404 from the route rather than 403 from
// the gate, the same POST declaring `origin: https://evil.example` and
// `sec-fetch-site: cross-site` also answered 404, and the same POST with no
// cookie at all answered 401. The 404 against the 403 is the proof: a refusal
// by the gate does not look like a rejection by routing, and the no-cookie
// control rules out the route simply being broken.
//
// So the questions are asked twice, once per configuration, with the cookie
// name each configuration actually produces. Fixing the middleware without this
// leaves the next person who reaches for `readCookie` a green suite and a
// portal with no cross-site protection.
//
// WHAT THE EXPOSURE WAS, stated precisely, because the obvious version
// overshoots. The operator cookie is `SameSite=Strict` in both branches, so a
// browser sends it on NO cross-site request and an attacker page on another
// site cannot reach a mutation: its request carries no cookie and is refused by
// authentication. But SameSite is scoped to the registrable DOMAIN rather than
// to the origin, which the comment on `adminSessionCookie` says itself, so
// anything under our own site is same-site with the console and its requests DO
// carry the cookie. `__Host-` stops a subdomain PLANTING that cookie; it does
// not stop one SENDING it. The origin check is the layer that closes exactly
// that gap, its author clearly knew so, and it had never run.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomBytes, randomUUID } from 'node:crypto'
import { available, dropOrg, seedOrg, signInAs, startApi, type ApiHarness } from './harness.ts'
import { namesCustomerProcedure, namesOperatorProcedure } from '../src/admin/session.ts'

const hasDatabase = await available()

/**
 * The whole suite, against one cookie configuration.
 *
 * `secureCookies` decides the name the server writes, so the fixture builds the
 * name that configuration would really send rather than a name chosen here.
 * That is the point: a fixture that picks its own name can only ever test the
 * configuration it picked.
 */
function guardUnder(secureCookies: boolean) {
  const label = secureCookies
    ? 'a Secure deployment, where the cookie is __Host- prefixed'
    : 'a plain HTTP deployment, where the cookie carries the bare name'

  describe(
    `an operator mutation over HTTP needs the cross-site token: ${label}`,
    { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
    () => {
      let h: ApiHarness
      let cookie: string
      let bareCookie: string
      let csrf: string

      before(async () => {
        h = await startApi({ secureCookies })

        // The session is created DIRECTLY rather than by signing in over HTTP,
        // and that is not a shortcut. `POST /v1/admin/signin` is rate limited to
        // half a request per second keyed by address, deliberately, because what
        // is behind it is every tenant on the instance. In a full run this file
        // follows admin-signin-route.test.ts, which spends that budget, and a
        // suite that competes with another for a rate limit is a suite that
        // fails on a busy machine and passes on a quiet one.
        //
        // What is under test here is the transport guard, and it reads the
        // cookie and the header. Neither cares how the row was made.
        const [row] = await h.admin<{ id: string }[]>`
          INSERT INTO admin_users (email, name, role)
          VALUES (${`csrf-${randomUUID().slice(0, 8)}@example.test`}, 'CSRF operator', 'owner')
          RETURNING id`
        const token = randomBytes(32).toString('base64url')
        await h.admin`
          INSERT INTO admin_sessions (token_hash, admin_user_id, expires_at)
          VALUES (${createHash('sha256').update(token).digest()}, ${row!.id},
                  ${new Date(Date.now() + 3_600_000).toISOString()})`
        // The name this configuration writes, so the request looks like the one
        // a browser on that deployment would make.
        bareCookie = `af_admin_session=${token}`
        cookie = secureCookies ? `__Host-${bareCookie}` : bareCookie

        // Through the endpoint, because the endpoint existing and returning a
        // usable token is half of what makes the guard satisfiable: without it
        // the portal could mutate exactly once per sign-in and fail on the first
        // refresh, which is a guard that looks like it works.
        const session = await h.fetch('/v1/admin/session', { headers: { cookie } })
        assert.equal(session.status, 200)
        const body = (await session.json()) as { signedIn: boolean; csrfToken: string }
        assert.equal(body.signedIn, true)
        csrf = body.csrfToken
        assert.ok(csrf && csrf.length > 20, 'the operator session returned no CSRF token')
      })

      after(async () => {
        // This suite's own rows only. A `DELETE FROM admin_audit_entries` with
        // no WHERE waits on every session row whose impersonation_audit_seq
        // points into the table, which in a full run means whatever an earlier
        // suite left behind, and the wait is indistinguishable from a hung test.
        await h.admin`DELETE FROM admin_sessions WHERE admin_user_id IN (
          SELECT id FROM admin_users WHERE email LIKE 'csrf-%')`
        await h.admin`DELETE FROM admin_audit_entries WHERE actor_label LIKE 'csrf-%'`
        await h.admin`DELETE FROM admin_users WHERE email LIKE 'csrf-%'`
        await h.close()
      })

      async function mutateAs(headers: Record<string, string>, as: () => string = () => cookie) {
        return h.fetch('/trpc/admin.flags.kill', {
          method: 'POST',
          headers: { 'content-type': 'application/json', cookie: as(), ...headers },
          body: JSON.stringify({ key: 'nothing.here', reason: 'a reason long enough' }),
        })
      }

      it('refuses a mutation with no token', async () => {
        const refused = await mutateAs({})
        assert.equal(
          refused.status,
          403,
          'an operator cookie reached a mutation with no cross-site token, so the gate did not run',
        )
        assert.match(await refused.text(), /x-antifailure-admin-csrf/)
      })

      it('refuses a mutation with the wrong token', async () => {
        const refused = await mutateAs({ 'x-antifailure-admin-csrf': 'not-the-token' })
        assert.equal(refused.status, 403)
      })

      it('refuses a mutation that declares another site as its origin', async () => {
        // The origin check runs BEFORE the token and fails open for a request
        // that declares nothing; one that declares a cross-site origin is
        // refused without its token being looked at.
        const refused = await mutateAs({
          'x-antifailure-admin-csrf': csrf,
          'sec-fetch-site': 'cross-site',
          origin: 'https://not-this-product.example',
        })
        assert.equal(refused.status, 403)
        assert.match(await refused.text(), /came from another site/)
      })

      it('lets the real token through to the route, which then answers on its own terms', async () => {
        const allowed = await mutateAs({ 'x-antifailure-admin-csrf': csrf })
        // The transport passes and the ROUTE refuses: there is no such flag.
        // That is the assertion, and it is also why a 404 here is not clearance
        // in the test above: the gate refusing looks like 403 and routing
        // rejecting looks like 404, and the two must not be confused.
        assert.equal(allowed.status, 404)
        assert.match(await allowed.text(), /no flag called nothing.here/)
      })

      it('a CUSTOMER mutation by an operator who is also a customer is checked against the customer token only', async () => {
        // The launch night failure. One browser, both cookies: the operator
        // session from the portal and the product session from the console.
        // The console sends the product token with a product mutation, which
        // is all it can know about. This gate used to demand the operator
        // token as well, on the strength of the operator cookie being present,
        // and Subscribe to team answered 403 naming a header the Plan page has
        // never heard of.
        const org = await seedOrg(h.admin, 'csrf-both')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-both')
          const answered = await h.fetch('/trpc/subscriptions.checkout', {
            method: 'POST',
            headers: {
              'content-type': 'application/json',
              cookie: `${customer.cookie}; ${cookie}`,
              'x-antifailure-csrf': customer.csrfToken,
            },
            body: JSON.stringify({ plan: 'team' }),
          })
          const text = await answered.text()
          assert.doesNotMatch(
            text,
            /x-antifailure-admin-csrf/,
            'a customer mutation was refused for want of the OPERATOR token; the operator cookie being present is not what makes a request an operator request',
          )
          assert.notEqual(answered.status, 403, text)
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('an OPERATOR mutation made with both cookies still needs the operator token', async () => {
        // The other half, so the case above cannot be satisfied by deleting the
        // gate: the same two cookies, the product token only, an operator
        // procedure. Refused, because the product token says nothing about the
        // operator session, which is the sentence the gate is built on.
        const org = await seedOrg(h.admin, 'csrf-both2')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-both2')
          const refused = await h.fetch('/trpc/admin.flags.kill', {
            method: 'POST',
            headers: {
              'content-type': 'application/json',
              cookie: `${customer.cookie}; ${cookie}`,
              'x-antifailure-csrf': customer.csrfToken,
            },
            body: JSON.stringify({ key: 'nothing.here', reason: 'a reason long enough' }),
          })
          assert.equal(refused.status, 403)
          assert.match(await refused.text(), /x-antifailure-admin-csrf/)
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('an OPERATOR mutation by an operator who is also a customer is checked against the operator token only', async () => {
        // The mirror of the case two above, found the next morning: the portal
        // sends the operator token with an operator mutation, the browser also
        // holds the customer cookie, and the customer gate used to refuse it
        // for want of the customer token. Through the transport, the route
        // answers 404 for a flag that does not exist, which is the same proof
        // the real-token case uses.
        const org = await seedOrg(h.admin, 'csrf-both3')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-both3')
          const answered = await mutateAs({ 'x-antifailure-admin-csrf': csrf }, () => `${customer.cookie}; ${cookie}`)
          const text = await answered.text()
          assert.doesNotMatch(
            text,
            /x-antifailure-csrf header from GET \/auth\/session/,
            'an operator mutation was refused for want of the CUSTOMER token; the customer cookie being present is not what makes a request a customer request',
          )
          assert.equal(answered.status, 404, text)
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('a CUSTOMER mutation with the customer cookie alone still needs the customer token', async () => {
        // The customer gate seen on its own, so that narrowing it to customer
        // procedures cannot be satisfied by switching it off: no token is
        // refused with the customer sentence, the right token gets through to
        // the route.
        const org = await seedOrg(h.admin, 'csrf-cust')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-cust')
          const post = (headers: Record<string, string>) =>
            h.fetch('/trpc/subscriptions.checkout', {
              method: 'POST',
              headers: { 'content-type': 'application/json', cookie: customer.cookie, ...headers },
              body: JSON.stringify({ plan: 'team' }),
            })
          const refused = await post({})
          assert.equal(refused.status, 403)
          assert.match(await refused.text(), /x-antifailure-csrf header from GET \/auth\/session/)
          const allowed = await post({ 'x-antifailure-csrf': customer.csrfToken })
          assert.notEqual(allowed.status, 403, await allowed.text())
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('refuses an operator mutation hidden behind an encoded comma in a batch', async () => {
        // The router decodes the path and THEN splits the batch, so `%2C` is a
        // separator to it. The gate used to split first, saw one procedure
        // whose name merely contained "admin.", and stood aside. The route's
        // own 404 for a flag that does not exist is what running looks like,
        // and it is what this answered with no token presented.
        //
        // Three spellings, because the router reads each as a batch whose
        // second procedure is admin.flags.kill: the hex digit in either case,
        // and an encoded question mark in the name before the comma, which a
        // gate that decoded before cutting the query off would take for the
        // end of the path.
        for (const batch of [
          'nothing.atall%2Cadmin.flags.kill',
          'nothing.atall%2cadmin.flags.kill',
          'nothing.atall%3F%2Cadmin.flags.kill',
        ]) {
          const refused = await h.fetch(`/trpc/${batch}?batch=1`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', cookie },
            body: JSON.stringify({ 0: {}, 1: { key: 'nothing.here', reason: 'a reason long enough' } }),
          })
          const text = await refused.text()
          assert.doesNotMatch(
            text,
            /no flag called nothing.here/,
            `the operator route ran with no cross-site token for ${batch}`,
          )
          assert.equal(refused.status, 403, `${batch}: ${text}`)
          assert.match(text, /x-antifailure-admin-csrf/)
        }
      })

      it('refuses a customer mutation hidden behind an encoded comma in a batch', async () => {
        // The same differential from the other cookie. Led by a name under
        // `admin.`, the whole path read as one operator procedure, so the
        // customer check stood aside, and with no operator cookie in the
        // browser the operator check had nothing to judge either.
        const org = await seedOrg(h.admin, 'csrf-comma')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-comma')
          const refused = await h.fetch('/trpc/admin.x%2Csubscriptions.checkout?batch=1', {
            method: 'POST',
            headers: { 'content-type': 'application/json', cookie: customer.cookie },
            body: JSON.stringify({ 0: {}, 1: { plan: 'team' } }),
          })
          const text = await refused.text()
          assert.equal(refused.status, 403, text)
          assert.match(text, /x-antifailure-csrf header from GET \/auth\/session/)
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('a path that does not decode is refused as a request, not answered as a server failure', async () => {
        const org = await seedOrg(h.admin, 'csrf-escape')
        try {
          const customer = await signInAs(h, org, 'owner', 'csrf-escape')
          const answered = await h.fetch('/trpc/%E0%A4%A', {
            method: 'POST',
            headers: {
              'content-type': 'application/json',
              cookie: customer.cookie,
              'x-antifailure-csrf': customer.csrfToken,
            },
            body: '{}',
          })
          assert.equal(answered.status, 400, await answered.text())
        } finally {
          await dropOrg(h.admin, org.orgId)
        }
      })

      it('a QUERY needs no token, or the portal could not render before it had one', async () => {
        const read = await h.fetch('/trpc/admin.flags.list', { headers: { cookie } })
        assert.equal(read.status, 200)
      })

      if (secureCookies) {
        it('still guards a bare-name cookie issued before Secure was turned on', async () => {
          // `readAdminSessionCookie` accepts both names on purpose: a cookie
          // issued before somebody enabled Secure is still a live session, and
          // refusing it would sign every operator out on deploy. So the guard
          // has to cover that one too, or turning Secure on would open the hole
          // for exactly the sessions that predate the change.
          const refused = await mutateAs({}, () => bareCookie)
          assert.equal(
            refused.status,
            403,
            'a session that predates Secure reached a mutation with no cross-site token',
          )
        })
      }
    },
  )
}

// Both configurations, and the second one is the one that ships.
guardUnder(false)
guardUnder(true)

describe('which requests the operator transport check applies to', () => {
  it('a procedure under admin., alone or anywhere in a batch', () => {
    assert.equal(namesOperatorProcedure('/trpc/admin.flags.kill'), true)
    assert.equal(namesOperatorProcedure('/trpc/admin'), true)
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current,admin.flags.list?batch=1'), true)
    assert.equal(namesOperatorProcedure('/trpc/admin.flags.list,subscriptions.current'), true)
  })

  it('a customer procedure is not one, whatever cookies travel with it', () => {
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.checkout'), false)
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.checkout?batch=1'), false)
    assert.equal(namesOperatorProcedure('/trpc/environments.list,runs.list'), false)
  })

  it('the dot is part of the rule, so a namespace that merely starts with the letters is not caught', () => {
    assert.equal(namesOperatorProcedure('/trpc/administrator.anything'), false)
    assert.equal(namesOperatorProcedure('/trpc/adminstuff'), false)
  })

  it('an encoded comma separates a batch, because it does to the router', () => {
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current%2Cadmin.flags.kill'), true)
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current%2cadmin.flags.kill'), true)
    assert.equal(namesOperatorProcedure('/trpc/%2Cadmin.flags.kill'), true)
    // An encoded percent sign is not an encoded comma: the router decodes
    // once, so this names one procedure with "%2C" in it, which is nothing.
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current%252Cadmin.flags.kill'), false)
  })

  it('an encoded question mark is part of a name, not the end of the path', () => {
    // The query is cut off before the decoding. Cut off after it, `%3F` would
    // end the path and hide the operator procedure behind it, which the router
    // goes on to run.
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current%3F%2Cadmin.flags.kill'), true)
    assert.equal(namesOperatorProcedure('/trpc/subscriptions.current%3F,admin.flags.kill?batch=1'), true)
  })

  it('a path that does not decode is checked rather than waved through', () => {
    assert.equal(namesOperatorProcedure('/trpc/%E0%A4%A'), true)
    assert.equal(namesOperatorProcedure('/trpc/admin.flags.kill%'), true)
  })
})

describe('which requests the customer transport check applies to', () => {
  it('a customer procedure, alone or anywhere in a batch', () => {
    assert.equal(namesCustomerProcedure('/trpc/subscriptions.checkout'), true)
    assert.equal(namesCustomerProcedure('/trpc/admin.flags.list,subscriptions.current?batch=1'), true)
  })
  it('an operator procedure is not one, whatever cookies travel with it', () => {
    assert.equal(namesCustomerProcedure('/trpc/admin.administration.applications.review'), false)
    assert.equal(namesCustomerProcedure('/trpc/admin.flags.kill,admin.flags.list?batch=1'), false)
    assert.equal(namesCustomerProcedure('/trpc/admin'), false)
    assert.equal(namesCustomerProcedure('/trpc/'), false)
  })
  it('an encoded comma separates a batch, because it does to the router', () => {
    assert.equal(namesCustomerProcedure('/trpc/admin.flags.list%2Csubscriptions.checkout'), true)
    assert.equal(namesCustomerProcedure('/trpc/admin.flags.list%2Cadmin.flags.kill'), false)
  })
  it('an encoded question mark is part of a name, not the end of the path', () => {
    assert.equal(namesCustomerProcedure('/trpc/admin.flags.list%3F%2Csubscriptions.checkout'), true)
  })
  it('a path that does not decode is checked rather than waved through', () => {
    assert.equal(namesCustomerProcedure('/trpc/%E0%A4%A'), true)
  })
})
