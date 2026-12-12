// Every way a registered secret can be split, encoded, doubled or mixed with
// another secret inside an address. For each case the reported output must hold
// no secret in any reading: as written, decoded once or more, a plus read as a
// space. The check here is written apart from the scrub's own decoding so a
// shared mistake cannot hide in both.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { reduceURL, scrubReported } from '../src/observe.ts';

function readings(text: string): string[] {
  const out = new Set<string>();
  let current = text;
  for (let i = 0; i < 5; i += 1) {
    out.add(current.toLowerCase());
    out.add(current.replace(/\+/g, ' ').toLowerCase());
    // Byte level and tolerant: a run of escapes decodes as far as it can.
    const next = current.replace(/(?:%[0-9a-fA-F]{2})+/g, (run) => {
      const bytes = Buffer.from(run.replace(/%/g, ''), 'hex');
      return bytes.toString('utf8');
    });
    if (next === current) break;
    current = next;
  }
  return [...out];
}

function leaks(output: string, secrets: readonly string[]): string[] {
  const found: string[] = [];
  for (const secret of secrets) {
    for (const reading of readings(output)) {
      if (reading.includes(secret.toLowerCase())) found.push(secret);
    }
  }
  return found;
}

const SPLIT = 'Pair99/Zed7788';
const QMARK = 'Query?Zed7788';
const CASES: Array<{ name: string; secrets: string[]; address: string }> = [
  { name: 'whole in a segment', secrets: ['SecretPiece99'], address: '/a/SecretPiece99/b' },
  { name: 'whole in a segment, other case', secrets: ['SecretPiece99'], address: '/a/secretpiece99/b' },
  { name: 'whole in a parameter name', secrets: ['SecretPiece99'], address: '/a?SecretPiece99=1' },
  { name: 'whole in a parameter value', secrets: ['SecretPiece99'], address: '/a?k=SecretPiece99' },
  { name: 'whole in the fragment', secrets: ['SecretPiece99'], address: '/a#SecretPiece99' },
  { name: 'spans two segments', secrets: [SPLIT], address: '/x/Pair99/Zed7788/y' },
  { name: 'spans segments, slash escaped as %2F', secrets: [SPLIT], address: '/x/Pair99%2FZed7788/y' },
  { name: 'spans segments, slash escaped as %2f', secrets: [SPLIT], address: '/x/Pair99%2fZed7788' },
  { name: 'spans segments, everything else escaped', secrets: [SPLIT], address: '/x/%50air99/%5Aed7788' },
  { name: 'spans segments, doubly escaped slash', secrets: [SPLIT], address: '/x/Pair99%252FZed7788' },
  { name: 'spans a path and a query', secrets: [QMARK], address: '/x/Query?Zed7788' },
  { name: 'spans a path and a query, mark escaped', secrets: [QMARK], address: '/x/Query%3FZed7788=1' },
  { name: 'spans a name and a value', secrets: ['Name=Value99'], address: '/x?Name=Value99' },
  { name: 'spans a name and a value, equals escaped', secrets: ['Name=Value99'], address: '/x?Name%3DValue99' },
  { name: 'plus for a space in a value', secrets: ['two words99'], address: '/x?k=two+words99' },
  { name: 'secret with a space, escaped', secrets: ['two words99'], address: '/x/two%20words99' },
  { name: 'unicode secret escaped', secrets: ['caféSecret99'], address: '/x/caf%C3%A9Secret99' },
  { name: 'valid escape next to an invalid escape', secrets: [SPLIT], address: '/x/Pair99%2FZed7788/%zz' },
  { name: 'valid escape next to an invalid byte', secrets: [SPLIT], address: '/x/Pair99%2FZed7788%ff' },
  { name: 'invalid byte inside the run before the secret', secrets: [SPLIT], address: '/x/%ffPair99%2FZed7788' },
  { name: 'invalid byte directly beside a valid escape, secret spanning', secrets: [SPLIT], address: '/x/%ff%50air99/Zed7788' },
  { name: 'plus for a space across a path and a query', secrets: ['x?two words'], address: '/x?two+words' },
  { name: 'two secrets, the spanning one broken up by a minted segment', secrets: ['ValueSecret99', 'Pair99/Zx9Qw3Lp7Rt2Mv8Nb5Kc4'], address: '/Pair99/Zx9Qw3Lp7Rt2Mv8Nb5Kc4?k=ValueSecret99' },
  { name: 'the reduction itself writes the secret', secrets: ['a/:token'], address: '/a/Zx9Qw3Lp7Rt2Mv8Nb5Kc4' },
  { name: 'two secrets, one in a value and one spanning', secrets: ['ValueSecret99', SPLIT], address: '/x/Pair99/Zed7788?k=ValueSecret99' },
  { name: 'two secrets, one in a segment and one spanning', secrets: ['SegSecret99', SPLIT], address: '/SegSecret99/Pair99/Zed7788' },
  { name: 'one secret in a piece and spanning pieces', secrets: [SPLIT], address: '/Pair99%2FZed7788/Pair99/Zed7788' },
  { name: 'one secret in a value and spanning', secrets: ['Value99/x'], address: '/a/Value99/x?k=Value99%2Fx' },
  { name: 'one secret twice in the fragment and the path', secrets: ['Twice9999'], address: '/Twice9999/b#Twice9999' },
  { name: 'secret ending in punctuation, the dot peeled', secrets: ['secretkey99.'], address: '/x/secretkey99.' },
  { name: 'secret that is a prefix of a segment', secrets: ['Prefix99'], address: '/x/Prefix99suffix' },
  { name: 'secret that is a suffix of the query value', secrets: ['Suffix99'], address: '/x?k=prefixSuffix99' },
  { name: 'absolute address with the secret as userinfo', secrets: ['UserSecret99'], address: 'https://UserSecret99@host.test/x' },
  { name: 'absolute address with the secret in the host', secrets: ['hostsecret99'], address: 'https://hostsecret99.host.test/x' },
  { name: 'secret escaped with the strict form', secrets: ['key(secret)99'], address: '/x/key%28secret%2999' },
];

for (const c of CASES) {
  test(`no secret survives: ${c.name}`, () => {
    const reduced = reduceURL(c.address, c.secrets);
    assert.deepEqual(leaks(reduced, c.secrets), [], `reduceURL left a secret in ${JSON.stringify(reduced)}`);
    const sentence = scrubReported(`Saw ${c.address} here.`, c.secrets);
    assert.deepEqual(leaks(sentence, c.secrets), [], `scrubReported left a secret in ${JSON.stringify(sentence)}`);
  });
}

test('a secret confined to one piece keeps its usual treatment', () => {
  assert.equal(reduceURL('/a/SecretPiece99/b', ['SecretPiece99']), '/a/:token/b');
  assert.equal(reduceURL('/a?k=SecretPiece99&z=1', ['SecretPiece99']), '/a?k=&z=');
});

test('two secrets, one in a value and one spanning segments, replace the address', () => {
  assert.equal(reduceURL('/x/Pair99/Zed7788?k=ValueSecret99', ['ValueSecret99', SPLIT]), '[redacted]');
});

test('one secret in a piece and also across pieces replaces the address', () => {
  assert.equal(reduceURL('/Pair99%2FZed7788/Pair99/Zed7788', [SPLIT]), '[redacted]');
});

test('a valid escape directly beside an invalid byte still decodes', () => {
  assert.equal(reduceURL('/x/%ff%50air99/Zed7788', [SPLIT]), '[redacted]');
});
