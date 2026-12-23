// Pages a sign-in leads to that say something about a refusal and are none, and
// refusals that look like a page somebody works on. Each was read wrongly once.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn, credentialsOf, type Persona } from '../src/login.ts';
let server: Server; let base = ''; let session: Session;
/** Pages of one test, at addresses the others do not have. */
const shown: Record<string, { body: string; status?: number }> = {};
let pages: Record<string, { body: string; status?: number }> = {};
let replies: { body: string; status?: number; to?: string }[] = []; let sent: any[] = [];
before(async () => {
  server = createServer((req, res) => {
    let body = ''; req.on('data', (c) => { body += c; }); req.on('end', () => {
      let a: any = pages[new URL(req.url!, 'http://x').pathname] ?? shown[new URL(req.url!, 'http://x').pathname] ?? { body: 'Not found', status: 404 };
      if (req.method === 'POST') { sent.push(Object.fromEntries(new URLSearchParams(body))); a = replies[Math.min(sent.length, replies.length) - 1]; }
      if (a.to) { res.writeHead(303, { location: a.to }); res.end(); return; }
      res.writeHead(a.status ?? 200, { 'content-type': 'text/html' });
      res.end('<!doctype html><title>t</title><body>' + a.body + '</body>');
    }); });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  base = 'http://127.0.0.1:' + (server.address() as AddressInfo).port;
  session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'rv-')), headless: true });
});
after(async () => { await session.close('rv'); server.closeAllConnections(); server.close(); });
const CRED = '<label>Email <input name="email" type="email"></label><label>Password <input name="password" type="password"></label>';
const form = (f = CRED, more = '') => `<h1>Welcome</h1>${more}<form method="post" action="/login">${f}<button>Sign in</button></form>`;
const owner: Persona = { name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password' };
const admin: Persona = { ...owner, name: 'admin', login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' };
async function go(login: string, r: any[], home: any, p = owner, timeoutMs = 12000) {
  pages = { '/login': { body: login }, '/home': home, '/change-password': { body: '<h1>Your password has expired</h1><p>Choose a new one to continue.</p><label>New password <input type=password></label><button>Save</button>' } }; replies = r; sent = [];
  try { return await signIn(session.page(), p, { baseURL: base, timeoutMs }); }
  catch (e) { return { ok: false, blocked: true, detail: 'THREW ' + String(e) } as any; }
}
const HOME = { to: '/home', body: '' };
const CH = '<h1>Enter your two-factor code</h1><form method="post" action="/login"><label>Code <input name="code"></label><button>Continue</button></form>';

const inn = (r: any) => assert.equal(r.ok, true, r.detail);
const out = (r: any) => assert.equal(r.ok, false, r.detail);
for (const [n, body] of Object.entries({
  'too many requests in an error table': '<nav>Dashboard Projects Settings</nav><h1>Errors</h1><p>GET /v1/items 429 Too many requests</p>',
  'invalid token in a log': '<nav>Dashboard Projects Settings</nav><h1>Recent errors</h1><p>Webhook: invalid token</p>',
  'a suspended user in a list': '<nav>Dashboard Users Settings</nav><p>This user account is suspended</p>',
  'last login beside token expired': '<nav>Dashboard Projects Settings</nav><p>Last login today</p><p>Deploy key: token expired</p>',
})) test('signed in: ' + n, async () => inn(await go(form(), [HOME], { body })));
test('signed in: 404 spa with last login', async () => inn(await go(form(), [HOME], { status: 404, body: '<nav>Dashboard Settings</nav><p>Last login today</p>' })));
test('signed in: spa on one address, totp, discount code field', async () => {
  const dash = '<nav>Dashboard Orders Settings</nav><label>Discount code <input></label>';
  const spa = `<div id=r></div><script>const r=document.getElementById('r');function s(n){r.innerHTML=n===0?'<h1>Shop</h1><label>Email <input></label><label>Password <input type=password></label><button id=b>Sign in</button>':n===1?'<h1>Enter your two-factor code</h1><label>Code <input></label><button id=b>Continue</button>':${JSON.stringify(dash)};const b=document.getElementById('b');if(b)b.onclick=()=>s(n+1)}s(0)</script>`;
  inn(await go(spa, [], { body: '' }, admin)); });
test('signed in: two-factor in the blurb, optional company code', async () => {
  const r = await go(form(CRED + '<label>Company code (optional) <input name="company"></label>', '<p>Protected by two-factor authentication</p>'), [{ body: CH }, HOME], { body: 'Dashboard' }, admin);
  assert.equal(sent[0]?.company, '', JSON.stringify(sent) + r.detail); });
test('refused: password expired, must be changed', async () => out(await go(form(), [{ to: '/change-password', body: '' }], { body: '' })));
test('refused: do not match, on a page of its own', async () => out(await go(form(), [{ to: '/home', body: '' }], { body: '<h1>Sorry</h1><p>Those details do not match our records.</p><a href="/login">Go back</a>' })));
test('refused: link expired under welcome back', async () => {
  pages = { '/login': { body: '<form method=post action=/login><label>Email <input name=email></label><button>Send link</button></form>' }, '/m': { body: '<h1>Welcome back</h1><p>This link has expired. Request a new one.</p>' } };
  replies = [{ body: 'Check your mail' }]; sent = [];
  const inbox: any = { list: async () => [], issue: async () => ({ seq: 1, to: owner.email, link: base + '/m?token=abcdefgh123' }) };
  out(await signIn(session.page(), { ...owner, login: 'magic_link' }, { baseURL: base, timeoutMs: 8000, inbox })); });
test('refused: locked out, on a page that mentions the dashboard', async () => out(await go(form(), [HOME], { body: '<h1>You have been locked out</h1><p>Go to your dashboard later.</p>' })));
test('refused: after "Checking your account"', async () => {
  const slow = `<div>Checking your account</div><script>setTimeout(()=>{document.body.innerHTML='Invalid email or password'},6000)</script>`;
  out(await go(form(), [{ body: slow }], { body: '' }, owner, 15000)); });
test('radix checkbox whose name equals its label', async () => {
  pages = { '/c': { body: '<form><div style="padding:40px"><button type=button role=checkbox aria-checked=false id=t style="width:16px;height:16px;padding:0" onclick="this.setAttribute(\'aria-checked\',\'true\')"></button><input type=checkbox aria-hidden=true tabindex=-1 name=terms style="position:absolute;pointer-events:none;opacity:0;margin:0;transform:translateX(-100%);width:16px;height:16px"><label for=t>Terms</label></div></form>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Terms$/i); });

const healthy: Record<string,string> = {
  'audit row invalid password': '<nav>Dashboard Users Settings</nav><h1>Audit log</h1><p>bob: login failed, incorrect password</p>',
  'login page entry beside a 429': '<nav>Dashboard Settings</nav><p>Customize login page</p><p>GET /v1/items 429 Too many requests</p>',
  'account nav beside a 429': '<nav>Orders Customers Account</nav><h1>Errors</h1><p>GET /v1/items 429 Too many requests</p>',
  'welcome back beside invalid token': '<h1>Welcome back, Sam</h1><p>Webhook: invalid token</p>',
  'account nav and orders processing': '<nav>Orders Customers Account</nav><h1>Orders</h1><p>#1001 Processing</p>',
  'welcome back and orders processing': '<h1>Welcome back, Sam</h1><p>3 orders processing</p>',
  'bank with a checking account': '<h1>Welcome back, Sam</h1><p>Checking account 1,200.00</p>',
};
for (const [n, body] of Object.entries(healthy)) test('signed in: ' + n, async () => inn(await go(form(), [HOME], { body })));
test('signed in: two-factor available line, company code', async () => {
  const r = await go(form(CRED + '<label>Company code (optional) <input name="company"></label>', '<p>Two-factor authentication available</p>'), [{ body: CH }, HOME], { body: 'Dashboard' }, admin);
  assert.equal(sent[0]?.company, '', JSON.stringify(sent) + r.detail); });
test('signed in: aria-hidden native checkbox inside its label', async () => {
  pages = { '/c': { body: '<label><input type=checkbox aria-hidden=true name=t> Accept terms</label>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Accept terms$/i); });
const code = async (home: string) => {
  pages = { '/login': { body: '<form method=post action=/login><label>Email <input name=email></label><button>Send code</button></form>' }, '/home': { body: home } };
  replies = [{ body: '<form method=post action=/login><label>Code <input name=code></label><button>Continue</button></form>' }, HOME]; sent = [];
  const inbox: any = { list: async () => [], issue: async () => ({ seq: 1, to: owner.email, code: '482913' }) };
  return signIn(session.page(), { ...owner, login: 'email_code' }, { baseURL: base, timeoutMs: 8000, inbox }); };
test('refused: this code has expired', async () => out(await code('<h1>Sorry</h1><p>This code has expired.</p><a href=/login>Start again</a>')));
test('refused: code already used', async () => out(await code('<p>That code has already been used. Ask for another one.</p>')));
test('refused: totp code no longer valid', async () => out(await go(form(), [{ body: CH }, HOME], { body: '<p>The code is no longer valid.</p>' }, admin, 9000)));
test('refused: session expired page', async () => out(await go(form(), [HOME], { body: '<p>The session has expired. Start again.</p>' }, owner, 9000)));

const byLink = async (home: string) => {
  pages = { '/login': { body: '<form method=post action=/login><label>Email <input name=email></label><button>Send link</button></form>' }, '/m': { body: home } };
  replies = [{ body: 'Check your mail' }]; sent = [];
  const inbox: any = { list: async () => [], issue: async () => ({ seq: 1, to: owner.email, link: base + '/m?token=abcdefgh123' }) };
  return signIn(session.page(), { ...owner, login: 'magic_link' }, { baseURL: base, timeoutMs: 8000, inbox }); };
test('signed in: link: account nav beside a 429', async () => inn(await byLink('<nav>Orders Customers Account</nav><h1>Errors</h1><p>GET /v1/items 429 Too many requests</p>')));
test('signed in: link: welcome back beside token expired', async () => inn(await byLink('<h1>Welcome back, Sam</h1><p>Deploy key: token expired</p>')));
const spa = (after: string) => `<div id=r><h1>Shop</h1><label>Email <input></label><label>Password <input type=password></label><button onclick='document.getElementById("r").innerHTML=${JSON.stringify(after)}'>Sign in</button></div>`;
test('signed in: spa one address: welcome back beside invalid token', async () => inn(await go(spa('<h2>Welcome back, Sam</h2><p>Webhook: invalid token</p>'), [], { body: '' })));
test('signed in: spa one address: account nav beside a 429', async () => inn(await go(spa('<nav>Orders Customers Account</nav><p>GET /v1/items 429 Too many requests</p>'), [], { body: '' })));
test('signed in: bank nav that starts with Checking', async () => inn(await go(form(), [HOME], { body: '<nav>Checking Savings Account Settings</nav><h1>1,200.00</h1>' })));
const at = (path: string, body: string) => async () => { shown[path] = { body }; out(await go(form(), [{ to: path, body: '' }], { body: '' }, owner, 9000)); };
test('refused: /login-error Login failed', at('/login-error', '<h1>Login failed</h1><a href="/login">Back</a>'));
test('refused: /auth/error Authentication failed', at('/auth/error', '<h1>Authentication failed</h1><a href="/">Home</a>'));
test('refused: /home Access denied', at('/denied', '<h1>Access denied</h1><p>You do not have permission to use this application.</p>'));
test('refused: verify your email', at('/verify-email', '<h1>Check your inbox</h1><p>Please verify your email address to continue.</p>'));
