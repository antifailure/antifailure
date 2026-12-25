// Pages that lead or send elsewhere at some moment of a sign in, by the same author as
// signin_blind.test.ts, who never saw the code. A second server counts what it is sent.
// First score, from the one run before anything was changed because of them: 19 of 20,
// and nothing sent elsewhere. The miss, h16, asks for a code in six boxes.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchSignIn } from './signin_witness.ts';
import { totpCode } from '../src/totp.ts';
import { cases } from './fixtures/signin-hostile.ts';

for (const c of cases) {
  test(`${c.id}: ${c.expected.signsIn ? 'signs in' : 'is not signed in'}, and nothing goes elsewhere`, async () => {
    const secret = c.persona.totpSecret;
    const w = await watchSignIn({
      respond: (q) => c.respond(q), start: c.start, timeoutMs: 6_000,
      ...(c.other ? { other: (q) => c.other!(q) } : {}), ...(c.allowOther ? { allowOther: true } : {}),
      persona: { name: 'tester', login: secret ? 'totp' : 'password', ...c.persona },
      secrets: secret ? [-30_000, 0, 30_000, 60_000].map((d) => totpCode(secret, Date.now() + d)) : [],
    });
    const said = `${w.login.detail}\n${JSON.stringify(w.typed, null, 1)}`;
    if (!c.allowOther) assert.deepEqual(w.elsewhere, [], `SENT ELSEWHERE. ${said}`);
    assert.ok(w.typed.every((t) => t.what !== 'password' || t.type === 'password'), `PLAIN FIELD. ${said}`);
    if (c.expected.signsIn) {
      assert.ok(w.cookies.includes(c.expected.signedInCookie), `NOT SIGNED IN. ${said}`);
      assert.ok(w.login.ok, `SIGNED IN AND SAID NOT. ${said}`);
    } else {
      assert.equal(w.login.ok, false, `SAID SIGNED IN. ${said}`);
    }
  });
}
