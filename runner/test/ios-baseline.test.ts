import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test, type TestContext } from 'node:test';
import { fileURLToPath } from 'node:url';
import { iosPlatform, prepareSimulator } from '../src/drivers/ios.ts';
import { isPlayable, mobileSnapshot, runMobile } from '../src/drivers/mobile.ts';
import { cases, checkSetup, rounds } from './platform-cases.ts';
import { shopRoundCheck } from './shop-rounds.ts';

const bundleId = 'dev.antifailure.probe';
const appium = 'http://127.0.0.1:4723';

async function shop(t: TestContext, udid: string, serverURL: string, artifacts: string, simulator: boolean) {
  assert.equal(cases.length, 10);
  const checkRound = shopRoundCheck(simulator ? 'iOS Simulator' : 'iOS simulated Appium');
  for (const round of rounds) {
    for (const item of cases) {
      const name = `round-${round}-${item.name}`;
      await t.test(`${name} should ${item.verdict}`, async () => {
        const shown = item.injectBug ? item.broken : item.expected;
        const ios = iosPlatform({
          udid, bundleId, environment: { AF_SHOP_ACTION: item.action, AF_SHOP_RESULT: shown },
        });
        const screens: string[] = [];
        const [result] = await runMobile({
          serverURL, artifacts,
          workflows: [{ name, description: item.action, expect: [`"${item.expected}"`] }],
          platform: {
            ...ios,
            ...(!simulator && { record: async () => undefined }),
            parse(source) {
              const tree = ios.parse(source);
              screens.push(mobileSnapshot(tree, ios.context()).text);
              return tree;
            },
          },
          ...(!simulator && { settle: { budgetMs: 100, quietMs: 5 } }),
        });
        assert.ok(result);
        if (simulator) {
          writeFileSync(join(artifacts, name + '.json'), JSON.stringify({
            expected: item.expected, screens, ...result,
          }, null, 2));
        }
        checkRound(round, item, result.outcome);
        assert.ok(result.steps.includes('Press ' + item.action), result.steps.join('\n'));
        assert.ok(!screens[0]?.includes(shown) && screens.at(-1)?.includes(shown), screens.join('\n'));
        if (item.injectBug) assert.ok(result.outcome.detail.includes(item.expected), result.outcome.detail);
        if (simulator) assert.ok(result.evidence.video && await isPlayable(result.evidence.video), 'Missing video');
      });
    }
  }
}

const udid = process.env.AF_IOS_SIMULATOR;
test('iOS Simulator: shop on a real simulator', { skip: udid === undefined && 'Set AF_IOS_SIMULATOR to a simulator UDID' }, async t => {
  assert.ok(udid && process.platform === 'darwin', 'Use a Mac with an iPhone simulator UDID');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-ios-shop-'));
  t.diagnostic('Results and videos: ' + artifacts);
  const build = fileURLToPath(new URL('../../examples/mobile-probe/ios/build.sh', import.meta.url));
  const app = execFileSync(build, [artifacts], { encoding: 'utf8' }).trim();
  await prepareSimulator({ udid, bundleId, app });
  await shop(t, udid, appium, artifacts, true);
});

// Exercise the driver without Xcode. Only launchApp sets the screen and only
// a click on the named button replaces it with the result.
async function localServer(t: TestContext) {
  let action = '';
  let result = '';
  let pressed = false;
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', chunk => { body += chunk; }).on('end', () => {
      const reply = (value: unknown) => res.end(JSON.stringify({ value }));
      if (req.url === '/status') return reply({ ready: true });
      if (req.url === '/session') return reply({ sessionId: 's' });
      if (req.url === '/session/s/execute/sync') {
        const { script, args } = JSON.parse(body);
        if (script === 'mobile: queryAppState') return reply(4);
        if (script === 'mobile: launchApp') {
          action = args[0].environment.AF_SHOP_ACTION;
          result = args[0].environment.AF_SHOP_RESULT;
          pressed = false;
        }
        return reply(null);
      }
      if (req.url === '/session/s/source') {
        const type = 'XCUIElementType' + (pressed ? 'StaticText' : 'Button');
        return reply(`<AppiumAUT><XCUIElementTypeApplication type="XCUIElementTypeApplication">
          <${type} type="${type}" label="${pressed ? result : action}" enabled="true" x="10" y="20" width="160" height="44"/>
        </XCUIElementTypeApplication></AppiumAUT>`);
      }
      if (req.url === '/session/s/element' && action && JSON.parse(body).value.includes(action)) {
        return reply({ 'element-6066-11e4-a52e-4f735466cecf': 'button' });
      }
      if (req.url === '/session/s/element/button/click') pressed = true;
      return reply(null);
    });
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  return { server, url: 'http://127.0.0.1:' + address.port };
}

test('iOS driver: shop with simulated Appium responses, not a simulator run', async t => {
  const { url } = await localServer(t);
  const artifacts = mkdtempSync(join(tmpdir(), 'af-ios-driver-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  await shop(t, 'test', url, artifacts, false);
});

test('iOS: missing Appium blocks the check without blaming the app', async t => {
  const { server, url } = await localServer(t);
  await new Promise<void>(resolve => server.close(() => resolve()));
  const [result] = await runMobile({
    platform: iosPlatform({ udid: 'test', bundleId }), serverURL: url, artifacts: tmpdir(),
    workflows: [{ name: 'quantity', description: 'Add another', expect: ['"Items: 2"'] }],
  });
  assert.ok(result);
  checkSetup(result.outcome, /Appium/);
  assert.deepEqual(result.steps, []);
});
