// run() with independent workflows, driven through a fake browser and a scripted
// planner, so every claim here is about the runner and none is about Chromium.
//
// The fake browser and the planner both wait for a few milliseconds, which is
// what lets two workflows genuinely overlap. Overlap is judged from the order of
// recorded events (open, then close) rather than from the clock, for the same
// reason as pool.test.ts.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job, type SessionLike } from '../src/execute.ts';
import type { Evidence } from '../src/browser.ts';
import type { Page, Persona } from '../src/login.ts';
import type { Action, Planner, Snapshot, Workflow } from '../src/workflow.ts';
import type { Assignment, ResolvedDiversity } from '../src/personality.ts';

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/** A page that does nothing when driven. The planner decides what happens, so
 *  the page only has to answer the questions the runner asks of it. */
class FakePage implements Page {
  readonly #url: string;
  constructor(url: string) {
    this.#url = url;
  }
  async goto(): Promise<void> {}
  async fill(): Promise<void> {}
  async check(): Promise<void> {}
  async click(): Promise<void> {}
  async has(): Promise<boolean> { return false; }
  async waitForAny(): Promise<RegExp | null> { return null; }
  async text(): Promise<string> { return ''; }
  url(): string { return this.#url; }
}

/** One browser session. It has its own cookie jar, which is the state a second
 *  workflow must never see. */
class FakeSession implements SessionLike {
  readonly agent: string;
  readonly jar = new Map<string, string>();
  readonly closedAs: string[] = [];
  readonly #text: string;
  readonly #events: string[];

  constructor(agent: string, text: string, events: string[]) {
    this.agent = agent;
    this.#text = text;
    this.#events = events;
    // Each session is given a cookie that names the workflow it belongs to, so
    // anything that reads the wrong jar says so in its result.
    this.jar.set('owner', agent);
  }
  page(): Page {
    return new FakePage('http://127.0.0.1:1/');
  }
  async snapshot(): Promise<Snapshot> {
    return {
      url: 'http://127.0.0.1:1/', title: this.jar.get('owner') ?? '', fields: [], controls: [],
      submits: [], unnamed: 0, text: this.#text,
    };
  }
  reached(): { method: string; path: string }[] {
    return [];
  }
  markSignedIn(): void {}
  async close(name: string): Promise<Evidence> {
    this.closedAs.push(name);
    this.#events.push(`end:${this.agent}`);
    // Named after the attempt, the way a real session names its trace, so a
    // result says which attempt its evidence came from.
    return { trace: `${name}.trace.zip`, console: [], failed: [], dom: [], responses: [] };
  }
}

interface Harness {
  readonly events: string[];
  readonly sessions: FakeSession[];
  /** The open function a job is given. `text` decides what a session's page
   *  says, by agent and by how many sessions that agent has already opened. */
  open(opts: {
    readonly delayMs?: number;
    readonly text?: (agent: string, nth: number) => string;
  }): NonNullable<Job['open']>;
}

function harness(): Harness {
  const events: string[] = [];
  const sessions: FakeSession[] = [];
  return {
    events,
    sessions,
    open(opts) {
      const opened = new Map<string, number>();
      return async (options) => {
        const agent = options.live?.agent ?? '';
        const nth = (opened.get(agent) ?? 0) + 1;
        opened.set(agent, nth);
        events.push(`start:${agent}`);
        await wait(opts.delayMs ?? 0);
        const session = new FakeSession(agent, opts.text?.(agent, nth) ?? 'Nothing here.', events);
        sessions.push(session);
        return session;
      };
    },
  };
}

/** A planner that answers each workflow's Nth call from a script, after a delay
 *  chosen per workflow. Calls are counted per workflow across attempts, so a
 *  script can make the first attempt fail and the second pass. */
class ScriptedPlanner implements Planner {
  readonly #delay: Record<string, number>;
  readonly #script: (name: string, call: number, snapshot: Snapshot) => Action;
  readonly #calls = new Map<string, number>();

  constructor(
    delay: Record<string, number>,
    script: (name: string, call: number, snapshot: Snapshot) => Action,
  ) {
    this.#delay = delay;
    this.#script = script;
  }
  async next(workflow: Workflow, snapshot: Snapshot): Promise<Action> {
    const call = (this.#calls.get(workflow.name) ?? 0) + 1;
    this.#calls.set(workflow.name, call);
    await wait(this.#delay[workflow.name] ?? 0);
    return this.#script(workflow.name, call, snapshot);
  }
}

const done: (name: string, call: number, snapshot: Snapshot) => Action = (_n, _c, snapshot) =>
  ({ kind: 'done', why: snapshot.title });

/** The first and last moments a workflow was running: when it opened its first
 *  session and when it closed its last. */
function spanOf(events: readonly string[], name: string): { start: number; end: number } {
  return {
    start: events.indexOf(`start:${name}`),
    end: events.lastIndexOf(`end:${name}`),
  };
}

function overlapping(events: readonly string[], a: string, b: string): boolean {
  const x = spanOf(events, a);
  const y = spanOf(events, b);
  return y.start < x.end && x.start < y.end;
}

function workflow(name: string, extra: Partial<Workflow> = {}): Workflow {
  return { name, description: `The ${name} flow.`, expect: [`${name} done`], ...extra };
}

function jobFor(
  h: Harness,
  workflows: Workflow[],
  extra: Partial<Job> & { readonly delayMs?: number; readonly text?: Parameters<Harness['open']>[0]['text'] } = {},
): { job: Job; artifacts: string } {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-parallel-'));
  const { delayMs, text, ...rest } = extra;
  return {
    artifacts,
    job: {
      baseURL: 'http://127.0.0.1:1',
      artifacts,
      workflows,
      personas: [],
      attempts: 2,
      headless: true,
      open: h.open({ ...(delayMs === undefined ? {} : { delayMs }), ...(text ? { text } : {}) }),
      ...rest,
    },
  };
}

const owner: Persona = { name: 'owner', email: 'owner@example.test', login: 'none' };
const guest: Persona = { name: 'guest', email: 'guest@example.test', login: 'none' };

// --- ordering and overlap ----------------------------------------------------

test('independent workflows overlap, dependent ones keep their place, and results keep the declared order', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('first', { independent: false }),
    workflow('quick', { independent: true }),
    workflow('slow', { independent: true }),
    workflow('last', { independent: false }),
  ], { delayMs: 3, concurrency: 4, planner: new ScriptedPlanner(
    { quick: 1, slow: 25 }, done,
  ) });
  try {
    const results = await run(job);
    assert.deepEqual(results.map((r) => r.workflow), ['first', 'quick', 'slow', 'last']);
    assert.ok(overlapping(h.events, 'quick', 'slow'), `quick and slow overlap: ${h.events.join(' ')}`);
    assert.ok(spanOf(h.events, 'first').end < spanOf(h.events, 'quick').start,
      'the dependent workflow before them finishes before the independent pair starts');
    assert.ok(spanOf(h.events, 'slow').end < spanOf(h.events, 'last').start,
      'the dependent workflow after them starts only once they have all finished');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('with concurrency one, independent workflows run one after another', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('a', { independent: true }),
    workflow('b', { independent: true }),
  ], { delayMs: 2, concurrency: 1, planner: new ScriptedPlanner({ a: 10, b: 1 }, done) });
  try {
    await run(job);
    assert.ok(!overlapping(h.events, 'a', 'b'), h.events.join(' '));
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

// --- locks: one persona, one workflow at a time -----------------------------

test('two independent workflows signing in as the same persona never overlap, even with room to spare', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('sign up', { independent: true, persona: 'owner' }),
    workflow('catalog', { independent: true, persona: 'owner' }),
  ], { delayMs: 2, concurrency: 4, personas: [owner], planner: new ScriptedPlanner(
    { 'sign up': 15, catalog: 15 }, done,
  ) });
  try {
    await run(job);
    assert.ok(!overlapping(h.events, 'sign up', 'catalog'), h.events.join(' '));
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('two independent workflows signing in as different personas do overlap', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('as owner', { independent: true, persona: 'owner' }),
    workflow('as guest', { independent: true, persona: 'guest' }),
  ], { delayMs: 2, concurrency: 4, personas: [owner, guest], planner: new ScriptedPlanner(
    { 'as owner': 15, 'as guest': 15 }, done,
  ) });
  try {
    await run(job);
    assert.ok(overlapping(h.events, 'as owner', 'as guest'), h.events.join(' '));
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

// --- isolation --------------------------------------------------------------

test('each concurrent workflow gets its own session, and no session can see another one\'s cookies', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('alpha', { independent: true }),
    workflow('beta', { independent: true }),
  ], { delayMs: 5, concurrency: 2, planner: new ScriptedPlanner({ alpha: 10, beta: 10 }, done) });
  try {
    const results = await run(job);
    assert.equal(h.sessions.length, 2);
    const [one, two] = h.sessions;
    assert.ok(one !== two, 'two workflows never share a session object');
    assert.ok(one!.jar !== two!.jar, 'nor a cookie jar');
    // Each workflow read the cookie of its own session, and only that one.
    assert.equal(results.find((r) => r.workflow === 'alpha')?.outcome.detail, 'alpha');
    assert.equal(results.find((r) => r.workflow === 'beta')?.outcome.detail, 'beta');
    assert.equal(two!.jar.get('owner'), 'beta');
    assert.equal(one!.jar.get('owner'), 'alpha');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

function assignment(workflowName: string, agentIndex: number): Assignment {
  return {
    workflow: workflowName,
    agentIndex,
    personality: { id: `lens-${agentIndex}`, name: `Lens ${agentIndex}`, reasoningPrompt: 'Think it through.' },
    profile: {
      personaId: 'owner', strategyArchetype: 'explorer', riskStyle: 'cautious', pacingStyle: 'steady',
      attentionBias: 'visual', errorResponseStyle: 'retry', cognitiveStyle: 'analytic',
      noveltyBias: 0.5, seed: agentIndex, profileKey: `key-${agentIndex}`,
    },
  };
}

function diversityFor(workflowName: string, count: number): ResolvedDiversity {
  return {
    seed: 'test-seed',
    assignments: {
      [workflowName]: Array.from({ length: count }, (_, i) => assignment(workflowName, i)),
    },
    diagnostics: { uniquenessScore: 1, strategyCount: 1, personaCount: 1 },
  };
}

test('two assignments of one workflow run side by side and write separate artifacts', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [workflow('alpha', { independent: true })], {
    delayMs: 2, concurrency: 2, diversity: diversityFor('alpha', 2),
    planner: new ScriptedPlanner({ alpha: 15 }, done),
  });
  try {
    const results = await run(job);
    assert.equal(results.length, 2);
    assert.ok(overlapping(h.events, 'alpha#0', 'alpha#1'), `both agents ran: ${h.events.join(' ')}`);
    const names = h.sessions.flatMap((s) => s.closedAs);
    assert.deepEqual([...new Set(names)].sort(), ['alpha-a0-1', 'alpha-a1-1'],
      'each assignment names its own evidence, so one cannot overwrite the other');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('a workflow with no assignment keeps the artifact name it has always had', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [workflow('plain')], {
    delayMs: 0, planner: new ScriptedPlanner({}, done),
  });
  try {
    await run(job);
    assert.deepEqual(h.sessions.flatMap((s) => s.closedAs), ['plain-1']);
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

// --- retries and verdicts ---------------------------------------------------

test('a workflow that fails once and passes on retry is flaky, while its concurrent neighbour passes', async () => {
  const h = harness();
  // The first attempt's page does not say the expected words, and its planner
  // gives up. The second attempt's page says them and the planner is done. The
  // neighbour passes on its first attempt the whole time.
  const { job, artifacts } = jobFor(h, [
    // Quoted, so the expectation is matched exactly. A bare word is judged by
    // sense, and a page that says nothing about it is unclear rather than unmet.
    workflow('retried', { independent: true, expect: ['"Welcome"'] }),
    workflow('steady', { independent: true, expect: ['"Welcome"'] }),
  ], {
    delayMs: 3, concurrency: 2,
    text: (agent, nth) => (agent === 'retried' && nth === 1 ? 'Nothing yet.' : 'Welcome aboard.'),
    // The first attempt presses a control before it gives up, so its steps are
    // not the second attempt's and a reproduction shows which one it holds.
    planner: new ScriptedPlanner({ retried: 8, steady: 20 }, (name, call, snapshot) => {
      if (name === 'retried' && call === 1) return { kind: 'click', control: /Start/, why: 'begin' };
      if (name === 'retried' && call === 2) return { kind: 'stuck', why: 'nothing moved the flow on' };
      return { kind: 'done', why: snapshot.title };
    }),
  });
  try {
    const results = await run(job);
    const retried = results.find((r) => r.workflow === 'retried');
    const steady = results.find((r) => r.workflow === 'steady');
    assert.equal(retried?.outcome.verdict, 'flaky', 'a retry that passed is flaky, not a pass');
    assert.equal(steady?.outcome.verdict, 'pass', 'the neighbour is judged on its own attempts');
    assert.ok(overlapping(h.events, 'retried', 'steady'), `they ran at the same time: ${h.events.join(' ')}`);
    // A flaky result says what went wrong on the attempt that failed, and its
    // steps and trace are that attempt's. The retry that passed shows nothing a
    // reader can act on.
    assert.equal(retried?.outcome.cause, 'expectation-not-met', 'the cause is the failing attempt\'s');
    assert.match(retried?.outcome.detail ?? '', /Attempt 1 failed: .*Welcome/,
      'the detail quotes what the failing attempt saw');
    assert.ok(retried?.outcome.reproduction.some((s) => s.includes('Press Start')),
      `the reproduction is the failing attempt's: ${retried?.outcome.reproduction.join(' | ')}`);
    assert.ok(retried?.steps.some((s) => s.startsWith('Press Start')), 'the steps are the failing attempt\'s');
    assert.equal(retried?.evidence.trace, 'retried-1.trace.zip', 'the trace is the failing attempt\'s');
    assert.equal(steady?.evidence.trace, 'steady-1.trace.zip', 'a pass keeps its own trace');
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('the last page chooses the next independent task, without moving a dependent one', async () => {
  for (const path of ['/profile', '/calendar']) {
    const h = harness();
    const { job, artifacts } = jobFor(h, [
      workflow('first'),
      workflow('news', { independent: true, startPath: '/news', changedPage: true }),
      workflow('calendar', { independent: true, startPath: '/calendar' }),
      workflow('profile', { independent: true, startPath: '/profile' }),
      workflow('last'),
    ], { concurrency: 1, planner: new ScriptedPlanner({}, done) });
    const open = job.open!;
    try {
      const results = await run({ ...job, open: async (opts) => {
        const session = await open(opts);
        session.snapshot = async () => ({
          url: 'http://127.0.0.1:1' + path, title: '', fields: [], controls: [],
          submits: [], unnamed: 0, text: '',
        });
        return session;
      } });
      assert.deepEqual(results.find((r) => r.workflow === path.slice(1))?.scheduling, { start: 2, rank: 2 });
      assert.deepEqual(results[1]?.scheduling, { start: 3, rank: 3 });
      const starts = h.events.filter((s) => s.startsWith('start:'));
      assert.deepEqual(starts.slice(0, 3), ['start:first', 'start:' + path.slice(1), 'start:news']);
      assert.equal(starts.at(-1), 'start:last');
      assert.deepEqual(results.map((r) => r.workflow), ['first', 'news', 'calendar', 'profile', 'last']);
    } finally {
      rmSync(artifacts, { recursive: true, force: true });
    }
  }
});

test('a choice task holds the service exclusively even when marked independent', async () => {
  const h = harness();
  const { job, artifacts } = jobFor(h, [
    workflow('first', { independent: true, control: 'Pickup', alternativeControls: ['Delivery'] }),
    workflow('second', { independent: true }),
  ], { concurrency: 2, delayMs: 15, planner: new ScriptedPlanner({}, done) });
  try {
    const { withChoiceService } = await import('../src/choice-service.ts');
    await withChoiceService({ base_url: '', choiceService: 'none' }, () => run(job));
    assert.ok(spanOf(h.events, 'first').end >= 0);
    assert.ok(spanOf(h.events, 'first').end < spanOf(h.events, 'second').start);
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
});
