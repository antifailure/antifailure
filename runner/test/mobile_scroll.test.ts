import assert from 'node:assert/strict';
import { test, type TestContext } from 'node:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { androidPlatform } from '../src/drivers/android.ts';
import { runMobile } from '../src/drivers/mobile.ts';

const appPackage = 'com.example.shop';
const node = (attrs: string, inside = '') =>
  `<node package="${appPackage}" enabled="true" bounds="[0,0][400,800]" ${attrs}>${inside}</node>`;
const button = (text: string) => node(`class="android.widget.Button" clickable="true" text="${text}"`);
const words = (text: string) => node(`class="android.widget.TextView" text="${text}"`);
const screen = (inside: string) =>
  `<hierarchy>${node('class="android.widget.ScrollView" scrollable="true"', inside)}</hierarchy>`;

/** Play screens in order. A scroll moves one on, a press shows the receipt. */
async function phone(t: TestContext, screens: string[], description: string) {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-scroll-'));
  let at = 0;
  let receipt = false;
  let scrolls = 0;
  const sought: string[] = [];
  const server = createServer(async (req, res) => {
    let raw = '';
    for await (const chunk of req) raw += chunk;
    const body = raw ? JSON.parse(raw) : {};
    const answer = (value: unknown, status = 200) =>
      res.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
    const path = `${req.method} ${req.url}`;
    if (path === 'POST /session') return answer({ sessionId: 's' });
    if (path === 'GET /session/s/source') return answer(receipt ? screen(words('Order confirmed')) : screens[at]);
    if (path === 'POST /session/s/element') {
      sought.push(body.value);
      return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'e' });
    }
    if (path === 'GET /session/s/element/e/attribute/package') return answer(appPackage);
    if (path === 'POST /session/s/element/e/click') {
      receipt = true;
      return answer(null);
    }
    if (path === 'POST /session/s/execute/sync' && body.script === 'mobile: scrollGesture') {
      scrolls++;
      at = Math.min(at + 1, screens.length - 1);
      // As Appium does: whether it can be scrolled further.
      return answer(at < screens.length - 1);
    }
    return answer(path === 'GET /status' ? { ready: true } : null);
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  });
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const [result] = await runMobile({
    platform: {
      ...androidPlatform({ serial: 'nonesuch', appPackage }, async () => ''),
      record: async () => undefined,
      restart: async () => {},
      crashed: async () => false,
      ended: async () => false,
    },
    serverURL: `http://127.0.0.1:${address.port}`, artifacts,
    workflows: [{ name: 'buy', description, expect: ['"Order confirmed"'] }],
  });
  return { result: result!, scrolls, sought };
}

test('Android scrolls to a named button below the fold and presses that one', { timeout: 60_000 }, async t => {
  const { result, scrolls, sought } = await phone(t,
    [screen(button('Help')), screen(button('Help') + button('Pay now'))], 'Press Pay now.');
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
  assert.equal(scrolls, 1);
  assert.equal(sought.length, 1);
  assert.match(sought[0]!, /Pay now/);
  assert.ok(result.steps.includes('Scroll down'), result.steps.join('\n'));
});

test('Android never scrolls past two buttons with the requested name', { timeout: 60_000 }, async t => {
  const { result, scrolls, sought } = await phone(t,
    [screen(button('Pay now') + button('Pay now')), screen(button('Pay now'))], 'Press Pay now.');
  assert.equal(result.outcome.verdict, 'blocked', result.outcome.detail);
  assert.equal(scrolls, 0);
  assert.deepEqual(sought, []);
});

test('Android stops at the end of the screen without pressing another button', { timeout: 60_000 }, async t => {
  const { result, scrolls, sought } = await phone(t, [screen(button('Help'))], 'Press Pay now.');
  assert.equal(result.outcome.verdict, 'blocked', result.outcome.detail);
  assert.equal(scrolls, 1);
  assert.deepEqual(sought, []);
});
