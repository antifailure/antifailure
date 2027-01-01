// How the fields of a sign in are found on pages an ordinary application has.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn, type Persona } from '../src/login.ts';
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
test('custom checkbox (role=checkbox) can be checked by its label', async () => {
  pages = { '/c': { body: '<button type=button role="checkbox" aria-checked="false" id="t" onclick="this.setAttribute(\'aria-checked\',\'true\')">x</button><label for="t">Accept terms</label>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Accept terms$/i); });
test('contenteditable with an aria-label can be filled', async () => {
  pages = { '/c': { body: '<div contenteditable="true" role="textbox" aria-label="Message">&nbsp;</div>' } };
  await session.page().goto(base + '/c'); await session.page().fill(/^Message$/i, 'hi'); });
test('refusal that comes six seconds after an interstitial', async () => {
  const slow = `<div>Checking your details</div><script>setTimeout(()=>{document.body.innerHTML='Invalid email or password'},6000)</script>`;
  const r = await go(form(), [{ body: slow }], { body: '' }, owner, 20000); assert.equal(r.ok, false, r.detail); });
test('radix checkbox whose name equals its label', async () => {
  pages = { '/c': { body: '<form><div style="padding:40px"><button type=button role=checkbox aria-checked=false id=t style="width:16px;height:16px;padding:0" onclick="this.setAttribute(\'aria-checked\',\'true\')"></button><input type=checkbox aria-hidden=true tabindex=-1 name=terms style="position:absolute;pointer-events:none;opacity:0;margin:0;transform:translateX(-100%);width:16px;height:16px"><label for=t>Terms</label></div></form>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Terms$/i); });
test('signed in: aria-hidden native checkbox inside its label', async () => {
  pages = { '/c': { body: '<label><input type=checkbox aria-hidden=true name=t> Accept terms</label>' } };
  await session.page().goto(base + '/c'); await session.page().check(/^Accept terms$/i); });
test('signed in: two-factor in the blurb, optional company code', async () => {
  const r = await go(form(CRED + '<label>Company code (optional) <input name="company"></label>', '<p>Protected by two-factor authentication</p>'), [{ body: CH }, HOME], { body: 'Dashboard' }, admin);
  assert.equal(sent[0]?.company, '', JSON.stringify(sent) + r.detail); });
test('signed in: two-factor available line, company code', async () => {
  const r = await go(form(CRED + '<label>Company code (optional) <input name="company"></label>', '<p>Two-factor authentication available</p>'), [{ body: CH }, HOME], { body: 'Dashboard' }, admin);
  assert.equal(sent[0]?.company, '', JSON.stringify(sent) + r.detail); });
test('a page that asks for the address, the password and the code at once gets all three', async () => {
  const r = await go(form(CRED + '<label>Verification code <input name="code"></label>'), [HOME], { body: '<h1>Dashboard</h1>' }, admin);
  assert.equal(r.ok, true, r.detail);
  assert.equal(sent.length, 1, 'one press sends the form');
  assert.match(sent[0]!.code ?? '', /^\d{6}$/);
  assert.ok(r.secrets?.includes(sent[0]!.code), 'the code is not handed back to be scrubbed'); });
