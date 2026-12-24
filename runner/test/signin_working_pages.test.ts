// Sign ins that work and were called refused, and the other way round. Each is a
// page an ordinary application has, met by a real browser.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn, credentialsOf, type Persona } from '../src/login.ts';
import { cut } from '../src/fields.ts';
import { scrubReported } from '../src/observe.ts';
let server: Server; let base = ''; let session: Session;
let pages: Record<string, { body: string; status?: number }> = {};
let replies: { body: string; status?: number; to?: string }[] = []; let sent: any[] = [];
before(async () => {
  server = createServer((req, res) => {
    let body = ''; req.on('data', (c) => { body += c; }); req.on('end', () => {
      let a: any = pages[new URL(req.url!, 'http://x').pathname] ?? { body: 'Not found', status: 404 };
      if (req.method === 'POST') { sent.push(Object.fromEntries(new URLSearchParams(body))); a = replies[Math.min(sent.length, replies.length) - 1]; }
      if (a.to) { res.writeHead(303, { location: a.to }); res.end(); return; }
      res.writeHead(a.status ?? 200, { 'content-type': 'text/html' });
      res.end('<!doctype html><title>t</title><body>' + a.body + '</body>');
    }); });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  base = 'http://127.0.0.1:' + (server.address() as AddressInfo).port;
  session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-signin-')), headless: true });
});
after(async () => { await session.close('signin'); server.closeAllConnections(); server.close(); });
const CRED = '<label>Email <input name="email" type="email"></label><label>Password <input name="password" type="password"></label>';
const form = (f = CRED, more = '') => `<h1>Welcome</h1>${more}<form method="post" action="/login">${f}<button>Sign in</button></form>`;
const owner: Persona = { name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password' };
const admin: Persona = { ...owner, name: 'admin', login: 'totp', totpSecret: 'JBSWY3DPEHPK3PXP' };
async function go(login: string, r: any[], home: any, p = owner, timeoutMs = 12000) {
  pages = { '/login': { body: login }, '/home': home }; replies = r; sent = [];
  try { return await signIn(session.page(), p, { baseURL: base, timeoutMs }); }
  catch (e) { return { ok: false, blocked: true, detail: 'THREW ' + String(e) } as any; }
}
const HOME = { to: '/home', body: '' };
const CH = '<h1>Enter your two-factor code</h1><form method="post" action="/login"><label>Code <input name="code"></label><button>Continue</button></form>';

for (const [name, body] of Object.entries({
  token: '<nav>Dashboard Projects</nav><table><tr><td>Deploy key</td><td>Token expired</td></tr></table>',
  link: '<nav>Dashboard Projects</nav><p>1 invite link has expired</p>',
  session: '<nav>Dashboard</nav><h1>Recent errors</h1><p>Session expired</p>',
  match: '<nav>Dashboard</nav><p>3 invoices do not match their orders</p>',
})) test('dashboard wording: ' + name, async () => { const r = await go(form(), [HOME], { body }); assert.equal(r.ok, true, r.detail); });

test('SPA host that serves its index with a 404', async () => {
  const r = await go(form(), [HOME], { status: 404, body: '<nav>Dashboard Projects Settings</nav><h1>Projects</h1>' }); assert.equal(r.ok, true, r.detail); });

test('newsletter field named email beside a longer label', async () => {
  const f = '<label>Your work email <input name="user[email]"></label><label>Password <input name="user[password]" type="password"></label>';
  const r = await go('<header><form><input name="email" placeholder="Get our news"><button>Subscribe</button></form></header>' + form(f), [HOME], { body: 'Dashboard' });
  assert.equal(sent[0]?.['user[email]'], owner.email, JSON.stringify(sent) + r.detail); });

test('optional company code on the sign-in page, totp', async () => {
  const r = await go(form(CRED + '<label>Company code (optional) <input name="company"></label>'), [{ body: CH }, HOME], { body: 'Dashboard' }, admin);
  assert.equal(sent[0]?.company, '', JSON.stringify(sent) + r.detail); assert.equal(r.ok, true, r.detail); });

test('challenge that takes six seconds to come', async () => {
  const slow = `<div id=a>Checking your details</div><script>setTimeout(()=>{document.body.innerHTML=${JSON.stringify(CH)}},6000)</script>`;
  const r = await go(form(), [{ body: slow }, HOME], { body: 'Dashboard' }, admin, 20000); assert.equal(r.ok, true, r.detail); });

test('refusal that comes six seconds after an interstitial', async () => {
  const slow = `<div>Checking your details</div><script>setTimeout(()=>{document.body.innerHTML='Invalid email or password'},6000)</script>`;
  const r = await go(form(), [{ body: slow }], { body: '' }, owner, 20000); assert.equal(r.ok, false, r.detail); });

test('quote cut through the address', async () => {
  const pad = 'We looked everywhere for this but nothing came up in any of the places where we keep the people who may use this service so please check the spelling of ';
  const r = await go(form(), [{ body: `<p>${pad}${owner.email} again</p>` + form() }], { body: '' });
  const out = scrubReported(r.detail, credentialsOf(owner)); assert.ok(!/owner@/.test(out), out); });

test('custom checkbox (role=checkbox) can be checked by its label', async () => {
  pages = { '/c': { body: '<button type=button role="checkbox" aria-checked="false" id="t" onclick="this.setAttribute(\'aria-checked\',\'true\')">x</button><label for="t">Accept terms</label>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Accept terms$/i); });
test('contenteditable with an aria-label can be filled', async () => {
  pages = { '/c': { body: '<div contenteditable="true" role="textbox" aria-label="Message">&nbsp;</div>' } };
  await session.page().goto(base + '/c'); await session.page().fill(/^Message$/i, 'hi'); });

test('a page that never stops checking is not signed in', async () => {
  const r = await go(form(), [{ body: '<div>Checking your details...</div>' }], { body: '' }, owner, 6000);
  assert.equal(r.ok, false, r.detail); assert.match(r.detail, /still says that it is working/); });

test('an expired session on the way in is still a refusal', async () => {
  for (const body of ['<p>Your session has expired. <a href="/login">Sign in again</a></p>', '<p>This code has expired. Create an account</p>']) {
    const r = await go(form(), [{ body }], { body: '' }); assert.equal(r.ok, false, r.detail); } });

test('a page that is not there is a failure when nothing on it is the application', async () => {
  const r = await go(form(), [HOME], { status: 404, body: '<h1>Page not found</h1>' }); assert.equal(r.ok, false, r.detail); });

test('a quote and a name are cut between words, and never inside a secret', () => {
  assert.equal(cut('one two three', 9), 'one two...');
  assert.equal(cut('say correct horse battery staple', 18, ['correct horse battery']), 'say...');
  assert.equal(cut('アカウントがロックされています', 5), 'アカウント...'); });
