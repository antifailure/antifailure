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
