// Every free-text leaf of a fully populated result goes through the finalising
// step, and the sentinel never reaches a reported field that is not on the allow
// list below. The sample is built from the result types, every optional field
// present and every array holding one element, so a field the finalising step
// forgets to scrub is a field this test has a value for.
//
// Two guards keep the sample complete. The Record over keyof makes a key added
// to a type a compile error until the sample names it. The runtime key set
// check catches a key the finalising step drops or invents.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { finaliseWorkflowResult, type RawWorkflowResult, type WorkflowResult } from '../src/execute.ts';
import {
  finaliseExploration,
  type Exploration,
  type Move,
  type RawExploration,
} from '../src/explore.ts';
import type { Workflow } from '../src/workflow.ts';
import { classify } from '../src/verdict.ts';

// The sentinel stands for a value the sign in held. It is one of the run's
// secrets, so the scrub must remove it wherever it appears.
const SENTINEL = 'sentinelLEAK7f3a';
const ADDRESS = `https://app.example.test/reset/${SENTINEL}/token?code=${SENTINEL}`;
// Every free-text leaf is filled with this: the sentinel inside an address and
// inside a sentence.
const TEXT = `The page showed ${SENTINEL} to the visitor, then went to ${ADDRESS}.`;
const SECRETS = [SENTINEL];

// Reported paths that may carry the sentinel. [] stands for any array index.
// A path not on this list that carries the sentinel fails the test.
const ALLOWED: Readonly<Record<string, string>> = {
  'workflow': 'the manifest name of the workflow, declared by the manifest and never page text',
  'startedAt': 'a timestamp the runner formats itself',
  'finishedAt': 'a timestamp the runner formats itself',
  'outcome.verdict': 'a verdict enum, one of a closed set',
  'outcome.cause': 'a cause enum, one of a closed set',
  'outcome.attempts[].cause': 'a cause enum, one of a closed set',
  'evidence.video': 'an artifact file path the runner names from the workflow and attempt',
  'evidence.trace': 'an artifact file path the runner names from the workflow and attempt',
  'evidence.screenshot': 'an artifact file path the runner names from the workflow and attempt',
  'requests[].method': 'an HTTP method token, one of a closed set',
  'name': 'the goal name from the manifest, never page text',
  'startPath': 'the start path from the manifest, never page text',
  'goal': 'the goal sentence from the manifest, declared before the run, never page text',
  'seed': 'the seed from the manifest or the call, declared before the run, never page text',
  'focus': 'the focus sentence the call steered with, declared before the run, never page text',
  'findings[].kind': 'a finding kind enum, one of a closed set',
  'findings[].confidence': 'a confidence enum, high or medium',
  'evidence.dom[]': 'raw rendered page text kept for the engine canary scan, passed through on purpose',
  'evidence.responses[]': 'raw response bodies kept for the engine canary scan, passed through on purpose',
};

function leaves(value: unknown, path: string, out: Array<[string, string]>): void {
  if (typeof value === 'string') {
    out.push([path, value]);
  } else if (Array.isArray(value)) {
    value.forEach((v) => leaves(v, `${path}[]`, out));
  } else if (value !== null && typeof value === 'object') {
    for (const [k, v] of Object.entries(value)) {
      leaves(v, path === '' ? k : `${path}.${k}`, out);
    }
  }
}

function assertSentinelOnlyWhereAllowed(report: unknown): void {
  const out: Array<[string, string]> = [];
  leaves(report, '', out);
  assert.ok(out.length > 0, 'the report has string leaves to check');
  for (const [path, value] of out) {
    if (!value.includes(SENTINEL)) continue;
    assert.ok(
      path in ALLOWED,
      `sentinel reached reported field ${path}, which is not on the allow list`,
    );
  }
}

// The runtime half of the completeness check: every key of the type must be
// present in the output, and nothing else.
function assertKeySet(actual: object, expected: readonly string[], label: string): void {
  assert.deepEqual(Object.keys(actual).sort(), [...expected].sort(), `${label} key set`);
}

const WORKFLOW_KEYS: Record<keyof WorkflowResult, true> = {
  scheduling: true,
  controlLeaves: true,
  controlVerdicts: true,
  alternatives: true,
  workflow: true,
  personality: true,
  outcome: true,
  steps: true,
  evidence: true,
  durationMs: true,
  startedAt: true,
  finishedAt: true,
  usage: true,
  visited: true,
  requests: true,
  refused: true,
  serverErrors: true,
};

const EXPLORATION_KEYS: Record<Exclude<keyof Exploration, 'observations'>, true> = {
  name: true,
  goal: true,
  seed: true,
  persona: true,
  startPath: true,
  viewport: true,
  focus: true,
  outcome: true,
  reached: true,
  steps: true,
  journey: true,
  findings: true,
  visited: true,
  missing: true,
  evidence: true,
  requests: true,
  durationMs: true,
};

// Every kind of journey move. The Record over the kind union makes a new move
// kind a compile error until the sample names it, and the runtime check below
// catches a sample that drops one.
const MOVE_KINDS: Record<Move['kind'], true> = {
  goto: true,
  fill: true,
  click: true,
};

// The journey the sample carries: one move of each kind. Every string property
// other than the discriminant holds TEXT, so each one must come back scrubbed
// and every one is a leaf the sentinel check looks at.
const JOURNEY: readonly Move[] = [
  { kind: 'goto', url: TEXT },
  { kind: 'fill', field: TEXT, value: TEXT },
  { kind: 'click', control: TEXT },
];

function assertJourneyIsFullySampled(journey: readonly Move[]): void {
  const kinds = new Set(journey.map((m) => m.kind));
  assert.deepEqual(
    [...kinds].sort(),
    Object.keys(MOVE_KINDS).sort(),
    'the journey sample names every move kind',
  );
  for (const move of journey) {
    for (const [key, value] of Object.entries(move)) {
      if (key === 'kind') continue;
      assert.equal(typeof value, 'string', `${move.kind}.${key} is a string leaf`);
      assert.equal(value, TEXT, `${move.kind}.${key} carries the sample text`);
    }
  }
}

// observations is attached after finalising, by the authorization reading in
// access.ts, so the finalising step never sees it and is not asked to.

test('a fully populated workflow result keeps the sentinel out of every reported field but the allow list', () => {
  const workflow: Workflow = {
    name: 'checkout',
    description: TEXT,
    expect: [TEXT],
  } as Workflow;
  const raw: RawWorkflowResult = {
    workflow,
    scheduling: { start: 2, rank: 0 },
    controlLeaves: [{ labels: [TEXT], status: 'pass' }],
    controlVerdicts: ['pass', 'fail'],
    alternatives: [TEXT],
    personality: 'careful',
    outcome: {
      verdict: 'fail',
      cause: 'expectation-not-met',
      detail: TEXT,
      attempts: [{ cause: 'expectation-not-met', detail: TEXT, durationMs: 5 }],
      reproduction: [TEXT],
    },
    steps: [TEXT],
    evidence: {
      video: 'artifacts/checkout-1.webm',
      stepsAt: [1.5], failedAt: 1.5,
      trace: 'artifacts/checkout-1.zip',
      screenshot: 'artifacts/checkout-1.png',
      console: [TEXT],
      failed: [TEXT],
    },
    durationMs: 5,
    startedAt: '2026-12-12T00:00:00.000Z',
    finishedAt: '2026-12-12T00:00:01.000Z',
    usage: { inputTokens: 1, outputTokens: 1, calls: 1, unreportedCalls: 0, source: 'provider' },
    observed: {
      visited: [ADDRESS],
      requests: [{ method: 'POST', path: ADDRESS }],
    },
    refused: [{ host: 'login.example.test', port: 443, kind: 'document', needed: 'yes' }],
    serverErrors: [{ page: '/reports', status: 500 }],
  };
  const out = finaliseWorkflowResult(raw, SECRETS);
  assertKeySet(out, Object.keys(WORKFLOW_KEYS), 'WorkflowResult');
  assertKeySet(out.outcome, ['verdict', 'cause', 'detail', 'attempts', 'reproduction'], 'Outcome');
  assertKeySet(out.evidence, ['video', 'trace', 'screenshot', 'stepsAt', 'failedAt', 'console', 'failed'], 'evidence');
  assertSentinelOnlyWhereAllowed(out);
});

test('a flaky result quotes its failing attempt with the sentinel scrubbed', () => {
  // The flaky detail carries the failing attempt's page text, so it is the same
  // free text a failure reports and goes through the same scrub.
  const raw: RawWorkflowResult = {
    workflow: { name: 'checkout', description: 'Check out.', expect: ['Paid.'] } as Workflow,
    outcome: classify([
      { cause: 'expectation-not-met', detail: TEXT, durationMs: 5 },
      { cause: 'succeeded', detail: 'Paid.', durationMs: 5 },
    ]),
    steps: [TEXT],
    evidence: { console: [], failed: [] },
    durationMs: 10,
    startedAt: '2026-12-12T00:00:00.000Z',
    finishedAt: '2026-12-12T00:00:01.000Z',
    observed: {},
  };
  const out = finaliseWorkflowResult(raw, SECRETS);
  assert.equal(out.outcome.verdict, 'flaky');
  assert.match(out.outcome.detail, /Attempt 1 failed: The page showed /);
  assertSentinelOnlyWhereAllowed(out);
});

test('a fully populated exploration keeps the sentinel out of every reported field but the allow list', () => {
  const goal = {
    name: 'reset password',
    goal: TEXT,
    seed: TEXT,
    startPath: '/account',
    focus: TEXT,
    persona: 'member',
  };
  const raw: RawExploration = {
    goal,
    persona: 'member',
    viewport: { name: 'desktop', width: 1280, height: 800, mobile: false },
    outcome: {
      verdict: 'fail',
      cause: 'expectation-not-met',
      detail: TEXT,
      attempts: [{ cause: 'expectation-not-met', detail: TEXT, durationMs: 5 }],
      reproduction: [],
    },
    reached: true,
    signIns: [TEXT],
    pursuitSteps: [TEXT],
    journey: JOURNEY,
    findings: [{
      kind: 'no_effect',
      url: ADDRESS,
      control: TEXT,
      step: 0,
      confidence: 'high',
      detail: TEXT,
      fix: TEXT,
      measuredMs: 0,
    }],
    visited: [ADDRESS],
    missing: [TEXT],
    evidence: {
      video: 'artifacts/reset-1.webm',
      trace: 'artifacts/reset-1.zip',
      screenshot: 'artifacts/reset-1.png',
      console: [TEXT],
      failed: [TEXT],
      dom: [TEXT],
      responses: [TEXT],
    },
    requests: [{ method: 'POST', path: ADDRESS }],
    durationMs: 5,
  };
  const out = finaliseExploration(raw, SECRETS);
  assertKeySet(out, Object.keys(EXPLORATION_KEYS), 'Exploration');
  assertKeySet(out.viewport, ['name', 'width', 'height', 'mobile'], 'Viewport');
  assertJourneyIsFullySampled(raw.journey);
  assertSentinelOnlyWhereAllowed(out);
});

test('a string field the finalising step does not scrub fails the check', () => {
  // A scrubbed field passes the check, so a field that should be scrubbed and is
  // not must be seen by it. This is the falsification arm: a leaf carrying the
  // sentinel under a path nobody allowed.
  const leak = { workflow: 'checkout', steps: [`still ${SENTINEL} here`] };
  assert.throws(() => assertSentinelOnlyWhereAllowed(leak), /steps\[\]/);
});
