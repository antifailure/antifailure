// Nothing a run reports carries the sentinel: a value a sign in held or minted,
// planted in the sign in leg, the pages after it, the failed requests and the
// sign in's own detail. Every string in the whole result document is walked, so
// a field added later that carries the value fails here rather than in a report.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { finaliseWorkflowResult, run, type Job } from '../src/execute.ts';
import { explore, type ExploreJob, type Goal } from '../src/explore.ts';
import { BASE, SiteSession, everyString, inboxFor, magicPersona } from './site_fake.ts';

// Shaped like a minted value, so a segment that carries it reads as a token.
const SENTINEL = 'Zx9Qw3Lp7Rt2Mv8Nb5Kc4';

function assertNoSentinel(document: unknown, what: string): void {
  const parsed = JSON.parse(JSON.stringify(document)) as unknown;
  for (const text of everyString(parsed)) {
    assert.ok(!text.includes(SENTINEL), `${what} carries the sentinel in: ${text}`);
  }
}

test('a workflow document carries no sentinel from its sign in, its pages, its failed requests or its detail', async () => {
  const link = `${BASE}/auth/confirm/${SENTINEL}?token=${SENTINEL}&type=magiclink#access_token=${SENTINEL}`;
  const landed = `${BASE}/v/${SENTINEL}?token=${SENTINEL}#access_token=${SENTINEL}`;
  const session = new SiteSession({
    pages: { start: { url: landed, text: 'Welcome.' } },
    alsoReach: [{ method: 'POST', url: `${BASE}/api/session/${SENTINEL}` }],
    failed: [`${BASE}/api/x?key=${SENTINEL}`],
    console: [`GET ${BASE}/console?key=${SENTINEL} failed`],
  });
  const dir = mkdtempSync(join(tmpdir(), 'af-report-scrub-'));
  const job: Job = {
    baseURL: BASE,
    artifacts: dir,
    workflows: [{
      name: 'checkout', description: 'Check out.', expect: ['Welcome.'],
      persona: 'member',
      // A start path that carries a minted value, the way an invitation link
      // does, so the step that opens it names the address with the value in it.
      startPath: `/invites/${SENTINEL}?ref=${SENTINEL}`,
    }],
    personas: [magicPersona()],
    attempts: 1,
    headless: true,
    open: async () => session.asSession(),
    inbox: inboxFor(link),
  };
  try {
    const results = await run(job);
    assert.equal(results[0]!.outcome.verdict, 'pass', JSON.stringify(results[0]!.outcome));
    assert.ok(results[0]!.steps.some((s) => s.startsWith('Sign in as member:')));
    assert.ok(results[0]!.evidence.console.length > 0, 'the planted console line was not carried');
    assertNoSentinel(results, 'the workflow result');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('a sign in that does not settle reports its detail with no sentinel in it', async () => {
  const link = `${BASE}/auth/confirm/${SENTINEL}?token=${SENTINEL}`;
  const landed = `${BASE}/v/${SENTINEL}?token=${SENTINEL}#access_token=${SENTINEL}`;
  // The page shows neither a signed in state nor an error, so the detail names
  // the address the page was on, and that address carries the sentinel.
  const session = new SiteSession({
    pages: { start: { url: landed } },
    settles: false,
  });
  const dir = mkdtempSync(join(tmpdir(), 'af-report-scrub-'));
  const job: Job = {
    baseURL: BASE,
    artifacts: dir,
    workflows: [{
      name: 'checkout', description: 'Check out.', expect: ['Welcome.'],
      persona: 'member', startPath: '/dashboard',
    }],
    personas: [magicPersona()],
    attempts: 1,
    headless: true,
    open: async () => session.asSession(),
    inbox: inboxFor(link),
  };
  try {
    const results = await run(job);
    assert.ok(results[0]!.outcome.detail.includes('The last address was'), results[0]!.outcome.detail);
    assertNoSentinel(results, 'the workflow result');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

// An exploration walks a start page that carries the sentinel in its address,
// with two controls it may press that lead to dead ends and one it must refuse.
// Leaving a dead end takes it back to the start page, whose address is reported
// as a journey move, so the sentinel address must be reduced in the journey.
test('an exploration document carries no sentinel, and reports the requests made after its sign in', async () => {
  const link = `${BASE}/auth/confirm/${SENTINEL}?token=${SENTINEL}`;
  const landed = `${BASE}/v/${SENTINEL}?token=${SENTINEL}#access_token=${SENTINEL}`;
  const session = new SiteSession({
    pages: {
      start: {
        url: landed,
        controls: ['Open details', 'Open reports', 'Delete account'],
        transitions: { 'Open details': 'details', 'Open reports': 'reports' },
      },
      details: { url: `${BASE}/details/${SENTINEL}?x=${SENTINEL}`, controls: [] },
      reports: { url: `${BASE}/reports/${SENTINEL}?y=${SENTINEL}`, controls: [] },
    },
    route: (url) => {
      if (url.includes('/details/')) return 'details';
      if (url.includes('/reports/')) return 'reports';
      return 'start';
    },
    // Every navigation makes this request, so it is made during the sign in and
    // again after it. Only the one after the sign in may be reported.
    alsoReach: [{ method: 'POST', url: `${BASE}/api/orders` }],
    failed: [`${BASE}/api/x?key=${SENTINEL}`],
    console: [`GET ${BASE}/console?key=${SENTINEL} failed`],
  });
  const goal: Goal = {
    name: 'checkout', goal: 'Find the details.', seed: 'seed-1', persona: 'member',
    startPath: '/', maxSteps: 6,
  };
  const artifacts = mkdtempSync(join(tmpdir(), 'af-explore-scrub-'));
  const job: ExploreJob = {
    baseURL: BASE,
    artifacts,
    goals: [goal],
    personas: [magicPersona()],
    inbox: inboxFor(link),
    headless: true,
    open: async () => session.asSession(),
  };
  try {
    const [x] = await explore(job);
    assert.equal(x!.persona, 'member', 'the exploration did not sign in');
    assert.ok(x!.journey.some((m) => m.kind === 'goto' && m.url === '/v/:token?token='),
      `the move back to the sentinel page was not reduced: ${JSON.stringify(x!.journey)}`);
    assert.ok(x!.missing.some((m) => m.includes('Delete account')), 'the refused control was not named');
    const requests = x!.requests.map((r) => `${r.method} ${r.path}`);
    assert.ok(requests.includes('POST /api/orders'),
      `the request made after the sign in was dropped: ${JSON.stringify(requests)}`);
    assert.ok(!requests.some((r) => r.includes('/auth/confirm')), `the sign in leg was reported: ${JSON.stringify(requests)}`);
    assertNoSentinel(x, 'the exploration');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

// A sentence is cut at 297 characters where it is found, before anything is taken out of it.
test('the beginning of a password that was cut short is taken out at the end, and a word that starts alike stays', () => {
  const password = 'testing  the horse';
  const said = (rest: string) => `The page shows an error. It says: "${rest}`;
  const finalised = (detail: string) => finaliseWorkflowResult({
    workflow: { name: 'w', description: 'Go.', expect: ['"x"'] },
    outcome: { verdict: 'fail', cause: 'expectation-not-met', detail, attempts: [{ cause: 'expectation-not-met', detail, durationMs: 1 }], reproduction: [] },
    steps: ['Open /testing/the/page'], evidence: { console: [], failed: [] }, durationMs: 1, startedAt: '', finishedAt: '', observed: {},
  }, [password]);
  for (const end of ['testing  the...', 'testing the ho"', 'testing th', 'testing the horse is wrong"']) {
    const out = JSON.stringify(finalised(said(`The word is ${end}`)));
    assert.doesNotMatch(out, /testing +th/, end);
    assert.match(out, /\/testing\/the\/page/);
  }
});
