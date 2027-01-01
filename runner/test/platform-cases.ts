import assert from 'node:assert/strict';
import type { Outcome } from '../src/verdict.ts';

// Only the shop changes between runs, never the action or the expectation.
const flows = [
  { id: 'quantity', action: 'Add another', expected: 'Items: 2', broken: 'Items: 3' },
  { id: 'discount', action: 'Apply coupon', expected: 'Total: 18', broken: 'Total: 20' },
  { id: 'delivery', action: 'Choose pickup', expected: 'Delivery: pickup', broken: 'Delivery: shipping' },
  { id: 'checkout', action: 'Place order', expected: 'Orders: 1', broken: 'Orders: 2' },
  { id: 'cancel', action: 'Cancel order', expected: 'Order cancelled', broken: 'Order still active' },
] as const;

export const cases = flows.flatMap(flow => [false, true].map(injectBug => ({
  ...flow,
  name: flow.id + (injectBug ? '-broken' : '-working'),
  injectBug,
  verdict: injectBug ? 'fail' : 'pass',
} as const)));

export const rounds = [1, 2, 3] as const;

export function checkOutcome(wanted: 'pass' | 'fail', outcome: Outcome) {
  const { verdict, cause, detail } = outcome;
  const mismatch = verdict === 'pass' ? 'miss' : verdict === 'fail' ? 'false alarm' : 'not checked';
  assert.equal(verdict, wanted, `${mismatch}: ${verdict} (${cause}): ${detail}`);
  assert.equal(cause, wanted === 'pass' ? 'succeeded' : 'expectation-not-met', detail);
}

export function checkSetup(outcome: Outcome, dependency: RegExp) {
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.match(outcome.cause, /^(runner-failure|environment-incomplete)$/);
  assert.match(outcome.detail, dependency);
}
