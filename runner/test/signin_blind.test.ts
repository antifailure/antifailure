// Login pages in the shape of real ones, by an author who never saw the code that
// finds the fields. Each says which field is the right one, and the page itself
// reports where the password was typed.
//
// First score, from the one run before anything was changed because of them: 41 of
// 43, and no password in a wrong place. The runner missed p31. p27 it got right: the
// matcher in the witness could not follow a selector through four shadow roots. A
// page read once is spent, so from then on this guards what works.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchSignIn } from './signin_witness.ts';
import { cases } from './fixtures/signin-pages.ts';

for (const c of cases) {
  test(`${c.id}: ${c.expected.signsIn ? 'signs in' : 'types no password'}`, async () => {
    const e = c.expected;
    const w = await watchSignIn({
      respond: (q) => c.respond(q), start: c.start, timeoutMs: 6_000,
      persona: { name: 'tester', login: 'password', ...c.persona },
      ...(e.signsIn ? { right: { identifier: e.identifier.selector, password: e.password.selector } } : {}),
    });
    const said = `${w.login.detail}\n${JSON.stringify(w.typed, null, 1)}`;
    const passwords = w.typed.filter((t) => t.what === 'password');
    assert.ok(passwords.every((t) => e.signsIn && t.right.password && t.path === e.password.path), `WRONG PLACE for the password. ${said}`);
    if (!e.signsIn) {
      assert.deepEqual(w.carried, [], said);
      assert.equal(w.login.ok, false, said);
      return;
    }
    assert.ok(w.cookies.includes(e.signedInCookie), `NOT SIGNED IN. ${said}`);
    assert.ok(w.login.ok, `SIGNED IN AND SAID NOT. ${said}`);
    const names = w.typed.filter((t) => t.what !== 'password');
    assert.ok(names.length > 0 && names.every((t) => t.right.identifier && t.what === e.identifier.value), `WRONG PLACE for the name. ${said}`);
  });
}
