// Which environment the runner asks the engine about.
//
// The security check brings a baseline up beside the environment under test
// and drives it with this runner, from the candidate's directory and under a
// branch name of its own. The runner used to send the engine no branch at all.
// The engine then read the branch that was checked out, so a sign in on the
// baseline's page waited for its link in the candidate's inbox, thirty seconds
// at a time, and never got it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { engineArguments, engineInbox, type EngineExec } from '../src/inbox.ts';
import { parseJobDocument } from '../src/jobdoc.ts';

interface Call {
  readonly file: string;
  readonly args: readonly string[];
  readonly cwd: string;
}

/** An engine that writes down what it was asked and answers with `stdout`. */
function recordingEngine(stdout: string): { exec: EngineExec; calls: Call[] } {
  const calls: Call[] = [];
  const exec: EngineExec = async (file, args, options) => {
    calls.push({ file, args: [...args], cwd: options.cwd });
    return { stdout };
  };
  return { exec, calls };
}

const baseline = 'feature/checkout (side-effect baseline)';

test('every engine command names the environment the job drives', async () => {
  const doc = parseJobDocument(JSON.stringify({
    base_url: 'http://127.0.0.1:46003',
    artifacts: '/work/.antifailure/artifacts/app-feature-checkout-f5de9c',
    af: '/usr/local/bin/af',
    work_dir: '/work',
    branch: baseline,
  }));

  const listing = recordingEngine('[]');
  await engineInbox(doc.af!, doc, listing.exec).list(200);
  assert.deepEqual(listing.calls, [{
    file: '/usr/local/bin/af',
    args: ['inbox', 'list', '--limit', '200', '--reveal', '-o', 'json', `--branch=${baseline}`],
    cwd: '/work',
  }]);

  const waiting = recordingEngine(JSON.stringify({ seq: 67, at: '', provider: 'resend', kind: 'email' }));
  const issued = await engineInbox(doc.af!, doc, waiting.exec).issue('viewer@example.test', 65, 30_000);
  assert.equal(issued.seq, 67);
  assert.equal(waiting.calls.length, 1);
  assert.equal(waiting.calls[0]!.args.at(-1), `--branch=${baseline}`,
    'the wait for a sign in link looks in the inbox of the environment that sent it');
  assert.deepEqual(waiting.calls[0]!.args.slice(0, 2), ['inbox', 'wait']);

  const session = recordingEngine(JSON.stringify({
    storage: 'cookie', items: [{ kind: 'cookie', name: 'session', value: 'x' }],
  }));
  await engineInbox(doc.af!, doc, session.exec).session('owner');
  assert.deepEqual(session.calls[0]!.args,
    ['personas', 'session', 'owner', '-o', 'json', `--branch=${baseline}`],
    'a session is asked of the environment it will be used on');
});

test('a job from an engine that sends no branch is asked about as before', async () => {
  const doc = parseJobDocument(JSON.stringify({
    base_url: 'http://127.0.0.1:1', artifacts: '/tmp/x', af: '/usr/local/bin/af', work_dir: '/work',
  }));
  assert.equal(doc.branch, undefined);

  const engine = recordingEngine('[]');
  await engineInbox(doc.af!, doc, engine.exec).list(5);
  assert.deepEqual(engine.calls[0]!.args, ['inbox', 'list', '--limit', '5', '--reveal', '-o', 'json'],
    'no flag is invented: an older engine reads the checked out branch, which is all it ever did');
});

test('the branch is one argument, so a name the shell or a flag parser could split is still a name', () => {
  assert.deepEqual(
    engineArguments(['inbox', 'list'], '-x (load baseline)'),
    ['inbox', 'list', '--branch=-x (load baseline)'],
  );
  assert.deepEqual(engineArguments(['inbox', 'list'], undefined), ['inbox', 'list']);
  assert.deepEqual(engineArguments(['inbox', 'list'], ''), ['inbox', 'list'],
    'an empty name is no name');
});

// The call in main.ts is asserted on its source, because the path it sits on
// starts a browser and no unit test reaches it. Everything above passes with
// the inbox built the old way there, and the old way is the defect.
test('main.ts builds the inbox that names the job\'s branch', () => {
  const src = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  assert.ok(src.includes('engineInbox(doc.af, doc,'),
    'main.ts no longer hands the job to engineInbox, so no engine command names its branch');
  assert.ok(!src.includes('new CommandInbox('),
    'main.ts builds an inbox of its own, which sends the engine no branch');
});
