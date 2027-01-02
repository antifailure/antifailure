// A phone app that crashes under a workflow has failed. The phone goes on answering
// with its home screen, so the run found nothing to press, or an error of the
// driver's, and reported something other than a crash. The driver is asked whether the
// app is still running.
//
// No phone is involved: these drive the shipped loop and the shipped platforms against
// a stand in for the Appium server.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { runMobile, type MobilePlatform } from '../src/drivers/mobile.ts';
import { iosPlatform } from '../src/drivers/ios.ts';
import { androidPlatform } from '../src/drivers/android.ts';

const IOS = (button: string) => `<?xml version="1.0" encoding="UTF-8"?><AppiumAUT>
<XCUIElementTypeApplication type="XCUIElementTypeApplication" name="A" label="A" enabled="true" x="0" y="0" width="400" height="800">
<XCUIElementTypeButton type="XCUIElementTypeButton" name="${button}" label="${button}" enabled="true" x="16" y="400" width="120" height="44"/>
</XCUIElementTypeApplication></AppiumAUT>`;
const ANDROID = (button: string) => `<?xml version="1.0" encoding="UTF-8"?><hierarchy>
<android.widget.Button class="android.widget.Button" text="${button}" enabled="true" clickable="true" bounds="[0,0][100,50]"/></hierarchy>`;

interface Phone {
  /** after is what the screen is once the button was pressed. */
  readonly after: { readonly source?: string; readonly error?: string };
  /** state is what the driver says of the app then: 1 is not running, 4 in front. */
  readonly state: number;
  /** back is at which question the app runs again. */
  readonly back?: number;
  readonly maxMs?: number;
  readonly slowQuit?: boolean;
  readonly control?: string;
  readonly owner?: () => string;
  readonly actions?: string[];
  readonly scroll?: () => boolean;
}

/** phone runs one workflow that presses Pay. */
async function phone(t: TestContext, platform: MobilePlatform, before: string, at: Phone, press = 'Pay', expect = 'The order is on its way') {
  const clicks: string[] = [];
  let target = '';
  let pressed = false;
  const asked: unknown[] = [];
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', (d) => { body += d; }).on('end', () => {
      const answer = (value: unknown, status = 200) =>
        res.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
      if (req.url === '/status') return answer({ ready: true });
      if (req.url === '/session/s' && at.slowQuit) return setTimeout(() => answer(null), 600);
      if (req.url === '/session' && at.maxMs && !at.slowQuit) return setTimeout(() => answer({ sessionId: 's' }), 150);
      if (req.url === '/session') return answer({ sessionId: 's' });
      if (req.url === '/session/s/element') {
        target = JSON.parse(body).value;
        return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'pay' });
      }
      if (req.url === '/session/s/element/pay/attribute/package') return answer(at.owner?.());
      if (req.url?.startsWith('/session/s/element/pay/')) at.actions?.push(req.url.split('/').pop()!);
      if (req.url === '/session/s/element/pay/click') { clicks.push(target); pressed = true; return answer(null); }
      if (req.url === '/session/s/source') {
        if (!pressed) return answer(before);
        return at.after.error ? answer({ error: 'unknown error', message: at.after.error }, 500) : answer(at.after.source);
      }
      if (req.url === '/session/s/execute/sync') {
        const { script, args } = JSON.parse(body) as { script: string; args: unknown[] };
        if (script === 'mobile: scrollGesture') return answer(at.scroll?.());
        if (script !== 'mobile: queryAppState') return answer(null);
        asked.push(args[0]);
        return answer(pressed ? (at.back && asked.length >= at.back ? 4 : at.state) : 4);
      }
      return answer(null);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const [r] = await runMobile({
    platform: { ...platform, record: async () => undefined },
    serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
    artifacts: mkdtempSync(join(tmpdir(), 'af-mob-crash-')),
    settle: { budgetMs: 200, quietMs: 10 },
    workflows: [{ ...(at.maxMs ? { maxMs: at.maxMs } : {}), ...(at.control ? { control: at.control } : {}), name: 'pay', description: `Press ${press} and see the order.`, expect: [expect] }],
  });
  return { ...r!.outcome, steps: r!.steps, asked, clicks };
}

const ios = iosPlatform({ udid: 'U', bundleId: 'com.example.shop' });
const android = androidPlatform({ serial: 'S', appPackage: 'com.example.shop' } as Parameters<typeof androidPlatform>[0]);

test('an iOS app that crashed to the home screen has failed', async (t) => {
  const r = await phone(t, ios, IOS('Pay'), { after: { source: IOS('Calendar') }, state: 1 });
  assert.equal(r.verdict, 'fail', r.detail);
  assert.equal(r.cause, 'application-error');
  assert.match(r.detail, /is no longer running/);
  assert.deepEqual(r.asked[0], { bundleId: 'com.example.shop' }); assert.ok(r.asked.length > 2, 'asked again');
});

test('an app the driver can no longer read because it crashed has failed', async (t) => {
  const r = await phone(t, ios, IOS('Pay'), {
    after: { error: "The application under test with bundle id 'com.example.shop' is not running, possibly crashed" }, state: 1,
  });
  assert.equal(r.verdict, 'fail', r.detail);
});

test('an Android app that crashed to the launcher has failed', async (t) => {
  const r = await phone(t, android, ANDROID('Pay'), { after: { source: ANDROID('Phone') }, state: 1 });
  assert.equal(r.verdict, 'fail', r.detail);
  assert.deepEqual(r.asked[0], { appId: 'com.example.shop' });
});

test('an app that is running while the driver fails is not blamed', async (t) => {
  const r = await phone(t, ios, IOS('Pay'), { after: { error: 'The driver lost its helper' }, state: 4 });
  assert.equal(r.verdict, 'blocked', r.detail);
  assert.equal(r.detail, 'The driver lost its helper');
});

test('an app that is running with nothing to say is unverified as before', async (t) => {
  const r = await phone(t, ios, IOS('Pay'), { after: { source: IOS('Calendar') }, state: 4 });
  assert.equal(r.verdict, 'unverified', r.detail);
});

test('an app that starts again, or was asked to, has not crashed', async (t) => {
  const again = await phone(t, android, ANDROID('Pay'), { after: { source: ANDROID('Phone') }, state: 1, back: 3 });
  assert.notEqual(again.verdict, 'fail', again.detail);
  for (const press of ['Restart to update', 'Save and exit', 'Log out']) {
    const asked = await phone(t, android, ANDROID(press), { after: { source: ANDROID('Phone') }, state: 1 }, press);
    assert.notEqual(asked.verdict, 'fail', `${press}: ${asked.detail}`);
  }
});

test('Android presses the named button once even when the shop stays on screen', async t => {
  // UiAutomator2 on Android 11, reduced to the shop buttons.
  const shop = `<hierarchy>
  <android.widget.Button class="android.widget.Button" text="Add another" clickable="true" enabled="true" />
  <android.widget.Button class="android.widget.Button" text="Apply coupon" clickable="true" enabled="true" />
  <android.widget.Button class="android.widget.Button" text="Choose pickup" clickable="true" enabled="true" />
  <android.widget.Button class="android.widget.Button" text="Place order" clickable="true" enabled="true" />
  <android.widget.Button class="android.widget.Button" text="Cancel order" clickable="true" enabled="true" />
</hierarchy>`;
  for (const label of ['Add another', 'Cancel order', 'Place order']) {
    const result = await phone(t, android, shop, { after: { source: shop }, state: 4 }, label, '"Receipt"');
    assert.equal(result.verdict, 'fail');
    assert.deepEqual(result.reproduction, []);
    assert.equal(result.detail, 'The Android app did not show the expected result.');
    const { clicks, ...report } = result;
    assert.ok(!JSON.stringify(report).includes(label));
    assert.deepEqual(clicks, [android.locator(label).value]);

  }

  const remaining = ANDROID('Place order');
  const after = { after: { source: remaining }, state: 4 };
  const single = await phone(t, android, shop, after, 'Add another');
  assert.deepEqual(single.clicks, [android.locator('Add another').value]);
  const both = await phone(t, android, shop, after, 'Add another then Place order');
  assert.deepEqual(both.clicks, ['Add another', 'Place order'].map(label => android.locator(label).value));

  const visible = await phone(t, android, shop, after, 'Add another', '"Place order"');
  assert.deepEqual(visible.clicks, [android.locator('Add another').value]);
});

test('Android blocks a slow session instead of accepting a late result', async t => {
  const result = await phone(t, android, ANDROID('Pay'), {
    after: { source: ANDROID('Receipt') }, state: 4, maxMs: 50,
  }, 'Pay', '"Receipt"');
  assert.equal(result.verdict, 'blocked');
  assert.equal(result.cause, 'budget-exhausted');
  assert.deepEqual(result.clicks, []);
});

test('a slow Android session close cannot hide a wrong receipt', async t => {
  const result = await phone(t, android, ANDROID('Place order'), {
    after: { source: ANDROID('Orders: 2') }, state: 4, maxMs: 500, slowQuit: true,
  }, 'Place order', '"Orders: 1"');
  assert.equal(result.verdict, 'fail');
  assert.equal(result.cause, 'expectation-not-met');
});

test('Android stops checking for a crash when time runs out', async t => {
  const result = await phone(t, android, ANDROID('Pay'), {
    after: { source: ANDROID('Phone') }, state: 1, maxMs: 900,
  });
  assert.equal(result.cause, 'budget-exhausted');
  assert.equal(result.asked.length, 1);
});

const reopened = { after: { source: ANDROID('The order is on its way') }, state: 4 };
const shop = { serial: 'S', appPackage: 'com.example.shop' };

test('a recorded Android crash fails even when the app reopens on the expected screen', async (t) => {
  const calls: string[][] = [];
  const platform = androidPlatform(shop, async (serial, args) => {
    calls.push([serial, ...args]);
    if (args[0] === 'shell') return '1759999999.123456789\n';
    return '1798775332.369 1000 498 531 I am_crash: [0,918,com.example.shop,0,IllegalStateException,private message,Checkout.java,23,0]\n';
  });
  const r = await phone(t, platform, ANDROID('Pay'), reopened);
  assert.equal(r.verdict, 'fail', r.detail);
  assert.equal(r.cause, 'application-error');
  assert.match(r.detail, /recorded an application crash/);
  assert.doesNotMatch(JSON.stringify(r), /private message|Checkout/);
  assert.deepEqual(calls, [
    ['S', 'shell', 'date', '+%s.%N'],
    ['S', 'logcat', '-b', 'events', '-d', '-T', '1759999999.123456789',
      '-v', 'epoch', '-v', 'uid', '-v', 'printable', 'am_crash:I', '*:S'],
  ]);
});

test('another Android process or an unreadable crash log cannot turn a pass into a failure', async (t) => {
  for (const log of ['1798775332.369 10118 498 531 I am_crash: [0,918,com.example.shop,0,Exception]', '1798775332.369 1000 498 531 I am_crash: [0,918,com.example.shopkeeper,0,Exception,com.example.shop,File,1,0]', '', undefined]) {
    const platform = androidPlatform(shop, async (_, args) => {
      if (args[0] === 'shell') return '1759999999.123456789';
      if (log === undefined) throw new Error('log unavailable');
      return log;
    });
    const r = await phone(t, platform, ANDROID('Pay'), reopened);
    assert.equal(r.verdict, log === undefined ? 'blocked' : 'pass', r.detail);
  }
});

test('an Android workflow without a launch time never reads a previous crash', async (t) => {
  let reads = 0;
  const platform = androidPlatform(shop, async (_, args) => {
    if (args[0] === 'shell') return '1759999999.%N';
    reads++;
    return '[0,918,com.example.shop,0,Exception,message,File,1,0]';
  });
  const r = await phone(t, platform, ANDROID('Pay'), reopened);
  assert.equal(r.verdict, 'pass', r.detail);
  assert.equal(reads, 0);
});

test('a slow Android crash probe cannot hide a wrong receipt', async t => {
  const result = await phone(t, android, ANDROID('Place order'), {
    after: { source: ANDROID('Orders: 2') }, state: 1, maxMs: 900,
  }, 'Place order', '"Orders: 1"');
  assert.equal(result.cause, 'expectation-not-met');
  assert.equal(result.asked.length, 1);
});

test('an Android crash reported after the deadline cannot replace a timeout', async t => {
  const platform = { ...android, async crashed() {
    await new Promise(resolve => setTimeout(resolve, 900));
    return true;
  } };
  const result = await phone(t, platform, ANDROID('Pay'), {
    after: { source: ANDROID('Phone') }, state: 4, maxMs: 900,
  });
  assert.equal(result.cause, 'budget-exhausted');
});

test('an empty embedded Android page cannot disprove an expectation', async t => {
  const source = '<hierarchy><page class="android.webkit.WebView" package="com.example.shop"></page></hierarchy>';
  const r = await phone(t, android, ANDROID('Pay'), { after: { source }, state: 4 }, 'Pay', '"Receipt"');
  assert.equal(r.verdict, 'unverified');
  assert.equal(r.cause, 'page-unreadable');
});

test('Android lookup requires an enabled control and prefers its description', () => {
  const click = android.locator('Pay').value;
  assert.ok(click.includes("normalize-space(@content-desc)='Pay'"));
  assert.ok(click.includes("@enabled='true'"));
  assert.ok(click.includes("not(normalize-space(@content-desc)) and normalize-space(@text)="));
  assert.ok(click.includes("'TextView'"));
  assert.ok(click.includes("@clickable='true'"));
  assert.notEqual(click, android.locator('Pay', 'fill').value);
});

test('iOS lookup excludes disabled buttons and plain labels with the same name', () => {
  const query = ios.locator('Pay').value;
  assert.ok(query.includes("@enabled='true'"));
  assert.ok(query.includes('self::XCUIElementTypeButton'));
  assert.ok(!query.includes('StaticText'));
  assert.ok(query.includes('not(normalize-space(@label)) and normalize-space(@name)'));
});

test('configured mobile goals match repeated spaces in the accessible name', async t => {
  for (const [platform, source] of [[ios, IOS], [android, ANDROID]] as const) {
    const result = await phone(t, platform, source('Pay   now'), {
      control: 'Pay   now', state: 4, after: { source: source('The order is on its way') },
    });
    assert.deepEqual(result.clicks, [platform.locator('Pay now').value]);
  }
});

test('Android checks for a startup crash even if launching throws', async t => {
  for (const crashed of [true, false]) {
    const result = await phone(t, {
      ...android,
      async restart() { throw new Error('private launch error'); },
      async crashed() { return crashed; },
    }, ANDROID('Pay'), reopened);
    assert.equal(result.verdict, crashed ? 'fail' : 'blocked');
    assert.doesNotMatch(JSON.stringify(result), /private launch error/);
    assert.deepEqual(result.asked, []);
  }
});

test('Android scrolls past identical rows while Appium reports more below', async t => {
  let gestures = 0;
  const list = '<hierarchy><a class="android.widget.ScrollView" package="com.example.shop" scrollable="true" bounds="[0,0][500,800]"><b class="android.widget.TextView" package="com.example.shop" text="Pending"/></a></hierarchy>';
  const result = await phone(t, android, ANDROID('Pay'), {
    state: 4,
    after: { get source() { return gestures < 2 ? list : ANDROID('The order is on its way'); } },
    scroll: () => ++gestures < 2,
  });
  assert.equal(gestures, 2);
  assert.equal(result.verdict, 'pass', result.detail);
});

test('a named control is looked for past identical rows while there is more below', async t => {
  let gestures = 0;
  const result = await phone(t, {
    ...android,
    further: async () => ++gestures < 2 ? 'more' : true,
    parse: source => android.parse(gestures < 2 ? ANDROID('Pending') : source),
  }, ANDROID('Pay'), { control: 'Pay', state: 4, after: { source: ANDROID('The order is on its way') } });
  assert.equal(gestures, 2);
  assert.equal(result.clicks.length, 1);
  assert.equal(result.verdict, 'pass', result.detail);
});

test('another Android app cannot take a press or receive text after a clear', async t => {
  const field = '<hierarchy><a class="android.widget.EditText" hint="Email" package="com.example.shop" enabled="true"/></hierarchy>';
  const button = ANDROID('Pay').replace('class=', 'package="com.example.shop" class=');
  for (const [source, allowed] of [[button, 0], [field, 0], [field, 1]] as const) {
    const actions: string[] = [];
    let queries = 0;
    const result = await phone(t, android, source, {
      ...reopened, actions, owner: () => queries++ < allowed ? shop.appPackage : 'other',
    });
    assert.equal(result.verdict, 'blocked', result.detail);
    assert.equal(queries, allowed + 1);
    assert.deepEqual(actions, allowed ? ['clear'] : []);
  }
});

test('a system dialog blocks Android without revealing its text', async t => {
  const dialog = '<hierarchy><a package="android" text="Private app is not responding"/></hierarchy>';
  const result = await phone(t, android, dialog, reopened);
  assert.equal(result.verdict, 'blocked');
  assert.doesNotMatch(JSON.stringify(result), /Private app/);
  assert.deepEqual(result.clicks, []);
});

test('an Android cleanup warning preserves the workflow verdict', async t => {
  const result = await phone(t, { ...android, release: async () => ['test port'] }, ANDROID('Pay'), reopened);
  assert.equal(result.verdict, 'pass');
  assert.match(result.detail, /cleanup incomplete: test port/);
});

test('an Android error is judged before any further scrolling', async t => {
  let gestures = 0;
  const result = await phone(t, {
    ...android, further: async () => { gestures++; return true; },
  }, ANDROID('Pay'), { state: 4, after: { source: ANDROID('Something went wrong') } });
  assert.equal(result.verdict, 'fail');
  assert.equal(gestures, 0);
});
