// Which sign ins count, met by a real browser: applications that work and must not be
// called refused, and refusals that must not be called signed in.
//
// A sign in is refused on proof only: the server said no to the request that carried it
// and its form is still there after a real wait, or the page the workflow begins on leads
// to the same form again. Everything else is decided by the words of the page.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn } from '../src/login.ts';

const CRED = '<label>Email <input name="email" type="email"></label><label>Password <input name="password" type="password"></label>';
const form = (h = 'Acme', more = '') => `<h1>${h}</h1>${more}<form method="post" action="/login">${CRED}<button>Sign in</button></form>`;
const owner = { name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password' };
const HOME = { to: '/home' };
const LOADS = "<p>Loading...</p><script>setTimeout(()=>{location.href='/login'},2000)</script>";
const NAV = '<nav>Dashboard Projects Settings</nav>';
interface R { cookie?: boolean; body?: string; to?: string; status?: number; wait?: number; }
interface Case { guard?: Record<string, R>; pages: Record<string, R>; post?: R; persona?: any; start?: string; code?: string; want: boolean; says?: RegExp }

// A sign-in in place: the form is in an overlay over the shop.
const overlay = (hide: string) => `<h1>Shop</h1><div id="m"><form onsubmit="event.preventDefault();setTimeout(()=>{${hide};hi.textContent='Welcome back, Ada'},300)">${CRED}<button>Sign in</button></form></div><p id="hi">Shoes and bags</p>`;
// A single-page app: every address serves the same shell, which draws the form until it knows who is there.
const shell = (ms: number) => `<div id="r"></div><script>
const f=${JSON.stringify(`<h1>Acme</h1><form>${CRED}<button>Sign in</button></form>`)};
r.innerHTML=f;
const on=()=>{r.innerHTML='<nav>Dashboard Projects Settings</nav><h1>Projects</h1>'};
if(localStorage.t){setTimeout(on,${ms})}
r.querySelector('form').onsubmit=(e)=>{e.preventDefault();localStorage.t='1';location.href='/'};
</script>`;
const inPlace = (inside: string) => `<div id="r"><h1>Acme</h1><form onsubmit="event.preventDefault();r.innerHTML=inside">${CRED}<button>Sign in</button></form></div><script>const inside=${JSON.stringify(inside)}</script>`;
const codeForm = '<h1>Acme</h1><form method="post" action="/code"><label>Email <input name="email"></label><button>Send code</button></form>';

const cases: Record<string, Case> = {
  control: { want: true, pages: { '/login': { body: form() }, '/home': { body: NAV } }, post: HOME },
  pwLanding: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<h1>Projects</h1><h2>Change your password</h2><form><label>New password <input type="password"></label><button>Submit</button></form>` } }, post: HOME },
  dbWizard: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<h1>Connect a database</h1><form><label>Host <input name="host"></label><label>Database password <input name="pw" type="password"></label><button>Continue</button></form>` } }, post: HOME },
  overlayVisibility: { want: true, start: '/', pages: { '/': { body: overlay("m.style.cssText='visibility:hidden;opacity:0;transition:opacity .2s'") } } },
  overlayOpacity: { want: true, start: '/', pages: { '/': { body: overlay("m.style.cssText='opacity:0;pointer-events:none;position:fixed'") } } },
  overlayDisplay: { want: true, start: '/', pages: { '/': { body: overlay("m.style.display='none'") } } },
  shellFast: { want: true, pages: { '/login': { body: shell(1000) }, '/': { body: shell(1000) } } },
  shellSlow: { want: true, pages: { '/login': { body: shell(6000) }, '/': { body: shell(6000) } } },
  shellSlowSameAddress: { want: true, start: '/', pages: { '/': { body: shell(6000) } } },
  usersPage: { want: true, start: '/', pages: { '/': { body: form() }, }, post: { body: `${NAV}<h1>Team</h1><form><label>Email <input></label><label>Temporary password <input type="password"></label><button>Add member</button></form>` } },
  signupByPlaceholder: { want: true, start: '/', pages: { '/': { body: '<header>Acme <a href="/login">Log in</a></header><form action="/signup" method="post"><input name="email" placeholder="Email"><input name="pw" type="password" placeholder="Password"><button>Create account</button></form>' }, '/login': { body: form() }, '/home': { body: NAV } }, post: HOME },
  newsletterSubmit: { want: true, start: '/', pages: { '/': { body: '<header>Acme <a href="/login">Log in</a></header><footer><form><input name="news" placeholder="Email address"><button>Submit</button></form></footer>' }, '/login': { body: form() }, '/home': { body: NAV } }, post: HOME },
  discountCode: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<p>Turn on two-factor authentication to protect your account</p><form><label>Discount code <input></label><button>Apply</button></form>` } }, post: HOME },
  spa403: { want: true, pages: { '/login': { body: form() }, '/home': { status: 403, body: NAV + '<h1>Projects</h1>' } }, post: HOME },
  signInElsewhere: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<p>Calendar: <a href="#">Sign in with Google</a></p><p>Deploy token expired</p>` } }, post: HOME },
  workspace: { want: true, pages: { '/login': { body: form() }, '/home': { body: '<h1>Choose a workspace for your account</h1><button>Acme</button>' } }, post: HOME },
  codeThenPostal: { want: true, persona: { ...owner, login: 'email_code' }, code: '482913', pages: { '/login': { body: codeForm }, '/code': { body: '<h1>Check your mail</h1><form method="post" action="/login"><label>Code <input name="code"></label><button>Continue</button></form>' }, '/home': { body: '<h1>Set up your account</h1><form><label>Company <input></label><label>Postal code <input></label><button>Continue</button></form>' } }, post: HOME },
  codeThenHome: { want: true, persona: { ...owner, login: 'email_code' }, code: '482913', pages: { '/login': { body: codeForm }, '/code': { body: '<h1>Check your mail</h1><form method="post" action="/login"><label>Code <input name="code"></label><button>Continue</button></form>' }, '/home': { body: NAV } }, post: HOME },
  usersSame: { want: true, start: '/', pages: { '/': { body: form().replace('action="/login"', 'action="/"') } }, post: { body: `${NAV}<h1>Team</h1><form><label>Email <input></label><label>Temporary password <input type="password"></label><button>Add member</button></form>` } },
  pwSignOut: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<a>Sign out</a><h2>Change your password</h2><form><label>New password <input type="password"></label><button>Submit</button></form>` } }, post: HOME },
  shell3: { want: true, pages: { '/login': { body: shell(3000) }, '/': { body: shell(3000) } } },
  ...Object.fromEntries(Object.entries({
    hTooMany: `${NAV}<h1>Errors</h1><p>GET /v1/items 429 Too many requests</p>`,
    hInvalidToken: `${NAV}<h1>Recent errors</h1><p>Webhook: invalid token</p>`,
    hSuspendedUser: '<nav>Dashboard Users Settings</nav><p>This user account is suspended</p>',
    hTokenTable: '<nav>Dashboard Projects</nav><table><tr><td>Deploy key</td><td>Token expired</td></tr></table>',
    hInviteExpired: '<nav>Dashboard Projects</nav><p>1 invite link has expired</p>',
    hAudit: '<nav>Dashboard Users Settings</nav><h1>Audit log</h1><p>bob: login failed, incorrect password</p>',
    hWelcomeToken: '<h1>Welcome back, Sam</h1><p>Webhook: invalid token</p>',
    hProcessing: '<nav>Orders Customers Account</nav><h1>Orders</h1><p>#1001 Processing</p>',
    hBank: '<nav>Checking Savings Account Settings</nav><h1>1,200.00</h1>',
    hTryAgain: '<h1>Dashboard</h1><p>The import stopped.</p><button>Try again</button>',
    hLockedList: '<h1>Users</h1><p>Your account</p><p>Ada Lovelace</p><p>Account locked</p>',
    hExpires: '<h1>Dashboard</h1><p>Your session expires in 5 days</p>',
    hSignOut: '<h1>Orders</h1><a>Sign out</a>',
  }).map(([k, body]) => [k, { want: true, pages: { '/login': { body: form() }, '/home': { body } }, post: HOME }])),
  hOneAddressPw: { want: true, pages: { '/login': { body: inPlace('<h1>Dashboard</h1><form><label>New password <input type="password"></label><button>Save</button></form>') } } },
  hOneAddressBoth: { want: true, pages: { '/login': { body: inPlace(`<h1>Dashboard</h1><form>${CRED}<button>Save</button></form>`) } } },
  hInvite: { want: true, pages: { '/login': { body: inPlace('<h1>Team dashboard</h1><form><label>Email <input></label><button>Invite</button></form>') } } },
  h404spa: { want: true, pages: { '/login': { body: form() }, '/home': { status: 404, body: `${NAV}<h1>Projects</h1>` } }, post: HOME },
  hGuardNoWord: { want: true, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1><p>paid</p>' } }, pages: { '/login': { body: form() } }, post: { to: '/orders', cookie: true } },
  hGuardOther: { want: true, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1><p>paid</p>' }, '/home': { body: '<h1>Overview</h1><p>3 open</p>' } }, pages: { '/login': { body: form() } }, post: { to: '/home', cookie: true } },
  hPlaceholders: { want: true, pages: { '/login': { body: '<h1>Acme</h1><form method="post" action="/login"><input name="a" placeholder="Email"><input name="b" type="password" placeholder="Password"><button>Sign in</button></form>' }, '/home': { body: NAV } }, post: HOME },
  hDashboardTitle: { want: true, pages: { '/login': { body: form('Sign in to your dashboard', '<p>No account? Sign up</p>') }, '/home': { body: '<nav>Dashboard Projects Account</nav>' } }, post: HOME },
  hCookieBanner: { want: true, pages: { '/login': { body: form() + '<div id="c" style="position:fixed;bottom:0;left:0;right:0;background:#eee"><p>We use cookies</p><button onclick="c.remove()">Accept all</button></div>' }, '/home': { body: NAV } }, post: HOME },
  hOtherHost: { want: true, start: '/orders', guard: { '/orders': { body: `${NAV}<h1>Orders</h1>` } }, pages: { '/login': { to: 'http://localhost:PORT/idp' }, '/idp': { body: form().replace('action="/login"', 'action="/back"') }, '/enter': { to: '/orders', cookie: true } }, post: { to: 'http://127.0.0.1:PORT/enter' } },
  r422: { want: false, pages: { '/login': { body: form('Acme', '<p>No account? Sign up</p>') } }, post: { status: 422, body: form('Acme', '<p>No account? Sign up</p>') } },
  rGuardLocked: { want: false, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form() } }, post: { body: '<h1>Your account has been temporarily locked</h1>' } },
  rGuardPending: { want: false, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form() }, '/pending': { body: '<h1>Your account is waiting for approval</h1>' } }, post: { to: '/pending' } },
  rGuardGerman: { want: false, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form() } }, post: { body: '<h1>Acme</h1><p>Ihr Account wurde gesperrt.</p>' } },
  rExpiredPw: { want: false, pages: { '/login': { body: form() }, '/change': { body: '<h1>Your password has expired</h1><p>Choose a new one to continue.</p><label>New password <input type="password"></label><button>Save</button>' } }, post: { to: '/change' } },
  pOwnPath: { want: true, start: '/orders', persona: { ...owner, signInPath: '/login' }, guard: { '/orders': { body: '<h1>Orders</h1>' }, '/home': { body: NAV } }, pages: { '/login': { body: form() } }, post: { to: '/home', cookie: true } },
  pOwnPublic: { want: true, start: '/', persona: { ...owner, signInPath: '/login' }, pages: { '/login': { body: form() }, '/': { body: '<h1>Pricing</h1>' }, '/home': { body: NAV } }, post: HOME },
  pOwnHomeForm: { want: true, start: '/', persona: { ...owner, signInPath: '/login' }, pages: { '/login': { body: form() }, '/': { body: form('Acme') }, '/home': { body: NAV } }, post: HOME },
  pOwnLocked: { want: false, start: '/orders', persona: { ...owner, signInPath: '/login' }, guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form() } }, post: { body: '<h1>Your account has been temporarily locked</h1>' } },
  pOwnNothing: { want: false, start: '/orders', persona: { ...owner, signInPath: '/login' }, guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form('Acme', '<p>No account? Sign up</p>') } }, post: { to: '/login' } },
  germanLocked: { want: false, pages: { '/login': { body: form() } }, post: { body: '<h1>Acme</h1><p>Ihr Konto wurde gesperrt.</p><a href="/">Zurück</a>' } },
  confirmMail: { want: false, pages: { '/login': { body: inPlace('<h1>Acme</h1><p>Confirm your email address first. We have sent you a message.</p>') } } },
  pending: { want: false, pages: { '/login': { body: form() }, '/pending': { body: '<h1>Waiting for approval</h1><p>An administrator has to let you in first.</p>' } }, post: { to: '/pending' } },

  nSlow12Trial: { want: true, pages: { '/login': { body: `<div id="r"><h1>Acme</h1><form onsubmit="event.preventDefault();w.textContent='Your trial ends in 3 days';setTimeout(()=>{r.innerHTML='<h1>Dashboard</h1>'},9000)">${CRED}<button>Sign in</button></form></div><p id="w" style="color:red"></p>` } } },
  nFadeTrial: { want: true, start: '/', pages: { '/': { body: overlay("w.textContent='Your trial ends in 3 days';m.style.cssText='opacity:0;transition:opacity 1.5s'") + '<p id="w" style="color:red"></p>' } } },
  nFadeAnalytics: { want: true, start: '/', pages: { '/': { body: `<nav>Account Cart</nav><h1>Shop</h1><div id="m"><form onsubmit="event.preventDefault();w.textContent='Offers could not be loaded. Try again';setTimeout(()=>{m.style.display='none';hi.textContent='Hello Ada'},3000)">${CRED}<button>Sign in</button></form></div><p id="hi">Shoes</p><p id="w" style="color:red"></p>` } } },
  nCall403: { want: true, pages: { '/login': { body: `<div id="r"><h1>Acme</h1><form onsubmit="event.preventDefault();fetch('/api/flags');fetch('/api/me');setTimeout(()=>{r.innerHTML='<h1>Dashboard</h1>'},2000)">${CRED}<button>Sign in</button></form></div>` }, '/api/flags': { status: 403, body: 'no' }, '/api/me': { status: 401, body: 'no' } } },
  nPublicLink: { want: true, start: '/', pages: { '/': { body: '<h1>Pricing</h1><a href="/login">Sign in</a>' }, '/login': { body: form() }, '/home': { body: NAV } }, post: HOME },
  nPublicLinkOwn: { want: true, start: '/', persona: { ...owner, signInPath: '/login' }, pages: { '/': { body: '<h1>Pricing</h1><a href="/login">Sign in</a>' }, '/login': { body: form() }, '/home': { body: NAV } }, post: HOME },
  nMailbox: { want: true, start: '/orders', guard: { '/orders': { body: `${NAV}<h1>Orders</h1><h2>Connect your mailbox</h2><form>${CRED}<button>Continue</button></form>` } }, pages: { '/login': { body: form() } }, post: { to: '/orders', cookie: true } },
  nMailboxNoStart: { want: true, pages: { '/login': { body: form() }, '/home': { body: `${NAV}<h1>Orders</h1><h2>Connect your mailbox</h2><form>${CRED}<button>Continue</button></form>` } }, post: HOME },
  nTotpReveal: { want: true, persona: { ...owner, login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' }, pages: { '/login': { body: `<div id="r"><h1>Acme</h1><form onsubmit="event.preventDefault();if(c.style.display==='none')c.style.display='block';else r.innerHTML='<h1>Dashboard</h1>'">${CRED}<div id="c" style="display:none"><p>Enter the 6-digit code from your app</p><label>Verification code <input></label></div><button>Sign in</button></form></div>` } } },
  ...Object.fromEntries(['/accounts/login/', '/users/sign_in', '/admin/login/', '/auth/login', '/en/login', '/members/enter'].flatMap((path) => {
    const page = (more = '') => `<h1>Acme</h1><p>No account? Sign up</p>${more}<form method="post" action="${path}">${CRED}<button>Log in</button></form>`;
    const pages = { [path]: { body: page() }, '/accounts/profile/': { body: NAV } };
    const name = path.replace(/\W+/g, '_');
    return [
      [`p${name}_good`, { want: true, start: path, pages, post: { to: '/accounts/profile/', cookie: true } }],
      [`p${name}_refusal`, { want: true, start: path, pages, post: { body: page('<p>Please enter a correct email and password.</p>') } }],
      [`p${name}_own`, { want: true, start: path, persona: { ...owner, signInPath: path }, pages, post: { to: '/accounts/profile/', cookie: true } }],
    ];
  })),
  pNext: { want: true, start: '/go', pages: { '/go': { to: '/accounts/login/?next=/go' }, '/accounts/login/': { body: form('Acme', '<p>No account? Sign up</p>') }, '/home': { body: '<h1>Orders</h1><a>Sign out</a>' } }, post: HOME },
  pAlias: { want: true, start: '/login', pages: { '/login': { to: '/accounts/login/' }, '/accounts/login/': { body: form('Acme', '<p>No account? Sign up</p>') }, '/home': { body: '<h1>Your account</h1>' } }, post: HOME },
  dDrawer: { want: true, start: '/shop', pages: { '/shop': { to: '/' }, '/': { body: `<div id="n"></div>${form('Shop', '<p>No account? Sign up</p>')}<script>if(/s=1/.test(document.cookie))n.innerHTML='<nav>Dashboard</nav>'</script>` } }, post: { to: '/', cookie: true } },
  dHeader: { want: true, start: '/orders', guard: { '/orders': { body: `${form()}<h1>Orders</h1><nav>Dashboard</nav>` }, '/home': { body: form() + NAV } }, pages: { '/login': { body: form() } }, post: { to: '/home', cookie: true } },
  dHeaderDoor: { want: true, start: '/shop', persona: { ...owner, signInPath: '/' }, pages: { '/shop': { to: '/' }, '/home': { body: form() + NAV }, '/': { body: form() } }, post: { to: '/home', cookie: true } },
  sFetch401: { want: false, pages: { '/login': { body: `<h1>Acme</h1><p>No account? Sign up</p><form onsubmit="event.preventDefault();fetch('/api/s',{method:'POST',body:JSON.stringify({e:this.email.value,p:this.password.value})})">${CRED}<button>Sign in</button></form>` } }, post: { status: 401, body: 'no' } },
  sFetch200: { want: true, pages: { '/login': { body: `<div id="r"><h1>Acme</h1><p>No account? Sign up</p><form onsubmit="event.preventDefault();fetch('/api/flags');fetch('/api/s',{method:'POST',body:JSON.stringify({e:this.email.value,p:this.password.value})}).then(()=>{r.innerHTML='<h1>Dashboard</h1>'})">${CRED}<button>Sign in</button></form></div>` }, '/api/flags': { status: 401, body: 'no' } }, post: { body: 'ok', wait: 4000 } },
  sTotp401: { want: true, persona: { ...owner, login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' }, pages: { '/login': { body: `<div id="r"><h1>Acme</h1><form onsubmit="event.preventDefault();if(c.style.display==='none')fetch('/api/s',{method:'POST',body:JSON.stringify({e:this.email.value,p:this.password.value})}).then(()=>{c.style.display='block'});else r.innerHTML='<h1>Dashboard</h1>'">${CRED}<div id="c" style="display:none"><label>Verification code <input></label></div><button>Sign in</button></form></div>` } }, post: { status: 401, body: 'mfa' } },
  vRefusedPersona: { want: true, start: '/login', pages: { '/login': { body: form('Acme', '<p>No account? Sign up</p>') } }, post: { body: form('Acme', '<p>No account? Sign up</p><p>Invalid email or password.</p>') } },
  vRefusedPersona401: { want: true, start: '/login', pages: { '/login': { body: form('Acme', '<p>No account? Sign up</p>') } }, post: { status: 401, body: form('Acme', '<p>No account? Sign up</p><p>Invalid email or password.</p>') } },
  rGuardUsual: { want: false, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form('Acme', '<p>No account? Sign up</p>') } }, post: { body: form('Acme', '<p>No account? Sign up</p><p>Invalid email or password.</p>') } },
  nRefusedUsual: { want: false, pages: { '/login': { body: form() } }, post: { body: form('Acme', '<p>Invalid email or password.</p>') } },
  nRefusedGuard401: { want: false, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1>' } }, pages: { '/login': { body: form() } }, post: { status: 401, body: form() } },
  tRefusedInWords: { want: false, says: /was refused by the application/, persona: { ...owner, login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' }, pages: { '/login': { body: form() } }, post: { body: form('Acme', '<p>Invalid email or password.</p>') } },
  // The page the workflow begins on finds out by itself who is there, and says that it loads meanwhile.
  lGuardLoads: { want: false, start: '/orders', pages: { '/orders': { body: LOADS }, '/login': { body: form() } }, post: { body: '<h1>Waiting for approval</h1>' } },
  lListLoads: { want: true, start: '/orders', guard: { '/orders': { body: '<h1>Orders</h1><p>Loading...</p>' }, '/home': { body: '<h1>Overview</h1><p>3 open</p>' } }, pages: { '/login': { body: form() } }, post: { to: '/home', cookie: true } },
  phone: { want: false, persona: { ...owner, login: 'sms_code', phone: '+15550100123' }, code: '482913', pages: { '/login': { body: '<h1>Acme</h1><form method="post" action="/code"><label>Phone <input name="phone"></label><button>Send code</button></form>' }, '/code': { body: '<form method="post" action="/login"><label>Code <input name="code"></label><button>Continue</button></form>' } }, post: { body: '<form method="post" action="/login"><p>Wrong code for +1 (555) 010-0123</p><label>Code <input name="code"></label><button>Continue</button></form>' } },
};

const artifacts = mkdtempSync(join(tmpdir(), 'af-signin-table-'));
after(() => rmSync(artifacts, { recursive: true, force: true }));

async function attempt(id: string, c: Case) {
  let port = 0;
  const server = createServer((req, res) => {
    req.resume();
    req.on('end', () => {
      const path = new URL(req.url!, 'http://x').pathname;
      const guarded = c.guard?.[path];
      const a: R = guarded ? (/s=1/.test(req.headers.cookie ?? '') ? guarded : { to: '/login' })
        : (req.method === 'POST' && path !== '/code' ? c.post : c.pages[path]) ?? { status: 404, body: 'Not here' };
      if (a.to) {
        res.writeHead(303, { location: a.to.replace('PORT', String(port)), ...(a.cookie ? { 'set-cookie': 's=1; Path=/' } : {}) });
        res.end();
        return;
      }
      res.writeHead(a.status ?? 200, { 'content-type': 'text/html; charset=utf-8' });
      res.end(`<!doctype html><title>t</title><body>${a.body}</body>`);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  port = (server.address() as AddressInfo).port;
  const session = await Session.open({ artifacts, headless: true });
  const inbox = { list: async () => [], issue: async () => ({ seq: 1, code: c.code }) };
  try {
    return await signIn(session.page(), c.persona ?? owner, {
      baseURL: `http://127.0.0.1:${port}`, timeoutMs: 13_000,
      ...(c.start ? { signInPath: c.start } : {}), ...(c.code ? { inbox: inbox as never } : {}),
    });
  } finally {
    await session.close(id).catch(() => undefined);
    server.closeAllConnections();
    server.close();
  }
}

// Three at a time, before the first test: most of the time is waiting.
const results = new Map<string, Awaited<ReturnType<typeof attempt>> | Error>();
before(async () => {
  const left = Object.entries(cases);
  await Promise.all([1, 2, 3].map(async () => {
    for (let next = left.shift(); next; next = left.shift()) {
      results.set(next[0], await attempt(...next).catch((err: Error) => err));
    }
  }));
});

function leaksPageText(detail: string): boolean {
  // The random test server port can contain the phone fixture's area code.
  const withoutPort = detail.replace(/http:\/\/127\.0\.0\.1:\d+(?=\/)/g, 'http://127.0.0.1');
  return /555|locked|gesperrt|Bad details|couldn't find|Those details|off\./i.test(withoutPort);
}

test('refusal privacy ignores the loopback port but catches leaked page text', () => {
  const address = 'The last address was http://127.0.0.1:45551/login.';
  assert.equal(leaksPageText(address), false);
  assert.equal(leaksPageText(address + ' Wrong code for +1 (555) 010-0123'), true);
  assert.equal(leaksPageText(address + ' Ihr Konto wurde gesperrt.'), true);
});

for (const [id, c] of Object.entries(cases)) {
  test(`${c.want ? 'signed in' : 'refused'}: ${id}`, () => {
    const result = results.get(id)!;
    if (result instanceof Error) throw result;
    assert.equal(result.ok, c.want, result.detail);
    if (c.says) assert.match(result.detail, c.says);
    // What stood on the page can be about anybody, so none of it is repeated.
    if (!c.want) assert.equal(leaksPageText(result.detail), false, result.detail);
  });
}
