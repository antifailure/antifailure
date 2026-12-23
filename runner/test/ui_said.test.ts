import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { hostHashes, safeWords } from '../src/ui/said.ts';

// Nothing of what is quoted here may come out: not a name, a place, a password
// or a piece of one. Every expected answer is the whole of what is said.
test('what went wrong is told in words from a list, whatever the error quotes', () => {
  for (const [body, want] of [
    ['{"message":"null value in column \\"town\\" of relation \\"people\\" violates not-null constraint","detail":"Failing row contains (7, Ada Lovelace, ada@acme.test, null).","code":"23502"}', 'SQLSTATE 23502, a required value was missing'],
    ['new row for relation "people" violates check constraint "age_ok" DETAIL: Failing row contains (7, Ada Lovelace, 12 Mill Road). (SQLSTATE 23514)', 'SQLSTATE 23514, a check in the database refused it'],
    ["No customer called 'Flannery O'Connor' in Leeds", undefined],
    ['invalid input syntax for type uuid: "Ada Lovelace of 12 Mill Road', 'a value of the wrong type'],
    ['connect ECONNREFUSED postgres://ada:hunter2@db.acme.test:5432/people', 'ECONNREFUSED'],
    ['Could not send to ada@acme.test', undefined],
    ['TypeError: Ada Lovelace lives at 12 Mill Road', 'TypeError'],
    ['Ada Lovelace lives at 12 Mill Road, postal code 23502', undefined],
    ['{"error":{"json":{"message":"GitHub did not answer.","code":-32603,"data":{"code":"BAD_GATEWAY"}}}}', 'GitHub, BAD_GATEWAY, did not answer'],
    ['fetch failed: api.github.com timed out', 'api.github.com, timed out'],
    ['<!doctype html><h1>TypeError</h1>', undefined], ['', undefined],
  ] as const) assert.equal(safeWords(body, ['api.github.com', 'acme.example']), want, body);
});

test('a host is named only when it was known beforehand, and only as itself', () => {
  assert.equal(safeWords('ada.example did not answer'), 'did not answer');
  assert.equal(safeWords('ada@api.github.com and api.github.com.evil.test', ['api.github.com']), undefined);
  assert.equal(safeWords('https://api.github.com/repos timed out', ['api.github.com']), 'api.github.com, timed out');
});

test('a host in an error is handed over as a hash, and an email address not at all', () => {
  const of = (h: string) => createHmac('sha256', 'key').update(h).digest('hex');
  assert.deepEqual(hostHashes('Could not reach API.GitHub.com, tried https://api.github.com/x', 'key'), [of('api.github.com')]);
  assert.deepEqual(hostHashes('Mail to ada.lovelace+x@mail.acme.test and to <bob@acme.test> was refused', 'key'), []);
  assert.deepEqual(hostHashes('api.github.com', undefined), []); assert.deepEqual(hostHashes('<p>api.github.com</p>', 'key'), []);
  assert.equal(hostHashes(Array.from({ length: 30 }, (_, i) => `h${i}.example.com`).join(' '), 'key').length, 10);
  assert.notDeepEqual(hostHashes('api.github.com', 'key'), hostHashes('api.github.com', 'other'));
});
