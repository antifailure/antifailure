import { test } from 'node:test';
import assert from 'node:assert/strict';
import { applySessionBundle, type SessionTarget } from '../src/sessionstore.ts';
import type { SessionBundle, SessionItem } from '../src/inbox.ts';

/** Creates a fake SessionTarget that records calls. */
function createFakeTarget() {
  const cookies: Array<{
    name: string;
    value: string;
    url: string;
    sameSite?: 'Lax' | 'Strict' | 'None';
    httpOnly?: boolean;
    secure?: boolean;
    expires?: number;
  }> = [];
  const initScripts: Array<[(arg: unknown) => void | Promise<void>, unknown]> = [];

  return {
    async addCookies(c: readonly {
      name: string;
      value: string;
      url: string;
      sameSite?: 'Lax' | 'Strict' | 'None';
      httpOnly?: boolean;
      secure?: boolean;
      expires?: number;
    }[]) {
      cookies.push(...c);
    },
    async addInitScript<Arg>(script: (arg: Arg) => void | Promise<void>, arg: Arg) {
      initScripts.push([script as (arg: unknown) => void | Promise<void>, arg]);
    },
    get cookies() {
      return cookies;
    },
    get initScripts() {
      return initScripts;
    },
  } as const;
}

function cookieBundle(items: SessionItem[]): SessionBundle {
  return { storage: 'cookie', items };
}

function localStorageBundle(items: SessionItem[]): SessionBundle {
  return { storage: 'local_storage', items };
}

function item(kind: 'cookie' | 'local_storage', name: string, value: string): SessionItem {
  return { kind, name, value };
}

test('cookie bundle: addCookies called once with exact cookies, url equals baseURL, httpOnly false, secure false for http', async () => {
  const target = createFakeTarget();
  const bundle = cookieBundle([
    item('cookie', 'session-id', 'abc123'),
    item('cookie', 'csrf-token', 'xyz789'),
  ]);
  await applySessionBundle(target, bundle, 'http://localhost:3000');

  assert.equal(target.cookies.length, 2);
  assert.equal(target.cookies[0]!.name, 'session-id');
  assert.equal(target.cookies[0]!.value, 'abc123');
  assert.equal(target.cookies[0]!.url, 'http://localhost:3000');
  assert.equal(target.cookies[0]!.sameSite, 'Lax');
  assert.equal(target.cookies[0]!.httpOnly, false);
  assert.equal(target.cookies[0]!.secure, false);
  assert.equal(target.cookies[1]!.name, 'csrf-token');
  assert.equal(target.cookies[1]!.value, 'xyz789');
  assert.equal(target.cookies[1]!.url, 'http://localhost:3000');
  assert.equal(target.cookies[1]!.secure, false);
});

test('cookie bundle: secure true for https', async () => {
  const target = createFakeTarget();
  const bundle = cookieBundle([item('cookie', 'session-id', 'abc123')]);
  await applySessionBundle(target, bundle, 'https://app.example.com');

  assert.equal(target.cookies.length, 1);
  assert.equal(target.cookies[0]!.secure, true);
});

test('chunked cookie pair (sb-x-auth-token.0 and .1) both installed in order', async () => {
  const target = createFakeTarget();
  const bundle = cookieBundle([
    item('cookie', 'sb-x-auth-token.0', 'part-one'),
    item('cookie', 'sb-x-auth-token.1', 'part-two'),
  ]);
  await applySessionBundle(target, bundle, 'http://localhost:3000');

  assert.equal(target.cookies.length, 2);
  assert.equal(target.cookies[0]!.name, 'sb-x-auth-token.0');
  assert.equal(target.cookies[0]!.value, 'part-one');
  assert.equal(target.cookies[1]!.name, 'sb-x-auth-token.1');
  assert.equal(target.cookies[1]!.value, 'part-two');
});

test('local_storage bundle: addInitScript called once, script stores items, setItem throwing does not abort loop', async () => {
  const target = createFakeTarget();
  const bundle = localStorageBundle([
    item('local_storage', 'user-id', '42'),
    item('local_storage', 'auth-token', 'SECRET-VALUE-1'),
  ]);
  await applySessionBundle(target, bundle, 'http://localhost:3000');

  assert.equal(target.initScripts.length, 1);
  const [script, arg] = target.initScripts[0]!;
  assert.ok(Array.isArray(arg));
  assert.equal((arg as readonly { name: string; value: string }[]).length, 2);

  // Execute the captured script against a fake window.
  const originalWindow = globalThis.window;
  const stored: Record<string, string> = {};
  let throwCount = 0;
  globalThis.window = {
    localStorage: {
      setItem(key: string, value: string) {
        if (key === 'throw') {
          throwCount++;
          throw new Error('storage full');
        }
        stored[key] = value;
      },
    },
  } as unknown as Window & typeof globalThis;

  try {
    // First call with normal items
    script(arg);
    assert.equal(stored['user-id'], '42');
    assert.equal(stored['auth-token'], 'SECRET-VALUE-1');

    // Second call with a throwing item mixed in - should not abort
    const throwingArg = [
      { name: 'first', value: '1' },
      { name: 'throw', value: 'boom' },
      { name: 'third', value: '3' },
    ];
    script(throwingArg);
    assert.equal(stored['first'], '1');
    assert.equal(stored['third'], '3');
    assert.equal(throwCount, 1);
  } finally {
    globalThis.window = originalWindow;
  }
});

test('mismatched kinds ignored; nothing left throws with no value in message', async () => {
  const target = createFakeTarget();
  const bundle: SessionBundle = {
    storage: 'cookie',
    items: [
      item('local_storage', 'ignored', 'SECRET-VALUE-1'),
      item('local_storage', 'also-ignored', 'another-secret'),
    ],
  };

  await assert.rejects(
    applySessionBundle(target, bundle, 'http://localhost:3000'),
    (err: Error) => {
      assert.equal(err.message, 'the session bundle held nothing to install');
      assert.ok(!err.message.includes('SECRET-VALUE-1'));
      assert.ok(!err.message.includes('another-secret'));
      return true;
    },
  );
  // No calls should have been made
  assert.equal(target.cookies.length, 0);
  assert.equal(target.initScripts.length, 0);
});

test('invalid baseURL throws with no values in message', async () => {
  const target = createFakeTarget();
  const bundle = cookieBundle([item('cookie', 'session-id', 'SECRET-VALUE-1')]);

  await assert.rejects(
    applySessionBundle(target, bundle, 'javascript:alert(1)'),
    (err: Error) => {
      assert.equal(err.message, 'the environment address is not a web address');
      assert.ok(!err.message.includes('SECRET-VALUE-1'));
      return true;
    },
  );

  await assert.rejects(
    applySessionBundle(target, bundle, 'not a url'),
    (err: Error) => {
      assert.equal(err.message, 'the environment address is not a web address');
      assert.ok(!err.message.includes('SECRET-VALUE-1'));
      return true;
    },
  );
});

test('local_storage bundle with only cookie items throws', async () => {
  const target = createFakeTarget();
  const bundle: SessionBundle = {
    storage: 'local_storage',
    items: [item('cookie', 'session-id', 'abc123')],
  };

  await assert.rejects(
    applySessionBundle(target, bundle, 'http://localhost:3000'),
    (err: Error) => {
      assert.equal(err.message, 'the session bundle held nothing to install');
      return true;
    },
  );
  assert.equal(target.initScripts.length, 0);
});

test('empty bundle throws', async () => {
  const target = createFakeTarget();
  const bundle: SessionBundle = { storage: 'cookie', items: [] };

  await assert.rejects(
    applySessionBundle(target, bundle, 'http://localhost:3000'),
    (err: Error) => {
      assert.equal(err.message, 'the session bundle held nothing to install');
      return true;
    },
  );
});