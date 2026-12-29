// A page that never answers does not hold the run open.
//
// Every wait here is bounded by the test as well, so that the bug this guards
// against is a red test and not a suite that never ends.
import { after, afterEach, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium, type Browser, type CDPSession, type Page } from 'playwright';
import { Session } from '../src/browser.ts';
import { retryNetworkChange } from '../src/navigate.ts';
import { readState, settle } from '../src/ui/conditions.ts';
import { answerWithin, limitCalls, PageSilent, setPatience, wentSilent, silences, whileItLasts } from '../src/ui/limit.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { population } from '../src/ui/population.ts';
import { Watch } from '../src/ui/watch.ts';
import { shop, type Temper } from './fixtures/uisilent/server.ts';

let browser: Browser; let server: Server; let base = '';
/** The traps a page can spring, by number, so that an address holds no code. */
const snares: string[] = [];
before(async () => {
  browser = await chromium.launch();
  server = createServer((q, r) => {
    const sandbox = q.url === '/sandboxed';
    if (q.url?.startsWith('/snare?')) {
      // The page springs its trap when it is asked what can be pressed.
      r.writeHead(200, { 'content-type': 'text/html' });
      r.end(`<!doctype html><title>t</title><body><p>Hello there</p><button>Go</button><script>const all = document.querySelectorAll.bind(document); document.querySelectorAll = (s) => { if (s.startsWith('button, a[href]')) { ${snares[Number(q.url.slice(7))] ?? ''} } return all(s); };</script>`);
      return;
    }
    r.writeHead(200, { 'content-type': 'text/html', ...(sandbox ? { 'content-security-policy': "default-src 'none'; sandbox;" } : {}) });
    r.end(`<!doctype html><title>t</title><body><p>Hello there</p><input>${q.url === '/loops' ? '<script>setTimeout(() => { for (;;); }, 300);</script>' : ''}`);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });
// The short patience begins where a page is about to stop answering. What a page that is
// well does before that has the ordinary one: a busy machine can take a second over a click.
afterEach(() => setPatience());

async function on<T>(path: string, act: (pw: Page) => Promise<T>): Promise<T> {
  const context = await browser.newContext();
  try { const pw = await context.newPage(); limitCalls(pw); await retryNetworkChange(() => pw.goto(`${base}${path}`)); return await act(pw); } finally { await context.close(); }
}
const bounded = <T>(p: Promise<T>, ms: number) => {
  let bell: NodeJS.Timeout | undefined;
  return Promise.race([p, new Promise<never>((_, no) => { bell = setTimeout(() => no(new Error(`still waiting after ${ms} ms`)), ms); })]).finally(() => clearTimeout(bell));
};

const ASKS: Record<string, (pw: Page) => Promise<unknown>> = {
  'page.evaluate': (pw) => pw.evaluate(() => document.title),
  'page.title': (pw) => pw.title(),
  'page.content': (pw) => pw.content(),
  'frame.evaluate': (pw) => pw.mainFrame().evaluate(() => 1),
  'locator.count': (pw) => pw.locator('p').count(),
  'locator.evaluateAll': (pw) => pw.locator('p').evaluateAll((all) => all.length),
  'locator.allInnerTexts': (pw) => pw.locator('p').allInnerTexts(),
  'keyboard.press': (pw) => pw.keyboard.press('Tab'),
};
for (const [what, ask] of Object.entries(ASKS)) {
  test(`${what} on a page whose script never ends is given up`, async () => {
    setPatience(700);
    await on('/loops', async (pw) => {
      await pw.waitForTimeout(600);
      await assert.rejects(bounded(ask(pw), 10_000), PageSilent);
    });
  });
}

test('a promise the page never keeps is given up, and the page is asked again', async () => {
  setPatience(500);
  await on('/', async (pw) => {
    await assert.rejects(bounded(pw.evaluate(() => new Promise(() => undefined)), 10_000), (e: Error) => e instanceof PageSilent && /did not answer within 500 ms \((?:page|frame)\.evaluate\)/.test(e.message));
    assert.equal(wentSilent(pw), true); setPatience(10_000);
    assert.equal(await pw.evaluate(() => document.title), 't', 'a page that answers again is listened to');
    assert.equal(wentSilent(pw), false);
  });
});

test('a call that names its own limit keeps it, and its own message', async () => {
  setPatience(200);
  await on('/', async (pw) => {
    await assert.rejects(pw.locator('#absent').click({ timeout: 900 }), (e: Error) => !(e instanceof PageSilent) && /900ms/.test(e.message));
  });
});

test('a window the page opens has the limit without being asked for', async () => {
  await on('/', async (pw) => {
    const opening = pw.waitForEvent('popup');
    await pw.evaluate((to) => { window.open(to); }, `${base}/`);
    const popup = await opening; await popup.waitForLoadState(); setPatience(700);
    await assert.rejects(bounded(popup.evaluate(() => new Promise(() => undefined)), 10_000), PageSilent);
  });
});

test('an error of the page is passed on as it is', async () => {
  await on('/', async (pw) => { await assert.rejects(pw.evaluate(() => { throw new Error('its own'); }), /its own/); });
});

test('a page that may run nothing is read like any other', async () => {
  setPatience(3_000);
  await on('/sandboxed', async (pw) => {
    const began = Date.now();
    await bounded(settle(pw), 10_000);
    assert.ok(Date.now() - began < 2_900, 'it was waited for as if it could draw');
    assert.match((await readState(pw)).text, /Hello there/);
  });
});

test('a page that says nothing is not read as an empty one', async () => {
  setPatience(500);
  await on('/loops', async (pw) => { await pw.waitForTimeout(600); await assert.rejects(bounded(readState(pw), 10_000), PageSilent); });
});

test('the pages workflows and explorations are driven on have the limit too', async () => {
  setPatience(700);
  const s = await Session.open({ artifacts: '/tmp/none' });
  try {
    await s.page().goto(`${base}/loops`); await new Promise((r) => setTimeout(r, 600));
    await assert.rejects(bounded(s.snapshot(), 20_000), PageSilent, 'it was read as a page with nothing on it');
  } finally { await s.close('limit').catch(() => undefined); }
});

const SRC = fileURLToPath(new URL('../src', import.meta.url));
const sources = () => (readdirSync(SRC, { recursive: true }) as string[]).filter((f) => f.endsWith('.ts')).map((f) => ({ f: f.replaceAll('\\', '/'), text: readFileSync(join(SRC, f), 'utf8').replace(/^\s*(?:\/\/|\*|\/\*).*$/gm, '') }));
/** What makes a page, and what puts the limit on one. */
const MAKES = /\.(?:newPage|firstWindow|connectOverCDP|launchPersistentContext)\(/;
const LIMITS = /\blimitCalls\(/;
/** A question whose answer waits for a timer or a frame inside the page. */
const WAITS = /\.evaluate(?:All|Handle)?\(\s*(?:async\b|\([^)]*\)\s*=>\s*(?:new\s+)?Promise\b)/;

test('every place that makes a page puts the limit on it', () => {
  const makers = sources().filter((s) => MAKES.test(s.text));
  assert.deepEqual(makers.map((s) => s.f).sort(), ['browser.ts', 'drivers/electron.ts', 'pages/read.ts', 'ui/inspect.ts']);
  assert.deepEqual(makers.filter((s) => !LIMITS.test(s.text)).map((s) => s.f), [], 'a page made here can be asked something with no limit');
});

test('no question waits for the page to keep time', () => {
  assert.deepEqual(sources().filter((s) => WAITS.test(s.text)).map((s) => s.f), []);
  assert.match('await pw.evaluate(() => Promise.race([', WAITS); assert.match('pw.evaluate(async () => {', WAITS);
});

const inspect = (temper: Temper, more: { finishMs?: number; whole?: true } = {}) => async () => {
  const s = await shop(temper);
  try {
    return { asked: s.asked, r: await bounded(inspectUI({ baseURL: s.url, artifacts: '/tmp/none', personas: [], ...(more.finishMs === undefined ? {} : { finishMs: more.finishMs }), doc: { seed: 'ui', maxMs: more.whole ? 180_000 : more.finishMs === undefined ? 45_000 : 20_000, users: 0, maxWalks: 1, maxPages: 3, conditions: [], ...(more.whole ? {} : { outage: { url: s.url, token: 't' } }) } }), more.whole ? 280_000 : 150_000) };
  } finally { s.close(); }
};

test('an application whose error page may run nothing is inspected to the end', async () => {
  const { r, asked } = await inspect('sandboxed')();
  assert.deepEqual(asked, ['/break', '/mend']);
  assert.deepEqual(r.findings.filter((f) => f.condition === 'database_down').map((f) => f.kind), [], 'it said what was wrong and came back');
  assert.doesNotMatch(r.missing.join('\n'), /did not answer|Not looked at/);
  assert.notEqual(r.verdict, 'blocked', r.detail);
});

test('an application whose pages stop answering after the restart returns, and has not passed', async () => {
  setPatience(5_000);
  const { r } = await inspect('loops')();
  assert.equal(r.verdict, 'blocked', JSON.stringify(r.findings));
  assert.match(r.detail, /stopped answering when the database was stopped and started again/);
  assert.match(r.missing.join('\n'), /Did not finish watching \S*\/unread after the database came back: the page did not answer/);
});

test('an inspection that is still waiting past its end is stopped from outside, and names what it did not look at', async () => {
  const { r } = await inspect('mute', { finishMs: 12_000 })();
  assert.equal(r.verdict, 'blocked', JSON.stringify(r.findings));
  assert.match(r.detail, /The inspection stopped: it was still waiting after \d+ seconds/);
  assert.match(r.missing.join('\n'), /^Did not finish the inspection, which was stopped\. Not looked at: what people see while the database is stopped, signing out\.$/m);
});

test('a page that never answers is named as unfinished, with no outage in sight', async () => {
  // The machine that runs this on Windows can take five seconds for a page that is well.
  setPatience(process.platform === 'win32' ? 15_000 : 5_000);
  const { r } = await inspect('frozen', { whole: true })();
  assert.match(r.missing.join('\n'), /^Did not finish \S*\/unread: the page did not answer\.$/m);
  assert.doesNotMatch(r.missing.join('\n'), /^Did not finish \S*\/starred: the page did not answer\.$/m, 'a page that answers was named');
});

test('a page that was silent is given the whole patience for its next document', async () => {
  setPatience(3_000);
  await on('/', async (pw) => {
    await assert.rejects(pw.evaluate(() => new Promise(() => undefined)), PageSilent);
    await pw.goto(`${base}/`);
    assert.equal(await pw.evaluate(() => new Promise((r) => setTimeout(() => r('late'), 1_800))), 'late');
  });
});

// It wakes up again in time for the next question, so each question has to
// notice for itself.
const BUSY = 'const until = Date.now() + 2200; while (Date.now() < until);';
for (const [when, act] of [['while the controls are read', BUSY], ['while the text is read', `setTimeout(() => { ${BUSY} }, 0);`]] as const) {
  test(`a page that goes silent ${when} is not a page without them`, async () => {
    setPatience(1_500);
    const s = await Session.open({ artifacts: '/tmp/none' });
    try {
      await s.page().goto(`${base}/snare?${snares.push(act) - 1}`);
      await assert.rejects(bounded(s.snapshot(), 20_000), PageSilent);
    } finally { await s.close('limit').catch(() => undefined); }
  });
}

test('a page that leaves a key press unanswered is remembered by its address', async () => {
  setPatience(700); const heard: string[] = [];
  await on('/loops', async (pw) => {
    limitCalls(pw, (url) => { heard.push(url); });
    await pw.waitForTimeout(600);
    await assert.rejects(pw.keyboard.press('Tab'), PageSilent);
  });
  assert.deepEqual(heard, [`${base}/loops`]);
});

test('one late answer is not a page that never answers, and two silent visits are', async () => {
  setPatience(700); const s = silences();
  await on('/loops', async (pw) => {
    limitCalls(pw, s.hear);
    await pw.waitForTimeout(600);
    for (let asked = 0; asked < 3; asked++) await assert.rejects(pw.keyboard.press('Tab'), PageSilent);
  });
  assert.deepEqual(s.named(), [], 'three questions in one visit are one silence');
  await on('/loops', async (pw) => {
    limitCalls(pw, s.hear);
    await pw.waitForTimeout(600);
    await assert.rejects(pw.keyboard.press('Tab'), PageSilent);
  });
  assert.deepEqual(s.named(), [`${base}/loops`]);
});

test('a page that is slow and answers after all is not one that never answers', async () => {
  const s = silences();
  for (let visit = 0; visit < 3; visit++) {
    setPatience();
    await on('/', async (pw) => {
      limitCalls(pw, s.hear); setPatience(400);
      await assert.rejects(pw.evaluate(() => { const until = Date.now() + 900; while (Date.now() < until); }), PageSilent);
      setPatience(10_000); await pw.waitForTimeout(1_200);
      assert.equal(await pw.evaluate(() => 1), 1);
    });
  }
  assert.deepEqual(s.named(), []);
});

test('the late answer to the only question a page was asked counts as an answer', async () => {
  const s = silences();
  for (let visit = 0; visit < 3; visit++) {
    setPatience();
    await on('/', async (pw) => {
      limitCalls(pw, s.hear); setPatience(400);
      await assert.rejects(pw.evaluate(() => { const until = Date.now() + 900; while (Date.now() < until); }), PageSilent);
      await new Promise((ok) => setTimeout(ok, 1_200));
    });
  }
  assert.deepEqual(s.named(), []);
});

// frozen waits until a page has stopped answering, asked past the limits, so that the
// question is not counted. A tab that is closed before its script ran froze nobody.
const frozen = async (cdp: CDPSession): Promise<void> => {
  for (let i = 0; i < 100; i++) {
    const says = await Promise.race([cdp.send('Runtime.evaluate', { expression: '1' }).then(() => true, () => true), new Promise<boolean>((ok) => setTimeout(ok, 250, false))]);
    if (!says) return;
    await new Promise((ok) => setTimeout(ok, 30));
  }
  throw new Error('the page beside the tab never froze, so this shows nothing');
};
for (const [how, open, closes] of [
  ['the page itself', (pw: Page) => pw.evaluate(() => { window.open('/unread'); }), false],
  // As the inspection does it. A tab that is closed goes on holding the process.
  ['a click with Ctrl, and closed', (pw: Page) => pw.locator('a', { hasText: 'Unread' }).first().click({ modifiers: ['ControlOrMeta'], timeout: 2_500 }).catch(() => undefined), true],
] as const) {
  test(`a tab that freezes is named itself, and not the healthy page beside it, opened by ${how}`, async () => {
    const heard: string[] = []; const s = await shop('frozen');
    const context = await browser.newContext();
    try {
      const pw = await context.newPage(); limitCalls(pw, (url) => { heard.push(new URL(url).pathname); });
      await pw.goto(`${s.url}/starred`);
      const cdp = await context.newCDPSession(pw);
      const opened: Page[] = []; context.on('page', (p) => { opened.push(p); });
      await open(pw); setPatience(700); await frozen(cdp);
      if (closes) for (const p of opened) await Promise.race([p.close().catch(() => undefined), new Promise((ok) => setTimeout(ok, 1_000))]);
      await assert.rejects(pw.evaluate(() => 1), PageSilent);
    } finally { await context.close(); s.close(); }
    assert.deepEqual([...new Set(heard)], ['/unread']);
  });
}

test('the first request of a window that is answered when everything is closed ends nothing, and another error is passed on', async () => {
  const s = await shop('frozen'); const context = await browser.newContext(); const page = await context.newPage();
  try {
    await page.goto(`${s.url}/starred`);
    const late = new Promise<void>((ok, no) => {
      void context.route('**/late', (route) => { void whileItLasts(async (r) => { await context.close(); await r.abort(); })(route).then(ok, no); });
    });
    // The first request of a window has no page yet, and only then the error arrives.
    await page.evaluate(() => { window.open('/late'); }).catch(() => undefined);
    await late;
    await assert.rejects(whileItLasts(() => Promise.reject(new Error('something else')))(undefined as never), /something else/);
  } finally { await context.close(); s.close(); }
});

test('nor is what was fetched for a window that closed before it could be handed over', async () => {
  const s = await shop('frozen'); const context = await browser.newContext(); const page = await context.newPage(); let error = '';
  try {
    await page.goto(`${s.url}/starred`);
    // Closing a window begins with this, and an answer can come right after it.
    const late = new Promise<void>((ok, no) => {
      void context.route('**/late', (route) => { void whileItLasts(async (r) => { const got = await r.fetch(); await context.request.dispose(); await r.fulfill({ response: got }).catch((e: Error) => { error = e.message; throw e; }); })(route).then(ok, no); });
    });
    await page.evaluate(() => { window.open('/late'); }).catch(() => undefined);
    await late;
    assert.match(error, /disposed/, 'the control: this is the other word for it');
  } finally { await context.close(); s.close(); }
});

const later = '<script>addEventListener("click", (e) => { if (e.target.id === "stop") { e.preventDefault(); setTimeout(() => { for (;;); }, 400); } });</script>';
for (const [how, open] of [
  ['stays open', async (pw: Page) => { const tab = pw.context().waitForEvent('page'); await pw.locator('#tab').click({ modifiers: ['ControlOrMeta'] }); await (await tab).waitForLoadState(); }],
  ['is closed at once', async (pw: Page) => { const tab = pw.context().waitForEvent('page').then((p) => p.close()); await pw.locator('#tab').click({ modifiers: ['ControlOrMeta'] }); await tab; }],
] as const) {
  test(`a page that freezes by itself is named, and not a healthy tab that ${how}`, async () => {
    const heard: string[] = [];
    // The tab's page comes slowly, so it can be closed before it was read to its end.
    const s = createServer((q, r) => { r.writeHead(200, { 'content-type': 'text/html' }); if (q.url === '/well') { r.write('<!doctype html><title>t</title><p>Hello there</p>'); setTimeout(() => r.end(), 400); return; } r.end(`<!doctype html><title>t</title><a id="tab" href="/well">Tab</a><button id="stop">Stop</button>${later}`); });
    await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
    const context = await browser.newContext();
    try {
      const pw = await context.newPage(); limitCalls(pw, (url) => { heard.push(new URL(url).pathname); });
      await pw.goto(`http://127.0.0.1:${(s.address() as { port: number }).port}/opener`);
      await open(pw);
      assert.equal(await pw.evaluate(() => 1), 1);
      await pw.locator('#stop').click(); setPatience(700); await new Promise((ok) => setTimeout(ok, 700));
      await assert.rejects(pw.evaluate(() => 1), PageSilent);
    } finally { await context.close(); s.closeAllConnections(); s.close(); }
    assert.deepEqual(heard, ['/opener']);
  });
}

test('a tab that comes slowly and then freezes is named, though the page beside it answered meanwhile', async () => {
  const heard: string[] = [];
  const s = createServer((q, r) => { setTimeout(() => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>t</title><p>Hello there</p>${q.url === '/slow' ? '<script>for (;;);</script>' : ''}`); }, q.url === '/slow' ? 600 : 0); });
  await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
  const context = await browser.newContext();
  try {
    const pw = await context.newPage(); limitCalls(pw, (url) => { heard.push(new URL(url).pathname); });
    await pw.goto(`http://127.0.0.1:${(s.address() as { port: number }).port}/opener`);
    const set = context.waitForEvent('request', (r) => /slow/.test(r.url()));
    await pw.evaluate(() => { window.open('/slow'); }); await set;
    assert.equal(await pw.evaluate(() => 1), 1); setPatience(700);
    await new Promise((ok) => setTimeout(ok, 900));
    await assert.rejects(pw.evaluate(() => 1), PageSilent);
  } finally { await context.close(); s.closeAllConnections(); s.close(); }
  assert.deepEqual(heard, ['/slow']);
});

test('a page that asked to go somewhere and stayed is named by its own address', async () => {
  const heard: string[] = [];
  const s = createServer((q, r) => { if (q.url === '/nothing') { r.writeHead(204); r.end(); return; } r.writeHead(200, { 'content-type': 'text/html' }); r.end('<!doctype html><title>t</title><a href="/nothing">Go</a>'); });
  await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
  const context = await browser.newContext();
  try {
    const pw = await context.newPage(); limitCalls(pw, (url) => { heard.push(new URL(url).pathname); });
    await pw.goto(`http://127.0.0.1:${(s.address() as { port: number }).port}/`);
    const answered = context.waitForEvent('response', (r) => /nothing/.test(r.url())); await pw.locator('a').click({ noWaitAfter: true }); await answered;
    await new Promise((ok) => setTimeout(ok, 200)); setPatience(600);
    await assert.rejects(pw.evaluate(() => new Promise(() => undefined)), PageSilent); setPatience();
    // An address that a script wrote was never asked for.
    await pw.goto(`http://127.0.0.1:${(s.address() as { port: number }).port}/`);
    await pw.evaluate(() => history.pushState({}, '', '/written')); setPatience(600);
    await assert.rejects(pw.evaluate(() => new Promise(() => undefined)), PageSilent);
  } finally { await context.close(); s.closeAllConnections(); s.close(); }
  assert.deepEqual(heard, ['/', '/written']);
});

test('somebody in the crowd whose page went silent does nothing more on it', async () => {
  setPatience(900); let pressed = 0;
  const app = createServer((q, r) => {
    if (q.url === '/pressed') { pressed++; r.end(); return; }
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end('<!doctype html><html lang="en"><title>t</title><body><h1>Orders</h1><button onclick="const x = new XMLHttpRequest(); x.open(\'GET\', \'/pressed\', false); x.send(); const until = Date.now() + 1400; while (Date.now() < until);">Add up</button>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const url = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
    await population({
      starts: [url], seed: 'ui', users: 3, steps: 6, until: Date.now() + 60_000,
      open: async () => { const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; },
    });
  } finally { app.closeAllConnections(); app.close(); }
  assert.ok(pressed >= 1 && pressed <= 3, `three people pressed ${pressed} times`);
});

test('answerWithin leaves no late failure behind', async () => {
  await assert.rejects(answerWithin('x', 20, new Promise((_, no) => { setTimeout(() => no(new Error('late')), 60); })), PageSilent);
  await new Promise((r) => setTimeout(r, 120));
});
