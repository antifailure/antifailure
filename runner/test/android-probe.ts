import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { adbPath, prepareAndroid, requireEmulator } from '../src/drivers/android.ts';
import { runMobile } from '../src/drivers/mobile.ts';

test('Android: exercise the driver against a disposable local probe', async t => {
  const serial = process.env['ANDROID_SERIAL'] ?? '';
  await requireEmulator(serial);
  const id = 'dev.antifailure.probe';
  const app = fileURLToPath(new URL('../../examples/mobile-probe/android/build/probe.apk', import.meta.url));
  const adb = (...args: string[]) => execFileSync(adbPath(), ['-s', serial, ...args], { encoding: 'utf8' });
  const present = () => adb('shell', 'pm', 'list', 'packages', '-u').split(/\s+/).includes('package:' + id);
  assert.ok(!present(), 'Use an emulator without the probe installed');
  const dialogs = () => adb('shell', 'settings', 'get', 'global', 'hide_error_dialogs').trim();
  const previous = dialogs();
  let answered = false;
  const server = createServer((req, res) => {
    if (req.url !== '/message') return res.writeHead(404).end();
    answered = true;
    res.end('The environment answered the phone');
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  const { port } = server.address() as { port: number };
  const cases = [
    ['sign-in', 'Sign in and confirm the greeting.', '"Welcome back"', 'pass'],
    ['fresh-start', 'Open the app and confirm nobody is signed in yet.', '"You are signed out"', 'pass'],
    ['delete-account', 'Press Delete Account and confirm the account is gone.', '"The account was deleted"', 'fail'],
    ['order-history', 'Open the order history.', 'Your order history', 'unverified'],
    ['check-connection', 'Press Check Connection and read the message.', '"The environment answered the phone"', 'pass'],
    ['long-list', 'Press Open Transfers and find the opening balance.', '"Opening balance 100.00"', 'pass'],
    ['open-report', 'Press Open Report and read the report.', '"Your report"', 'fail'],
  ] as const;

  const base = 'http://127.0.0.1:' + port;
  const local = 'tcp:' + port;
  const other = 'tcp:' + (port === 65535 ? port - 1 : port + 1);
  adb('reverse', '--no-rebind', local, other);
  try {
    await assert.rejects(prepareAndroid({ id, app }, { serial }, base));
    assert.ok(!present(), 'Setup did not roll back the new installation');
    assert.ok(adb('reverse', '--list').includes(local + ' ' + other), 'Existing mapping changed');
  } finally {
    adb('reverse', '--remove', local);
  }
  const platform = await prepareAndroid({ id, app }, { serial }, base);
  assert.equal(dialogs(), '1');
  const existing = await prepareAndroid({ id, app, activity: '.MainActivity' }, { serial }, base);
  assert.deepEqual(await existing.release!(), []);
  assert.ok(present(), 'Existing installation removed');
  assert.ok(adb('reverse', '--list').includes(local + ' ' + local), 'Existing mapping removed');
  const results = await runMobile({
    platform, serverURL: 'http://127.0.0.1:4723', artifacts: mkdtempSync(join(tmpdir(), 'af-probe-')),
    settle: { budgetMs: 2500 },
    workflows: cases.map(([name, description, expected]) => ({ name, description, expect: [expected] })),
  });
  assert.equal(dialogs(), previous);
  assert.ok(!present(), 'Probe left installed');
  assert.ok(!adb('reverse', '--list').includes('tcp:' + port), 'Port still forwarded');
  for (const [index, [name, , , verdict]] of cases.entries()) {
    await t.test(name, () => {
      const result = results[index]!;
      assert.equal(result.outcome.verdict, verdict, result.outcome.detail);
      if (name === 'sign-in') assert.ok(result.steps.includes('Fill a field'));
      if (name === 'check-connection') assert.ok(answered);
      if (name === 'long-list') assert.ok(result.steps.includes('Scroll down'));
      if (name === 'open-report') assert.match(result.outcome.detail, /recorded an application crash/);
      assert.ok(result.evidence.video, 'Missing recording');
    });
  }
});
