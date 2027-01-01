// A program that ends before it has read its input is judged, and so is the next one.
//
// Writing to it failed with an error nobody listened for, which ended the runner in
// the middle of the run, and every result was lost.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { DecisionPath } from '../src/decisions.ts';
import { runTerminal, type TerminalWorkflow } from '../src/drivers/terminal.ts';

const program = (name: string, script: string, input: readonly string[] = []): TerminalWorkflow =>
  ({ name, command: process.execPath, args: ['-e', script], input, expect: ['"imported"'] });

test('a program that crashes before it has read its input fails, and the run goes on', async () => {
  // More than a pipe holds, so that some of it is still being written.
  const rows = Array.from({ length: 20_000 }, (_, i) => `row ${i} of the import`);
  const results = await runTerminal({
    workflows: [program('crashes', 'process.exit(3)', rows), program('works', 'console.log("imported")')],
  });
  assert.deepEqual(results.map((r) => [r.workflow, r.outcome.verdict]), [['crashes', 'fail'], ['works', 'pass']]);
  assert.match(results[0]!.outcome.detail, /exited 3/);
});

test('changed terminal declaration returns a blocked result before launch', async () => {
  const path = new DecisionPath(['platform goal ' + '0'.repeat(64)]);
  const [result] = await runTerminal({ path, workflows: [program('changed', 'process.exit(3)')] });
  assert.equal(result!.outcome.verdict, 'blocked');
  assert.deepEqual(result!.steps, []);
  assert.equal(path.events.length, 1);
  assert.ok(path.different);
});
