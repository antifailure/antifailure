import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { test } from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { withChoiceService } from '../src/choice-service.ts';
import { DecisionPath, exploreControls } from '../src/decisions.ts';

test('a changed seed or a stale receipt stops the driver before the next input', async t => {
  let opens = 0;
  let stale = false;
  const server = createServer((req, res) => {
    if (req.url?.endsWith('/open')) opens++;
    res.writeHead(204, {
      'AF-Choice-Copy': stale ? 'previous' : req.headers['af-choice-copy'],
      'AF-Choice-Digest': (opens === 1 ? 'a' : 'b').repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const base_url = 'http://127.0.0.1:' + address.port;
  const seen: number[] = [];
  const run = () => withChoiceService({ base_url, choiceService: 'local-v1' }, () =>
    exploreControls('terminal', ['A', 'B'], Date.now() + 5000, new DecisionPath(), async choice => {
      seen.push(choice.ordinal);
      return { cause: 'succeeded', detail: '', output: '' };
    }));
  assert.deepEqual((await run()).controlVerdicts, ['pass', 'blocked']);
  stale = true;
  assert.equal((await run()).outcome.cause, 'environment-incomplete');
  assert.deepEqual(seen, [1]);
});

test('unknown and nonlocal services are not service-free', async () => {
  const run = () => exploreControls('web', ['A', 'B'], Date.now() + 5000, undefined,
    async () => ({ cause: 'succeeded', detail: '', output: '' }));
  const base_url = 'https://example.invalid';
  assert.equal((await run()).outcome.cause, 'environment-incomplete');
  assert.equal((await withChoiceService({ base_url }, run)).outcome.cause, 'environment-incomplete');
  assert.equal((await withChoiceService({ base_url, choiceService: 'local-v1' }, run)).outcome.cause, 'environment-incomplete');
  assert.deepEqual((await withChoiceService({ base_url: '', choiceService: 'none' }, run)).controlVerdicts, ['pass', 'pass']);
});

test('a required effect cannot disappear or turn into free text on seal', async t => {
  let effect: string | undefined;
  const server = createServer((req, res) => {
    if (req.url?.endsWith('/open')) {
      assert.match(String(req.headers['af-choice-label']), /^[a-f0-9]{64}$/);
      res.setHeader('AF-Choice-Effect', 'required');
    } else if (effect) {
      res.setHeader('AF-Choice-Effect', effect);
    }
    res.writeHead(204, {
      'AF-Choice-Copy': req.headers['af-choice-copy'],
      'AF-Choice-Digest': 'a'.repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const base_url = 'http://127.0.0.1:' + address.port;
  for (effect of [undefined, 'private-record']) {
    const path = new DecisionPath();
    const result = await withChoiceService({ base_url, choiceService: 'local-v1' }, () =>
      exploreControls('web', ['Pickup', 'Delivery'], Date.now() + 5000, path,
        async () => ({ cause: 'succeeded', detail: '', output: 'Order confirmed' })));
    assert.deepEqual(result.controlVerdicts, ['blocked']);
    assert.doesNotMatch(JSON.stringify([result, path.events]), /private-record/);
  }
});

test('a refused seal stops further choices without hiding forbidden output', async t => {
  const server = createServer((req, res) => {
    res.writeHead(req.url?.endsWith('/open') ? 204 : 412, {
      'AF-Choice-Copy': req.headers['af-choice-copy'], 'AF-Choice-Digest': 'a'.repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const base_url = 'http://127.0.0.1:' + address.port;
  const result = await withChoiceService({ base_url, choiceService: 'local-v1' }, () =>
    exploreControls('terminal', ['Pickup', 'Delivery'], Date.now() + 5000, undefined,
      async () => ({ cause: 'expectation-not-met', detail: 'Forbidden output.', output: '' })));
  assert.deepEqual(result.controlVerdicts, ['fail']);
  assert.match(result.outcome.detail, /Forbidden output/);
});

test('a slow PostgreSQL copy can use the remaining goal budget but cannot extend it', async t => {
  const run = async (budget: number) => {
    let opens = 0;
    const server = createServer(async (req, res) => {
      const open = req.url?.endsWith('/open');
      if (open && ++opens === 2) await delay(2250);
      res.writeHead(204, {
        'AF-Choice-Copy': req.headers['af-choice-copy'],
        'AF-Choice-Digest': 'a'.repeat(64),
        'AF-Choice-Store': 'postgres-v1',
        'AF-Choice-Effect': open ? 'required' : 'match',
      }).end();
    });
    t.after(() => { server.close(); });
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const address = server.address();
    assert.ok(address && typeof address !== 'string');
    const base_url = 'http://127.0.0.1:' + address.port;
    const driven: string[] = [];
    const result = await withChoiceService({ base_url, choiceService: 'postgres-v1' }, () =>
      exploreControls('terminal', ['Pickup', 'Delivery'], Date.now() + budget, undefined, async choice => {
        driven.push(choice.label);
        return { cause: 'succeeded', detail: '', output: '' };
      }));
    return { driven, verdicts: result.controlVerdicts };
  };
  const [normal, short] = await Promise.all([run(15_000), run(1500)]);
  assert.deepEqual(normal, { driven: ['Pickup', 'Delivery'], verdicts: ['pass', 'pass'] });
  assert.deepEqual(short, { driven: ['Pickup'], verdicts: ['pass', 'blocked'] });
});

test('PostgreSQL requires a checked copy on open and seal for exactly two choices', async t => {
  let opens = 0;
  let drives = 0;
  let requireEffect = false;
  let postgres = false;
  const server = createServer((req, res) => {
    const opening = req.url?.endsWith('/open');
    if (opening) {
      opens++;
      if (postgres) res.setHeader('AF-Choice-Store', 'postgres-v1');
      if (requireEffect) res.setHeader('AF-Choice-Effect', 'required');
    } else {
      res.setHeader('AF-Choice-Effect', 'match');
    }
    res.writeHead(204, {
      'AF-Choice-Copy': req.headers['af-choice-copy'],
      'AF-Choice-Digest': 'a'.repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const base_url = 'http://127.0.0.1:' + address.port;
  const run = (labels: string[]) => withChoiceService({ base_url, choiceService: 'postgres-v1' }, () =>
    exploreControls('terminal', labels, Date.now() + 5000, new DecisionPath(), async () => {
      drives++;
      return { cause: 'succeeded', detail: '', output: 'Order confirmed' };
    }));
  assert.deepEqual((await run(['A', 'B', 'C'])).controlVerdicts, ['blocked']);
  assert.equal(opens, 0);
  assert.deepEqual((await run(['A', 'B'])).controlVerdicts, ['blocked']);
  assert.equal(drives, 0);
  requireEffect = true;
  assert.deepEqual((await run(['A', 'B'])).controlVerdicts, ['blocked']);
  assert.equal(drives, 0);
  postgres = true;
  requireEffect = false;
  assert.deepEqual((await run(['A', 'B'])).controlVerdicts, ['blocked']);
  assert.equal(drives, 0);
  requireEffect = true;
  assert.deepEqual((await run(['A', 'B'])).controlVerdicts, ['blocked']);
  assert.equal(drives, 1);
});
