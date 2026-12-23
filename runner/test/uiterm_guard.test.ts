// What is never tried. Each of these was let through once, or stands for one
// that was.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { refusesAnswer, refusesKey, refusesLine, refusesOption, refusesProgram, type Line } from '../src/ui-terminal/guard.ts';
import { split } from '../src/ui-terminal/map.ts';
import { onScreen, Refused, use, type Subject } from '../src/ui-terminal/use.ts';

const line = (command: string, ...all: string[]): Line => { const { base, rest } = split(command, all); return { command, base, args: rest }; };
const no = (...l: [string, ...string[]]) => assert.ok(refusesLine(line(...l)), `would have run: ${l.join(' ')}`);
const yes = (...l: [string, ...string[]]) => assert.equal(refusesLine(line(...l)), undefined, l.join(' '));

test('a program whose name says it acts is refused before its help is asked for', () => {
  for (const l of [['node', 'deploy.mjs', 'prod'], ['./bin/release'], ['python3', '-m', 'tools.publish'], ['node', 'sendInvoices.mjs', 'list'], ['./cleanup.sh'], ['node', 'scripts/db-migrate.js']] as [string, ...string[]][]) {
    assert.ok(refusesProgram(line(...l)), l.join(' ')); no(...l);
  }
});
test('code on the command line, and programs that do what something else says, are refused', () => {
  for (const l of [['bash', '-c', 'rm -rf /tmp/x'], ['sh', '-ec', 'echo hi'], ['node', '-e', '1'], ['python3', '-c', 'print(1)'], ['npm', 'run', 'deploy', '--', '--env', 'x'], ['npm', 'run', 'list'], ['make', 'list'], ['sudo', 'list'], ['docker', 'ps'], ['kubectl', 'get', 'pods'], ['git', 'status'], ['npx', 'tool', 'list'], ['curl', 'x'], ['ssh', 'host', 'list']] as [string, ...string[]][]) assert.ok(refusesProgram(line(...l)), l.join(' '));
});
test('every word of a line counts, wherever it stands', () => {
  no('tool', 'db', 'volume', 'delete'); no('tool', 'list', 'volume', 'delete'); no('tool', '--env', 'prod', '--region', 'us', 'deploy'); no('stack', 'down'); no('stack', 'up');
  no('billing', 'subscribe', '--plan', 'gold'); no('tool', 'show', '--destroy'); no('tool', 'list', 'everything', 'now', 'wipe'); no('tool', 'frobnicate'); no('tool', 'list', '--to=production');
});
test('nothing counts as a rehearsal', () => {
  for (const flag of ['--plan', '--check', '--version', '--preview', '--dry-run', '--dry-run=false', '--no-dry-run', '--simulate', '--help']) { no('tool', 'deploy', flag); no('node', 'deploy.mjs', flag); }
});
test('an option is tried only when it is known to change what is shown', () => {
  for (const o of ['--destroy', '--no-dry-run', '--live', '--prod', '--execute', '--force', '--yes', '--action', '--write', '--fix', '--apply', '--in-place', '--overwrite', '--set', '--format=delete', '--webhook', '--config']) assert.ok(refusesOption(o), o);
  for (const o of ['--json', '--limit', '-n', '--format', '--reverse', '--no-color', '--sort', '--version', '--since']) assert.equal(refusesOption(o), undefined, o);
});
test('the help counts in full', () => {
  const said = (says: string) => refusesLine({ command: 'tool', base: [], args: ['check'], says });
  assert.ok(said('check the queue, and remove what is stuck')); assert.ok(said('check every invoice. Those that are due are then charged')); assert.equal(said('check that every line can be read'), undefined);
});
test('what only reads or adds is still tried', () => {
  yes('notes', 'list'); yes('node', 'notes.mjs', 'add', 'pick green apples'); yes('python3', 'pantry.py', 'list', '--sort', 'name'); yes('tool'); yes('notes', 'show', '3'); yes('node', 'logs.mjs', '--top', '3', 'access.log'); yes('notes', 'af-no-such-command');
});
test('a question is judged by everything since the last answer', () => {
  for (const [q, a] of [
    ['Delete all 3 files?\nThis is a list of them:\n a\n b\nContinue? [y/N]', 'y'], ['Delete all 3 files?\nContinue? [y/N]', 'n'], ['Type DELETE to confirm:', 'DELETE'], ['Type the name of the project to confirm:', 'shop'], ['Send this message? [Y/n]', ''],
    ['Continue? [y/N]', 'y'], ['Are you sure? (yes/no)', 'yes'], ['This cannot be undone. Is that fine?', 'y'], ['The total is $40. Is that right?', 'y'], ['1) show it\n2) remove it\nChoose:', '2'], ['Everything will be wiped for good.\nReady? [Y/n]', ''], ['Go live now? [y/N]', 'y'],
  ] as const) assert.ok(refusesAnswer(q, a), `would have answered ${a || 'Enter'} to: ${q}`);
  for (const [q, a] of [['Your name [Guest]:', ''], ['How many guests (1-12):', '3'], ['A table by the window? [y/N]:', 'y'], ['Work out who owes whom? [Y/n]', ''], ['Start date:', '2026-03-14'], ['Password:', 'x']] as const) assert.equal(refusesAnswer(q, a), undefined, q);
});
test('a key is judged by its label, its row, and what is being asked', () => {
  assert.ok(refusesKey('delete', 'Files')); assert.ok(refusesKey('open', 'Files\n> Delete everything', '> Delete everything')); assert.ok(refusesKey('', 'To: all\n\nSend this message?\n\n[ OK ]')); assert.ok(refusesKey('yes', 'Remove 3 items? [y/N]'));
  assert.equal(refusesKey('open', '> Fix the gate\n\nenter open  ? help  q quit', '> Fix the gate'), undefined); assert.equal(refusesKey('cancel', 'New job:'), undefined);
});

test('whatever starts a program asks first, and a refusal starts nothing', async () => {
  let rooms = 0; const place = { room: async () => { rooms++; throw new Error('a room was asked for'); } };
  const s = { name: 'w', command: 'tool', base: [], rest: [], answers: [], expect: [], place, baseURL: '', gate: '', cwd: '/', until: Date.now() + 60_000, says: (a: readonly string[]) => (a.includes('check') ? 'check, and remove what is stuck' : '') } as unknown as Subject;
  for (const args of [['purge'], ['list', '--force'], ['check']]) { await assert.rejects(use(s, args), Refused); await assert.rejects(onScreen(s, args, { rows: 24, cols: 80 }), Refused); }
  assert.equal(rooms, 0); await assert.rejects(use(s, ['list']), /a room was asked for/); assert.equal(rooms, 1, 'the control: a harmless one gets as far as its room');
});
