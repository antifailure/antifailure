// The result document the runner builds must carry the same usage shape the
// engine's golden expects, on both sides of the runner/engine boundary.
// Renaming a usage field on either side must fail a test on that side, so
// this test compares key sets and value types, never values: the values come
// from the runner's own fake model here, and the golden pins the engine's.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import type { Evidence, Session } from '../src/browser.ts';
import type { Page } from '../src/login.ts';
import type { Snapshot } from '../src/workflow.ts';
import { addUsage, type Usage } from '../src/usage.ts';
import type { Completion } from '../src/model.ts';

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);
const testdataDir = join(__dirname, '..', '..', 'engine', 'internal', 'env', 'testdata');

function readGolden(name: string): unknown {
  return JSON.parse(readFileSync(join(testdataDir, name), 'utf8'));
}

function sortedKeys(value: unknown): string[] {
  if (value === null || typeof value !== 'object') return [];
  return Object.keys(value as Record<string, unknown>).slice().sort();
}

// The observation fields: present on the result exactly when the golden has
// them, with the same element keys and value types. A workflow that observed
// nothing has the keys absent on both sides, never an empty array.
function assertObservationShape(mine: object, golden: object, where: string): void {
  for (const key of ['visited', 'requests']) {
    assert.equal(
      Object.hasOwn(mine, key), Object.hasOwn(golden, key),
      `${key} presence for ${where} does not match the golden`,
    );
  }
  const m = mine as Record<string, unknown>;
  const g = golden as Record<string, unknown>;
  if (Array.isArray(g.visited)) {
    assert.ok(Array.isArray(m.visited), `visited for ${where} is not an array`);
    for (const url of m.visited) {
      assert.equal(typeof url, 'string', `visited entry for ${where} is not a string`);
    }
  }
  if (Array.isArray(g.requests)) {
    assert.ok(Array.isArray(m.requests), `requests for ${where} is not an array`);
    const goldenShape = sortedKeys(g.requests[0]);
    for (const request of m.requests as unknown[]) {
      assert.deepEqual(sortedKeys(request), goldenShape, `request keys for ${where} do not match the golden`);
      for (const key of goldenShape) {
        assert.equal(
          typeof (request as Record<string, unknown>)[key], typeof (g.requests[0] as Record<string, unknown>)[key],
          `request.${key} for ${where} has the wrong type`,
        );
      }
    }
  }
}

function assertUsageShape(actual: unknown, expected: unknown, where: string): void {
  assert.equal(
    actual === undefined, expected === undefined,
    `usage is missing for ${where} when the golden has it, or the other way around`,
  );
  if (actual === undefined) return;
  assert.deepEqual(
    sortedKeys(actual), sortedKeys(expected),
    `usage keys for ${where} do not match the golden: got ${JSON.stringify(sortedKeys(actual))}`,
  );
  const actualRecord = actual as Record<string, unknown>;
  const expectedRecord = expected as Record<string, unknown>;
  for (const key of sortedKeys(expected)) {
    assert.equal(
      typeof actualRecord[key], typeof expectedRecord[key],
      `usage.${key} for ${where} is ${typeof actualRecord[key]}, expected ${typeof expectedRecord[key]}`,
    );
  }
}

// A browser-less session, so this test proves what the runner reports without
// needing Playwright's Chromium downloaded. Session.open is what a checkout
// should not require for that.
class FakePage implements Page {
  readonly #url: string;
  readonly #navigated: () => void;
  constructor(url: string, navigated: () => void) {
    this.#url = url;
    this.#navigated = navigated;
  }
  async goto(): Promise<void> {
    this.#navigated();
  }
  async fill(): Promise<void> {}
  async check(): Promise<void> {}
  async click(): Promise<void> {}
  async has(): Promise<boolean> { return false; }
  async waitForAny(): Promise<RegExp | null> { return null; }
  async text(): Promise<string> { return ''; }
  url(): string { return this.#url; }
}

// The fake is keyed by the workflow it serves, which the runner passes as the
// live agent id. 'sign in' reaches two requests on one document. The cassette
// replay has no document at all, so it observes nothing: its result must carry
// neither visited nor requests, which the golden pins.
class FakeSession {
  readonly #text: string;
  #opened = false;
  readonly #url: string;
  readonly #requests: { method: string; path: string }[];
  // The read appears when the page loads and the order when the control is
  // pressed, as they do in a real session. So nothing the workflow did before it
  // navigated is mistaken for its own, and the first attempt, which presses
  // nothing, sent no write and can be repeated.
  #navigated = false;
  constructor(text: string, workflow: string) {
    this.#text = text === 'Already there.' ? text : workflow === 'sign in' ? 'Welcome home' : 'Recording replayed';
    this.#url = workflow === 'replay the cassette' ? '' : 'http://127.0.0.1:1/';
    this.#requests = workflow === 'sign in'
      ? [{ method: 'GET', path: '/dashboard' }, { method: 'POST', path: '/api/orders' }]
      : [];
  }
  page(): Page {
    const page = new FakePage(this.#url, () => {
      this.#navigated = true;
    });
    page.click = async () => { this.#opened = true; };
    return page;
  }
  async snapshot(): Promise<Snapshot> {
    return {
      url: this.#url, title: 'The page', fields: [], controls: ['Next'],
      submits: [], unnamed: 0, text: this.#opened || this.#text === 'Already there.' ? this.#text : 'Sign in to continue.',
    };
  }
  reached(): { method: string; path: string }[] {
    return this.#navigated ? this.#requests.filter(({ method }) => method === 'GET' || this.#opened) : [];
  }
  markSignedIn(): void {}
  async close(): Promise<Evidence> {
    return { console: [], failed: [], dom: [], responses: [] };
  }
}

test('run() reports per workflow usage across attempts, and none when there are no calls', async () => {
  const golden = readGolden('runner_result_usage.golden.json') as {
    results: Array<{ workflow: string; usage?: unknown; visited?: unknown; requests?: unknown }>;
    usage?: unknown;
  };

  const artifacts = mkdtempSync(join(tmpdir(), 'af-contract-usage-'));
  let sessionText = 'Sign in to continue.';
  // The fake browser travels in the job, so nothing outlives this test.
  const open: NonNullable<Job['open']> = async (options) =>
    new FakeSession(sessionText, options.live?.agent ?? '') as unknown as Session;

  try {
    let calls = 0;
    const script: (string | Completion)[] = [
      // Attempt one of 'sign in': the model is stuck, so the workflow fails
      // and is retried. The call still happened and its usage is charged.
      { text: '{"action":"stuck","why":"nothing on this page moves the workflow forward"}',
        usage: { inputTokens: 100, outputTokens: 50 }, from: 'provider' },
      // It is then asked what the page it stopped on shows, and cannot tell.
      { text: '{"answers":[{"n":1,"answer":"cannot tell"}]}', usage: { inputTokens: 100, outputTokens: 50 }, from: 'provider' },
      // Attempt two: click, and the page shows it, so the workflow passes after
      // one retry.
      { text: '{"action":"click","target":"Next","why":"signed in"}', usage: { inputTokens: 100, outputTokens: 50 }, from: 'provider' },
      { text: '{"answers":[{"n":1,"answer":"met","quotes":["Welcome home"]}]}', usage: { inputTokens: 100, outputTokens: 50 }, from: 'provider' },
      { text: 'VERDICT: true', usage: { inputTokens: 100, outputTokens: 50 }, from: 'provider' },
      // A cassette answer: it cost what an old recording said it cost, which
      // is nothing, and it is still a call. usage is absent on purpose: an
      // unreported call.
      { text: '{"action":"click","target":"Next","why":"replayed"}', from: 'cassette' },
      { text: '{"answers":[{"n":1,"answer":"met","quotes":["Recording replayed"]}]}', from: 'cassette' },
      { text: 'VERDICT: true', from: 'cassette' },
    ];
    const complete = async (): Promise<string | Completion> => {
      calls += 1;
      return script[calls - 1]!;
    };

    const job: Job = {
      baseURL: 'http://127.0.0.1:1',
      artifacts,
      workflows: [
        { name: 'sign in', description: 'Sign in and see the welcome.', expect: ['Welcome home'] },
        { name: 'replay the cassette', description: 'Replay recorded answers.', expect: ['Recording replayed.'] },
      ],
      personas: [],
      model: { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'test' },
      complete,
      attempts: 2,
      headless: true,
      open,
    };
    const results = await run(job);

    // The quiet workflow never touches the model: no usage field at all.
    sessionText = 'Already there.';
    const quietJob: Job = {
      baseURL: 'http://127.0.0.1:1',
      artifacts,
      workflows: [
        { name: 'quiet', description: 'No model at all.', expect: ['"Already there."'] },
      ],
      personas: [],
      attempts: 2,
      headless: true,
      open,
    };
    const quietResults = await run(quietJob);

    const allResults = [...results, ...quietResults];

    // Every address the result reports is in the reduced shape: a query carries
    // parameter names only, so no "=" is followed by a value anywhere in a
    // visited URL or a request path, and no fragment is kept.
    for (const result of allResults) {
      const addresses = [
        ...(result.visited ?? []),
        ...(result.requests ?? []).map((request) => request.path),
      ];
      for (const address of addresses) {
        assert.doesNotMatch(address, /=[^&#]/, `${result.workflow} reported a value in ${address}`);
        assert.doesNotMatch(address, /#/, `${result.workflow} reported a fragment in ${address}`);
      }
    }
    let totalUsage: Usage | undefined;
    for (const result of allResults) {
      totalUsage = addUsage(totalUsage, result.usage);
    }

    // The runner's own values, from its own fake model.
    assert.equal(results.length, 2);
    assert.equal(results[0]!.workflow, 'sign in');
    assert.deepEqual(results[0]!.usage, {
      inputTokens: 500, outputTokens: 250, calls: 5, unreportedCalls: 0, source: 'provider',
    });
    assert.equal(results[1]!.workflow, 'replay the cassette');
    assert.deepEqual(results[1]!.usage, {
      inputTokens: 0, outputTokens: 0, calls: 3, unreportedCalls: 3, source: 'cassette',
    });
    assert.equal(quietResults.length, 1);
    assert.equal(quietResults[0]!.workflow, 'quiet');
    assert.equal(quietResults[0]!.usage, undefined);
    assert.equal(Object.hasOwn(quietResults[0]!, 'usage'), false, 'no model calls means no usage field');
    assert.ok(totalUsage);
    assert.deepEqual(totalUsage, {
      inputTokens: 500, outputTokens: 250, calls: 8, unreportedCalls: 3, source: 'mixed',
    });

    // The contract with the golden: same keys, same value types, on both
    // sides of the boundary.
    for (const goldenResult of golden.results) {
      const mine = allResults.find((r) => r.workflow === goldenResult.workflow);
      assert.ok(mine, `no result for workflow ${goldenResult.workflow}`);
      assertUsageShape(mine.usage, (goldenResult as { usage?: unknown }).usage, goldenResult.workflow);
      assertObservationShape(mine, goldenResult, goldenResult.workflow);
    }
    // The sign in run reports what it reached, with the values the fake gave it.
    const signIn = allResults.find((r) => r.workflow === 'sign in');
    assert.deepEqual(signIn?.visited, ['/']);
    assert.deepEqual(signIn?.requests, [
      { method: 'GET', path: '/dashboard' }, { method: 'POST', path: '/api/orders' },
    ]);
    assertUsageShape(totalUsage, golden.usage, 'top level');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});
