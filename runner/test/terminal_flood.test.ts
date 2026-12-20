// A line oriented program that prints in a loop must cost the run one blocked
// workflow, not the runner. The driver held every character the program
// printed and kept every line as a step, and a program that never stops
// printing reached V8's largest string within seconds: the append threw
// inside a stream handler, nothing could catch it, and the runner exited
// with no result for this workflow or any other in the run.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execPath } from 'node:process';
import { runTerminal, MAX_OUTPUT_CHARS, MAX_OUTPUT_STEPS } from '../src/drivers/terminal.ts';

// Prints the same line as fast as the pipe takes it, forever, the way `yes`
// does. It waits for the pipe to drain rather than looping on write, because
// a write to a pipe is asynchronous on macOS and a loop that never yields
// fills the program's own memory first.
const FLOOD = 'const line = "progress line\\n".repeat(4096); ' +
  'const flood = () => { while (process.stdout.write(line)); process.stdout.once("drain", flood); }; flood();';

test('a program that prints forever is stopped and blocked, and the runner goes on', async () => {
  const started = Date.now();
  const results = await runTerminal({
    workflows: [
      { name: 'flood', command: execPath, args: ['-e', FLOOD], expect: ['Done'], maxMs: 60_000 },
      // The workflow after it still runs, which is the run the crash lost.
      { name: 'after', command: execPath, args: ['-e', 'console.log("Welcome aboard")'], expect: ['Welcome aboard'] },
    ],
  });
  const [flood, after] = results;
  assert.equal(flood!.outcome.verdict, 'blocked', flood!.outcome.detail);
  assert.match(flood!.outcome.detail, new RegExp(`more than ${MAX_OUTPUT_CHARS} characters of output`));
  assert.ok(Date.now() - started < 60_000, 'it was stopped by its output, not by its time budget');
  assert.equal(after!.outcome.verdict, 'pass', after!.outcome.detail);

  // The steps are bounded too: the spawn line, the first lines, and one line
  // saying how many more there were.
  const outputSteps = flood!.steps.filter((s) => s === 'progress line');
  assert.equal(outputSteps.length, MAX_OUTPUT_STEPS);
  assert.match(flood!.steps.at(-1)!, new RegExp(`^\\d+ more output lines past the first ${MAX_OUTPUT_STEPS} were not kept as steps\\.$`));
});

test('a forbidden line printed before the flood still fails the workflow', async () => {
  // Stopping a program for its volume must not hide what it already showed.
  const results = await runTerminal({
    workflows: [{
      name: 'fatal-then-flood',
      command: execPath,
      args: ['-e', `console.log("FATAL: ledger corrupt"); ${FLOOD}`],
      expect: ['Done'],
      never: ['FATAL: ledger corrupt'],
      maxMs: 60_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.match(results[0]!.outcome.detail, /FATAL: ledger corrupt/);
});

test('a program that prints many lines and finishes is judged on all of them', async () => {
  // Past the step bound, lines are still judged: the expectation is on the
  // last line, far beyond the lines kept as steps.
  const lines = MAX_OUTPUT_STEPS + 500;
  const results = await runTerminal({
    workflows: [{
      name: 'long-but-finite',
      command: execPath,
      args: ['-e', `for (let i = 0; i < ${lines}; i++) console.log("row " + i); console.log("Import complete")`],
      expect: ['"Import complete"'],
    }],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
  assert.equal(result.steps.filter((s) => s.startsWith('row ')).length, MAX_OUTPUT_STEPS);
  assert.equal(result.steps.at(-1), `501 more output lines past the first ${MAX_OUTPUT_STEPS} were not kept as steps.`);
});

test('a program under both bounds keeps every line, with no note', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'short',
      command: execPath,
      args: ['-e', 'for (let i = 0; i < 3; i++) console.log("row " + i); console.log("Import complete")'],
      expect: ['Import complete'],
    }],
  });
  const steps = results[0]!.steps;
  assert.equal(steps.filter((s) => s.startsWith('row ')).length, 3);
  assert.ok(!steps.some((s) => /were not kept as steps/.test(s)));
});
