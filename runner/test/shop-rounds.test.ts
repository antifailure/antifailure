import assert from 'node:assert/strict';
import { test } from 'node:test';
import { classify } from '../src/verdict.ts';
import { cases, rounds } from './platform-cases.ts';
import { shopRoundCheck } from './shop-rounds.ts';

const working = cases.find(item => item.name === 'checkout-working')!;
const broken = cases.find(item => item.name === 'checkout-broken')!;
const pass = classify([{ cause: 'succeeded', detail: 'Orders: 1', durationMs: 1 }]);
const fail = classify([{ cause: 'expectation-not-met', detail: 'Orders: 2', durationMs: 1 }]);

test('shop: stable results stay separate by case and ignore timing and detail', () => {
  const check = shopRoundCheck('web');
  for (const round of rounds) {
    for (const item of cases) {
      const cause = item.injectBug ? 'expectation-not-met' : 'succeeded';
      check(round, item, classify([{ cause, detail: 'run ' + round, durationMs: round }]));
    }
  }
});

test('shop: report a changed result and its recovery even after an assertion fails', () => {
  const check = shopRoundCheck('web');
  check(1, working, pass);
  assert.throws(() => check(2, working, fail),
    /web checkout-working changed from round 1: pass \(succeeded\) to round 2: fail \(expectation-not-met\)/);
  assert.throws(() => check(3, working, pass),
    /web checkout-working changed from round 2: fail \(expectation-not-met\) to round 3: pass \(succeeded\)/);
});

test('shop: a crash in round three is not the expected failure', () => {
  const check = shopRoundCheck('terminal');
  check(1, broken, fail);
  check(2, broken, fail);
  const crash = classify([{ cause: 'application-error', detail: 'exited', durationMs: 1 }]);
  assert.throws(() => check(3, broken, crash),
    /terminal checkout-broken changed from round 2: fail \(expectation-not-met\) to round 3: fail \(application-error\)/);
});

test('shop: a missed bug still fails, without affecting another run', () => {
  const check = shopRoundCheck('web');
  assert.throws(() => check(1, broken, pass), /miss:/);
  assert.throws(() => check(2, broken, pass), /miss:/);
  shopRoundCheck('web')(1, broken, fail);
});
