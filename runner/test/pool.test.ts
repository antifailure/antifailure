// The scheduler, tested with fake tasks and no browser.
//
// Every ordering claim is checked against the order in which the fakes started
// and finished, recorded as events, rather than against wall clock time. A
// timing assertion passes on a fast machine and fails on a loaded one; an event
// order does not depend on how long anything took.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { concurrencyFor, schedule, type Task } from '../src/pool.ts';

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

interface Recorder {
  readonly events: string[];
  /** Called with a task's name when it ends, to let go of whoever waits on it. */
  readonly waiting: Map<string, Array<() => void>>;
  active: number;
  peak: number;
}

function recorder(): Recorder {
  return { events: [], waiting: new Map(), active: 0, peak: 0 };
}

/** Resolves once the named task has recorded its end. */
function ended(rec: Recorder, name: string): Promise<void> {
  if (rec.events.includes(`end:${name}`)) return Promise.resolve();
  return new Promise((resolve) => {
    rec.waiting.set(name, [...(rec.waiting.get(name) ?? []), resolve]);
  });
}

/** A task that logs its start and end, holds for `ms`, and resolves to `name`.
 *
 *  `after` names a task that has to end first. A test that needs one task to
 *  outlast another says so with it: a longer `ms` only makes that likely, and on
 *  a busy machine a 30ms timer has ended before a 15ms one. */
function fake(
  rec: Recorder,
  name: string,
  opts: { independent: boolean; locks?: readonly string[]; ms?: number; after?: string; fail?: boolean },
): Task<string> {
  return {
    independent: opts.independent,
    locks: opts.locks ?? [],
    async run() {
      rec.events.push(`start:${name}`);
      rec.active += 1;
      rec.peak = Math.max(rec.peak, rec.active);
      if (opts.after !== undefined) await ended(rec, opts.after);
      await wait(opts.ms ?? 0);
      rec.active -= 1;
      rec.events.push(`end:${name}`);
      for (const letGo of rec.waiting.get(name) ?? []) letGo();
      if (opts.fail) throw new Error(`${name} failed`);
      return name;
    },
  };
}

/** True when the two tasks were running at the same moment: each one's start
 *  happened before the other one's end. */
function overlapped(events: readonly string[], a: string, b: string): boolean {
  const at = (e: string) => events.indexOf(e);
  return at(`start:${b}`) < at(`end:${a}`) && at(`start:${a}`) < at(`end:${b}`);
}

// --- ordering ---------------------------------------------------------------

test('results come back in input order, whatever order the tasks finished in', async () => {
  const rec = recorder();
  const tasks = [
    fake(rec, 'slow', { independent: true, after: 'middle' }),
    fake(rec, 'fast', { independent: true }),
    fake(rec, 'middle', { independent: true, after: 'fast' }),
  ];
  const results = await schedule(tasks, 3);
  assert.deepEqual(results, ['slow', 'fast', 'middle'], 'input order, not finish order');
  assert.deepEqual(
    rec.events.filter((e) => e.startsWith('end:')),
    ['end:fast', 'end:middle', 'end:slow'],
    'and the tasks really did finish in a different order',
  );
});

test('two dependent workflows never overlap and run in the declared order', async () => {
  const rec = recorder();
  // The second one is quicker, so a scheduler that ran them as fast as possible
  // would let it finish first and read as the order having changed.
  const tasks = [
    fake(rec, 'first', { independent: false, ms: 15 }),
    fake(rec, 'second', { independent: false, ms: 1 }),
  ];
  await schedule(tasks, 4);
  assert.deepEqual(rec.events, ['start:first', 'end:first', 'start:second', 'end:second']);
  assert.equal(rec.peak, 1);
});

test('two independent workflows overlap in time', async () => {
  const rec = recorder();
  await schedule([
    fake(rec, 'one', { independent: true, ms: 30 }),
    fake(rec, 'two', { independent: true, ms: 30 }),
  ], 4);
  assert.ok(overlapped(rec.events, 'one', 'two'), `they should overlap: ${rec.events.join(' ')}`);
  assert.ok(
    rec.events.indexOf('start:two') < rec.events.indexOf('end:one'),
    'the second one starts before the first one ends',
  );
});

test('a dependent workflow between two independent runs alone, after the first and before the third', async () => {
  const rec = recorder();
  const results = await schedule([
    fake(rec, 'i1', { independent: true, ms: 20 }),
    fake(rec, 'dep', { independent: false, ms: 5 }),
    fake(rec, 'i2', { independent: true, ms: 20 }),
    fake(rec, 'i3', { independent: true, ms: 20 }),
  ], 4);
  assert.deepEqual(results, ['i1', 'dep', 'i2', 'i3']);
  const at = (e: string) => rec.events.indexOf(e);
  assert.ok(at('end:i1') < at('start:dep'), 'the independent run before it finishes first');
  assert.ok(at('end:dep') < at('start:i2'), 'nothing after it starts until it has finished');
  assert.ok(overlapped(rec.events, 'i2', 'i3'), 'the two independent runs after it still overlap');
  assert.equal(rec.peak, 2, 'the peak is the two independent runs, never the dependent one with them');
});

// --- the limit --------------------------------------------------------------

test('with a limit of two, five independent tasks never have more than two in flight', async () => {
  const rec = recorder();
  const tasks = ['a', 'b', 'c', 'd', 'e'].map((n) => fake(rec, n, { independent: true, ms: 10 }));
  await schedule(tasks, 2);
  assert.equal(rec.peak, 2, 'the limit is reached and never exceeded');
  assert.equal(rec.events.filter((e) => e.startsWith('start:')).length, 5, 'every task still runs');
});

test('with a limit of one, independent tasks run strictly one after another', async () => {
  const rec = recorder();
  const tasks = ['a', 'b', 'c', 'd', 'e'].map((n) => fake(rec, n, { independent: true, ms: 5 }));
  await schedule(tasks, 1);
  assert.equal(rec.peak, 1);
});

test('a limit below one is clamped to one rather than running nothing or everything', async () => {
  const rec = recorder();
  const tasks = ['a', 'b', 'c'].map((n) => fake(rec, n, { independent: true, ms: 5 }));
  assert.deepEqual(await schedule(tasks, 0), ['a', 'b', 'c']);
  assert.equal(rec.peak, 1);
});

// --- locks ------------------------------------------------------------------

test('two independent workflows that name the same persona never overlap, even with room to spare', async () => {
  const rec = recorder();
  await schedule([
    fake(rec, 'signup', { independent: true, locks: ['owner@example.test'], ms: 20 }),
    fake(rec, 'catalog', { independent: true, locks: ['owner@example.test'], ms: 20 }),
  ], 4);
  assert.ok(!overlapped(rec.events, 'signup', 'catalog'), rec.events.join(' '));
  assert.equal(rec.peak, 1);
});

test('two independent workflows that name different personas do overlap', async () => {
  const rec = recorder();
  await schedule([
    fake(rec, 'buyer', { independent: true, locks: ['buyer@example.test'], ms: 20 }),
    fake(rec, 'seller', { independent: true, locks: ['seller@example.test'], ms: 20 }),
  ], 4);
  assert.ok(overlapped(rec.events, 'buyer', 'seller'), rec.events.join(' '));
});

test('a task waiting on a persona does not hold up a task that is free to run', async () => {
  const rec = recorder();
  // "b" waits for "a" to release the owner. "c" is free and was declared after
  // "b", so it has to start while "b" is still waiting, not after it.
  await schedule([
    fake(rec, 'a', { independent: true, locks: ['owner'], ms: 30 }),
    fake(rec, 'b', { independent: true, locks: ['owner'], ms: 5 }),
    fake(rec, 'c', { independent: true, locks: ['other'], ms: 5 }),
  ], 2);
  const at = (e: string) => rec.events.indexOf(e);
  assert.ok(at('start:c') < at('start:b'), `c should start before b waits its turn: ${rec.events.join(' ')}`);
  assert.ok(at('end:a') <= at('start:b'), 'b starts only after a releases the owner');
});

test('a task with no locks never waits on one', async () => {
  const rec = recorder();
  await schedule([
    fake(rec, 'holder', { independent: true, locks: ['owner'], ms: 30 }),
    fake(rec, 'free', { independent: true, ms: 5 }),
  ], 2);
  assert.ok(overlapped(rec.events, 'holder', 'free'), rec.events.join(' '));
});

// --- failure ----------------------------------------------------------------

test('when a task rejects, the running ones finish, nothing new starts, and the first error is rethrown', async () => {
  const rec = recorder();
  await assert.rejects(
    schedule([
      fake(rec, 'boom', { independent: true, ms: 5, fail: true }),
      fake(rec, 'still', { independent: true, after: 'boom', ms: 25 }),
      fake(rec, 'never', { independent: true, ms: 5 }),
    ], 2),
    /boom failed/,
  );
  assert.ok(rec.events.includes('end:still'), 'the task already running is allowed to finish');
  assert.ok(!rec.events.includes('start:never'), 'and nothing else is started after the failure');
});

test('a serial task that rejects stops the list before the next one starts', async () => {
  const rec = recorder();
  await assert.rejects(
    schedule([
      fake(rec, 'first', { independent: false, ms: 1, fail: true }),
      fake(rec, 'second', { independent: false, ms: 1 }),
    ], 4),
    /first failed/,
  );
  assert.ok(!rec.events.includes('start:second'));
});

// --- concurrencyFor ---------------------------------------------------------

test('an explicit value from the job wins over the environment and the default', () => {
  assert.equal(concurrencyFor(3, { AF_CONCURRENCY: '7' }, 16), 3);
});

test('the environment wins over the default when the job names nothing', () => {
  assert.equal(concurrencyFor(undefined, { AF_CONCURRENCY: '6' }, 16), 6);
});

test('an unset or empty environment variable falls through to the default', () => {
  assert.equal(concurrencyFor(undefined, {}, 16), 4);
  assert.equal(concurrencyFor(undefined, { AF_CONCURRENCY: '' }, 16), 4);
});

test('the default is the smaller of four and the CPU count', () => {
  assert.equal(concurrencyFor(undefined, {}, 16), 4);
  assert.equal(concurrencyFor(undefined, {}, 2), 2);
  assert.equal(concurrencyFor(undefined, {}, 1), 1);
  assert.equal(concurrencyFor(undefined, {}, 0), 1, 'a machine that reports no CPUs still runs one');
});

test('a value that is not a positive whole number is refused, and the error names where it came from', () => {
  for (const bad of ['abc', '0', '-1', '2.5', ' 2', '2x']) {
    assert.throws(
      () => concurrencyFor(undefined, { AF_CONCURRENCY: bad }, 8),
      (err: unknown) => err instanceof Error && err.message.includes('AF_CONCURRENCY')
        && err.message.includes(`"${bad}"`),
      `AF_CONCURRENCY=${JSON.stringify(bad)} must be refused and named`,
    );
  }
  for (const bad of [0, -1, 2.5, Number.NaN]) {
    assert.throws(
      () => concurrencyFor(bad, {}, 8),
      (err: unknown) => err instanceof Error && err.message.includes("the job's concurrency"),
      `an explicit ${String(bad)} must be refused and named`,
    );
  }
});

test('the result is capped at sixteen, however large the request', () => {
  assert.equal(concurrencyFor(200, {}, 8), 16);
  assert.equal(concurrencyFor(undefined, { AF_CONCURRENCY: '99' }, 8), 16);
  assert.equal(concurrencyFor(16, {}, 8), 16);
});
