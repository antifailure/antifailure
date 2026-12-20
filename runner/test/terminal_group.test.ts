// A command line program that starts something in the background and exits
// is judged when it exits, and nothing it started outlives the run.
//
// The driver took its verdict when the program's output closed, which waits
// for every process holding that output. A background child holds it, so a
// program that exited at once having printed exactly what was expected was
// reported, after its whole budget, as a program still running. The kill at
// the budget then reached only the program, already gone, and the background
// child ran on after the runner exited.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { execPath } from 'node:process';
import { mkdtempSync, readFileSync, rmSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { runTerminal, ORPHAN_OUTPUT_MS } from '../src/drivers/terminal.ts';

const posix = process.platform !== 'win32';

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

/** A scratch directory for the pid file, and a cleanup that stops anything a
 *  failing assertion left behind, so a red test does not leak a process. */
function scratch(t: TestContext): { pidfile: string; pid: () => number } {
  const dir = mkdtempSync(join(tmpdir(), 'af-term-group-'));
  const pidfile = join(dir, 'pid');
  const pid = () => Number(readFileSync(pidfile, 'utf8').trim());
  t.after(() => {
    if (existsSync(pidfile)) {
      try { process.kill(pid(), 'SIGKILL'); } catch { /* already gone */ }
    }
    rmSync(dir, { recursive: true, force: true });
  });
  return { pidfile, pid };
}

async function gone(pid: number, withinMs = 2_000): Promise<boolean> {
  const deadline = Date.now() + withinMs;
  while (alive(pid) && Date.now() < deadline) await new Promise((r) => setTimeout(r, 25));
  return !alive(pid);
}

test('a program that leaves a background child is judged when it exits', { skip: !posix }, async (t) => {
  const { pidfile, pid } = scratch(t);
  const started = Date.now();
  const results = await runTerminal({
    workflows: [{
      name: 'starts-a-server',
      command: 'sh',
      args: ['-c', `echo "Server started"; sleep 37 & echo $! > '${pidfile}'; exit 0`],
      expect: ['Server started'],
      maxMs: 20_000,
    }],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
  assert.ok(Date.now() - started < 10_000, `it waited ${Date.now() - started} ms for a program that exited at once`);
  assert.ok(await gone(pid()), 'the background child outlived the run');
});

test('a program that exits nonzero leaving a child still fails, and promptly', { skip: !posix }, async (t) => {
  const { pidfile, pid } = scratch(t);
  const started = Date.now();
  const results = await runTerminal({
    workflows: [{
      name: 'fails-and-leaves',
      command: 'sh',
      args: ['-c', `sleep 37 & echo $! > '${pidfile}'; echo "could not bind"; exit 3`],
      expect: ['Server started'],
      maxMs: 20_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.match(results[0]!.outcome.detail, /exited 3/);
  assert.ok(Date.now() - started < 10_000);
  assert.ok(await gone(pid()));
});

test('a program stopped at its budget takes what it started with it', { skip: !posix }, async (t) => {
  // A wrapper such as npm run or sh -c killed at its budget used to take only
  // itself, and its children ran on.
  const { pidfile, pid } = scratch(t);
  const results = await runTerminal({
    workflows: [{
      name: 'never-finishes',
      command: 'sh',
      args: ['-c', `sleep 37 & echo $! > '${pidfile}'; echo "waiting"; sleep 30`],
      expect: ['Done'],
      maxMs: 1_500,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'blocked', results[0]!.outcome.detail);
  assert.match(results[0]!.outcome.detail, /still running after its budget/);
  assert.ok(await gone(pid()), 'the child of a program stopped at its budget outlived the run');
});

test('a child that left the group cannot hold the verdict past a short grace', { skip: !posix }, async (t) => {
  // A child that made itself a group of its own is out of reach of the
  // group stop, and still holds the output. The driver stops waiting for it.
  const { pidfile } = scratch(t);
  const escapee = `require("fs").writeFileSync(${JSON.stringify(pidfile)}, String(process.pid)); setTimeout(() => {}, 37000)`;
  const program = `require("child_process").spawn(process.execPath, ["-e", ${JSON.stringify(escapee)}], ` +
    `{ detached: true, stdio: "inherit" }).unref(); console.log("Server started")`;
  const started = Date.now();
  const results = await runTerminal({
    workflows: [{ name: 'escapes', command: execPath, args: ['-e', program], expect: ['Server started'], maxMs: 20_000 }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  assert.ok(Date.now() - started < ORPHAN_OUTPUT_MS + 5_000, `it waited ${Date.now() - started} ms`);
});

test('everything the program printed before it exited is still judged', { skip: !posix }, async (t) => {
  // Stopping the group on exit must not cut off the program's own output:
  // what it wrote is already in the pipe and is read to the end.
  const { pidfile } = scratch(t);
  const results = await runTerminal({
    workflows: [{
      name: 'prints-then-leaves',
      command: 'sh',
      args: ['-c', `sleep 37 & echo $! > '${pidfile}'; i=0; while [ $i -lt 3000 ]; do echo "row $i"; i=$((i+1)); done; echo "Import complete"`],
      expect: ['"Import complete"'],
      maxMs: 20_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
});

test('a program stopped for flooding its output takes its background child with it', { skip: !posix }, async (t) => {
  // The output cap stops a program the way its time budget does. It used to
  // stop only the program, so a wrapper that started something in the
  // background and then printed without end left that child running after
  // the run had moved on.
  const { pidfile, pid } = scratch(t);
  const results = await runTerminal({
    workflows: [{
      name: 'floods-and-leaves',
      command: 'sh',
      args: ['-c', `sleep 37 & echo $! > '${pidfile}'; while :; do echo "flood flood flood flood flood flood"; done`],
      expect: ['Done'],
      maxMs: 60_000,
    }],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'blocked', result.outcome.detail);
  assert.ok(await gone(pid()), 'the background child outlived a program stopped for its output');
});
