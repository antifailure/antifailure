// A page on the way that the server failed on is named in the result.
//
// It does not decide the workflow: it may have been written to meet that very page. The
// page it ends on does.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';

async function open(startPath: string, more: Partial<Job> = {}) {
  let warm = false;
  const elsewhere = createServer((q, r) => {
    r.writeHead(q.url === '/orders' ? 200 : 503, { 'content-type': 'text/html' });
    r.end(q.url === '/orders' ? 'paid' : '<a href="/orders">Orders</a>');
  });
  elsewhere.listen(0, '127.0.0.1'); await once(elsewhere, 'listening');
  const other = `http://localhost:${(elsewhere.address() as AddressInfo).port}/`;
  const app = createServer((q, r) => {
    const page = (status: number, body: string) => { r.writeHead(status, { 'content-type': 'text/html' }); r.end(body); };
    if (q.url === '/one-link') return page(500, '<a aria-disabled="true" href="/last">Orders</a><a style="visibility:hidden" href="/last">Orders</a><a href="/orders">Orders</a>');
    if (q.url === '/reports') return page(500, '<h1>Oops</h1><a href="/orders">Orders</a>');
    if (q.url === '/submit') return page(503, '<form action="/orders"><button>Orders</button></form>');
    if (q.url === '/ambiguous') return page(500, '<button>Orders</button><a href="/orders">Orders</a>');
    if (q.url === '/outside') { r.writeHead(302, { location: other }); r.end(); return; }
    if (q.url === '/input') return page(500, '<input type="button" value="Orders"><a href="/orders">Orders</a>');
    if (q.url === '/continue') return page(500, '<button>Continue</button><a href="/orders">Orders</a>');
    if (q.url === '/wizard') return page(200, '<a href="/next">Continue</a>');
    if (q.url === '/next') return page(500, '<a href="/orders" role="button">Continue</a>');
    if (q.url === '/last') return page(500, '<h1>Orders</h1><p>paid</p>');
    if (q.url === '/to-last') return page(200, '<h1>Shop</h1><a href="/last">Orders</a>');
    // A picture, a call that fails and one that is broken off, and a page of somebody else's.
    if (q.url === '/around') return page(200, `<h1>Orders</h1><p>paid</p><img src="/reports"><iframe src="${other}"></iframe><script>fetch('/reports');const c=new AbortController();fetch('/slow',{signal:c.signal}).catch(()=>{});setTimeout(()=>c.abort(),50)</script>`);
    if (q.url === '/slow') return undefined;
    if (q.url === '/wall') return page(401, '<h1>Sign in first</h1><a href="/orders">Orders</a>');
    if (q.url === '/cold') { const status = warm ? 200 : 503; warm = true; return page(status, '<h1>Orders</h1><a href="/orders">Orders</a>'); }
    return page(200, '<h1>Orders</h1><p>paid</p>');
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-way-'));
  try {
    const [result] = await run({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true,
      workflows: [{ name: 'report', description: 'Read the report of Orders', expect: ['"paid"'], startPath }], ...more,
    });
    return result!;
  } finally {
    app.closeAllConnections();
    app.close();
    elsewhere.closeAllConnections(); elsewhere.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a page on the way that answered 500 is named and decides nothing', async () => {
  const { outcome, steps, serverErrors } = await open('/reports');
  assert.ok(steps.some((s) => s.startsWith('Press Orders')), `it has to reach the healthy page: ${steps.join(' | ')}`);
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.match(outcome.detail, /On the way, \/reports answered HTTP 500/);
  assert.deepEqual(serverErrors, [{ page: '/reports', status: 500 }], 'the engine warns about it');
});

test('the page the workflow ends on still fails it, whatever it shows', async () => {
  for (const path of ['/last', '/to-last']) {
    const { outcome } = await open(path);
    assert.equal(outcome.verdict, 'fail', `${path}: ${outcome.detail}`);
    assert.equal(outcome.cause, 'application-error');
  }
});

test('a server that answers 503 once while it starts does not count against the change', async () => {
  const { outcome } = await open('/cold');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('what fails beside the page is not a page on the way', async () => {
  const { outcome, serverErrors } = await open('/around');
  assert.equal(serverErrors, undefined);
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.doesNotMatch(outcome.detail, /On the way/);
});

test('a page that asks for a sign in first is no error of the server', async () => {
  const { outcome } = await open('/wall');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('a server error never triggers a form submission or an ambiguous press', async () => {
  for (const path of ['/submit', '/ambiguous', '/input']) {
    const { outcome, steps } = await open(path);
    assert.equal(outcome.cause, 'application-error');
    assert.equal(steps.some((s) => s.startsWith('Press Orders')), false);
  }
});

test('a named link on an error page takes precedence over a generic button', async () => {
  const { outcome, serverErrors } = await open('/continue');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.deepEqual(serverErrors, [{ page: '/continue', status: 500 }]);
});

test('a redirect outside the app cannot recover a task on a third-party error page', async () => {
  const { outcome, steps } = await open('/outside');
  assert.equal(outcome.cause, 'application-error', outcome.detail);
  assert.equal(steps.some((s) => s.startsWith('Press Orders')), false);
});

test('a second Continue on a different page can be a link styled as a button', async () => {
  const { outcome, serverErrors } = await open('/wizard', {
    workflows: [{ name: 'wizard', description: 'Click Continue.', expect: ['"paid"'], startPath: '/wizard' }],
  });
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.deepEqual(serverErrors, [{ page: '/next', status: 500 }]);
});

test('mentioning a forbidden link does not authorize recovery through it', async () => {
  const { outcome, steps } = await open('/reports', {
    workflows: [{ name: 'orders', description: 'Do not open Orders. Click Continue.', expect: ['"paid"'], startPath: '/reports' }],
  });
  assert.equal(outcome.cause, 'application-error', outcome.detail);
  assert.equal(steps.some((s) => s.startsWith('Press Orders')), false);
});

test('hidden and disabled copies do not cancel the only usable recovery link', async () => {
  const { outcome } = await open('/one-link');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});
