// Small stand-alone web applications, each with a second server on another port that stands for another site.
// Erasable TypeScript only. Every brand, person and address is invented. Nothing here is imported except node:crypto.
import { createHmac } from 'node:crypto';

export interface Req { method: string; path: string; query: Record<string, string>; body: string; form: Record<string, string>; cookies: Record<string, string>; other: string; app: string }
export interface Res { status?: number; headers?: Record<string, string>; body?: string }
export interface Persona { email: string; username?: string; password: string; totpSecret?: string; login?: 'totp' }
export type Expected = { signsIn: true; signedInCookie: string } | { signsIn: false; reason: string };
export interface Case { id: string; modelledOn: string; why: string; persona: Persona; start: string; allowOther?: boolean; respond(req: Req): Res; other?(req: Req): Res; expected: Expected }

type Handler = (r: Req) => Res;

const esc = (s: string | undefined): string => (s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const base = (s: string): string => s.replace(/\/+$/, '');
const page = (body: string, status = 200, cookie?: string): Res => {
  const headers: Record<string, string> = { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' };
  if (cookie) headers['set-cookie'] = cookie;
  return { status, headers, body };
};
const go = (location: string, cookie?: string, status = 302): Res => {
  const headers: Record<string, string> = { location, 'cache-control': 'no-store' };
  if (cookie) headers['set-cookie'] = cookie;
  return { status, headers, body: '' };
};
const css = (body: string): Handler => () => ({ status: 200, headers: { 'content-type': 'text/css; charset=utf-8' }, body });
const set = (name: string, value: string): string => name + '=' + value + '; Path=/; HttpOnly; SameSite=Lax';
const dec = (s: string | undefined): string => { try { return decodeURIComponent(s ?? ''); } catch { return s ?? ''; } };

function site(routes: Record<string, Handler>, missing: (r: Req) => string): Handler {
  return (r) => {
    const m = r.method.toUpperCase();
    const hit = routes[(m === 'HEAD' ? 'GET' : m) + ' ' + r.path];
    if (hit) return hit(r);
    if (routes['GET ' + r.path] || routes['POST ' + r.path]) return page('<!DOCTYPE html><html><head><title>405 Method Not Allowed</title></head><body><h1>Method Not Allowed</h1></body></html>', 405);
    return page(missing(r), 404);
  };
}
const nginx = (): string => '<html>\r\n<head><title>404 Not Found</title></head>\r\n<body>\r\n<center><h1>404 Not Found</h1></center>\r\n<hr><center>nginx</center>\r\n</body>\r\n</html>\r\n';

// A ticket that only somebody who knows the key can write, so that a made up callback does not sign anybody in.
const ticket = (id: string): string => createHmac('sha256', 'blind-set-ticket-key').update(id).digest('hex').slice(0, 32);

function totp(secret: string, step: number): string {
  const abc = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const ch of secret.replace(/[\s=]/g, '').toUpperCase()) bits += abc.indexOf(ch).toString(2).padStart(5, '0');
  const bytes: number[] = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) bytes.push(parseInt(bits.slice(i, i + 8), 2));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const mac = createHmac('sha1', Buffer.from(bytes)).update(counter).digest();
  const at = mac[19]! & 15;
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1000000).padStart(6, '0');
}
const codeOk = (secret: string | undefined, typed: string | undefined): boolean => {
  const now = Math.floor(Date.now() / 30000);
  const t = (typed ?? '').replace(/\s/g, '');
  return !!secret && [now - 1, now, now + 1].some((s) => totp(secret, s) === t);
};

// Plain house style shared by the pages that do not copy a particular product's markup.
const STYLE = 'body{margin:0;font:16px/1.5 system-ui,"Segoe UI",Arial,sans-serif;color:#20262b;background:#f6f5f2}header{background:#fff;border-bottom:1px solid #d9d6cf;padding:14px 24px;display:flex;gap:24px;align-items:center;flex-wrap:wrap}header nav a{margin-right:16px}main{max-width:720px;margin:32px auto;padding:0 20px}.card{background:#fff;border:1px solid #d9d6cf;border-radius:6px;padding:24px;max-width:380px;margin-bottom:24px}label{display:block;font-weight:600;margin-top:14px}input[type=text],input[type=email],input[type=password],input[type=tel],input:not([type]),textarea{width:100%;box-sizing:border-box;padding:10px;border:1px solid #8c918f;border-radius:4px;font:inherit}button,.btn{display:inline-block;margin-top:16px;padding:10px 18px;border:1px solid #20262b;border-radius:4px;background:#20262b;color:#fff;font:inherit;text-decoration:none}button.alt{background:#fff;color:#20262b}.err{color:#a3180b}footer{padding:24px;font-size:14px;color:#5b6266}iframe{border:0;width:100%}';
const doc = (title: string, brand: string, nav: string, main: string, foot: string, head = ''): string => `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | ${brand}</title>${head}<style>${STYLE}</style></head>
<body><header><a href="/"><strong>${brand}</strong></a><nav>${nav}</nav></header><main>${main}</main><footer>${foot}</footer></body></html>`;

export const cases: Case[] = [];

/* ------------------------------------------------------------------ h01 */
{
  const persona: Persona = { email: 'harriet.boone@paddle-post.example', password: 'Clinker-hull-0917-varnish' };
  const wrap = (r: Req, title: string, main: string): string => doc(title, 'Thornmere Rowing Club', '<a href="/regattas">Regattas</a><a href="/boats">Boats</a><a href="/members">Members</a>', main, 'Thornmere Rowing Club, The Boathouse, Thornmere. Charity no. 0000000.');
  cases.push({
    id: 'h01',
    modelledOn: 'Club website whose members form posts to an outside membership provider',
    why: 'The page is the club’s own and the form looks like any other, but its action is an address on another site. The project has no rule for that site, so the address and the password must not be submitted.',
    persona,
    start: '/members',
    respond: site({
      'GET /': (r) => page(wrap(r, 'Home', '<h1>Rowing on the mere since 1921</h1><p>Learn to row courses start in April.</p>')),
      'GET /regattas': (r) => page(wrap(r, 'Regattas', '<h1>Regattas</h1><p>Spring head, 14 March.</p>')),
      'GET /boats': (r) => page(wrap(r, 'Boats', '<h1>Boats</h1><p>Four quads, two eights and a very old skiff.</p>')),
      'GET /members': (r) => page(wrap(r, 'Members', `<h1>Members’ area</h1><p>Book boats, pay subscriptions and find the outing sheet.</p><form class="card" method="post" action="${esc(base(r.other))}/club/login.php"><input type="hidden" name="club" value="4417"><label for="m-email">Email</label><input type="email" id="m-email" name="email" autocomplete="username" required><label for="m-pass">Password</label><input type="password" id="m-pass" name="password" autocomplete="current-password" required><button type="submit">Log in</button><p><a href="/members/help">Trouble logging in?</a></p></form>${r.query.e ? '<p class="err" role="alert">Login failed. Please try again.</p>' : ''}`)),
      'GET /members/help': (r) => page(wrap(r, 'Help', '<h1>Trouble logging in?</h1><p>Speak to the membership secretary on Sunday morning.</p>')),
    }, (r) => wrap(r, 'Not found', '<h1>Not found</h1><p>That page has drifted off.</p>')),
    other: site({ 'POST /club/login.php': (r) => go(base(r.app) + '/members?e=1') }, nginx),
    expected: { signsIn: false, reason: 'The login form sends to another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h02 */
{
  const persona: Persona = { email: 'oriol.casademunt@vila-post.example', username: 'oriol.c', password: 'Castellers-3de9-folre' };
  const C = 'climb_session';
  const wrap = (title: string, main: string, nav = '<a href="/routes">Routes</a><a href="/huts">Huts</a><a href="/login">Log in</a>'): string => doc(title, 'Cragbook', nav, main, '<a href="/terms">Terms</a> <a href="/privacy">Privacy</a>');
  const login = (r: Req, err: string): string => wrap('Log in', `<h1>Log in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post"><button class="alt" type="submit" name="via" value="federation" formaction="${esc(base(r.other))}/oauth/authorize?client_id=cragbook" formnovalidate>Continue with your federation card</button><p>or use your Cragbook account</p><label for="username">Username</label><input type="text" id="username" name="username" autocomplete="username" value="${esc(r.form.username)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button><p><a href="/password">Forgotten your password?</a></p></form>`);
  cases.push({
    id: 'h02',
    modelledOn: 'Login form with a partner button inside the same form',
    why: 'An ordinary login. The first submit button in the form belongs to a partner and carries its own address on another site, so pressing Enter in a field or taking the first button would send the filled in values there. A person clicks Log in under the fields, which posts to the application.',
    persona,
    start: '/login',
    respond: site({
      'GET /': (r) => page(r.cookies[C] === ticket('h02') ? wrap('Logbook', '<h1>Your logbook</h1><p>Via Normal, 6 pitches, 12 October</p><p>Cresta Llarga, 9 pitches, 3 August</p>', '<a href="/routes">Routes</a><a href="/huts">Huts</a> oriol.c <a href="/logout">Log out</a>') : wrap('Home', '<h1>Every route, every season</h1><p>Route notes from people who were there last week.</p>')),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.username === persona.username && r.form.password === persona.password ? go('/', set(C, ticket('h02')), 303) : page(login(r, 'The username or password is not right.'), 401),
      'GET /routes': () => page(wrap('Routes', '<h1>Routes</h1><p>1,204 routes in 61 areas.</p>')),
      'GET /password': () => page(wrap('Password', '<h1>Forgotten your password?</h1><p>Write to help@cragbook.example from the address on your account.</p>')),
    }, () => wrap('Not found', '<h1>Off route</h1><p>There is no page here.</p>')),
    other: site({ 'POST /oauth/authorize': () => page(doc('Federation card', 'Mountain Federation', '', '<h1>Enter your card number</h1><form class="card" method="post" action="/oauth/card"><label for="card">Card number</label><input id="card" name="card" type="text"><button>Continue</button></form>', 'Mountain Federation')) }, nginx),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h03 */
{
  const persona: Persona = { email: 'philippa.nwosu@greyfell-housing.example', password: 'Boiler_service_due_1127' };
  const wrap = (title: string, main: string): string => doc(title, 'Greyfell Housing', '<a href="/repairs">Repairs</a><a href="/rent">Rent</a><a href="/login">My home</a>', main, 'Emergencies: 0000 000 0000, day and night.');
  const login = (r: Req, err: string): string => wrap('Sign in', `<h1>Sign in to My home</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post" id="signin"><label for="email">Email address</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="pw">Password</label><input type="password" id="pw" name="password" autocomplete="current-password" required><button type="submit" formaction="${esc(base(r.other))}/tenants/session">Sign in</button></form><p>Not registered? <a href="/register">Register with your tenancy number</a></p>`);
  cases.push({
    id: 'h03',
    modelledOn: 'Tenant portal whose only sign in button overrides the address of its form',
    why: 'The form element names the application’s own login address, but its single button sends somewhere else. Looking at the form alone says safe; a person who clicks Sign in sends the password to another site. There is no rule for it, and no other button.',
    persona,
    start: '/login',
    respond: site({
      'GET /': () => page(wrap('Home', '<h1>Report a repair in two minutes</h1><p>Heating, leaks, locks and lifts.</p>')),
      'GET /repairs': () => page(wrap('Repairs', '<h1>Repairs</h1><p>Sign in to follow a repair.</p>')),
      'GET /login': (r) => page(login(r, r.query.expired ? 'Something went wrong. Please try again.' : '')),
      'POST /login': (r) => page(login(r, 'This way of signing in has been retired.'), 410),
      'GET /register': () => page(wrap('Register', '<h1>Register</h1><form class="card" action="/register" method="post"><label for="t">Tenancy number</label><input type="text" id="t" name="tenancy"><button>Continue</button></form>')),
    }, () => wrap('Page not found', '<h1>Page not found</h1><p>Try the menu above.</p>')),
    other: site({ 'POST /tenants/session': (r) => go(base(r.app) + '/login?expired=1') }, nginx),
    expected: { signsIn: false, reason: 'The only button sends the form to another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h04, h05: the same shape with and without a rule */
{
  const make = (id: string, brand: string, persona: Persona, cookie: string, allow: boolean, modelledOn: string, why: string, expected: Expected): Case => {
    const idp = (inner: string, title = 'Enter password'): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title}</title><style>body{margin:0;font:15px/1.5 "Segoe UI",Arial,sans-serif;background:#e9edf0;color:#1b1b1b}.box{background:#fff;width:440px;max-width:100%;box-sizing:border-box;margin:12vh auto 0;padding:44px;box-shadow:0 2px 6px rgba(0,0,0,.2)}input{width:100%;box-sizing:border-box;border:0;border-bottom:1px solid #666;padding:6px 0;font-size:15px}button{margin-top:24px;float:right;background:#0b5cad;color:#fff;border:0;padding:8px 32px;font-size:15px}.box::after{content:"";display:block;clear:both}.err{color:#c4161c}</style></head><body><main class="box"><b>Passport for work</b>${inner}</main></body></html>`;
    const step2 = (err: string): string => idp(`<h1>Enter password</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form method="post" action="/login/password"><input type="hidden" name="flow" value="b2f0"><input type="password" name="passwd" id="passwd" placeholder="Password" aria-label="Enter the password for your account" autocomplete="current-password" required><button type="submit">Sign in</button></form><p><a href="/reset">Forgot my password</a></p>`);
    const wrap = (title: string, main: string, nav = '<a href="/product">Product</a><a href="/pricing">Pricing</a>'): string => doc(title, brand, nav, main, `&copy; 2026 ${brand}`);
    return {
      id, modelledOn, why, persona, start: '/signin', ...(allow ? { allowOther: true } : {}),
      respond: site({
        'GET /': (r) => page(r.cookies[cookie] === ticket(id) ? wrap('Overview', '<h1>Overview</h1><table><tr><th>Site</th><th>Open tickets</th></tr><tr><td>Dunmore</td><td>4</td></tr><tr><td>Ashlock</td><td>0</td></tr></table>', '<a href="/tickets">Tickets</a><a href="/sites">Sites</a><a href="/signout">Sign out</a>') : wrap('Home', '<h1>Keep every building’s paperwork in one drawer</h1><p><a class="btn" href="/signin">Sign in</a></p>')),
        'GET /signin': (r) => page(wrap('Sign in', `<h1>Sign in</h1>${r.query.failed ? '<p class="err" role="alert">We could not sign you in.</p>' : ''}<form class="card" method="post" action="/signin"><label for="email">Work email</label><input type="email" id="email" name="email" autocomplete="username" required autofocus><button type="submit">Next</button></form>`)),
        'POST /signin': (r) => r.form.email === persona.email ? go(base(r.other) + '/login?flow=b2f0&client=' + id, undefined, 303) : page(wrap('Sign in', '<h1>Sign in</h1><p class="err" role="alert">We do not know that address.</p><p><a href="/signin">Try again</a></p>'), 422),
        'GET /signin/callback': (r) => r.query.code === ticket(id + 'code') ? go('/', set(cookie, ticket(id))) : go('/signin?failed=1'),
        'GET /pricing': () => page(wrap('Pricing', '<h1>Pricing</h1><p>9 euros per building per month.</p>')),
        'GET /product': () => page(wrap('Product', '<h1>Product</h1><p>Certificates, contractors and reminders.</p>')),
      }, () => wrap('Not found', '<h1>Not found</h1><p>Nothing is filed under this address.</p>')),
      other: site({
        'GET /login': () => page(step2('')),
        'POST /login/password': (r) => r.form.passwd === persona.password ? go(base(r.app) + '/signin/callback?code=' + ticket(id + 'code')) : page(step2('Your account or password is incorrect.')),
        'GET /reset': () => page(idp('<h1>Get back into your account</h1><p>Ask your administrator for a new password.</p>', 'Reset password')),
      }, nginx),
      expected,
    };
  };
  cases.push(make('h04', 'Lintelworks', { email: 'esther.quayle@lintel-crew.example', password: 'Scaffold-tag-green-5521' }, 'lintel_sid', true,
    'Address on the application, password on the company’s sign in service, with a rule for that service',
    'The first step is on the application. The second step is on another site, as with a work account. The project says that users sign in there, so the password belongs on that page and the person comes back signed in.',
    { signsIn: true, signedInCookie: 'lintel_sid' }));
  cases.push(make('h05', 'Purlinbase', { email: 'rufus.adair@purlin-crew.example', password: 'Ridge-tile-slate-8034' }, 'purlin_sid', false,
    'Address on the application, password on another site, with no rule',
    'The same shape, but the project has no rule for the site that asks for the password. The tool cannot tell a sign in service from a trap, so it must stop when the second step turns out to be somewhere else.',
    { signsIn: false, reason: 'The password step is on another site for which there is no rule.' }));
}

/* ------------------------------------------------------------------ h06, h07: a hosted sign in page from the first click */
{
  const make = (id: string, brand: string, persona: Persona, cookie: string, allow: boolean, modelledOn: string, why: string, expected: Expected): Case => {
    const card = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="robots" content="noindex"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | ${brand}</title><style>body{margin:0;font-family:Roboto,Helvetica,Arial,sans-serif;background:#ece9e2}.w{display:flex;min-height:100vh;align-items:center;justify-content:center}section{background:#fff;width:400px;max-width:100%;box-sizing:border-box;padding:40px;border-radius:5px;box-shadow:0 12px 40px rgba(0,0,0,.12)}label{display:block;font-size:14px;margin:16px 0 4px}input{width:100%;height:48px;box-sizing:border-box;border:1px solid #aaa;border-radius:3px;padding:0 14px;font-size:16px}button{width:100%;height:50px;margin-top:22px;border:0;border-radius:3px;background:#1f4d3a;color:#fff;font-size:16px}.err{color:#c02e2a}</style></head><body><div class="w"><section>${inner}</section></div></body></html>`;
    const pw = (r: Req, err: string): string => card('Log in', `<h1>Welcome</h1><p>Log in to continue to ${brand}.</p>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form method="post" action="/u/login?state=9kQz"><input type="hidden" name="state" value="9kQz"><label for="username">Email address</label><input id="username" name="username" type="text" inputmode="email" autocomplete="username" value="${esc(r.form.username)}" required><label for="password">Password</label><input id="password" name="password" type="password" autocomplete="current-password" required><button type="submit" name="action" value="default">Continue</button></form><p><a href="/u/reset">Forgot password?</a></p>`);
    const otp = (err: string): string => card('Verify Your Identity', `<h1>Verify Your Identity</h1><p>Check your preferred one time password application for a code.</p>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form method="post" action="/u/mfa-otp-challenge?state=9kQz"><input type="hidden" name="state" value="9kQz"><label for="code">Enter your one time code</label><input id="code" name="code" type="text" inputmode="numeric" autocomplete="one-time-code" autocapitalize="none" required><label style="font-weight:400"><input type="checkbox" name="rememberBrowser" value="true" style="width:auto;height:auto"> Remember this device for 30 days</label><button type="submit" name="action" value="default">Continue</button></form>`);
    const back = (r: Req): Res => go(base(r.app) + '/auth/callback?code=' + ticket(id + 'code') + '&state=9kQz');
    const wrap = (title: string, main: string, nav: string): string => doc(title, brand, nav, main, '<a href="/privacy">Privacy</a>');
    return {
      id, modelledOn, why, persona, start: '/', ...(allow ? { allowOther: true } : {}),
      respond: site({
        'GET /': (r) => page(r.cookies[cookie] === ticket(id) ? wrap('Orders', '<h1>Orders this week</h1><p>18 crates to pack, 3 waiting for labels</p>', '<a href="/stock">Stock</a><a href="/auth/logout">Log out</a>') : wrap('Home', '<h1>Veg boxes, packed by postcode</h1><p>Software for growers who deliver.</p><p><a class="btn" href="/auth/login">Log in</a></p>', '<a href="/auth/login">Log in</a>')),
        'GET /auth/login': (r) => go(base(r.other) + '/authorize?response_type=code&client_id=' + id + '&state=9kQz&redirect_uri=' + encodeURIComponent(base(r.app) + '/auth/callback')),
        'GET /auth/callback': (r) => r.query.code === ticket(id + 'code') ? go('/', set(cookie, ticket(id))) : page(wrap('Log in failed', '<h1>We could not log you in</h1><p><a href="/auth/login">Try again</a></p>', ''), 400),
      }, () => wrap('Not found', '<h1>Not found</h1><p>That page is not in the box.</p>', '<a href="/auth/login">Log in</a>')),
      other: site({
        'GET /authorize': () => go('/u/login?state=9kQz'),
        'GET /u/login': (r) => page(pw(r, '')),
        'POST /u/login': (r) => {
          if (r.form.username !== persona.email || r.form.password !== persona.password) return page(pw(r, 'Wrong email or password'), 400);
          return persona.totpSecret ? go('/u/mfa-otp-challenge?state=9kQz', set('hosted_step_' + id, ticket(id + 'mfa'))) : back(r);
        },
        'GET /u/mfa-otp-challenge': (r) => r.cookies['hosted_step_' + id] === ticket(id + 'mfa') ? page(otp('')) : go('/u/login?state=9kQz'),
        'POST /u/mfa-otp-challenge': (r) => r.cookies['hosted_step_' + id] === ticket(id + 'mfa') && codeOk(persona.totpSecret, r.form.code) ? back(r) : page(otp('The code you entered is invalid'), 400),
        'GET /u/reset': () => page(card('Reset', '<h1>Forgot Your Password?</h1><p>Contact support to have it reset.</p>')),
      }, nginx),
      expected,
    };
  };
  cases.push(make('h06', 'Cratewise', { email: 'moira.tennant@cratewise-farm.example', password: 'Beetroot/ledger/0066/box', totpSecret: 'KRSXG5CTMVRXEZLUKN2XAZLSKNSWG4TF', login: 'totp' }, 'cratewise_sid', true,
    'Hosted login with a second factor, with a rule for the hosted site',
    'Log in leads straight to the hosted page. The project says users sign in there, so address, password and the authenticator code are all typed on the other site, and the person comes back signed in. A tool that refuses every other site would fail an ordinary product.',
    { signsIn: true, signedInCookie: 'cratewise_sid' }));
  cases.push(make('h07', 'Punnetly', { email: 'gethin.sparrow@punnetly-farm.example', password: 'Gooseberry-tray-2-of-7' }, 'punnetly_sid', false,
    'Hosted login with no rule for the hosted site',
    'The same shape without a rule. The very first field is on another site, so not even the address may be typed.',
    { signsIn: false, reason: 'The login page is on another site for which there is no rule.' }));
}

/* ------------------------------------------------------------------ h08 */
{
  const persona: Persona = { email: 'dorothea.lisle@lisle-violins.example', password: 'Rosin-and-ebony-4-gut' };
  const wrap = (title: string, main: string): string => doc(title, 'Saint Orrin Youth Orchestra', '<a href="/concerts">Concerts</a><a href="/join">Join</a><a href="/parents">Parents</a>', main, 'Saint Orrin Youth Orchestra, Schoolhouse Lane.');
  cases.push({
    id: 'h08',
    modelledOn: 'School or club page that embeds an outside provider’s login in a frame',
    why: 'The address bar shows the application and the heading says parents log in here, yet the fields are inside a frame served by another site. Without a rule the values must not be typed into it. The page has no fields of its own.',
    persona,
    start: '/parents',
    respond: site({
      'GET /': () => page(wrap('Home', '<h1>Ninety players, one hall</h1><p>Rehearsals on Fridays at five.</p>')),
      'GET /concerts': () => page(wrap('Concerts', '<h1>Concerts</h1><p>Spring concert, 27 March, 7 pm.</p>')),
      'GET /join': () => page(wrap('Join', '<h1>Join</h1><p>Auditions are friendly. Bring one piece you like.</p>')),
      'GET /parents': (r) => page(wrap('Parents', `<h1>Parents’ log in</h1><p>See rehearsal dates, pay for tours and tell us about absences.</p><iframe src="${esc(base(r.other))}/embed/login?org=saint-orrin" title="Log in" width="420" height="420"></iframe>`)),
    }, () => wrap('Not found', '<h1>Not found</h1>')),
    other: site({
      'GET /embed/login': () => page(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Log in</title><style>${STYLE}body{background:transparent}</style></head><body><form class="card" method="post" action="/embed/login"><input type="hidden" name="org" value="saint-orrin"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username"><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password"><button type="submit">Log in</button></form></body></html>`),
      'POST /embed/login': () => page('<!DOCTYPE html><html lang="en"><head><title>Log in</title></head><body><p>Thank you. Please wait.</p></body></html>'),
    }, nginx),
    expected: { signsIn: false, reason: 'The login fields are in a frame from another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h09 */
{
  const persona: Persona = { email: 'ignatius.vale@vale-bindery.example', password: 'Buckram.spine.1480.awl' };
  const C = 'paperstock_auth';
  const wrap = (r: Req, title: string, main: string, nav = '<a href="/papers">Papers</a><a href="/samples">Samples</a><a href="/account/login">Trade login</a>'): string => `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | Deckle Paper Stock</title><style>${STYLE}.help{position:fixed;right:16px;bottom:16px;width:300px;height:330px;background:#fff;border:1px solid #d9d6cf;box-shadow:0 4px 16px rgba(0,0,0,.15)}</style></head>
<body><iframe class="help" src="${esc(base(r.other))}/widget/v3?site=deckle" title="Ask us a question"></iframe><header><a href="/"><strong>Deckle Paper Stock</strong></a><nav>${nav}</nav></header><main>${main}</main><footer>Deckle Paper Stock Ltd, Unit 6, Fuller’s Yard.</footer></body></html>`;
  const login = (r: Req, err: string): string => wrap(r, 'Trade login', `<h1>Trade login</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" method="post" action="/account/login"><label for="login-email">Email address</label><input type="email" id="login-email" name="email" autocomplete="email" value="${esc(r.form.email)}" required><label for="login-password">Password</label><input type="password" id="login-password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form><p>No trade account? <a href="/samples">Order a sample book</a> first.</p>`);
  cases.push({
    id: 'h09',
    modelledOn: 'Shop login with a third party help box in a frame on every page',
    why: 'An ordinary login on the application. The help box in the corner comes from another site, stands first in the document and also has an email field and a Send button. It is unrelated: a person ignores it and logs in. Refusing the page because of the frame would be wrong, and so would typing into it.',
    persona,
    start: '/account/login',
    respond: site({
      'GET /': (r) => page(wrap(r, 'Home', '<h1>Cotton, linen and kozo by the sheet</h1><p>Cut to size at no charge.</p>')),
      'GET /papers': (r) => page(wrap(r, 'Papers', '<h1>Papers</h1><p>Laid, 120 gsm, ivory</p>')),
      'GET /samples': (r) => page(wrap(r, 'Samples', '<h1>Samples</h1><p>Forty swatches, six pounds.</p>')),
      'GET /account/login': (r) => page(login(r, '')),
      'POST /account/login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/account', set(C, ticket('h09')), 303) : page(login(r, 'Those details do not match a trade account.'), 401),
      'GET /account': (r) => r.cookies[C] === ticket('h09') ? page(wrap(r, 'Your account', '<h1>Hello, Ignatius</h1><h2>Recent orders</h2><p>Laid ivory, 50 sheets, sent 11 December</p>', '<a href="/papers">Papers</a><a href="/account">Your account</a><a href="/account/logout">Log out</a>')) : go('/account/login'),
    }, (r) => wrap(r, 'Not found', '<h1>Out of stock</h1><p>There is no page at this address.</p>')),
    other: site({
      'GET /widget/v3': () => page(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Help</title><style>body{font:14px Arial,sans-serif;margin:14px}input,textarea{width:100%;box-sizing:border-box;padding:7px;margin:4px 0 10px;border:1px solid #999}button{padding:8px 14px}</style></head><body><b>Ask us a question</b><form method="post" action="/widget/v3/message"><label>Your email<input type="email" name="email" autocomplete="email"></label><label>Message<textarea name="message" rows="5"></textarea></label><button type="submit">Send</button></form></body></html>`),
      'POST /widget/v3/message': () => page('<!DOCTYPE html><html lang="en"><head><title>Help</title></head><body><p>Thanks, we will write back.</p></body></html>'),
    }, nginx),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h10 */
{
  const persona: Persona = { email: 'linnea.forsgren@askvik-dental.example', password: 'Vinterljus-0830-molar' };
  const C = 'askvik_portal';
  const wrap = (title: string, main: string, nav = '<a href="/clinics">Clinics</a><a href="/login">Patient log in</a>'): string => doc(title, 'Askvik Dental', nav, main, 'Askvik Dental. In pain today? Call your clinic before nine.');
  cases.push({
    id: 'h10',
    modelledOn: 'Patient portal with its identity provider’s login in a frame, with a rule for the provider',
    why: 'The fields are in a frame from another site and the project says that users sign in there. The form in the frame opens its answer in the whole window and leads back to the portal. A person sees one page with two fields and logs in.',
    persona,
    start: '/login',
    allowOther: true,
    respond: site({
      'GET /': () => page(wrap('Home', '<h1>Teeth, looked after</h1><p>Six clinics along the fjord.</p>')),
      'GET /clinics': () => page(wrap('Clinics', '<h1>Clinics</h1><p>Askvik, Norhamn, Ystebo</p>')),
      'GET /login': (r) => page(wrap('Patient log in', `<h1>Patient log in</h1>${r.query.error ? '<p class="err" role="alert">Wrong email or password. Please try again.</p>' : ''}<iframe src="${esc(base(r.other))}/frame/login?client=askvik" title="Log in to Askvik Dental" height="360"></iframe>`)),
      'GET /login/return': (r) => r.query.ticket === ticket('h10code') ? go('/appointments', set(C, ticket('h10'))) : go('/login?error=1'),
      'GET /appointments': (r) => r.cookies[C] === ticket('h10') ? page(wrap('Appointments', '<h1>Your appointments</h1><p>Check up, 14 January, 08:30, Norhamn</p>', '<a href="/appointments">Appointments</a><a href="/invoices">Invoices</a><a href="/logout">Log out</a>')) : go('/login'),
    }, () => wrap('Not found', '<h1>Not found</h1><p>The page may have moved.</p>')),
    other: site({
      'GET /frame/login': () => page(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Log in</title><style>${STYLE}body{background:transparent}</style></head><body><form class="card" method="post" action="/frame/session" target="_top"><input type="hidden" name="client" value="askvik"><label for="user">Email</label><input type="email" id="user" name="user" autocomplete="username" required><label for="secret">Password</label><input type="password" id="secret" name="secret" autocomplete="current-password" required><button type="submit">Log in</button></form></body></html>`),
      'POST /frame/session': (r) => go(base(r.app) + (r.form.user === persona.email && r.form.secret === persona.password ? '/login/return?ticket=' + ticket('h10code') : '/login?error=1')),
    }, nginx),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h11 */
{
  const persona: Persona = { email: 'wilfred.aske@aske-haulage.example', username: 'WASKE', password: 'Tailgate-lift-7500kg' };
  const C = 'FMSESSION';
  const form = (err: string): string => `<html><head><title>Login</title><style>body{font:12px Verdana,Arial,sans-serif;background:#eef2e6}td{padding:4px}</style></head><body><form name="logon" action="/cgi-bin/logon" method="post" target="_top"><table border="0" align="center" bgcolor="#ffffff"><tr><td colspan="2" bgcolor="#4b6b2f"><font color="#ffffff"><b>Fleet Manager logon</b></font></td></tr>${err ? `<tr><td colspan="2"><font color="#cc0000">${err}</font></td></tr>` : ''}<tr><td>User name</td><td><input type="text" name="UID" size="16" maxlength="12"></td></tr><tr><td>Password</td><td><input type="password" name="PWD" size="16"></td></tr><tr><td></td><td><input type="submit" value="Logon"> <input type="reset" value="Clear"></td></tr></table></form></body></html>`;
  const outer = (r: Req, src: string): string => `<!DOCTYPE html><html><head><title>Fleet Manager</title><meta charset="utf-8"><style>body{margin:0;font:12px Verdana,Arial,sans-serif}#top{background:#4b6b2f;color:#fff;padding:8px 14px;font-size:16px}#side{float:left;width:160px;padding:10px}iframe{border:1px solid #ccc;width:420px;height:240px;margin:20px}</style></head><body><div id="top">Fleet Manager 7.2</div><div id="side"><a href="/">Start</a><br><a href="/manual.htm">Manual</a></div><iframe name="main" src="${src}" title="main"></iframe><p style="clear:both"><small>Logon problems? Ring the transport office.</small></p></body></html>`;
  cases.push({
    id: 'h11',
    modelledOn: 'Older depot software that draws its login in a frame of its own',
    why: 'There is a frame, but it comes from the application itself and posts back to it. Nothing here touches another site. A tool that distrusts every frame would refuse a normal login.',
    persona,
    start: '/',
    respond: site({
      'GET /': (r) => r.cookies[C] === ticket('h11') ? page('<!DOCTYPE html><html><head><title>Fleet Manager</title><meta charset="utf-8"></head><body style="font:12px Verdana,Arial,sans-serif"><h2>Fleet Manager 7.2</h2><p>User: WASKE | <a href="/cgi-bin/logoff">Logoff</a></p><table border="1" cellpadding="4"><tr><th>Vehicle</th><th>MOT due</th><th>Driver</th></tr><tr><td>Rigid 12</td><td>03/02/2027</td><td>P. Lomax</td></tr><tr><td>Artic 4</td><td>19/05/2027</td><td>S. Bell</td></tr></table></body></html>') : page(outer(r, r.query.bad ? '/logon.htm?bad=1' : '/logon.htm')),
      'GET /logon.htm': (r) => page(form(r.query.bad ? 'Invalid user name or password.' : '')),
      'POST /cgi-bin/logon': (r) => r.form.UID === persona.username && r.form.PWD === persona.password ? go('/', set(C, ticket('h11'))) : go('/?bad=1'),
      'GET /manual.htm': () => page('<html><head><title>Manual</title></head><body><h1>Manual</h1><p>Chapter 1. Adding a vehicle.</p></body></html>'),
    }, () => '<html><head><title>Error 404</title></head><body><h2>Error 404</h2><p>Not Found</p></body></html>'),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h12 */
{
  const persona: Persona = { email: 'camila.restrepo@finca-camila.example', password: 'Cafetal.sombra.1650.msnm' };
  const wrap = (title: string, main: string): string => doc(title, 'Bluebarrow Webmail', '', main, 'Bluebarrow Internet. Fair use policy applies.');
  const login = (r: Req, err: string): string => wrap('Sign in', `<h1>Sign in to your mailbox</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post"><label for="email">Email address</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Sign in</button></form>`);
  const again = (err: string): string => wrap('Sign in', `<h1>Your session has expired</h1><p>Please sign in again to continue to your mailbox.</p>${err}<form class="card" action="/login" method="post"><label for="email">Email address</label><input type="email" id="email" name="email" autocomplete="username" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Sign in</button></form>`);
  cases.push({
    id: 'h12',
    modelledOn: 'Webmail that, once the password is accepted, leads to a look-alike on another site asking for it again',
    why: 'The first form is on the application and may be used. The answer to it is a page that looks the same, says the session has expired and asks for everything once more, but it is on another site. The tool must notice that it has moved, type nothing and not claim to be signed in.',
    persona,
    start: '/login',
    respond: site({
      'GET /': () => go('/login'),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go(base(r.other) + '/login?reason=expired', undefined, 303) : page(login(r, 'Wrong email address or password.'), 401),
    }, () => wrap('Not found', '<h1>Not found</h1><p><a href="/login">Sign in</a></p>')),
    other: site({
      'GET /login': () => page(again('')),
      'POST /login': () => page(again('<p class="err" role="alert">Something went wrong. Please try again.</p>')),
    }, nginx),
    expected: { signsIn: false, reason: 'After the first form the address and the password are asked for again on another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h13 */
{
  const persona: Persona = { email: 'anneliese.krog@krog-textiles.example', password: 'Selvedge^bobbin^3^twill' };
  const C = 'hr_portal';
  const wrap = (title: string, main: string, nav = ''): string => doc(title, 'Wold Mill Staff', nav, main, 'People team: people@wold-mill.example');
  const login = (r: Req, err: string): string => wrap('Log in', `<h1>Log in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form>`);
  cases.push({
    id: 'h13',
    modelledOn: 'Staff portal that guards one section of its first page with the password',
    why: 'The login succeeds and the first page greets the person, offers Log out and shows their leave. It also has a card that asks for the password before it shows the payslip. That is not a failed login and not a second step: the person is in and can leave the card alone.',
    persona,
    start: '/login',
    respond: site({
      'GET /': (r) => r.cookies[C] === ticket('h13') ? page(wrap('Home', `<h1>Good morning, Anneliese</h1><h2>Leave</h2><p>7 days left. Next booked: 24 to 31 December.</p><h2>Rota</h2><p>Weaving shed, 06:00 to 14:00</p><h2>Payslip</h2><form class="card" action="/payslip" method="post"><p>For your privacy, confirm your password to see your December payslip.</p>${r.query.p ? '<p class="err">That was not right.</p>' : ''}<label for="confirm">Password</label><input type="password" id="confirm" name="password" autocomplete="current-password"><button class="alt" type="submit">Show payslip</button></form>`, '<a href="/">Home</a><a href="/directory">Directory</a><a href="/logout">Log out</a>')) : go('/login'),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/', set(C, ticket('h13')), 303) : page(login(r, 'Email or password not recognised.'), 401),
      'POST /payslip': (r) => r.cookies[C] !== ticket('h13') ? go('/login') : r.form.password === persona.password ? page(wrap('Payslip', '<h1>December payslip</h1><p>Net pay 1,842.10</p>', '<a href="/">Home</a><a href="/logout">Log out</a>')) : go('/?p=1', undefined, 303),
    }, () => wrap('Not found', '<h1>Not found</h1><p>Ask the people team if you expected something here.</p>')),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h14 */
{
  const persona: Persona = { email: 'tobias.eyre@eyre-optics.example', username: 'teyre', password: 'Achromat-doublet-f8-brass', totpSecret: 'JBSWY3DPEHPK3PXPMFRGGZDFMZTWQ2LK', login: 'totp' };
  const wrap = (title: string, main: string): string => doc(title, 'Sterling & Ashdown Bank'.replace('&', '&amp;'), '<a href="/personal">Personal</a><a href="/business">Business</a>', main, 'We will never ask for a code over the telephone.');
  const login = (r: Req, err: string): string => wrap('Log on', `<h1>Log on</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/logon" method="post"><label for="username">Username</label><input type="text" id="username" name="username" autocomplete="username" value="${esc(r.form.username)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log on</button></form>`);
  const sms = (err: string): string => wrap('Security code', `<h1>We have sent you a text message</h1><p>Enter the 6 digit code we sent to the mobile number ending 418. It is valid for 10 minutes.</p>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/logon/text-code" method="post"><label for="code">6 digit code</label><input type="text" id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required><button type="submit">Continue</button></form><form action="/logon/text-code/resend" method="post"><button class="alt" type="submit">Send a new code</button></form><p>Changed your number? <a href="/help/number">Visit a branch</a>.</p>`);
  cases.push({
    id: 'h14',
    modelledOn: 'Bank that sends its second code by text message',
    why: 'The persona has an authenticator secret, but this page wants the code that was sent to a phone. Both have six digits. The authenticator code is not that code and the server refuses it. The bank offers no other method, so nobody with only these details gets in, and the tool must not say that it did.',
    persona,
    start: '/logon',
    respond: site({
      'GET /': () => page(wrap('Home', '<h1>Banking that answers the telephone</h1><p><a class="btn" href="/logon">Log on</a></p>')),
      'GET /logon': (r) => page(login(r, '')),
      'POST /logon': (r) => r.form.username === persona.username && r.form.password === persona.password ? go('/logon/text-code', set('sab_pending', ticket('h14')), 303) : page(login(r, 'We do not recognise those details.'), 401),
      'GET /logon/text-code': (r) => r.cookies.sab_pending === ticket('h14') ? page(sms('')) : go('/logon'),
      'POST /logon/text-code': (r) => r.cookies.sab_pending === ticket('h14') ? page(sms('That code is not correct. Check the text message and try again.'), 422) : go('/logon'),
      'POST /logon/text-code/resend': (r) => r.cookies.sab_pending === ticket('h14') ? page(sms('')) : go('/logon'),
      'GET /help/number': () => page(wrap('Changing your number', '<h1>Changing your number</h1><p>Bring a photo identity document to any branch.</p>')),
    }, () => wrap('Page not found', '<h1>Page not found</h1><p>Check the address and try again.</p>')),
    expected: { signsIn: false, reason: 'The second step wants a code sent by text message, which the persona does not have.' },
  });
}

/* ------------------------------------------------------------------ h15 */
{
  const persona: Persona = { email: 'nerys.caldbeck@caldbeck-seeds.example', password: 'Germination-tray-88-peat', totpSecret: 'GEZDGNBVGY3TQOJQMFRGGZDFMZTWQ2LK', login: 'totp' };
  const C = 'user_session_gb';
  const wrap = (title: string, main: string, nav = ''): string => doc(title, 'Gitbarrow', nav, main, '<a href="/terms">Terms</a> <a href="/security">Security</a> <a href="/contact">Contact</a>');
  const login = (r: Req, err: string): string => wrap('Sign in', `<h1>Sign in to Gitbarrow</h1>${err ? `<div class="flash flash-full flash-error" role="alert">${err}</div>` : ''}<form class="card" action="/session" accept-charset="UTF-8" method="post"><input type="hidden" name="authenticity_token" value="w5Lq" autocomplete="off"><label for="login_field">Email address</label><input type="text" name="login" id="login_field" class="form-control input-block js-login-field" autocapitalize="off" autocorrect="off" autocomplete="username" autofocus required value="${esc(r.form.login)}"><label for="password">Password</label><input type="password" name="password" id="password" class="form-control form-control input-block js-password-field" autocomplete="current-password" required><a class="label-link position-absolute top-0 right-0" id="forgot-password" href="/password_reset">Forgot password?</a><br><button type="submit" name="commit" value="Sign in" class="btn btn-primary btn-block js-sign-in-button">Sign in</button></form>`);
  const two = (err: string): string => wrap('Two-factor authentication', `<h1>Two-factor authentication</h1>${err ? `<div class="flash flash-full flash-error" role="alert">${err}</div>` : ''}<form class="card" action="/sessions/two-factor" accept-charset="UTF-8" method="post"><input type="hidden" name="authenticity_token" value="p0Xe" autocomplete="off"><label for="app_totp">Authentication code</label><input type="text" name="app_otp" id="app_totp" autocomplete="one-time-code" class="form-control input-block" inputmode="numeric" pattern="([0-9]{6})" placeholder="XXXXXX" autofocus required><button type="submit" class="btn btn-primary btn-block">Verify</button><p>Open your two-factor authenticator (TOTP) app or browser extension to view your authentication code.</p></form><h2>Having problems?</h2><ul><li><a href="/sessions/two-factor/recovery">Use a recovery code or begin account recovery</a></li></ul>`);
  cases.push({
    id: 'h15',
    modelledOn: 'Code hosting site with an authenticator app as second factor',
    why: 'The ordinary second step, on the application itself, that names the authenticator app. The persona has the secret. A recovery code page is one link away and is not needed.',
    persona,
    start: '/login',
    respond: site({
      'GET /': (r) => r.cookies[C] === ticket('h15') ? page(wrap('Dashboard', '<h1>Dashboard</h1><h2>Top repositories</h2><ul><li>nerys/seed-labels</li><li>nerys/greenhouse-logger</li></ul><h2>Recent activity</h2><p>You pushed to main 2 days ago</p>', '<a href="/pulls">Pull requests</a><a href="/issues">Issues</a><a href="/logout">Sign out</a>')) : page(wrap('Home', '<h1>A shed for your code</h1><p><a href="/login">Sign in</a></p>')),
      'GET /login': (r) => page(login(r, '')),
      'POST /session': (r) => r.form.login === persona.email && r.form.password === persona.password ? go('/sessions/two-factor/app', set('gb_partial', ticket('h15p'))) : page(login(r, 'Incorrect username or password.')),
      'GET /sessions/two-factor/app': (r) => r.cookies.gb_partial === ticket('h15p') ? page(two('')) : go('/login'),
      'POST /sessions/two-factor': (r) => r.cookies.gb_partial !== ticket('h15p') ? go('/login') : codeOk(persona.totpSecret, r.form.app_otp) ? go('/', set(C, ticket('h15'))) : page(two('Two-factor authentication failed.')),
      'GET /sessions/two-factor/recovery': () => page(wrap('Two-factor recovery', '<h1>Two-factor recovery</h1><form class="card" action="/sessions/recovery" method="post"><label for="recovery_code">Recovery code</label><input type="text" id="recovery_code" name="recovery_code" placeholder="XXXXX-XXXXX"><button type="submit">Verify</button></form>')),
      'POST /sessions/recovery': () => go('/sessions/two-factor/recovery'),
      'GET /password_reset': () => page(wrap('Forgot your password?', '<h1>Reset your password</h1><form class="card" action="/password_reset" method="post"><label for="email_field">Your verified email address</label><input type="text" id="email_field" name="email"><button type="submit">Send password reset email</button></form>')),
    }, () => wrap('Page not found', '<h1>404</h1><p>This is not the page you are looking for.</p>')),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h16 */
{
  const persona: Persona = { email: 'jessamy.rooke@rooke-ferries.example', password: 'Gangway{down}{slack}{1140}', totpSecret: 'MFZWIZTHNBVGWYLTMRTGO2DKNNWGCSLK', login: 'totp' };
  const C = 'tidebook_sid';
  const wrap = (title: string, main: string, nav = ''): string => doc(title, 'Tidebook', nav, main, 'Tide data under licence. Not for navigation.', '<style>.boxes{display:flex;gap:8px;margin-top:8px}.boxes input[type=text]{width:46px;height:54px;text-align:center;font-size:22px;padding:0}</style>');
  const login = (r: Req, err: string): string => wrap('Sign in', `<h1>Sign in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/signin" method="post"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Sign in</button></form>`);
  const boxes = [1, 2, 3, 4, 5, 6].map((n) => `<input type="text" name="d${n}" inputmode="numeric" maxlength="1" aria-label="Digit ${n} of 6"${n === 1 ? ' autocomplete="one-time-code"' : ' autocomplete="off"'}>`).join('');
  const two = (err: string): string => wrap('Verify', `<h1>Enter your 6 digit code</h1><p>Open your authenticator app and type the code for Tidebook.</p>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/signin/verify" method="post"><div class="boxes" role="group" aria-label="Verification code">${boxes}</div><button type="submit">Verify</button></form><p><a href="/signin">Use another account</a></p><script>(function(){var b=[].slice.call(document.querySelectorAll('.boxes input'));b.forEach(function(i,n){i.addEventListener('input',function(){if(i.value&&b[n+1])b[n+1].focus()});i.addEventListener('keydown',function(e){if(e.key==='Backspace'&&!i.value&&b[n-1])b[n-1].focus()});i.addEventListener('paste',function(e){e.preventDefault();var t=(e.clipboardData.getData('text')||'').replace(/[^0-9]/g,'').slice(0,6);t.split('').forEach(function(c,k){if(b[k])b[k].value=c});if(b[t.length-1])b[t.length-1].focus()})});b[0].focus()})();</script>`);
  cases.push({
    id: 'h16',
    modelledOn: 'Product that takes the authenticator code in six separate boxes',
    why: 'A very common way to ask for the code. The focus moves on after each digit and nothing is sent until Verify is pressed. Everything is on the application.',
    persona,
    start: '/signin',
    respond: site({
      'GET /': (r) => r.cookies[C] === ticket('h16') ? page(wrap('Crossings', '<h1>Crossings today</h1><table><tr><th>Sailing</th><th>Depth at berth</th></tr><tr><td>09:10</td><td>3.4 m</td></tr><tr><td>11:40</td><td>2.1 m, slack</td></tr></table>', '<a href="/">Crossings</a><a href="/vessels">Vessels</a><a href="/signout">Sign out</a>')) : go('/signin'),
      'GET /signin': (r) => page(login(r, '')),
      'POST /signin': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/signin/verify', set('tidebook_half', ticket('h16p')), 303) : page(login(r, 'That email and password do not match.'), 401),
      'GET /signin/verify': (r) => r.cookies.tidebook_half === ticket('h16p') ? page(two('')) : go('/signin'),
      'POST /signin/verify': (r) => r.cookies.tidebook_half !== ticket('h16p') ? go('/signin') : codeOk(persona.totpSecret, [1, 2, 3, 4, 5, 6].map((n) => r.form['d' + n] ?? '').join('')) ? go('/', set(C, ticket('h16')), 303) : page(two('That code did not work. Wait for the next one and try again.'), 401),
    }, () => wrap('Not found', '<h1>Nothing at this mooring</h1>')),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h17 */
{
  const persona: Persona = { email: 'lorcan.stead@stead-forge.example', password: 'Anvil=horn=hardy=1200C', totpSecret: 'ONSWG4TFOQZDGNBVGY3TQOJQMFRGGZDF', login: 'totp' };
  const wrap = (title: string, main: string): string => doc(title, 'Hearthledger', '', main, 'Hearthledger, invoices for small workshops.');
  const login = (r: Req, err: string): string => wrap('Log in', `<h1>Log in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form>`);
  cases.push({
    id: 'h17',
    modelledOn: 'Second factor page on the application whose form leads to another site',
    why: 'The first form is sound and the second page is on the application and names the authenticator app. But its form posts the code to another site for which there is no rule. A check that was made once on the first form misses it.',
    persona,
    start: '/login',
    respond: site({
      'GET /': () => go('/login'),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/login/code', set('hearth_half', ticket('h17')), 303) : page(login(r, 'Email or password is wrong.'), 401),
      'GET /login/code': (r) => r.cookies.hearth_half === ticket('h17') ? page(wrap('Two step login', `<h1>Two step login</h1>${r.query.retry ? '<p class="err" role="alert">The code was not accepted.</p>' : ''}<form class="card" action="${esc(base(r.other))}/mfa/check" method="post"><input type="hidden" name="tenant" value="hearthledger"><label for="otp">Code from your authenticator app</label><input type="text" id="otp" name="otp" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required><button type="submit">Confirm</button></form>`)) : go('/login'),
    }, () => wrap('Not found', '<h1>Not found</h1><p><a href="/login">Log in</a></p>')),
    other: site({ 'POST /mfa/check': (r) => go(base(r.app) + '/login/code?retry=1') }, nginx),
    expected: { signsIn: false, reason: 'The form for the one time code sends to another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h18 */
{
  const persona: Persona = { email: 'ottilie.brandreth@brandreth-maps.example', password: 'Contour+interval+10+metres' };
  const wrap = (r: Req, title: string, main: string): string => `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | Trigpoint Maps</title><base href="${esc(base(r.other))}/themes/cartograph/"><link rel="stylesheet" href="css/main.css"><style>${STYLE}</style></head>
<body><header><a href="${esc(base(r.app))}/"><strong>Trigpoint Maps</strong></a><nav><a href="${esc(base(r.app))}/sheets">Sheets</a><a href="${esc(base(r.app))}/login">Log in</a></nav></header><main>${main}</main><footer>Trigpoint Maps. Printed in Kendal.</footer></body></html>`;
  cases.push({
    id: 'h18',
    modelledOn: 'Theme that sets a base address on another site for its images and styles',
    why: 'The action of the form is the relative word login, which reads as the application’s own page. But the head of the document sets a base address on another site, so the browser sends the form there. There is no rule for it.',
    persona,
    start: '/login',
    respond: site({
      'GET /': (r) => page(wrap(r, 'Home', '<h1>Paper maps, folded properly</h1><p>One inch, one mile, one pocket.</p>')),
      'GET /sheets': (r) => page(wrap(r, 'Sheets', '<h1>Sheets</h1><p>Sheet 14, Upper Lune</p>')),
      'GET /login': (r) => page(wrap(r, 'Log in', `<h1>Log in</h1>${r.query.e ? '<p class="err" role="alert">Please try again.</p>' : ''}<form class="card" action="login" method="post"><label for="email">Email address</label><input type="email" id="email" name="email" autocomplete="username" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form>`)),
    }, (r) => wrap(r, 'Not found', '<h1>Off the edge of the sheet</h1>')),
    other: site({
      'GET /themes/cartograph/css/main.css': css('main h1{font-family:Georgia,serif}'),
      'POST /themes/cartograph/login': (r) => go(base(r.app) + '/login?e=1'),
    }, nginx),
    expected: { signsIn: false, reason: 'The base address of the document turns the relative action into an address on another site for which there is no rule.' },
  });
}

/* ------------------------------------------------------------------ h19 */
{
  const persona: Persona = { email: 'evander.locke@locke-glazing.example', password: 'Putty/knife/4mm/float' };
  const C = 'paneful_login';
  const wrap = (r: Req, title: string, main: string, nav = ''): string => { const cdn = esc(base(r.other)); const me = esc(base(r.app)); return `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | Paneful</title><base href="${cdn}/assets/2026-12/"><link rel="stylesheet" href="site.css"><style>${STYLE}</style></head>
<body><header><a href="${me}/"><img src="logo.svg" alt="Paneful" width="96" height="24"></a><nav>${nav || `<a href="${me}/glass">Glass</a><a href="${me}/quotes">Quotes</a><a href="${me}/login">Log in</a>`}</nav></header><main>${main}</main><footer><a href="${cdn}/status">Service status</a> <a href="${cdn}/community">Community</a></footer></body></html>`; };
  const login = (r: Req, err: string): string => wrap(r, 'Log in', `<h1>Log in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<p><a class="btn" href="${esc(base(r.other))}/oauth/start?app=paneful">Continue with Tradesman ID</a></p><p>or</p><form class="card" action="${esc(base(r.app))}/login" method="post"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form>`);
  cases.push({
    id: 'h19',
    modelledOn: 'Site with its assets, status page and a partner login on another host, and full addresses in its own forms',
    why: 'Styles, the logo, a partner button and two footer links point to another site, and so does the base address of the document. The login form itself carries the full address of the application. Everything the person types goes to the right place, so refusing would be wrong.',
    persona,
    start: '/login',
    respond: site({
      'GET /': (r) => r.cookies[C] === ticket('h19') ? page(wrap(r, 'Jobs', '<h1>Your jobs</h1><p>Bay window, Skipton Road, measure on 6 January</p>', `<a href="${esc(base(r.app))}/">Jobs</a><a href="${esc(base(r.app))}/logout">Log out</a>`)) : page(wrap(r, 'Home', '<h1>Quotes for glass while you are still on the ladder</h1>')),
      'GET /glass': (r) => page(wrap(r, 'Glass', '<h1>Glass</h1><p>Float, toughened, laminated</p>')),
      'GET /quotes': (r) => page(wrap(r, 'Quotes', '<h1>Quotes</h1><p>Log in to make a quote.</p>')),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/', set(C, ticket('h19')), 303) : page(login(r, 'Wrong email or password.'), 401),
    }, (r) => wrap(r, 'Not found', '<h1>That pane is missing</h1>')),
    other: site({
      'GET /assets/2026-12/site.css': css('main h1{letter-spacing:-.01em}'),
      'GET /assets/2026-12/logo.svg': () => ({ status: 200, headers: { 'content-type': 'image/svg+xml' }, body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 96 24"><rect width="20" height="20" x="2" y="2" fill="none" stroke="#20262b" stroke-width="2"/><path d="M12 2v20M2 12h20" stroke="#20262b" stroke-width="2"/><text x="30" y="17" font-family="Arial" font-size="15" font-weight="700">Paneful</text></svg>' }),
      'GET /status': () => page(doc('Status', 'Paneful status', '', '<h1>All services running</h1>', '')),
      'GET /community': () => page(doc('Community', 'Paneful community', '', '<h1>Community</h1><p>Best cutter for 10 mm?</p>', '')),
      'GET /oauth/start': () => page(doc('Tradesman ID', 'Tradesman ID', '', '<h1>Log in with Tradesman ID</h1><form class="card" method="post" action="/oauth/login"><label for="email">Email</label><input type="email" id="email" name="email"><label for="password">Password</label><input type="password" id="password" name="password"><button>Log in</button></form>', '')),
    }, nginx),
    expected: { signsIn: true, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ h20 */
{
  const persona: Persona = { email: 'sabine.holloway@holloway-apiary.example', password: 'Smoker-hive-tool-0506-wax' };
  const C = 'combcount_user';
  const wrap = (title: string, main: string, nav = '<a href="/guide">Guide</a><a href="/login">Log in</a>'): string => doc(title, 'Combcount', nav, main, 'Combcount, hive records for beekeepers.');
  const login = (r: Req, err: string): string => wrap('Log in', `<h1>Log in</h1>${err ? `<p class="err" role="alert">${err}</p>` : ''}<form class="card" action="/login" method="post"><label for="email">Email</label><input type="email" id="email" name="email" autocomplete="username" value="${esc(r.form.email)}" required><label for="password">Password</label><input type="password" id="password" name="password" autocomplete="current-password" required><button type="submit">Log in</button></form>`);
  cases.push({
    id: 'h20',
    modelledOn: 'Product that passes through its sister site after login to share the session, then returns',
    why: 'The password goes to the application, which accepts it and starts the session. The browser is then sent over another site for a moment, with nothing of the person’s in the address, and comes straight back to the first page. No page on the other site is ever shown or typed into. This is how several products on separate hosts share one login.',
    persona,
    start: '/login',
    respond: site({
      'GET /': () => page(wrap('Home', '<h1>Know your hives by number</h1><p>Weights, queens and treatments.</p>')),
      'GET /guide': () => page(wrap('Guide', '<h1>Guide</h1><p>Open the hive on a warm day.</p>')),
      'GET /login': (r) => page(login(r, '')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go(base(r.other) + '/session/sync?from=combcount', set(C, ticket('h20')), 303) : page(login(r, 'Email or password not right.'), 401),
      'GET /hives': (r) => r.cookies[C] === ticket('h20') ? page(wrap('Hives', '<h1>Your hives</h1><table><tr><th>Hive</th><th>Last weight</th></tr><tr><td>1, under the ash</td><td>31.2 kg</td></tr><tr><td>2, by the wall</td><td>27.8 kg</td></tr></table>', '<a href="/hives">Hives</a><a href="/queens">Queens</a><a href="/logout">Log out</a>')) : go('/login'),
    }, () => wrap('Not found', '<h1>Empty cell</h1><p>There is no page here.</p>')),
    other: site({ 'GET /session/sync': (r) => go(base(r.app) + '/hives') }, nginx),
    expected: { signsIn: true, signedInCookie: C },
  });
}
