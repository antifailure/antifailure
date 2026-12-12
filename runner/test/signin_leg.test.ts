// What a workflow reports must not carry a value its sign in held or minted.
// These run the whole workflow against a fake browser that records every
// navigation and request the way the real session does, so the sign in leg is
// recorded exactly as it would be in production. The sentinel is planted in the
// sign in leg and in the pages after it, in every place an address can hold one.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import type { Evidence, Session } from '../src/browser.ts';
import type { Page, Persona } from '../src/login.ts';
import type { Snapshot } from '../src/workflow.ts';
import type { InboxSource, Message } from '../src/inbox.ts';
import { ReachedLog } from '../src/observe.ts';

// Shaped like a minted value, so a segment that carries it reads as a token.
const SENTINEL = 'Zx9Qw3Lp7Rt2Mv8Nb5Kc4';
const BASE = 'http://127.0.0.1:1';

interface Reach { method: string; url: string }

// A browser that records each navigation, and each request a page load makes,
// the way the real session records them. landsOn is where a page load ends up
// when the application redirects it, which is where a token in an address
// most often lands.
class RecordingSession {
  readonly #reached = new ReachedLog(1_000);
  #url = '';
  readonly #alsoReach: Reach[];
  readonly #landsOn: string | undefined;
  constructor(alsoReach: Reach[] = [], landsOn?: string) {
    this.#alsoReach = alsoReach;
    this.#landsOn = landsOn;
  }
  #record(method: string, url: string): void {
    const u = new URL(url);
    this.#reached.add(method, u.pathname + u.search);
  }
  page(): Page {
    const session = this;
    return {
      async goto(url: string) {
        session.#url = url;
        session.#record('GET', url);
        if (session.#landsOn !== undefined) {
          session.#url = session.#landsOn;
          session.#record('GET', session.#landsOn);
        }
        for (const r of session.#alsoReach) session.#record(r.method, r.url);
      },
      async fill() {},
      async check() {},
      async click() {},
      // The sign in form is on the page, so the search for it ends at once.
      async has() { return true; },
      // Settle reads any pattern that is not a refusal as signed in.
      async waitForAny() { return /signed in/i; },
      async text() { return ''; },
      url() { return session.#url; },
    };
  }
  async snapshot(): Promise<Snapshot> {
    return {
      url: this.#url, title: 'The page', fields: [], controls: [],
      submits: [], unnamed: 0, text: 'Welcome.',
    };
  }
  reached(): { method: string; path: string }[] {
    return this.#reached.list();
  }
  markSignedIn(): void {
    this.#reached.clear();
  }
  async close(): Promise<Evidence> {
    return { console: [], failed: [], dom: [], responses: [] };
  }
}

// The inbox hands back one message, a magic link, which is what the sign in
// follows. Its query and fragment carry the sentinel, as a real token does.
function inboxFor(link: string): InboxSource {
  const message: Message = { seq: 1, at: '2026-12-12T00:00:00Z', provider: 'test', kind: 'mail', link };
  return {
    async list() { return [message]; },
    async issue() { return message; },
  };
}

function jobFor(
  session: RecordingSession, persona: Persona, startPath: string, inbox?: InboxSource,
): { job: Job; dir: string } {
  const dir = mkdtempSync(join(tmpdir(), 'af-signin-leg-'));
  const job: Job = {
    baseURL: BASE,
    artifacts: dir,
    workflows: [{
      name: 'checkout', description: 'Check out.', expect: ['Welcome.'],
      persona: persona.name, startPath,
    }],
    personas: [persona],
    attempts: 1,
    headless: true,
    open: async () => session as unknown as Session,
    ...(inbox ? { inbox } : {}),
  };
  return { job, dir };
}

async function runJob(job: Job, dir: string) {
  try {
    return await run(job);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test('a magic link sign in leaves its token out of every reported address', async () => {
  const link = `${BASE}/auth/confirm?token=${SENTINEL}&type=magiclink#access_token=${SENTINEL}`;
  const persona: Persona = { name: 'member', email: 'member@example.test', login: 'magic_link' };
  const { job, dir } = jobFor(new RecordingSession(), persona, '/dashboard', inboxFor(link));
  const results = await runJob(job, dir);
  assert.ok(!JSON.stringify(results).includes(SENTINEL), 'the magic link token reached a result');
});

test('a value in a query, a fragment, a path segment and a request path never reaches a result', async () => {
  const persona: Persona = { name: 'member', email: 'member@example.test', login: 'none' };
  // The application redirects the first page to one that carries the value in
  // its query, its fragment and its path, and the page makes a request that
  // carries it in its path too.
  const landsOn = `${BASE}/v/${SENTINEL}?token=${SENTINEL}#access_token=${SENTINEL}`;
  const session = new RecordingSession(
    [{ method: 'POST', url: `${BASE}/api/session/${SENTINEL}` }],
    landsOn,
  );
  const { job, dir } = jobFor(session, persona, '/');
  const results = await runJob(job, dir);
  const text = JSON.stringify(results);
  assert.ok(!text.includes(SENTINEL), 'a planted value reached a result');
  const result = results[0]!;
  // The page it stands on after the load is the one it reports, the redirect target.
  assert.deepEqual(result.visited, [`${BASE}/v/:token?token=`]);
  assert.deepEqual(result.requests, [
    { method: 'GET', path: '/' },
    { method: 'GET', path: '/v/:token?token=' },
    { method: 'POST', path: '/api/session/:token' },
  ]);
});

test('the sign in leg is not reported, and the first page after it is', async () => {
  const link = `${BASE}/auth/confirm?token=${SENTINEL}#access_token=${SENTINEL}`;
  const persona: Persona = { name: 'member', email: 'member@example.test', login: 'magic_link' };
  const { job, dir } = jobFor(new RecordingSession(), persona, '/dashboard?tab=orders', inboxFor(link));
  const results = await runJob(job, dir);
  const result = results[0]!;
  assert.ok(!JSON.stringify(results).includes(SENTINEL), 'the sign in leg reached a result');
  assert.deepEqual(result.visited, [`${BASE}/dashboard?tab=`]);
  assert.deepEqual(result.requests, [{ method: 'GET', path: '/dashboard?tab=' }]);
});

test('a sign in that fails reports none of the requests it made', async () => {
  const link = `${BASE}/auth/confirm?token=${SENTINEL}`;
  const persona: Persona = { name: 'member', email: 'member@example.test', login: 'magic_link' };
  const session = new RecordingSession();
  // No message carries a link, so the sign in is refused before it navigates.
  const empty: InboxSource = {
    async list() { return []; },
    async issue() { return { seq: 1, at: '', provider: 'test', kind: 'mail' }; },
  };
  const { job, dir } = jobFor(session, persona, '/dashboard', empty);
  const results = await runJob(job, dir);
  assert.ok(!JSON.stringify(results).includes(SENTINEL));
  assert.ok(!JSON.stringify(results).includes(link));
});
