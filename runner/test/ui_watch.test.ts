import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { Watch } from '../src/ui/watch.ts';

let browser: Browser; let server: Server; let base = '';
const ASKS: Record<string, string> = {
  '/steady': `setInterval(()=>fetch('/api/feed?t='+Date.now()),150)`,
  '/loop': `const go=()=>fetch('/api/feed').then(go);go()`,
  '/every-second': `setInterval(()=>fetch('/api/feed'),1000)`,
  '/a-burst': `for(let i=0;i<8;i++)fetch('/api/row/'+i%2)`,
  '/late': `setTimeout(()=>{throw new Error('later on')},300)`,
};
before(async () => {
  server = createServer((q, r) => { const path = new URL(q.url!, 'http://x').pathname; r.writeHead(200, { 'content-type': path.startsWith('/api') ? 'application/json' : 'text/html' }); r.end(path.startsWith('/api') ? '[]' : `<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Activity</p><script>${ASKS[path] ?? ''}</script>`); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  browser = await chromium.launch();
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });

async function heard(path: string): Promise<{ first: string[]; all: string[]; ms: number }> {
  const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
  try {
    await pw.goto(base + path); await pw.waitForTimeout(600);
    const first = (await w.take()).observations.map((o) => o.kind);
    const t = Date.now(); await w.listen(); const ms = Date.now() - t;
    return { first, all: [...first, ...(await w.take()).observations.map((o) => o.kind)], ms };
  } finally { await c.close(); }
}

// Asked at once, a steady poll has not yet asked often enough to be told from a
// page that is loading. The first reading has to be empty for this to mean much.
test('a steady poll is counted although it takes a while to show', async () => {
  const r = await heard('/steady');
  assert.deepEqual(r.first, []);
  assert.deepEqual(r.all, ['request_storm']);
});
test('a request that starts the next one', async () => assert.deepEqual((await heard('/loop')).all, ['request_storm']));
test('a poll every second, and a burst that ends, are neither', async () => {
  const [poll, burst] = await Promise.all([heard('/every-second'), heard('/a-burst')]);
  assert.deepEqual([poll.all, burst.all], [[], []]);
  assert.ok(burst.ms < 2_500, `a burst that has ended was waited on for ${burst.ms}ms`);
});
test('a page that asks nothing costs no time', async () => assert.ok((await heard('/quiet')).ms < 150));

// A browser drops what it is loading when the network of its own machine
// changes, which a container that starts next door is enough for. On a harmless
// change that was one finding, for one visitor of twelve, and it stopped a merge.
test('a file this machine lost is not a finding, nor is what the page did without it, and a file the server cut off is', { timeout: 60_000 }, async () => {
  const visit = async (how: 'connectionreset' | 'internetdisconnected') => {
    const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
    let lose = true;
    const kinds = async () => { const r = await w.take(); return { kinds: r.observations.map((o) => o.kind).sort(), missing: r.missing }; };
    try {
      await c.route('**/shop', (r) => r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Shop</p><script src="/app.js"></script><script>fetch("/api/broken");start()</script>' }));
      await c.route('**/api/broken', (r) => r.fulfill({ status: 500, body: '' }));
      await c.route('**/app.js', (r) => (lose ? r.abort(how) : r.fulfill({ contentType: 'text/javascript', body: '' })));
      await pw.goto(`${base}/shop`); await pw.waitForTimeout(300); const first = await kinds();
      await pw.evaluate(() => { setTimeout(() => { throw new Error('still without its file'); }, 0); }); await pw.waitForTimeout(200); const still = await kinds();
      lose = false; await pw.goto(`${base}/shop`); await pw.waitForTimeout(300);
      return { first, still, next: await kinds() };
    } finally { await c.close(); }
  };
  const machine = await visit('internetdisconnected');
  assert.deepEqual(machine.first.kinds, ['server_error'], 'the server answered 500 all the same');
  assert.deepEqual(machine.first.missing, ['The network of this machine changed while a page was loading, so what broke on that visit was not judged: /shop lost its script /app.js.']);
  assert.deepEqual(machine.still, { kinds: [], missing: [] }, 'said once, and the page is still without its file');
  assert.deepEqual(machine.next, { kinds: ['uncaught_error'], missing: [] }, 'the next load has its file and is judged');
  assert.deepEqual((await visit('connectionreset')).first.kinds, ['script_failed', 'server_error', 'uncaught_error']);
});

test('one page asking, then another, is not one page asking too much', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
  try {
    await c.route('**/*', (r) => (r.request().url().includes('/api') ? r.fulfill({ contentType: 'application/json', body: '[]' }) : r.fulfill({ contentType: 'text/html', body: "<!doctype html><title>x</title><link rel=\"icon\" href=\"data:,\"><script>for(let i=0;i<10;i++)fetch('/api/feed?'+i)</script>" })));
    for (const at of ['/a', '/b']) { await pw.goto(base + at); await pw.waitForTimeout(200); }
    assert.deepEqual((await w.take()).observations, []);
  } finally { await c.close(); }
});

// The requests of the page before are still being heard of when the next one is
// there. What tells them apart is the address each request itself names as the
// one that asked, so here a page says of its requests that the one before made them.
test('a storm is laid at the page that made it, and not at the next one', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
  try {
    await c.route('**/*', (r) => (r.request().url().includes('/api') ? r.fulfill({ contentType: 'application/json', body: '[]' }) : r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Page</p>' })));
    await pw.goto(`${base}/before`); await pw.goto(`${base}/next`);
    await pw.evaluate(() => { for (let i = 0; i < 30; i++) void fetch(`/api/feed?${i}`, { referrer: '/before', referrerPolicy: 'unsafe-url' }); });
    await pw.waitForTimeout(500);
    assert.deepEqual((await w.take()).observations.map((o) => [o.kind, new URL(o.url).pathname]), [['request_storm', '/before']]);
  } finally { await c.close(); }
});
