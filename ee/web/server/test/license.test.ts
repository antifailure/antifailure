// The licence reader, and the seam that must not be half-installed.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// entrypoint.test.ts proves the gate over a socket, which is the claim that
// matters, and it can only afford a handful of cases because each one is a
// process. This file is the cheap half: the refusals a token can produce, and
// the states a valid one moves through, driven directly.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { generateKeyPairSync, randomBytes, randomUUID, sign } from 'node:crypto'
import postgres from 'postgres'
import { clearExtensions, decideSignIn, hasSignInPolicy, registeredExtensions, setSignInPolicy, FakeClock, setPermissionResolver, hasPermissionResolver } from '@antifailure/api'
import { createPool, migrate, type Pool } from '@antifailure/db'
import { enforce } from '@antifailure-ee/sso'
import {
  LicenseRefused,
  evaluate,
  licenseFromEnv,
  none,
  parseLicense,
  trustedKeys,
} from '../src/license.ts'
import { registerEnterprise, seatsFrom } from '../src/register.ts'
import { adminUrl, appUrl, available } from './harness.ts'

const hasDatabase = await available()

function key(): { kid: string; publicKeys: string; token: (claims: object) => string; other: string } {
  const kid = `k-${randomUUID().slice(0, 8)}`
  const { publicKey, privateKey } = generateKeyPairSync('ed25519')
  const raw = publicKey.export({ format: 'der', type: 'spki' }).subarray(12)
  const impostor = generateKeyPairSync('ed25519')
  return {
    kid,
    publicKeys: `${kid}=${raw.toString('base64')}`,
    token: (claims) => {
      const payload = Buffer.from(JSON.stringify({ kid, ...claims }), 'utf8')
      return `aflic_${payload.toString('base64url')}.${sign(null, payload, privateKey).toString('base64url')}`
    },
    // A token signed by a key that is real and is not ours, which is the shape
    // of somebody minting their own licences rather than of a corrupted one.
    other: (() => {
      const payload = Buffer.from(JSON.stringify({ kid, org: 'acme', expires_at: '2030-01-01T00:00:00Z' }), 'utf8')
      return `aflic_${payload.toString('base64url')}.${sign(null, payload, impostor.privateKey).toString('base64url')}`
    })(),
  }
}

const future = '2030-01-01T00:00:00Z'

describe('parsing a license key', () => {
  it('accepts one this installation trusts', () => {
    const k = key()
    const claims = parseLicense(k.token({ org: 'acme', features: ['sso'], expires_at: future }), trustedKeys(k.publicKeys))
    assert.equal(claims.org, 'acme')
    assert.deepEqual(claims.features, ['sso'])
  })

  it('accepts one pasted out of an email with newlines in it', () => {
    // Refusing whitespace is a support ticket rather than a security property,
    // and the Go side tolerates it for the same reason.
    const k = key()
    const token = k.token({ org: 'acme', expires_at: future })
    const wrapped = `${token.slice(0, 20)}\n  ${token.slice(20)}\n`
    assert.equal(parseLicense(wrapped, trustedKeys(k.publicKeys)).org, 'acme')
  })

  it('refuses a signature that does not verify', () => {
    const k = key()
    assert.throws(
      () => parseLicense(k.other, trustedKeys(k.publicKeys)),
      (err: unknown) => err instanceof LicenseRefused && err.refusal === 'tampered',
    )
  })

  it('refuses a payload edited after signing', () => {
    // The one that matters commercially: adding a feature to a licence you
    // already hold. The claims are re-serialised, so the signature is over
    // different bytes.
    const k = key()
    const token = k.token({ org: 'acme', features: ['sso'], expires_at: future })
    const [body, signature] = token.slice('aflic_'.length).split('.')
    const edited = JSON.parse(Buffer.from(body!, 'base64url').toString('utf8')) as Record<string, unknown>
    edited.features = ['sso', 'scim', 'air_gapped']
    const forged = `aflic_${Buffer.from(JSON.stringify(edited), 'utf8').toString('base64url')}.${signature}`
    assert.throws(
      () => parseLicense(forged, trustedKeys(k.publicKeys)),
      (err: unknown) => err instanceof LicenseRefused && err.refusal === 'tampered',
    )
  })

  it('refuses a key this installation does not carry, and says that rather than tampered', () => {
    // Two different problems and two different places to send somebody. A build
    // with no keys told to look for tampering is a support ticket that ends in
    // embarrassment.
    const k = key()
    assert.throws(
      () => parseLicense(k.token({ org: 'acme', expires_at: future }), trustedKeys(undefined)),
      (err: unknown) =>
        err instanceof LicenseRefused && err.refusal === 'unknown_key' && /carries no licence signing keys/.test(err.message),
    )
  })

  it('refuses a token that is not a license at all', () => {
    const k = key()
    const keys = trustedKeys(k.publicKeys)
    for (const bad of ['', 'hello', 'aflic_', 'aflic_abc', 'aflic_.abc', 'aflic_abc.', 'aflic_!!!.!!!']) {
      assert.throws(
        () => parseLicense(bad, keys),
        (err: unknown) => err instanceof LicenseRefused && err.refusal === 'malformed',
        `${JSON.stringify(bad)} was not refused as malformed`,
      )
    }
  })

  it('refuses one that names no organization, so a key cannot be passed around', () => {
    const k = key()
    assert.throws(
      () => parseLicense(k.token({ expires_at: future }), trustedKeys(k.publicKeys)),
      (err: unknown) => err instanceof LicenseRefused && /names no organization/.test(err.message),
    )
  })

  it('carries a feature name it has never heard of without refusing the license', () => {
    // The set is closed at issue time, not here. A licence issued for a newer
    // release names features an older build has not heard of, and refusing the
    // whole licence over one would turn every ordering of upgrade and renewal
    // into an outage for features the customer did buy.
    //
    // The unknown name lands in the permitted set, exactly as it does in the Go
    // verifier, whose loop is `for _, f := range claims.Features`. That is
    // parity rather than an oversight, and it is deliberately not "improved"
    // here: two implementations of one decision that differ in a corner nobody
    // observes is how they start differing in one somebody does. Nothing can
    // ask, because Feature is a closed union on this side and a closed const
    // set on that one, so the only reachable answers are the ones below.
    //
    // Worth writing down, because ee/engine/license's own doc comment says the
    // verifier "simply never permits" an unknown name, and both implementations
    // would permit it if anything could ask. Unobservable today, and untrue as
    // written.
    const k = key()
    const claims = parseLicense(
      k.token({ org: 'acme', features: ['sso', 'time_travel'], expires_at: future }),
      trustedKeys(k.publicKeys),
    )
    const status = evaluate(claims, { org: 'acme', now: new Date('2027-01-01T00:00:00Z') })
    assert.equal(status.enabled('sso'), true)
    assert.equal(status.enabled('scim'), false)
    assert.deepEqual(claims.features, ['sso', 'time_travel'])
  })
})

describe('what a license is doing right now', () => {
  const k = key()
  const claims = (over: Record<string, unknown> = {}) =>
    parseLicense(
      k.token({ id: 'lic-1', org: 'acme', features: ['sso', 'scim'], expires_at: future, ...over }),
      trustedKeys(k.publicKeys),
    )

  it('is active before expiry and permits what it names', () => {
    const status = evaluate(claims(), { org: 'acme', now: new Date('2029-01-01T00:00:00Z') })
    assert.equal(status.state, 'active')
    assert.equal(status.enabled('sso'), true)
    assert.equal(status.honoured(), true)
  })

  it('keeps working through the grace period rather than stopping', () => {
    // Nobody's sign-in breaks because a purchase order moved slowly.
    const status = evaluate(claims(), { org: 'acme', now: new Date('2030-01-05T00:00:00Z') })
    assert.equal(status.state, 'grace')
    assert.equal(status.enabled('sso'), true)
    // Fourteen days of grace from 1 January, read on the fifth, so ten remain.
    assert.match(status.warning, /keep working for 10 more days/)
  })

  it('permits nothing once the grace period has ended', () => {
    const status = evaluate(claims(), { org: 'acme', now: new Date('2030-02-01T00:00:00Z') })
    assert.equal(status.state, 'expired')
    assert.equal(status.enabled('sso'), false)
    assert.match(status.warning, /every enterprise setting is preserved/)
  })

  it('refuses a license issued to somebody else', () => {
    const status = evaluate(claims(), { org: 'other', now: new Date('2029-01-01T00:00:00Z') })
    assert.equal(status.state, 'wrong_org')
    assert.equal(status.enabled('sso'), false)
  })

  it('refuses when the clock has moved backwards past a time it was seen at', () => {
    // Offline verification is only as good as the clock, and moving it back is
    // how an expired licence is made to look current.
    const status = evaluate(claims(), {
      org: 'acme',
      now: new Date('2029-01-01T00:00:00Z'),
      lastSeen: new Date('2029-06-01T00:00:00Z'),
    })
    assert.equal(status.state, 'clock_rollback')
    assert.equal(status.enabled('sso'), false)
  })

  it('tolerates an hour of clock movement, because a resumed virtual machine is not an attack', () => {
    const status = evaluate(claims(), {
      org: 'acme',
      now: new Date('2029-01-01T00:00:00Z'),
      lastSeen: new Date('2029-01-01T00:30:00Z'),
    })
    assert.equal(status.state, 'active')
  })

  it('refuses a revoked license without asking anything on the network', () => {
    const status = evaluate(claims(), {
      org: 'acme',
      now: new Date('2029-01-01T00:00:00Z'),
      revoked: new Set(['lic-1']),
    })
    assert.equal(status.state, 'revoked')
  })

  it('reports the seat limit rather than enforcing it by removing anybody', () => {
    const status = evaluate(claims({ seats: 3 }), { org: 'acme', now: new Date('2029-01-01T00:00:00Z') })
    assert.equal(status.seatsExceeded(2), false)
    assert.equal(status.seatsExceeded(3), true)
    // Zero seats is unlimited, not a limit of nobody.
    const unlimited = evaluate(claims({ seats: 0 }), { org: 'acme', now: new Date('2029-01-01T00:00:00Z') })
    assert.equal(unlimited.seatsExceeded(10_000), false)
  })

  it('permits nothing at all with no license, and calls that none rather than expired', () => {
    const status = none()
    assert.equal(status.state, 'none')
    assert.equal(status.enabled('sso'), false)
    assert.equal(status.honoured(), false)
  })

  it('refuses a license key set with no organization to check it against', () => {
    assert.throws(
      () => licenseFromEnv({ AF_LICENSE_KEY: k.token({ org: 'acme', expires_at: future }) }, new Date()),
      (err: unknown) => err instanceof LicenseRefused && /AF_ORG is not/.test(err.message),
    )
  })
})

describe('registering the enterprise edition', () => {
  it('supplies the seat limit the license names, which nothing ever did', () => {
    // AF-EE-004 sells "the license covers N seats", and
    // ee/web/sso/src/provision.ts has always taken that number from "the host",
    // saying the licence is parsed by the engine module and the control plane
    // is handed the result. There was no host. Nothing was handed anything, so
    // the limit has never refused a single member on any installation.
    //
    // This proves the number, not the refusal: provision.ts's own suite already
    // proves what happens at the limit once a limit exists, and the missing
    // half was that one exists at all.
    const k = key()
    const licensed = parseLicense(
      k.token({ org: 'acme', features: ['sso'], seats: 25, expires_at: future }),
      trustedKeys(k.publicKeys),
    )
    assert.equal(seatsFrom(licensed), 25)

    // Zero is unlimited, not a limit of nobody. The other reading locks every
    // customer on an unmetered licence out of their own directory.
    const unmetered = parseLicense(
      k.token({ org: 'acme', features: ['sso'], seats: 0, expires_at: future }),
      trustedKeys(k.publicKeys),
    )
    assert.equal(seatsFrom(unmetered), null)
    assert.equal(seatsFrom(null), null)
  })

  it('installs both sign-on extension points, never one', () => {
    // ee/web/sso/src/index.ts says why at length: an organization that has
    // REQUIRED single sign-on still has GitHub sign-in open unless the policy
    // is installed too, which is a feature that looks complete and enforces
    // nothing. This caller is the one that did not exist, so nothing checked
    // that it does both.
    clearExtensions()
    setSignInPolicy(null)
    assert.equal(hasSignInPolicy(), false)

    registerEnterprise({
      pool: {} as never,
      clock: new FakeClock(),
      baseUrl: 'https://enterprise.test',
      appBaseUrl: 'https://enterprise.test/',
      secureCookies: true,
      env: {},
      log: () => {},
      encryptionKey: Buffer.alloc(32, 7),
    })

    // Four now: the audit stream's configuration routes and the custom role
    // routes beside the two sign-on extensions. The audit routes are mounted
    // whether or not this installation can seal a credential: with no
    // AF_PROVIDER_KEY_SECRET a save answers 503 naming the variable, because a
    // 404 would be indistinguishable from a build that never had it.
    assert.deepEqual(
      registeredExtensions().map((e) => e.name).sort(), ['audit-stream', 'rbac', 'scim', 'sso'])
    assert.equal(
      hasSignInPolicy(),
      true,
      'the routes were registered and the sign-in policy was not, so an organization that ' +
        'requires single sign-on would still be reachable through GitHub',
    )
    clearExtensions()
    setSignInPolicy(null)
    setPermissionResolver(null)
  })

  it('installs the custom role resolver beside the routes that define a model, never one', () => {
    // The resolver that makes a stored custom role change an answer had no
    // production caller: permits() asked a socket nothing filled, and the only
    // call to setPermissionResolver outside the community API was in
    // ee/web/rbac's own test. Routes without it would let an organization write
    // a model nothing reads, which looks complete from the screen that edits it.
    clearExtensions()
    setPermissionResolver(null)
    assert.equal(hasPermissionResolver(), false)

    registerEnterprise({
      pool: {} as never,
      clock: new FakeClock(),
      baseUrl: 'https://enterprise.test',
      appBaseUrl: 'https://enterprise.test/',
      secureCookies: true,
      env: {},
      log: () => {},
      encryptionKey: Buffer.alloc(32, 7),
    })

    assert.ok(
      registeredExtensions().some((e) => e.name === 'rbac'),
      'the enterprise entry point mounted no custom role routes, so no organization can define one',
    )
    assert.equal(
      hasPermissionResolver(),
      true,
      'the custom role routes were mounted and no resolver was installed, so a stored model ' +
        'would change no answer anywhere',
    )
    clearExtensions()
    setSignInPolicy(null)
    setPermissionResolver(null)
  })
})

describe(
  'a license that stops permitting single sign-on',
  { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let admin: postgres.Sql
    let pool: Pool
    let orgId: string
    let ownerId: string

    before(async () => {
      admin = postgres(adminUrl, { max: 2, connect_timeout: 30, onnotice: () => {} })
      await migrate(admin)
      await admin.unsafe(`ALTER ROLE antifailure_app LOGIN PASSWORD 'app-test-password'`)
      pool = createPool({ url: appUrl(), max: 3, connectTimeoutSeconds: 30, statementTimeoutSeconds: 60 })

      // An organization entitled to single sign-on by its plan, with a
      // connection it has REQUIRED. Seeded as rows and enforced by the real
      // `enforce`, so the state under test is the one the product produces.
      const slug = `lapse-${randomUUID().slice(0, 8)}`
      const [org] = await admin<{ id: string }[]>`
        INSERT INTO organizations (slug, name, plan) VALUES (${slug}, 'Lapse', 'enterprise')
        RETURNING id`
      orgId = org!.id
      const [owner] = await admin<{ id: string }[]>`
        INSERT INTO users (github_id, github_login, email, name)
        VALUES (${Math.floor(Math.random() * 1e12)}, ${slug}, ${`owner@${slug}.test`}, 'Owner')
        RETURNING id`
      ownerId = owner!.id
      await admin`INSERT INTO members (org_id, user_id, role) VALUES (${orgId}, ${ownerId}, 'owner')`
      const [connection] = await admin<{ id: string }[]>`
        INSERT INTO sso_connections (
          org_id, handle, kind, display_name, enabled, default_role,
          idp_entity_id, idp_sso_url, idp_certificates)
        VALUES (
          ${orgId}, ${randomBytes(32).toString('base64url')}, 'saml', 'Lapse directory', true, 'member',
          ${`https://idp.test/${slug}`}, 'https://idp.test/sso', ${admin.array([] as string[])})
        RETURNING id`
      await enforce({
        pool,
        orgId,
        connectionId: connection!.id,
        actorUserId: ownerId,
        actorLabel: 'owner',
        now: new Date('2026-01-01T00:00:00.000Z'),
      })
    })

    after(async () => {
      clearExtensions()
      setSignInPolicy(null)
      setPermissionResolver(null)
      await admin`DELETE FROM audit_entries WHERE org_id = ${orgId}`
      await admin`DELETE FROM organizations WHERE id = ${orgId}`
      await admin`DELETE FROM users WHERE id = ${ownerId}`
      await pool.close()
      await admin.end({ timeout: 5 })
    })

    /** What the recovery code route answers right now, which is the last way
     *  into an organization that requires single sign-on. */
    async function recoveryRouteStatus(): Promise<number> {
      const sso = registeredExtensions().find((e) => e.name === 'sso')!
      const route = sso.routes.find((r) => r.path === '/sso/break-glass')!
      // A request with no session cookie, so the two answers it can get are
      // told apart without a database: 402 is the gate refusing it, and 401 is
      // the route behind the gate asking the person to sign in first, which is
      // the route answering.
      const unsigned = {
        req: { header: () => undefined },
        json: (body: unknown, status: number) => new Response(JSON.stringify(body), { status }),
      }
      const response = await route.handler(unsigned as never)
      return response.status
    }

    function registerUnder(env: NodeJS.ProcessEnv, clock: FakeClock): void {
      clearExtensions()
      setSignInPolicy(null)
      setPermissionResolver(null)
      registerEnterprise({
        pool,
        clock,
        baseUrl: 'https://enterprise.test',
        appBaseUrl: 'https://enterprise.test/',
        secureCookies: true,
        env,
        log: () => {},
        encryptionKey: Buffer.alloc(32, 7),
      })
    }

    function licensedFor(k: ReturnType<typeof key>, features: string[]): NodeJS.ProcessEnv {
      return {
        AF_LICENSE_KEY: k.token({ id: 'lic-lapse', org: 'acme', features, expires_at: '2026-03-01T00:00:00Z' }),
        AF_ORG: 'acme',
        AF_LICENSE_PUBLIC_KEYS: k.publicKeys,
      }
    }

    /** The requirement holds, and the recovery codes are there to get round it. */
    async function assertRequired(state: string): Promise<void> {
      assert.equal(
        await recoveryRouteStatus(), 401,
        `the license is ${state} and the recovery code route was refused, so an owner locked ` +
          'out by the requirement has no way back in',
      )
      assert.deepEqual(
        await decideSignIn({ userId: ownerId, orgId, method: 'github' }),
        { orgId: null, note: 'sso_required' },
        `the license is ${state}, which permits single sign-on, and a GitHub sign-in landed in an ` +
          'organization that requires it',
      )
    }

    /** The routes are refused, so GitHub has to be a way in again. */
    async function assertLetIn(state: string): Promise<void> {
      assert.equal(
        await recoveryRouteStatus(), 402,
        `the license is ${state} and the recovery code route still answers, so this is not the ` +
          'state the case is about',
      )
      const decision = await decideSignIn({ userId: ownerId, orgId, method: 'github' })
      assert.equal(
        decision.orgId, orgId,
        `the license is ${state}, every /sso route answers 402 including the recovery codes, and ` +
          'GitHub sign-in still lands every member in no organization: nobody can get in',
      )
    }

    it('stops turning GitHub away at the instant the grace period ends, and not before', async () => {
      const clock = new FakeClock('2026-01-01T00:00:00.000Z')
      registerUnder(licensedFor(key(), ['sso']), clock)

      // The control, and it has to be able to say no: while the licence is
      // good the requirement holds, so the answer below is the licence's doing
      // and not an organization that was never enforcing anything.
      await assertRequired('active')

      // Expired on 1 March, and inside the fourteen days of grace the routes
      // still answer, so the requirement still holds. Nothing restarted.
      clock.advance(Date.parse('2026-03-14T23:59:59.999Z') - clock.now().getTime())
      await assertRequired('in its grace period')

      // The grace period ends at this instant, for the routes and the policy
      // alike.
      clock.advance(1)
      await assertLetIn('past its grace period')
    })

    it('stops turning GitHub away when the license is revoked, and holds again once it is not', async () => {
      const clock = new FakeClock('2026-01-01T00:00:00.000Z')
      const k = key()
      registerUnder({ ...licensedFor(k, ['sso']), AF_LICENSE_REVOKED: 'lic-lapse' }, clock)
      await assertLetIn('revoked')

      // The same key without the revocation, as a restart with it lifted would
      // read it. The enforced flag was left on the row, so the requirement is
      // back on the first sign-in without anybody turning it on again.
      registerUnder(licensedFor(k, ['sso']), clock)
      await assertRequired('active again')
    })

    it('stops turning GitHub away when no license is installed', async () => {
      registerUnder({}, new FakeClock('2026-01-01T00:00:00.000Z'))
      await assertLetIn('not installed')
    })

    it('stops turning GitHub away under a good license that does not name single sign-on', async () => {
      // Honoured, in date, and permitting provisioning only. The /sso routes
      // answer 402 all the same, so this is the same lockout as an expiry.
      registerUnder(licensedFor(key(), ['scim']), new FakeClock('2026-01-01T00:00:00.000Z'))
      await assertLetIn('active without sso')
    })
  },
)
