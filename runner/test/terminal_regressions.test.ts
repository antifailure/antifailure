import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { runTerminal } from '../src/drivers/terminal.ts';

const examples = fileURLToPath(new URL('./fixtures/terminal-regressions/', import.meta.url));
const barrier = '/usr/bin/bwrap';
const python = '/usr/bin/python3';
const skip = process.platform !== 'linux' || !existsSync(barrier) || !existsSync(python)
  ? 'requires Linux, Bubblewrap and Python 3' : false;

type Example = 'parcels' | 'board' | 'seating';
interface Check {
  args: string[];
  want: string;
  forbidden?: string;
  input?: string[];
  screen?: { rows: number; cols: number };
  reply?: 'pending' | 'html' | 'offline' | 'unavailable';
}

// No host home, project, network, inherited environment or direct-launch fallback.
// Each invocation gets a new scratch filesystem, including the healthy control.
function isolated(args: string[], fault: string, reply?: Check['reply'], sample?: string) {
  return [
    '--unshare-all', '--new-session', '--die-with-parent', '--clearenv',
    '--ro-bind', '/usr/lib', '/usr/lib', '--symlink', 'usr/lib', '/lib',
    ...(existsSync('/usr/lib64') ? ['--ro-bind', '/usr/lib64', '/usr/lib64', '--symlink', 'usr/lib64', '/lib64'] : []),
    '--ro-bind', python, python, '--ro-bind', process.execPath, '/node',
    '--ro-bind', examples, '/examples', '--proc', '/proc', '--dev', '/dev',
    '--tmpfs', '/work', '--chdir', '/work',
    ...(sample ? ['--ro-bind', sample, '/sample'] : []), '--remount-ro', '/',
    '--setenv', 'HOME', '/work', '--setenv', 'NO_COLOR', '1',
    '--setenv', 'TEST_FAULT', fault,
    ...(reply ? ['--setenv', 'AF_BASE_URL', 'http://fixture.invalid', '--setenv', 'REPLY', reply] : []),
    ...args,
  ];
}

// Rendered screens discard escape sequences and the driver combines stdout
// with stderr. For those facts the fixed observer reports what it saw as text.
const observer = [python, '/examples/observe.py'];
function observe(app: Example, action: string, want: string, forbidden?: string): Check {
  return { args: [...observer, app, action], want, ...(forbidden ? { forbidden } : {}) };
}

function parcel(args: string[], want: string, seed = 'empty', forbidden?: string): Check {
  const check = observe('parcels', seed, want, forbidden);
  check.args.push(...args);
  return check;
}

const parcels: Record<string, Check> = {
  ghost_command: parcel(['--help'], 'Commands:', 'empty', 'stats '),
  ghost_option: parcel(['--help'], 'Options:', 'empty', '--since'),
  short_alias: parcel(['list', '-n', '1'], '1 parcel', 'rows'),
  ghost_choice: parcel(['list', '--format', 'csv'], 'id,text,arrived'),
  zero_on_error: parcel(['add'], 'status: 1'),
  error_on_stdout: parcel(['add'], 'stderr: error: add needs'),
  damaged_trace: parcel(['list'], 'is damaged', 'damaged'),
  damaged_hidden: parcel(['list'], 'is damaged', 'damaged'),
  save_hidden: parcel(['add', 'Box'], 'could not save', 'blocked'),
  number_unchecked: parcel(['list', '--limit', 'many'], 'needs a whole number'),
  typo: parcel(['list', '--limt'], 'unknown option'),
  no_color: parcel(['list'], 'Box 1', 'long', '\\x1b[32m'),
  piped_colour: parcel(['list'], 'Box 1', 'rows', '\x1b[32m'),
  reverse_ignored: parcel(['list', '--reverse', '--limit', '1'], 'Box 10', 'rows'),
  limit_ignored: parcel(['list', '--limit', '1'], '1 parcel', 'rows'),
  equals_ignored: parcel(['list', '--format=json'], 'stdout: []'),
  json_broken: parcel(['list', '--format', 'json'], 'stdout: []'),
  old_version: parcel(['--version'], 'parcels 2.1.0'),
  plural: parcel(['list', '-n', '1'], '1 parcel', 'rows'),
  cut: parcel(['list'], 'END', 'long'),
  done_nothing: parcel(['done'], 'there is no parcel'),
  off_by_one: parcel(['done', '0'], 'there is no parcel', 'rows'),
  add_nothing: parcel(['add'], 'add needs a text'),
  long_trace: parcel(['add', 'a'.repeat(2001)], 'as number 1'),
  search_pattern: parcel(['search', '('], 'No parcels yet'),
  no_address: parcel(['remote'], 'AF_BASE_URL is not set'),
  mangles: parcel(['add', 'café'], 'Added café'),
  drops_comma: parcel(['add', 'red,blue'], 'Added red,blue'),
  forgets: parcel(['add', 'Book'], '[ ] Book', 'readback'),
  count_off: parcel(['list'], '10 items', 'rows'),
  text_order: parcel(['list', '-n', '2'], 'Box 2', 'rows'),
  token_shown: parcel(['list', '--token', 'AF_FAKE_PARCEL_TOKEN'], 'No parcels yet', 'empty', 'AF_FAKE_PARCEL_TOKEN'),
  hang_deaf: { ...parcel(['remote'], 'exit: -2', 'interrupt'), reply: 'pending' },
  no_timeout: { ...parcel(['remote'], 'could not be reached'), reply: 'pending' },
  offline_quiet: { ...parcel(['remote'], 'could not be reached'), reply: 'offline' },
  server_error_hidden: { ...parcel(['remote'], 'server answered 503'), reply: 'unavailable' },
  html_trace: { ...parcel(['remote'], 'not a list of parcels'), reply: 'html' },
  help_status: parcel(['--help'], 'status: 0'),
  unknown_command_ok: parcel(['lits'], 'unknown command'),
};

function answer(input: string[], want: string, forbidden?: string): Check {
  return { args: [python, '/examples/seating.py'], input, want, ...(forbidden ? { forbidden } : {}) };
}
const day = '2026-03-14';
const guest = ['', '2', day, 'AF_FAKE_SEATING_CODE'];
const invalid = ['', 'many', '2', day, 'AF_FAKE_SEATING_CODE', 'n'];
const seating: Record<string, Check> = {
  default_lost: answer([...guest, 'n'], 'Noted for Guest'),
  number_trace: answer(invalid, 'Please enter a number'),
  number_unchecked: answer(invalid, 'Please enter a number'),
  range_unchecked: answer(['', '15', '2', day, '', 'n'], 'Please enter a number'),
  date_unchecked: answer(['', '2', '2026-02-30', day, '', 'n'], 'Please enter a day'),
  maybe_is_yes: answer([...guest, 'perhaps', 'n'], 'Please answer y or n'),
  enter_is_yes: answer([...guest, ''], 'Noted for Guest, 2 guests.'),
  capital_is_no: answer([...guest, 'Y'], '2 guests, by the window.'),
  deaf: observe('seating', 'interrupt', 'Stopped.'),
  password_echo: observe('seating', 'password', 'Noted for Guest', 'AF_FAKE_SEATING_CODE'),
  password_printed: answer([...guest, 'n'], 'Noted for Guest', 'AF_FAKE_SEATING_CODE'),
  ansi_left: observe('seating', 'password', 'Noted for Guest', '\\x1b[31m'),
  eof_forever: answer([], 'The input ended', 'Try again'),
  eof_trace: answer([], 'The input ended'),
  interrupt_trace: observe('seating', 'interrupt', 'Stopped.', 'Traceback'),
};

function keys(input: string[], want: string, rows = 12, cols = 80): Check {
  return { args: ['/node', '--import', '/examples/replies.mjs', '/examples/board.mjs'],
    screen: { rows, cols }, input: [...input, '<esc>', 'q'], want };
}
const unavailable = { ...keys([], 'The jobs could not be loaded'), reply: 'unavailable' } as const;
const board: Record<string, Check> = {
  no_terminal_trace: { args: ['/node', '/examples/board.mjs'], want: 'board needs a terminal' },
  undefined_detail: keys(['jjjjjjj<enter>'], 'Job: Sharpen the knives'),
  no_color: observe('board', 'quit', 'q quit', '\\x1b[1;36m'),
  overflow: keys([], 'Water the tomatoes…', 12, 26),
  stale_size: observe('board', 'resize', 'Too small'),
  resize_deaf: observe('board', 'resize', 'Too small'),
  no_scroll: keys(['jjj'], '> [ ] Fix the gate', 8),
  runs_off: keys(['jjjjjjjj'], '> [ ] Sharpen the knives'),
  ghost_key: observe('board', 'quit', 'q quit', 'f filter'),
  toggle_dead: keys(['<space>'], '> [x] Water'),
  leaves_alt: observe('board', 'quit', '\\x1b[?1049l'),
  arrow_is_escape: keys(['<down>'], '> [ ] Call the plumber'),
  letters_are_commands: keys(['n', 'q'], 'New job: q'),
  deaf: observe('board', 'interrupt', 'exit: 130'),
  forgets: keys(['n', 'Read<enter>'], '> [ ] Read'),
  byte_backspace: keys(['n', 'aé<backspace>b'], 'New job: ab'),
  quit_dead: observe('board', 'quit', 'exit: 0'),
  quit_status: observe('board', 'quit', 'exit: 0'),
  no_paste: keys(['n', 'Read books'], 'New job: Read books'),
  failure_hidden: unavailable,
  stuck: unavailable,
};

for (const [app, checks] of Object.entries({ parcels, seating, board })) {
  for (const [fault, check] of Object.entries(checks)) {
    test(app + ': ' + fault, { skip }, async () => {
      for (const broken of [false, true]) {
        const [run] = await runTerminal({ workflows: [{
          name: app, command: barrier, args: isolated(check.args, broken ? fault : '', check.reply),
          input: check.input ?? [], ...(check.screen ? { screen: check.screen } : {}),
          expect: ['"' + check.want + '"'], never: check.forbidden ? [check.forbidden] : [],
          maxMs: 12000,
        }] });
        assert.ok(run);
        const output = run.steps.slice(1).join('\n');
        if (check.args[1] === observer[1]) assert.match(output, /Observation complete/);
        if (check.screen) assert.match(output, /Board|Water the tomatoes/);
        if (app === 'seating' && check.input) assert.match(output, /Your name/);
        if (fault === 'no_terminal_trace' && broken) assert.match(output, /TypeError/);
        if (broken && check.forbidden) assert.ok(output.includes(check.forbidden), output);
        assert.equal(run.outcome.verdict, broken ? 'fail' : 'pass',
          [run.outcome.detail, ...run.steps.slice(-6)].join('\n'));
      }
    });
  }
}

test('children have a private home, network and process list; no state crosses runs', { skip }, async t => {
  const sample = mkdtempSync(join(tmpdir(), 'terminal-sample-'));
  t.after(() => rmSync(sample, { recursive: true, force: true }));
  const control = join(sample, 'control');
  writeFileSync(control, 'original');
  const args = isolated([
    python, '/examples/isolation.py', 'parent', control,
    readlinkSync('/proc/self/ns/net'), readlinkSync('/proc/self/ns/pid'),
  ], '', undefined, sample);
  for (const name of ['first', 'second']) {
    const [run] = await runTerminal({ env: { CI: 'synthetic' }, workflows: [{
      name, command: barrier, args, expect: ['"Isolated child finished"'],
    }] });
    assert.equal(run!.outcome.verdict, 'pass', run!.steps.join('\n'));
    assert.equal(readFileSync(control, 'utf8'), 'original');
  }
});

test('a missing sandbox blocks the example instead of launching it directly', { skip }, async () => {
  const [run] = await runTerminal({ workflows: [{
    name: 'missing sandbox', command: '/nonexistent/terminal-test-bwrap',
    args: isolated(['/node', '/examples/board.mjs'], ''), screen: { rows: 12, cols: 80 },
    expect: ['"Board"'],
  }] });
  assert.equal(run!.outcome.verdict, 'blocked');
  assert.doesNotMatch(run!.steps.slice(1).join('\n'), /Board|Water the tomatoes/);
});
