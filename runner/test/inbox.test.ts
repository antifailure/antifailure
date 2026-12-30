import { test } from 'node:test';
import assert from 'node:assert/strict';
import { matches, waitFor, InboxTimeout, EngineOutputError, type Message, type InboxSource, CommandInbox } from '../src/inbox.ts';

// Partial with undefined allowed, because exactOptionalPropertyTypes makes
// "absent" and "explicitly undefined" different types and the tests need to
// say a field is missing.
type Over = { [K in keyof Message]?: Message[K] | undefined };

function message(over: Over = {}): Message {
  const base: Message = {
    seq: 1, at: '2026-06-01T12:00:00Z', provider: 'resend', kind: 'email',
    to: ['owner@example.test'], subject: 'Confirm your email',
    link: 'https://app.test/verify?token=abc', code: '481920',
  };
  // Assigned rather than spread, so a key set to undefined removes the field
  // instead of setting it to undefined, which exactOptionalPropertyTypes
  // treats as a different thing.
  const out: Record<string, unknown> = { ...base };
  for (const [key, value] of Object.entries(over)) {
    if (value === undefined) delete out[key];
    else out[key] = value;
  }
  return out as unknown as Message;
}

class Fake implements InboxSource {
  messages: Message[];
  constructor(messages: Message[]) { this.messages = messages; }
  async list(): Promise<readonly Message[]> { return this.messages; }
  add(m: Message) { this.messages = [...this.messages, m]; }
}

test('matching is by recipient, subject, link, and code', () => {
  const m = message();
  assert.ok(matches(m, { to: 'OWNER@EXAMPLE.TEST' }), 'a recipient is not case sensitive');
  assert.ok(matches(m, { subjectContains: 'confirm' }));
  assert.ok(matches(m, { hasLink: true, hasCode: true }));
  assert.ok(!matches(m, { to: 'someone.else@example.test' }));
  assert.ok(!matches(m, { subjectContains: 'invoice' }));
  assert.ok(!matches(message({ link: undefined }), { hasLink: true }));
  assert.ok(!matches(message({ code: undefined }), { hasCode: true }));
});

test('a message that already arrived is found without waiting', async () => {
  // The message is usually sent before anybody starts waiting for it, so a
  // wait that only looks forward passes on a slow machine and fails on a fast
  // one, which is the definition of a flaky test.
  const inbox = new Fake([message()]);
  const started = Date.now();
  const found = await waitFor(inbox, { to: 'owner@example.test' }, { timeoutMs: 5_000 });
  assert.equal(found.seq, 1);
  assert.ok(Date.now() - started < 200, 'it must not have slept');
});

test('a message that arrives later is found', async () => {
  const inbox = new Fake([]);
  setTimeout(() => inbox.add(message({ seq: 7 })), 60);
  const found = await waitFor(inbox, { hasCode: true }, { timeoutMs: 3_000, intervalMs: 20 });
  assert.equal(found.seq, 7);
});

test('the newest matching message wins', async () => {
  // A flow that sends the same message twice wants the one it just triggered,
  // not the one left over from the previous run.
  const inbox = new Fake([
    message({ seq: 1, code: '111111' }),
    message({ seq: 2, code: '222222' }),
  ]);
  const found = await waitFor(inbox, { hasCode: true }, { timeoutMs: 1_000 });
  assert.equal(found.code, '222222');
});

test('messages before a watermark are ignored', async () => {
  const inbox = new Fake([message({ seq: 1, code: '111111' })]);
  setTimeout(() => inbox.add(message({ seq: 2, code: '222222' })), 40);
  const found = await waitFor(inbox, { hasCode: true }, { timeoutMs: 2_000, intervalMs: 20, after: 1 });
  assert.equal(found.code, '222222');
});

test('a timeout says what was waited for and what did arrive', async () => {
  // Nine times out of ten the message is there and addressed to a different
  // persona, and a bare "no message came" sends somebody looking at the wrong
  // thing entirely.
  const inbox = new Fake([message({ to: ['someone.else@example.test'], subject: 'Welcome' })]);
  await assert.rejects(
    () => waitFor(inbox, { to: 'owner@example.test' }, { timeoutMs: 60, intervalMs: 10 }),
    (err: unknown) => {
      assert.ok(err instanceof InboxTimeout);
      assert.match(err.message, /to owner@example.test/);
      assert.match(err.message, /someone.else@example.test/);
      assert.match(err.message, /Welcome/);
      return true;
    },
  );
});

test('a timeout with nothing captured says so plainly', async () => {
  const inbox = new Fake([]);
  await assert.rejects(
    () => waitFor(inbox, { hasCode: true }, { timeoutMs: 40, intervalMs: 10 }),
    /Nothing was captured at all/,
  );
});

test('CommandInbox.session rejects truncated JSON with EngineOutputError, no canary leaked', async () => {
  const run = async (): Promise<string> => '{"storage":"cookie","items":[{"kind":"cookie","name":"n","value":"TOKEN-CANARY-ACCESS';
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine returned a session in a shape the runner does not know.');
      assert.ok(!err.message.includes('TOKEN-CANARY-ACCESS'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

test('CommandInbox.issue rejects truncated JSON with EngineOutputError, no canary leaked', async () => {
  const run = async (): Promise<string> => '{"seq":1,"code":"CODE-CANARY-1';
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 1000),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine returned a message in a shape the runner does not know.');
      assert.ok(!err.message.includes('CODE-CANARY-1'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

test('CommandInbox.list rejects truncated JSON with EngineOutputError, no canary leaked', async () => {
  const run = async (): Promise<string> => '[{"seq":1,"code":"CODE-CANARY-2';
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.list(10),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine returned an inbox listing in a shape the runner does not know.');
      assert.ok(!err.message.includes('CODE-CANARY-2'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

test('CommandInbox.session run throwing with canary yields EngineOutputError with fixed text', async () => {
  const run = async (): Promise<string> => { throw new Error('af failed: TOKEN-CANARY-ACCESS'); };
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.session('owner'),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine could not be asked for a session.');
      assert.ok(!err.message.includes('TOKEN-CANARY-ACCESS'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

test('CommandInbox.issue run throwing with canary yields EngineOutputError with fixed text', async () => {
  const run = async (): Promise<string> => { throw new Error('af failed: TOKEN-CANARY-ACCESS'); };
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 1000),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine could not be asked for a sign in code.');
      assert.ok(!err.message.includes('TOKEN-CANARY-ACCESS'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

test('CommandInbox.list run throwing with canary yields EngineOutputError with fixed text', async () => {
  const run = async (): Promise<string> => { throw new Error('af failed: TOKEN-CANARY-ACCESS'); };
  const inbox = new CommandInbox(run);

  await assert.rejects(
    () => inbox.list(10),
    (err: Error) => {
      assert.ok(err instanceof EngineOutputError, 'must be EngineOutputError');
      assert.equal(err.message, 'The engine could not be asked for the inbox.');
      assert.ok(!err.message.includes('TOKEN-CANARY-ACCESS'), 'canary must not appear in message');
      assert.ok(err.cause === undefined, 'must not have a cause');
      return true;
    },
  );
});

/** An engine whose wait runs out, as `af inbox wait -o json` ends then, and which lists these. */
function waitedInVain(arrived: unknown[] | Error, code = 'AF-NET-011'): CommandInbox {
  return new CommandInbox(async (args) => {
    if (args[1] === 'wait') {
      throw Object.assign(new Error('Command failed: SECRET-CANARY'), {
        stdout: JSON.stringify({ code, message: 'SECRET-CANARY', exitCode: 8 }),
      });
    }
    if (arrived instanceof Error) throw arrived;
    return JSON.stringify(arrived);
  });
}

const nothingCame = 'No message with a code or a link reached owner@example.test within 30 seconds after the page was asked to send one.';
const mail = (seq: number, to: string) => ({ seq, at: '', provider: 'smtp', kind: 'email', to: [to], subject: `Your code is 90210${seq}` });

for (const [name, arrived, want] of [
  ['nothing at all', [], ' The application sent no message at all in that time.'],
  ['only what was there before', [mail(3, 'owner@example.test')], ' The application sent no message at all in that time.'],
  ['one without a code', [mail(4, 'Owner@example.test')], ' The application did send 1 message to this address without a code or a link.'],
  ['two to somebody else', [mail(4, 'a@example.test'), mail(5, 'b@example.test')], ' The application did send 2 messages to other addresses.'],
  ['both', [mail(4, 'a@example.test'), mail(5, 'owner@example.test')], ' The application did send 1 message to this address without a code or a link and 1 message to other addresses.'],
  ['a list nobody can read', new Error('SECRET-CANARY'), ''],
] as const) {
  test(`CommandInbox.issue says that no code came: ${name}`, async () => {
    await assert.rejects(
      () => waitedInVain(arrived as unknown[] | Error).issue('owner@example.test', 3, 30_000),
      (err: Error) => {
        assert.ok(err instanceof EngineOutputError);
        assert.equal(err.message, nothingCame + want);
        return true;
      },
    );
  });
}

test('CommandInbox.issue does not call another failure of the wait a missing message', async () => {
  await assert.rejects(
    () => waitedInVain([], 'AF-RUN-020').issue('owner@example.test', 3, 30_000),
    { message: 'The engine could not be asked for a sign in code.' },
  );
});
