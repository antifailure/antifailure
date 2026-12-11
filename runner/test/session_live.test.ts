// Session installation proven live in a real browser against a real server.
// This test verifies that installSession correctly places cookies and localStorage
// items so the application's auth library finds them on every navigation.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer as createHTTP, type Server as HTTPServer, type IncomingMessage, type ServerResponse } from 'node:http';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { signIn, type Persona } from '../src/login.ts';
import type { InboxSource, SessionBundle, SessionItem } from '../src/inbox.ts';

/** Escapes HTML special characters. */
function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/** A tiny HTTP server with two test endpoints. */
interface TestServer {
  server: HTTPServer;
  baseURL: Promise<string>;
  seenCookies: string[];
}

function makeTestServer(): TestServer {
  const seenCookies: string[] = [];
  const server = createHTTP((req: IncomingMessage, res: ServerResponse) => {
    const url = new URL(req.url ?? '/', `http://127.0.0.1:${(server.address() as { port: number }).port}`);
    if (url.pathname === '/cookie-echo') {
      const cookieHeader = req.headers.cookie ?? '';
      seenCookies.push(cookieHeader);
      const body = `<html><body><pre id="seen">${escapeHtml(cookieHeader)}</pre></body></html>`;
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(body);
      return;
    }
    if (url.pathname === '/ls') {
      const key = url.searchParams.get('key') ?? 'sb-abcdefghijklmnopqrst-auth-token';
      const html = `<html><body>
<div id="v"></div>
<script>
  const key = ${JSON.stringify(key)};
  document.getElementById('v').textContent = localStorage.getItem(key) ?? 'none';
</script>
</body></html>`;
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(html);
      return;
    }
    res.writeHead(404);
    res.end('not found');
  });

  const baseURL = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(typeof addr === 'object' && addr ? `http://127.0.0.1:${addr.port}` : '');
    });
  });

  return { server, baseURL, seenCookies };
}

/** Creates a fake InboxSource that returns a cookie session bundle. */
function makeCookieInbox(): InboxSource {
  const items: SessionItem[] = [
    { kind: 'cookie', name: 'sb-abcdefghijklmnopqrst-auth-token.0', value: 'base64-AAAA' },
    { kind: 'cookie', name: 'sb-abcdefghijklmnopqrst-auth-token.1', value: 'BBBB' },
  ];
  const bundle: SessionBundle = { storage: 'cookie', items };
  return {
    list: async () => [],
    session: async () => bundle,
  };
}

/** Creates a fake InboxSource that returns a localStorage session bundle. */
function makeLocalStorageInbox(): InboxSource {
  const value = JSON.stringify({ access_token: 'at', refresh_token: 'rt' });
  const items: SessionItem[] = [
    { kind: 'local_storage', name: 'sb-abcdefghijklmnopqrst-auth-token', value },
  ];
  const bundle: SessionBundle = { storage: 'local_storage', items };
  return {
    list: async () => [],
    session: async () => bundle,
  };
}

/** A persona that signs in via session. */
const sessionPersona: Persona = {
  name: 'owner',
  email: 'owner@example.test',
  login: 'session',
};

test('cookie bundle installs chunked cookies and they are sent with requests', async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-session-'));
  const { server, baseURL, seenCookies } = makeTestServer();
  const base = await baseURL;
  const inbox = makeCookieInbox();

  const session = await Session.open({ artifacts, headless: true });
  try {
    const page = session.page();
    const result = await signIn(page, sessionPersona, { baseURL: base, inbox });
    assert.equal(result.ok, true, `signIn failed: ${result.detail}`);

    await page.goto(`${base}/cookie-echo`);
    const text = await page.text();

    // The page body contains the cookie header echoed back.
    assert.ok(text.includes('sb-abcdefghijklmnopqrst-auth-token.0=base64-AAAA'), 'first chunk missing from page');
    assert.ok(text.includes('sb-abcdefghijklmnopqrst-auth-token.1=BBBB'), 'second chunk missing from page');

    // The server also saw the cookie header on the request.
    assert.ok(seenCookies.length >= 1, 'server received no requests');
    const serverCookie = seenCookies[0] ?? '';
    assert.ok(serverCookie.includes('sb-abcdefghijklmnopqrst-auth-token.0=base64-AAAA'), 'server did not see first chunk');
    assert.ok(serverCookie.includes('sb-abcdefghijklmnopqrst-auth-token.1=BBBB'), 'server did not see second chunk');
  } finally {
    await session.close('cookie-bundle');
    server.close();
  }
});

test('local storage bundle installs the token and the page script reads it', async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-session-'));
  const { server, baseURL } = makeTestServer();
  const base = await baseURL;
  const inbox = makeLocalStorageInbox();

  const session = await Session.open({ artifacts, headless: true });
  try {
    const page = session.page();
    const result = await signIn(page, sessionPersona, { baseURL: base, inbox });
    assert.equal(result.ok, true, `signIn failed: ${result.detail}`);

    await page.goto(`${base}/ls`);
    const text = await page.text();

    // The init script ran before page scripts, so localStorage is populated.
    assert.ok(text.includes('{"access_token":"at","refresh_token":"rt"}'), 'localStorage value not found in page text');
  } finally {
    await session.close('local-storage-bundle');
    server.close();
  }
});

test('falsification: without signIn the cookies are not present', async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-session-'));
  const { server, baseURL, seenCookies } = makeTestServer();
  const base = await baseURL;

  const session = await Session.open({ artifacts, headless: true });
  try {
    const page = session.page();
    // NOTE: deliberately NOT calling signIn here.
    await page.goto(`${base}/cookie-echo`);
    const text = await page.text();

    // The page should not contain the session cookie names.
    assert.ok(!text.includes('sb-abcdefghijklmnopqrst-auth-token.0'), 'cookie chunk 0 leaked without signIn');
    assert.ok(!text.includes('sb-abcdefghijklmnopqrst-auth-token.1'), 'cookie chunk 1 leaked without signIn');

    // The server should have seen an empty or unrelated cookie header.
    assert.ok(seenCookies.length >= 1, 'server received no requests');
    const serverCookie = seenCookies[0] ?? '';
    assert.ok(!serverCookie.includes('sb-abcdefghijklmnopqrst-auth-token'), 'server saw session cookie without signIn');
  } finally {
    await session.close('falsification');
    server.close();
  }
});

test('local_storage bundle scoped to origin: second origin sees none, first origin sees session', async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-session-'));

  // First server (the app's origin) - where session is installed.
  const { server: server1, baseURL: baseURL1 } = makeTestServer();
  const base1 = await baseURL1;

  // Second server (different origin - different port) - should NOT see the session.
  const { server: server2, baseURL: baseURL2 } = makeTestServer();
  const base2 = await baseURL2;

  // Verify they are different origins (different ports).
  const origin1 = new URL(base1).origin;
  const origin2 = new URL(base2).origin;
  assert.notEqual(origin1, origin2, 'servers must be on different origins');

  const inbox = makeLocalStorageInbox();

  const session = await Session.open({ artifacts, headless: true });
  try {
    const page = session.page();
    const result = await signIn(page, sessionPersona, { baseURL: base1, inbox });
    assert.equal(result.ok, true, `signIn failed: ${result.detail}`);

    // Navigate to the SECOND origin's /ls page - should show 'none'.
    await page.goto(`${base2}/ls?key=sb-abcdefghijklmnopqrst-auth-token`);
    const textOther = await page.text();
    assert.ok(textOther.includes('none'), `expected 'none' on other origin, got: ${textOther}`);

    // Navigate to the FIRST origin's /ls page - should show the session.
    await page.goto(`${base1}/ls?key=sb-abcdefghijklmnopqrst-auth-token`);
    const textOwn = await page.text();
    assert.ok(textOwn.includes('{"access_token":"at","refresh_token":"rt"}'), `session not found on own origin, got: ${textOwn}`);
  } finally {
    await session.close('origin-scoping');
    server1.close();
    server2.close();
  }
});