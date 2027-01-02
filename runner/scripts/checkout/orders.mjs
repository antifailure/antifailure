import assert from 'node:assert/strict';
import { createInterface } from 'node:readline';
import { cart, checkout } from '../../src/checkout.ts';
import { compare, executePath, generate } from '../../src/decision.ts';

// The API supports a synchronous payment. Allow one retry after a refusal.
const decisions = last => checkout(last).filter(({ choice }) =>
  choice.action.startsWith('Buy ') || choice.reply === 'Approved' ||
  (last.attempts === 0 && choice.reply === 'Bank unavailable'));

const lines = createInterface({ input: process.stdin });
const replies = lines[Symbol.asyncIterator]();
async function act(choice) {
  console.log(JSON.stringify(choice));
  const line = await replies.next();
  if (line.done) throw Error('Orders API stopped before answering');
  return JSON.parse(line.value);
}

try {
  const { possible, paths } = generate(cart, decisions, 'orders', 6);
  assert.equal(possible, 6);
  assert.equal(paths.length, possible);
  for (const path of paths) {
    const run = () => executePath(path, cart, decisions, act);
    const saved = await run();
    assert.equal(saved.outcome, 'Order confirmed', JSON.stringify(saved));
    const replay = await run();
    assert.deepEqual(compare(saved, replay), { actions: true, states: true, outcome: true });
    console.error('Matched:', saved.steps.map(s => s.action + (s.choice.reply ? ': ' + s.choice.reply : '')).join(', '));
  }
} finally {
  lines.close();
  process.stdin.destroy();
}
