// A page is measured when it has what it shows. An application that is asked too fast, or is
// slow, still draws "Loading" when the time to settle is over, and nothing is wrong with that.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { hasLoaded, STILL_LOADING, type Patience } from '../src/ui/conditions.ts';
import { equip, follow } from '../src/ui/control.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { emptyWindow, tabOf } from './fixtures/window.ts';

let browser: Browser; const servers: Server[] = [];
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser.close(); for (const s of servers) { s.closeAllConnections(); s.close(); } });

/** serve is a page whose rows come from one question. "refused" turns every window away for
 *  eight seconds, as an application does that is asked too fast. "never" does not answer,
 *  and "stream" is a page that has all it shows beside an answer that does not end. */
type How = 'refused' | 'never' | 'stream' | 'fast';
const serve = async (how: How): Promise<string> => {
  const opened: number[] = [];
  const server = createServer((q, r) => {
    const at = new URL(q.url!, 'http://x'); const n = Number(at.searchParams.get('window'));
    if (at.pathname === '/api/rules') {
      if (how === 'never' || how === 'stream') return;
      if (how === 'refused' && Date.now() - opened[n]! < 8_000) { r.writeHead(429, { 'retry-after': '2' }); r.end(); return; }
      r.writeHead(200, { 'content-type': 'application/json' }); r.end('["email","name"]'); return;
    }
    if (at.pathname !== '/') { r.writeHead(404); r.end(); return; }
    opened.push(Date.now()); r.writeHead(200, { 'content-type': 'text/html' });
    r.end(`<!doctype html><html lang="en"><head><title>Rules</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><style>body{font:16px/1.5 sans-serif;margin:16px;color:#111;background:#fff}td{display:block;width:90px;overflow:hidden;white-space:nowrap}</style></head><body><main><h1>Rules</h1><div id="o">${how === 'stream' ? '<p>All of it.</p>' : '<p role="status">Loading</p>'}</div></main><script>fetch('/api/rules?window=${opened.length - 1}').then((r)=>r.json()).then((all)=>{o.innerHTML='<table>'+all.map((n)=>'<tr><td>'+n+'</td></tr>').join('')+'</table>'})</script></body></html>`);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok)); servers.push(server);
  return `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
};
const on = async <T>(url: string, act: (pw: import('playwright').Page) => Promise<T>): Promise<T> => {
  const c = await emptyWindow(browser, { viewport: { width: 390, height: 844 } }); await equip(c);
  const pw = await tabOf(c); follow(pw);
  try { await pw.goto(`${url}/`); return await act(pw); } finally { await c.close(); }
};
const fresh = (): Patience => ({ endless: new Set(), until: new Map() });

test('a page that never loads is waited for once and not once for each check, and a stream is no loading', { timeout: 60_000 }, async () => {
  const [never, stream] = await Promise.all([serve('never'), serve('stream')]);
  const timed = async (pw: import('playwright').Page, p: Patience, ms: number) => { const from = Date.now(); return [await hasLoaded(pw, '/', p, ms), Date.now() - from] as const; };
  const p = fresh(); const s = fresh();
  const first = await on(never, (pw) => timed(pw, p, 6_000)); const later = await on(never, (pw) => timed(pw, p, 6_000));
  assert.deepEqual([first[0], later[0], p.endless.size], [false, false, 0], 'its question is not taken for a stream');
  assert.ok(first[1] >= 6_000 && later[1] < 4_000, `${first[1]} ms, then ${later[1]} ms`);
  const [open, again] = await on(stream, async (pw) => [await timed(pw, s, 6_000), await timed(pw, s, 6_000)]);
  assert.deepEqual([open![0], again![0], s.endless.size], [true, true, 1]); assert.ok(again![1] < 4_000, `${again![1]} ms`);
});

test('rows that come after the application refused the question are measured, and a page that never has them is named', { timeout: 300_000 }, async () => {
  const inspected = async (how: How) => inspectUI({ baseURL: await serve(how), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 1, maxMs: 200_000, conditions: ['text_long', 'text_large'] } });
  const [fast, late, never] = await Promise.all([inspected('fast'), inspected('refused'), inspected('never')]);
  const cells = (r: typeof late) => r.findings.filter((f) => f.kind === 'text_breaks_when_longer').map((f) => f.control).sort();
  assert.equal(cells(fast).length, 2, fast.missing.join('\n'));
  assert.deepEqual(cells(late), cells(fast), late.missing.join('\n'));
  const named = (r: typeof late) => r.missing.filter((m) => m.startsWith(STILL_LOADING)).map((m) => m.slice(STILL_LOADING.length)).sort();
  assert.deepEqual([named(late), named(never)], [[], ['/ in the dark.', '/ with larger text.', '/ with longer text.']]);
  assert.ok(!never.inspected!.includes('/'), 'and nothing on that page is called fixed');
});
