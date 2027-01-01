// A page that this machine lost, because its own network changed, is not the
// application's failure. A page the application did not deliver still is.
import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type IncomingMessage, type Server } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { AddressInfo } from 'node:net';
import type { Route } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { run, type Job } from '../src/execute.ts';
import { explore } from '../src/explore.ts';
import { accessProbe, browserProber } from '../src/access.ts';
import { signIn, type Page, type Persona } from '../src/login.ts';
import type { InboxSource } from '../src/inbox.ts';
import type { WorkflowResult } from '../src/execute.ts';

type Abort = NonNullable<Parameters<Route['abort']>[0]>;
/** Which form loses its answer: the first `times` of them, for this reason. */
interface Loss { readonly at: string; readonly why: Abort; readonly times: number }

const PASSWORD: Persona = { name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password' };
const TOTP: Persona = { ...PASSWORD, login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' };
const FORM = (to: string, inside: string) => `<form method=post action=${to}>${inside}</form>`;
const EMAIL = '<label>Email <input name=email></label>';
const KEY = '<label>Password <input type=password name=password></label><button>Sign in</button>';

describe('a page lost by this machine', { concurrency: false }, () => {
  let server: Server; let base = ''; let artifacts = ''; let host: BrowserHost;
  /** What arrived at the application, and which of it is cut off there. */
  const arrived: string[] = []; let cuts = ''; let broken = false;

  before(async () => {
    artifacts = mkdtempSync(join(tmpdir(), 'af-lost-page-'));
    host = new BrowserHost({ headless: true });
    server = createServer((q: IncomingMessage, r) => {
      const at = `${q.method} ${q.url}`;
      if (q.method === 'POST') arrived.push(q.url!);
      if (q.method === 'POST' && q.url === cuts) return void q.socket.destroy();
      const to = (l: string) => { r.statusCode = 303; r.setHeader('location', l); r.end(); };
      if (at === 'POST /session') return to('/dashboard');
      if (at === 'POST /password') return to('/code');
      if (at === 'POST /verify') return to('/dashboard');
      if (at === 'POST /orders') return to('/thanks');
      const html = (b: string) => { r.setHeader('content-type', 'text/html'); r.end(`<!doctype html><meta charset=utf-8><title>Shop</title>${b}`); };
      if (q.url === '/code') return html(FORM('/verify', '<label>Verification code <input name=code></label><button>Sign in</button>'));
      if (q.url === '/dashboard') return html(`<h1>Dashboard</h1>${FORM('/orders', '<button>Place order</button>')}`);
      if (q.url === '/thanks') return html(broken ? '<h1>Something went wrong</h1>' : '<h1>Order received</h1>');
      if (q.url === '/factor') return html(FORM('/password', EMAIL + KEY));
      return html(FORM('/session', EMAIL + KEY));
    });
    await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
    base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  });
  after(async () => {
    await host.close();
    server.closeAllConnections(); await new Promise((done) => server.close(done));
    rmSync(artifacts, { recursive: true, force: true });
  });

  /** opener gives sessions of the real kind whose browser loses what `loss` says. */
  const opener = (loss?: Loss, browser = host) => {
    let left = loss?.times ?? 0; arrived.length = 0;
    return async (o: Parameters<typeof Session.open>[0]): Promise<Session> => {
      const session = await Session.open({ ...o, host: browser });
      const context = (await browser.get()).contexts().at(-1)!;
      if (loss) await context.route(`**${loss.at}`, (r) => (r.request().method() === 'POST' && left-- > 0 ? r.abort(loss.why) : r.fallback()));
      return session;
    };
  };
  const order = async (persona: Persona, attempts: number, loss?: Loss, browser = host): Promise<WorkflowResult> => {
    const job: Job = {
      baseURL: base, artifacts, attempts, headless: true, open: opener(loss, browser),
      personas: [{ ...persona, signInPath: persona.login === 'totp' ? '/factor' : '/login' }],
      workflows: [{ name: 'order', description: 'Place order', persona: 'owner', startPath: '/dashboard', expect: ['"Order received"'] }],
    };
    return (await run(job))[0]!;
  };
  const wander = async (loss?: Loss, browser = host) => (await explore({
    baseURL: base, artifacts, headless: true, open: opener(loss, browser), personas: [{ ...PASSWORD, signInPath: '/login' }],
    goals: [{ name: 'order', goal: 'Reach the page that says "Order received"', seed: 'one', persona: 'owner', startPath: '/dashboard', maxSteps: 4 }],
  }))[0]!;

  test('a sign in whose page was lost begins again from the start', async () => {
    const got = await order(PASSWORD, 2, { at: '/session', why: 'internetdisconnected', times: 1 });
    assert.equal(got.outcome.verdict, 'pass', JSON.stringify(got.outcome));
    assert.deepEqual(got.outcome.attempts.map((a) => a.cause), ['runner-failure', 'succeeded']);
    assert.match(got.outcome.attempts[0]!.detail, /^Signing in as owner was not finished\. The network of the machine/);
  });

  test('with no attempt left it could not be told, and the report says why', async () => {
    for (const [persona, at] of [[PASSWORD, '/session'], [TOTP, '/password'], [TOTP, '/verify']] as const) {
      const began = Date.now();
      const got = await order(persona, 1, { at, why: 'internetdisconnected', times: 1 });
      assert.deepEqual([got.outcome.verdict, got.outcome.cause], ['blocked', 'runner-failure'], `${at}: ${got.outcome.detail}`);
      assert.match(got.outcome.detail, /network of the machine .*net::ERR_INTERNET_DISCONNECTED.*nothing about the application/, at);
      assert.ok(Date.now() - began < 25_000, `${at}: it waited for a page that could not come any more`);
      // Never sent a second time by itself.
      assert.equal(arrived.filter((p) => p === at).length, 0, at);
    }
  });

  test('a sign in the application cut off, or could not be reached for, is still its failure', async () => {
    // Side by side, each in a browser of its own, because each waits as long as a sign in may take.
    const alone = async <T>(look: (browser: BrowserHost) => Promise<T>): Promise<T> => {
      const browser = new BrowserHost({ headless: true });
      try { return await look(browser); } finally { await browser.close(); }
    };
    cuts = '/session';
    try {
      const reasons = ['connectionreset', 'connectionrefused', 'namenotresolved'] as const;
      const [down, cut, ...rest] = await Promise.all([
        alone((b) => wander({ at: '/session', why: 'connectionrefused', times: 9 }, b)),
        alone((b) => order(PASSWORD, 1, undefined, b)),
        ...reasons.map((why) => alone((b) => order(PASSWORD, 1, { at: '/session', why, times: 9 }, b))),
      ]);
      for (const [i, got] of [cut, ...rest].entries()) {
        const how = reasons[i - 1] ?? 'cut by the application';
        assert.deepEqual([got.outcome.verdict, got.outcome.cause], ['fail', 'application-error'], `${how}: ${got.outcome.detail}`);
        assert.match(got.outcome.detail, /neither a signed in state nor an error\. The last address was chrome-error:/, how);
      }
      assert.ok(arrived.includes('/session'), 'the form never arrived, so nothing was cut');
      assert.equal(down.outcome.cause, 'environment-incomplete', down.outcome.detail);
    } finally { cuts = ''; }
  });

  test('a lost order response does not authorize another submission', async () => {
    const loss = { at: '/orders', why: 'internetdisconnected', times: 1 } as const;
    const got = await order(PASSWORD, 2, loss);
    assert.deepEqual([got.outcome.verdict, ...got.outcome.attempts.map((a) => a.cause)], ['blocked', 'runner-failure'], JSON.stringify(got.outcome));
    assert.equal(arrived.filter((path) => path === '/orders').length, 0, 'the intercepted POST was never sent again');
    const once = await order(PASSWORD, 1, loss);
    assert.deepEqual([once.outcome.verdict, once.outcome.cause], ['blocked', 'runner-failure'], once.outcome.detail);
    assert.match(once.outcome.detail, /^The network of the machine that ran this check was gone/);
  });

  test('a later step the application cut off, or a failure after a lost page, is still a failure', async () => {
    cuts = '/orders';
    try {
      const got = await order(PASSWORD, 1);
      assert.deepEqual([got.outcome.verdict, got.outcome.cause], ['fail', 'expectation-not-met'], got.outcome.detail);
    } finally { cuts = ''; }
    broken = true;
    try {
      const got = await order(PASSWORD, 2, { at: '/session', why: 'internetdisconnected', times: 1 });
      assert.deepEqual([got.outcome.verdict, ...got.outcome.attempts.map((a) => a.cause)], ['fail', 'runner-failure', 'expectation-not-met'], JSON.stringify(got.outcome));
    } finally { broken = false; }
  });

  test('an exploration reports a lost page as its own and finds nothing on it', async () => {
    for (const at of ['/session', '/orders']) {
      const got = await wander({ at, why: 'internetdisconnected', times: 1 });
      assert.deepEqual([got.outcome.verdict, got.outcome.cause, got.findings], ['blocked', 'runner-failure', []], `${at}: ${got.outcome.detail}`);
      assert.match(got.outcome.detail, /network of the machine/, at);
    }
    const cut = await wander({ at: '/orders', why: 'connectionreset', times: 9 });
    assert.deepEqual([cut.outcome.verdict, cut.outcome.cause], ['pass', 'explored'], cut.outcome.detail);
    assert.ok(cut.findings.length > 0, 'a page the application did not deliver was not found');
  });

  test('a machine without any network ends soon and says so', async () => {
    const seen: string[] = [];
    const offline = async (o: Parameters<typeof Session.open>[0]): Promise<Session> => {
      const session = await Session.open({ ...o, host });
      await (await host.get()).contexts().at(-1)!.route('**/*', (r) => { seen.push(r.request().url()); return r.abort('internetdisconnected'); });
      return session;
    };
    const began = Date.now();
    const [got] = await run({
      baseURL: base, artifacts, attempts: 2, headless: true, open: offline, personas: [{ ...PASSWORD, signInPath: '/login' }],
      workflows: [{ name: 'order', description: 'Place order', persona: 'owner', startPath: '/dashboard', expect: ['"Order received"'] }],
    });
    assert.deepEqual([got!.outcome.verdict, got!.outcome.cause], ['blocked', 'runner-failure'], got!.outcome.detail);
    assert.match(got!.outcome.detail, /^The network of the machine that ran this check was gone while a page was loading \(net::ERR_INTERNET_DISCONNECTED\)/);
    // One address, opened four times in each of the two attempts, and no other path is searched.
    assert.deepEqual(seen, Array(8).fill(`${base}/login`));
    assert.ok(Date.now() - began < 20_000, `it took ${Date.now() - began} ms`);
  });

  test('the check between two accounts names the lost page as the reason', async () => {
    const job = {
      baseURL: base, artifacts, headless: true, personas: [{ ...PASSWORD, signInPath: '/login' }],
      objects: [{ route: '/orders/{id}', id: '1', objectClass: 'an order', canary: 'CANARY', owner: { user: 'somebody' } }],
      open: opener({ at: '/session', why: 'internetdisconnected', times: 1 }),
    };
    const got = await accessProbe(job, browserProber(job));
    assert.match(JSON.stringify(got), /Signing in as owner was not finished\. The network of the machine/);
  });

  test('the next page that is asked for is judged again', async () => {
    const session = await opener({ at: '/session', why: 'internetdisconnected', times: 1 })({ artifacts, headless: true });
    try {
      const page = session.page();
      await page.goto(`${base}/login`);
      assert.equal(page.lost!(), undefined);
      await page.click(/^Sign in$/);
      assert.match(page.lost!()!, /ERR_INTERNET_DISCONNECTED/);
      await assert.rejects(session.snapshot(), /network of the machine/);
      await page.goto(`${base}/thanks`);
      assert.equal(page.lost!(), undefined);
      assert.match((await session.snapshot()).text, /Order received/);
    } finally { await session.close('lost-next'); }
  });

  test('a part of a page that was lost does not lose the page', async () => {
    const session = await opener()({ artifacts, headless: true });
    try {
      await (await host.get()).contexts().at(-1)!.route('**/inside', (r) => r.abort('internetdisconnected'));
      const page = session.page();
      await page.goto(`${base}/thanks`);
      await (await host.get()).contexts().at(-1)!.pages()[0]!.evaluate(() => {
        const frame = document.createElement('iframe'); frame.src = '/inside'; document.body.append(frame);
        return fetch('/inside').catch(() => undefined).then(() => undefined);
      });
      assert.match((await session.snapshot()).text, /Order received/);
    } finally { await session.close('lost-part'); }
  });
});

/** A page that is lost once `after` presses have been made. */
function losing(presses: number, typed: string[] = [], opens: () => string | undefined = () => undefined): Page {
  let left = presses;
  return {
    async goto(url) { const why = opens(); if (why !== undefined && url.includes('/link/')) throw new Error(`page.goto: ${why} at ${url}`); },
    async fill(_field, value) { typed.push(value); }, async check() {}, async has() { return true; },
    async click() { left--; },
    async waitForAny(patterns) { return left <= 0 ? null : patterns.find((p) => p.test('verification code')) ?? null; },
    async text() { return ''; }, url() { return left <= 0 ? 'chrome-error://chromewebdata/' : 'http://127.0.0.1:1/login'; },
    lost() { return left <= 0 ? 'net::ERR_NETWORK_CHANGED' : undefined; },
  };
}

test('a request for a link or a code that was lost does not wait for the message', async () => {
  for (const login of ['magic_link', 'email_code'] as const) {
    let asked = 0;
    const inbox: InboxSource = { async list() { return []; }, async issue() { asked++; throw new Error('no message'); } };
    const got = await signIn(losing(1), { name: 'member', email: 'member@example.test', login }, { baseURL: 'http://127.0.0.1:1', inbox });
    assert.deepEqual([got.ok, got.blocked, got.lost, asked], [false, true, true, 0], `${login}: ${got.detail}`);
    assert.match(got.detail, /net::ERR_NETWORK_CHANGED/);
  }
});

test('a sign in link this machine could not open is not blamed on the address in it', async () => {
  const link = 'http://127.0.0.1:1/link/kJhGfDsAqWeRtYuI';
  const inbox: InboxSource = { async list() { return []; }, async issue() { return { seq: 1, at: '2026-12-12T00:00:00Z', provider: 'test', kind: 'mail', link }; } };
  const go = (why: string) => signIn(losing(9, [], () => why), { name: 'member', email: 'member@example.test', login: 'magic_link' }, { baseURL: 'http://127.0.0.1:1', inbox });
  const lost = await go('net::ERR_NETWORK_CHANGED');
  assert.deepEqual([lost.ok, lost.lost], [false, true]);
  assert.doesNotMatch(lost.detail, /kJhGfDsAqWeRtYuI|address it builds/);
  assert.ok(lost.secrets?.some((s) => s.includes('kJhGfDsAqWeRtYuI')), 'the link was not handed back to be kept out of the report');
  const refused = await go('net::ERR_CONNECTION_REFUSED');
  assert.equal(refused.lost, undefined);
  assert.match(refused.detail, /address it builds links from/);
});

test('the sign in after a lost one types a code the application has not seen', async () => {
  // Three seconds before the end of a window, on a clock that goes on.
  const began = Date.now(); const now = () => 1_700_000_007_000 + (Date.now() - began);
  const person: Persona = { ...TOTP, totpSecret: 'GEZDGNBVGY3TQOJQ' };
  const typed: string[] = [];
  const first = await signIn(losing(2, typed), person, { baseURL: 'http://127.0.0.1:1', now });
  assert.equal(first.lost, true, first.detail);
  await signIn(losing(2, typed), person, { baseURL: 'http://127.0.0.1:1', now });
  const codes = typed.filter((v) => /^\d{6}$/.test(v));
  assert.equal(codes.length, 2);
  assert.notEqual(codes[0], codes[1]);
  assert.ok(first.secrets?.includes(codes[0]!));
});
