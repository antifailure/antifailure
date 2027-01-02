import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { appendFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { withChoiceService } from '../src/choice-service.ts';
import { DecisionPath } from '../src/decisions.ts';
import { run } from '../src/execute.ts';

test('Chromium presses only the approved button and judges its receipt on replay', async t => {
  const artifacts = mkdtempSync(join(tmpdir(), 'fulfillment-'));
  const orders = join(artifacts, 'orders');
  writeFileSync(orders, '');
  let repaired = false;
  let extra = '';
  let active: string | undefined;
  let cart = '';
  const server = createServer((req, res) => {
    const id = req.headers['af-choice-copy'];
    if (req.method === 'POST' && typeof id === 'string') {
      if (req.url === '/.well-known/af/choices/open' && !active) {
        active = id;
        cart = join(mkdtempSync(join(artifacts, 'choice-')), 'cart');
        writeFileSync(cart, '', { flag: 'wx' });
      } else if (req.url === '/.well-known/af/choices/seal' && active === id) {
        active = undefined;
      } else {
        res.writeHead(409).end();
        return;
      }
      res.writeHead(204, {
        'AF-Choice-Copy': id,
        'AF-Choice-Digest': createHash('sha256').update(readFileSync(cart)).digest('hex'),
      }).end();
      return;
    }
    if (!active || readFileSync(cart, 'utf8')) {
      res.writeHead(409).end();
      return;
    }
    res.setHeader('Content-Type', 'text/html');
    if (req.url === '/') {
      res.end(`<button>Pickup</button><button>Delivery</button><button>Cancel</button>${extra}
        <script>
          document.onclick = event => {
            const choice = event.target.value || event.target.textContent;
            const old = localStorage.order || document.cookie || "clean";
            localStorage.order = choice;
            document.cookie = "order=" + choice + "; Max-Age=600";
            location.href = "/" + choice + "/" + old;
          };
        </script>`);
      return;
    }
    writeFileSync(cart, req.url ?? '');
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
  async function check(expected?: string[], control = 'Pickup', alternative = 'Delivery', approvals?: string, description = goal.description) {
    const path = new DecisionPath(expected);
    const results = await withChoiceService({ base_url: baseURL, choiceService: 'local-v1' }, () => run({
      baseURL, artifacts, personas: [], path,
      ...(approvals && { advice: { approvals, model: undefined } }),
      workflows: [{ ...goal, description, control, alternativeControls: [alternative] }],
    }));
    assert.equal(results.length, 1);
    const [result] = results;
    assert.ok(result);
    return { verdict: result.outcome.verdict, detail: result.outcome.detail, steps: result.steps,
      choices: result.controlVerdicts, events: path.events, different: path.different };
  }
  const conflict = await check(undefined, 'Pickup', 'Delivery',
    JSON.stringify({ fulfillment: [{ name: 'Apply', path: '/apply' }] }));
  assert.equal(conflict.verdict, 'blocked');
  assert.equal(readFileSync(orders, 'utf8'), '');
  const forbidden = await check(undefined, 'Delivery', 'Pickup', undefined, 'Place an order. Do not press Delivery.');
  assert.equal(forbidden.verdict, 'blocked');
  assert.match(forbidden.detail, /"Delivery" was not pressed/);
  assert.equal(readFileSync(orders, 'utf8'), '');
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
  assert.equal(changed.verdict, 'blocked');
  assert.match(changed.detail, /Delivery: Replay stopped at a changed observation/);
  assert.equal(readFileSync(orders, 'utf8').trim().split('\n').length, 8);
  assert.deepEqual(changed.choices, ['pass', 'blocked']);
  assert.deepEqual((await check()).choices, ['pass', 'pass']);
  assert.equal((await check(failure.events, 'Delivery', 'Pickup')).different, true);
  extra = '<button>Delivery</button>';
  assert.equal((await check()).verdict, 'blocked');
  extra = '<p>Order confirmed</p>';
  assert.equal((await check()).verdict, 'blocked');
  extra = '<button disabled>Express</button>';
  assert.equal((await check(undefined, 'Pickup', 'Express')).verdict, 'blocked');
  extra = '<a href="/Express">Express</a>';
  assert.equal((await check(undefined, 'Pickup', 'Express')).verdict, 'blocked');
  extra = '<input type="button" value="Express">';
  assert.deepEqual((await check(undefined, 'Pickup', 'Express')).choices, ['pass', 'pass']);
  const pickup = '/Pickup/clean order=Pickup\n';
  const delivery = '/Delivery/clean order=Delivery\n';
  assert.equal(readFileSync(orders, 'utf8'), (pickup + delivery).repeat(2) + delivery + pickup + (pickup + delivery).repeat(2) + pickup + '/Express/clean order=Express\n');
});
