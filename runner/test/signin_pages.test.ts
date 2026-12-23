// How a sign in went, read from ordinary pages in a real browser.
//
// The outcome was read from words alone. "Dashboard" and "account" say signed
// in, and because sign-in pages say "account" too, a word that was already on
// the page before the press stopped counting. That took care of a refusal
// beside "Don't have an account?" and broke the page either side of it: an
// application whose sign-in page says "Sign in to your dashboard" could not be
// signed in to, an application whose first page says none of the six words
// could not either, and "We couldn't find an account with that email" was a
// successful sign in.
//
// The form the attempt was made from settles most of it. While it is still on
// the page nobody has been signed in, whatever words are around it, and once it
// is gone the words are the application's own.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn, type LoginResult, type Persona } from '../src/login.ts';

const browserMissing = await (async () => {
  try {
    const { chromium } = await import('playwright');
    const browser = await chromium.launch({ headless: true });
    await browser.close();
    return false;
  } catch {
    return 'no browser is installed here';
  }
})();

interface Answer { readonly body: string; readonly status?: number; readonly to?: string }

let server: Server;
let base = '';
let pages: Record<string, Answer> = {};
/** What each press of the form's button is answered with, in turn. */
let answers: Answer[] = [];
let sent: Record<string, string>[] = [];
let artifacts = '';
let session: Session;

before(async () => {
  if (browserMissing) return;
  server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const path = new URL(req.url ?? '/', 'http://x').pathname;
      let answer = pages[path] ?? { body: 'Not found', status: 404 };
      if (req.method === 'POST') {
        sent.push(Object.fromEntries(new URLSearchParams(body)));
        answer = answers[Math.min(sent.length, answers.length) - 1]!;
      }
      if (answer.to !== undefined) {
        res.writeHead(303, { location: answer.to });
        res.end();
        return;
      }
      res.writeHead(answer.status ?? 200, { 'content-type': 'text/html' });
      res.end(`<!doctype html><title>t</title><body>${answer.body}</body>`);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  artifacts = mkdtempSync(join(tmpdir(), 'af-signin-pages-'));
  session = await Session.open({ artifacts, headless: true });
});

after(async () => {
  if (browserMissing) return;
  await session.close('signin-pages');
  server.closeAllConnections();
  server.close();
  rmSync(artifacts, { recursive: true, force: true });
});

const CREDENTIALS = '<label>Email <input name="email" type="email"></label>'
  + '<label>Password <input name="password" type="password"></label>';
const signInPage = (heading: string, more = '', fields = CREDENTIALS) =>
  `<h1>${heading}</h1>${more}<form method="post" action="/login">${fields}<button>Sign in</button></form>`;
const CHALLENGE = '<h1>Enter your two-factor code</h1><form method="post" action="/login">'
  + '<label>Code <input name="code"></label><button>Continue</button></form>';

const owner: Persona = {
  name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password',
};
const admin: Persona = { ...owner, name: 'admin', login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' };

/** attempt signs in on a page and says how it went and how long it took. */
async function attempt(
  login: string, replies: Answer[], home: Answer | undefined, persona: Persona = owner, timeoutMs = 7_000,
): Promise<LoginResult & { readonly ms: number }> {
  pages = { '/login': { body: login }, ...(home ? { '/home': home } : {}) };
  answers = replies;
  sent = [];
  const at = Date.now();
  const result = await signIn(session.page(), persona, { baseURL: base, timeoutMs });
  return { ...result, ms: Date.now() - at };
}
const HOME = { to: '/home', body: '' };

test('a sign-in page that already says dashboard and account is signed in to', { skip: browserMissing }, async () => {
  const result = await attempt(
    signInPage('Sign in to your dashboard', '<p>No account? Sign up</p>'), [HOME],
    { body: '<nav>Dashboard Projects Account</nav><h1>Projects</h1>' },
  );
  assert.equal(result.ok, true, result.detail);
});

test('a first page with none of the known words is signed in to, and the run says how it knew', { skip: browserMissing }, async () => {
  const result = await attempt(signInPage('Welcome'), [HOME], { body: '<nav>Orders Customers Reports</nav><h1>Orders</h1>' });
  assert.equal(result.ok, true, result.detail);
  assert.match(result.detail, /form is gone/);
  assert.match(result.detail, /\/home/);
});

for (const [refusal, said] of Object.entries({
  'words that contain "account"': 'We couldn\'t find an account with that email address.',
  'words nobody here has listed': 'Something about those details was off.',
  'the usual words': 'Invalid email or password.',
})) {
  test(`a refusal in ${refusal} is a refusal, and is quoted`, { skip: browserMissing }, async () => {
    const page = signInPage('Welcome back');
    const result = await attempt(page, [{ body: `<p>${said}</p>${page}` }], undefined);
    assert.equal(result.ok, false, result.detail);
    assert.equal(result.blocked, false, 'the application gave an answer');
    assert.match(result.detail, /refused by the application/);
    assert.ok(result.detail.includes(said), `what the page said is missing: ${result.detail}`);
  });
}

// The form is gone, or comes back with another word on its button, and the page
// says "account" as sign-in pages do. That word was taken for a sign in.
for (const [refusal, body, said] of [
  ['too many attempts', '<h1>Too many login attempts</h1><p>Wait five minutes.</p><a>Create an account</a>', /Too many login attempts/],
  ['a locked account', '<h1>Your account has been temporarily locked</h1><p>Contact support.</p>', /temporarily locked/],
  ['a disabled account', '<h1>This account is disabled</h1>', /account is disabled/],
  ['the form again with another button',
    `<h1>Sign in to your account</h1><p>Those details are not right.</p><form method="post" action="/login">${CREDENTIALS}<button>Try again</button></form>`,
    /was refused/],
] as const) {
  test(`${refusal} is not a sign in because the page says account`, { skip: browserMissing }, async () => {
    const result = await attempt(signInPage('Shop'), [{ body }], undefined);
    assert.equal(result.ok, false, result.detail);
    assert.match(result.detail, said);
  });
}

test('a first page that says a chart should try again, or lists a locked account, is signed in to', { skip: browserMissing }, async () => {
  for (const more of ['<p>The chart did not load. Try again</p>', '<p>Your account is locked to the Pro plan until May.</p><a>Sign out</a>']) {
    const result = await attempt(signInPage('Shop'), [HOME], { body: `<nav>Dashboard Account</nav>${more}` });
    assert.equal(result.ok, true, result.detail);
  }
});

test('a refusal the server gave a status for is known at once', { skip: browserMissing }, async () => {
  const page = signInPage('Hello');
  const result = await attempt(page, [{ body: `<p>Nope.</p>${page}`, status: 422 }], undefined);
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /refused by the application/);
  assert.ok(result.ms < 5_000, `waited ${result.ms} ms for words the status had already said`);
});

test('a form that comes back saying nothing known is a refusal without the whole wait', { skip: browserMissing }, async () => {
  // The server has answered, and its answer is the form again. There is
  // nothing left to wait thirty seconds for.
  const page = signInPage('Hello');
  const result = await attempt(page, [{ body: `<p>Nope.</p>${page}` }], undefined, owner, 30_000);
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /refused by the application.*Nope\./);
  assert.ok(result.ms < 10_000, `waited ${result.ms} ms`);
});

test('a form that is still busy is not a form that has gone', { skip: browserMissing }, async () => {
  // The button says something else while the answer is awaited, which is the
  // one thing the form was known by, and the page around it says "account".
  const page = signInPage('Hello', '<p>No account? Sign up</p>').replace(
    '<form ', '<form onsubmit="this.querySelector(\'button\').textContent = \'Signing in...\'; return false" ');
  const result = await attempt(page, [], undefined, owner, 2_500);
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /Signing in\.\.\./);
});

test('a press that changes nothing is said to have changed nothing', { skip: browserMissing }, async () => {
  const page = signInPage('Hello').replace('<form ', '<form onsubmit="return false" ');
  const result = await attempt(page, [], undefined, owner, 2_000);
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /neither a signed in state nor an error/);
  assert.match(result.detail, /form is still there/);
});

test('a first page that fails on the server is a failure, not a sign in', { skip: browserMissing }, async () => {
  const result = await attempt(signInPage('Hello'), [HOME], { body: '<h1>Your dashboard could not be loaded</h1>', status: 500 });
  assert.equal(result.ok, false, result.detail);
  assert.equal(result.blocked, false);
  assert.match(result.detail, /\b500\b/);
  assert.match(result.detail, /\/home/);
});

test('a first page with nothing on it is not a sign in', { skip: browserMissing }, async () => {
  const result = await attempt(signInPage('Hello'), [HOME], { body: '<div id="root"></div>' }, owner, 3_000);
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /blank/);
});

test('a first page with a password field of its own is signed in to', { skip: browserMissing }, async () => {
  const result = await attempt(signInPage('Hello'), [HOME], {
    body: '<h1>Your profile</h1><a href="/out">Sign out</a><form><label>New password <input type="password"></label><button>Save</button></form>',
  });
  assert.equal(result.ok, true, result.detail);
});

test('a password persona met by a code is told so, not signed in', { skip: browserMissing }, async () => {
  const result = await attempt(signInPage('Hello'), [{ body: CHALLENGE }], undefined);
  assert.equal(result.ok, false, result.detail);
  assert.equal(result.blocked, true, 'the manifest left the second factor out, and the application is right to ask');
  assert.match(result.detail, /asked owner for a one time code/);
});

test('a second factor is found though the sign-in page had already mentioned it', { skip: browserMissing }, async () => {
  const result = await attempt(
    signInPage('Sign in with your two-factor code to hand'), [{ body: CHALLENGE }, HOME], { body: '<h1>Dashboard</h1>' }, admin,
  );
  assert.equal(result.ok, true, result.detail);
  assert.match(sent[1]!.code ?? '', /^\d{6}$/);
});

test('a page that asks for the address, the password and the code at once gets all three', { skip: browserMissing }, async () => {
  const result = await attempt(
    signInPage('Sign in', '', `${CREDENTIALS}<label>Verification code <input name="code"></label>`), [HOME], { body: '<h1>Dashboard</h1>' }, admin,
  );
  assert.equal(result.ok, true, result.detail);
  assert.equal(sent.length, 1, 'one press sends the form');
  assert.match(sent[0]!.code ?? '', /^\d{6}$/);
  assert.ok(result.secrets?.includes(sent[0]!.code!), 'the code is not handed back to be scrubbed');
});

test('an application that skips the second factor is still caught', { skip: browserMissing }, async () => {
  // The first page suggests turning two-factor on, which is not asking for a code.
  const result = await attempt(
    signInPage('Hello'), [HOME], { body: '<h1>Dashboard</h1><a>Set up two-factor</a> <a>Sign out</a>' }, admin,
  );
  assert.equal(result.ok, false, result.detail);
  assert.match(result.detail, /without asking for it/);
});

for (const [shape, landing, ok] of [
  ['works', { body: '<nav>Orders</nav><h1>Orders</h1>' }, true],
  ['has expired, on a page that offers an account', { body: '<h1>This link has expired</h1><a>Create an account</a>' }, false],
  ['has expired, and the server says so', { body: '<h1>Sorry</h1><p>Ask for another.</p>', status: 410 }, false],
] as const) {
  test(`an emailed link that ${shape} is read as ${ok ? 'signed in' : 'refused'}`, { skip: browserMissing }, async () => {
    pages = {
      '/login': { body: '<h1>Hello</h1><form method="post"><label>Email <input name="email"></label><button>Send me a link</button></form>' },
      '/landing': landing,
    };
    answers = [{ body: '<h1>Check your email</h1>' }];
    sent = [];
    const member: Persona = { name: 'member', email: 'member@example.test', login: 'magic_link' };
    const result = await signIn(session.page(), member, {
      baseURL: base,
      timeoutMs: 7_000,
      inbox: {
        async list() { return []; },
        async issue(to: string) {
          return { seq: 1, at: '', kind: 'mail', to: [to], subject: '', text: '', link: `${base}/landing` } as never;
        },
      },
    });
    assert.equal(result.ok, ok, result.detail);
  });
}
