import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { test } from 'node:test';
import { gzipSync } from 'node:zlib';
import { chromium, request, type Page, type Request } from 'playwright';
import { fail } from '../src/ui/conditions.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { Kept, keepsFor } from '../src/ui/kept.ts';
import { Watch } from '../src/ui/watch.ts';

const h = (o: Record<string, string>) => Object.entries(o).map(([name, value]) => ({ name, value }));
const FOREVER = 'public, max-age=31536000, immutable';

test('only a file that the application gives to everybody for a time is kept', () => {
  for (const [status, headers, ms] of [
    [200, { 'Cache-Control': FOREVER }, 31_536_000_000],
    [200, { 'cache-control': 'max-age=60, immutable' }, 60_000],
    [200, { 'cache-control': 'public, max-age=60', age: '45' }, 15_000],
    [200, { 'cache-control': 'public, max-age=60', vary: 'Accept-Encoding' }, 60_000],
    [200, { 'cache-control': 'public, max-age=60', age: '90' }, 0],
    [200, { 'cache-control': 'max-age=60' }, 0],
    [200, { 'cache-control': 'public' }, 0],
    [200, { 'cache-control': 'private, max-age=60, immutable' }, 0],
    [200, { 'cache-control': 'public, no-cache, max-age=60' }, 0],
    [200, { 'cache-control': 'public, no-store, max-age=60' }, 0],
    [200, { 'cache-control': FOREVER, vary: 'Cookie' }, 0],
    [200, { 'cache-control': FOREVER, vary: 'accept-encoding, *' }, 0],
    [200, { 'cache-control': FOREVER, 'set-cookie': 'a=1' }, 0],
    [404, { 'cache-control': FOREVER }, 0],
    [200, {}, 0],
  ] as const) assert.equal(keepsFor(status, h(headers)), ms, JSON.stringify(headers));
});

test('a kept file is given as the page reads it, until its time is over, and never more than fits', () => {
  const k = new Kept(); const A = Buffer.from('a');
  k.add('/a', h({ 'content-type': 'text/css', 'Content-Encoding': 'gzip', 'content-length': '9' }), A, 60_000);
  assert.deepEqual(k.get('/a')?.headers, h({ 'content-type': 'text/css' })); assert.equal(k.get('/a')?.body, A);
  k.add('/b', [], A, 0); assert.equal(k.get('/b'), undefined);
  k.add('/c', [], A, 0.000001); assert.equal(k.get('/c'), undefined);
  k.add('/big', [], Buffer.alloc(64 * 1024 * 1024), 60_000); assert.equal(k.get('/big'), undefined);
});

/** shop is a small application that counts what it is asked for. */
async function shop(cache: string, cuts = 0, refuse = false): Promise<{ asked: Map<string, number>; kinds: string[]; greeted: number; said: string[] }> {
  const asked = new Map<string, number>(); let greeted = 0;
  const files: Record<string, [string, string]> = {
    '/app.js': ['text/javascript', "document.querySelector('button').onclick=async(e)=>{const b=e.currentTarget;b.disabled=true;try{await fetch('/api/hi',{method:'POST'})}catch{document.querySelector('p').textContent='That did not work. Check your connection and try again.';b.disabled=false;return}b.disabled=false;document.querySelector('p').textContent='Hello to you.'}"],
    '/app.css': ['text/css', 'body{font:16px sans-serif}button{min-height:48px;min-width:96px}'],
  };
  const app: Server = createServer((q, r) => {
    const at = q.url ?? ''; asked.set(at, (asked.get(at) ?? 0) + 1);
    const file = files[at];
    // A browser says what a file is for, and the inspection's own request does not.
    if (file && refuse && q.headers['sec-fetch-dest'] === undefined) { r.writeHead(503); r.end(); return; }
    if (file && at === '/app.js' && cuts > 0) { cuts--; r.writeHead(200, { 'content-type': file[0], 'cache-control': cache, 'content-length': '9000' }); r.write(file[1].slice(0, 30)); setTimeout(() => r.destroy(), 50); return; }
    if (file) { r.writeHead(200, { 'content-type': file[0], 'content-encoding': 'gzip', 'cache-control': cache }); r.end(gzipSync(file[1])); return; }
    if (at === '/api/hi') { greeted++; r.writeHead(200, { 'content-type': 'application/json' }); r.end('{}'); return; }
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end('<!doctype html><html lang="en"><head><title>Hello</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><link rel="stylesheet" href="/app.css"></head><body><h1>Hello</h1><button>Greet</button><p role="status"></p><script src="/app.js"></script></body></html>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 2, stepsPerUser: 2, maxWalks: 2, maxMs: 40_000 } });
    return { asked, greeted, said: r.missing.filter((m) => /could not be kept/.test(m)), kinds: r.findings.filter((f) => f.severity === 'defect').map((f) => f.kind) };
  } finally { app.closeAllConnections(); app.close(); }
}

test('a file that never changes is fetched for the first windows only, and works in all of them', { timeout: 120_000 }, async () => {
  const kept = await shop(FOREVER); const fresh = await shop('no-cache');
  const pages = (x: typeof kept) => x.asked.get('/') ?? 0;
  assert.ok(pages(kept) > 30, `${pages(kept)} pages`);
  for (const f of ['/app.js', '/app.css']) {
    // The first windows open side by side, and those without a network ask for themselves.
    assert.ok((kept.asked.get(f) ?? 0) < pages(kept) / 3, `${f}: ${kept.asked.get(f)} for ${pages(kept)} pages`);
    assert.ok((fresh.asked.get(f) ?? 0) > pages(fresh) * 0.8, `the control, ${f}: ${fresh.asked.get(f)} for ${pages(fresh)} pages`);
  }
  assert.deepEqual([kept.said, fresh.said], [[], []]);
  assert.deepEqual(kept.kinds, [], 'the script and the style work when they are given again');
  assert.deepEqual(kept.kinds, fresh.kinds); assert.ok(kept.greeted > 0);
});

test('files that could not be kept are named once, and nothing is blamed on the application', { timeout: 90_000 }, async () => {
  const x = await shop(FOREVER, 0, true);
  assert.equal(x.said.length, 1, x.said.join()); assert.match(x.said[0]!, /^2 files .*\/app\.(?:js|css), .*\/app\.(?:js|css)\. /); assert.deepEqual(x.kinds, []);
});

// The first windows of an inspection close as soon as they have their answer. What was
// asked for through them ended with them, or was never sent and waited out its ten seconds
// while nobody else might ask, and then every window fetched every file.
/** unkeptOf is what is said about scripts that every window gets and the inspection does not. */
async function unkeptOf(scripts: readonly string[], password?: string): Promise<string[]> {
  const app = createServer((q, r) => {
    const at = q.url ?? '';
    if (scripts.includes(at)) { const own = q.headers['sec-fetch-dest'] === undefined; r.writeHead(own ? 503 : 200, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); r.end('1'); return; }
    if (q.method === 'POST') { q.resume(); r.writeHead(303, { location: '/', 'set-cookie': 'in=1; Path=/' }); r.end(); return; }
    const form = password !== undefined && !q.headers.cookie?.includes('in=1');
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end(`<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body>${form ? '<h1>Sign in</h1><form method="post" action="/in"><label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button>Sign in</button></form>' : `<h1>Shop</h1><p>Welcome back.</p>${scripts.map((f) => `<script src="${f}"></script>`).join('')}`}</body></html>`);
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const personas = password === undefined ? [] : [{ name: 'owner', email: 'owner@example.test', password, login: 'password' as const }];
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas, doc: { seed: 's', maxMs: 40_000 } });
    return r.missing.filter((m) => m.includes('could not be kept'));
  } finally { app.closeAllConnections(); app.close(); }
}

test('two built files in one folder are two files, each by its own name and without its query', { timeout: 90_000 }, async () => {
  const said = await unkeptOf(['/static/js/main.8f3b2c1d.js?sig=first', '/static/js/vendor.1a2b3c4d.js?sig=second']);
  assert.equal(said.length, 1, said.join()); assert.match(said[0]!, /^2 files /);
  for (const name of ['/static/js/main.8f3b2c1d.js', '/static/js/vendor.1a2b3c4d.js']) assert.ok(said[0]!.includes(name), said[0]);
  assert.doesNotMatch(said[0]!, /\?|sig|first|second/);
});

// The word looks like no key and no number, so nothing but knowing it can hide it.
test('a password in the path of a file that could not be kept is not said', { timeout: 90_000 }, async () => {
  const said = await unkeptOf(['/files/blue-otter-coat/theme.js'], 'blue-otter-coat');
  assert.equal(said.length, 1, said.join()); assert.match(said[0]!, /^A file .*\/files\/[^ ]*(?:redacted|:token)/); assert.doesNotMatch(said[0]!, /otter/);
});

test('a file is kept although the window that asked for it has closed', { timeout: 60_000 }, async () => {
  let asked = 0; let ask = () => {}; const second = new Promise<void>((ok) => { ask = ok; }); let answer = () => {}; const closed = new Promise<void>((ok) => { answer = ok; });
  const app = createServer((q, r) => { void (async () => {
    if (q.url !== '/app.js') { r.writeHead(200, { 'content-type': 'text/html', 'set-cookie': 'who=ada' }); r.end('<!doctype html><title>none</title><script src="/app.js"></script>'); return; }
    if (++asked === 2) { ask(); await closed; }
    r.writeHead(q.headers.cookie === 'who=ada' ? 200 : 401, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); r.end("document.title='ran'");
  })(); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
  const browser = await chromium.launch(); const files = new Kept();
  try {
    const c = await browser.newContext(); const pw = await c.newPage(); let taken: Promise<void> | undefined;
    pw.on('requestfinished', (r) => { if (r.url().endsWith('.js')) { taken = files.take(r); taken.catch(() => undefined); } });
    await pw.goto(at); await second; await c.close(); answer(); await taken;
    assert.equal(files.get(`${at}app.js`)?.body.toString(), "document.title='ran'");
  } finally { answer(); await browser.close(); app.closeAllConnections(); app.close(); }
});

/** heard is who asked a server for what: the page, or the inspection for itself, and with
 *  which cookies. A browser says what a file is for, and the inspection does not. */
type Heard = [who: 'page' | 'own', url: string, cookie: string];
const hear = (to: Heard[], q: IncomingMessage): 'page' | 'own' => { const who = q.headers['sec-fetch-dest'] === undefined ? 'own' : 'page'; if (q.url !== '/favicon.ico') to.push([who, q.url ?? '', q.headers.cookie ?? '']); return who; };

// The inspection sends the cookie of the page by hand. It may go only where the browser
// sent it: not to a host the answer points to, and not to another host the page uses.
test('the cookie of a login goes to no host the browser did not send it to', { timeout: 60_000 }, async () => {
  const first: Heard[] = []; const second: Heard[] = []; const js = { 'content-type': 'text/javascript', 'cache-control': FOREVER };
  const other = createServer((q, r) => { hear(second, q); r.writeHead(200, js); r.end('1'); });
  await new Promise<void>((ok) => other.listen(0, '127.0.0.1', ok)); const away = `http://localhost:${(other.address() as { port: number }).port}`;
  const app = createServer((q, r) => {
    const who = hear(first, q);
    if (q.url !== '/app.js') { r.writeHead(200, { 'content-type': 'text/html', 'set-cookie': 'who=ada' }); r.end(`<!doctype html><title>none</title><script src="/app.js"></script><script src="${away}/lib.js"></script>`); return; }
    if (who === 'own') { r.writeHead(302, { location: `${away}/pointed-to.js`, 'cache-control': FOREVER }); r.end(); return; }
    r.writeHead(200, js); r.end('1');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
  const browser = await chromium.launch(); const files = new Kept();
  try {
    const pw = await (await browser.newContext()).newPage(); const taken: Promise<void>[] = [];
    pw.on('requestfinished', (r) => { if (r.url().endsWith('.js')) taken.push(files.take(r)); });
    await pw.goto(at, { waitUntil: 'networkidle' }); assert.equal(taken.length, 2); await Promise.all(taken);
    assert.deepEqual(first, [['page', '/', ''], ['page', '/app.js', 'who=ada'], ['own', '/app.js', 'who=ada']]);
    assert.deepEqual(second, [['page', '/lib.js', ''], ['own', '/lib.js', '']]);
    assert.deepEqual([files.get(`${at}app.js`), files.get(`${away}/lib.js`)?.body.toString()], [undefined, '1']);
  } finally { await browser.close(); for (const s of [app, other]) { s.closeAllConnections(); s.close(); } }
});

// A cookie that comes back with such an answer belongs to nobody. A window without a login
// is among them, because a cookie that was stored is added only where none is sent.
test('a cookie set by the answer to the inspection reaches no window and no other login', { timeout: 60_000 }, async () => {
  const heard: Heard[] = [];
  const app = createServer((q, r) => {
    const who = hear(heard, q);
    if (q.url !== '/app.js') { r.writeHead(200, { 'content-type': 'text/html' }); r.end('<!doctype html><title>none</title><script src="/app.js"></script>'); return; }
    r.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': FOREVER, ...(who === 'own' ? { 'set-cookie': 'who=eve; Path=/' } : {}) }); r.end('1');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
  const browser = await chromium.launch(); const files = new Kept();
  try {
    for (const login of ['who=ada', '', 'who=bob']) {
      // With a route, as every window of an inspection has one, the browser leaves its own cache alone.
      const c = await browser.newContext(); await c.route('**/*', (route) => route.fallback()); if (login) await c.addCookies([{ name: 'who', value: login.slice(4), url: at }]);
      for (const visit of ['first', 'second']) {
        heard.length = 0; const pw = await c.newPage(); const taken: Promise<void>[] = [];
        pw.on('requestfinished', (r) => { if (r.url().endsWith('.js')) taken.push(files.take(r)); });
        await pw.goto(at, { waitUntil: 'networkidle' }); await Promise.all(taken); await pw.close();
        assert.deepEqual(heard, [['page', '/', login], ['page', '/app.js', login], ['own', '/app.js', login]], `the ${visit} visit with ${login || 'no login'}`);
      }
      await c.close();
    }
    assert.equal(files.get(`${at}app.js`), undefined, 'an answer with a cookie is for one person');
  } finally { await browser.close(); app.closeAllConnections(); app.close(); }
});

// One request that hangs left nothing kept for a whole inspection, because nobody else asks
// for a file while somebody does. The three ways to hang are the answer that never begins,
// the one that never ends, and a line that comes too late. A line that does not let itself
// be shut is part of all three.
for (const [how, answer] of [
  ['is never answered', () => undefined],
  ['is answered and never ends', (r: ServerResponse) => { r.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': FOREVER, 'content-length': '900' }); r.write('1'); }],
  ['drips on for ever', (r: ServerResponse) => { r.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); const t = setInterval(() => r.write('1'), 100); r.on('close', () => clearInterval(t)); }],
  ['gets its line only when its time is up', undefined],
] as const) {
  test(`the next windows are given a file although the first request for it ${how}`, { timeout: 60_000 }, async () => {
    let own = 0; let pages = 0; let lines = 0; let asked = 0;
    const app = createServer((q, r) => {
      if (q.url !== '/app.js') { r.writeHead(200, { 'content-type': 'text/html' }); r.end('<!doctype html><title>none</title><script src="/app.js"></script>'); return; }
      if (q.headers['sec-fetch-dest'] !== undefined) pages++; else if (++own === 1 && answer) { answer(r); return; }
      r.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); r.end("document.title='ran'");
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
    const browser = await chromium.launch(); const never = () => new Promise<never>(() => undefined);
    const files = new Kept({}, async (h) => { asked ||= Date.now(); if (++lines === 1 && !answer) await new Promise((ok) => setTimeout(ok, 4_000)); const l = await request.newContext(h); return { get: l.get.bind(l), dispose: async () => { void l.dispose(); return never(); } }; });
    const visit = async () => {
      const c = await browser.newContext(); const pw = await c.newPage(); let taken: Promise<void> | undefined; let ended: Promise<number> | undefined;
      await c.route('**/*', async (route) => { if (!await files.give(route)) await route.fallback(); });
      pw.on('requestfinished', (r) => { if (r.url().endsWith('.js')) { taken = files.take(r); taken.catch(() => undefined); ended = taken.then(Date.now, Date.now); } });
      await pw.goto(at); while (!taken) await pw.waitForTimeout(20); const title = await pw.title(); return { title, taken: taken.catch(() => undefined), ended: ended!, close: () => c.close() };
    };
    try {
      const began = Date.now(); const first = await visit(); const beside = await visit();
      assert.equal(beside.title, 'ran', 'a window that comes meanwhile has the file from the application'); await beside.taken;
      // From its first word to its end, and not the time that the windows took to open.
      const held = await first.ended - asked; assert.ok(asked > 0 && held > 2_000 && held < 6_000, `the first try held everybody up for ${held} ms`);
      await (await visit()).taken; assert.equal(pages, 3, 'the control: nothing was kept so far');
      assert.equal((await visit()).title, 'ran'); assert.equal(pages, 3, 'and from here on it is given');
      if (!answer) { await new Promise((ok) => setTimeout(ok, Math.max(0, began + 4_500 - Date.now()))); assert.equal(own, 1, 'and nothing goes out on the line that came too late'); }
    } finally { await browser.close(); app.closeAllConnections(); app.close(); }
  });
}

test('an application that needs five seconds for a file gets them from the second try on', { timeout: 60_000 }, async () => {
  const app = createServer((_, r) => { setTimeout(() => { r.writeHead(200, { 'cache-control': FOREVER }); r.end('slow'); }, 5_000); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}/app.js`;
  const files = new Kept(); const page = { method: () => 'GET', url: () => url, resourceType: () => 'script', headers: () => ({}), headerValue: async () => null, response: async () => ({ status: () => 200, headersArray: async () => h({ 'cache-control': FOREVER }) }) } as unknown as Request;
  try {
    await assert.rejects(files.take(page), /within 3 seconds/); await files.take(page); assert.equal(files.get(url)?.body.toString(), 'slow');
  } finally { app.closeAllConnections(); app.close(); }
});

test('a file is named when it was fetched again after a try that failed, and not once it is kept', { timeout: 60_000 }, async () => {
  let own: 'refused' | 'answered' | 'held' = 'refused'; let held = () => {}; const asks = new Promise<void>((ok) => { held = ok; });
  const app = createServer((q, r) => {
    if (!q.url!.endsWith('.js')) { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>x</title><script src="${q.url === '/b' ? '/b.js' : '/a.js'}"></script>`); return; }
    if (q.headers['sec-fetch-dest'] === undefined && own === 'held') { held(); return; }
    r.writeHead(q.headers['sec-fetch-dest'] === undefined && own === 'refused' ? 503 : 200, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); r.end('1');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
  const browser = await chromium.launch(); const files = new Kept(); const c = await browser.newContext(); const pw = await c.newPage(); let taken: Promise<void> | undefined;
  pw.on('requestfinished', (r) => { if (r.url().endsWith('.js')) { taken = files.take(r); taken.catch(() => undefined); } });
  const visit = async (path: string) => { taken = undefined; await pw.goto(at + path); while (!taken) await pw.waitForTimeout(20); return taken; };
  try {
    await visit('/a'); assert.deepEqual(files.unkept(), [], 'one try that failed cost nobody anything');
    await visit('/a'); assert.deepEqual(files.unkept(), [`${at}/a.js`]);
    own = 'answered'; await visit('/a'); assert.deepEqual(files.unkept(), []); assert.ok(files.get(`${at}/a.js`));
    own = 'held'; const ended = visit('/b').then(() => 'taken', () => 'ended'); await asks; const began = Date.now(); files.close();
    assert.equal(await ended, 'ended'); assert.ok(Date.now() - began < 2_000, 'what was still asked for ends with the inspection');
    own = 'answered'; await visit('/b'); assert.equal(files.get(`${at}/b.js`), undefined, 'and nothing is asked for after it');
  } finally { await browser.close(); app.closeAllConnections(); app.close(); }
});

test('a file that was cut off is asked for again and never kept', { timeout: 90_000 }, async () => {
  const x = await shop(FOREVER, 6);
  assert.ok((x.asked.get('/app.js') ?? 0) > 6, `${x.asked.get('/app.js')}`); assert.ok(x.greeted > 0, 'the whole file arrived and ran');
});

test('a file that is made to fail fails, although it was kept, and a window without a network is not given one', { timeout: 60_000 }, async () => {
  let asked = 0;
  const app = createServer((q, r) => {
    if (q.url === '/app.js') { asked++; r.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': FOREVER }); r.end("document.title='ran'"); return; }
    r.writeHead(200, { 'content-type': 'text/html' }); if (q.url === '/empty') { r.end('<!doctype html><title>none</title>'); return; } r.end('<!doctype html><title>none</title><script src="/app.js"></script>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
  const browser = await chromium.launch(); const files = new Kept();
  const visit = async (lose: boolean) => {
    const c = await browser.newContext(); const pw = await c.newPage(); const kept: Promise<void>[] = [];
    await c.route('**/*', async (route) => { if (!await files.give(route)) await route.fallback(); });
    pw.on('requestfinished', (r) => { kept.push(files.take(r)); });
    if (lose) await pw.route('**/app.js', (route) => route.abort());
    await pw.goto(at); await Promise.all(kept); const title = await pw.title(); await c.close(); return title;
  };
  try {
    assert.equal(await visit(false), 'ran'); assert.equal(await visit(false), 'ran'); assert.equal(asked, 2, 'the control: once by the first window and once to keep it');
    assert.equal(await visit(true), 'none');
    const c = await browser.newContext(); const pw = await c.newPage(); const watch = await Watch.attach(c, pw);
    await c.route('**/*', async (route) => { if (!await files.give(route)) await route.fallback(); });
    const later = () => pw.evaluate(() => new Promise<string>((ok) => { const s = document.createElement('script'); s.src = '/app.js'; s.onload = () => ok('ran'); s.onerror = () => ok('failed'); document.head.append(s); }));
    await pw.goto(`${at}empty`); const broke = await fail({ pw, watch, close: () => c.close() }, 'offline');
    assert.equal(await later(), 'failed'); await broke.lift(); assert.equal(await later(), 'ran'); assert.equal(asked, 2, 'and with the network back it is given again'); await c.close();
  } finally { await browser.close(); app.close(); }
});

test('a kept file is the same bytes, in its own encoding and with the mark at its start', { timeout: 60_000 }, async () => {
  const marked = Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from("document.body.dataset.marked='ran'")]);
  const files: Record<string, [string, Buffer]> = {
    '/old.js': ['text/javascript; charset=iso-8859-1', Buffer.from("document.title='Grüße'", 'latin1')],
    '/marked.js': ['text/javascript', marked],
  };
  const asked: string[] = [];
  const app = createServer((q, r) => {
    const file = files[q.url ?? ''];
    if (file) { asked.push(q.url!); r.writeHead(200, { 'content-type': file[0], 'content-encoding': 'gzip', 'cache-control': FOREVER }); r.end(gzipSync(file[1])); return; }
    r.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    r.end(`<!doctype html><title>none</title><body><script src="/old.js"></script><script src="/marked.js" integrity="sha256-${createHash('sha256').update(marked).digest('base64')}"></script>`);
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  const browser = await chromium.launch(); const kept = new Kept();
  try {
    for (const window of ['first', 'later']) {
      const c = await browser.newContext(); const pw = await c.newPage(); const all: Promise<void>[] = [];
      await c.route('**/*', async (route) => { if (!await kept.give(route)) await route.fallback(); });
      pw.on('requestfinished', (r) => { all.push(kept.take(r)); });
      await pw.goto(`http://127.0.0.1:${(app.address() as { port: number }).port}/`); await Promise.all(all);
      assert.deepEqual([await pw.title(), await pw.evaluate(() => document.body.dataset['marked'])], ['Grüße', 'ran'], `the ${window} window`);
      await c.close();
    }
    assert.deepEqual(asked.sort(), ['/marked.js', '/marked.js', '/old.js', '/old.js'], 'the control: the later window was given both');
  } finally { await browser.close(); app.close(); }
});

test('data for everybody is given again until somebody changes something', { timeout: 60_000 }, async () => {
  let word = 'old'; const asked: string[] = [];
  const app = createServer((q, r) => {
    const at = q.url ?? '';
    if (q.method === 'POST') { word = 'new'; r.writeHead(204); r.end(); return; }
    if (at.startsWith('/data')) { asked.push(at); r.writeHead(200, { 'content-type': 'text/plain', 'cache-control': at === '/data-mine' ? 'private, max-age=300' : 'public, max-age=300' }); r.end(word); return; }
    r.writeHead(200, { 'content-type': 'text/html' }); r.end('<!doctype html><title>none</title>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
  const browser = await chromium.launch(); const kept = new Kept();
  const window = async <T>(act: (pw: Page) => Promise<T>): Promise<T> => {
    const c = await browser.newContext(); const pw = await c.newPage(); const all: Promise<void>[] = [];
    await c.route('**/*', async (route) => { if (!await kept.give(route)) await route.fallback(); });
    pw.on('request', (r) => { if (r.method() === 'POST') kept.changed(); });
    pw.on('requestfinished', (r) => { if (r.method() === 'POST') kept.changed(); all.push(kept.take(r)); });
    await pw.goto(at); const got = await act(pw); await pw.waitForTimeout(100); await Promise.all(all); await c.close(); return got;
  };
  const read = (path: string, init: RequestInit = {}) => (pw: Page) => pw.evaluate(async ([p, i]) => (await fetch(p, i)).text(), [path, init] as const);
  const times = (path: string) => asked.filter((x) => x === path).length;
  try {
    assert.equal(await window(read('/data')), 'old'); assert.equal(times('/data'), 2, 'once by the window and once to keep it');
    assert.equal(await window(read('/data')), 'old'); assert.equal(times('/data'), 2, 'given again');
    await window(async (pw) => { await read('/data')(pw); assert.equal(times('/data'), 2); await read('/data')(pw); }); assert.equal(times('/data'), 3, 'a page that asks once more has the answer of the application');
    await window(read('/data', { headers: { authorization: 'Bearer test' } })); assert.equal(times('/data'), 4, 'and so has one that asks as somebody');
    await window(read('/data-mine')); await window(read('/data-mine')); assert.equal(times('/data-mine'), 2, 'what is private is never kept');
    await window((pw) => pw.evaluate(() => fetch('/save', { method: 'POST' }).then(() => undefined)));
    assert.equal(await window(read('/data')), 'new', 'a change is seen by the next window');
  } finally { await browser.close(); app.close(); }
});

test('an answer that was on its way while something changed is not kept', async () => {
  let asked = () => {}; let answer = () => {}; const kept = new Kept(); const control = { 'cache-control': 'public, max-age=300' };
  const app = createServer((_, r) => { answer = () => { r.writeHead(200, control); r.end('old'); }; asked(); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const at = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
  const wanted = (type: string) => ({
    method: () => 'GET', url: () => `${at}/${type}`, resourceType: () => type, headers: () => ({}), headerValue: async () => null, response: async () => ({ status: () => 200, headersArray: async () => h(control) }),
  }) as unknown as Request;
  try {
    for (const [type, change, stays] of [['fetch', true, false], ['fetch', false, true], ['script', true, true]] as const) {
      const came = new Promise<void>((ok) => { asked = ok; });
      kept.changed(); const taken = kept.take(wanted(type)); await came;
      if (change) kept.changed();
      answer(); await taken; assert.equal(kept.get(`${at}/${type}`) !== undefined, stays, `${type}, ${change ? 'changed' : 'unchanged'}`);
    }
  } finally { app.close(); }
});

test('a page whose data may be kept is still seen to fail when the database stops', { timeout: 180_000 }, async () => {
  const seen = async (control: string) => {
    let down = false; let whileDown = 0;
    const app = createServer((q, r) => {
      const at = q.url ?? '';
      if (q.method === 'POST') { down = at === '/break'; r.end('ok'); return; }
      if (at === '/data') { if (down) whileDown++; r.writeHead(down ? 500 : 200, { 'content-type': 'text/plain', 'cache-control': down ? 'no-store' : control }); r.end(down ? '' : '3'); return; }
      r.writeHead(at === '/' ? 200 : 404, { 'content-type': 'text/html' });
      // It says how many orders there are when it never heard, which is the lie.
      r.end('<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><title>Orders</title></head><body style="font:16px sans-serif"><h1>Orders</h1><p id="o">Loading</p><script>fetch("/data").then(async (r) => { o.textContent = r.ok ? "You have " + await r.text() + " orders on the way to you this week." : ""; })</script></body></html>');
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
    try {
      const r = await inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxMs: 80_000, outage: { url, token: 't' } } });
      return { whileDown, down: r.findings.filter((f) => f.condition === 'database_down').map((f) => f.kind).sort(), unnoticed: r.missing.filter((m) => /No page noticed/.test(m)) };
    } finally { app.closeAllConnections(); app.close(); }
  };
  const [fresh, kept] = await Promise.all([seen('no-store'), seen('public, max-age=300')]);
  assert.ok(fresh.down.length > 0, `the control has to find it: ${JSON.stringify(fresh)}`);
  assert.deepEqual(kept.down, fresh.down); assert.deepEqual(kept.unnoticed, []); assert.ok(kept.whileDown > 0);
});
