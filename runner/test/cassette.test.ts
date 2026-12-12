// Recording and replaying model answers.
//
// The properties that matter are the ones that decide whether a scheduled run
// costs money and whether it can lie:
//
//   a replay must never reach the network, including on a miss
//   a miss must be visible, not a quiet fall back to a cheaper planner
//   two different pages must not share one recording
//   two different models must not share one recording
//   recording twice in one run must ask once
//
// Each of those is a test below, and each of them is a way this could have
// been written that would look fine and be wrong.

import { describe, it, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Cassette, CassetteMiss, cassetteFromEnvironment, keyFor } from '../src/cassette.ts';
import type { Completion, ModelConfig } from '../src/model.ts';
import type { CallUsage } from '../src/usage.ts';

// A wrapped complete now returns { text, usage, from } instead of a bare
// string, so tests unwrap the text before comparing answers.
const answer = (result: string | Completion): string =>
  typeof result === 'string' ? result : result.text;
const usageOf = (result: string | Completion): CallUsage | undefined =>
  typeof result === 'string' ? undefined : result.usage;

const anthropic: ModelConfig = {
  provider: 'anthropic',
  apiKey: 'not-a-real-key',
  model: 'claude-sonnet-5',
};
const openai: ModelConfig = { provider: 'openai', apiKey: 'not-a-real-key', model: 'gpt-4.1' };

describe('a cassette', () => {
  let dir: string;

  before(() => {
    dir = mkdtempSync(join(tmpdir(), 'af-cassette-'));
  });
  after(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  it('records an answer and replays it without asking again', async () => {
    let asked = 0;
    const record = new Cassette(dir, 'record').wrap(async () => {
      asked += 1;
      return '{"action":"click","target":"Send link","why":"it is the only button"}';
    });

    const first = answer(await record('a page with a Send link button', anthropic));
    assert.equal(asked, 1);
    assert.match(first, /Send link/);

    const replay = new Cassette(dir, 'replay').wrap(async () => {
      throw new Error('a replay reached the network');
    });
    const second = answer(await replay('a page with a Send link button', anthropic));
    assert.equal(second, first, 'the replayed answer is not the recorded one');
    assert.equal(asked, 1, 'replaying asked the model again');
  });

  it('asks once when the same page comes round twice in one recording run', async () => {
    // Two identical pages in one run are one question. Asking twice costs
    // twice and can answer differently, which would put two answers under one
    // key and make the recording depend on which one landed last.
    const fresh = mkdtempSync(join(tmpdir(), 'af-cassette-once-'));
    try {
      let asked = 0;
      const record = new Cassette(fresh, 'record').wrap(async () => {
        asked += 1;
        return `answer ${asked}`;
      });
      const a = answer(await record('the same page', anthropic));
      const b = answer(await record('the same page', anthropic));
      assert.equal(asked, 1, `the model was asked ${asked} times for one page`);
      assert.equal(a, b);
    } finally {
      rmSync(fresh, { recursive: true, force: true });
    }
  });

  it('refuses a miss rather than reaching the network', async () => {
    let asked = 0;
    const replay = new Cassette(dir, 'replay').wrap(async () => {
      asked += 1;
      return 'this must never happen';
    });

    await assert.rejects(
      () => replay('a page nobody recorded', anthropic),
      (err: unknown) => {
        assert.ok(err instanceof CassetteMiss, `threw ${err} instead of a CassetteMiss`);
        // The message has to say what to do. A miss on a schedule is read by
        // somebody who did not write the cassette.
        assert.match(err.message, /re-record/i);
        return true;
      },
    );
    assert.equal(asked, 0, 'a miss called the model, which is what recorded mode exists to prevent');
  });

  it('does not replay one page as another', async () => {
    const replay = new Cassette(dir, 'replay').wrap(async () => 'never');
    // One character different is a different page and must be a miss. A key
    // built from a subset of the prompt would hit here, and a wrong hit looks
    // like a pass.
    await assert.rejects(() => replay('a page with a Send link button.', anthropic), CassetteMiss);
  });

  it('does not replay one model as another', async () => {
    const replay = new Cassette(dir, 'replay').wrap(async () => 'never');
    await assert.rejects(
      () => replay('a page with a Send link button', openai),
      CassetteMiss,
      'an answer recorded from one model was replayed as another',
    );
    assert.notEqual(
      keyFor('a page', anthropic),
      keyFor('a page', openai),
      'two providers share a key, so a recording made with one replays as the other',
    );
  });

  it('writes a recording a person can read', async () => {
    const files = readdirSync(dir).filter((f) => f.endsWith('.json'));
    assert.ok(files.length > 0);
    const body = JSON.parse(readFileSync(join(dir, files[0]!), 'utf8')) as Record<string, unknown>;
    for (const field of ['model', 'provider', 'prompt', 'response', 'recordedAt']) {
      assert.ok(field in body, `a recording does not carry ${field}, so a stale one is unreadable`);
    }
    // The prompt in full, because a directory of hashes nobody can read is a
    // directory nobody can review.
    assert.equal(typeof body.prompt, 'string');
    assert.ok((body.prompt as string).length > 0);
  });

  it('counts what it did, so a run can say whether the cassette was used at all', async () => {
    const fresh = mkdtempSync(join(tmpdir(), 'af-cassette-count-'));
    try {
      const cassette = new Cassette(fresh, 'record');
      const record = cassette.wrap(async () => 'an answer');
      await record('page one', anthropic);
      await record('page two', anthropic);
      await record('page one', anthropic);
      assert.equal(cassette.written, 2);
      assert.equal(cassette.read, 1);
      assert.equal(cassette.size(), 2);
    } finally {
      rmSync(fresh, { recursive: true, force: true });
    }
  });

  it('carries usage from a recorded answer into the replay', async () => {
    const fresh = mkdtempSync(join(tmpdir(), 'af-cassette-usage-'));
    try {
      let asked = 0;
      const record = new Cassette(fresh, 'record').wrap(async () => {
        asked += 1;
        return {
          text: '{"action":"click","target":"Send link","why":"it is the only button"}',
          usage: { inputTokens: 100, outputTokens: 50 },
          from: 'provider',
        };
      });
      const first = await record('a page with a Send link button', anthropic);
      assert.equal(asked, 1);
      assert.equal(answer(first), '{"action":"click","target":"Send link","why":"it is the only button"}');
      assert.equal(usageOf(first)?.inputTokens, 100);

      // What the provider reported rides the recording on disk, so a reviewer
      // sees the cost and a replay serves the same numbers without asking
      // again.
      const files = readdirSync(fresh).filter((f) => f.endsWith('.json'));
      assert.equal(files.length, 1);
      const body = JSON.parse(readFileSync(join(fresh, files[0]!), 'utf8')) as Record<string, unknown>;
      assert.deepEqual(body.usage, { inputTokens: 100, outputTokens: 50 });

      const replay = new Cassette(fresh, 'replay').wrap(async () => {
        throw new Error('a replay reached the network');
      });
      const second = await replay('a page with a Send link button', anthropic);
      assert.equal(asked, 1, 'replaying asked the model again');
      assert.equal(answer(second), answer(first));
      assert.deepEqual(usageOf(second), { inputTokens: 100, outputTokens: 50 });
    } finally {
      rmSync(fresh, { recursive: true, force: true });
    }
  });

  it('replays an old recording without usage as an unreported call', async () => {
    const fresh = mkdtempSync(join(tmpdir(), 'af-cassette-old-'));
    try {
      // A recording made before this runner recorded usage has no usage field
      // on disk: it replays as a call that still happened, at zero tokens,
      // counted as unreported rather than mistaken for a free call.
      writeFileSync(join(fresh, `${keyFor('an old page', anthropic)}.json`), JSON.stringify({
        model: anthropic.model,
        provider: anthropic.provider,
        prompt: 'an old page',
        response: '{"action":"done","why":"recorded long ago"}',
        recordedAt: '2025-01-01T00:00:00.000Z',
      }));
      const replay = new Cassette(fresh, 'replay').wrap(async () => {
        throw new Error('a replay reached the network');
      });
      const served = await replay('an old page', anthropic);
      assert.equal(answer(served), '{"action":"done","why":"recorded long ago"}');
      assert.equal(usageOf(served), undefined);
    } finally {
      rmSync(fresh, { recursive: true, force: true });
    }
  });
});

describe('reading a cassette out of the environment', () => {
  it('is off when no directory is named', () => {
    assert.equal(cassetteFromEnvironment({}), undefined);
    assert.equal(cassetteFromEnvironment({ AF_MODEL_CASSETTE_MODE: 'record' }), undefined);
  });

  it('replays by default, because the other default spends money on a schedule', () => {
    const dir = mkdtempSync(join(tmpdir(), 'af-cassette-env-'));
    try {
      const cassette = cassetteFromEnvironment({ AF_MODEL_CASSETTE: dir });
      assert.equal(cassette?.mode, 'replay');
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('records only when asked in words', () => {
    const dir = mkdtempSync(join(tmpdir(), 'af-cassette-env2-'));
    try {
      const cassette = cassetteFromEnvironment({
        AF_MODEL_CASSETTE: dir,
        AF_MODEL_CASSETTE_MODE: 'record',
      });
      assert.equal(cassette?.mode, 'record');
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('stops on a mode it does not recognise rather than guessing', () => {
    // Guessing here means choosing between spending money and not running.
    assert.throws(
      () => cassetteFromEnvironment({ AF_MODEL_CASSETTE: '/tmp/x', AF_MODEL_CASSETTE_MODE: 'yes' }),
      /record.*replay/,
    );
  });
});

// Two workers that ask the same question at the same moment, in record mode.
// Before the in flight map, both missed the file, both paid for an answer, and
// the later write replaced the earlier one under the same key. Now the second
// caller waits for the first, so the model is asked once and one answer is
// filed.
describe('a cassette asked the same question twice at once', () => {
  let dir: string;

  before(() => {
    dir = mkdtempSync(join(tmpdir(), 'af-cassette-inflight-'));
  });
  after(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  it('asks the model once, serves both callers the one answer, and files one recording', async () => {
    let asked = 0;
    const cassette = new Cassette(dir, 'record');
    const complete = cassette.wrap(async (prompt) => {
      asked += 1;
      await new Promise((resolve) => setTimeout(resolve, 20));
      return { text: `answer ${asked} to ${prompt}`, usage: { inputTokens: 5, outputTokens: 2 }, from: 'provider' as const };
    });

    const [first, second] = await Promise.all([
      complete('the same page', anthropic),
      complete('the same page', anthropic),
    ]);

    assert.equal(asked, 1, 'the model was asked once for the two identical prompts');
    assert.equal(answer(first), answer(second), 'both callers get the same answer');
    assert.equal(usageOf(first)?.inputTokens, 5, 'the caller that made the call carries its cost');
    assert.deepEqual(usageOf(second), { inputTokens: 0, outputTokens: 0 },
      'the waiter carries a reported zero, so the call is neither counted twice nor read as unreported');
    assert.equal(cassette.written, 1);
    assert.equal(readdirSync(dir).filter((f) => f.endsWith('.json')).length, 1,
      'one key, one file');
  });

  it('does not coalesce two different prompts', async () => {
    let asked = 0;
    const complete = new Cassette(dir, 'record').wrap(async (prompt) => {
      asked += 1;
      await new Promise((resolve) => setTimeout(resolve, 5));
      return `answer to ${prompt}`;
    });
    const [a, b] = await Promise.all([
      complete('page one', anthropic),
      complete('page two', anthropic),
    ]);
    assert.equal(asked, 2);
    assert.notEqual(answer(a), answer(b));
  });

  it('a failed call does not leave a stale in flight entry behind', async () => {
    let attempts = 0;
    const complete = new Cassette(dir, 'record').wrap(async () => {
      attempts += 1;
      if (attempts === 1) throw new Error('the provider was down');
      return 'the answer on the second try';
    });
    await assert.rejects(complete('a fresh page', anthropic), /provider was down/);
    assert.equal(answer(await complete('a fresh page', anthropic)), 'the answer on the second try',
      'the next caller asks again rather than waiting on the one that failed');
    assert.equal(attempts, 2);
  });
});
