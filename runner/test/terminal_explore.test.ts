import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { execPath } from 'node:process';
import { pendingExit, runTerminal, type TerminalWorkflow } from '../src/drivers/terminal.ts';
import { nullSink } from '../src/live.ts';

function optIn(t: TestContext, value?: string) {
  const previous = process.env.AF_TRY_PROGRAMS;
  function set(next?: string) {
    if (next === undefined) delete process.env.AF_TRY_PROGRAMS;
    else process.env.AF_TRY_PROGRAMS = next;
  }
  set(value);
  t.after(() => set(previous));
}

const pipe = {
  name: 'pipe', command: execPath, expect: ['ready'],
  args: ['-e', 'console.log("ready private-output"); console.error("private-error"); process.exitCode = 2;'],
};

async function local(workflow: TerminalWorkflow) {
  const events: unknown[] = [];
  const [result] = await runTerminal({
    workflows: [workflow],
    live: {
      ...nullSink(),
      agent: (...args) => events.push(args),
      step: (...args) => events.push(args),
    },
  });
  assert.ok(result);
  assert.deepEqual(result.steps, []);
  assert.deepEqual(result.outcome.reproduction, []);
  assert.doesNotMatch(JSON.stringify([events, result]), /private-/);
  return result.outcome;
}

for (const value of [undefined, '0', 'true']) {
  test(`terminal exploration stays off with AF_TRY_PROGRAMS=${value}`, async (t) => {
    optIn(t, value);
    const [result] = await runTerminal({ workflows: [pipe] });
    assert.equal(result!.outcome.verdict, 'pass');
    assert.ok(result!.steps.includes('ready private-output'));
  });
}

test('a failed exit after expected output is caught locally', async (t) => {
  optIn(t, '1');
  const result = await local({ ...pipe, input: ['private-input'] });
  assert.equal(result.cause, 'application-error');
  assert.match(result.detail, /did not exit successfully/);
});

test('forbidden output is judged but not quoted in reports or live steps', async (t) => {
  optIn(t, '1');
  const result = await local({ ...pipe, never: ['private-output'] });
  assert.equal(result.cause, 'expectation-not-met');
});

for (const code of [0, 1]) {
  test(`exploration resizes an open screen and observes exit ${code}`, { skip: process.platform === 'win32' }, async (t) => {
    optIn(t, '1');
    const result = await local({
      name: 'screen', command: execPath, screen: { cols: 90, rows: 24 }, expect: ['ready'],
      args: ['-e', `
        process.stdout.on('resize', () => {
          if (process.stdout.columns === 40) {
            console.log('private-resize');
            process.exit(${code});
          }
        });
        console.log('ready private-screen');
        setInterval(() => {}, 1000);
      `],
    });
    assert.equal(result.verdict, code === 0 ? 'pass' : 'fail', result.detail);
    assert.match(result.detail, /resiz/);
  });
}

test('a Windows resize crash counts while the console is still flushing', () => {
  assert.deepEqual(pendingExit({ _agent: { _exitCode: 2 } }), { code: 2, signal: undefined });
  assert.equal(pendingExit({ _agent: { _exitCode: 0 } })?.code, 0);
  assert.equal(pendingExit({ _agent: {} }), undefined);
  assert.equal(pendingExit({}), undefined);
});
