import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  NETWORK_CHANGED_RETRIES,
  isNetworkChanged,
  retryNetworkChange,
} from '../src/navigate.ts';
import { steady } from './fixtures/steady.ts';

const NETWORK_ERROR = new Error('page.goto: net::ERR_NETWORK_CHANGED at http://127.0.0.1:1/');

function recordingSleep(): { pauses: number[]; sleep: (ms: number) => Promise<void> } {
  const pauses: number[] = [];
  return {
    pauses,
    sleep: (ms: number) => {
      pauses.push(ms);
      return Promise.resolve();
    },
  };
}

test('retryNetworkChange retries net::ERR_NETWORK_CHANGED once and then succeeds', async () => {
  const { pauses, sleep } = recordingSleep();
  let calls = 0;
  const value = await retryNetworkChange(async () => {
    calls += 1;
    if (calls === 1) throw NETWORK_ERROR;
    return 'ok';
  }, { sleep });
  assert.equal(value, 'ok');
  assert.equal(calls, 2);
  assert.deepEqual(pauses, [400]);
});

test('retryNetworkChange fails after all retries with the total attempt count chained as cause', async () => {
  const { pauses, sleep } = recordingSleep();
  let calls = 0;
  await assert.rejects(
    () =>
      retryNetworkChange(async () => {
        calls += 1;
        throw NETWORK_ERROR;
      }, { retries: NETWORK_CHANGED_RETRIES, sleep }),
    (err: unknown) => {
      assert.ok(err instanceof Error);
      assert.match(err.message, /ERR_NETWORK_CHANGED persisted across 4 attempts/);
      assert.equal(calls, 1 + NETWORK_CHANGED_RETRIES);
      assert.deepEqual(pauses, [400, 800, 1200]);
      assert.ok(err.cause instanceof Error);
      assert.equal(err.cause, NETWORK_ERROR);
      return true;
    },
  );
});

test('retryNetworkChange rethrows other errors at once with no retry', async () => {
  const { pauses, sleep } = recordingSleep();
  const other = new Error('page.goto: net::ERR_CONNECTION_REFUSED at http://127.0.0.1:1/');
  let calls = 0;
  await assert.rejects(
    () =>
      retryNetworkChange(async () => {
        calls += 1;
        throw other;
      }, { sleep }),
    (err: unknown) => {
      assert.equal(err, other);
      return true;
    },
  );
  assert.equal(calls, 1);
  assert.deepEqual(pauses, []);
});

test('isNetworkChanged is false for non-errors and other messages', () => {
  assert.equal(isNetworkChanged(null), false);
  assert.equal(isNetworkChanged(undefined), false);
  assert.equal(isNetworkChanged('net::ERR_NETWORK_CHANGED'), false);
  assert.equal(isNetworkChanged({ message: 'net::ERR_NETWORK_CHANGED' }), false);
  assert.equal(
    isNetworkChanged(new Error('page.goto: net::ERR_CONNECTION_REFUSED at http://127.0.0.1:1/')),
    false,
  );
  assert.equal(isNetworkChanged(new Error('something else entirely')), false);
  assert.equal(isNetworkChanged(NETWORK_ERROR), true);
});

test('retryNetworkChange succeeds on the first try with one call and no pause', async () => {
  const { pauses, sleep } = recordingSleep();
  let calls = 0;
  const value = await retryNetworkChange(async () => {
    calls += 1;
    return 'done';
  }, { sleep });
  assert.equal(value, 'done');
  assert.equal(calls, 1);
  assert.deepEqual(pauses, []);
});

test('a page the tests open is loaded again when the network changed, and only then', async () => {
  const page = (error: Error) => {
    let asked = 0;
    const pw = steady({ goto: async () => { if (++asked === 1) throw error; return null; } } as never);
    return { load: () => pw.goto('http://x/'), asked: () => asked };
  };
  const changed = page(NETWORK_ERROR);
  await changed.load();
  assert.equal(changed.asked(), 2);
  const refused = page(new Error('page.goto: net::ERR_CONNECTION_REFUSED'));
  await assert.rejects(refused.load(), /ERR_CONNECTION_REFUSED/);
  assert.equal(refused.asked(), 1);
});
