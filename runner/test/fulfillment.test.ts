import assert from 'node:assert/strict';
import { once } from 'node:events';
import { appendFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { DecisionPath } from '../src/decisions.ts';
import { run } from '../src/execute.ts';

test('Chromium presses only the approved button and judges its receipt on replay', async t => {
  const artifacts = mkdtempSync(join(tmpdir(), 'fulfillment-'));
  const orders = join(artifacts, 'orders');
  writeFileSync(orders, '');
  let repaired = false;
  let extra = '';
  const server = createServer((req, res) => {
    res.setHeader('Content-Type', 'text/html');
    if (req.url === '/') {
      res.end(`<button>Pickup</button><button>Delivery</button><button>Cancel</button>${extra}
        <script>
          document.onclick = event => {
            const choice = event.target.textContent;
            const old = localStorage.order || document.cookie || "clean";
            localStorage.order = choice;
            document.cookie = "order=" + choice + "; Max-Age=600";
            location.href = "/" + choice + "/" + old;
          };
        </script>`);
      return;
    }
    appendFileSync(orders, req.url + ' ' + req.headers.cookie + '\n');
    res.end(!repaired && req.url?.startsWith('/Delivery/') ? 'Order declined' : 'Order confirmed');
  });
  server.listen(0, '127.0.0.1');
  t.after(() => {
    server.close();
    rmSync(artifacts, { recursive: true, force: true });
  });
  await once(server, 'listening');
  const addr = server.address();
  assert.ok(addr && typeof addr !== 'string');
  const goal = { name: 'fulfillment', description: 'Place an order', expect: ['"Order confirmed"'] };
  const baseURL = 'http://127.0.0.1:' + addr.port;
  async function check(expected?: string[], control = 'Pickup', alternative = 'Delivery') {
    const path = new DecisionPath(expected);
    const results = await run({
      baseURL, artifacts, personas: [], path,
      workflows: [{ ...goal, control, alternativeControls: [alternative] }],
    });
    assert.equal(results.length, 1);
    const [result] = results;
    assert.ok(result);
    return { verdict: result.outcome.verdict, detail: result.outcome.detail, steps: result.steps,
      choices: result.controlVerdicts, events: path.events, different: path.different };
  }
  const failure = await check();
  assert.equal(failure.verdict, 'fail');
  assert.deepEqual(failure.choices, ['pass', 'fail']);
  assert.match(failure.detail, /Delivery/);
  assert.ok(failure.steps.some(step => step.includes('Press Delivery')));
  assert.deepEqual(await check(failure.events), failure);
  const reversed = await check(undefined, 'Delivery', 'Pickup');
  assert.deepEqual(reversed.choices, ['fail', 'pass']);
  assert.equal(reversed.verdict, 'fail');
  assert.match(reversed.detail, /Delivery/);
  repaired = true;
  const changed = await check(failure.events);
  assert.equal(changed.different, true);
  assert.equal(changed.verdict, 'pass');
  assert.deepEqual(changed.choices, ['pass', 'pass']);
  assert.equal((await check(failure.events, 'Delivery', 'Pickup')).different, true);
  extra = '<button>Delivery</button>';
  assert.equal((await check()).verdict, 'blocked');
  extra = '<p>Order confirmed</p>';
  assert.equal((await check()).verdict, 'blocked');
  extra = '<button disabled>Express</button>';
  assert.equal((await check(undefined, 'Pickup', 'Express')).verdict, 'blocked');
  const pickup = '/Pickup/clean order=Pickup\n';
  const delivery = '/Delivery/clean order=Delivery\n';
  assert.equal(readFileSync(orders, 'utf8'), (pickup + delivery).repeat(2) + delivery + pickup + pickup + delivery);
});
