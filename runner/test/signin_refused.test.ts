// A sign in the application refused is not a sign in.
//
// "Don't have an account?" stands on most sign in pages, and the word account was
// taken for a signed in page before the refusal beside it was looked at. The workflow
// then went on as nobody, and passed wherever a page needs nobody in particular.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';

const FORM = '<form method="post" action="/login"><label>Email <input name="email"></label>'
  + '<label>Password <input type="password" name="password"></label><button>Sign in</button></form>'
  + '<p>Don\'t have an account? Create one.</p>';

async function signInTo(afterwards: string, status = 200) {
  const app = createServer((q, r) => {
    q.resume().on('end', () => {
      r.writeHead(q.method === 'POST' ? status : 200, { 'content-type': 'text/html' });
      r.end(q.url === '/orders' ? '<h1>Orders</h1><p>paid</p>' : q.method === 'POST' ? afterwards : FORM);
    });
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-refused-'));
  try {
    const [result] = await run({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, attempts: 1, headless: true,
      personas: [{ name: 'member', email: 'member@example.test', password: 'x', login: 'password', signInPath: '/login' }],
      workflows: [{ name: 'orders', description: 'Read the orders', expect: ['"paid"'], startPath: '/orders' }],
    });
    return result!.outcome;
  } finally {
    app.closeAllConnections();
    app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a refused password fails the workflow, whatever else the sign in page says', async () => {
  const outcome = await signInTo(`${FORM}<p>Invalid email or password.</p>`, 401);
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.match(outcome.detail, /member was refused by the application/);
});

test('a signed in page that offers to try something again is signed in', async () => {
  const outcome = await signInTo('<h1>Dashboard</h1><p>The import stopped.</p><button>Try again</button>');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});
