// A request the session reached during a sign in and again after it is reported
// once it is made after the sign in. The sign in leg is cleared as a whole, by
// its end, rather than counted by position: a request that repeats an earlier
// one is never appended, so a position into the list would slice away the one
// made after signing in.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import { ReachedLog } from '../src/observe.ts';
import { BASE, SiteSession, inboxFor, magicPersona } from './site_fake.ts';

const SENTINEL = 'Zx9Qw3Lp7Rt2Mv8Nb5Kc4';

test('a log keeps each method and path once, in first seen order, and never more than its cap', () => {
  const log = new ReachedLog(2);
  log.add('GET', '/a');
  log.add('GET', '/a');
  log.add('POST', '/a');
  log.add('GET', '/b');
  assert.deepEqual(log.list(), [{ method: 'GET', path: '/a' }, { method: 'POST', path: '/a' }]);
});

test('clearing a log forgets what it saw, so a request made again afterwards is recorded again', () => {
  const log = new ReachedLog(10);
  log.add('POST', '/api/orders');
  log.clear();
  assert.deepEqual(log.list(), []);
  log.add('POST', '/api/orders');
  assert.deepEqual(log.list(), [{ method: 'POST', path: '/api/orders' }]);
});

test('a request made during the sign in and again after it is reported, and the sign in leg is not', async () => {
  const link = `${BASE}/auth/confirm?token=${SENTINEL}`;
  // Every navigation makes the same two requests, so each is made during the
  // sign in and again after it. Only the second hit may be reported.
  const session = new SiteSession({
    pages: { start: { url: `${BASE}/dashboard`, text: 'Welcome.' } },
    alsoReach: [
      { method: 'GET', url: `${BASE}/dashboard?tab=orders` },
      { method: 'POST', url: `${BASE}/api/orders` },
    ],
  });
  const dir = mkdtempSync(join(tmpdir(), 'af-reached-signin-'));
  const job: Job = {
    baseURL: BASE,
    artifacts: dir,
    workflows: [{
      name: 'orders', description: 'Place an order.', expect: ['"Welcome."'],
      persona: 'member', startPath: '/dashboard?tab=orders',
    }],
    personas: [magicPersona()],
    attempts: 1,
    headless: true,
    open: async () => session.asSession(),
    inbox: inboxFor(link),
  };
  try {
    const [result] = await run(job);
    assert.equal(result!.outcome.verdict, 'pass', JSON.stringify(result!.outcome));
    assert.deepEqual(result!.requests, [
      { method: 'GET', path: '/dashboard?tab=' },
      { method: 'POST', path: '/api/orders' },
    ]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
