// Does a licensed request reach an enterprise route, and is an unlicensed one
// refused rather than merely unanswered.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// THREE PROCESSES, AND THE THIRD IS THE ONE THAT MAKES THE OTHER TWO MEAN
// SOMETHING.
//
//   licensed enterprise    200, answered by the ee/web package
//   unlicensed enterprise  402, refused by the gate, naming the feature
//   community              404, which is what absence actually looks like
//
// Without the third, 402 and 404 are just two numbers and "refused by the gate
// rather than by absence" is an assertion about a code path nobody watched. The
// community process is the control: same database, same request, same seeded
// connection row, and it answers 404 because it mounts nothing. That is also
// the before-state of this whole lane, reproduced on demand, which is the only
// honest way to show what was fixed.

import { describe, it, before, after } from 'node:test'
import assert from 'node:assert/strict'
import postgres from 'postgres'
import { createPool, migrate } from '@antifailure/db'
import { CSRF_HEADER, SESSION_COOKIE, csrfTokenFor, hashToken, issueSession, systemClock } from '@antifailure/api'
import { generateCode, hashCode } from '@antifailure-ee/sso'
import {
  COMMUNITY_ENTRY,
  ENTERPRISE_ENTRY,
  adminUrl,
  appUrl,
  available,
  licenseFor,
  seed,
  signingKey,
  startEntryPoint,
  stopAll,
  type Running,
  type Seeded,
} from './harness.ts'

const hasDatabase = await available()

describe('the enterprise entry point', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let admin: postgres.Sql
  let org: Seeded
  let key: ReturnType<typeof signingKey>
  let licensed: Running
  let unlicensed: Running
  let community: Running

  before(async () => {
    admin = postgres(adminUrl, { max: 4, connect_timeout: 30, onnotice: () => {} })
    await migrate(admin)
    await admin.unsafe(`ALTER ROLE antifailure_app LOGIN PASSWORD 'app-test-password'`)
    org = await seed(admin)
    key = signingKey()

    licensed = await startEntryPoint(ENTERPRISE_ENTRY, {
      AF_ORG: org.slug,
      AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
      AF_LICENSE_KEY: licenseFor(key, org.slug, ['sso', 'scim'], { seats: 25 }),
    })
    // Deliberately not "no keys and no licence". The keys ARE trusted here and
    // there is simply no licence, which is the state a customer who has
    // installed the enterprise image and not yet pasted a key is in, and it is
    // the state that must refuse rather than 404.
    unlicensed = await startEntryPoint(ENTERPRISE_ENTRY, {
      AF_ORG: org.slug,
      AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
    })
    community = await startEntryPoint(COMMUNITY_ENTRY, {})
  })

  after(async () => {
    // Everything the harness started, not the three named here. A case that
    // starts a process and then fails an assertion never reaches its own
    // cleanup, and a child with open pipes stops the runner from exiting.
    await stopAll()
    if (admin) {
      await admin`DELETE FROM organizations WHERE id = ${org.orgId}`
      await admin.end({ timeout: 5 })
    }
  })

  // -------------------------------------------------------------------------
  // The positive: a licensed request is answered by the enterprise package
  // -------------------------------------------------------------------------

  it('answers a SAML metadata request from ee/web/sso', async () => {
    const response = await licensed.get(`/sso/saml/${org.handle}/metadata`)
    assert.equal(response.status, 200)
    // The content type and the document, not just the status. A 200 could come
    // from anything; only ee/web/sso/src/saml/request.ts produces this, and the
    // entity id in it is built from the base URL this process was configured
    // with, so the assertion proves the route ran with this process's own
    // configuration rather than that something somewhere answered.
    assert.match(response.headers.get('content-type') ?? '', /samlmetadata\+xml/)
    const body = await response.text()
    assert.match(body, /EntityDescriptor/)
    assert.ok(
      body.includes(`https://enterprise.test/sso/saml/${org.handle}/acs`),
      `the assertion consumer URL is not this process's own:\n${body}`,
    )
  })

  it('answers a SCIM configuration request from ee/web/scim', async () => {
    const response = await licensed.get('/scim/v2/ServiceProviderConfig')
    assert.equal(response.status, 200)
    const body = (await response.json()) as { schemas?: string[]; patch?: { supported?: boolean } }
    assert.ok(
      body.schemas?.some((s) => s.includes('ServiceProviderConfig')),
      `not a SCIM ServiceProviderConfig: ${JSON.stringify(body)}`,
    )
  })

  it('says what it mounted and what the license permits', async () => {
    // The startup lines are part of the fix, not decoration. A community log
    // and an enterprise log whose registration silently failed were identical
    // documents, which is exactly how four packages went unmounted without a
    // single line of evidence anywhere.
    const said = licensed.output()
    assert.match(said, /extension sso is mounted: .*\/sso\/saml\/:handle\/metadata/)
    assert.match(said, /extension scim is mounted: /)
    assert.match(said, /enterprise features permitted right now: scim, sso/)
  })

  // -------------------------------------------------------------------------
  // The negative: refused, and refused by the gate
  // -------------------------------------------------------------------------

  it('refuses the same request with 402 when there is no license', async () => {
    const response = await unlicensed.get(`/sso/saml/${org.handle}/metadata`)
    assert.equal(
      response.status,
      402,
      `an unlicensed request answered ${response.status}. 404 would mean the route was never ` +
        `mounted, which is refusal by absence and is the thing this gate exists not to do.`,
    )
    const body = (await response.json()) as { error?: string; feature?: string; licenseState?: string; detail?: string }
    assert.equal(body.error, 'not_licensed')
    assert.equal(body.feature, 'sso')
    assert.equal(body.licenseState, 'none')
    // The sentence has to name what to do. A refusal an operator cannot act on
    // sends them to read the source, which is where this lane started.
    assert.match(body.detail ?? '', /AF_LICENSE_KEY/)
  })

  it('refuses SCIM the same way and names scim rather than sso', async () => {
    // Per feature, not per edition. A gate that refused everything under one
    // name would be indistinguishable from a licence check nobody wired per
    // package, and would tell a customer who bought single sign-on and not
    // provisioning the wrong thing.
    const response = await unlicensed.get('/scim/v2/ServiceProviderConfig')
    assert.equal(response.status, 402)
    const body = (await response.json()) as { feature?: string }
    assert.equal(body.feature, 'scim')
  })

  it('mounts the routes it refuses, and says so at startup', async () => {
    // The distinction Wave 7 turns on: absent says we did not build it, ungated
    // says we built it and do not charge for it, and refused says we built it
    // and you have not bought it. Only the third is true here and only this
    // line proves the process knows the difference.
    const said = unlicensed.output()
    assert.match(said, /extension sso is mounted: /)
    assert.match(said, /extension scim is mounted: /)
    assert.match(said, /no license is installed: every enterprise route is mounted and refuses/)
    assert.match(said, /enterprise features permitted right now: none/)
  })

  // -------------------------------------------------------------------------
  // The control: what absence actually looks like
  // -------------------------------------------------------------------------

  it('the community entry point falls through to the catch-all on the same paths', async () => {
    // The before-state, reproduced. Every customer of every release until this
    // commit got exactly this from every enterprise path, against a database
    // that holds a perfectly good SSO connection row.
    //
    // 404 or 503, and which one is not the point. An enterprise path on the
    // community server reaches the console catch-all, which answers 404 when a
    // console build is present and 503 when it is not, and this checkout has
    // not built one. Both are the server saying it has no such route. Neither
    // is 200 and neither is 402, and that pair is the whole claim: the gate's
    // refusal is a decision this process made, and absence is what it looks
    // like when nobody made one.
    for (const pathname of [`/sso/saml/${org.handle}/metadata`, '/scim/v2/ServiceProviderConfig']) {
      const response = await community.get(pathname)
      assert.ok(
        response.status === 404 || response.status === 503,
        `${pathname} answered ${response.status} on the community server, which is neither of the ` +
          `two ways this server says it has no such route`,
      )
      const body = await response.text()
      assert.doesNotMatch(body, /EntityDescriptor/, `${pathname} served SAML metadata on the community server`)
      assert.doesNotMatch(body, /not_licensed/, `${pathname} reached a licence gate on the community server`)
      assert.doesNotMatch(body, /ServiceProviderConfig/, `${pathname} served SCIM config on the community server`)
    }
  })

  it('the community entry point says it mounted nothing', async () => {
    assert.match(community.output(), /no extensions are registered: this is the community control plane/)
    // And the negative control for the assertion above: the community process
    // must not be printing an enterprise mount line, or the check that the
    // enterprise one does would pass on any process at all.
    assert.doesNotMatch(community.output(), /extension sso is mounted/)
  })

  // -------------------------------------------------------------------------
  // The proxy count reaches the routes this entry point mounts
  // -------------------------------------------------------------------------

  it('records the caller, not the outer proxy, when a recovery code is spent behind two proxies', async () => {
    // AF_TRUSTED_PROXY_HOPS is read by boot.ts for the community routes. The
    // single sign-on routes write a session row and an audit entry of their
    // own, and an entry point that did not hand them the count would have them
    // take the last entry of X-Forwarded-For on every installation. Behind a
    // second proxy that entry is the proxy, so every recovery code would be
    // audited as spent from the installation's own front door. A process and
    // an environment variable, because the count is only ever set that way.
    const behindTwo = await startEntryPoint(ENTERPRISE_ENTRY, {
      AF_ORG: org.slug,
      AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
      AF_LICENSE_KEY: licenseFor(key, org.slug, ['sso']),
      AF_TRUSTED_PROXY_HOPS: '2',
    })
    const pool = createPool({ url: appUrl(), max: 1, connectTimeoutSeconds: 30, statementTimeoutSeconds: 60 })
    let tenant: Seeded | undefined
    let ownerId: string | undefined
    try {
      // An organization of its own, because this case writes to the audit log
      // and the shared one is removed with a single DELETE.
      tenant = await seed(admin)
      const [owner] = await admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${Math.floor(Math.random() * 1e12)}, ${`owner-${tenant.slug}`}, ${`owner@${tenant.slug}.test`}, 'Owner')
        RETURNING id`
      ownerId = owner!.id
      await admin`INSERT INTO members (org_id, user_id, role) VALUES (${tenant.orgId}, ${ownerId}, 'owner')`
      const code = generateCode()
      await admin`INSERT INTO sso_break_glass_codes (org_id, code_hash) VALUES (${tenant.orgId}, ${hashCode(code)})`
      const issued = await issueSession(pool, systemClock, { userId: ownerId, orgId: null, method: 'github' })

      const response = await behindTwo.get('/sso/break-glass', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          cookie: `${SESSION_COOKIE}=${issued.token}`,
          [CSRF_HEADER]: csrfTokenFor(issued.token),
          // What the caller typed, then the caller as the outer proxy saw
          // them, then the outer proxy as the ingress saw it.
          'x-forwarded-for': '192.0.2.200, 203.0.113.81, 10.0.0.9',
        },
        body: JSON.stringify({ orgId: tenant.orgId, code }),
      })
      assert.equal(response.status, 200, `the recovery code did not sign the owner in: ${await response.text()}`)

      const token = new RegExp(`${SESSION_COOKIE}=([^;]+)`).exec(response.headers.get('set-cookie') ?? '')?.[1]
      assert.ok(token, 'no new session was issued')
      const sessions = await admin<{ ip: string | null }[]>`
        SELECT host(ip) AS ip FROM sessions WHERE token_hash = ${hashToken(token)}`
      assert.equal(
        sessions[0]?.ip, '203.0.113.81',
        'the session row does not carry the entry two from the end, so the count never reached the route',
      )
      const audit = await admin<{ detail: { ip?: string | null } }[]>`
        SELECT detail FROM audit_entries
        WHERE org_id = ${tenant.orgId} AND action = 'sso.break_glass.used'`
      assert.equal(audit.length, 1, 'the break-glass sign-in was not audited')
      assert.equal(audit[0]!.detail.ip, '203.0.113.81', 'the audit entry names the outer proxy and not the caller')
    } finally {
      await behindTwo.stop()
      await pool.close()
      if (tenant) {
        await admin`DELETE FROM audit_entries WHERE org_id = ${tenant.orgId}`
        await admin`DELETE FROM organizations WHERE id = ${tenant.orgId}`
      }
      if (ownerId) await admin`DELETE FROM users WHERE id = ${ownerId}`
    }
  })

  // -------------------------------------------------------------------------
  // The licence is not a boot-time constant
  // -------------------------------------------------------------------------

  it('refuses a license that has run out, on a process that started fine', async () => {
    // Evaluated per request against the clock, not once at startup. A gate
    // decided at boot cannot expire: a control plane up for six weeks would
    // keep honouring a licence that ran out in the third and nothing would say
    // so. The licence here expired long enough ago that its grace period is
    // over before the process even starts, which is the same code path a long
    // running process reaches by waiting.
    const expired = await startEntryPoint(ENTERPRISE_ENTRY, {
      AF_ORG: org.slug,
      AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
      AF_LICENSE_KEY: licenseFor(key, org.slug, ['sso', 'scim'], {
        expiresAt: new Date(Date.now() - 90 * 24 * 3600 * 1000).toISOString(),
      }),
    })
    try {
      const response = await expired.get(`/sso/saml/${org.handle}/metadata`)
      assert.equal(response.status, 402)
      const body = (await response.json()) as { licenseState?: string }
      assert.equal(body.licenseState, 'expired')
      // It started, rather than refusing to. An expired licence is an ordinary
      // commercial event and taking the control plane down over one would be a
      // worse product than one that degrades.
      assert.match(expired.output(), /the license is expired/)
    } finally {
      await expired.stop()
    }
  })

  it('refuses a license issued to somebody else', async () => {
    const other = await startEntryPoint(ENTERPRISE_ENTRY, {
      AF_ORG: org.slug,
      AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
      AF_LICENSE_KEY: licenseFor(key, `not-${org.slug}`, ['sso', 'scim']),
    })
    try {
      const response = await other.get('/scim/v2/ServiceProviderConfig')
      assert.equal(response.status, 402)
      const body = (await response.json()) as { licenseState?: string }
      assert.equal(body.licenseState, 'wrong_org')
    } finally {
      await other.stop()
    }
  })

  it('refuses to start at all on a license that does not parse', async () => {
    // The opposite direction from expiry, deliberately. An expired licence is
    // commercial and the software keeps running; a licence that does not parse
    // is somebody pasting the wrong thing into a deployment, and an enterprise
    // control plane that started as a community one because of a typo is the
    // failure this lane exists to end.
    await assert.rejects(
      () =>
        startEntryPoint(ENTERPRISE_ENTRY, {
          AF_ORG: org.slug,
          AF_LICENSE_PUBLIC_KEYS: key.publicKeys,
          AF_LICENSE_KEY: 'aflic_not-a-licence.also-not',
        }),
      /exited 2 before listening[\s\S]*license key was refused/,
    )
  })
})
