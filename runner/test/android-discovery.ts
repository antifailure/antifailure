import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { test } from 'node:test';
import { adbPath, androidPlatform } from '../src/drivers/android.ts';
import { mobileSnapshot } from '../src/drivers/mobile.ts';
import { ping, WebDriverSession } from '../src/drivers/webdriver.ts';
import { cases, rounds } from './platform-cases.ts';

const serverURL = 'http://127.0.0.1:4723';
const appPackage = 'dev.antifailure.probe';

test('Android shop: discover buttons, then replay each from a fresh start', async t => {
  const serial = process.env['ANDROID_SERIAL'] ?? '';
  assert.match(serial, /^emulator-\d+$/, 'Blocked: select a disposable emulator');
  assert.ok(await ping(serverURL), 'Blocked: Appium is not ready on localhost:4723');
  const app = androidPlatform({ serial, appPackage, appActivity: '.MainActivity' });
  const session = await WebDriverSession.create({ serverURL }, app.capabilities(), 180_000)
    .catch(() => assert.fail('Blocked: check the emulator, probe installation and UiAutomator2'));
  t.after(() => session.quit().catch(() => assert.fail('Could not close Appium')));

  async function screen() {
    return mobileSnapshot(app.parse(await session.source()), app.context());
  }

  async function openShop(broken: boolean) {
    try {
      execFileSync(adbPath(), ['-s', serial, 'shell', 'am', 'start', '-S', '-W',
        '-n', appPackage + '/.ShopActivity', '--ez', 'broken', String(broken)],
      { stdio: 'ignore', timeout: 30_000 });
      return await screen();
    } catch {
      assert.fail('Blocked: could not start or read the Android shop');
    }
  }

  async function press(label: string, broken: boolean) {
    try {
      const shop = await openShop(broken);
      assert.ok(shop.controls.includes(label));
      const locator = app.locator(label);
      const element = await session.findElement({
        ...locator, value: locator.value + '[@package="' + appPackage + '" and @class="android.widget.Button"]',
      });
      assert.ok(element);
      await session.click(element);
      const receipt = await screen();
      // The activity title stays visible on both screens.
      const before = new Set(shop.text.split('\n'));
      const added = receipt.text.split('\n').filter(line => line && !before.has(line));
      if (!receipt.controls.length && added.length === 1) return added[0]!;
    } catch {
      // Appium errors can contain the locator or the entire screen.
      assert.fail('Blocked: could not open the shop, press the saved button or read the result');
    }
    assert.fail('The button did not lead to a receipt');
  }

  // Learn the paths from the working app. Neither a workflow nor the case
  // list supplies a button to press. Keep labels and receipts in memory.
  const paths = new Map<string, string>();
  for (const label of (await openShop(false)).controls) {
    paths.set(label, await press(label, false));
  }

  const working = cases.filter(item => !item.injectBug);
  assert.equal(paths.size, working.length, 'Unexpected number of shop buttons');
  for (const [label, baseline] of paths) {
    const flow = working.find(item => item.action === label);
    assert.ok(flow, 'Unexpected shop button');
    assert.ok(baseline === flow.expected, 'Wrong starting receipt for ' + flow.id);
    for (const round of rounds) {
      for (const broken of [false, true]) {
        const name = [flow.id, round, broken ? 'broken' : 'working'].join(' ');
        await t.test(name, async t => {
          const receipt = await press(label, broken);
          const changed = receipt !== baseline;
          t.diagnostic(changed ? 'Receipt changed after the same press' : 'Receipt matched');
          assert.equal(changed, broken, broken ? 'Missed a changed receipt' : 'False alarm');
          assert.ok(receipt === (broken ? flow.broken : flow.expected), 'Unexpected receipt');
        });
      }
    }
  }
});
