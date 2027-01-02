// The API under test, against a real database and a GitHub that behaves.

import { randomUUID } from 'node:crypto'
import postgres from 'postgres'
import { createAdminPool, createPool, migrate, type AdminPool, type Pool } from '@antifailure/db'
import type { Keyring } from '../src/providers/seal.ts'
import { createServer } from '../src/server.ts'
import { FakeClock } from '../src/clock.ts'
import type { Clock } from '../src/clock.ts'
import { createAnalytics } from '../src/analytics/record.ts'
import { FakeGitHub } from '../src/auth/fakegithub.ts'
import { RecordingMailer } from '../src/auth/mail.ts'
import { issueSession } from '../src/auth/session.ts'
import type { Role } from '../src/permissions.ts'
import { findConsoleBuild } from '../src/console/static.ts'
import { RealStripeClient } from '../src/billing/stripe.ts'
import type { StripeConfig } from '../src/billing/plans.ts'
import type { Billing } from '../src/billing/index.ts'
import type { HostedRequiredPlan } from '../src/hosted.ts'
import type { LeadNotifier } from '../src/enterprise/leads.ts'
import type { PostHogSink } from '../src/analytics/posthog-sink.ts'
import type { RepositoryApi } from '../src/github/api.ts'
import { FakeRepositoryApi } from '../src/github/fakeapi.ts'
import { ActionsKeys } from '../src/github/oidc.ts'
import { MockPack, loadPack } from './mockpack.ts'

export const adminUrl =
  process.env.AF_TEST_DATABASE_URL ?? 'postgres://postgres:test@127.0.0.1:15432/antifailure'

export function appUrl(): string {
  const u = new URL(adminUrl)
  u.username = 'antifailure_app'
  u.password = 'app-test-password'
  return u.toString()
}

/**
 * Whether there is a database to test against.
 *
 * Two things here are deliberate and both were paid for.
 *
 * The timeout is thirty seconds rather than three. Three is plenty on an idle
 * machine and nowhere near enough on a busy one: measured on a loaded laptop,
 * accepting a connection took between two and thirty seconds, so the probe
 * timed out, the suite skipped, and the run went green having tested nothing.
 * A skip that machine load can cause is a pass with extra steps, and it is
 * invisible precisely when the machine is busy, which is when tests are being
 * run in bulk.
 *
 * AF_REQUIRE_DATABASE=1 turns the skip into a failure. Somewhere, usually
 * continuous integration, there has to be a place where "no database" is not an
 * acceptable answer, or every one of these suites is optional forever.
 */
export async function available(): Promise<boolean> {
  const timeout = Number(process.env.AF_TEST_CONNECT_TIMEOUT ?? 30)
  try {
    const probe = postgres(adminUrl, { max: 1, connect_timeout: timeout, onnotice: () => {} })
    await probe`SELECT 1`
    await probe.end({ timeout: 5 })
    return true
  } catch (err) {
    if (process.env.AF_REQUIRE_DATABASE === '1') {
      throw new Error(
        `AF_REQUIRE_DATABASE is set and ${adminUrl} did not answer within ${timeout}s: ` +
          `${err instanceof Error ? err.message : String(err)}`,
      )
    }
    return false
  }
}

export interface ApiHarness {
  /** The GitHub an installation acts through. Null when the test asked for no App. */
  githubApi: RepositoryApi | null
  /** The Hono app itself, so a test can read the routes it actually serves
   *  rather than a list of the routes somebody remembered to write down. */
  app: ReturnType<typeof createServer>['app']
  /** The same recorder the server's own producers use, so a test asserts
   *  against what shipped rather than against a second one it built. */
  analytics: ReturnType<typeof createServer>['analytics']
  /** The same grouped failure store the server's own error handlers write to,
   *  for the same reason `analytics` is the real one: a suite asserting against
   *  a store it built itself proves nothing about the store that ships. */
  failures: ReturnType<typeof createServer>['failures']
  admin: postgres.Sql
  pool: Pool
  /**
   * The OPERATOR pool, on the antifailure_admin role.
   *
   * Built here rather than by each suite, because without it every
   * adminProcedure answers PRECONDITION_FAILED naming AF_ADMIN_DATABASE_URL and
   * no admin route can be tested through HTTP at all.
   */
  adminPool: AdminPool
  clock: FakeClock
  github: FakeGitHub
  /** Every message the sign-in path tried to send. Nothing leaves the process. */
  mailer: RecordingMailer
  fetch: (path: string, init?: RequestInit) => Promise<Response>
  close(): Promise<void>
}

export interface StartApiOptions {
  /** Canonical origin for browser and SDK integration against a real listener. */
  appBaseUrl?: string
  /**
   * Serve cookies the way production does. Defaults false, because the test
   * client speaks plain HTTP.
   *
   * Worth setting for anything that depends on the cookie NAME rather than on
   * its transport: the operator cookie takes the __Host- prefix only when
   * Secure, so a suite that never turns this on cannot see a reader that knows
   * the bare name and not the prefixed one. Tests that forward Set-Cookie by
   * hand are unaffected by Secure, since they are their own cookie jar.
   */
  secureCookies?: boolean
  /** How many X-Forwarded-For entries a trusted proxy wrote, from the end. */
  trustedProxyHops?: number
  /** The auth limiter's rate and burst, when a test needs it to trip before the
   *  per-endpoint limit that sits in front of it on the same key. */
  authLimit?: { rate: number; burst: number }
  artifactStores?: import('../src/artifacts/store.ts').ArtifactStores
  /** The artifact quota, memory budget and body deadline, for a suite that
   *  needs them small enough to reach. */
  artifactLimits?: {
    orgQuotaBytes?: number; inFlightBytes?: number; orgInFlightBytes?: number
    orgInFlightUploads?: number; bodyDeadlineMs?: number
    bodyPace?: { idleMs: number; minBytesPerSecond: number }
  }
  /** Who may sign in. Undefined leaves the server open, which is its default. */
  signInAllowlist?: ReadonlySet<string> | null
  /** Whether a sign-in with no organization creates one. Undefined is off,
   *  which is the server's default, so every suite written before self serve
   *  signup existed keeps testing the behaviour it was written against. */
  selfServeSignup?: boolean
  /** Where a recorded lead is announced. Undefined means nowhere, which is the
   *  state our own production is in and has its own suite. */
  leadNotifier?: LeadNotifier | null
  /** The secret that seals provider keys. Undefined means none is configured,
   *  which is a state the server has to serve rather than crash in, and there
   *  are tests for that. */
  keyring?: Keyring | null
  /** The GitHub App's webhook secret. Undefined means no App, and the webhook
   *  endpoint refuses every delivery rather than accepting unsigned ones. */
  githubWebhookSecret?: string | null
  /** Where hosted MCP tool calls and brokered model calls are reported.
   *  Undefined means nowhere, which is every deployment but ours. */
  postHogSink?: PostHogSink | null
  /** What each model costs, for the budgeted model proxy. */
  modelPrices?: Record<string, { inputPerMillion: number; outputPerMillion: number }>
  /** Where the providers live, so no test reaches a real one. */
  providerBases?: Record<string, string>
  workflowModel?: import('../src/providers/workflow.ts').WorkflowModel
  /** A directory holding an exported console. Undefined means the server runs
   *  without one, which is a real way to run it and has its own test. */
  consoleDir?: string
  /** Billing, against the engine's own Stripe mock pack. Undefined means this
   *  server takes no money, which is the self-hosted default and has its own
   *  tests. */
  stripe?: Billing | null
  /**
   * The analytics surrogate key. Undefined gives every suite a working one, so
   * that a producer added without a test is still exercised by the suites that
   * happen to run through it, and a producer that has stopped recording shows
   * up as a changed count somewhere rather than as nothing at all.
   *
   * Pass null for the suites that check what a control plane with analytics
   * switched off does.
   */
  analyticsSecret?: Buffer | null
  /** The organization allowed to read the dashboard, by slug. Undefined means
   *  none, which is the production default until an operator names one. */
  analyticsOperatorOrgSlug?: string | null
  /** Every origin the marketing site is served from. One value for all three
   *  route families a browser on it calls cross-origin: the analytics beacon,
   *  POST /v1/leads and POST /v1/applications. Defaults to a fixed test origin
   *  rather than none, so a suite that does not care gets a working one. */
  siteOrigins?: readonly string[] | null
  /** The plan required by a hosted deployment. Null is the self-hosted default. */
  hostedRequiredPlan?: HostedRequiredPlan | null
  /** Whether this installation's operator sets plans by hand. Undefined is the
   *  default the server ships with, and it is the refusing one: `billing.set`
   *  is off unless somebody says otherwise, so a suite that does not mention
   *  this is testing the configuration production runs in. */
  operatorSetsPlan?: boolean
  githubAppInstallUrl?: string
  /** Where a refused person is sent. Undefined is the self-hosted default and
   *  means the refusal page offers no link at all. */
  signupUrl?: string
  /** Acting on a repository as the installation. Undefined means no App, which
   *  is a real way to run this: deliveries still record installations and
   *  nothing is published. */
  githubApi?: RepositoryApi | null
  /**
   * GitHub's signing key set, as a JSON string, for the workflow identity
   * tokens a job exchanges for a callback credential.
   *
   * Given as a function rather than as an ActionsKeys, because ActionsKeys
   * needs the harness's own FakeClock and a test cannot hold that until after
   * startApi has returned. A key set read against the wall clock while the
   * token was minted against the fake one is expired or issued in the future
   * depending on the day, which is the worst kind of flake: it depends on when
   * somebody runs the suite.
   */
  actionsJwks?: () => string
  /** Drops a cached installation token. Undefined means no App is configured,
   *  which is when there is no cache for the webhook to drop from. */
  forgetInstallationToken?: (installationId: number) => void
}

/**
 * The analytics key every suite gets unless it asks for none.
 *
 * A fixed value rather than a random one, so that a surrogate computed in one
 * test is the same value in another and a test can assert on the specific
 * property that matters: that the surrogate is NOT the organization id.
 */
export const TEST_ANALYTICS_SECRET = Buffer.from(
  '00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff',
  'hex',
)

/**
 * A recorder for a suite that calls a producer directly rather than through the
 * server.
 *
 * The real one, with the real key. Not a stub: a stub would let a producer that
 * writes a payload the catalog refuses pass every one of these suites, which is
 * the exact defect the closed schema exists to make impossible.
 */
export function testAnalytics(clock: Clock = new FakeClock()) {
  return createAnalytics({
    secret: TEST_ANALYTICS_SECRET,
    clock,
    counters: { events: { inc() {} }, rejections: { inc() {} } },
  })
}

export async function startApi(options: StartApiOptions = {}): Promise<ApiHarness> {
  const admin = postgres(adminUrl, {
    max: 4,
    connect_timeout: Number(process.env.AF_TEST_CONNECT_TIMEOUT ?? 30),
    onnotice: () => {},
  })
  await migrate(admin)
  await admin.unsafe(`ALTER ROLE antifailure_app LOGIN PASSWORD 'app-test-password'`)

  // The operator credential. 0023 creates the role NOLOGIN so a self-hosted
  // installation supplies its own password rather than inheriting one from a
  // public repository; the suite is that installation. BYPASSRLS is reasserted
  // rather than assumed, because createAdminPool refuses a role without it and
  // the refusal would name the role rather than this line.
  await admin.unsafe(`
    DO $$ BEGIN
      IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'antifailure_admin') THEN
        CREATE ROLE antifailure_admin NOLOGIN BYPASSRLS;
      ELSE
        ALTER ROLE antifailure_admin BYPASSRLS;
      END IF;
    END $$;
    ALTER ROLE antifailure_admin LOGIN PASSWORD 'admin-test-password';
  `)
  const adminPoolUrl = new URL(adminUrl)
  adminPoolUrl.username = 'antifailure_admin'
  adminPoolUrl.password = 'admin-test-password'
  const adminPool = createAdminPool({
    url: adminPoolUrl.toString(),
    max: 3,
    connectTimeoutSeconds: Number(process.env.AF_TEST_CONNECT_TIMEOUT ?? 30),
  })

  const pool = createPool({
    url: appUrl(),
    max: 6,
    connectTimeoutSeconds: Number(process.env.AF_TEST_CONNECT_TIMEOUT ?? 30),
  })
  const clock = new FakeClock()
  const github = new FakeGitHub(clock)
  const mailer = new RecordingMailer()
  // An App that receives deliveries can also ask, in production always and so here.
  const githubApi =
    options.githubApi === undefined && options.githubWebhookSecret ? new FakeRepositoryApi() : options.githubApi ?? null
  const { app, analytics, failures } = createServer({
    pool,
    adminPool,
    github,
    clock,
    analyticsSecret:
      options.analyticsSecret === undefined ? TEST_ANALYTICS_SECRET : options.analyticsSecret,
    analyticsOperatorOrgSlug: options.analyticsOperatorOrgSlug ?? null,
    siteOrigins: options.siteOrigins ?? ['https://www.test'],
    // Configured, so the two routes exist and the catalog test covers them.
    // Nothing is sent: the mailer keeps what it was given.
    emailSignIn: { mailer, baseUrl: 'http://api.test', productName: 'Antifailure' },
    // The test client speaks plain HTTP, and a Secure cookie would not come
    // back. Production defaults the other way and there is a test for that.
    secureCookies: options.secureCookies ?? false,
    ...(options.trustedProxyHops ? { trustedProxyHops: options.trustedProxyHops } : {}),
    ...(options.authLimit ? { authLimit: options.authLimit } : {}),
    artifactStores: options.artifactStores,
    ...(options.artifactLimits ? { artifactLimits: options.artifactLimits } : {}),
    appBaseUrl: options.appBaseUrl ?? 'http://app.test/',
    signInAllowlist: options.signInAllowlist ?? null,
    selfServeSignup: options.selfServeSignup ?? false,
    leadNotifier: options.leadNotifier ?? null,
    keyring: options.keyring ?? null,
    postHogSink: options.postHogSink ?? null,
    githubWebhookSecret: options.githubWebhookSecret ?? null,
    ...(options.modelPrices ? { modelPrices: options.modelPrices } : {}),
    workflowModel: options.workflowModel,
    ...(options.providerBases ? { providerBases: options.providerBases } : {}),
    ...(options.consoleDir ? { consoleBuild: await findConsoleBuild(options.consoleDir) } : {}),
    stripe: options.stripe ?? null,
    hostedRequiredPlan: options.hostedRequiredPlan ?? null,
    operatorSetsPlan: options.operatorSetsPlan ?? false,
    githubAppInstallUrl: options.githubAppInstallUrl,
    signupUrl: options.signupUrl,
    githubApi,
    ...(options.forgetInstallationToken
      ? { forgetInstallationToken: options.forgetInstallationToken }
      : {}),
    ...(options.actionsJwks
      ? {
          actionsKeys: new ActionsKeys(clock, {
            fetchImpl: async () =>
              new Response(options.actionsJwks!(), {
                headers: { 'content-type': 'application/json' },
              }),
          }),
        }
      : {}),
  })

  return {
    app,
    analytics,
    failures,
    admin,
    pool,
    adminPool,
    clock,
    github,
    mailer,
    githubApi,
    fetch: async (path, init) => {
      // An event sent this way has just happened, so the GitHub of the test is as
      // it says. A test about an old event sends it through late-delivery.test.ts.
      const event = new Headers(init?.headers).get('x-github-event')
      if (path === '/webhooks/github' && event && githubApi instanceof FakeRepositoryApi) {
        try {
          githubApi.happened(event, JSON.parse(String(init?.body)) as Record<string, unknown>)
        } catch {
          // Not JSON, which is what some of these tests are about.
        }
      }
      return app.fetch(new Request(`http://api.test${path}`, init))
    },
    async close() {
      await adminPool.close()
      await pool.close()
      await admin.end({ timeout: 5 })
    },
  }
}

/**
 * A Stripe that behaves, without the network and without an account.
 *
 * The client is the one that ships. Only its transport is replaced, with a
 * fetch that hands the request to `engine/internal/mockpack` running the
 * product's own Stripe pack. That is deliberately not a FakeStripeClient: a
 * fake agrees with whatever its author believed the response shape was, and
 * this arrangement is what found five defects in the shipped pack.
 *
 * A request no route matches answers 501 rather than 404, because 404 is a real
 * answer here twice over: the subscription and invoice list calls read it as
 * "Stripe holds nothing for this customer" and return an empty collection, and
 * getSubscription reads it as "Stripe has never heard of this one". A missing
 * ROUTE must never be mistaken for a customer who genuinely has nothing, nor
 * for a missing OBJECT.
 */
export async function stripeAgainstMockPack(
  overrides: Partial<StripeConfig> = {},
): Promise<{ billing: Billing; pack: MockPack; config: StripeConfig }> {
  const pack = new MockPack([await loadPack('stripe')])
  const config: StripeConfig = {
    secretKey: 'sk_test_afmock',
    webhookSecret: 'whsec_afmocktestsecret',
    prices: { team: 'price_team_afmock', enterprise: 'price_enterprise_afmock' },
    apiBase: 'https://api.stripe.com',
    fetch: async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input))
      const method = init?.method ?? (input instanceof Request ? input.method : 'GET')
      const body = typeof init?.body === 'string' ? init.body : ''
      const answer = pack.answer(url.hostname, method, url.pathname, body)
      if (!answer) {
        return new Response(
          JSON.stringify({
            error: {
              type: 'invalid_request_error',
              message: `no mock pack route for ${method} ${url.pathname}`,
            },
          }),
          { status: 501, headers: { 'content-type': 'application/json' } },
        )
      }
      return new Response(answer.body, {
        status: answer.status,
        headers: { 'content-type': 'application/json' },
      })
    },
    ...overrides,
  }
  return { billing: { config, client: new RealStripeClient(config) }, pack, config }
}

export interface Org {
  orgId: string
  slug: string
  repoId: string
  repository: string
  envId: string
}

export async function seedOrg(admin: postgres.Sql, label: string): Promise<Org> {
  const slug = `${label}-${randomUUID().slice(0, 8)}`
  const [org] = await admin<{ id: string }[]>`
    INSERT INTO organizations (slug, name, github_login) VALUES (${slug}, ${label}, ${slug})
    RETURNING id`
  const orgId = org!.id
  const repository = `${slug}/app`
  const [repo] = await admin<{ id: string }[]>`
    INSERT INTO repositories (org_id, full_name) VALUES (${orgId}, ${repository}) RETURNING id`
  const envId = `env-${slug}`
  await admin`
    INSERT INTO environments (org_id, repository_id, env_id, branch, state)
    VALUES (${orgId}, ${repo!.id}, ${envId}, 'main', 'running')`
  return { orgId, slug, repoId: repo!.id, repository, envId }
}

export interface SignedIn {
  userId: string
  token: string
  csrfToken: string
  cookie: string
}

/** Creates a member with a role and returns a working session for them. */
export async function signInAs(
  h: ApiHarness,
  org: Org,
  role: Role,
  /** Only for making the login readable in the database while debugging. */
  label: string = role,
): Promise<SignedIn> {
  const login = `${label}-${randomUUID().slice(0, 6)}`
  const [user] = await h.admin<{ id: string }[]>`
    INSERT INTO users (github_id, github_login, email, name)
    VALUES (${Math.floor(Math.random() * 1e12)}, ${login}, ${`${login}@example.test`}, ${label})
    RETURNING id`
  await h.admin`
    INSERT INTO members (org_id, user_id, role, source)
    VALUES (${org.orgId}, ${user!.id}, ${role}, 'manual')`

  const issued = await issueSession(h.pool, h.clock, { method: 'github', userId: user!.id, orgId: org.orgId })
  return {
    userId: user!.id,
    token: issued.token,
    csrfToken: issued.csrfToken,
    cookie: `af_session=${issued.token}`,
  }
}

/** Calls a tRPC procedure the way the browser client would. */
export async function callProcedure(
  h: ApiHarness,
  session: SignedIn | null,
  path: string,
  type: 'query' | 'mutation',
  input: unknown,
): Promise<{ status: number; body: unknown }> {
  // A hundred milliseconds of simulated time per call, because otherwise the
  // suite makes every request it will ever make at the same instant.
  //
  // POST /trpc/* is 20 a second with a burst of 200, keyed on the organization,
  // which falls back to the address for these tests, so every request in a file
  // shares one bucket. The harness clock only moves when somebody moves it, so
  // the bucket never refills and the two hundredth request in a file is refused
  // no matter how long the file took to run. The permission matrix crossed that
  // line the moment two branches each added a route, and the tests that failed
  // were the last two in the file rather than anything to do with the routes:
  // "a demoted member kept the old role" is what a 429 looks like when the
  // assertion is reading an error code.
  //
  // Advancing here rather than in each test, because auth.test.ts and
  // console.test.ts each discovered this separately and each fixed it in their
  // own file, which leaves the next file to discover it again. A hundred
  // milliseconds refills two tokens for the one this call spends, so no
  // sequence of ordinary calls can starve, and it is far below anything any
  // test asserts about expiry.
  //
  // This does not weaken the limiter or hide a regression in it. The tests that
  // prove it refuses a burst, in extensions.test.ts, call app.request directly
  // with their own address and never come through here.
  h.clock.advance(100)

  const headers: Record<string, string> = { 'content-type': 'application/json' }
  if (session) {
    headers.cookie = session.cookie
    headers['x-antifailure-csrf'] = session.csrfToken
  }

  const res =
    type === 'query'
      ? await h.fetch(
          `/trpc/${path}?input=${encodeURIComponent(JSON.stringify(input ?? {}))}`,
          { headers },
        )
      : await h.fetch(`/trpc/${path}`, {
          method: 'POST',
          headers,
          body: JSON.stringify(input ?? {}),
        })

  const text = await res.text()
  let body: unknown = text
  try {
    body = JSON.parse(text)
  } catch {
    // Left as text; the assertion will say what came back.
  }
  return { status: res.status, body }
}

/** The tRPC error code out of a response, or null if it succeeded. */
export function errorCode(body: unknown): string | null {
  const b = body as { error?: { data?: { code?: string } } }
  return b?.error?.data?.code ?? null
}

export async function dropOrg(admin: postgres.Sql, orgId: string): Promise<void> {
  await admin`DELETE FROM audit_entries WHERE org_id = ${orgId}`
  // Deliberately not cascaded from organizations, because the deletion record
  // is the one row that has to outlive the organization it is about. See
  // migrations/0022. A suite that left them behind would hit the partial unique
  // index the next time it deleted the same organization.
  await admin`DELETE FROM organization_deletions WHERE org_id = ${orgId}`
  await admin`DELETE FROM organizations WHERE id = ${orgId}`
}

/** A signed-in session for somebody who belongs to no organization, which is
 *  the state an invited person is in when they open the link. */
export async function signInWithNoOrganization(
  h: ApiHarness,
  label = 'invitee',
): Promise<SignedIn & { email: string }> {
  const login = `${label}-${randomUUID().slice(0, 6)}`
  const email = `${login}@example.test`
  const [user] = await h.admin<{ id: string }[]>`
    INSERT INTO users (github_id, github_login, email, name)
    VALUES (${Math.floor(Math.random() * 1e12)}, ${login}, ${email}, ${label})
    RETURNING id`
  const issued = await issueSession(h.pool, h.clock, { method: 'github', userId: user!.id, orgId: null })
  return {
    userId: user!.id,
    email,
    token: issued.token,
    csrfToken: issued.csrfToken,
    cookie: `af_session=${issued.token}`,
  }
}
