// Whether a sign in worked is read from what the page says after the attempt
// and did not say before it.
//
// The outcome was read by polling the page text from the press onwards,
// signed in patterns first. "Account" is one of them, and it is on most sign
// in pages: "Create an account", "Don't have an account? Sign up". So a
// refused sign in, and even a sign in page that had not answered yet, read as
// signed in, and the workflow ran signed out with its failures charged to the
// application.
//
// The page here reads its text the way the browser does: waitForAny tests
// the patterns in the order given against the whole body, and returns the
// first that matches.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { signIn, type Page, type Persona } from '../src/login.ts';

const SIGN_IN_PAGE = 'Sign in to your account\nEmail\nPassword\nSign in\nDon\'t have an account? Sign up';

/** A page whose body is one text before the sign in is pressed and another
 *  after it. */
class TextPage implements Page {
  body: string;
  readonly after: string;
  current = 'https://app.test/login';
  constructor(before: string, after: string) { this.body = before; this.after = after; }
  async goto(url: string) { this.current = url; }
  async fill() {}
  async check() {}
  /** A field is there when its label is, which is what a browser would say of
   *  these pages: every one of their fields has its label on a line. */
  async has(field: RegExp) { return this.body.split('\n').some((line) => field.test(line)); }
  async click() { this.body = this.after; }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    return patterns.find((p) => p.test(this.body)) ?? null;
  }
  async text() { return this.body; }
  url() { return this.current; }
}

const owner: Persona = { name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password' };

test('a refused password on a page that mentions an account is a refusal', async () => {
  const page = new TextPage(SIGN_IN_PAGE, `Invalid email or password.\n${SIGN_IN_PAGE}`);
  const result = await signIn(page, owner, { baseURL: 'https://app.test' });
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /was refused by the application/);
});

test('a refusal that is the first to say account is a refusal on a page read by its words alone', async () => {
  const page = new TextPage('Email\nPassword\nSign in', 'Your account has been locked after too many failed attempts.');
  const result = await signIn(page, owner, { baseURL: 'https://app.test' });
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /was refused by the application/);
});

test('a sign in page that has not answered yet is not a signed in page', async () => {
  // The press changed nothing yet: the same form, the same words.
  const page = new TextPage(SIGN_IN_PAGE, SIGN_IN_PAGE);
  const result = await signIn(page, owner, { baseURL: 'https://app.test', timeoutMs: 50 });
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /neither a signed in state nor an error/);
});

test('a page that signs in still reads as signed in, whatever the sign in page said', async () => {
  const page = new TextPage(SIGN_IN_PAGE, 'Projects\nAccount\nSign out');
  const result = await signIn(page, owner, { baseURL: 'https://app.test' });
  assert.equal(result.ok, true, result.detail);
});

test('an account word that was already there does not count, a new one does', async () => {
  // "Account" was on the sign in page, so it says nothing; "Dashboard" is new.
  const page = new TextPage(SIGN_IN_PAGE, 'Dashboard\nYour account');
  const result = await signIn(page, owner, { baseURL: 'https://app.test' });
  assert.equal(result.ok, true, result.detail);
});

test('a second factor page that has not answered yet is not an application skipping the factor', async () => {
  // Before, "account" on the sign in page read as signed in, and the run
  // reported an application that signs people in without their second factor.
  const persona: Persona = {
    name: 'admin', email: 'admin@example.test', password: 'correct horse', login: 'totp',
    totpSecret: 'JBSWY3DPEHPK3PXP',
  };
  const page = new TextPage(SIGN_IN_PAGE, SIGN_IN_PAGE);
  const result = await signIn(page, persona, { baseURL: 'https://app.test', timeoutMs: 50 });
  assert.equal(result.ok, false);
  assert.doesNotMatch(result.detail, /without asking for it/);
  assert.match(result.detail, /asked for no code and showed no error/);
});

test('a second factor that is really skipped is still reported', async () => {
  const persona: Persona = {
    name: 'admin', email: 'admin@example.test', password: 'correct horse', login: 'totp',
    totpSecret: 'JBSWY3DPEHPK3PXP',
  };
  const page = new TextPage(SIGN_IN_PAGE, 'Dashboard\nSign out');
  const result = await signIn(page, persona, { baseURL: 'https://app.test', timeoutMs: 50 });
  assert.equal(result.ok, false);
  assert.match(result.detail, /without asking for it/);
});
