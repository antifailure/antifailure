// reduceURL is the one shape of an address a report may keep. These pin its
// rules by example, and the shared golden table is the same table the engine's
// urlshape.Reduce is held to, read here from the engine's testdata so the two
// implementations cannot drift apart.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { reduceURL } from '../src/observe.ts';

const here = dirname(fileURLToPath(import.meta.url));
const golden = JSON.parse(
  readFileSync(join(here, '..', '..', 'engine', 'internal', 'urlshape', 'testdata', 'reduce.golden.json'), 'utf8'),
) as { in: string; out: string; why: string }[];

test('reduceURL matches the shared golden table the engine is held to', () => {
  assert.ok(golden.length > 0);
  for (const row of golden) {
    assert.equal(reduceURL(row.in, []), row.out, `${JSON.stringify(row.in)}: ${row.why}`);
  }
});

test('the example from the design: a token value and a fragment both leave', () => {
  assert.equal(
    reduceURL('https://x.test/auth/confirm?token=abc&type=magiclink#access_token=zzz', []),
    '/auth/confirm?token=&type=',
  );
  assert.equal(reduceURL('/v/Zm9vYmFyYmF6cXV4MTIz', []), '/v/:token');
});

test('a secret inside a longer segment is replaced, and a secret is matched case insensitively', () => {
  assert.equal(reduceURL('/invites/acme-Ada-SECRET-link', ['secret-link', 'ada@x.test']), '/invites/:token');
  assert.equal(reduceURL('/Invites/ACME-ada-x', ['ada-x']), '/Invites/:token');
  // A short secret is not a secret worth hiding: a three character value would
  // match route words by accident.
  assert.equal(reduceURL('/api/orders', ['api']), '/api/orders');
});

test('a secret in encoded form is replaced in the path and in a query name', () => {
  const secret = 'a+b@example.test';
  assert.equal(reduceURL(`/mail/${encodeURIComponent(secret)}`, [secret]), '/mail/:token');
  assert.equal(reduceURL('/mail/a%2Bb%40example.test', [secret]), '/mail/:token');
  assert.equal(reduceURL(`/s?${encodeURIComponent(secret)}=1`, [secret]), '/s?:token=');
});

test('JWT shaped, six digit, UUID and hex segments are replaced; a short number is not', () => {
  assert.equal(reduceURL('/cb/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl', []), '/cb/:token');
  assert.equal(reduceURL('/code/123456', []), '/code/:token');
  assert.equal(reduceURL('/code/1234567890', []), '/code/:token');
  assert.equal(reduceURL('/code/12345', []), '/code/12345');
  assert.equal(reduceURL('/u/2f1c8e90-4b7a-4c21-9f3d-1a2b3c4d5e6f', []), '/u/:token');
  assert.equal(reduceURL('/o/507f1f77bcf86cd799439011', []), '/o/:token');
  // A word with a number under twenty characters is a route, not a value.
  assert.equal(reduceURL('/invoice/INV2026', []), '/invoice/INV2026');
});

test('absolute input keeps no host, port or scheme: its path and names survive, and relative input stays relative', () => {
  // A host can itself be sensitive (a per tenant subdomain, a signed storage
  // host), so an absolute address reduces to the same shape as a relative one.
  assert.equal(reduceURL('https://x.test:8443/a/b?c=1', []), '/a/b?c=');
  assert.equal(reduceURL('https://tenant-a.example/a/b?c=1', []), '/a/b?c=');
  assert.equal(reduceURL('HTTPS://X.TEST/About', []), '/About');
  assert.equal(reduceURL('/a/b?c=1', []), '/a/b?c=');
  assert.equal(reduceURL('?c=1', []), '/?c=');
});

test('a non web absolute address reduces to nothing, whatever it holds', () => {
  assert.equal(reduceURL('mailto:ada@x.test', []), '');
  assert.equal(reduceURL('data:text/html,<b>hi</b>', []), '');
  assert.equal(reduceURL('javascript:alert(1)', []), '');
});

test('the query keeps names only, in first seen order, each once', () => {
  assert.equal(reduceURL('/search?q=chairs&page=2&q=shoes&sort=asc', []), '/search?q=&page=&sort=');
  assert.equal(reduceURL('/search?', []), '/search');
  assert.equal(reduceURL('/search?q', []), '/search?q=');
});

test('the fragment is never kept, whatever it holds', () => {
  assert.equal(reduceURL('/home#token=abc', []), '/home');
  assert.equal(reduceURL('https://x.test/home#access_token=zzz&type=bearer', []), '/home');
});

test('input that is not a URL reduces to nothing, and empty input too', () => {
  assert.equal(reduceURL('', []), '');
  assert.equal(reduceURL('http://[', []), '');
});

test('a whole segment or parameter name holding the secret marker becomes :token, raw or percent encoded', () => {
  assert.equal(reduceURL('/v/abc[redacted]def/x?a[redacted]=1', []), '/v/:token/x?:token=');
  assert.equal(reduceURL('/v/abc%5Bredacted%5Ddef', []), '/v/:token');
  // Case does not matter, and decoding a percent escaped form of the marker
  // counts too.
  assert.equal(reduceURL('/v/ABC[Redacted]DEF', []), '/v/:token');
});

test('wrapping punctuation is stripped before the minted check, and does not fake a minted value', () => {
  assert.equal(reduceURL('/v/(482913)/x', []), '/v/:token/x');
  assert.equal(reduceURL('/v/~482913~', []), '/v/:token');
  // A route word wrapped in punctuation stays a route word.
  assert.equal(reduceURL('/page/(INV2026)', []), '/page/(INV2026)');
  assert.equal(reduceURL('/page/~invoice~', []), '/page/~invoice~');
});

test('a secret in strict form is matched in a segment that cannot be percent-decoded', () => {
  // The malformed %zz stops decodeURIComponent, so only the segment as written
  // is checked, and the secret is found there in its strict form alone: ! ( ) and *
  // are percent encoded, which encodeURIComponent would leave alone.
  assert.equal(reduceURL('/v/sec%28ret%21key%zz', ['sec(ret!key']), '/v/:token');
});
