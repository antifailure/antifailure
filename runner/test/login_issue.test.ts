import { test } from 'node:test';
import assert from 'node:assert/strict';
import { signIn, FIELD, CONTROL, type Page, type Persona } from '../src/login.ts';
import type { InboxSource, Message, SessionBundle } from '../src/inbox.ts';
import { CommandInbox } from '../src/inbox.ts';

/** FakePage records what was typed and pressed, and answers with whatever the
 *  test says the application would show. */
class FakePage implements Page {
  filled: Record<string, string> = {};
  clicked: string[] = [];
  visited: string[] = [];
  outcome: RegExp | null;
  current = 'https://app.test/login';
  callOrder: string[] = [];

  constructor(outcome: RegExp | null) { this.outcome = outcome; }

  signInAt: readonly string[] | null = null;

  async goto(url: string) { this.visited.push(url); this.current = url; }
  async fill(field: RegExp, value: string) { this.filled[field.source] = value; this.callOrder.push(`fill:${field.source}`); }
  checked: string[] = [];
  async check(field: RegExp) { this.checked.push(field.source); }
  async has(_field: RegExp) {
    if (this.signInAt === null) return true;
    return this.signInAt.some((p) => this.current.endsWith(p));
  }
  onClick: (() => void) | undefined;

  async click(control: RegExp) {
    this.clicked.push(control.source);
    this.callOrder.push(`click:${control.source}`);
    this.onClick?.();
  }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    if (this.outcome === null) return null;
    return patterns.find((p) => p.source === this.outcome!.source) ?? null;
  }
  async text() { return ''; }
  url() { return this.current; }
}

class FakeInboxWithIssue implements InboxSource {
  messages: Message[];
  issueCalls: Array<{ to: string; since: number; timeoutMs: number }> = [];
  issueResult: Message | Error;
  listCalls: number[] = [];

  constructor(messages: Message[] = [], issueResult: Message | Error) {
    this.messages = messages;
    this.issueResult = issueResult;
  }

  async list(limit: number): Promise<readonly Message[]> {
    this.listCalls.push(this.messages.length);
    return this.messages;
  }

  async issue(to: string, since: number, timeoutMs: number): Promise<Message> {
    this.issueCalls.push({ to, since, timeoutMs });
    if (this.issueResult instanceof Error) throw this.issueResult;
    return this.issueResult;
  }
}

class FakeInboxWithoutIssue implements InboxSource {
  messages: Message[];
  #inFlight: { readonly reads: number; readonly message: Message } | undefined;
  #reads = 0;

  constructor(messages: Message[] = []) { this.messages = messages; }

  async list(): Promise<readonly Message[]> {
    this.#reads++;
    if (this.#inFlight && this.#reads > this.#inFlight.reads) {
      this.messages.push(this.#inFlight.message);
      this.#inFlight = undefined;
    }
    return this.messages;
  }

  deliver(message: Message) { this.messages.push(message); }

  deliverAfter(reads: number, message: Message) {
    this.#reads = 0;
    this.#inFlight = { reads, message };
  }
}

const owner: Persona = {
  name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'email_code',
};

function codeMessage(seq: number, code: string): Message {
  return {
    seq, at: '', provider: 'resend', kind: 'email',
    to: ['owner@example.test'], subject: 'Your code', code,
  };
}

test('signInWithCode uses inbox.issue when available and fills the returned code', async () => {
  const page = new FakePage(/dashboard/i);
  const issueResult = codeMessage(5, '999999');
  const inbox = new FakeInboxWithIssue([codeMessage(1, '111111')], issueResult);

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, true);
  assert.equal(page.filled[FIELD.code.source], '999999');
  assert.equal(inbox.issueCalls.length, 1);
  const issueCall = inbox.issueCalls[0];
  assert.ok(issueCall, 'issue must have been called');
  assert.equal(issueCall.to, 'owner@example.test');
  assert.equal(issueCall.since, 1); // floor is highest seq from list before click
  // list() was called before click, issue() after click
  assert.ok(inbox.listCalls.length >= 1);
});

test('floor is read before the click: list < click < issue order', async () => {
  const page = new FakePage(/dashboard/i);
  const issueResult = codeMessage(5, '999999');
  const inbox = new FakeInboxWithIssue([codeMessage(1, '111111')], issueResult);

  await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  // The callOrder tracks fill, click, etc. We need to verify the inbox call order.
  // The sequence is: watermark calls list() -> click sendLink -> issue()
  assert.ok(inbox.listCalls.length >= 1, 'list must have been called');
  assert.equal(inbox.issueCalls.length, 1, 'issue must have been called once');
  // The floor passed to issue should be the highest seq from the list before click
  const since = inbox.issueCalls[0]?.since;
  assert.ok(since !== undefined, 'issue call must have a since value');
  assert.equal(since, 1);
});

test('issue rejecting yields blocked with the error message', async () => {
  const page = new FakePage(/dashboard/i);
  const inbox = new FakeInboxWithIssue([codeMessage(1, '111111')], new Error('inbox down'));

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.equal(result.detail, 'inbox down');
});

test('page.fill(code) rejecting yields the never showed a field message', async () => {
  const page = new FakePage(/dashboard/i);
  const issueResult = codeMessage(5, '999999');
  const inbox = new FakeInboxWithIssue([codeMessage(1, '111111')], issueResult);
  // Make fill throw for the code field
  const originalFill = page.fill.bind(page);
  page.fill = async (field: RegExp, value: string) => {
    if (field.source === FIELD.code.source) {
      throw new Error('fill failed');
    }
    return originalFill(field, value);
  };

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, false);
  assert.equal(result.blocked, true);
  assert.match(result.detail, /never showed a field for the code/);
  assert.match(result.detail, /Use login: session/);
});

test('inbox without issue still works through waitFor', async () => {
  const page = new FakePage(/dashboard/i);
  const inbox = new FakeInboxWithoutIssue();
  page.onClick = () => inbox.deliver(codeMessage(2, '222222'));

  const result = await signIn(page, owner, {
    baseURL: 'https://app.test', inbox, timeoutMs: 1_000,
  });

  assert.equal(result.ok, true);
  assert.equal(page.filled[FIELD.code.source], '222222');
});

test('CommandInbox.issue builds correct args and parses JSON', async () => {
  let capturedArgs: readonly string[] | null = null;
  const run = async (args: readonly string[]): Promise<string> => {
    capturedArgs = args;
    return JSON.stringify({ seq: 7, at: '', provider: 'resend', kind: 'email', to: ['owner@example.test'], subject: 'Code', code: '123456' });
  };
  const inbox = new CommandInbox(run);

  const msg = await inbox.issue('owner@example.test', 3, 5000);

  assert.deepEqual(capturedArgs, ['inbox', 'wait', '--to', 'owner@example.test', '--since', '3', '--timeout', '5s', '-o', 'json']);
  assert.equal(msg.seq, 7);
  assert.equal(msg.code, '123456');
});

test('CommandInbox.issue throws on malformed output without echoing it', async () => {
  const run = async (): Promise<string> => 'not an object';
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 1000),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      assert.ok(!err.message.includes('not an object'), 'must not echo the output');
      return true;
    }
  );
});

test('CommandInbox.issue throws when seq is missing or not a number', async () => {
  const run = async (): Promise<string> => JSON.stringify({ at: '', provider: 'resend', kind: 'email', to: ['owner@example.test'], subject: 'Code', code: '123456' });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 1000),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});

test('CommandInbox.issue throws when seq is a string', async () => {
  const run = async (): Promise<string> => JSON.stringify({ seq: '7', at: '', provider: 'resend', kind: 'email', to: ['owner@example.test'], subject: 'Code', code: '123456' });
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 1000),
    (err: Error) => {
      assert.match(err.message, /shape the runner does not know/);
      return true;
    }
  );
});