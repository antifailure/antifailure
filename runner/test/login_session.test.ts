import { test } from 'node:test';
import assert from 'node:assert/strict';
import { signIn, FIELD, type Page, type Persona } from '../src/login.ts';
import type { InboxSource, SessionBundle, Match, Message } from '../src/inbox.ts';
import { CommandInbox, EngineOutputError, InboxTimeout } from '../src/inbox.ts';

/** FakePage records what was typed and pressed, and answers with whatever the
 *  test says the application would show. */
class FakePage implements Page {
  filled: Record<string, string> = {};
  clicked: string[] = [];
  visited: string[] = [];
  outcome: RegExp | null;
  current = 'https://app.test/login';
  installedSession: SessionBundle | null = null;
  installedBaseURL: string | null = null;

  constructor(outcome: RegExp | null) { this.outcome = outcome; }

  signInAt: readonly string[] | null = null;

  async goto(url: string) { this.visited.push(url); this.current = url; }
  async fill(field: RegExp, value: string) { this.filled[field.source] = value; }
  checked: string[] = [];
  async check(field: RegExp) { this.checked.push(field.source); }
  async has(_field: RegExp) {
    if (this.signInAt === null) return true;
    return this.signInAt.some((p) => this.current.endsWith(p));
  }
  onClick: (() => void) | undefined;

  async click(control: RegExp) {
    this.clicked.push(control.source);
    this.onClick?.();
  }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    if (this.outcome === null) return null;
    return patterns.find((p) => p.source === this.outcome!.source) ?? null;
  }
  async text() { return ''; }
  url() { return this.current; }

  async installSession(bundle: SessionBundle, baseURL: string): Promise<void> {
    this.installedSession = bundle;
    this.installedBaseURL = baseURL;
  }
}

class FakePageNoInstallSession implements Page {
  filled: Record<string, string> = {};
  clicked: string[] = [];
  visited: string[] = [];
  outcome: RegExp | null;
  current = 'https://app.test/login';

  constructor(outcome: RegExp | null) { this.outcome = outcome; }

  signInAt: readonly string[] | null = null;

  async goto(url: string) { this.visited.push(url); this.current = url; }
  async fill(field: RegExp, value: string) { this.filled[field.source] = value; }
  checked: string[] = [];
  async check(field: RegExp) { this.checked.push(field.source); }
  async has(_field: RegExp) {
    if (this.signInAt === null) return true;
    return this.signInAt.some((p) => this.current.endsWith(p));
  }
  onClick: (() => void) | undefined;

  async click(control: RegExp) {
    this.clicked.push(control.source);
    this.onClick?.();
  }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    if (this.outcome === null) return null;
    return patterns.find((p) => p.source === this.outcome!.source) ?? null;
  }
  async text() { return ''; }
  url() { return this.current; }
  // No installSession method
}

class FakeInboxWithSession implements InboxSource {
  sessionCalls: string[] = [];
  sessionResult: SessionBundle | Error;
  messages: Message[] = [];

  constructor(sessionResult: SessionBundle | Error) {
    this.sessionResult = sessionResult;
  }

  async list(limit: number): Promise<readonly Message[]> {
    return this.messages;
  }

  async session(persona: string): Promise<SessionBundle> {
    this.sessionCalls.push(persona);
    if (this.sessionResult instanceof Error) throw this.sessionResult;
    return this.sessionResult;
  }
}

const owner: Persona = {
  name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'session',
};

const validBundle: SessionBundle = {
  storage: 'cookie',
  items: [
    { kind: 'cookie', name: 'session_id', value: 'abc123' },
    { kind: 'local_storage', name: 'auth_token', value: 'xyz789' },
  ],
};

test('login session with inbox.session and page.installSession calls installSession once', async () => {
  const page = new FakePage(/dashboard/i);
  const inbox = new FakeInboxWithSession(validBundle);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, true);
  assert.equal(result.blocked, false);
  assert.match(result.detail, /was not used/);
  assert.equal(inbox.sessionCalls.length, 1);
  assert.equal(inbox.sessionCalls[0], 'owner');
  assert.equal(page.installedSession, validBundle);
  assert.equal(page.installedBaseURL, 'https://app.test');
  assert.equal(page.visited.length, 0, 'must not call goto');
  assert.equal(page.filled[FIELD.email.source], undefined, 'must not fill email');
  assert.equal(page.clicked.length, 0, 'must not click');
});

test('login session with no inbox is blocked', async () => {
  const page = new FakePage(/dashboard/i);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.match(result.detail, /nothing is available to make it/);
});

test('login session with page without installSession is blocked', async () => {
  const page = new FakePageNoInstallSession(/dashboard/i);
  const inbox = new FakeInboxWithSession(validBundle);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'This browser cannot install a session.');
});

test('login session with inbox.session rejecting plain error is blocked with fixed environment message', async () => {
  const page = new FakePage(/dashboard/i);
  const inbox = new FakeInboxWithSession(new Error('session unavailable'));

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'The environment could not make the sign in for owner.');
});

test('login none still returns ok with no calls', async () => {
  const page = new FakePage(null);
  const nonePersona: Persona = { ...owner, login: 'none' };

  const result = await signIn(page, nonePersona, {
    baseURL: 'https://app.test', timeoutMs: 1_000,
  });

  assert.equal(result.ok, true);
  assert.equal(result.blocked, false);
  assert.equal(page.visited.length, 0);
  assert.equal(page.filled[FIELD.email.source], undefined);
  assert.equal(page.clicked.length, 0);
});

test('CommandInbox.session builds correct args', async () => {
  let capturedArgs: readonly string[] | null = null;
  const run = async (args: readonly string[]): Promise<string> => {
    capturedArgs = args;
    return JSON.stringify({
      storage: 'cookie',
      items: [{ kind: 'cookie', name: 'session_id', value: 'abc123' }],
    });
  };
  const inbox = new CommandInbox(run);

  const bundle = await inbox.session('owner');

  assert.deepEqual(capturedArgs, ['personas', 'session', 'owner', '-o', 'json']);
  assert.equal(bundle.storage, 'cookie');
  assert.equal(bundle.items.length, 1);
});

test('CommandInbox.session rejects invalid storage value', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookies',
    items: [{ kind: 'cookie', name: 'session_id', value: 'secret-value' }],
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      assert.ok(!err.message.includes('secret-value'), 'must not leak item values');
      return true;
    }
  );
});

test('CommandInbox.session rejects empty items array', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookie',
    items: [],
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

test('CommandInbox.session rejects missing items', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookie',
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

test('CommandInbox.session rejects item with invalid kind', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookie',
    items: [{ kind: 'session_storage', name: 'session_id', value: 'secret-value' }],
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      assert.ok(!err.message.includes('secret-value'), 'must not leak item values');
      return true;
    }
  );
});

test('CommandInbox.session rejects item with missing name or value', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookie',
    items: [{ kind: 'cookie', name: 'session_id' }],
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

test('CommandInbox.session rejects non-object items', async () => {
  const run = async (): Promise<string> => JSON.stringify({
    storage: 'cookie',
    items: ['not an object'],
  });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

test('CommandInbox.session rejects non-object root', async () => {
  const run = async (): Promise<string> => '"not an object"';
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

class FakePageFailingInstallSession implements Page {
  filled: Record<string, string> = {};
  clicked: string[] = [];
  visited: string[] = [];
  outcome: RegExp | null;
  current = 'https://app.test/login';
  installError: Error;

  constructor(installError: Error) {
    this.outcome = /dashboard/i;
    this.installError = installError;
  }

  signInAt: readonly string[] | null = null;

  async goto(url: string) { this.visited.push(url); this.current = url; }
  async fill(field: RegExp, value: string) { this.filled[field.source] = value; }
  checked: string[] = [];
  async check(field: RegExp) { this.checked.push(field.source); }
  async has(_field: RegExp) {
    if (this.signInAt === null) return true;
    return this.signInAt.some((p) => this.current.endsWith(p));
  }
  onClick: (() => void) | undefined;

  async click(control: RegExp) {
    this.clicked.push(control.source);
    this.onClick?.();
  }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    if (this.outcome === null) return null;
    return patterns.find((p) => p.source === this.outcome!.source) ?? null;
  }
  async text() { return ''; }
  url() { return this.current; }

  async installSession(_bundle: SessionBundle, _baseURL: string): Promise<void> {
    throw this.installError;
  }
}

test('login session installSession rejecting is blocked with persona name and error text, no page calls', async () => {
  const installError = new Error('the session bundle held nothing to install');
  const page = new FakePageFailingInstallSession(installError);
  const inbox = new FakeInboxWithSession(validBundle);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.match(result.detail, /owner/);
  assert.match(result.detail, /the session bundle held nothing to install/);
  assert.equal(page.visited.length, 0, 'goto must not be called');
  assert.equal(Object.keys(page.filled).length, 0, 'fill must not be called');
  assert.equal(page.clicked.length, 0, 'click must not be called');
});

test('login session installSession rejecting passes installer error text but not bundle values', async () => {
  const canaryError = new Error('CANARY-VALUE-1');
  const page = new FakePageFailingInstallSession(canaryError);
  const bundleWithCanary: SessionBundle = {
    storage: 'cookie',
    items: [{ kind: 'cookie', name: 'session_id', value: 'COOKIE-VALUE-CANARY' }],
  };
  const inbox = new FakeInboxWithSession(bundleWithCanary);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.match(result.detail, /CANARY-VALUE-1/);
  assert.ok(!result.detail.includes('COOKIE-VALUE-CANARY'), 'bundle item value must not appear in detail');
});

test('login session successful install detail mentions storage kind not values', async () => {
  const page = new FakePage(/dashboard/i);
  const inbox = new FakeInboxWithSession(validBundle);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, true);
  assert.equal(result.blocked, false);
  assert.match(result.detail, /cookie/);
  assert.ok(!result.detail.includes('abc123'), 'cookie value must not appear in detail');
  assert.ok(!result.detail.includes('xyz789'), 'localStorage value must not appear in detail');
});

class FakeInboxWithSessionEngineError implements InboxSource {
  sessionError: Error;
  messages: Message[] = [];

  constructor(sessionError: Error) {
    this.sessionError = sessionError;
  }

  async list(limit: number): Promise<readonly Message[]> {
    return this.messages;
  }

  async session(persona: string): Promise<SessionBundle> {
    throw this.sessionError;
  }
}

test('login session with EngineOutputError from inbox.session returns blocked with fixed message, no canary', async () => {
  const page = new FakePage(/dashboard/i);
  const engineError = new EngineOutputError('The engine returned a session in a shape the runner does not know.');
  const inbox = new FakeInboxWithSessionEngineError(engineError);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'The engine returned a session in a shape the runner does not know.');
  assert.ok(!result.detail.includes('TOKEN-CANARY'), 'canary must not appear in detail');
});

test('login session with InboxTimeout from inbox.session returns blocked with timeout message', async () => {
  const page = new FakePage(/dashboard/i);
  const timeoutError = new InboxTimeout({ hasCode: true }, []);
  const inbox = new FakeInboxWithSessionEngineError(timeoutError);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.match(result.detail, /No message matching/);
});

test('login session with plain Error from inbox.session returns blocked with fixed environment message', async () => {
  const page = new FakePage(/dashboard/i);
  const plainError = new Error('CODE-CANARY-3');
  const inbox = new FakeInboxWithSessionEngineError(plainError);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'The environment could not make the sign in for owner.');
  assert.ok(!result.detail.includes('CODE-CANARY-3'), 'canary must not appear in detail');
});

test('login session with CommandInbox run throwing canary yields EngineOutputError fixed message', async () => {
  const page = new FakePage(/dashboard/i);
  const run = async (): Promise<string> => { throw new Error('af failed: TOKEN-CANARY-ACCESS'); };
  const inbox = new CommandInbox(run);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'The engine could not be asked for a session.');
  assert.ok(!result.detail.includes('TOKEN-CANARY-ACCESS'), 'canary must not appear in detail');
});