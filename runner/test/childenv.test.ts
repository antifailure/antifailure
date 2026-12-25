// The allowlist a program under test is started with. Behavior first: what a
// parent environment full of credentials turns into, then the end to end run
// through the real terminal driver, on the pipe path and on the pseudo terminal
// path, to show that a program started by the runner cannot read a credential
// the runner holds.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execPath } from 'node:process';
import { childEnvironment, guiNames } from '../src/drivers/childenv.ts';
import { runTerminal } from '../src/drivers/terminal.ts';

const FAKE_DB = 'postgres://u:p@h/db';
const FAKE_TOKEN = 'gh' + 'p_FAKE0123456789012345678901234567890123';

/** A parent holding every kind of name the policy must refuse, next to the three
 *  it must keep. */
const parent: Record<string, string> = {
  PATH: '/usr/bin:/bin',
  HOME: '/home/runner',
  LANG: 'en_US.UTF-8',
  DATABASE_URL: FAKE_DB,
  GITHUB_TOKEN: FAKE_TOKEN,
  ANTHROPIC_API_KEY: 'sk-ant-FAKE',
  AWS_SECRET_ACCESS_KEY: 'aws-FAKE',
  PGURL_ADMIN_URL: 'postgres://admin@h/db',
  OTEL_EXPORTER_OTLP_HEADERS: 'authorization=FAKE',
  STRIPE_SECRET_KEY: ['sk', 'test', 'FAKE'].join('_'),
  npm_config__authToken: 'npm-FAKE',
  NODE_AUTH_TOKEN: 'node-FAKE',
  AF_ANYTHING: 'engine-FAKE',
  MY_APP_DB_URL: 'postgres://app@h/db',
  API_URL: 'https://api.example.test',
};

test('the child gets only PATH, HOME and LANG from a parent full of credentials', () => {
  const env = childEnvironment(parent, undefined);
  assert.deepEqual(Object.keys(env).sort(), ['HOME', 'LANG', 'PATH']);
  assert.equal(env.PATH, '/usr/bin:/bin');
  assert.equal(env.HOME, '/home/runner');
  assert.equal(env.LANG, 'en_US.UTF-8');
});

test('no credential value from the parent reaches the child', () => {
  const env = childEnvironment(parent, undefined);
  const values = Object.values(env).join('\n');
  for (const secret of [FAKE_DB, FAKE_TOKEN, 'sk-ant-FAKE', 'aws-FAKE', 'engine-FAKE']) {
    assert.ok(!values.includes(secret), `a credential value leaked: ${secret}`);
  }
});

test('injected values are present and win over the parent', () => {
  const env = childEnvironment(
    { ...parent, NODE_ENV: 'development' },
    { AF_BASE_URL: 'http://127.0.0.1:45999', NODE_ENV: 'test' },
  );
  assert.equal(env.AF_BASE_URL, 'http://127.0.0.1:45999');
  assert.equal(env.NODE_ENV, 'test');
  assert.equal(env.PATH, '/usr/bin:/bin');
});

test('NODE_ENV and LC_ALL pass from the parent', () => {
  const env = childEnvironment({ NODE_ENV: 'production', LC_ALL: 'C.UTF-8' }, undefined);
  assert.equal(env.NODE_ENV, 'production');
  assert.equal(env.LC_ALL, 'C.UTF-8');
});

test('a name the allowlist does not hold is absent unless it is injected or declared', () => {
  const env = childEnvironment({ MY_FLAG: 'on' }, undefined);
  assert.equal(env.MY_FLAG, undefined);
  const declared = childEnvironment({ MY_FLAG: 'on' }, undefined, ['MY_FLAG']);
  assert.equal(declared.MY_FLAG, 'on');
});

test('the gui option adds the window names and nothing else', () => {
  const parentWithDisplay = {
    DISPLAY: ':0', WAYLAND_DISPLAY: 'wayland-0', ELECTRON_RUN_AS_NODE: '1', DATABASE_URL: FAKE_DB,
  };
  const plain = childEnvironment(parentWithDisplay, undefined);
  assert.equal(plain.DISPLAY, undefined);
  assert.equal(plain.ELECTRON_RUN_AS_NODE, undefined);
  const gui = childEnvironment(parentWithDisplay, undefined, [], { gui: true });
  assert.equal(gui.DISPLAY, ':0');
  assert.equal(gui.WAYLAND_DISPLAY, 'wayland-0');
  assert.equal(gui.ELECTRON_RUN_AS_NODE, '1');
  assert.equal(gui.DATABASE_URL, undefined, 'the gui option must not admit a credential');
});

test('every gui name is passed only with the gui option', () => {
  const everything: Record<string, string> = {};
  for (const name of guiNames) everything[name] = 'x';
  const gui = childEnvironment(everything, undefined, [], { gui: true });
  for (const name of guiNames) assert.equal(gui[name], 'x', `${name} missing with gui`);
  assert.deepEqual(childEnvironment(everything, undefined), {});
});

test('credential names are refused whatever the case', () => {
  const env = childEnvironment({ database_url: FAKE_DB, github_token: FAKE_TOKEN, Api_Key: 'x' }, undefined);
  assert.deepEqual(env, {});
});

test('connection strings under an allowed prefix are refused only when they name a database or a direct connection', () => {
  // NODE_ is an allowed prefix, so these names reach the credential rule.
  const env = childEnvironment({
    NODE_DB_URL: 'postgres://a',
    NODE_PG_DSN: 'postgres://b',
    NODE_DIRECT_URL: 'postgres://c',
    NODE_REDIS_URL: 'redis://d',
    NODE_MONGO_URI: 'mongodb://e',
    NODE_API_URL: 'https://api.example.test',
    NODE_REPORT_DSN: 'https://report.example.test',
    NODE_SQLITE_URL: 'file:local.db',
  }, undefined);
  assert.deepEqual(Object.keys(env).sort(), ['NODE_API_URL', 'NODE_REPORT_DSN', 'NODE_SQLITE_URL']);
});

test('a name passed as extra that is a credential throws rather than leaking', () => {
  assert.throws(
    () => childEnvironment({ DATABASE_URL: FAKE_DB }, undefined, ['DATABASE_URL']),
    /credential/,
  );
});

test('the pipe path gives a program no credential from the runner environment', async () => {
  // The end to end check. The program prints its whole environment as one line
  // of JSON. The runner holds a fake database address and a fake GitHub token
  // in its own environment while it runs the program; neither may show.
  const saved = { DATABASE_URL: process.env.DATABASE_URL, GITHUB_TOKEN: process.env.GITHUB_TOKEN };
  process.env.DATABASE_URL = FAKE_DB;
  process.env.GITHUB_TOKEN = FAKE_TOKEN;
  try {
    const results = await runTerminal({
      workflows: [{
        name: 'print-environment',
        command: execPath,
        args: ['-e', 'console.log(JSON.stringify(process.env))'],
        expect: ['"PATH"'],
        never: [FAKE_DB, FAKE_TOKEN, '"DATABASE_URL"', '"GITHUB_TOKEN"'],
      }],
    });
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
    const shown = results[0]!.steps.join('\n');
    // Windows names it Path, and its environment ignores case, so the name is
    // compared without it, as the expectation above already is.
    assert.ok(shown.toUpperCase().includes('"PATH"'), 'the program did not show its environment');
    assert.ok(!shown.includes(FAKE_DB), 'the database address reached the program');
    assert.ok(!shown.includes(FAKE_TOKEN), 'the GitHub token reached the program');
  } finally {
    if (saved.DATABASE_URL === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = saved.DATABASE_URL;
    if (saved.GITHUB_TOKEN === undefined) delete process.env.GITHUB_TOKEN;
    else process.env.GITHUB_TOKEN = saved.GITHUB_TOKEN;
  }
});

test('the pseudo terminal path gives a program no credential from the runner environment', async () => {
  // The same check on a screen. The program reports only whether each name is
  // set, so every line is short enough for the screen to show all of them.
  const saved = { DATABASE_URL: process.env.DATABASE_URL, GITHUB_TOKEN: process.env.GITHUB_TOKEN };
  process.env.DATABASE_URL = FAKE_DB;
  process.env.GITHUB_TOKEN = FAKE_TOKEN;
  try {
    const script = [
      'for (const k of ["PATH", "DATABASE_URL", "GITHUB_TOKEN"])',
      '  console.log(k + "=" + (process.env[k] === undefined ? "absent" : "present"));',
    ].join('\n');
    const results = await runTerminal({
      workflows: [{
        name: 'pty-environment',
        command: execPath,
        args: ['-e', script],
        screen: { rows: 12, cols: 80 },
        expect: ['"PATH=present"', '"DATABASE_URL=absent"', '"GITHUB_TOKEN=absent"'],
      }],
    });
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  } finally {
    if (saved.DATABASE_URL === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = saved.DATABASE_URL;
    if (saved.GITHUB_TOKEN === undefined) delete process.env.GITHUB_TOKEN;
    else process.env.GITHUB_TOKEN = saved.GITHUB_TOKEN;
  }
});
