import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { test, type TestContext } from 'node:test';
import { runIOSPaths } from '../src/drivers/iospaths.ts';
import { cases, rounds } from './platform-cases.ts';

const bundleId = 'dev.antifailure.probe';
const secret = 'private screen text';
const button = (id: string, enabled = true, visible = true) =>
  `<XCUIElementTypeButton name="${id}" label="${secret}" enabled="${enabled}" visible="${visible}"/>`;
const result = (value: string) => `<XCUIElementTypeStaticText label="${value}" visible="true"/>`;

async function simulatedAppium(t: TestContext) {
  const state = {
    screen: (path: string[]) => result(secret),
    foreground: bundleId,
    afterTap: 4,
    taps: [] as string[],
    starts: 0,
    quits: 0,
  };
  let path: string[] = [];
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', chunk => { body += chunk; }).on('end', () => {
      const reply = (value: unknown) => res.end(JSON.stringify({ value }));
      if (req.url === '/session') return reply({ sessionId: 's' });
      if (req.url === '/session/s' && req.method === 'DELETE') {
        state.quits++;
        return reply(null);
      }
      if (req.url === '/session/s/execute/sync') {
        const { script, args } = JSON.parse(body);
        if (script === 'mobile: queryAppState') return reply(state.afterTap);
        if (script === 'mobile: activeAppInfo') {
          return reply({ bundleId: path.length && state.afterTap !== 4 ? 'other.app' : state.foreground });
        }
        if (script === 'mobile: launchApp' && args[0].environment.AF_IOS_DISCOVERY === '1') {
          state.starts++;
          path = [];
        }
        return reply(null);
      }
      if (req.url === '/session/s/source') {
        return reply('<AppiumAUT><XCUIElementTypeApplication>' + state.screen(path)
          + '</XCUIElementTypeApplication></AppiumAUT>');
      }
      if (req.url === '/session/s/element') {
        const id = JSON.parse(body).value.match(/@name='([^']+)'/)?.[1];
        if (id && state.screen(path).includes(button(id))) return reply({ ELEMENT: id });
      }
      const match = req.url?.match(/^\/session\/s\/element\/([^/]+)\/click$/);
      if (match?.[1]) {
        path.push(match[1]);
        state.taps.push(match[1]);
        return reply(null);
      }
      return reply({ error: 'unknown command', message: secret });
    });
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const options = { udid: 'simulated', bundleId, port: address.port, quietMs: 0, observeMs: 0 };
  return { state, options, server };
}

test('simulated iOS: explore alternatives from launch, stop cycles and replay without screen text', async t => {
  const { options, state } = await simulatedAppium(t);
  state.screen = path => {
    if (path.length === 1 && path[0] === 'af-test-open') return button('af-test-return') + button('af-test-buy');
    if (path.at(-1) === 'af-test-buy') return result(secret);
    return button('af-test-skip', false) + button('af-test-hidden', true, false) + button('unmarked')
      + button('af-test-open') + button('af-test-loop');
  };
  const found = await runIOSPaths(options);
  assert.equal(found.verdict, 'recorded');
  const baseline = JSON.stringify(found.baseline);
  assert.ok(!baseline.includes(secret));
  assert.deepEqual(found.baseline.paths.map(p => p.actions), [
    ['af-test-loop'], ['af-test-open'], ['af-test-open', 'af-test-buy'], ['af-test-open', 'af-test-return'],
  ]);
  assert.equal(found.baseline.limited, false);
  const taps = state.taps.splice(0);
  assert.deepEqual(await runIOSPaths({ ...options, replay: JSON.parse(baseline) }), { verdict: 'pass', paths: 4 });
  assert.deepEqual(state.taps, taps);
  assert.equal(state.starts, 9);
  assert.equal(state.quits, 2);
});

test('simulated iOS: compare five working and five broken results in each of three rounds', async t => {
  const { options, state } = await simulatedAppium(t);
  state.screen = path => path.length ? result(cases.find(c => path[0] === 'af-test-' + c.id)!.expected)
    : cases.filter(c => !c.injectBug).map(c => button('af-test-' + c.id)).join('');
  const found = await runIOSPaths(options);
  assert.equal(found.verdict, 'recorded');
  assert.equal(found.baseline.paths.length, 5);
  const reference = state.screen;
  for (const round of rounds) {
    for (const item of cases) {
      const id = 'af-test-' + item.id;
      const paths = found.baseline.paths.filter(path => path.actions[0] === id);
      state.screen = path => path.length && item.injectBug ? result(item.broken) : reference(path);
      const check = await runIOSPaths({ ...options, replay: { ...found.baseline, paths } });
      assert.equal(check.verdict, item.verdict, 'round ' + round + ': ' + item.name);
      if (check.verdict === 'fail') {
        assert.ok(check.detail.includes(id) && check.detail.includes('after tap'));
        assert.ok(!check.detail.includes(item.broken));
      }
    }
  }
});

test('simulated iOS: block missing Appium, lost focus, ambiguous names and unsafe saved paths', async t => {
  const { options, state, server } = await simulatedAppium(t);
  state.screen = () => button('af-test-one');
  const found = await runIOSPaths(options);
  assert.equal(found.verdict, 'recorded');
  state.taps = [];
  for (const replay of [null, {}, { ...found.baseline, paths: [] }, {
    ...found.baseline, paths: [{ ...found.baseline.paths[0], actions: ["' or true()"] }],
  }]) {
    assert.equal((await runIOSPaths({ ...options, replay })).verdict, 'blocked');
  }
  assert.equal(state.quits, 1);
  state.screen = () => button('af-test-different');
  assert.equal((await runIOSPaths({ ...options, replay: found.baseline })).verdict, 'fail');
  for (const xml of [button('unmarked'), button('af-test-two').repeat(2), '<bad ' + secret]) {
    state.screen = () => xml;
    const check = await runIOSPaths(options);
    assert.equal(check.verdict, 'blocked');
    assert.ok(!JSON.stringify(check).includes(secret));
  }
  state.foreground = 'other.app';
  state.screen = () => button('af-test-one');
  assert.equal((await runIOSPaths(options)).verdict, 'blocked');
  assert.deepEqual(state.taps, []);
  await new Promise<void>(resolve => server.close(() => resolve()));
  const missing = await runIOSPaths(options);
  assert.equal(missing.verdict, 'blocked');
  assert.match(missing.detail, /Appium/);
});

test('simulated iOS: bound a changing chain at five taps', async t => {
  const { options, state } = await simulatedAppium(t);
  state.screen = path => button('af-test-next-' + path.length);
  const found = await runIOSPaths(options);
  assert.equal(found.verdict, 'recorded');
  assert.equal(found.baseline.paths.length, 5);
  assert.equal(found.baseline.limited, true);
});

test('simulated iOS: do not follow Appium redirects', async t => {
  let followed = false;
  const server = createServer((req, res) => {
    if (req.url === '/session') res.writeHead(307, { location: '/redirected' });
    else followed = true;
    res.end();
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const check = await runIOSPaths({ bundleId, udid: 'simulated', port: address.port });
  assert.equal(check.verdict, 'blocked');
  assert.equal(followed, false);
});

test('simulated iOS: identical loading screens do not hide different final results', async t => {
  const { options, state } = await simulatedAppium(t);
  let reads = 0;
  let final = 'Items: 2';
  state.screen = path => path.length === 0 ? button('af-test-add')
    : result(++reads <= 2 ? 'Loading' : final);
  const slow = { ...options, observeMs: 250 };
  const found = await runIOSPaths(slow);
  assert.equal(found.verdict, 'recorded');
  reads = 0;
  final = 'Items: 3';
  const changed = await runIOSPaths({ ...slow, replay: found.baseline });
  assert.equal(changed.verdict, 'fail');
  assert.match(changed.detail, /af-test-add.*after tap/);
});

test('simulated iOS: distinguish a stopped app after a tap from a switch to another app', async t => {
  const { options, state } = await simulatedAppium(t);
  state.screen = path => path.length ? result(secret) : button('af-test-open');
  const found = await runIOSPaths(options);
  assert.equal(found.verdict, 'recorded');
  state.afterTap = 1;
  const stopped = await runIOSPaths({ ...options, replay: found.baseline });
  assert.equal(stopped.verdict, 'fail');
  assert.match(stopped.detail, /af-test-open.*stopped running/);
  state.afterTap = 3;
  assert.equal((await runIOSPaths({ ...options, replay: found.baseline })).verdict, 'blocked');
});
