import { withChoiceService } from '../src/choice-service.ts';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { DecisionPath, type ApprovedChoice } from '../src/decisions.ts';
import { iosPlatform } from '../src/drivers/ios.ts';
import { runMobile } from '../src/drivers/mobile.ts';

const target = { udid: 'EXISTING', bundleId: 'dev.antifailure.disposablecheckout' };
function simulatedPlatform(app: typeof target & { app?: string }, devices?: string[]) {
  const ids = devices?.map(id => id.trim().toUpperCase());
  let used = 0;
  return {
    ...iosPlatform(app),
    capabilities(choice?: ApprovedChoice) {
      if (!choice || !ids || app.app || ids.length !== choice.count ||
          ids.some(id => !id) || new Set(ids).size !== ids.length ||
          used >= ids.length || choice.ordinal !== used + 1) {
        throw new Error('Each simulated choice needs a fresh device.');
      }
      return iosPlatform({ ...app, udid: ids[used++]! }).capabilities();
    },
  };
}

const goal = {
  name: 'fulfillment', description: 'Choose fulfillment.', control: 'Pickup',
  alternativeControls: ['Delivery'], expect: ['"Order confirmed"'], maxMs: 10_000,
};

test('simulated iOS choices cannot reinstall, skip or reuse a Simulator', () => {
  const first: ApprovedChoice = { ordinal: 1, count: 2, menuSize: 2, label: 'Pickup', resolve: () => undefined };
  assert.throws(() => iosPlatform(target).capabilities(first), /not supported/);
  const second = { ...first, ordinal: 2, label: 'Delivery' };
  const ids = ['A', 'B'];
  assert.throws(() => simulatedPlatform({ ...target, app: 'Checkout.app' }, ids).capabilities(first), /fresh/);
  const platform = simulatedPlatform(target, ids);
  assert.throws(() => platform.capabilities(), /fresh/);
  assert.throws(() => platform.capabilities(second), /fresh/);
  assert.equal(platform.capabilities(first)['appium:udid'], 'A');
  assert.throws(() => platform.capabilities(first), /fresh/);
  assert.equal(platform.capabilities(second)['appium:udid'], 'B');
  assert.throws(() => platform.capabilities(first), /fresh/);
});

function screen(result: string) {
  const node = (role: string, label: string, y: number) =>
    `<XCUIElementType${role} type="XCUIElementType${role}" label="${label}" enabled="true" x="16" y="${y}" width="340" height="44"/>`;
  return `<AppiumAUT><XCUIElementTypeApplication type="XCUIElementTypeApplication" label="Checkout">
    ${node('StaticText', 'Choose fulfillment', 50)}
    ${node('Button', 'Pickup', 100)}${node('Button', 'Delivery', 200)}
    ${result ? node('StaticText', result, 300) : ''}
    </XCUIElementTypeApplication></AppiumAUT>`;
}

test('simulated Appium: a saved order survives relaunch but not a fresh iOS choice', async t => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-ios-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const orders = new Set([target.udid]);
  const taps: string[] = [];
  const launches: string[] = [];
  let device = '', result = '', broken = false;
  const server = createServer(async (req, res) => {
    let raw = '';
    for await (const chunk of req) raw += chunk;
    const body = JSON.parse(raw || '{}');
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' })
      .end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') {
      const caps = body.capabilities.alwaysMatch;
      assert.equal(caps['appium:app'], undefined);
      device = caps['appium:udid'];
      return answer({ sessionId: 'ios' });
    }
    if (req.url === '/session/ios/execute/sync') {
      if (body.script === 'mobile: activateApp') {
        launches.push(device);
        result = orders.has(device) ? 'Previous order found' : '';
      }
      return answer(body.script === 'mobile: queryAppState' ? 4 : true);
    }
    if (req.url === '/session/ios/source') return answer(screen(result));
    if (req.url === '/session/ios/element') {
      const label = ['Pickup', 'Delivery'].find(name => body.value.includes("'" + name + "'"));
      assert.ok(label);
      return answer({ ELEMENT: label });
    }
    const click = req.url?.match(/^\/session\/ios\/element\/(Pickup|Delivery)\/click$/);
    if (click) {
      taps.push(click[1]!);
      result = orders.has(device) ? 'Something went wrong. Previous order found.'
        : broken && click[1] === 'Delivery' ? 'Something went wrong. Delivery unavailable.' : 'Order confirmed';
      orders.add(device);
    }
    return answer(null);
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.close(); });
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const job = {
    artifacts, serverURL: 'http://127.0.0.1:' + address.port,
    settle: { budgetMs: 500, quietMs: 10 },
  };
  const platform = (ids?: string[]) => ({ ...simulatedPlatform(target, ids), record: async () => undefined });
  const { alternativeControls, ...single } = goal;
  const shared = iosPlatform({ ...target, udid: 'SHARED' });
  const stale = await runMobile({
    ...job, platform: { ...shared, record: async () => undefined },
    workflows: [single, { ...single, name: 'second', control: alternativeControls[0]! }],
  });
  assert.deepEqual(stale.map(r => r.outcome.verdict), ['pass', 'fail']);
  assert.deepEqual(launches, ['SHARED', 'SHARED']);
  assert.deepEqual(taps, ['Pickup', 'Delivery']);

  async function check(ids: string[] | undefined, expected?: string[]) {
    taps.length = launches.length = 0;
    const path = new DecisionPath(expected);
    const results = await withChoiceService({ base_url: '', choiceService: 'none' }, () => runMobile({ ...job, platform: platform(ids), workflows: [goal], path }));
    assert.equal(results.length, 1);
    return { result: results[0]!, path };
  }
  for (const ids of [undefined, ['A'], ['A', 'a']]) {
    assert.equal((await check(ids)).result.outcome.verdict, 'blocked');
    assert.deepEqual(launches, []);
    assert.deepEqual(taps, []);
  }
  broken = true;
  const saved = await check(['A', 'B']);
  assert.deepEqual(launches, ['A', 'B']);
  assert.deepEqual(taps, ['Pickup', 'Delivery']);
  assert.deepEqual(saved.result.controlVerdicts, ['pass', 'fail']);
  assert.equal(saved.result.outcome.verdict, 'fail');
  assert.match(saved.result.outcome.detail, /Delivery/);
  const same = await check(['C', 'D'], saved.path.events);
  assert.equal(same.path.different, false);
  assert.deepEqual(same.path.events, saved.path.events);
  assert.deepEqual(same.result.controlVerdicts, ['pass', 'fail']);
  broken = false;
  const repaired = await check(['E', 'F'], saved.path.events);
  assert.deepEqual(launches, ['E', 'F']);
  assert.deepEqual(taps, ['Pickup', 'Delivery']);
  assert.deepEqual(repaired.result.controlVerdicts, ['pass', 'pass']);
  assert.equal(repaired.result.outcome.verdict, 'pass');
  assert.equal(repaired.path.different, true);
  const last = repaired.path.events.length - 1;
  assert.deepEqual(repaired.path.events.slice(0, last), saved.path.events.slice(0, last));
  assert.match(repaired.path.events[last]!, /^platform result /);
  assert.notEqual(repaired.path.events[last], saved.path.events[last]);
  assert.equal(repaired.path.events.filter(event => event.startsWith('platform choice ')).length, 2);
  assert.doesNotMatch(saved.path.events.join(' '), /Pickup|Delivery|Order confirmed/);
});
