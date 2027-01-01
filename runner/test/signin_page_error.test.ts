// A sign in page that answers with a server error is the application's failure.
//
// All the sign in knew was that no page had shown a form, and that is blocked,
// because a form nobody can find is usually a setting. So a change that broke the
// sign in page itself did not count against the change.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';

async function signInWhere(answers: (url: string, n: number) => number | string, signInPath?: string, headers: Record<string, string> = {}) {
  let n = 0;
  const app = createServer((q, r) => {
    const says = answers(q.url!, n++);
    if (typeof says === 'string') { r.writeHead(302, { location: says }); r.end(); return; }
    r.writeHead(says, { 'content-type': 'text/html', ...(says === 503 ? headers : {}) });
    r.end('<h1>Shop</h1>');
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-signin-page-'));
  try {
    const [result] = await run({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, attempts: 1, headless: true,
      personas: [{ name: 'member', email: 'member@example.test', password: 'x', login: 'password', ...(signInPath ? { signInPath } : {}) }],
      workflows: [{ name: 'orders', description: 'Read the orders', expect: ['"paid"'], startPath: '/orders' }],
    });
    return result!.outcome;
  } finally {
    app.closeAllConnections();
    app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a sign in page that answers 500 fails the workflow, though the front page is well', async () => {
  for (const [answers, path] of [
    // The page the workflow names leads there.
    [(url: string) => (url === '/orders' ? '/login' : url === '/login' ? 500 : 200), undefined],
    // The persona names it.
    [(url: string) => (url === '/members/enter' ? 500 : 200), '/members/enter'],
  ] as const) {
    const outcome = await signInWhere(answers, path);
    assert.equal(outcome.verdict, 'fail', outcome.detail);
    assert.match(outcome.detail, /\/(login|members\/enter) answered HTTP 500/);
  }
});

test('an address nobody named, or one that is well a moment later, is not the application\'s failure', async () => {
  // An app that is only signed in to with Google, and fails for the addresses we guess.
  const guessed = await signInWhere((url) => (/^\/(login|signin|sign-in|auth)/.test(url) ? 500 : 200));
  assert.equal(guessed.verdict, 'blocked', guessed.detail);
  const starting = await signInWhere((_, n) => (n === 0 ? 503 : 200));
  assert.equal(starting.verdict, 'blocked', starting.detail);
  assert.match(starting.detail, /No sign-in form was found/);
});

test('an application without a sign in form anywhere is still blocked', async () => {
  const outcome = await signInWhere((url) => (url === '/orders' ? 200 : 404));
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.match(outcome.detail, /No sign-in form was found/);
});

test('a sign in page that says when it will be back is not a failure, and one that does not is', async () => {
  const away = (url: string) => (url === '/enter' ? 503 : 200);
  const back = await signInWhere(away, '/enter', { 'retry-after': '40' });
  assert.equal(back.verdict, 'blocked', back.detail);
  const silent = await signInWhere(away, '/enter');
  assert.equal(silent.verdict, 'fail', silent.detail);
});
