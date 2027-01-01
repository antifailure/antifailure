import assert from 'node:assert/strict';
import test from 'node:test';
import { cart, checkout } from '../src/checkout.ts';
import { Coverage, compare, executePath, generate } from '../src/decision.ts';

test('the same seed selects the same distinct leaves without replacement', () => {
  const sample = generate(cart, checkout, 'checkout', 100);
  assert.equal(sample.possible, 1524);
  assert.equal(sample.paths.length, 100);
  const pilot = generate(cart, checkout, 'checkout', 1000);
  assert.deepEqual(sample.paths, pilot.paths.slice(0, 100));
  assert.equal(new Set(pilot.paths.map(path => JSON.stringify(path.steps))).size, 1000);
  for (const path of pilot.paths) {
    const last = path.steps.at(-1)!.expected;
    assert.equal(checkout(last).length, 0);
    assert.ok(last.attempts <= 7);
    assert.deepEqual(last.orders, last.screen === 'Cancelled' ? [] : [last.quantity]);
  }
  assert.throws(() => generate(cart, checkout, 'x', 1001), /1000/);
  assert.throws(() => generate(cart, last => [{ choice: { action: 'loop' }, expected: last }], 'x', 1), /32/);
});

const buy = checkout(cart)[0]!;
const pay = checkout(buy.expected);
const approved = pay.find(b => b.choice.reply === 'Approved')!;
const waiting = pay.find(b => b.choice.reply === 'Late reply')!;
const path = { id: 0, steps: [buy, approved] };

test('a late reply permits checking the order, not paying twice', async () => {
  assert.deepEqual(checkout(waiting.expected).map(b => b.choice.action), ['Check status']);
  const steps = [buy, waiting, approved];
  let index = 0;
  await assert.rejects(executePath({ ...path, steps }, cart, checkout, async choice => ({
    action: choice.action, result: steps[index++]!.expected,
  })), /last result/);
  assert.equal(index, 2);
});

test('confirmation with duplicate orders fails the database check', async () => {
  const trace = await executePath(path, cart, checkout, async choice => ({
    action: choice.action,
    result: choice.reply ? { ...approved.expected, orders: [1, 1] } : buy.expected,
  }));
  assert.equal(trace.outcome, 'failed');
  assert.deepEqual(trace.steps[1]!.checks, { action: true, screen: true, database: false });
});

test('a wrong screen stops execution before payment', async () => {
  const trace = await executePath(path, cart, checkout, async choice => ({
    action: choice.action, result: { ...buy.expected, screen: 'Missing cart' },
  }));
  assert.equal(trace.steps.length, 1);
  assert.equal(trace.steps[0]!.checks.screen, false);
  assert.equal(trace.outcome, 'failed');
});

test('replay detects action, intermediate state and outcome drift independently', async () => {
  const trace = await executePath(path, cart, checkout, async choice => ({
    action: choice.action, result: choice.reply ? approved.expected : buy.expected,
  }));
  const copy = structuredClone(trace);
  assert.deepEqual(compare(trace, copy), { actions: true, states: true, outcome: true });
  copy.steps[0]!.result.quantity++;
  assert.deepEqual(compare(trace, copy), { actions: true, states: false, outcome: true });
  copy.steps[0]!.action = 'Buy 2';
  copy.outcome = 'Cancelled';
  assert.deepEqual(compare(trace, copy), { actions: false, states: false, outcome: false });
});

test('failed traces can be reproduced without treating a fix as a match', async () => {
  const duplicate = () => executePath(path, cart, checkout, async choice => ({
    action: choice.action,
    result: choice.reply ? { ...approved.expected, orders: [1, 1] } : buy.expected,
  }));
  const saved = await duplicate();
  assert.equal(saved.outcome, 'failed');
  assert.deepEqual(compare(saved, await duplicate()), { actions: true, states: true, outcome: true });
  const fixed = await executePath(path, cart, checkout, async choice => ({
    action: choice.action, result: choice.reply ? approved.expected : buy.expected,
  }));
  assert.deepEqual(compare(saved, fixed), { actions: true, states: false, outcome: false });
});

test('changing only the reply does not add a click sequence', async () => {
  const coverage = new Coverage();
  for (const reply of ['Bank unavailable', 'Service busy', 'Service busy']) {
    const failure = pay.find(b => b.choice.reply === reply)!;
    const cancel = checkout(failure.expected).find(b => b.choice.action === 'Cancel')!;
    const steps = [buy, failure, cancel];
    let index = 0;
    coverage.record(await executePath({ id: 1, steps }, cart, checkout, async choice => ({
      action: choice.action, result: steps[index++]!.expected,
    })));
  }
  assert.equal(coverage.counts().distinctClickSequences, 1);
  assert.equal(coverage.counts().distinctPathsWithReplies, 2);
});

test('pilot sample has 60 click sequences across 1000 paths with replies', () => {
  const coverage = new Coverage();
  for (const path of generate(cart, checkout, 'checkout-pilot', 1000).paths) {
    const steps = path.steps.map(branch => ({
      ...branch, action: branch.choice.action, result: branch.expected,
      checks: { action: true, screen: true, database: true },
    }));
    coverage.record({ steps, outcome: steps.at(-1)!.result.screen });
  }
  assert.equal(coverage.counts().distinctClickSequences, 60);
  assert.equal(coverage.counts().distinctPathsWithReplies, 1000);
});
