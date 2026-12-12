// What a workflow reports about where it went. These pin the collector the
// runner builds each result from: typed values removed in both forms, dedupe in
// first seen order, both caps, fields absent when empty, and no state shared
// between two runs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  MAX_REQUESTS, MAX_VISITED, Observation, redactTyped,
} from '../src/observe.ts';
import { freshIdentity } from '../src/workflow.ts';

const identity = {
  email: 'a+ops@example.test',
  password: 'correct horse',
  name: 'Ada Ops',
  phone: '+15555550100',
};

test('redactTyped removes every typed value in raw and encoded form', () => {
  const url = 'https://app.test/search?q=Ada%20Ops&mail=a%2Bops%40example.test&raw=a+ops@example.test';
  const out = redactTyped(identity, url);
  assert.equal(out, 'https://app.test/search?q=[typed]&mail=[typed]&raw=[typed]');
  // Values not typed are left alone, so a path that names no typed value is kept.
  assert.equal(redactTyped(identity, '/orders/42'), '/orders/42');
});

test('redactTyped skips an empty value rather than replacing every empty string', () => {
  assert.equal(redactTyped({ a: '', b: 'secret' }, 'x/secret/y'), 'x/[typed]/y');
});

test('visit redacts and dedupes, keeping first seen order', () => {
  const o = new Observation(identity);
  o.visit('https://app.test/welcome/a+ops@example.test');
  o.visit('https://app.test/dashboard');
  o.visit('https://app.test/welcome/a+ops@example.test');
  o.visit('https://app.test/dashboard');
  assert.deepEqual(o.snapshot().visited, [
    'https://app.test/welcome/[typed]',
    'https://app.test/dashboard',
  ]);
});

test('an empty URL names no document and is not recorded', () => {
  const o = new Observation(identity);
  o.visit('');
  assert.equal(Object.hasOwn(o.snapshot(), 'visited'), false);
});

test('requests are deduped by method and path, and a typed value in a path is removed', () => {
  const o = new Observation(identity);
  o.request('GET', '/users/Ada%20Ops');
  o.request('GET', '/users/Ada%20Ops');
  o.request('POST', '/users/Ada%20Ops');
  o.request('GET', '/users/Ada%20Ops?x=1');
  assert.deepEqual(o.snapshot().requests, [
    { method: 'GET', path: '/users/[typed]' },
    { method: 'POST', path: '/users/[typed]' },
    // The query keeps its parameter name and loses its value.
    { method: 'GET', path: '/users/[typed]?x=' },
  ]);
});

test('reached feeds every session request through the same redaction and dedupe', () => {
  const o = new Observation(identity);
  o.reached([
    { method: 'GET', path: '/a' },
    { method: 'GET', path: '/a' },
    { method: 'GET', path: '/mail/a%2Bops%40example.test' },
  ]);
  assert.deepEqual(o.snapshot().requests, [
    { method: 'GET', path: '/a' },
    { method: 'GET', path: '/mail/[typed]' },
  ]);
});

test('visited is capped at 200 distinct URLs, keeping the first 200 seen', () => {
  assert.equal(MAX_VISITED, 200);
  const o = new Observation();
  for (let i = 0; i < 250; i++) o.visit(`https://app.test/page/${i}`);
  o.visit('https://app.test/page/0');
  const visited = o.snapshot().visited!;
  assert.equal(visited.length, 200);
  assert.equal(visited[0], 'https://app.test/page/0');
  assert.equal(visited[199], 'https://app.test/page/199');
});

test('requests are capped at 500 distinct method and path pairs', () => {
  assert.equal(MAX_REQUESTS, 500);
  const o = new Observation();
  for (let i = 0; i < 600; i++) o.request('GET', `/item/${i}`);
  const requests = o.snapshot().requests!;
  assert.equal(requests.length, 500);
  assert.deepEqual(requests[499], { method: 'GET', path: '/item/499' });
});

test('an observation with nothing recorded has no visited or requests key at all', () => {
  const snap = new Observation(identity).snapshot();
  assert.equal(Object.hasOwn(snap, 'visited'), false, 'visited key must be absent');
  assert.equal(Object.hasOwn(snap, 'requests'), false, 'requests key must be absent');
  assert.deepEqual(JSON.parse(JSON.stringify(snap)), {});
});

test('two observations share nothing', () => {
  const a = new Observation(identity);
  const b = new Observation(identity);
  a.visit('https://app.test/only-a');
  a.request('GET', '/only-a');
  assert.deepEqual(b.snapshot(), {});
  assert.deepEqual(a.snapshot().visited, ['https://app.test/only-a']);
});

test('merge carries the already redacted entries across attempts with dedupe and caps', () => {
  const first = new Observation(identity);
  first.visit('https://app.test/x/a+ops@example.test');
  first.request('GET', '/r');
  // A second attempt has its own identity, so its values are redacted with its own.
  const second = new Observation(freshIdentity('second-attempt'));
  second.visit('https://app.test/dashboard');
  second.request('GET', '/r');
  second.request('POST', '/r');

  const merged = new Observation();
  merged.merge(first);
  merged.merge(second);
  assert.deepEqual(merged.snapshot(), {
    visited: ['https://app.test/x/[typed]', 'https://app.test/dashboard'],
    requests: [
      { method: 'GET', path: '/r' },
      { method: 'POST', path: '/r' },
    ],
  });
  // The merged-from observation is unchanged by the merge.
  assert.deepEqual(first.snapshot().requests, [{ method: 'GET', path: '/r' }]);
});

test('merging an observation with nothing leaves the total without the keys', () => {
  const merged = new Observation();
  merged.merge(new Observation(identity));
  assert.equal(Object.hasOwn(merged.snapshot(), 'visited'), false);
  assert.equal(Object.hasOwn(merged.snapshot(), 'requests'), false);
});
