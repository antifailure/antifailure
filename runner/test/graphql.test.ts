// A GraphQL query is sent with POST, like a change. Only its document tells them apart,
// and a change is never sent a second time.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';
import { isGraphQLRead } from '../src/graphql.ts';

const URL_ = 'http://127.0.0.1/graphql';
const read = (query: unknown, more: object = {}) => isGraphQLRead('POST', URL_, 'application/json; charset=utf-8', JSON.stringify({ query, ...more }));

test('a body that holds queries and nothing else is a read', () => {
  for (const query of [
    '{ orders { id } }',
    'query Orders($f: Filter = {state: "open }"}, $n: [Int!]) @cached { orders(f: $f) { id } }',
    '# mutation { pay }\nquery { note(text: "mutation { pay }", long: """ a "quoted" } mutation """) }',
    'fragment F on Order { id } query { orders { ...F } }',
    'query A { a } query B { b }',
  ]) assert.equal(read(query), true, query);
  assert.equal(isGraphQLRead('POST', URL_, 'application/json', JSON.stringify([{ query: '{ a }' }, { query: 'query { b }' }])), true);
});

test('whatever is not clear is a change', () => {
  for (const query of [
    'mutation { pay }', 'query { a } mutation { pay }', 'mutation Pay { pay } query { a }', 'subscription { a }',
    '{ a } # {\nmutation { pay }', 'query { a(text: "\\"") } mutation { pay(text: "") }', 'query { a', '{ a } }', 'query refunds', '',
    'fragment F on Order { id }', '{ a(t: "open) }', undefined, 7, null,
  ]) assert.equal(read(query), false, String(query));
  const body = JSON.stringify({ query: '{ a }' });
  for (const [method, url, type, sent] of [
    ['PUT', URL_, 'application/json', body], ['POST', URL_ + '?query=mutation{pay}', 'application/json', body],
    ['POST', URL_, 'text/plain', body], ['POST', URL_, undefined, body], ['POST', URL_, 'application/json', null],
    ['POST', URL_, 'application/json', '{'], ['POST', URL_, 'application/json', '[]'], ['POST', URL_, 'application/json', 'null'],
    ['POST', URL_, 'application/json', JSON.stringify([{ query: '{ a }' }, { query: 'mutation { pay }' }])],
    ['POST', URL_, 'application/json', JSON.stringify({ extensions: { persistedQuery: { sha256Hash: 'ab' } } })],
  ] as const) assert.equal(isGraphQLRead(method, url, type, sent), false, `${method} ${url} ${type} ${sent}`);
});

test('a task whose page only asked through GraphQL is tried again, and one that changed something is not', { timeout: 120_000 }, async () => {
  for (const [documents, verdict, attempts] of [
    [['query { orders }'], 'flaky', 2],
    [['mutation { order }'], 'fail', 1],
    [['query { orders }', 'mutation { seen }'], 'fail', 1],
  ] as const) {
    let opened = 0;
    const app = createServer((q, r) => {
      if (q.method === 'POST') { q.resume(); r.writeHead(200, { 'content-type': 'application/json' }); r.end('{}'); return; }
      if (q.url === '/') opened++;
      r.writeHead(200, { 'content-type': 'text/html' });
      r.end(`<h1>Orders</h1><p id="o"></p><script>Promise.all(${JSON.stringify(documents)}.map(query=>fetch('/graphql',{method:'POST',
        headers:{'content-type':'application/json'},body:JSON.stringify({query})}))).then(()=>{o.textContent='${opened > 1 ? '3 orders' : 'Network error.'}'})</script>`);
    });
    app.listen(0, '127.0.0.1');
    await once(app, 'listening');
    const artifacts = mkdtempSync(join(tmpdir(), 'af-graphql-'));
    try {
      const [result] = await run({
        baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true,
        workflows: [{ name: 'orders', description: 'Read the orders', expect: ['"3 orders"'], startPath: '/' }],
      });
      assert.equal(result!.outcome.verdict, verdict, `${documents}: ${result!.outcome.detail}`);
      assert.equal(opened, attempts, String(documents));
    } finally {
      app.closeAllConnections();
      app.close();
      rmSync(artifacts, { recursive: true, force: true });
    }
  }
});
