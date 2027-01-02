import { withChoiceService } from '../src/choice-service.ts';
// Start Appium with UiAutomator2 and a clean AVD. Set ANDROID_SERIAL and PROBE_APK
// to the emulator and the output of examples/mobile-probe/android/build.sh.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { DecisionPath } from '../src/decisions.ts';
import { adbPath, disposableAndroidPlatform } from '../src/drivers/android.ts';
import { runMobile } from '../src/drivers/mobile.ts';
import type { Workflow } from '../src/workflow.ts';

test('Android fulfillment choices start clean, replay the failure and notice a repair', async t => {
  const serial = process.env['ANDROID_SERIAL'];
  assert.ok(serial && /^emulator-\d+$/.test(serial), 'Set ANDROID_SERIAL to the disposable emulator');
  const appPackage = 'dev.antifailure.probe';
  const apk = process.env['PROBE_APK'];
  assert.ok(apk);
  const target = { serial, appPackage, appActivity: '.MainActivity', app: apk };
  const app = await disposableAndroidPlatform(target);
  t.after(async () => assert.deepEqual(await app.release!(), []));
  await assert.rejects(disposableAndroidPlatform(target), /clean emulator/);
  const adb = (...args: string[]) => execFileSync(adbPath(), ['-s', serial, ...args], { encoding: 'utf8' });
  const goal = { name: 'fulfillment', description: 'Confirm the order.', control: 'Pickup', expect: ['"Order confirmed"'] };
  const artifacts = mkdtempSync(join(tmpdir(), 'af-fulfillment-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));

  async function check(workflow: Workflow, path = new DecisionPath(), repaired = false) {
    const run = randomUUID();
    const results = await withChoiceService({ base_url: '', choiceService: 'none' }, () => runMobile({
      artifacts, path, serverURL: 'http://127.0.0.1:4723', settle: { budgetMs: 1500 },
      workflows: [workflow],
      platform: {
        ...app,
        // Each check below reuses the same installation, so release it at the end.
        async release() { return []; },
        async restart(...args) {
          await app.restart(...args);
          adb('shell', 'am', 'start', '-W', '-n', appPackage + '/.FulfillmentActivity',
            '--es', 'run', run, '--ez', 'repaired', String(repaired));
        },
      },
    }));
    const receipts = adb('logcat', '-d', '-v', 'raw', 'AFOrder:I', '*:S')
      .split('\n').filter(line => line.startsWith(run + ' ')).map(line => line.slice(run.length + 1));
    const verdicts = results.map(r => [r.workflow, r.outcome.verdict, r.outcome.cause, r.controlVerdicts]);
    t.diagnostic(JSON.stringify({ repaired, receipts, verdicts, different: path.different }));
    return { receipts, verdicts, path, detail: results[0]?.outcome.detail };
  }

  const initial = await check(goal);
  assert.deepEqual(initial.receipts, ['previous=none choice=Pickup result=Order confirmed']);
  const stale = await check(goal);
  assert.deepEqual(stale.receipts, ['previous=Pickup choice=Pickup result=Already ordered']);

  const both = { ...goal, alternativeControls: ['Delivery'] };
  const broken = await check(both);
  assert.deepEqual(broken.receipts, [...initial.receipts, 'previous=none choice=Delivery result=Delivery unavailable']);
  assert.deepEqual(broken.verdicts, [['fulfillment', 'fail', 'expectation-not-met', ['pass', 'fail']]]);
  assert.match(broken.detail!, /^Delivery:/);
  const replay = await check(both, new DecisionPath(broken.path.events));
  assert.deepEqual(replay.receipts, broken.receipts);
  assert.deepEqual(replay.verdicts, broken.verdicts);
  assert.equal(replay.path.different, false);
  assert.deepEqual(replay.path.events, broken.path.events);
  const fixed = await check(both, new DecisionPath(broken.path.events), true);
  assert.deepEqual(fixed.receipts, [...initial.receipts, 'previous=none choice=Delivery result=Order confirmed']);
  assert.deepEqual(fixed.verdicts, [['fulfillment', 'pass', 'succeeded', ['pass', 'pass']]]);
  assert.equal(fixed.path.different, true);
  assert.match(fixed.path.events.at(-1)!, /^platform result /);
});
