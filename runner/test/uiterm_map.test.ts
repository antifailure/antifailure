import { test } from 'node:test';
import assert from 'node:assert/strict';
import { examples, keyHints, parseHelp, required, split } from '../src/ui-terminal/map.ts';

const hints = (s: string) => keyHints(s).map((h) => `${h.keys.join('')}=${h.label}`).join('|');
const options = (t: string, self = 'x') => parseHelp(t, self).options.map((o) => `${o.names.join('/')}${o.value === undefined ? '' : `=${o.value}`}${o.choices.length ? `(${o.choices.join()})` : ''}`);

test('the program is told from what it was asked to do', () => {
  const rest = (c: string, ...a: string[]) => split(c, a).rest;
  assert.deepEqual(rest('node', '--no-warnings', 'a.mjs', 'list'), ['list']); assert.deepEqual(rest('python3', '-m', 'mod', 'x'), ['x']); assert.deepEqual(rest('./bin/x', 'y'), ['y']);
  assert.deepEqual(rest('go', 'run', './cmd', 'z'), ['z']); assert.deepEqual(rest('npm', 'run', 'x', '--', 'q'), ['q']); assert.deepEqual(rest('npx', 'tool', 'q'), ['q']);
  assert.deepEqual(rest('sh', '-c', 'echo hi'), []); assert.deepEqual(rest('/usr/bin/python3.12', 'a.py', '-n', '3'), ['-n', '3']);
});
test('help is read in the layouts it is written in', () => {
  assert.deepEqual(options('Options:\n  -l, --limit <n>   how many\n  --format FMT  one of: json, csv, text\n  --[no-]color   colour\n  -h, --help  this'), ['-l/--limit=n', '--format=FMT(json,csv,text)', '--color', '-h/--help']);
  assert.deepEqual(options('Flags:\n  -o, --output string   where (default "x")\n      --verbose         more'), ['-o/--output=string', '--verbose']);
  assert.deepEqual(options('options:\n  -h, --help            show this help\n  --sort {name,size}    order\n  -n N, --count N       how many'), ['-h/--help', '--sort=name,size(name,size)', '-n/--count=N']);
  assert.deepEqual(options('Pass --fast when you are in a hurry.\nIt is like --slow but quick.'), [], 'an option in a sentence is not documented');
  const commands = (t: string, self = 'notes.mjs') => parseHelp(t, self).commands.map((c) => `${c.name} ${c.args}`.trim());
  assert.deepEqual(commands('Commands:\n  add <text>   add one\n  list         list them\n\nOptions:\n  --x  y'), ['add <text>', 'list']);
  assert.deepEqual(commands('usage: notes [-h] {add,list} ...'), ['add', 'list']); assert.deepEqual(commands('Usage:\n  notes add <text>    add one\n  notes list          show'), ['add <text>', 'list']);
  assert.deepEqual(commands('usage: notes [--sort {name,size}] file'), [], 'the values of an option are not commands');
  assert.deepEqual(required('<id> [--all] <name>'), ['id', 'name']); assert.deepEqual(required('[id]'), []);
  assert.deepEqual(examples('Examples:\n  notes add "two words"\n  notes list | head\n  notes list --sort name   by name\n', 'notes.py'), [['add', 'two words'], ['list', '--sort', 'name']]);
});
test('a key hint is told from prose', () => {
  assert.equal(hints('j and k move, enter opens, q quits'), 'jk=move|<enter>=opens|q=quits'); assert.equal(hints('[q] quit  [n] new  [/] search'), 'q=quit|n=new|/=search');
  assert.equal(hints('\u2191/\u2193 move \u2022 enter select \u2022 esc back'), '<up><down>=move|<enter>=select|<esc>=back'); assert.equal(hints('^X Exit  ^O Save'), '<ctrl-x>=exit|<ctrl-o>=save');
  assert.equal(hints('Press q to quit'), 'q=quit'); assert.equal(hints('(q)uit (a)dd'), 'q=quit|a=add');
  for (const prose of ['a new day has come', 'I open the door', '2 notes', 'Total  12 items', 'Water the tomatoes', 'Plan A start on Monday']) assert.equal(hints(prose), '', prose);
});
