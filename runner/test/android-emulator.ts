import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { adbPath, androidPlatform } from '../src/drivers/android.ts';
import { runMobile } from '../src/drivers/mobile.ts';
import { cases, rounds } from './platform-cases.ts';
import { shopRoundCheck } from './shop-rounds.ts';

function androidShop() {
  const serial = process.env['ANDROID_SERIAL'];
  assert.ok(serial && /^emulator-\d+$/.test(serial), 'Set ANDROID_SERIAL to the test emulator');
  const appPackage = 'dev.antifailure.probe';
  const app = androidPlatform({ serial, appPackage, appActivity: '.MainActivity' });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-android-'));
  const checkRound = shopRoundCheck('Android');
  return async (round: typeof rounds[number], item: typeof cases[number], change?: RegExp, broken = item.injectBug) => {
    const name = 'round-' + round + '-' + item.name;
    let screen = '';
    const targets: string[] = [];
    const [result] = await runMobile({
      serverURL: 'http://127.0.0.1:4723',
      artifacts,
      settle: { budgetMs: 3000 },
      workflows: [{ name, description: item.action, expect: ['"' + item.expected + '"'] }],
      platform: {
        ...app,
        async restart(session) {
          await app.restart(session);
          execFileSync(adbPath(), ['-s', serial, 'shell', 'am', 'start', '-W',
            '-n', appPackage + '/.ShopActivity', '--ez', 'broken', String(broken)]);
        },
        locator(label) {
          targets.push(label);
          return app.locator(label);
        },
        parse(source) {
          screen = source;
          return app.parse(source);
        },
      },
    });
    assert.ok(result);
    const { outcome, steps } = result;
    const check = () => checkRound(round, item, { ...outcome, detail: '' });
    if (change) assert.throws(check, change);
    else check();
    assert.ok(targets.length === 1 && targets[0] === item.action, 'Unexpected button press');
    assert.ok(steps.includes('Press a control'));
    const receipt = broken ? item.broken : item.expected;
    assert.ok(screen.includes('text="' + receipt + '"'), 'Unexpected receipt');
    assert.ok(!JSON.stringify(outcome).includes(receipt));
  };
}

test('Android: five working and five broken flows, three times', async t => {
  const run = androidShop();
  for (const round of rounds) {
    for (const item of cases) {
      const name = 'round-' + round + '-' + item.name;
      await t.test(name + ' should ' + item.verdict, () => run(round, item));
    }
  }
});

test('Android flags both a changed checkout and its recovery', async () => {
  const run = androidShop();
  const checkout = cases.find(item => item.name === 'checkout-working')!;
  await run(1, checkout);
  await run(2, checkout,
    /Android checkout-working changed from round 1: pass \(succeeded\) to round 2: fail \(expectation-not-met\)/, true);
  await run(3, checkout,
    /Android checkout-working changed from round 2: fail \(expectation-not-met\) to round 3: pass \(succeeded\)/);
});
