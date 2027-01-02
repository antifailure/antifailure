// An exploration that crashes the application. An exploration never fails a build, so
// this is not a failure. It is not a pass either: the browser's own error page was read
// as a page of the application, with a finding that it offers no way onward, and the
// crash was in no word of the report.
//
// A real program that really ends, and a real browser without a window.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { explore } from '../src/explore.ts';

const APP = `
require('node:http').createServer((q, r) => {
  if (q.url === '/crash') process.exit(1);
  if (q.url === '/reset') { q.socket.resetAndDestroy(); return; }
  r.writeHead(200, { 'content-type': 'text/html' });
  r.end({
    '/shop': '<h1>Shop</h1><button></button><a href="/crash">Checkout</a>',
    '/call': '<h1>Shop</h1><button onclick="fetch(\\'/crash\\').catch(() => {})">Checkout</button>',
    '/still': '<h1>Shop</h1><button>Checkout</button>',
  }[q.url] ?? '');
}).listen(0, '127.0.0.1', function () { console.log(this.address().port); });`;

async function wander(startPath: string) {
  const app = spawn(process.execPath, ['-e', APP], { stdio: ['ignore', 'pipe', 'inherit'] });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-explore-gone-'));
  try {
    const [port] = await once(app.stdout, 'data') as [Buffer];
    const [found] = await explore({
      baseURL: `http://127.0.0.1:${Number(String(port))}`, artifacts, personas: [], headless: true,
      goals: [{ name: 'checkout', goal: 'Checkout an order', seed: 's1', startPath, maxSteps: 4 }],
    });
    return found!;
  } finally {
    app.kill('SIGKILL');
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a press that crashes the application is said, and is not a pass', async () => {
  const x = await wander('/shop');
  assert.equal(x.outcome.verdict, 'blocked', x.outcome.detail);
  assert.match(x.outcome.detail, /The application (stopped answering|gave no answer).*\/crash/);
  // What it had seen before is kept, and the browser's error page is not a finding.
  assert.deepEqual(x.findings.map((f) => f.kind), ['unnamed_control']);
  assert.ok(x.steps.some((s) => /Pressing "Checkout"/.test(s)), x.steps.join(' | '));
});

test('a start page that crashes the application says so, in words and not in the browser\'s log', async () => {
  const x = await wander('/crash');
  assert.equal(x.outcome.verdict, 'blocked');
  assert.match(x.outcome.detail, /^The application gave no answer for \/crash/);
});

test('a reset on the first page names the page without claiming the application crashed or recovered', async () => {
  const x = await wander('/reset');
  assert.equal(x.outcome.verdict, 'blocked');
  assert.equal(x.outcome.detail, 'The application gave no answer for /reset (ERR_CONNECTION_RESET). The connection was reset before the page opened.');
});

test('a call that crashes the application behind a page that stays is not a pass', async () => {
  const x = await wander('/call');
  assert.equal(x.outcome.verdict, 'blocked', x.outcome.detail);
  assert.match(x.outcome.detail, /stopped answering/);
});

test('an application that is still there is explored as before', async () => {
  const x = await wander('/still');
  assert.equal(x.outcome.verdict, 'pass', x.outcome.detail);
  assert.ok(x.findings.some((f) => f.kind === 'no_effect'));
});
