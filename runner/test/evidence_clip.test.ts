// A secret that straddles the visible clip must not leak its prefix.
//
// keepLine writes the raw line first. Secrets are minted after the line is
// written, so the session cannot scrub it. The scrub runs at finalisation,
// right before clipReported clips the visible cap. If keepLine had cut the
// line first, the secret's prefix would survive the scrub and reach the report.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { MAX_LINE_CHARS, keepLine, clipReported } from '../src/browser.ts';
import { scrubReported } from '../src/observe.ts';
import { finaliseWorkflowResult, type RawWorkflowResult } from '../src/execute.ts';
import type { Workflow } from '../src/workflow.ts';
import { finaliseExploration, type Goal, type RawExploration } from '../src/explore.ts';

test('clipReported leaves text at or under the cap unchanged', () => {
  assert.equal(clipReported('short'), 'short');
  assert.equal(clipReported('x'.repeat(MAX_LINE_CHARS)), 'x'.repeat(MAX_LINE_CHARS));
});

test('clipReported cuts text over the cap and names what was cut', () => {
  const out = clipReported('x'.repeat(MAX_LINE_CHARS + 123));
  assert.equal(out, `${'x'.repeat(MAX_LINE_CHARS)} ... (123 more characters)`);
  assert.equal(out.length, MAX_LINE_CHARS + ' ... (123 more characters)'.length);
});

test('a secret that straddles the visible clip is removed whole', () => {
  // A forty character secret whose last characters sit past the visible cap.
  const secret = 'signin-link-x9k2p7m4n8q3r6t1w5v8z2c4a7b0';
  assert.equal(secret.length, 40, 'the secret is forty characters');
  const line = 'x'.repeat(3990) + secret;
  assert.equal(line.length, 4030);

  // keepLine keeps the whole line: it is under the raw cap, and it keeps no
  // note, because the visible clip happens later at finalisation.
  const list: string[] = [];
  assert.ok(keepLine(list, line));
  assert.equal(list[0], line);

  // The order the code uses: scrub first, then clip the visible cap.
  const scrubbed = scrubReported(list[0]!, [secret]);
  const reported = clipReported(scrubbed);

  assert.ok(!reported.includes(secret), `the secret itself is gone: ${reported}`);
  // Any prefix of six or more characters contains the six character prefix,
  // so ruling that one out rules every longer prefix out too.
  for (let length = 6; length < secret.length; length += 1) {
    assert.ok(
      !reported.includes(secret.slice(0, length)),
      `the ${length} character prefix of the secret is gone: ${reported}`,
    );
  }
  // The scrub shrank the line enough that the clip does not even need to cut
  // it, so the result fits inside the visible cap.
  assert.ok(reported.length <= MAX_LINE_CHARS, `the reported line is ${reported.length} characters`);
});

// The forty character secret used by both finaliser tests below.
const SECRET = 'signin-link-x9k2p7m4n8q3r6t1w5v8z2c4a7b0';
// Over the raw cap, and still over the visible cap after the scrub replaces
// the secret with '[redacted]': 3990 + 10 + 2000 = 6000 characters.
const LINE = 'x'.repeat(3990) + SECRET + 'y'.repeat(2000);

/** assertScrubbedAndClipped checks one evidence line a finaliser reported. */
function assertScrubbedAndClipped(reported: string | undefined, secret: string): void {
  assert.ok(reported !== undefined, 'the evidence line exists');
  const line = reported!;
  assert.ok(!line.includes(secret), `the secret itself is gone: ${line}`);
  // Any prefix of six or more characters contains the six character prefix,
  // so ruling that one out rules every longer prefix out too.
  for (let length = 6; length < secret.length; length += 1) {
    assert.ok(
      !line.includes(secret.slice(0, length)),
      `the ${length} character prefix of the secret is gone: ${line}`,
    );
  }
  const note = ' ... (';
  const at = line.indexOf(note);
  assert.ok(at !== -1, `the line names what was cut: ${line}`);
  assert.ok(line.endsWith(' more characters)'), `the line ends with the clip note: ${line}`);
  assert.equal(
    line.slice(0, at).length,
    MAX_LINE_CHARS,
    `the visible part is ${line.slice(0, at).length} characters`,
  );
}

test('finaliseWorkflowResult scrubs then clips console and failed', () => {
  assert.equal(SECRET.length, 40, 'the secret is forty characters');
  assert.equal(LINE.length, 6030, 'the line is over the raw cap');
  const workflow: Workflow = { name: 'checkout', description: '', expect: [] };
  const raw: RawWorkflowResult = {
    workflow,
    outcome: {
      verdict: 'pass',
      cause: 'succeeded',
      detail: '',
      attempts: [],
      reproduction: [],
    },
    steps: [],
    evidence: { console: [LINE], failed: [LINE] },
    durationMs: 5,
    startedAt: '2026-12-12T00:00:00.000Z',
    finishedAt: '2026-12-12T00:00:01.000Z',
    observed: {},
  };
  const out = finaliseWorkflowResult(raw, [SECRET]);
  assertScrubbedAndClipped(out.evidence.console[0]!, SECRET);
  assertScrubbedAndClipped(out.evidence.failed[0]!, SECRET);
});

test('finaliseExploration scrubs then clips console and failed', () => {
  assert.equal(SECRET.length, 40, 'the secret is forty characters');
  const goal: Goal = { name: 'reset password', goal: 'reset the password', seed: 'seed-1' };
  const raw: RawExploration = {
    goal,
    persona: 'member',
    viewport: { name: 'desktop', width: 1280, height: 800, mobile: false },
    outcome: {
      verdict: 'pass',
      cause: 'succeeded',
      detail: '',
      attempts: [],
      reproduction: [],
    },
    reached: true,
    signIns: [],
    pursuitSteps: [],
    journey: [],
    findings: [],
    visited: [],
    missing: [],
    evidence: { console: [LINE], failed: [LINE], dom: [], responses: [] },
    requests: [],
    durationMs: 5,
  };
  const out = finaliseExploration(raw, [SECRET]);
  assertScrubbedAndClipped(out.evidence.console[0]!, SECRET);
  assertScrubbedAndClipped(out.evidence.failed[0]!, SECRET);
});
