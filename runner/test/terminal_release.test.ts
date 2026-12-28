import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';

import { release } from '../src/drivers/terminal.ts';

// Letting go of a finished program ended two test files on Windows on 2026-12-27: its pid
// already belonged to somebody else, and node-pty ends everything in the console of that pid.

/** somebody is a process that has nothing to do with the program. */
async function somebody(t: TestContext) {
  const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
  t.after(() => { child.kill('SIGKILL'); });
  await new Promise((up) => { child.once('spawn', up); });
  return { pid: child.pid!, gone: new Promise<true>((yes) => { child.once('exit', () => yes(true)); }) };
}

const within = (gone: Promise<true>, ms: number) =>
  Promise.race([gone, new Promise<false>((no) => { setTimeout(() => no(false), ms); })]);

/** terminal does with the pid what node-pty's kill does with it. */
function terminal(pid: number, exitCode?: number) {
  const agent = { _innerPid: pid, _exitCode: exitCode };
  const child = {
    closed: 0,
    _agent: agent,
    kill() {
      child.closed += 1;
      if (agent._innerPid > 0) process.kill(agent._innerPid);
    },
  };
  return child;
}

test('letting go of a finished program ends nobody who has its pid now', async (t) => {
  const other = await somebody(t);
  const child = terminal(other.pid, 0);
  await release(child, true, 'win32');
  assert.equal(child.closed, 1, 'the console was not closed');
  assert.equal(await within(other.gone, 500), false, 'another process was ended');
});

test('an exit that was not told yet counts as one', async (t) => {
  const other = await somebody(t);
  const child = terminal(other.pid);
  setImmediate(() => { child._agent._exitCode = 0; });
  await release(child, false, 'win32');
  assert.equal(await within(other.gone, 500), false, 'another process was ended');
});

test('a program that still runs is ended by its own pid, before the console closes', async (t) => {
  const program = await somebody(t);
  const child = terminal(program.pid);
  let left: number | undefined;
  child.kill = () => { left = child._agent._innerPid; };
  await release(child, false, 'win32');
  assert.equal(await within(program.gone, 3_000), true, 'the program runs on');
  assert.equal(left, 0, 'node-pty was still given the pid');
});

test('on Windows itself a finished program takes nobody with it', { skip: process.platform !== 'win32' }, async (t) => {
  const { spawn: open } = await import('@lydell/node-pty');
  const child = open(process.execPath, ['-e', 'console.log("done")'], { cols: 80, rows: 24 });
  child.onData(() => {});
  await new Promise<void>((over) => { child.onExit(() => over()); });
  const other = await somebody(t);
  (child as unknown as { _agent: { _innerPid: number } })._agent._innerPid = other.pid;
  await release(child, true);
  assert.equal(await within(other.gone, 3_000), false, 'another process was ended');
});
