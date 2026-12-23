import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type IncomingMessage, type RequestListener, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { askAgain, changesOf, type Changes, type Paused } from '../src/ui/dropped.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { Watch } from '../src/ui/watch.ts';

// A cut connection and one the browser threw away look the same while the
// request is held, so a server that cuts stands in for a network that changes,
// and the word about the network is given by hand. The browser's own word is
// tested by itself: on a machine that is still it says nothing.
let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

// A connection used before is tried again by the browser itself when it is cut,
// so every one here is used once.
const serve = async <T>(answer: RequestListener, act: (url: string) => Promise<T>): Promise<T> => {
  const app = createServer((q, r) => { r.setHeader('connection', 'close'); answer(q, r); }); await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try { return await act(`http://127.0.0.1:${(app.address() as AddressInfo).port}`); } finally { app.closeAllConnections(); app.close(); }
};
const html = (r: ServerResponse, body: string, more = {}) => { r.writeHead(200, { 'content-type': 'text/html', ...more }); r.end(`<!doctype html><html lang="en"><body>${body}</body></html>`); };
const saidToHave = (changed: boolean): Pick<Changes, 'near'> => ({ near: () => Promise.resolve(changed) });

/** open is a page whose lost requests are made again when the network changed. */
async function open(url: string, changed: boolean) {
  const context = await browser.newContext(); const pw = await context.newPage(); const watch = await Watch.attach(context, pw);
  const cdp = await context.newCDPSession(pw); let again = 0;
  cdp.on('Fetch.requestPaused', (e: Paused) => void askAgain(pw, cdp, e, saidToHave(changed)).then((done) => { if (done) again++; else return cdp.send('Fetch.continueRequest', { requestId: e.requestId }); }).catch(() => undefined));
  await cdp.send('Fetch.enable', { patterns: [{ urlPattern: '*', requestStage: 'Response' }] });
  await pw.goto(url); await pw.waitForFunction(() => (window as unknown as { done?: unknown }).done !== undefined);
  const given = await pw.evaluate(() => (window as unknown as { done: Record<string, unknown> }).done);
  const found = (await watch.take()).observations; await context.close();
  return { given, found, again };
}

// The same request twice, once lost on the way and once not. What the server
// was asked and what the page was given have to be the same both times.
test('a request made again is the same request with the same answer', async () => {
  // The browser may try once more by itself, so all it sends for these is cut. It
  // says it can read zstd, and what asks from outside it does not.
  const cut: string[] = []; const asked: Record<string, string> = {};
  const answer = (q: IncomingMessage, r: ServerResponse) => {
    const u = new URL(q.url!, 'http://x'); const kind = u.searchParams.get('kind') ?? '';
    if (u.pathname === '/') { html(r, `<script>const ask = async (path, kind) => { const r = await fetch(path + '?kind=' + kind, { headers: { 'x-mine': 'a' } }); return [r.status, r.type, r.redirected, new URL(r.url).pathname, r.headers.get('content-type'), r.headers.get('x-theirs'), await r.text()]; };
      (async () => { window.done = { lost: [await ask('/data', 'lost'), await ask('/old', 'lost')], whole: [await ask('/data', 'whole'), await ask('/old', 'whole')] }; })().catch((e) => { window.done = { e: String(e) }; })</script>`, { 'set-cookie': 'who=ada; Path=/' }); return; }
    if (kind === 'lost' && u.pathname !== '/new' && /zstd/.test(String(q.headers['accept-encoding']))) { cut.push(u.pathname); q.socket.destroy(); return; }
    if (u.pathname === '/old') { r.writeHead(302, { location: `/new?kind=${kind}`, 'set-cookie': `${kind}=1; Path=/new` }); r.end(); return; }
    const h = q.headers;
    asked[`${kind} ${u.pathname}`] = JSON.stringify([q.method, h.cookie, h['user-agent'], h.accept, h['accept-language'], h.referer, h.origin, h['x-mine'], h['sec-fetch-site'], h['sec-fetch-mode'], h['sec-fetch-dest']]).replace(`${kind}=1`, 'KIND=1');
    r.writeHead(203, { 'content-type': 'text/plain; charset=utf-8', 'x-theirs': 'yes', 'cache-control': 'no-store' });
    r.write('first é '); setTimeout(() => { r.write('second '); setTimeout(() => r.end('third'), 100); }, 100);
  };
  await serve(answer, async (url) => {
    const { given, again, found } = await open(url, true);
    assert.equal(again, 2, `the control: both were lost. ${JSON.stringify([cut, given])}`);
    assert.deepEqual(given.lost, given.whole, 'what the page was given');
    assert.equal(asked['lost /data'], asked['whole /data'], 'what the server was asked');
    assert.match(asked['lost /data']!, /who=ada/); assert.match(asked['lost /new']!, /KIND=1/, 'the cookie of a redirect is kept');
    assert.deepEqual(found, []);
  });
});

test('what was sent is never sent again, and a cut is reported when the network was still', async () => {
  let posts = 0; let gets = 0;
  const answer = (q: IncomingMessage, r: ServerResponse) => {
    if (q.url === '/') { html(r, `<script>(async () => { const a = await fetch('/send', { method: 'POST' }).then(() => 'answered', () => 'lost'); const b = await fetch('/read').then(() => 'answered', () => 'lost'); window.done = { a, b }; })()</script>`); return; }
    if (q.url === '/send') posts++; else if (q.url === '/read') { if (gets++ > 0) { r.end('ok'); return; } } else { r.end(); return; }
    q.socket.destroy();
  };
  await serve(answer, async (url) => {
    const r = await open(url, true);
    assert.deepEqual([r.given, posts, gets], [{ a: 'lost', b: 'answered' }, 1, 2]);
    gets = 0; const still = await open(url, false);
    assert.deepEqual([still.given, gets, still.again], [{ a: 'lost', b: 'lost' }, 1, 0]);
    assert.deepEqual(still.found.map((f) => `${f.kind} ${f.control}`).sort(), ['server_error GET /read', 'server_error POST /send']);
  });
});

test('the browser says nothing of a change on a machine that is still, even while a server cuts', async () => {
  const changes = await changesOf(browser);
  try {
    await serve((q) => { q.socket.destroy(); }, async (url) => { const p = await browser.newPage(); for (let i = 0; i < 5; i++) await p.goto(url).catch(() => undefined); await p.close(); });
    assert.equal(await changes.near(Date.now()), false); assert.equal(changes.seen(), 0);
  } finally { await changes.close(); }
});

test('a server that cuts every twentieth request is reported', { timeout: 200_000 }, async () => {
  // The browser tries some of them once more by itself, and what then arrives was
  // never missing for anybody. So the ones that are cut stay cut. The first
  // visits, which draw the map and read the page, are spared: every other check
  // has to hand over what it met as well.
  const ids = new Set<string>(); const cut = new Set<string>();
  const answer = (q: IncomingMessage, r: ServerResponse) => {
    if (q.url!.startsWith('/api/')) { if (!ids.has(q.url!)) { ids.add(q.url!); if (ids.size > 72 && ids.size % 20 === 0) cut.add(q.url!); } if (cut.has(q.url!)) { q.socket.destroy(); return; } r.end('{}'); return; }
    html(r, '<title>Orders</title><h1>Orders</h1><p>You have three orders on the way.</p><script>for (let i = 0; i < 12; i++) fetch("/api/" + i + "?id=" + Math.random()).catch(() => {})</script>');
  };
  await serve(answer, async (url) => {
    const r = await inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxPages: 1, conditions: [], viewports: [{ name: 'laptop', width: 1280, height: 800, mobile: false }], maxMs: 50_000 } });
    assert.ok(cut.size > 2, `the control: ${cut.size} of ${ids.size} were cut`);
    assert.ok(r.findings.some((f) => f.kind === 'server_error' && /cut off without an answer/.test(f.detail)), `${cut.size} of ${ids.size} ${JSON.stringify([r.findings, r.missing])}`);
    assert.ok(!r.missing.some((m) => /asked again/.test(m)), r.missing.join('\n')); assert.equal(r.verdict, 'fail');
  });
});
