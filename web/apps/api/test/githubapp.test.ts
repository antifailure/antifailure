// Acting as the GitHub App, and believing a delivery.
//
// The claims worth testing are not "it signs a JWT" and "it computes an HMAC".
// They are the ones where getting it subtly wrong produces something that works
// in testing and fails in production, or worse, works everywhere and is not
// secure:
//
//   - the signature is checked over the RAW body, so a payload whose
//     re-serialisation differs still verifies;
//   - a wrong signature, a missing header and a signature for a different
//     secret are all refused, and refused the same way;
//   - a delivery can write rows for the account it names and for no other,
//     even when a handler is handed the wrong organization;
//   - an uninstall does not delete the history of what happened.

import { FakeRepositoryApi } from '../src/github/fakeapi.ts'
import { test, describe, before, after } from 'node:test'
import assert from 'node:assert/strict'
import { createHmac, generateKeyPairSync, randomUUID } from 'node:crypto'
import {
  appConfigFrom,
  appJwt,
  GitHubAppError,
  InstallationTokens,
  normalisePem,
  verifySignature,
} from '../src/github/app.ts'
import { handleDelivery as handleOnly, slugFor } from '../src/github/webhook.ts'
import { CLAIM_TAKEOVER_MS, claimDelivery, closeDelivery } from '../src/github/deliveries.ts'
import { available, startApi, dropOrg, type ApiHarness } from './harness.ts'
import type { Clock } from '../src/clock.ts'

/** The handler, with a GitHub that is as the event says. An event given a `late` is
 *  an old one, and then GitHub stays as it was. */
const hub = new FakeRepositoryApi()
const handleDelivery: typeof handleOnly = (pool, clock, event, payload, deps) => {
  if (!deps.late) hub.happened(event, payload)
  return handleOnly(pool, clock, event, payload, { api: hub, ...deps })
}

const { privateKey } = generateKeyPairSync('rsa', {
  modulusLength: 2048,
  privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
  publicKeyEncoding: { type: 'spki', format: 'pem' },
})

const SECRET = 'a-webhook-secret'

/** A clock that does not move, so the JWT claims are checkable arithmetic
 *  rather than a range. sleep resolves immediately: nothing here waits, and a
 *  test that actually slept would be one somebody eventually deletes. */
const frozen: Clock = {
  now: () => new Date('2026-08-28T12:00:00Z'),
  monotonicMs: () => 0,
  sleep: async () => {},
}

function sign(body: string, secret = SECRET): string {
  return 'sha256=' + createHmac('sha256', secret).update(body, 'utf8').digest('hex')
}

// ---------------------------------------------------------------------------

describe('reading the App configuration', () => {
  test('nothing set is null, not an error', () => {
    // A control plane with no GitHub App is a supported installation. Throwing
    // here would turn "you have not created an App yet" into a crash loop.
    assert.equal(appConfigFrom({}), null)
  })

  test('half configured is refused', () => {
    // The dangerous middle. A webhook secret with no private key produces an
    // endpoint that verifies deliveries perfectly and can do nothing with
    // them, which looks like it is working.
    assert.throws(
      () => appConfigFrom({ AF_GITHUB_APP_WEBHOOK_SECRET: SECRET }),
      /half configured/,
    )
    assert.throws(
      () => appConfigFrom({ AF_GITHUB_APP_ID: '1', AF_GITHUB_APP_PRIVATE_KEY: privateKey }),
      /half configured/,
    )
  })

  test('a PEM flattened by an environment variable is put back together', () => {
    // Docker -e, a Kubernetes secret edited by hand, and a shell that lost its
    // quoting all turn the newlines into backslash-n. The result is a
    // valid-looking key that Node refuses with a message about DECODER
    // routines, which sends whoever reads it somewhere else entirely.
    const flattened = privateKey.replace(/\n/g, '\\n')
    assert.notEqual(flattened, privateKey)
    assert.equal(normalisePem(flattened).trim(), privateKey.trim())
  })

  test('a base64 PEM is accepted, because it survives every transport', () => {
    const encoded = Buffer.from(privateKey, 'utf8').toString('base64')
    assert.equal(normalisePem(encoded).trim(), privateKey.trim())
  })

  test('an empty value is empty rather than a broken key', () => {
    assert.equal(normalisePem(''), '')
    assert.equal(normalisePem('   '), '')
  })
})

describe('the App JWT', () => {
  const clock = frozen
  const config = { appId: '4756201', privateKey, webhookSecret: SECRET }

  test('is issued in the past and expires inside ten minutes', () => {
    // GitHub refuses a token issued in the future and one older than ten
    // minutes. A container whose clock is a few seconds ahead of GitHub's is
    // ordinary, and the 401 it produces says nothing about clocks.
    const [, payload] = appJwt(config, clock).split('.')
    const claims = JSON.parse(Buffer.from(payload!, 'base64url').toString('utf8')) as {
      iat: number
      exp: number
      iss: string
    }
    const now = Math.floor(clock.now().getTime() / 1000)
    assert.ok(claims.iat < now, 'iat must be backdated')
    assert.ok(now - claims.iat <= 120, 'iat must not be backdated absurdly')
    assert.ok(claims.exp - now < 600, 'exp must be inside the ten minutes GitHub allows')
    assert.ok(claims.exp > now, 'exp must be in the future')
    assert.equal(claims.iss, '4756201')
  })

  test('is RS256 and carries a signature', () => {
    const [header, , signature] = appJwt(config, clock).split('.')
    assert.equal(
      JSON.parse(Buffer.from(header!, 'base64url').toString('utf8')).alg,
      'RS256',
    )
    assert.ok((signature ?? '').length > 100)
  })

  test('a key Node cannot read is named as such, not left to the cipher', () => {
    assert.throws(
      () => appJwt({ ...config, privateKey: 'not a key' }, clock),
      (err: Error) => err instanceof GitHubAppError && /not a private key/.test(err.message),
    )
  })
})

describe('verifying a delivery', () => {
  const body = JSON.stringify({ action: 'created', emoji: '🎉', n: 1.0 })

  test('a real signature passes', () => {
    assert.ok(verifySignature(SECRET, body, sign(body)))
  })

  test('the raw body is what is signed, not a re-serialised one', () => {
    // THE ONE THAT BREAKS IN PRODUCTION. A verifier that re-serialises works
    // until a payload contains a unicode escape, a float that formats
    // differently, or keys in an order JSON.stringify does not reproduce.
    const raw = '{"b":1,"a":2,"s":"\\u00e9"}'
    assert.notEqual(JSON.stringify(JSON.parse(raw)), raw)
    assert.ok(verifySignature(SECRET, raw, sign(raw)))
  })

  test('a missing header is refused rather than throwing', () => {
    assert.equal(verifySignature(SECRET, body, undefined), false)
    assert.equal(verifySignature(SECRET, body, ''), false)
  })

  test('a signature for another secret is refused', () => {
    assert.equal(verifySignature(SECRET, body, sign(body, 'someone-elses-secret')), false)
  })

  test('a signature of the wrong length is refused rather than throwing', () => {
    // timingSafeEqual throws on a length mismatch, and a throw here would be a
    // 500 for what is simply a wrong signature.
    assert.equal(verifySignature(SECRET, body, 'sha256=short'), false)
    assert.equal(verifySignature(SECRET, body, 'nonsense'), false)
  })

  test('a body changed by one byte is refused', () => {
    const signature = sign(body)
    assert.equal(verifySignature(SECRET, body.replace('created', 'deleted'), signature), false)
  })
})

describe('installation tokens', () => {
  const clock = frozen
  const config = { appId: '1', privateKey, webhookSecret: SECRET }

  test('are cached, so a page of ten repositories mints one token', async () => {
    let calls = 0
    const tokens = new InstallationTokens(config, clock, (async () => {
      calls++
      return new Response(
        JSON.stringify({ token: 'ghs_x', expires_at: '2026-08-28T13:00:00Z' }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      )
    }) as unknown as typeof fetch)

    assert.equal(await tokens.for(42), 'ghs_x')
    assert.equal(await tokens.for(42), 'ghs_x')
    assert.equal(await tokens.for(42), 'ghs_x')
    assert.equal(calls, 1)
  })

  test('a token near its expiry is replaced, not used', async () => {
    // Expired a minute early on purpose. A token valid when this process checks
    // it and expired when GitHub checks it is a 401 in the middle of an
    // operation, and a minute is longer than any request here takes.
    let calls = 0
    const tokens = new InstallationTokens(config, clock, (async () => {
      calls++
      return new Response(
        JSON.stringify({ token: `ghs_${calls}`, expires_at: '2026-08-28T12:00:30Z' }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      )
    }) as unknown as typeof fetch)

    assert.equal(await tokens.for(42), 'ghs_1')
    assert.equal(await tokens.for(42), 'ghs_2')
    assert.equal(calls, 2)
  })

  test('a 404 says what it usually means', async () => {
    // GitHub answers 404 for an installation this App cannot see, which is what
    // a wrong App ID looks like rather than a missing installation. Somebody
    // reading "404" goes and looks at the installation, which is fine.
    const tokens = new InstallationTokens(config, clock, (async () =>
      new Response('{}', { status: 404 })) as unknown as typeof fetch)
    await assert.rejects(() => tokens.for(42), /App ID does not match the private key/)
  })

  /**
   * The lookup that answers "was Actions write actually granted here".
   *
   * It is the only honest answer to that question, and the reason it exists is
   * a distinction nothing else in this file makes: an App DECLARING a
   * permission and an installation HOLDING it are different facts. Widening an
   * App's permissions asks every installation to accept the new grant and
   * changes nothing at all until a person does, so the App's own settings page
   * can read `actions: write` while every installation of it still refuses a
   * dispatch with 403.
   */
  describe('which installation covers a repository', () => {
    function answering(status: number, body: string, seen: string[] = []) {
      return new InstallationTokens(config, clock, (async (input: string | URL) => {
        seen.push(String(input))
        return new Response(body, { status })
      }) as unknown as typeof fetch)
    }

    test('reports the permissions the installation actually holds', async () => {
      const seen: string[] = []
      const tokens = answering(
        200,
        JSON.stringify({ id: 157834739, permissions: { actions: 'write', metadata: 'read' } }),
        seen,
      )
      const installed = await tokens.onRepository('acme/store front')
      assert.deepEqual(installed, {
        id: 157834739,
        permissions: { actions: 'write', metadata: 'read' },
      })
      // Owner and name are two path segments, not one containing a %2F, and
      // the name is still escaped inside its own segment.
      assert.match(seen[0]!, /\/repos\/acme\/store%20front\/installation$/)
    })

    test('an installation GitHub reports without a permissions map is empty, not undefined', async () => {
      // A caller reads `permissions.actions`, and an undefined map there is a
      // TypeError on the diagnosis path rather than an answer on it.
      const tokens = answering(200, JSON.stringify({ id: 7 }))
      assert.deepEqual((await tokens.onRepository('acme/storefront'))?.permissions, {})
    })

    test('404 is the answer and not a failure', async () => {
      // It is what GitHub says both for a repository this App holds no
      // installation on and for one that does not exist. Null lets the caller
      // separate those with a second question; throwing would not.
      const tokens = answering(404, '{"message":"Not Found"}')
      assert.equal(await tokens.onRepository('acme/storefront'), null)
    })

    test('anything else throws rather than reading as no installation', async () => {
      // A rate limit read as "the App is not installed" would tell somebody to
      // install an App that is already installed.
      const tokens = answering(429, '{"message":"API rate limit exceeded"}')
      await assert.rejects(
        () => tokens.onRepository('acme/storefront'),
        /refused to say which installation covers acme\/storefront: 429/,
      )
    })
  })
})

describe('slugs', () => {
  test('an uppercase login becomes a slug the constraint accepts', () => {
    // organizations_slug_shape is ^[a-z0-9][a-z0-9-]{0,62}$. A login with a
    // capital letter would violate it, so an installation from such an account
    // would fail on a constraint rather than work.
    assert.equal(slugFor('AntiFailure'), 'antifailure')
    assert.equal(slugFor('Some.Org'), 'some-org')
    assert.match(slugFor('a'.repeat(80)), /^[a-z0-9][a-z0-9-]{0,62}$/)
  })

  test('a login with no usable characters is refused rather than producing ""', () => {
    // An empty slug would violate the constraint too, with an error naming the
    // constraint rather than the login.
    assert.throws(() => slugFor('---'), /no characters/)
  })
})

// ---------------------------------------------------------------------------

describe('what a delivery writes', {
  skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  let api: ApiHarness
  const account = { login: 'delivery-test-org', type: 'Organization' }
  const clock = frozen

  before(async () => {
    api = await startApi()
  })
  after(async () => {
    const rows = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations
      WHERE github_login IN ('delivery-test-org', 'other-org', 'stranger-org')`
    for (const row of rows) await dropOrg(api.admin, row.id)
    await api.close()
  })

  const installation = { id: 900123, account }

  test('an installation creates the organization and the installation row', async () => {
    // The row sign-in reads to decide which organizations somebody may enter.
    // Nothing wrote it before this: every person who signed in landed in no
    // organization, and the console rendered an empty state that looked like a
    // bug rather than like a missing installation.
    const out = await handleDelivery(api.pool, clock, 'installation', {
      action: 'created',
      installation,
      repositories: [{ id: 1, full_name: 'delivery-test-org/app', private: true, default_branch: 'main' }],
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true)

    const [org] = await api.admin<{ id: string; slug: string }[]>`
      SELECT id, slug FROM organizations WHERE github_login = 'delivery-test-org'`
    assert.ok(org, 'no organization was created')
    assert.equal(org!.slug, 'delivery-test-org')

    const [inst] = await api.admin<{ installation_id: string; suspended_at: Date | null }[]>`
      SELECT installation_id, suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.ok(inst)
    assert.equal(inst!.suspended_at, null)

    const [repo] = await api.admin<{ full_name: string; archived_at: Date | null }[]>`
      SELECT full_name, archived_at FROM repositories WHERE org_id = ${org!.id}`
    assert.equal(repo!.full_name, 'delivery-test-org/app')
    assert.equal(repo!.archived_at, null)
  })

  test('the same installation arriving twice is not a second organization', async () => {
    // A delivery can arrive twice. An endpoint that created a tenant per delivery would
    // turn a retry into a duplicate customer.
    await handleDelivery(api.pool, clock, 'installation', {
      action: 'new_permissions_accepted',
      installation,
      repositories: [{ id: 1, full_name: 'delivery-test-org/app' }],
    }, { github: api.github, analytics: api.analytics })
    const rows = await api.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM organizations WHERE github_login = 'delivery-test-org'`
    assert.equal(rows[0]!.n, 1)
  })

  test('adding a repository records it, removing one archives rather than deletes', async () => {
    await handleDelivery(api.pool, clock, 'installation_repositories', {
      action: 'added',
      installation,
      repositories_added: [{ id: 2, full_name: 'delivery-test-org/docs' }],
      repositories_removed: [],
    }, { github: api.github, analytics: api.analytics })
    const [added] = await api.admin<{ full_name: string }[]>`
      SELECT full_name FROM repositories WHERE full_name = 'delivery-test-org/docs'`
    assert.ok(added)

    await handleDelivery(api.pool, clock, 'installation_repositories', {
      action: 'removed',
      installation,
      repositories_added: [],
      repositories_removed: [{ id: 2, full_name: 'delivery-test-org/docs' }],
    }, { github: api.github, analytics: api.analytics })
    // THE ROW IS STILL THERE. A repository removed from an installation has
    // runs, verdicts and artifacts that happened, and deleting it cascades them
    // away. The history of what this product found is the product.
    const [archived] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE full_name = 'delivery-test-org/docs'`
    assert.ok(archived, 'the repository row was deleted rather than archived')
    assert.notEqual(archived!.archived_at, null)
  })

  test('re-adding a repository un-archives it', async () => {
    await handleDelivery(api.pool, clock, 'installation_repositories', {
      action: 'added',
      installation,
      repositories_added: [{ id: 2, full_name: 'delivery-test-org/docs' }],
      repositories_removed: [],
    }, { github: api.github, analytics: api.analytics })
    const [row] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE full_name = 'delivery-test-org/docs'`
    assert.equal(row!.archived_at, null)
  })

  test('an uninstall suspends rather than forgets', async () => {
    // Sign-in already ignores a suspended installation, so the access
    // consequence is identical. What is kept is the answer to "when did they
    // uninstall", which is the first question anybody asks about a customer
    // who left.
    await handleDelivery(api.pool, clock, 'installation', { action: 'deleted', installation }, { github: api.github, analytics: api.analytics })
    const [row] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.ok(row, 'the installation row was deleted')
    assert.notEqual(row!.suspended_at, null)
  })

  test('reinstalling clears the suspension', async () => {
    await handleDelivery(api.pool, clock, 'installation', { action: 'created', installation }, { github: api.github, analytics: api.analytics })
    const [row] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.equal(row!.suspended_at, null)
  })

  test('a delivery cannot write a repository into another tenant', async () => {
    // The claim the row-level security policy exists for. The payload names one
    // account; a repository whose full_name points somewhere else still lands
    // under that account's organization, because the policy keys on the
    // installation rather than on the name in the string.
    await handleDelivery(api.pool, clock, 'installation', {
      action: 'created',
      installation: { id: 900999, account: { login: 'other-org', type: 'Organization' } },
      repositories: [{ id: 9, full_name: 'delivery-test-org/app' }],
    }, { github: api.github, analytics: api.analytics })

    const rows = await api.admin<{ slug: string }[]>`
      SELECT o.slug FROM repositories r JOIN organizations o ON o.id = r.org_id
      WHERE r.full_name = 'delivery-test-org/app' ORDER BY o.slug`
    // One row per organization that legitimately has it, and the two are
    // separate rows in separate tenants rather than one row that moved.
    assert.deepEqual(rows.map((r) => r.slug), ['delivery-test-org', 'other-org'])
  })

  test('a repository event carries no installation.account, and is handled anyway', async () => {
    // The shape this got wrong for its whole life. GitHub sends the FULL
    // installation object -- the one with `account` on it -- only on
    // `installation` and `installation_repositories`. Every other event, this
    // one included, carries the minimal `{ id, node_id }`. Reading the account
    // off it meant every repository delivery answered "no repository in the
    // payload", with a 200, so nothing retried and nothing was logged as
    // wrong. Real deliveries from the staging App confirmed it: installation
    // keys were exactly ['id', 'node_id'].
    //
    // The owner is on the repository and on the organization, in the same
    // signed body, and is trusted for exactly the same reason.
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'edited',
      installation: { id: 900123, node_id: 'MDIzOk...' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 77,
        full_name: 'delivery-test-org/renamed',
        private: false,
        default_branch: 'trunk',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)

    const [row] = await api.admin<{ full_name: string; default_branch: string }[]>`
      SELECT full_name, default_branch FROM repositories
      WHERE full_name = 'delivery-test-org/renamed'`
    assert.ok(row, 'the repository event wrote nothing')
    assert.equal(row!.default_branch, 'trunk')
  })

  test('a repository event with only repository.owner still names its account', async () => {
    // A repository owned by a personal account has no `organization` on the
    // payload at all. The owner on the repository is the fallback, and it is
    // the reason this reads two places rather than one.
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'created',
      installation: { id: 900123, node_id: 'x' },
      repository: {
        id: 78,
        full_name: 'delivery-test-org/second',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    const [row] = await api.admin<{ full_name: string }[]>`
      SELECT full_name FROM repositories WHERE full_name = 'delivery-test-org/second'`
    assert.ok(row)
  })

  test('a repository event that names no owner at all is answered, not thrown', async () => {
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'edited',
      installation: { id: 900123, node_id: 'x' },
      repository: { id: 79, full_name: 'nobody/nothing' },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, false)
    assert.match(out.detail, /no repository/)
  })

  test('a repository event archives on delete', async () => {
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'deleted',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 78,
        full_name: 'delivery-test-org/second',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    const [row] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE full_name = 'delivery-test-org/second'`
    assert.ok(row, 'the row was deleted rather than archived')
    assert.notEqual(row!.archived_at, null)
  })

  // -------------------------------------------------------------------------
  // Renames and transfers. Every table of consequence points at
  // repositories.id, so the row IS the history, and both of these used to fork
  // it: the upsert keyed on (org_id, full_name) inserted a second row under the
  // new name and left the first one live under a name GitHub no longer served.
  // -------------------------------------------------------------------------

  test('a rename keeps the row and changes the name on it', async () => {
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'created',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 88,
        full_name: 'delivery-test-org/original',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    const [before] = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'delivery-test-org/original'`
    assert.ok(before, 'the created event wrote nothing')

    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'renamed',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      changes: { repository: { name: { from: 'original' } } },
      repository: {
        id: 88,
        full_name: 'delivery-test-org/renamed-again',
        private: false,
        default_branch: 'trunk',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    assert.match(out.detail, /renamed to delivery-test-org\/renamed-again/)

    const [after] = await api.admin<{ id: string; github_id: string }[]>`
      SELECT id, github_id::text AS github_id FROM repositories
      WHERE full_name = 'delivery-test-org/renamed-again'`
    assert.ok(after, 'no row carries the new name')
    assert.equal(after!.id, before!.id, 'the rename created a second row instead of renaming the first')
    const stale = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'delivery-test-org/original'`
    assert.equal(stale.length, 0, 'the old name is still a row')
  })

  test('the next delivery after a rename finds the renamed row', async () => {
    // The whole point of keeping the id: the next event about this repository
    // arrives under the new name and has to land on the row with the history.
    const [before] = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'delivery-test-org/renamed-again'`
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'archived',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 88,
        full_name: 'delivery-test-org/renamed-again',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    const [row] = await api.admin<{ id: string; archived_at: Date | null }[]>`
      SELECT id, archived_at FROM repositories WHERE full_name = 'delivery-test-org/renamed-again'`
    assert.equal(row!.id, before!.id)
    assert.notEqual(row!.archived_at, null, 'the archive after the rename missed the row')
  })

  test('a rename finds a row that predates github_id by its old name', async () => {
    // Rows written before the id was recorded have github_id NULL. The old
    // name is what GitHub sends for exactly this purpose, and the rename
    // records the id on the way through so the next one need not.
    const [org] = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = 'delivery-test-org'`
    const [legacy] = await api.admin<{ id: string }[]>`
      INSERT INTO repositories (org_id, full_name) VALUES (${org!.id}, 'delivery-test-org/legacy')
      RETURNING id`
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'renamed',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      changes: { repository: { name: { from: 'legacy' } } },
      repository: {
        id: 5555,
        full_name: 'delivery-test-org/modern',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    const [row] = await api.admin<{ id: string; github_id: string | null }[]>`
      SELECT id, github_id::text AS github_id FROM repositories
      WHERE full_name = 'delivery-test-org/modern'`
    assert.equal(row?.id, legacy!.id, 'the rename by old name did not find the row')
    assert.equal(row?.github_id, '5555', 'the rename did not record the id it was given')
  })

  test('a rename onto a name a stale row still holds falls back and says so', async () => {
    // GitHub allows the rename because nobody on GitHub holds the name. This
    // table can: a repository deleted years ago is archived here, not removed.
    // Renaming onto it would violate the unique constraint and answer 500,
    // and the same 500 however often it is sent. So the delivery is answered, the old row
    // is archived, and the outcome says the record starts over.
    const [org] = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = 'delivery-test-org'`
    await api.admin`
      INSERT INTO repositories (org_id, full_name, github_id, archived_at)
      VALUES (${org!.id}, 'delivery-test-org/taken', 1, now())`
    const [live] = await api.admin<{ id: string }[]>`
      INSERT INTO repositories (org_id, full_name, github_id)
      VALUES (${org!.id}, 'delivery-test-org/moving-onto-taken', 6666) RETURNING id`
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'renamed',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      changes: { repository: { name: { from: 'moving-onto-taken' } } },
      repository: {
        id: 6666,
        full_name: 'delivery-test-org/taken',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    assert.match(out.detail, /already held that name/)
    const [old] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE id = ${live!.id}`
    assert.notEqual(old!.archived_at, null, 'the row that lost its name is still live')
    const [taken] = await api.admin<{ archived_at: Date | null; github_id: string }[]>`
      SELECT archived_at, github_id::text AS github_id FROM repositories
      WHERE full_name = 'delivery-test-org/taken'`
    assert.equal(taken!.archived_at, null, 'the name that is live on GitHub reads as archived here')
    assert.equal(taken!.github_id, '6666')
  })

  test('a transfer to an owner with no installation archives, and mints no tenant', async () => {
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'created',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 90,
        full_name: 'delivery-test-org/moving',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    const [before] = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'delivery-test-org/moving'`

    // The defensive case. The delivery names the OLD owner's installation and
    // a new owner this control plane has never seen. Before this, the handler
    // created an organization for stranger-org and pointed installation
    // 900123 at it, taking it away from delivery-test-org.
    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'transferred',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'stranger-org' },
      changes: { owner: { from: { organization: { login: 'delivery-test-org' } } } },
      repository: {
        id: 90,
        full_name: 'stranger-org/moving',
        owner: { login: 'stranger-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    assert.match(out.detail, /archived under delivery-test-org/)
    assert.match(out.detail, /no installation here/)

    const [old] = await api.admin<{ id: string; archived_at: Date | null; org_id: string }[]>`
      SELECT id, archived_at, org_id FROM repositories WHERE id = ${before!.id}`
    assert.notEqual(old!.archived_at, null, 'the old owner still reads the repository as live')
    const strangers = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = 'stranger-org'`
    assert.equal(strangers.length, 0, 'a tenant was minted for an owner that never installed the App')
    const [installation] = await api.admin<{ account_login: string }[]>`
      SELECT account_login FROM github_installations WHERE installation_id = 900123`
    assert.equal(installation!.account_login, 'delivery-test-org', 'the installation changed hands')
    const orphans = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'stranger-org/moving'`
    assert.equal(orphans.length, 0, 'a row was written for an owner with no tenant')
  })

  test('a transfer to an owner with an installation archives here and records there', async () => {
    // other-org holds installation 900999 from the cross-tenant test above.
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'created',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 91,
        full_name: 'delivery-test-org/moving-known',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    const [before] = await api.admin<{ id: string }[]>`
      SELECT id FROM repositories WHERE full_name = 'delivery-test-org/moving-known'`

    const out = await handleDelivery(api.pool, clock, 'repository', {
      action: 'transferred',
      installation: { id: 900999, node_id: 'x' },
      organization: { login: 'other-org' },
      changes: { owner: { from: { organization: { login: 'delivery-test-org' } } } },
      repository: {
        id: 91,
        full_name: 'other-org/moving-known',
        owner: { login: 'other-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true, out.detail)
    assert.match(out.detail, /recorded under other-org/)

    const [old] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE id = ${before!.id}`
    assert.notEqual(old!.archived_at, null, 'the old owner still reads the repository as live')
    const [fresh] = await api.admin<{ id: string; slug: string; archived_at: Date | null }[]>`
      SELECT r.id, o.slug, r.archived_at FROM repositories r JOIN organizations o ON o.id = r.org_id
      WHERE r.full_name = 'other-org/moving-known'`
    assert.ok(fresh, 'nothing was recorded for the new owner')
    assert.equal(fresh!.slug, 'other-org')
    assert.equal(fresh!.archived_at, null)
    assert.notEqual(fresh!.id, before!.id, 'the row crossed tenants')
  })

  test('an event this control plane does not act on is answered, not failed', async () => {
    // A 500 says we failed. Answering 500 to an event that will be refused
    // identically every time is a retry storm.
    for (const event of ['push', 'pull_request', 'member', 'organization', 'star']) {
      const out = await handleDelivery(api.pool, clock, event, { action: 'created' }, { github: api.github, analytics: api.analytics })
      assert.equal(out.handled, false, event)
      assert.ok(out.detail.length > 0, event)
    }
  })

  test('a ping is acknowledged, because that is what GitHub sends first', async () => {
    const out = await handleDelivery(api.pool, clock, 'ping', {}, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, true)
  })

  test('a payload with no installation is answered rather than throwing', async () => {
    const out = await handleDelivery(api.pool, clock, 'installation', { action: 'created' }, { github: api.github, analytics: api.analytics })
    assert.equal(out.handled, false)
    assert.match(out.detail, /no installation/)
  })

  // -------------------------------------------------------------------------
  // Orderings. GitHub does not promise that deliveries arrive in the order the
  // events happened: a delivery that answered 5xx comes back later, and two
  // deliveries in flight at once land in whatever order the network gives them.
  // So every ordering that can reach `suspended_at` gets a case here, because
  // that column is what sign-in reads to decide who may enter a tenant.
  // -------------------------------------------------------------------------

  test('a repository event arriving after a suspend does not un-suspend', async () => {
    // suspend-then-repository. The owner suspends the App; a `repository`
    // delivery from before the suspension is retried afterwards. The retry must
    // not restore access the owner took away.
    await handleDelivery(api.pool, clock, 'installation', { action: 'suspend', installation }, { github: api.github, analytics: api.analytics })
    await handleDelivery(api.pool, clock, 'repository', {
      action: 'edited',
      installation: { id: 900123, node_id: 'x' },
      organization: { login: 'delivery-test-org' },
      repository: {
        id: 77,
        full_name: 'delivery-test-org/renamed',
        owner: { login: 'delivery-test-org', type: 'Organization' },
      },
    }, { github: api.github, analytics: api.analytics, late: clock.now() })
    const [row] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.notEqual(
      row!.suspended_at,
      null,
      'a repository delivery restored a suspended installation, and sign-in grants membership on suspended_at IS NULL',
    )
  })

  test('an installation_repositories event arriving after an uninstall does not un-suspend', async () => {
    // deleted-then-installation_repositories. Same shape, different event, and
    // it is the one that carries the full installation object, so it looked
    // most like a legitimate reason to write the row.
    await handleDelivery(api.pool, clock, 'installation', { action: 'deleted', installation }, { github: api.github, analytics: api.analytics })
    await handleDelivery(api.pool, clock, 'installation_repositories', {
      action: 'added',
      installation,
      repositories_added: [{ id: 2002, full_name: 'delivery-test-org/after-uninstall' }],
      repositories_removed: [],
    }, { github: api.github, analytics: api.analytics, late: clock.now() })
    const [row] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.notEqual(row!.suspended_at, null, 'an uninstalled App was reconnected by a repository list')
    // Nor is the repository recorded: there is no installation that covers it.
    const [repo] = await api.admin<{ archived_at: Date | null }[]>`
      SELECT archived_at FROM repositories WHERE full_name = 'delivery-test-org/after-uninstall'`
    assert.equal(repo, undefined)
  })

  test('unsuspend and reinstall still clear the suspension', async () => {
    // The other half, so the fix above cannot be "never clear it". These are
    // the two deliveries that mean the installation is live again, and they are
    // the only two allowed to say so.
    await handleDelivery(api.pool, clock, 'installation', { action: 'unsuspend', installation }, { github: api.github, analytics: api.analytics })
    const [unsuspended] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.equal(unsuspended!.suspended_at, null)

    await handleDelivery(api.pool, clock, 'installation', { action: 'suspend', installation }, { github: api.github, analytics: api.analytics })
    await handleDelivery(api.pool, clock, 'installation', { action: 'created', installation }, { github: api.github, analytics: api.analytics })
    const [reinstalled] = await api.admin<{ suspended_at: Date | null }[]>`
      SELECT suspended_at FROM github_installations WHERE installation_id = 900123`
    assert.equal(reinstalled!.suspended_at, null)
  })
})

// ---------------------------------------------------------------------------

describe('the webhook endpoint', {
  skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL',
}, () => {
  // The endpoint rather than the handler. What is new here is that this is the
  // only unauthenticated route in the server that writes anything, so the tests
  // are about what it refuses.

  let api: ApiHarness

  before(async () => {
    api = await startApi({
      githubWebhookSecret: SECRET,
      forgetInstallationToken: (id) => {
        handlerRuns.push(id)
        if (failNextRun) {
          failNextRun = false
          throw new Error('the handler failed, as this test asked')
        }
      },
    })
  })
  after(async () => {
    const rows = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations
      WHERE github_login IN ('endpoint-test-org', 'replay-test-org', 'concurrent-test-org',
                             'stale-claim-org', 'two-retries-org', 'fine-claim-org',
                             'slow-claim-org')`
    for (const row of rows) await dropOrg(api.admin, row.id)
    await api.admin`DELETE FROM github_deliveries WHERE delivery_id LIKE ${'%-' + run} 
      OR delivery_id LIKE ${'test-delivery-' + run + '-%'}`
    await api.close()
  })

  // A DIFFERENT DELIVERY IDENTIFIER EVERY TIME, unless a test asks for the same
  // one. That is what GitHub does, and the default used to be one constant
  // here, which made every delivery after the first a replay the moment the
  // ledger existed. Worth keeping as a shape: a fixture that reuses an
  // identifier is a fixture that cannot see a replay fence working OR failing.
  // Unique to this PROCESS. The ledger is durable, so a fixed identifier makes
  // every delivery of a second run a replay of the first run's, and a suite
  // that died before its cleanup would leave every later run reporting the
  // state its predecessor left.
  const run = randomUUID().slice(0, 8)
  let deliveries = 0
  async function deliver(
    event: string,
    payload: unknown,
    opts: { signature?: string; secret?: string; deliveryId?: string } = {},
  ) {
    const body = JSON.stringify(payload)
    const headers: Record<string, string> = {
      'content-type': 'application/json',
      'x-github-event': event,
      'x-github-delivery': opts.deliveryId
        ? `${opts.deliveryId}-${run}`
        : `test-delivery-${run}-${(deliveries += 1)}`,
    }
    const signature = opts.signature ?? sign(body, opts.secret ?? SECRET)
    if (signature) headers['x-hub-signature-256'] = signature
    const res = await api.fetch('/webhooks/github', { method: 'POST', headers, body })
    return { status: res.status, body: await res.text() }
  }

  // The installation of every delivery whose handler ran. The handler drops the
  // cached token first thing, before it writes, so this counts runs and not
  // answers.
  const handlerRuns: number[] = []
  let failNextRun = false
  const runsFor = (id: number) => handlerRuns.filter((seen) => seen === id).length

  /** Waits for something another request does, and fails by name if it does not. */
  async function eventually(what: string, check: () => boolean | Promise<boolean>) {
    const deadline = Date.now() + 20_000
    while (!(await check())) {
      if (Date.now() > deadline) assert.fail(`never happened: ${what}`)
      await new Promise((resolve) => setTimeout(resolve, 10))
    }
  }

  /** Runs `during` while another connection holds the one row `lock` selects.
   *  The row is let go however `during` ends, so a failure cannot leave a
   *  request waiting. */
  async function whileRowIsHeld(
    lock: (tx: ApiHarness['admin']) => Promise<readonly unknown[]>,
    during: () => Promise<void>,
  ) {
    await api.admin.begin(async (tx) => {
      const held = await lock(tx as unknown as ApiHarness['admin'])
      assert.equal(held.length, 1, 'there is no row to hold, so nothing would wait')
      await during()
    })
  }

  /**
   * The hour of wrong answers, closed end to end.
   *
   * Not a unit test of `forget`, because the defect was never that `forget` did
   * not work. It was that nothing called it: a real `InstallationTokens` holds
   * a token for a full hour, GitHub invalidates the outstanding ones the moment
   * a grant changes, and the delivery saying so did nothing to the cache. On
   * 2026-08-31 that put a 403 in front of a person from 00:38:54Z, when the
   * Actions write grant was accepted, until roughly 01:36Z, when the token it
   * was still using finally expired.
   *
   * So this runs the real cache, delivers a real signed `installation` webhook
   * over HTTP, and asks whether the NEXT mint is a new token. A test that
   * asserted `forget` empties a Map would have passed on every day of that
   * hour.
   */
  test('a permission acceptance invalidates the cached token, over HTTP', async () => {
    let minted = 0
    const tokens = new InstallationTokens(
      { appId: '1', privateKey, webhookSecret: SECRET },
      frozen,
      (async () => {
        minted++
        return new Response(
          JSON.stringify({ token: `ghs_${minted}`, expires_at: '2026-08-28T13:00:00Z' }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        )
      }) as unknown as typeof fetch,
    )
    const wired = await startApi({
      githubWebhookSecret: SECRET,
      forgetInstallationToken: (id) => tokens.forget(id),
    })
    try {
      // A token, cached the way a page load caches one.
      assert.equal(await tokens.for(4242), 'ghs_1')
      assert.equal(await tokens.for(4242), 'ghs_1', 'the cache is not caching')
      assert.equal(minted, 1)

      // The delivery GitHub sends the instant somebody accepts a permission.
      const body = JSON.stringify({
        action: 'new_permissions_accepted',
        installation: {
          id: 4242,
          account: { login: `forget-test-${run}`, type: 'Organization' },
        },
        repositories: [],
      })
      const res = await wired.fetch('/webhooks/github', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'x-github-event': 'installation',
          // Suffixed with `run`, like every other delivery in this file, and
          // for a reason the fixed id hid. `claimDelivery` is keyed on the
          // delivery id, so a second run of this test against a database that
          // already holds the row is answered as a REPLAY and never reaches
          // handleDelivery at all. With a fixed id the test passes exactly once
          // per database: green in CI, which builds a fresh one, and red for
          // anybody who runs the suite twice. It also made the mutation proof
          // meaningless, because a broken build and a replayed delivery fail
          // with the same assertion.
          'x-github-delivery': `forget-test-${run}`,
          'x-hub-signature-256': sign(body, SECRET),
        },
        body,
      })
      assert.equal(res.status, 200, await res.text())

      // The clock has not moved, so the cached token is still inside its hour.
      // Anything but a fresh one here means the delivery changed nothing.
      assert.equal(await tokens.for(4242), 'ghs_2', 'the cached token survived the delivery')
      assert.equal(minted, 2)
    } finally {
      await wired.admin`DELETE FROM github_deliveries WHERE delivery_id = ${`forget-test-${run}`}`
      const rows = await wired.admin<{ id: string }[]>`
        SELECT id FROM organizations WHERE github_login = ${`forget-test-${run}`}`
      for (const row of rows) await dropOrg(wired.admin, row.id)
      await wired.close()
    }
  })

  test('an unsigned delivery is refused and writes nothing', async () => {
    const res = await deliver(
      'installation',
      {
        action: 'created',
        installation: { id: 901000, account: { login: 'endpoint-test-org', type: 'Organization' } },
      },
      { signature: '' },
    )
    assert.equal(res.status, 401)
    const rows = await api.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM organizations WHERE github_login = 'endpoint-test-org'`
    assert.equal(rows[0]!.n, 0, 'an unsigned delivery created a tenant')
  })

  test('a delivery signed with the wrong secret is refused the same way', async () => {
    // The same answer for unsigned, wrongly signed, and signed for another
    // instance. A body that said which part failed would help somebody iterate
    // towards a valid signature.
    const res = await deliver(
      'installation',
      { action: 'created', installation: { id: 901000, account: { login: 'endpoint-test-org' } } },
      { secret: 'not-the-secret' },
    )
    assert.equal(res.status, 401)
    assert.match(res.body, /could not be verified/)
  })

  test('a signed delivery is acted on', async () => {
    const res = await deliver('installation', {
      action: 'created',
      installation: { id: 901000, account: { login: 'endpoint-test-org', type: 'Organization' } },
      repositories: [{ id: 5, full_name: 'endpoint-test-org/app' }],
    })
    assert.equal(res.status, 200)
    const [org] = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = 'endpoint-test-org'`
    assert.ok(org, 'a verified delivery wrote nothing')
    const [repo] = await api.admin<{ full_name: string }[]>`
      SELECT full_name FROM repositories WHERE org_id = ${org!.id}`
    assert.equal(repo!.full_name, 'endpoint-test-org/app')
  })

  test('the signature is checked before the body is parsed', async () => {
    // Order matters: parsing attacker-controlled JSON to decide whether to
    // trust it has it backwards. Unparseable AND unsigned answers 401, not 400.
    const res = await api.fetch('/webhooks/github', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-github-event': 'installation' },
      body: 'this is not json',
    })
    assert.equal(res.status, 401)
  })

  test('a signed body that is not JSON is a 400, not a 500', async () => {
    const body = 'still not json'
    const res = await api.fetch('/webhooks/github', {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        'x-github-event': 'installation',
        'x-hub-signature-256': sign(body),
      },
      body,
    })
    assert.equal(res.status, 400)
  })

  test('an event this control plane ignores is 200, so nobody sends it again', async () => {
    const res = await deliver('star', { action: 'created' })
    assert.equal(res.status, 200)
    assert.match(res.body, /"handled":false/)
  })

  test('with no App configured, a delivery is 503 rather than accepted unsigned', async () => {
    // 503, not 401: nothing is wrong with the request, this installation has no
    // App, and that is worth seeing in GitHub's delivery log as a
    // misconfiguration rather than as a rejection.
    const bare = await startApi()
    try {
      const body = JSON.stringify({ action: 'created' })
      const res = await bare.fetch('/webhooks/github', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'x-github-event': 'installation',
          'x-hub-signature-256': sign(body),
        },
        body,
      })
      assert.equal(res.status, 503)
    } finally {
      await bare.close()
    }
  })

  test('a delivery with no identifier is refused rather than handled unfenced', async () => {
    // The header has been on every delivery since webhooks existed, so a
    // delivery without one is not one GitHub sent. Handling it would mean
    // handling something that cannot be recorded, and the whole point of the
    // ledger is that nothing runs twice.
    const body = JSON.stringify({ action: 'created' })
    const res = await api.fetch('/webhooks/github', {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        'x-github-event': 'installation',
        'x-hub-signature-256': sign(body),
      },
      body,
    })
    assert.equal(res.status, 400)
  })

  test('ordering: the same delivery sent twice is handled once', async () => {
    // The HMAC says a delivery is genuine. It says nothing at all about it
    // being new, so a delivery captured off the wire verifies exactly as well
    // the second time.
    const payload = {
      action: 'created',
      installation: { id: 901777, account: { login: 'replay-test-org', type: 'Organization' } },
      repositories: [{ id: 71, full_name: 'replay-test-org/one' }],
    }
    const first = await deliver('installation', payload, { deliveryId: 'replay-fence-1' })
    assert.equal(first.status, 200)
    assert.doesNotMatch(first.body, /"replay":true/)

    // The second copy is answered without the handler running. Proven by the
    // effect rather than by the answer: a delivery that ran again would
    // rewrite updated_at on the installation row.
    const [before] = await api.admin<{ updated_at: Date }[]>`
      SELECT updated_at FROM github_installations WHERE installation_id = 901777`
    const second = await deliver('installation', payload, { deliveryId: 'replay-fence-1' })
    assert.equal(second.status, 200)
    assert.match(second.body, /"replay":true/)
    assert.equal(runsFor(901777), 1, 'the replay ran the handler again')
    const [after] = await api.admin<{ updated_at: Date }[]>`
      SELECT updated_at FROM github_installations WHERE installation_id = 901777`
    assert.equal(
      new Date(after!.updated_at).getTime(),
      new Date(before!.updated_at).getTime(),
      'the replay ran the handler again',
    )

    const [ledger] = await api.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM github_deliveries WHERE delivery_id = ${`replay-fence-1-${run}`}`
    assert.equal(ledger!.n, 1)
  })

  test('ordering: two copies of one delivery arriving at once run the handler once', async () => {
    // The case a primary key alone does not settle: the second copy arrives
    // while the first is still being handled, and has to be told to come back
    // rather than told it succeeded.
    //
    // The overlap is held open rather than hoped for. Two requests sent together
    // can also run one after the other, and then the second is rightly a replay.
    const payload = {
      action: 'created',
      installation: { id: 901778, account: { login: 'concurrent-test-org', type: 'Organization' } },
    }
    // A delivery of its own, so that the installation row exists to be held.
    assert.equal((await deliver('installation', payload)).status, 200)
    assert.equal(runsFor(901778), 1)

    let first: ReturnType<typeof deliver> | undefined
    let second: ReturnType<typeof deliver> | undefined
    try {
      await whileRowIsHeld(
        (tx) => tx`SELECT 1 FROM github_installations WHERE installation_id = 901778 FOR UPDATE`,
        async () => {
          first = deliver('installation', payload, { deliveryId: 'concurrent-fence-1' })
          await eventually('the first copy reached its handler', () => runsFor(901778) === 2)

          second = deliver('installation', payload, { deliveryId: 'concurrent-fence-1' })
          // Bounded, because without the fence the second copy runs the handler
          // too and waits for the same row.
          let answer: Awaited<ReturnType<typeof deliver>> | undefined
          void second.then((res) => { answer = res }, () => {})
          await eventually('the second copy was answered while the first was running', () =>
            answer !== undefined)
          // Never 200: answering success for work that is still running is how a
          // delivery is lost silently when that work fails.
          assert.equal(answer!.status, 503)
        },
      )
    } finally {
      await Promise.allSettled([first, second])
    }
    const done = await first!
    assert.equal(done.status, 200)
    assert.doesNotMatch(done.body, /"replay":true/)
    assert.equal(runsFor(901778), 2, 'the second copy ran the handler')

    const [ledger] = await api.admin<{ n: number }[]>`
      SELECT count(*)::int AS n FROM github_deliveries WHERE delivery_id = ${`concurrent-fence-1-${run}`}`
    assert.equal(ledger!.n, 1)
  })

  test('ordering: two retries of one abandoned claim run the handler once', async () => {
    // Both retries read the claim before either takes it over. Held there by a
    // lock on the ledger row: reading does not wait for it and writing does.
    const payload = {
      action: 'created',
      installation: { id: 901780, account: { login: 'two-retries-org', type: 'Organization' } },
    }
    const id = `two-retries-${run}`
    const abandoned = new Date(api.clock.now().getTime() - CLAIM_TAKEOVER_MS - 1000)
    await api.admin`
      INSERT INTO github_deliveries (delivery_id, event, action, received_at)
      VALUES (${id}, 'installation', 'created', ${abandoned})`

    let retries: ReturnType<typeof deliver>[] = []
    try {
      await whileRowIsHeld(
        (tx) => tx`SELECT 1 FROM github_deliveries WHERE delivery_id = ${id} FOR UPDATE`,
        async () => {
          retries = [1, 2].map(() => deliver('installation', payload, { deliveryId: 'two-retries' }))
          await eventually('both retries were waiting to take the claim over', async () => {
            const [waiting] = await api.admin<{ n: number }[]>`
              SELECT count(*)::int AS n FROM pg_stat_activity
              WHERE datname = current_database() AND wait_event_type = 'Lock'
                AND query LIKE '%UPDATE github_deliveries SET received_at%'`
            return waiting!.n === 2
          })
        },
      )
    } finally {
      await Promise.allSettled(retries)
    }
    const answers = await Promise.all(retries)
    assert.equal(runsFor(901780), 1, 'both retries ran the handler')
    assert.deepEqual(answers.map((a) => a.status).sort(), [200, 503])

    // The one that was told to come back does, and finds the work done.
    const later = await deliver('installation', payload, { deliveryId: 'two-retries' })
    assert.equal(later.status, 200)
    assert.match(later.body, /"replay":true/)
    assert.equal(runsFor(901780), 1)
  })

  test('an abandoned claim with microseconds in its time can still be taken over', async () => {
    // Postgres keeps microseconds and a JavaScript Date does not. A takeover that
    // compared through a Date would match no such row, and that delivery would be
    // refused forever.
    const id = `fine-claim-${run}`
    await api.admin`
      INSERT INTO github_deliveries (delivery_id, event, action, received_at)
      VALUES (${id}, 'installation', 'created', '2020-01-01 00:00:00.123456+00')`
    const res = await deliver('installation', {
      action: 'created',
      installation: { id: 901781, account: { login: 'fine-claim-org', type: 'Organization' } },
    }, { deliveryId: 'fine-claim' })
    assert.equal(res.status, 200)
    assert.equal(runsFor(901781), 1)
  })

  test('ordering: a claim a dead process left behind is taken over, not waited on forever', async () => {
    // A process killed mid-delivery leaves a claim nobody will ever stamp.
    // Without a takeover window that delivery is refused forever while looking
    // handled, which is the failure mode of every lease that is really a flag.
    const payload = {
      action: 'created',
      installation: { id: 901779, account: { login: 'stale-claim-org', type: 'Organization' } },
    }
    // The same identifier deliver() will send: it appends the per-process
    // suffix to an explicit one, so building it by hand has to append it too or
    // the seeded claim and the delivery are two different deliveries.
    const id = `stale-claim-${run}`

    // The claim, written the way a process that then died would have left it:
    // received, never stamped.
    await api.admin`
      INSERT INTO github_deliveries (delivery_id, event, action, received_at)
      VALUES (${id}, 'installation', 'created', ${api.clock.now()})`

    // Inside the window, the retry is told to come back rather than told it
    // succeeded, because the first attempt may still be running.
    const early = await deliver('installation', payload, { deliveryId: 'stale-claim' })
    assert.equal(early.status, 503)

    // Past it, the retry takes the claim and the delivery is handled.
    api.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    const late = await deliver('installation', payload, { deliveryId: 'stale-claim' })
    assert.equal(late.status, 200)
    assert.doesNotMatch(late.body, /"replay":true/)

    const [org] = await api.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = 'stale-claim-org'`
    assert.ok(org, 'the taken-over delivery was answered and did nothing')
    await dropOrg(api.admin, org!.id)
    await api.admin`DELETE FROM github_deliveries WHERE delivery_id = ${id}`
  })

  test('ordering: a slow attempt that fails does not give back a claim a retry has taken over', async () => {
    // The first attempt is still running when its two minutes are up, a retry
    // takes the delivery over, and then the first one fails. If it deleted the
    // claim, a third copy would find none and run beside the retry.
    const payload = {
      action: 'created',
      installation: { id: 901782, account: { login: 'slow-claim-org', type: 'Organization' } },
    }
    assert.equal((await deliver('installation', payload)).status, 200)
    assert.equal(runsFor(901782), 1)

    let slow: ReturnType<typeof deliver> | undefined
    let retry: ReturnType<typeof deliver> | undefined
    try {
      await whileRowIsHeld(
        (tx) => tx`SELECT 1 FROM github_installations WHERE installation_id = 901782 FOR UPDATE`,
        async () => {
          slow = deliver('installation', payload, { deliveryId: 'slow-claim' })
          let waiting: { pid: number }[] = []
          await eventually('the slow attempt was waiting inside its handler', async () => {
            waiting = await api.admin<{ pid: number }[]>`
              SELECT pid FROM pg_stat_activity
              WHERE datname = current_database() AND usename = 'antifailure_app'
                AND wait_event_type = 'Lock'`
            return waiting.length === 1
          })

          api.clock.advance(CLAIM_TAKEOVER_MS + 1000)
          retry = deliver('installation', payload, { deliveryId: 'slow-claim' })
          await eventually('the retry took over and reached its handler', () => runsFor(901782) === 3)

          // The slow attempt's statement is cancelled, and so the attempt fails.
          await api.admin`SELECT pg_cancel_backend(${waiting[0]!.pid})`
          assert.equal((await slow).status, 500)

          const third = await deliver('installation', payload, { deliveryId: 'slow-claim' })
          assert.equal(third.status, 503, 'the retry is still running, and a third copy ran beside it')
          assert.equal(runsFor(901782), 3)
        },
      )
    } finally {
      await Promise.allSettled([slow, retry])
    }
    assert.equal((await retry!).status, 200)
    const later = await deliver('installation', payload, { deliveryId: 'slow-claim' })
    assert.match(later.body, /"replay":true/)
    assert.equal(runsFor(901782), 3)
  })

  test('ordering: a slow attempt that finishes does not stamp a claim a retry has taken over', async () => {
    // Stamped by the slow one, the delivery would read as handled while the retry
    // is still running, and stay so if the retry then failed.
    const it = { deliveryId: `slow-finish-${run}`, login: null }
    const claim = () =>
      claimDelivery(api.pool, api.clock, { ...it, event: 'installation', action: 'created' })
    const slow = await claim()
    assert.ok(slow.status === 'claimed')
    api.clock.advance(CLAIM_TAKEOVER_MS + 1000)
    const retry = await claim()
    assert.ok(retry.status === 'claimed')

    const done = (heldSince: string, outcome: string) =>
      closeDelivery(api.pool, api.clock, { ...it, heldSince }, { orgId: null, outcome })
    await done(slow.heldSince, 'the slow attempt')
    assert.equal((await claim()).status, 'in_flight')

    await done(retry.heldSince, 'the retry')
    const last = await claim()
    assert.ok(last.status === 'replay')
    assert.equal(last.outcome, 'the retry')
  })

  test('an attempt that fails gives its own claim back, so the next one runs', async () => {
    const payload = {
      action: 'created',
      installation: { id: 901783, account: { login: 'slow-claim-org', type: 'Organization' } },
    }
    failNextRun = true
    const first = await deliver('installation', payload, { deliveryId: 'failed-once' })
    assert.equal(first.status, 500)
    const second = await deliver('installation', payload, { deliveryId: 'failed-once' })
    assert.equal(second.status, 200)
    assert.doesNotMatch(second.body, /"replay":true/)
    assert.equal(runsFor(901783), 2)
  })

  test('a pull request payload that names no account is answered, not thrown', async () => {
    // Every statement the lifecycle makes runs on a connection scoped to the
    // account the payload named, and an empty one is refused rather than
    // silently matching nothing. A 500 here would be the same 500
    // however often it is sent.
    const res = await deliver('pull_request', {
      action: 'opened',
      number: 1,
      pull_request: { number: 1, head: { sha: 'f'.repeat(40) } },
    })
    assert.equal(res.status, 200)
    assert.match(res.body, /"handled":false/)
  })

  test('the endpoint is in the rate limit table', async () => {
    // The server refuses an endpoint with no declared limit outright, so this
    // passing at all proves the entry exists. Asserted anyway, because the
    // entry is what stops an unsigned flood from being unbounded work.
    const { ENDPOINT_LIMITS } = await import('../src/limits.ts')
    assert.ok(ENDPOINT_LIMITS['POST /webhooks/github'])
  })
})
