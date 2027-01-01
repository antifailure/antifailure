// An exploration that comes to a page the server failed to make. It never fails a build,
// and it was called a pass, with no word of the error, whenever the page itself did not
// say so. A real server and a real browser without a window.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { explore } from '../src/explore.ts';

const PAGES: Record<string, readonly [number, string]> = {
  '/broken': [500, '<h1>Your orders</h1><p>Forty orders.</p>'],
  '/shop': [200, '<h1>Shop</h1><a href="/broken?from=shop">Orders</a><a href="/help">Help</a>'],
  '/last': [200, '<h1>Shop</h1><a href="/broken">Orders</a>'],
  '/twice': [200, '<h1>Shop</h1><a href="/broken?n=1">Orders</a><a href="/broken?n=2">Bills</a>'],
  '/help': [200, '<h1>Help</h1><p>Error 500 means that the server failed.</p><a href="/gone">Old page</a>'],
  '/drawn': [500, '<div id="a"><h1>Something is off</h1><a href="/home">Home</a></div><script>document.querySelector("a").onclick=(e)=>{e.preventDefault();history.pushState({},"","/home");a.innerHTML="<h1>Home</h1><p>All well</p>"}</script>'],
  '/away': [503, '<h1>Back soon</h1>'],
  '/gone': [404, '<h1>Not found</h1><a href="/help">Help</a>'],
};

/** once are the addresses that answer 503 the first time they are asked for. */
async function wander(startPath: string, maxSteps = 8, once: readonly string[] = []) {
  const asked = new Set<string>();
  const app = createServer((q, r) => { const path = q.url!.split('?')[0]!; const first = !asked.has(path); asked.add(path); const [status, body] = first && once.includes(path) ? [503, '<h1>Starting</h1>'] as const : PAGES[path] ?? [404, '']; r.writeHead(status, { 'content-type': 'text/html' }); r.end(body); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  const artifacts = mkdtempSync(join(tmpdir(), 'af-explore-500-'));
  try {
    const [found] = await explore({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true,
      goals: [{ name: 'orders', goal: 'Print an invoice', seed: 's1', startPath, maxSteps }],
    });
    return { verdict: found!.outcome.verdict, detail: found!.outcome.detail, errors: found!.findings.filter((f) => f.kind === 'server_error').map((f) => [f.url.split('?')[0], f.control]), kinds: found!.findings.map((f) => f.kind), missing: found!.missing.join(' ') };
  } finally {
    app.closeAllConnections(); app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a start page the server failed to make is said, and is not a pass', async () => {
  const x = await wander('/broken');
  assert.deepEqual([x.verdict, x.errors], ['blocked', [['/broken', undefined]]], x.detail);
  assert.match(x.detail, /\/broken \(HTTP 500\)/);
  assert.ok(!x.kinds.includes('dead_end'), 'the same page is not reported a second time as a dead end');
});

test('a link to one is said with its name, also when it is the last step', async () => {
  for (const [path, steps] of [['/shop', 8], ['/last', 1]] as const) {
    const x = await wander(path, steps);
    assert.deepEqual([x.verdict, x.errors], ['blocked', [['/broken', 'Orders']]], `${path}: ${x.detail}`);
  }
});

test('the same page reached twice is one finding', async () => {
  assert.equal((await wander('/twice')).errors.length, 1);
});

test('a page about errors, and one that is not found, are explored as before', async () => {
  const x = await wander('/help');
  assert.deepEqual([x.verdict, x.errors], ['pass', []], x.detail);
});

test('a server that is only starting is opened once more, and one that stays away is said', async () => {
  for (const [path, once] of [['/help', ['/help']], ['/help', ['/gone']]] as const) {
    const x = await wander(path, 8, once);
    assert.deepEqual([x.verdict, x.errors], ['pass', []], x.detail);
    assert.match(x.missing, new RegExp(`${once[0]} was answered with HTTP 503 at first`));
  }
  const away = await wander('/away');
  assert.deepEqual([away.verdict, away.errors], ['blocked', [['/away', undefined]]], away.detail);
});

test('a page that is drawn without asking the server does not take over the error of the one before', async () => {
  const x = await wander('/drawn');
  assert.deepEqual([x.verdict, x.errors], ['blocked', [['/drawn', undefined]]], x.detail);
  assert.doesNotMatch(x.detail, /\/home/);
});
