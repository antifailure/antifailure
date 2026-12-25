// A sign in that throws after it holds a one time value still keeps that value
// out of the report, and the access probe keeps out everything a sign in held.
//
// The browser's own errors quote what they were given. A navigation that fails
// names the whole address, and a field that cannot be typed into names the
// value. A sign in that let either error escape lost the values it had minted,
// so the caller scrubbed the report with a list that did not hold them. The
// sentinels here are letters only and short on purpose: a value shaped like a
// token is reduced by its shape, and these are kept out only when the run
// knows them.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import { explore, type ExploreJob } from '../src/explore.ts';
import { accessProbe, browserProber, type AccessProbeJob } from '../src/access.ts';
import { signIn, type Page, type Persona } from '../src/login.ts';
import { totpCode } from '../src/totp.ts';
import { BASE, SiteSession, everyString, inboxFor, magicPersona } from './site_fake.ts';

// A path segment no shape rule reads as minted: letters only.
const WORDY = 'kJhGfDsAqWeRtYuI';
const LINK = `${BASE}/auth/v/${WORDY}?next=dashboard`;
const CARRIED = `${BASE}/auth/confirm?code=${WORDY}`;

/** What Chromium says when it cannot load an address, as Playwright reports it. */
function refusal(url: string): string {
  return `page.goto: net::ERR_CONNECTION_REFUSED at ${url}\nCall log:\n` +
    `  - navigating to "${url}", waiting until "domcontentloaded"\n`;
}

/** What Playwright says when a field is found and cannot be typed into. */
function unfillable(value: string): string {
  return 'locator.fill: Timeout 10000ms exceeded.\nCall log:\n' +
    '  - waiting for getByLabel(/^(password|your password)$/i).first()\n' +
    `    - fill("${value}")\n  - attempting fill action\n`;
}

function assertAbsent(document: unknown, value: string, what: string): void {
  for (const text of everyString(JSON.parse(JSON.stringify(document)) as unknown)) {
    assert.ok(!text.includes(value), `${what} carries ${value} in: ${text}`);
  }
}

test('a workflow whose magic link cannot be opened reports the reason and not the link', async () => {
  const session = new SiteSession({
    pages: { start: { url: `${BASE}/login` } },
    refuses: (url) => (url === LINK ? refusal(url) : undefined),
  });
  const dir = mkdtempSync(join(tmpdir(), 'af-signin-throw-'));
  const job: Job = {
    baseURL: BASE,
    artifacts: dir,
    workflows: [{ name: 'checkout', description: 'Check out.', expect: ['"Welcome."'], persona: 'member' }],
    personas: [magicPersona()],
    attempts: 1,
    headless: true,
    open: async () => session.asSession(),
    inbox: inboxFor(LINK),
  };
  try {
    const results = await run(job);
    assert.equal(results[0]!.outcome.verdict, 'blocked', JSON.stringify(results[0]!.outcome));
    assert.ok(
      results[0]!.outcome.detail.includes('net::ERR_CONNECTION_REFUSED'),
      `the reason the link did not open was lost: ${results[0]!.outcome.detail}`,
    );
    assertAbsent(results, WORDY, 'the workflow result');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('an exploration whose magic link cannot be opened reports the reason and not the link', async () => {
  const session = new SiteSession({
    pages: { start: { url: `${BASE}/login` } },
    refuses: (url) => (url === LINK ? refusal(url) : undefined),
  });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-signin-throw-'));
  const job: ExploreJob = {
    baseURL: BASE,
    artifacts,
    goals: [{ name: 'checkout', goal: 'Find the details.', seed: 'seed-1', persona: 'member', startPath: '/', maxSteps: 2 }],
    personas: [magicPersona()],
    inbox: inboxFor(LINK),
    headless: true,
    open: async () => session.asSession(),
  };
  try {
    const [x] = await explore(job);
    assert.equal(x!.outcome.verdict, 'blocked', JSON.stringify(x!.outcome));
    assert.ok(x!.outcome.detail.includes('net::ERR_CONNECTION_REFUSED'), x!.outcome.detail);
    assertAbsent(x, WORDY, 'the exploration');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('a second factor that cannot be typed is returned with its code, not thrown with it', async () => {
  const secret = 'JBSWY3DPEHPK3PXP';
  const at = 1_700_000_010_000;
  const code = totpCode(secret, at);
  const persona: Persona = {
    name: 'admin', email: 'admin@example.test', password: 'correct horse', login: 'totp', totpSecret: secret,
  };
  const page: Page = {
    async goto() {},
    async fill(_field, value) { if (value === code) throw new Error(unfillable(value)); },
    async check() {},
    async has() { return true; },
    async click() {},
    async waitForAny(patterns) { return patterns.find((p) => p.test('verification code')) ?? null; },
    async text() { return 'Enter your verification code'; },
    url() { return `${BASE}/login`; },
  };
  const result = await signIn(page, persona, { baseURL: BASE, now: () => at });
  assert.equal(result.ok, false);
  assert.equal(result.blocked, true, 'a field the runner cannot type into is not the application refusing a code');
  assert.ok(result.secrets?.includes(code), 'the code the sign in made was not handed back to be scrubbed');
  assert.ok(!result.detail.includes(code), `the detail carries the code: ${result.detail}`);
});

function probeJob(personas: readonly Persona[], session: SiteSession, link?: string): AccessProbeJob {
  return {
    baseURL: BASE,
    artifacts: '/tmp/none',
    personas,
    objects: [{
      route: '/api/orders/{id}', id: '1001', objectClass: "another customer's order",
      canary: 'ALICE-ORDER-CANARY', owner: { user: 'alice' },
    }],
    ...(link ? { inbox: inboxFor(link) } : {}),
    open: async () => session.asSession(),
  };
}

test('an access probe whose sign in does not settle reports no address the sign in landed on', async () => {
  // The values sit where a landing page keeps what a link carried: the query
  // and the fragment. The sign in's detail names the whole address.
  const landed = `${BASE}/welcome?code=${WORDY}#access_token=${WORDY}`;
  const session = new SiteSession({ pages: { start: { url: landed } }, settles: false });
  const job = probeJob([magicPersona()], session, CARRIED);
  const result = await accessProbe(job, browserProber(job));
  assert.ok(
    result.steps.some((s) => s.startsWith('Skipped member:')),
    `the failed sign in was not named: ${JSON.stringify(result.steps)}`,
  );
  assertAbsent(result, WORDY, 'the access probe');
  assertAbsent(result, 'member@example.test', 'the access probe');
});

test('an access probe whose password field cannot be typed into reports no password', async () => {
  const password = 'hunter-two-pass';
  const persona: Persona = { name: 'alice', email: 'alice@example.test', password, login: 'password' };
  const session = new SiteSession({
    pages: { start: { url: `${BASE}/login` } },
    fillFails: (value) => (value === password ? unfillable(value) : undefined),
  });
  const job = probeJob([persona], session);
  const result = await accessProbe(job, browserProber(job));
  assert.ok(
    result.steps.some((s) => s.startsWith('Skipped alice:')),
    `the failed sign in was not named: ${JSON.stringify(result.steps)}`,
  );
  assertAbsent(result, password, 'the access probe');
  assertAbsent(result, 'alice@example.test', 'the access probe');
  // The anonymous actor still made its reading, so the pass is not blocked.
  assert.equal((result.observations ?? []).length, 1);
});
