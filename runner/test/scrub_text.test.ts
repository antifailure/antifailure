// scrubReported is the one scrub every reported string goes through. The golden
// table is the same table engine/internal/urlshape ScrubText is held to, read
// here from the engine's testdata so the two cannot drift apart.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { reduceURL, scrubReported } from '../src/observe.ts';

const here = dirname(fileURLToPath(import.meta.url));
const golden = JSON.parse(
  readFileSync(join(here, '..', '..', 'engine', 'internal', 'urlshape', 'testdata', 'scrub.golden.json'), 'utf8'),
) as { in: string; out: string; why: string }[];

test('scrubReported matches the shared golden table the engine is held to', () => {
  assert.ok(golden.length > 0);
  for (const row of golden) {
    assert.equal(scrubReported(row.in, []), row.out, `${JSON.stringify(row.in)}: ${row.why}`);
  }
});

test('every secret is removed in its raw form, its encoded form and any letter case', () => {
  // A plus and an at sign are encoded by encodeURIComponent, so the encoded form
  // of the address is a different string from the address itself.
  const text = 'Signed in as ada+1@x.test with key SECRET-key, then ada%2B1%40x.test and secret-KEY again';
  const out = scrubReported(text, ['SECRET-key', 'ada+1@x.test']);
  assert.ok(!/secret-key/i.test(out), out);
  assert.ok(!out.includes('ada+1@x.test'), out);
  assert.ok(!out.includes('ada%2B1%40x.test'), out);
  assert.equal(out, 'Signed in as [redacted] with key [redacted], then [redacted] and [redacted] again');
});

test('a secret shorter than the minimum is not removed, because it would match words by accident', () => {
  assert.equal(scrubReported('ab and abc and abcd', ['ab', 'abc', 'abcd']), 'ab and abc and [redacted]');
});

test('a secret inside an address is reduced by the address rule, not left in the text', () => {
  assert.equal(
    scrubReported('The last address was https://x.test/auth/confirm?token=Zx9Qw3Lp7Rt2Mv8Nb5Kc4', ['Zx9Qw3Lp7Rt2Mv8Nb5Kc4']),
    'The last address was /auth/confirm?token=',
  );
});

test('a secret holding a slash, a question mark and a hash is removed whole, not split by the address rule', () => {
  // Reduced first, the address rule would cut this secret at its slash and its
  // hash and leave a piece of it in the text. Removed first, it is gone whole:
  // removal plants the secret marker in the address, and the address rule then
  // reduces a segment that holds the marker to :token whole.
  assert.equal(scrubReported('value a/b?c#d end', ['a/b?c#d']), 'value [redacted] end');
  assert.equal(
    scrubReported('https://x.test/k/a%2Fb%3Fc%23d?t=1', ['a/b?c#d']),
    '/k/:token?t=',
  );
});

test('an address with an apostrophe in its path or fragment is reduced in full', () => {
  assert.equal(scrubReported("/reset/it's-again?t=9 ok", []), "/reset/it's-again?t= ok");
  assert.equal(scrubReported("/reset/it's-Zx9Qw3Lp7Rt2Mv8Nb5Kc4?t=9", []), "/reset/:token?t=");
});

test('a registered secret that ends in punctuation is removed from a path segment and from a parameter name', () => {
  assert.equal(scrubReported('open /v/abc123XYZ789! now', ['abc123XYZ789!']), 'open /v/:token now');
  assert.equal(scrubReported('open /v/abc123XYZ789. now', ['abc123XYZ789.']), 'open /v/:token now');
  assert.equal(scrubReported('open /s?abc123XYZ789!=1 now', ['abc123XYZ789!']), 'open /s?:token= now');
});

test('a secret that ends in punctuation is found in a token whose punctuation was peeled off in the address', () => {
  // The secret is "ab1." with its period. Peeling the period would leave "ab1",
  // which is too short to match, so the whole token is checked and reduced.
  assert.equal(scrubReported('see /v/ab%31. ok', ['ab1.']), 'see /v/:token ok');
  // Without its trailing punctuation the secret is still matched in a token.
  assert.equal(scrubReported('open /v/secret-key now', ['secret-key.']), 'open /v/:token now');
});

test('a secret the server encodes in the strict form, with ! ( ) or * percent encoded, is removed', () => {
  assert.equal(scrubReported('key sec%28ret%21key here', ['sec(ret!key']), 'key [redacted] here');
  assert.equal(scrubReported('open /v/sec%28ret%21key now', ['sec(ret!key']), 'open /v/:token now');
});

test('a secret too short once its punctuation is stripped is not treated as a secret', () => {
  // "ab1." is four characters, but "ab1" is three, below the minimum. The
  // stripped form does not count, so a path that holds "ab1" is left alone.
  assert.equal(scrubReported('see /v/ab1 end', ['ab1.']), 'see /v/ab1 end');
});

test('a secret that ends in punctuation is removed from prose that leaves the punctuation off', () => {
  assert.equal(scrubReported('the key was secret-key and nothing else', ['secret-key.']), 'the key was [redacted] and nothing else');
  // Too short once its punctuation is stripped: left alone.
  assert.equal(scrubReported('the key was ab and so on', ['ab.']), 'the key was ab and so on');
});

test('a secret with a slash whose other characters are percent encoded is removed from an address, not left in pieces', () => {
  const secrets = ['ab/cdEF12?gh'];
  assert.equal(reduceURL('/x/ab/cdEF12%3Fgh', secrets), '[redacted]');
  assert.equal(scrubReported('see https://x.test/x/ab/cdEF12%3Fgh now', secrets), 'see [redacted] now');
});

test('one invalid escape elsewhere in an address does not stop a spanning secret from being found', () => {
  const secrets = ['ab/cdEF12?gh'];
  assert.equal(reduceURL('/x/ab/cdEF12%3Fgh/%zz', secrets), '[redacted]');
});

test('a secret that spans two segments replaces the address, one held by a single piece keeps its usual treatment', () => {
  assert.equal(reduceURL('/a/Secret/Pair99/b', ['Secret/Pair99']), '[redacted]');
  // The reduction itself breaks this one up: its second half is a minted segment
  // and becomes :token, so only the address as it came in still holds the secret.
  assert.equal(reduceURL('/a/Pair99/Zx9Qw3Lp7Rt2Mv8Nb5Kc4', ['Pair99/Zx9Qw3Lp7Rt2Mv8Nb5Kc4']), '[redacted]');
  assert.equal(reduceURL('/a/SecretPiece99/b', ['SecretPiece99']), '/a/:token/b');
  assert.equal(reduceURL('/a?k=SecretPiece99&z=1', ['SecretPiece99']), '/a?k=&z=');
  assert.equal(reduceURL('/a#SecretPiece99', ['SecretPiece99']), '/a');
});
