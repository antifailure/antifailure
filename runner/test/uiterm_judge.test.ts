import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  admits, colours, escapes, internals, mangled, parseJSON, plural, rawValue, rejectsCommand, rejectsOption, same, saysError, stackTrace, steady,
} from '../src/ui-terminal/judge.ts';
import { sortedAsText } from '../src/ui-terminal/lines.ts';
import { cutOff, overlaps, pushedUp } from '../src/ui-terminal/screens.ts';
import { leftOn } from '../src/ui-terminal/session.ts';

const yes = (f: (t: string) => unknown, all: readonly string[]) => { for (const t of all) assert.ok(f(t), `said nothing about: ${t}`); };
const no = (f: (t: string) => unknown, all: readonly string[]) => { for (const t of all) assert.ok(!f(t), `cried wolf about: ${t}, saying ${JSON.stringify(f(t))}`); };

test('a stack trace is told from a sentence about one', () => {
  yes(stackTrace, [
    'How many? Traceback (most recent call last):\n  File "x.py", line 3, in <module>\nValueError: bad',
    'TypeError: x is not a function\n    at main (file:///a/b.mjs:3:9)',
    'RangeError: Invalid count value: -4\r\r\n    at String.repeat (<anonymous>)\r\r\n    at draw (file:///a/b.mjs:3:9)\r\r\n',
    'panic: runtime error: index out of range [3]\n\ngoroutine 1 [running]:', "thread 'main' panicked at src/main.rs:4:5:", 'Exception in thread "main" java.lang.NullPointerException',
  ]);
  no(stackTrace, ['Error at line 3:2 of the file', 'error: the server could not be reached', 'We were at the office at 10:30:00', 'Error: no such file', 'panic: do not', 'See the traceback in the log.']);
  assert.equal(stackTrace('Traceback (most recent call last):\n  File "x"\nKeyError: 3')?.line, 'KeyError: 3');
  assert.equal(stackTrace('Error.captureStackTrace(err);\n\nTypeError: fetch failed\n    at a (file:///x.mjs:1:2)')?.line, 'TypeError: fetch failed');
});

test('a value that was never filled in is told from the word', () => {
  yes(rawValue, ['Added undefined as number 1.', 'Total: NaN', 'Name: undefined', '[object Object]', 'Hello, None', 'Saved ${name}', 'Found %d items', 'Due: Invalid Date', 'Hi {{ user.name }}', 'undefined items']);
  no(rawValue, ['This is undefined behaviour in C.', '100% done', '[{"a":null}]', 'null', '  "expires": null,\n6 items', 'None of these match.', 'NaN-boxing', 'printf formats: 5%, 10%', 'Use {} for an empty block', '{"a": null}\n{"a": 2}']);
  assert.equal(rawValue('Added undefined', ['undefined']), undefined, 'what the check typed itself is not a leak');
});

test('an error is told from data that has the word in it', () => {
  yes(saysError, ['error: no', 'pantry: there is no such file\nError: x', "Unknown option '--x'", 'tool: error: bad', '\u2717 failed to save', 'cannot read a.txt', 'config file not found']);
  no(saysError, ['0 errors', 'No errors found', 'Failed: 0', '  --error-limit <n>  stop after', 'Everything is saved.', 'errors: none', 'Failed   Passed   Total']);
  assert.equal(saysError('failed builds: api\n', 'failed builds: api\n'), undefined, 'what it always prints is not news');
  yes((t) => admits(t), ['The server could not be reached.', 'Showing a cached list', 'HTTP 500']);
  no((t) => admits(t), ['No jobs yet.', '2 parcels', 'Added tea as number 3.']);
});

test('a refused option is told from a refused value', () => {
  const o = (t: string) => rejectsOption(t, '--limit');
  yes(o, ['error: unknown option --limit', "Unknown option '--limit'", 'error: unrecognized arguments: --limit 3', 'flag provided but not defined: -limit\nunknown flag: --limit', "unexpected argument '--limit' found"]);
  no(o, ['error: --limit needs a whole number', 'invalid value "x" for --limit', "error: argument --limit: invalid int value: 'x'", '  --limit <n>  unknown things are skipped', 'unknown option --limits', 'unknown option --no-limit']);
  yes((t) => rejectsCommand(t, 'stats'), ['error: unknown command stats', "unknown command \"stats\" for \"x\"", "stats is not a known command", "invalid choice: 'stats' (command)"]);
  no((t) => rejectsCommand(t, 'stats'), ['stats: 3 unknown words', 'Shows stats.', 'unknown command status']);
});

test('codes for a screen, colours, and bold, which is allowed', () => {
  yes(escapes, ['\u001b[1mx\u001b[0m', '\u001b[2J', 'a\rb\rc\rd\r']); no(escapes, ['plain', 'two\r\nlines\r\n', 'one\rtwo']);
  yes(colours, ['\u001b[32mx', '\u001b[1;36mx', '\u001b[38;5;2mx', '\u001b[97mx']); no(colours, ['\u001b[1mx\u001b[0m', '\u001b[7mx', '\u001b[2K', '\u001b[4;1mx']);
});

test('text that came back damaged is told from text that did not come back', () => {
  const sent = 'Zoë Ærø 山田 café'; const bad = (t: string) => mangled(sent, t);
  yes(bad, [`Added ${Buffer.from(sent).toString('latin1')}`, 'Added Zo\ufffd\ufffd', 'Added Zo? ?r? ?? caf?']);
  no(bad, [`Added ${sent}.`, 'Added.', 'No parcels yet.']);
});

test('small judgements', () => {
  yes(plural, ['1 items', 'There are 1 files.']); no(plural, ['1 item', '11 items', '2.1 items', '1 items/s', 'v1 notes']);
  yes(internals, ["Cannot read properties of undefined (reading 'x')", 'fn is not a function', 'KeyError: 3', '[Errno 2] No such file']); no(internals, ['This is not a function room.', 'Your key is wrong', 'The file is not valid']);
  assert.deepEqual(parseJSON('{"a":1}\n{"a":2}\n'), [{ a: 1 }, { a: 2 }]); assert.equal(parseJSON('[1]\n6 items'), undefined); assert.equal(parseJSON('hello'), undefined);
  const moving = steady('at 10:01\nsame', 'at 10:02\nsame')!; assert.ok(same('at 10:01\nsame', 'at 10:09\nsame', moving)); assert.ok(!same('at 10:01\nsame', 'at 10:09\nother', moving));
  assert.deepEqual(sortedAsText('a 1\nb 10\nc 12\nd 3\ne 80\nf 9'), ['1', '10', '12', '3', '80', '9']);
  assert.equal(sortedAsText('a 1\nb 3\nc 9\nd 10\ne 12'), undefined); assert.equal(sortedAsText('a 5\nb 3\nc 9\nd 10\ne 1'), undefined);
});

test('what a program leaves switched on is read from the last switch', () => {
  assert.deepEqual(leftOn('\u001b[?1049h\u001b[?25lhi'), ['the alternate screen', 'a hidden cursor']);
  assert.deepEqual(leftOn('\u001b[?1049h\u001b[?25lhi\u001b[?25h\u001b[?1049l'), []);
  assert.deepEqual(leftOn('\u001b[31mred'), ['a colour']); assert.deepEqual(leftOn('\u001b[31mred\u001b[0m'), []); assert.deepEqual(leftOn('\u001b[31mred\u001b[m'), []);
  assert.deepEqual(leftOn('\u001b[?1000h\u001b[?2004h\u001bc'), []);
});

test('text over text in a small window is told from text that moved closer', () => {
  const wide = 'Board\n\n> Water the tomatoes in the greenhouse\n  Fix the gate\n\nready        q quit';
  assert.ok(overlaps(wide, 'Board\n\n> Water the tomatoes in t\n  Fix the gategreenhouse'));
  assert.equal(overlaps(wide, 'Board\n\n> Water the tomat\u2026\n  Fix the gate\n\nready q quit'), undefined);
  const long = 'Board\n\nitem one\n\nj/k move  enter open  space toggle  n new  q quit';
  assert.equal(pushedUp(long, 'item one\n\nj/k move  enter open\nspace toggle  n new\nq quit', 24), 'Board');
  assert.equal(pushedUp(long, 'Board\n\nitem one\n\nj/k move  enter open  \u2026', 24), undefined);
  assert.deepEqual(cutOff('a long line of words that goes on\nand another long line of words', 'a long line of wor\nand another long l', 18), ['a long line of wor', 'and another long l']);
  assert.deepEqual(cutOff('a long line of words that goes on', 'a long line of wo\u2026', 18), []);
});
