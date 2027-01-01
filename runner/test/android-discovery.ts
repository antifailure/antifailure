import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { test } from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { adbPath, androidPlatform } from '../src/drivers/android.ts';
import { mobileSnapshot } from '../src/drivers/mobile.ts';
import { ping, WebDriverSession } from '../src/drivers/webdriver.ts';
import { checkShopButtons, fingerprint, loadShop, saveShop, shopPaths, validateShop } from './android-paths.ts';
import { rounds } from './platform-cases.ts';

const serverURL = 'http://127.0.0.1:4723';
const appPackage = 'dev.antifailure.probe';

test('Android shop: discover buttons, then replay each from a fresh start', async t => {
  const save = process.env['SHOP_SAVE'];
  const replay = process.env['SHOP_REPLAY'];
  assert.ok(save === undefined || replay === undefined, 'Choose save or replay, not both');
  const saved = replay === undefined ? undefined : loadShop(replay);
  const serial = process.env['ANDROID_SERIAL'] ?? '';
  assert.ok(/^emulator-\d+$/.test(serial), 'Blocked: select a disposable emulator');
  assert.ok(await ping(serverURL), 'Blocked: Appium is not ready on localhost:4723');
  const app = androidPlatform({ serial, appPackage, appActivity: '.MainActivity' });
  const session = await WebDriverSession.create({ serverURL }, app.capabilities(), 180_000)
    .catch(() => assert.fail('Blocked: check the emulator, probe installation and UiAutomator2'));
  t.after(() => session.quit().catch(() => assert.fail('Could not close Appium')));

  async function screen() {
    const root = app.parse(await session.source());
    checkShopButtons(root);
    return mobileSnapshot(root, app.context());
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

  async function press(label: string, broken: boolean, start: string) {
    const shop = await openShop(broken);
    assert.ok(fingerprint(shop) === start, 'Blocked: shop start changed before the press');
    try {
      assert.ok(shop.controls.includes(label));
      const locator = app.locator(label);
      const element = await session.findElement({
        ...locator, value: locator.value + '[@package="' + appPackage + '" and @class="android.widget.Button"]',
      });
      assert.ok(element);
      await session.click(element);
      // The activity title stays visible. Android may return a partial
      // tree during the transition, so wait for the receipt, not another tap.
      const before = new Set(shop.text.split('\n'));
      const deadline = Date.now() + 5000;
      do {
        const receipt = await screen();
        const added = receipt.text.split('\n').filter(line => line && !before.has(line));
        if (!receipt.controls.length && added.length === 1) return added[0]!;
        await delay(150);
      } while (Date.now() < deadline);
    } catch {
      // Appium errors can contain the locator or the entire screen.
      assert.fail('Blocked: could not open the shop, press the saved button or read the result');
    }
    assert.fail('The button did not lead to a receipt');
  }

  async function discover() {
    const shop = await openShop(false);
    const start = fingerprint(shop);
    const receipts = new Map<string, string>();
    for (const label of shop.controls) {
      receipts.set(label, await press(label, false, start));
    }
    const record = shopPaths(start, receipts);
    if (save !== undefined) {
      saveShop(save, record);
      return;
    }
    return { start, paths: validateShop(record) };
  }

  const plan = saved ?? await discover();
  if (!plan) return;
  if (saved) {
    assert.ok(fingerprint(await openShop(false)) === saved.start, 'Blocked: shop start changed before the press');
  }
  for (const { flow, receipt: baseline } of plan.paths) {
    for (const round of rounds) {
      for (const broken of [false, true]) {
        const name = [flow.id, round, broken ? 'broken' : 'working'].join(' ');
        await t.test(name, async t => {
          const receipt = await press(flow.action, broken, plan.start);
          const changed = fingerprint(receipt) !== baseline;
          t.diagnostic(changed ? 'Receipt changed after the same press' : 'Receipt matched');
          assert.equal(changed, broken, broken ? 'Missed a changed receipt' : 'False alarm');
          assert.ok(receipt === (broken ? flow.broken : flow.expected), 'Unexpected receipt');
        });
      }
    }
  }
});
