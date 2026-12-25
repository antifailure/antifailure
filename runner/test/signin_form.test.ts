// Sign in on login pages in the shape of real ones, in a real browser. What was typed
// where is read from the page itself, by signin_witness.ts, and not from what the
// runner says it did.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchSignIn, type Req, type Res, type Watched } from './signin_witness.ts';
import type { Page as PWPage } from 'playwright';
import type { Persona } from '../src/login.ts';
import type { Message } from '../src/inbox.ts';
import { SignInForm } from '../src/signinform.ts';
import { choose, isChoice, type SeenField, type SeenPage } from '../src/signinlook.ts';
import { opensForm } from '../src/signinwords.ts';
import { totpCode } from '../src/totp.ts';

const PASSWORD = 'correct horse battery';
const byMail: Persona = { name: 'owner', email: 'owner@example.test', password: PASSWORD, login: 'password' };
const byName: Persona = { ...byMail, username: 'olive' };

const page = (body: string, title = 'App'): string => `<!doctype html><html><head><title>${title}</title></head><body>${body}</body></html>`;
const HOME = page('<h1>Overview</h1><p>Three projects.</p><a href="/logout">Log out</a>');

/** app is one login: a form at `at`, answered at `to`, which lets one identity in. */
function app(html: string, options: { at?: string; to?: string; who?: string; key?: string; secret?: string; title?: string; refused?: string } = {}) {
  const { at = '/login', to = at, who = byMail.email, key, secret = 'password', title } = options;
  return (q: Req): Res => {
    if (q.method === 'POST' && q.path === to) {
      const named = key ? q.form[key] === who : Object.values(q.form).includes(who);
      if (named && q.form[secret] === PASSWORD) return { status: 303, headers: { location: '/home', 'set-cookie': 'sid=1; Path=/' } };
      return { status: 200, body: page(`${options.refused ?? '<p>Invalid username or password.</p>'}${html}`, title) };
    }
    if (q.path === '/home') return { body: HOME };
    if (q.path === at) return { body: page(html, title) };
    return { status: 404, body: page('<h1>Not found</h1>') };
  };
}

/** The password went nowhere but into the one right field and the one right address. */
function onlyRight(w: Watched, to = 'POST /login'): void {
  assert.ok(w.typed.some((t) => t.right.password) && w.typed.some((t) => t.right.identifier), 'the page saw both typed');
  for (const t of w.typed) {
    assert.ok(t.what === 'password' ? t.right.password && t.type === 'password' : t.right.identifier, `typed the ${t.what} into ${t.field}`);
  }
  assert.deepEqual([...new Set(w.carried)], [to]);
}

interface Case { title: string; html: string; persona?: Persona; right: { identifier: string; password: string }; app?: Parameters<typeof app>[1] }

const P = '<input type="password" name="password" id="pw">';
const PAGES: Case[] = [
  {
    title: 'umami: a label tied by aria-labelledby, and a username',
    html: `<h1>umami</h1><form method="post"><div><span id="l1">Username</span><input name="username" aria-labelledby="l1" autocomplete="username"></div>
      <div><span id="l2">Password</span><div><input type="password" name="password" id="pw" aria-labelledby="l2" autocomplete="current-password"><button type="button" aria-label="Show">o</button></div></div>
      <button type="submit">Login</button></form>`,
    persona: byName, right: { identifier: '[name=username]', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'miniflux: Username, and a passkey button that is switched off',
    html: `<section class="login-form"><form action="/login" method="post"><input type="hidden" name="csrf" value="x">
      <label for="form-username">Username</label><input type="text" name="username" id="form-username" autocomplete="username webauthn" required>
      <label for="form-password">Password</label><input type="password" name="password" id="form-password" autocomplete="current-password" required>
      <div><button type="submit">Login</button></div></form><hr><div><button id="webauthn-login" disabled>Login with passkey</button></div></section>`,
    right: { identifier: '#form-username', password: '#form-password' },
  },
  {
    title: 'stringer: the label comes after the field',
    html: `<h1>Welcome to Stringer.</h1><h2>Log in to read.</h2><form action="/login" method="post"><div><input type="text" name="username" id="username"><label for="username">Username</label></div>
      <div><input type="password" name="password" id="pw"><label for="pw">Password</label></div><input type="submit" value="Login"></form><div>Or <a href="/setup/password">sign up</a></div>`,
    persona: byName, right: { identifier: '#username', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'healthchecks: no label at all, beside a form that mails a link, at the path the home page links to',
    html: `<h1>Log In to Mychecks</h1><form id="magic-link-form" method="post"><p>Enter your email address.</p><input type="email" name="identity" placeholder="you@example.org" autocomplete="email"><button type="submit">Email Me a Link</button></form>
      <form id="login-form" method="post"><input type="hidden" name="action" value="login"><p>Enter your email address and password.</p>
      <input type="email" name="email" placeholder="you@example.org" autocomplete="email"><input id="pw" type="password" name="password" placeholder="your password">
      <a href="#">Lost your password?</a><button type="submit">Log In</button></form>`,
    right: { identifier: '[name=email]', password: '#pw' },
  },
  {
    title: 'a search box and a newsletter around the login',
    html: `<header><form role="search" action="/search"><input name="q" placeholder="Search"><button>Search</button></form></header>
      <form method="post"><label>User ID <input name="uid"></label><label>Password <input type="password" name="password" id="pw"></label><button>Log on</button></form>
      <footer><form action="/news" method="post"><input type="email" name="email" placeholder="Your email"><button>Subscribe</button></form></footer>`,
    right: { identifier: '[name=uid]', password: '#pw' },
  },
  {
    title: 'a sign up form before the login',
    html: `<div><h2>New here?</h2><form action="/register" method="post"><label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button>Create account</button></form></div>
      <div><h2>Sign in</h2><form action="/login" method="post"><label>Email <input type="email" name="email" id="in"></label><label>Password ${P}</label><button>Continue</button></form></div>`,
    right: { identifier: '#in', password: '#pw' },
  },
  {
    title: 'one form around the whole page, as WebForms writes it',
    html: `<form method="post"><div><input name="ctl00$search" placeholder="Search the site"><button name="s" value="1">Search</button></div>
      <table><tr><td>User name:</td><td><input name="ctl00$c$Login1$UserName" id="un"></td></tr><tr><td>Password:</td><td><input type="password" name="password" id="pw"></td></tr></table>
      <input type="submit" value="Log In"><div><input name="ctl00$news" placeholder="Email for news"><button name="n" value="1">Subscribe</button></div></form>`,
    persona: byName, right: { identifier: '#un', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'German, placeholders only',
    html: `<form method="post"><input name="benutzer" placeholder="Benutzername"><input type="password" name="password" id="pw" placeholder="Passwort"><button>Anmelden</button></form>`,
    persona: byName, right: { identifier: '[name=benutzer]', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'Japanese',
    html: `<h1>ログイン</h1><form method="post"><label for="a">メールアドレス</label><input id="a" name="a"><label for="pw">パスワード</label>${P}<button>ログイン</button><a href="/new">新規登録</a></form>`,
    right: { identifier: '#a', password: '#pw' },
  },
  {
    title: 'a workspace and then the name',
    html: `<form method="post"><label>Company <input name="company" value="acme"></label><label>Login <input name="login"></label><label>Password ${P}</label><button>Sign in</button></form>`,
    persona: byName, right: { identifier: '[name=login]', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'a workspace that its author named account',
    html: `<form method="post"><label>Workspace <input name="account_name" value="acme"></label><label>Username <input name="f2"></label><label>Password ${P}</label><button>Sign in</button></form>`,
    persona: byName, right: { identifier: '[name=f2]', password: '#pw' }, app: { who: 'olive' },
  },
  {
    title: 'a trap field for robots that no person sees',
    html: `<form method="post"><div style="position:absolute;left:-9999px"><label>Email <input type="email" name="website_email" tabindex="-1"></label></div>
      <label>Email <input name="e" id="e"></label><label>Password ${P}</label><button>Sign in</button></form>`,
    right: { identifier: '#e', password: '#pw' }, app: { key: 'e' },
  },
  {
    title: 'fields that are read only until somebody clicks into them',
    html: `<form method="post"><label>Email <input name="e" id="e" readonly onfocus="this.removeAttribute('readonly')"></label><label>Password <input type="password" name="password" id="pw" readonly onfocus="this.removeAttribute('readonly')"></label><button>Sign in</button></form>`,
    right: { identifier: '#e', password: '#pw' },
  },
  {
    title: 'no form element, and the login drawn after a moment',
    html: `<div id="root">Loading</div><script>setTimeout(() => { root.innerHTML = '<div><h2>Welcome back</h2><div><input id="e" placeholder="Email"></div><div><input id="pw" type="password" placeholder="Password"></div><button>Log in</button></div><div><h2>Create an account</h2><input placeholder="Email"><input type="password" placeholder="Password"><button>Sign up</button></div>';
      root.querySelector('button').onclick = async () => { const r = await fetch('/login', { method: 'POST', body: new URLSearchParams({ e: e.value, password: pw.value }) }); if (r.redirected) location.href = '/home'; }; }, 700)</script>`,
    right: { identifier: '#e', password: '#pw' },
  },
];

for (const c of PAGES) {
  test(`signs in: ${c.title}`, async () => {
    const w = await watchSignIn({ respond: app(c.html, c.app), persona: c.persona ?? byMail, right: c.right });
    assert.ok(w.login.ok, w.login.detail);
    assert.deepEqual(w.cookies, ['sid']);
    onlyRight(w);
  });
}

test('gives the name first and the password on the next page', async () => {
  const respond = (q: Req): Res => {
    if (q.path === '/login') return { body: page('<h1>Sign in</h1><form action="/login/next" method="post"><label>Email or username <input name="id" id="id"></label><button>Next</button></form>') };
    if (q.path === '/login/next') return { body: page('<h1>Welcome</h1><form action="/enter" method="post"><p>owner@example.test</p><input type="hidden" name="id" value="owner@example.test"><label>Enter your password <input type="password" name="password" id="pw"></label><button>Next</button></form>') };
    return app('', { at: '/enter' })(q);
  };
  const w = await watchSignIn({ respond, persona: byMail, right: { identifier: '#id', password: '#pw' } });
  assert.ok(w.login.ok, w.login.detail);
  onlyRight(w, 'POST /enter');
});

test('does not set a password when the next page asks to choose one', async () => {
  const respond = (q: Req): Res => (q.path === '/login'
    ? { body: page('<h1>Log in or sign up</h1><form action="/next" method="post"><label>Email <input type="email" name="id" id="id"></label><button>Continue</button></form>', 'Log in') }
    : { body: page('<h1>Create your account</h1><form method="post"><label>Password <input type="password" name="password" autocomplete="new-password"></label><button>Continue</button></form>') });
  const w = await watchSignIn({ respond, persona: byMail, right: { identifier: '#id' }, timeoutMs: 1_000 });
  assert.equal(w.login.ok, false);
  assert.ok(!w.typed.some((t) => t.what === 'password'), JSON.stringify(w.typed));
  assert.match(w.login.detail, /never asked for a password/);
});

test('a next page that only marks its password as a new one gets none', async () => {
  const respond = (q: Req): Res => (q.path === '/login'
    ? { body: page('<h1>Log in</h1><form action="/next" method="post"><label>Email <input type="email" name="id" id="id"></label><button>Continue</button></form>') }
    : { body: page('<h1>Welcome</h1><form method="post"><label>Password <input type="password" name="password" autocomplete="new-password"></label><button>Continue</button></form>') });
  const w = await watchSignIn({ respond, persona: byMail, right: { identifier: '#id' }, timeoutMs: 1_000 });
  assert.equal(w.login.ok, false);
  assert.ok(!w.typed.some((t) => t.what === 'password'), JSON.stringify(w.typed));
});

test('a password field that turns into a plain one at the last moment gets nothing', async () => {
  const html = `<form method="post"><label>Email <input name="e" id="e"></label><label>Password ${P}</label><button>Sign in</button></form><script>
    const real = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'type');
    Object.defineProperty(pw, 'type', { get() { if (e.value) setTimeout(() => real.set.call(pw, 'text'), 0); return real.get.call(pw); } });</script>`;
  const w = await watchSignIn({ respond: app(html), persona: byMail, right: { identifier: '#e' } });
  assert.equal(w.login.blocked, true);
  assert.match(w.login.detail, /stopped hiding its text/);
  assert.ok(!w.typed.some((t) => t.what === 'password'), JSON.stringify(w.typed));
});

test('opens the dialog the login is in', async () => {
  const html = `<header><button onclick="d.showModal()">Log in</button><a href="/signup">Sign up</a></header><h1>Ship faster</h1>
    <dialog id="d" aria-label="Log in"><form method="post" action="/login"><label>Email <input name="e" id="e"></label><label>Password ${P}</label><button>Log in</button></form></dialog>`;
  const w = await watchSignIn({ respond: app(html, { at: '/', to: '/login' }), start: '/', persona: byMail, right: { identifier: '#e', password: '#pw' } });
  assert.ok(w.login.ok, w.login.detail);
  onlyRight(w);
});

const NOT_A_LOGIN: { title: string; html: string; says: RegExp }[] = [
  { title: 'only a sign up form', html: '<h1>Start here</h1><form method="post"><label>Email <input type="email" name="e"></label><label>Password <input type="password" name="password"></label><button>Create account</button></form>', says: /"Email", "Password" \(password\): it creates an account/ },
  { title: 'a password asked for twice', html: '<form method="post"><label>Email <input name="e"></label><label>Password <input type="password" name="a"></label><label>Repeat <input type="password" name="b"></label><button>Go</button></form>', says: /twice/ },
  { title: 'only a newsletter', html: '<form method="post"><input type="email" name="e" placeholder="Your email"><button>Subscribe</button></form>', says: /"Your email": it is for something else/ },
  { title: 'only a search box', html: '<form><input name="q" type="text" placeholder="Search"><button>Go</button></form>', says: /"Search": none of its fields asks who/ },
  { title: 'a page behind one shared password', html: '<p>This content is protected.</p><form method="post"><label>Password <input type="password" name="password"></label><input type="submit" value="Enter"></form>', says: /not for who is signing in/ },
  { title: 'a mail server to set up', html: '<h1>Setup</h1><form method="post"><label>SMTP host <input name="h"></label><label>Username <input name="u"></label><label>Password <input type="password" name="password"></label><button>Test connection</button></form>', says: /something else/ },
  { title: 'a printer to connect to', html: '<h1>Printer</h1><form method="post"><label>Username <input name="u"></label><label>Password <input type="password" name="password"></label><button>Connect</button></form>', says: /its button says "Connect"/ },
  { title: 'a password field that shows its text', html: '<h1>Sign in</h1><form method="post"><label>Email <input type="email" name="e"></label><label>Password <input type="text" name="password"></label><button>Sign in</button></form>', says: /more than who is signing in/ },
];
for (const c of NOT_A_LOGIN) {
  test(`types nothing: ${c.title}`, async () => {
    const respond = (q: Req): Res => (q.path === '/' ? { body: page(c.html) } : { status: 404, body: page('<h1>Not found</h1>') });
    const w = await watchSignIn({ respond, start: '/', persona: byName });
    assert.deepEqual(w.typed, []);
    assert.equal(w.login.ok, false);
    assert.equal(w.login.blocked, true);
    assert.match(w.login.detail, c.says);
  });
}

test('a refused password is the application\'s answer, although the page says account and settings', async () => {
  // The page says "invalid" before anybody typed anything, and that is not the answer.
  const html = `<form method="post"><label>Email <input name="e"></label><label>Password ${P}</label><button>Sign in</button></form><p>No account? See your settings on the dashboard. An invalid address is refused.</p>`;
  const w = await watchSignIn({ respond: app(html, { who: 'somebody@else.test' }), persona: byMail });
  assert.equal(w.login.ok, false);
  assert.equal(w.login.blocked, false);
  assert.match(w.login.detail, /refused by the application. It says "Invalid username or password"/);
});

test('what the page said before the form was sent is not the answer to it', async () => {
  const html = `<p>An invalid address is refused.</p><form method="post" onsubmit="event.preventDefault(); setTimeout(() => this.submit(), 600)"><label>Email <input name="e" id="e"></label><label>Password ${P}</label><button>Sign in</button></form>`;
  const w = await watchSignIn({ respond: app(html), persona: byMail, right: { identifier: '#e', password: '#pw' } });
  assert.ok(w.login.ok, w.login.detail);
  onlyRight(w);
});

test('a refusal in a language with no words here is still a refusal', async () => {
  const html = `<form method="post"><label>Email <input name="e"></label><label>Password ${P}</label><button>Sign in</button></form>`;
  const w = await watchSignIn({ respond: app(html, { who: 'x@y.test', refused: '<p>Vale kasutajanimi.</p>' }), persona: byMail });
  assert.equal(w.login.ok, false);
  assert.match(w.login.detail, /showed the form to sign in with again/);
});

test('a crash after the password is not a sign in', async () => {
  const html = `<form method="post"><label>Email <input name="e"></label><label>Password ${P}</label><button>Sign in</button></form>`;
  const respond = (q: Req): Res => (q.method === 'POST' ? { status: 500, body: page('<h1>Internal Server Error</h1>') } : app(html)(q));
  const w = await watchSignIn({ respond, persona: byMail });
  assert.equal(w.login.ok, false);
  assert.match(w.login.detail, /status 500/);
});

test('a page that asks for a code says which login to set', async () => {
  const html = `<form method="post"><label>Email <input name="e"></label><label>Password ${P}</label><button>Sign in</button></form>`;
  const respond = (q: Req): Res => (q.method === 'POST' ? { body: page('<h1>One more step</h1><form><label>Code <input name="otp" autocomplete="one-time-code"></label><button>Verify</button></form>') } : app(html)(q));
  const w = await watchSignIn({ respond, persona: byMail });
  assert.equal(w.login.blocked, true);
  assert.match(w.login.detail, /login: totp/);
});

test('two forms that sign in: the one for customers is used, and the report says so', async () => {
  const form = (h: string, to: string, id: string) => `<section><h2>${h}</h2><form action="${to}" method="post"><label>Email <input name="e"></label><label>Password <input type="password" name="password" id="${id}"></label><button>Sign in</button></form></section>`;
  const w = await watchSignIn({ respond: app(form('Staff', '/staff', 'no') + form('Customers', '/login', 'pw')), persona: byMail, right: { identifier: 'form[action="/login"] [name=e]', password: '#pw' } });
  assert.ok(w.login.ok, w.login.detail);
  assert.match(w.login.detail, /2 forms on the page sign in; the one used is "Customers"/);
  onlyRight(w);
});

test('a login in a frame of the same application, and never one in a frame from somewhere else', async () => {
  const form = '<h1>Sign in</h1><form method="post" action="/login" target="_top"><label>Email <input name="e" id="e"></label><label>Password <input type="password" name="password" id="pw"></label><button>Sign in</button></form>';
  const framed = (host: string) => (q: Req): Res => (q.path === '/frame' ? { body: page(form) }
    : q.method === 'GET' && q.path === '/login' ? { body: page(`<div id="f"></div><script>f.innerHTML = '<iframe width="600" height="400" src="http://${host}:' + location.port + '/frame"></iframe>'</script>`) }
      : app(form)(q));
  const own = await watchSignIn({ respond: framed('127.0.0.1'), persona: byMail, right: { identifier: '#e', password: '#pw' } });
  assert.ok(own.login.ok, own.login.detail);
  onlyRight(own);
  const other = await watchSignIn({ respond: framed('localhost'), persona: byMail });
  assert.equal(other.login.ok, false);
  assert.deepEqual(other.typed, []);
});

test('nothing is typed at a large provider, even when the application leads there', async () => {
  const at = (url: string) => new SignInForm({ url: () => url } as unknown as PWPage, () => 0, 'http://127.0.0.1:3000', []);
  assert.match(at('https://accounts.google.com/v3/signin').elsewhere() ?? '', /provider's own sign in page.*accounts\.google\.com is not the application/);
  assert.equal(at('http://127.0.0.1:3000/login').elsewhere(), undefined);
  assert.match(at('https://notgithub.com/login').elsewhere() ?? '', /^notgithub\.com is not the application/);
  assert.deepEqual(await at('https://github.com/login').find('password', { email: 'a@b.test' }, 0), []);
});

test('of two fields before the password the more trusted one is used, although the other is nearer', () => {
  const field = (at: number, f: Partial<SeenField>): SeenField => ({ at, type: 'text', autocomplete: '', name: '', id: '', label: '', placeholder: '', filled: false, single: false, ...f });
  const levels: Partial<SeenField>[] = [
    { autocomplete: 'username' }, { type: 'email' }, { name: 'user_login' }, { label: 'Username' }, { placeholder: 'Username' },
  ];
  for (let i = 0; i + 1 < levels.length; i++) {
    const seen: SeenPage = {
      path: '/login', title: '', groups: [{
        fields: [field(1, levels[i]!), field(2, levels[i + 1]!), field(3, { type: 'password' })],
        controls: [{ at: 4, text: 'Sign in', submits: true, to: '' }], to: 'http://127.0.0.1/login', meta: '', heading: '', prose: false, dialog: false, margin: false,
      }],
    };
    const c = choose(seen, 'password', { email: 'a@b.test' });
    assert.ok(isChoice(c));
    assert.equal(c.who?.at, 1, `level ${i}`);
  }
});

const mail = (m: Partial<Message>): Message => ({ seq: 1, at: '', provider: 'test', kind: 'email', to: [byMail.email], ...m });
const inboxWith = (m: Message) => ({ list: async () => [], issue: async () => m });

test('a mailed code: the address, the button that sends it, and the code on the next page', async () => {
  const sent: string[] = [];
  const respond = (q: Req): Res => {
    if (q.path === '/code' && q.form['code'] === '481920') return { status: 303, headers: { location: '/home', 'set-cookie': 'sid=1; Path=/' } };
    if (q.path === '/login' && q.method === 'POST') { sent.push(q.form['mail'] ?? ''); return { body: page('<h1>Check your mail</h1><form action="/code" method="post"><label>6 digit code <input name="code"></label><button>Verify</button></form>') }; }
    return app('<h1>Log in</h1><form method="post"><input name="mail" placeholder="name@work.com" type="email"><button>Continue</button></form>')(q);
  };
  const w = await watchSignIn({ respond, persona: { ...byMail, login: 'email_code' }, inbox: inboxWith(mail({ code: '481920' })) });
  assert.ok(w.login.ok, w.login.detail);
  assert.deepEqual(sent, [byMail.email]);
  assert.deepEqual(w.cookies, ['sid']);
  assert.ok(!w.typed.some((t) => t.what === 'password'));
});

test('a password and then a code from an authenticator', async () => {
  const totpSecret = 'JBSWY3DPEHPK3PXP';
  const respond = (q: Req): Res => {
    if (q.path === '/code') {
      const now = Date.now();
      return [now, now - 30_000].some((t) => totpCode(totpSecret, t) === q.form['otp'])
        ? { status: 303, headers: { location: '/home', 'set-cookie': 'sid=1; Path=/' } } : { body: page('Wrong') };
    }
    if (q.method === 'POST' && q.form['password'] === PASSWORD) return { body: page('<h1>Your account needs one more step</h1><form action="/code" method="post"><input name="otp" autocomplete="one-time-code"><button>Verify</button></form>') };
    return app(`<form method="post"><label>Username <input name="u"></label><label>Password ${P}</label><button>Log in</button></form>`)(q);
  };
  const w = await watchSignIn({ respond, persona: { ...byMail, login: 'totp', totpSecret }, right: { identifier: '[name=u]', password: '#pw' } });
  assert.ok(w.login.ok, w.login.detail);
  assert.deepEqual(w.cookies, ['sid']);
  onlyRight(w);
});

test('a code in six boxes, sent by the page after the last digit', async () => {
  const totpSecret = 'JBSWY3DPEHPK3PXP';
  const boxes = [1, 2, 3, 4, 5, 6].map((n) => `<input name="d${n}" maxlength="1" aria-label="Digit ${n}" oninput="this.nextElementSibling ? this.nextElementSibling.focus() : this.form.submit()">`).join('');
  const respond = (q: Req): Res => {
    if (q.path === '/code') {
      const typed = [1, 2, 3, 4, 5, 6].map((n) => q.form[`d${n}`]).join('');
      return [0, 30_000].some((d) => totpCode(totpSecret, Date.now() - d) === typed) ? { status: 303, headers: { location: '/home', 'set-cookie': 'sid=1; Path=/' } } : { body: page('Wrong') };
    }
    if (q.method === 'POST' && q.form['password'] === PASSWORD) return { body: page(`<h1>Two-factor authentication</h1><form action="/code" method="post">${boxes}</form>`) };
    return app(`<form method="post"><label>Username <input name="u"></label><label>Password ${P}</label><button>Log in</button></form>`)(q);
  };
  const w = await watchSignIn({ respond, persona: { ...byMail, login: 'totp', totpSecret } });
  assert.ok(w.login.ok, w.login.detail);
  assert.deepEqual(w.cookies, ['sid']);
});

test('only a control that opens this application\'s own form is pressed to get to it', () => {
  for (const yes of ['Log in', 'Sign in', 'Sign in with email', 'Use password instead', 'Anmelden', 'Se connecter', 'ログイン', '密码登录', '登 录', 'Log in to your account']) assert.ok(opensForm(yes), yes);
  for (const no of ['Sign in with Google', 'Log in with SSO', 'Sign up', 'Log in or sign up', 'Subscribe', 'Forgot password?', '短信登录', '微信登录', 'Delete account', 'Pricing', '']) assert.ok(!opensForm(no), no);
});
