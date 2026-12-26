// A dropdown, a checkbox and a radio are chosen, never typed into.
//
// Typing into any of them throws. A required <select> (a country, a role, a
// plan) made the declared planner type into it, so every attempt of every
// workflow that reached the form was blocked. A checkbox named "Show
// password" or "Email me updates" matched the identity table, so an
// exploration typed into it, and the throw was reported as a finding against
// the application: a control a person could not reach.
//
// Against a real Chromium, because the throw is the browser's.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';
import { explore } from '../src/explore.ts';
import { chosen } from '../src/workflow.ts';

const JOIN = `<!doctype html><html><body><h1>Join</h1><form action="/done" method="get">
<label>Email <input name="email" type="email" required></label>
<label for="c">Country</label><select id="c" name="country" required>
  <option value="">Choose...</option><option value="" disabled>----</option>
  <option value="uk">United Kingdom</option><option value="fr">France</option></select>
<button type="submit">Sign up</button></form></body></html>`;

const SIGNUP = `<!doctype html><html><body><h1>Create your account</h1><form action="/done" method="get">
<label>Password <input name="pw" type="password"></label>
<label><input type="checkbox" name="show"> Show password</label>
<label><input type="checkbox" name="news"> Email me updates</label>
<button type="submit">Continue</button></form></body></html>`;

const PLAN = `<!doctype html><html><body><h1>Pick a plan</h1><form action="/done" method="get">
<label for="p">Plan</label><select id="p" name="country" required>
  <option value="">Choose...</option>
  <optgroup label="Retired" disabled><option value="legacy">Legacy</option></optgroup>
  <option value="pro">Pro</option></select>
<button type="submit">Continue</button></form></body></html>`;

const OFFERED = [...`${JOIN}${PLAN}`.matchAll(/<option value="(\w+)"/g)].map((m) => m[1]!);

function done(url: URL): string {
  // The page says what the form sent, so a test can see the choice was made.
  // Only a value one of the forms offers, so the page never repeats an address.
  const country = OFFERED.find((value) => value === url.searchParams.get('country'));
  return `<!doctype html><html><body><h1>Welcome aboard</h1>${country ? `<p>Country: ${country}</p><p>sent-${country}</p>` : ''}</body></html>`;
}

async function site(): Promise<{ base: string; server: Server }> {
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://x');
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(url.pathname === '/done' ? done(url) : url.pathname === '/signup' ? SIGNUP : url.pathname === '/plan' ? PLAN : JOIN);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const port = (server.address() as { port: number }).port;
  return { base: `http://127.0.0.1:${port}`, server };
}

test('dropdowns, checkboxes and radios are chosen fields, and text fields are not', () => {
  for (const type of ['select-one', 'select-multiple', 'checkbox', 'radio']) assert.equal(chosen(type), true, type);
  for (const type of ['text', 'email', 'password', 'textarea', 'tel']) assert.equal(chosen(type), false, type);
});

test('a form with a required dropdown is sent with the first real option chosen', async () => {
  const { base, server } = await site();
  const artifacts = mkdtempSync(join(tmpdir(), 'af-chosen-'));
  try {
    const [result] = await run({
      baseURL: base, artifacts, personas: [], attempts: 1, headless: true,
      workflows: [{ name: 'join', description: 'Sign up', expect: ['Welcome aboard'], startPath: '/' }],
    });
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
    assert.ok(result!.steps.some((s) => /Choose Country/.test(s)), JSON.stringify(result!.steps));
  } finally {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('a dropdown the workflow answers is sent with the option it named', async () => {
  const { base, server } = await site();
  const artifacts = mkdtempSync(join(tmpdir(), 'af-chosen-'));
  try {
    const [result] = await run({
      baseURL: base, artifacts, personas: [], attempts: 1, headless: true,
      workflows: [{
        name: 'join', description: 'Sign up', expect: ['Welcome aboard', 'sent-fr'], startPath: '/',
        answers: { Country: 'France' },
      }],
    });
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
  } finally {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('an option inside a disabled group is never the one chosen', async () => {
  const { base, server } = await site();
  const artifacts = mkdtempSync(join(tmpdir(), 'af-chosen-'));
  try {
    const [result] = await run({
      baseURL: base, artifacts, personas: [], attempts: 1, headless: true,
      workflows: [{ name: 'plan', description: 'Pick a plan', expect: ['Welcome aboard', 'sent-pro'], startPath: '/plan' }],
    });
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
  } finally {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('an exploration never types into a checkbox, so it reports nothing about one it could not type into', async () => {
  const { base, server } = await site();
  const artifacts = mkdtempSync(join(tmpdir(), 'af-chosen-'));
  try {
    const [result] = await explore({
      baseURL: base, artifacts, personas: [],
      goals: [{ name: 'signup', goal: 'Welcome aboard', seed: 's1', startPath: '/signup' }],
    });
    assert.notEqual(result!.outcome.cause, 'runner-failure', result!.outcome.detail);
    assert.doesNotMatch(result!.outcome.detail, /cannot be filled/);
    assert.deepEqual(result!.steps.filter((s) => /Show password|Email me updates/.test(s)), [], JSON.stringify(result!.steps));
    assert.deepEqual(result!.findings.filter((f) => f.kind === 'unpressable_control'), [], JSON.stringify(result!.findings));
  } finally {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});
