// Using a program that prints lines the way different people do: by its help,
// from a script, in a small window, in another language, by mistake, and when
// the server behind it is not there.

import { chmod, readdir, readFile, stat, writeFile } from 'node:fs/promises';
import { existsSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { between, type Mode } from './backend.ts';
import { admits, colours, escapes, mangled, parseJSON, rejectsCommand, rejectsOption, same, saysError, strip } from './judge.ts';
import { examples, required, type Command, type Option } from './map.ts';
import type { Room } from './place.ts';
import { ADDS, dangerous, READS, refusesAnswer, refusesLine, refusesOption } from './guard.ts';
import { sizeName, type Pty, type Ran, type Size } from './session.ts';
import { saysEmpty, saysSuccess } from '../ui/words.ts';
import type { TerminalObservation } from './types.ts';
import { FOREIGN, invocation, LONG, look, onScreen as openScreen, questionOf, sameQuestion, saw, SECRET, use, type Check, type Known, type Subject } from './use.ts';

const NOPE = '--af-no-such-option';
/** Longer than a small window is wide, and no longer than people write. */
const LONG_TITLE = 'collect the garden chairs from the workshop near the old harbour before saturday noon';
const WIDE: Size = { rows: 40, cols: 160 };
const NARROW: Size = { rows: 24, cols: 40 };
const NUMBER = /\b(?:n|num|number|count|int|integer|limit|max|min|top|amount|price|cost|total|qty|quantity|age|port|size|width|height|days|hours|minutes|seconds|year|how many|how much)\b/i;
/** What an option calls its value when only a number will do. */
const COUNTED = /^(?:n|num|number|int|integer|count|limit|max|min|top|port|width|height|days|hours|minutes|seconds)$/i;
const SECRETIVE = /\b(?:password|passphrase|passcode|secret|token|api[ _-]?key|pin|credentials?)\b/i;
const ID = /\b(?:id|index|number|n|num|no|#)\b/i;

export interface Found { readonly checks: readonly Check[]; readonly refused: readonly string[]; readonly missing: readonly string[]; readonly flows: readonly string[] }

const YESNO = /[[(]\s*(y(?:es)?)\s*[/|]\s*(n(?:o)?)\s*[\])]/i;
const DEFAULT = /[[(](?:default:?\s*)?([^\][()]{1,40})[\])]\s*[:?>]?\s*$/i;

export function lineChecks(s: Subject, k: Known): Found {
  const checks: Check[] = []; const refused: string[] = []; const missing: string[] = []; const flows: string[] = [];
  const check = (name: string, run: Check['run']) => { checks.push({ name, run }); };
  const usual = k.usual; const usualText = usual?.all ?? ''; const help = k.help;
  const commands = help?.commands ?? [];
  const declared = commands.find((c) => c.name === s.rest[0]);
  const D = s.rest; const answers = s.answers;
  const judge = (args: readonly string[], r: Ran, did: string, more: Partial<TerminalObservation> = {}, typed: readonly string[] = []) => look(s, args, r, { did, usual: usualText, more, typed });

  // Commands. What may be run is decided here, once.
  const safe: Command[] = [];
  for (const c of commands) {
    const no = refusesLine({ command: s.command, base: s.base, args: [c.name], says: s.says([c.name]) }) ?? [...c.args.matchAll(/-{1,2}[\w-]+/g)].map((m) => refusesOption(m[0])).find(Boolean);
    if (no) { refused.push(`${invocation(s, [c.name])}, because ${no}`); continue; }
    if (READS.has(c.name) || ADDS.has(c.name)) safe.push(c);
    else if (required(c.args).length === 0) { refused.push(`${invocation(s, [c.name])}, because it changes something and needs nothing to be told what`); continue; }
    else if (ID.test(required(c.args)[0]!)) missingThing(c); else missingName(c);
    check(`the help of ${c.name}`, async () => {
      const args = [c.name, '--help']; const r = await use(s, args);
      const no = rejectsCommand(r.all, c.name);
      if (no) return [saw('command_does_not_work', s, args, `The help names the command ${c.name}, and the program does not know it: "${no}".`, 'Add the command, or take it out of the help.', { control: c.name, measured: { said: no } })];
      return judge(args, r, `it was asked for the help of ${c.name}`, { control: c.name }).filter((o) => o.kind === 'crashed' || o.kind === 'command_does_not_work');
    });
  }
  const adder = safe.find((c) => ADDS.has(c.name) && required(c.args).length === 1 && (k.commandHelp.get(c.name)?.options ?? []).every((o) => !/required/i.test(o.description)));
  const lister = safe.find((c) => /^(?:ls|list|show|view|all)$/.test(c.name) && required(c.args).length === 0);
  const fill = (what: string, text: string) => (NUMBER.test(what) ? '3' : text);
  const seed = async (room: Room, texts = ['alpha one', 'bravo two', 'charlie three']) => {
    if (!adder) return false;
    for (const t of texts) { const r = await use(s, [adder.name, fill(required(adder.args)[0]!, t)], { room }); if (r.code !== 0) return false; }
    return true;
  };
  for (const c of safe) {
    flows.push(invocation(s, [c.name]));
    const needs = required(c.args);
    check(`${c.name} by itself`, async () => {
      const r = await use(s, [c.name]);
      const no = rejectsCommand(r.all, c.name);
      if (no) return [saw('command_does_not_work', s, [c.name], `The help names the command ${c.name}, and the program does not know it: "${no}".`, 'Add the command, or take it out of the help.', { control: c.name, measured: { said: no } })];
      return judge([c.name], r, needs.length > 0 ? `${c.name} was given nothing` : `${c.name} was run on a machine that had never used it`, { control: c.name });
    });
    if (needs.length > 0 && ID.test(needs[0]!)) missingThing(c);
    else if (needs.length > 0 && /^(?:show|get|view|describe|info)$/.test(c.name)) missingName(c);
    else if (needs.length === 1 && READS.has(c.name)) for (const [what, v] of [['an open bracket', '('], ['a star', '*'], ['letters from other languages', FOREIGN], ['a very long value', LONG]] as const) check(`${c.name} for ${what}`, async () => {
      const room = await s.place.room(); await seed(room);
      return judge([c.name, v], await use(s, [c.name, v], { room }), `${c.name} was given ${what}`, { control: c.name }, [v]);
    });
  }

  // Mistakes in what was typed.
  if (help && s.rest.length > 0) check('no arguments at all', async () => judge([], await use(s, []), 'it was started with nothing after its name').filter((o) => o.kind !== 'hangs' && o.kind !== 'asks_forever'));
  if (commands.length > 0) check('a command that does not exist', async () => {
    const args = ['af-no-such-command']; const r = await use(s, args); const seen = judge(args, r, 'it was given a command that does not exist');
    if (seen.length > 0) return seen;
    if (r.code !== 0) return !r.stderr.trim() && saysError(r.stdout) ? onStdout(r, args) : [];
    if (/unknown|unrecogni|no such|invalid|not a /i.test(r.all)) return [saw('wrong_exit_status', s, args, `The program was given a command that does not exist, said "${saysError(r.all) ?? questionOf(r.all)}", and ended with status 0.`, 'End with a status other than 0.', { measured: { status: 0 } })];
    return [saw('typo_ignored', s, args, 'The program was given a command that does not exist, and ended with status 0 without saying so.', 'Say that the command is not known, and end with a status other than 0.')];
  });
  if (usual && help) check('an option that does not exist', async () => {
    const args = [...D, NOPE]; const r = await use(s, args, { answers });
    const seen = judge(args, r, 'it was given an option that does not exist');
    if (seen.length === 0 && r.code === 0 && usual.code === 0 && same(r.all, usual.all, k.moving)) seen.push(saw('typo_ignored', s, args, 'An option that does not exist was ignored without a word. A person who mistypes an option is not told that it did nothing.', 'Refuse an option the program does not know, by name.'));
    return seen;
  });
  if (help) check('the status of help', async () => {
    const r = await use(s, ['--help']);
    return r.code !== 0 && r.code !== null && help.usages.length + help.options.length > 0 && !rejectsOption(r.all, '--help') ? [saw('help_exits_nonzero', s, ['--help'], `Help that was asked for ended with status ${r.code}, which tells a script that it failed.`, 'End with status 0 when help was asked for.', { measured: { status: r.code } })] : [];
  });

  for (const args of help ? examples(k.helpText, [s.command, ...s.base].at(-1)!) : []) {
    const known = args[0]!.startsWith('-') || k.declared.has(args[0]!) || safe.some((c) => c.name === args[0]);
    if (!known || refusesLine({ command: s.command, base: s.base, args, says: s.says(args) })) continue;
    check(`the example ${args.join(' ')}`, async () => {
      const r = await use(s, args); const no = strip(r.all).split('\n').find((l) => /\b(?:unknown|unrecogni[sz]ed|unsupported|invalid choice|invalid option|no such (?:option|command)|not a valid)\b/i.test(l) && args.some((a) => l.includes(a.replace(/^-+/, ''))));
      return r.code !== 0 && no ? [saw('example_does_not_work', s, args, `The help gives this as an example, and the program refuses it: "${no.trim().slice(0, 160)}".`, 'Correct the example, or make it work.', { control: args.join(' '), measured: { said: no.trim().slice(0, 160) } })] : [];
    });
  }
  optionChecks();
  if (usual) valueChecks();
  terminalChecks();
  if (usual && k.calls) backendChecks();
  if (adder) keepingChecks();
  return { checks, refused, missing, flows };

  function missingName(c: Command): void {
    check(`${c.name} for a name that is not there`, async () => {
      const args = [c.name, 'af-no-such-thing', ...required(c.args).slice(1).map((n) => fill(n, 'some words'))]; const r = await use(s, args);
      return judge(args, r, 'it was asked for something that does not exist', { control: c.name }, ['af-no-such-thing']);
    });
  }

  /** Numbers that name nothing: one far away, one past the end, and the one
   *  before the first, which many programs take for the last. */
  function missingThing(c: Command): void {
    const needs = required(c.args); const more = { control: c.name };
    for (const [what, id] of [['something that does not exist', '987654'], ['the number after the last', '4'], ['number 0', '0'], ['a word in place of a number', 'abc']] as const) check(`${c.name} for ${what}`, async () => {
      const room = await s.place.room(); const some = await seed(room);
      if (!some && id !== '987654' && id !== 'abc') return [];
      // Which numbers there are is read off the list, or nothing is claimed.
      if (some && id !== '987654') { const l = lister ? strip((await use(s, [lister.name], { room })).stdout) : ''; if (!/(?<!\d)1(?!\d)/.test(l) || new RegExp(`(?<!\\d)${id}(?!\\d)`).test(l)) return []; }
      const args = [c.name, id, ...needs.slice(1).map((n) => fill(n, 'some words'))]; const r = await use(s, args, { room });
      const how = { ...more, reproduction: [...(some && adder ? ['alpha one', 'bravo two', 'charlie three'].map((t) => `Run ${invocation(s, [adder.name, t])}`) : []), `Run ${invocation(s, args)}`] };
      const seen = judge(args, r, `it was asked for ${what}`, how, [id]);
      if (seen.length === 0 && r.code === 0 && !admits(r.all) && !saysEmpty(r.all)) return [saw('missing_ignored', s, args, `Asked for ${what}, the program said "${questionOf(r.all) || 'nothing'}" and ended with status 0.`, 'Say that there is no such thing, and end with a status other than 0.', how)];
      return seen;
    });
  }

  function optionChecks(): void {
    if (!help) return;
    const sub = declared ? k.commandHelp.get(declared.name) : undefined;
    const uses: { args: readonly string[]; answers: readonly string[] }[] = [];
    // What an option does is best seen on a command that shows things.
    const shows = !declared || READS.has(declared.name);
    if (usual && shows) uses.push({ args: D, answers });
    // A command is tried with something in the place of what it needs, so that
    // an option is what it can object to.
    for (const c of safe) if (c !== declared) uses.push({ args: [c.name, ...required(c.args).map((n) => fill(n, 'some words'))], answers: [] });
    uses.sort((a, b) => Number(ADDS.has(a.args[0] ?? '')) - Number(ADDS.has(b.args[0] ?? '')));
    if (usual && !shows) uses.push({ args: D, answers });
    // First the command that lists things: an option for lists is about it.
    if (lister) uses.sort((a, b) => Number(b.args[0] === lister.name) - Number(a.args[0] === lister.name));
    if (uses.length === 0) uses.push({ args: [], answers: [] });
    const bare = { args: [], answers: [] };
    // Some options are for the program by itself, and its version always is.
    const all: { o: Option; uses: typeof uses }[] = help.options.map((o) => ({ o, uses: o.names.includes('--version') ? [bare, ...uses] : uses.some((u) => u.args.length === 0) ? uses : [...uses, bare] }));
    for (const o of sub?.options ?? []) if (!all.some((a) => a.o.names.some((n) => o.names.includes(n)))) all.push({ o, uses: uses.filter((u) => u.args === D) });
    for (const c of safe) if (c !== declared) for (const o of k.commandHelp.get(c.name)?.options ?? []) if (!all.some((a) => a.o.names.some((n) => o.names.includes(n)))) all.push({ o, uses: uses.filter((u) => u.args[0] === c.name) });
    for (const { o, uses: where } of all) {
      const name = o.names.find((n) => n.startsWith('--')) ?? o.names[0]!;
      if (o.names.some((n) => /^(?:--help|-h|-\?)$/.test(n)) && !o.names.includes('--host')) continue;
      const no = o.names.map((n) => refusesOption(n)).find(Boolean) ?? dangerous(o.description) ?? o.choices.map((x) => dangerous(x)).find(Boolean);
      if (no) { refused.push(`${name}, because ${no.includes(' ') ? no : `it says ${no}`}`); continue; }
      if (where.length === 0) continue;
      check(`the option ${name}`, () => oneOption(o, name, where));
    }
  }

  function valueFor(o: Option, room: Room): string {
    const what = `${o.value ?? ''} ${o.names.join(' ').replace(/-/g, ' ')}`;
    if (SECRETIVE.test(what)) return SECRET;
    if (/\b(?:out|output|file|path|dest|to)\b/i.test(what) && !/format/i.test(o.description)) return join(room.home, 'tmp', 'af-out.txt');
    if (/\bdir(?:ectory)?\b/i.test(what)) return room.cwd;
    if (/\b(?:date|since|until|from|before|after|on)\b/i.test(what)) return '2024-01-15';
    if (/\bduration|timeout|interval\b/i.test(what)) return /\bms|milli/i.test(o.description) ? '5000' : '5';
    return [o.value ?? '', ...o.names.map((n) => n.replace(/^-+/, ''))].some((w) => COUNTED.test(w)) || /\b(?:number of|how many|maximum|at most|this many)\b/i.test(o.description) ? '1' : 'af';
  }

  async function oneOption(o: Option, name: string, where: readonly { args: readonly string[]; answers: readonly string[] }[]): Promise<TerminalObservation[]> {
    const out: TerminalObservation[] = [];
    const ready = async () => { const room = await s.place.room(); await seed(room); return room; };
    const given = (n: string, v: string) => (o.value === undefined ? [n] : o.optional || n.startsWith('--') && /^--[\w-]+=/.test(n) ? [`${n}=${v}`] : [n, v]);
    // Of the values the help offers, one that works, so that one that does not is
    // told from an option that does not.
    let pick = o.choices.at(-1); const first = where[0]!;
    for (const c of [...o.choices].reverse()) { const r = await use(s, [...first.args, ...given(name, c)], { room: await ready(), answers: first.answers }); if (r.code === 0) { pick = c; break; } }
    const value = (room: Room) => pick ?? valueFor(o, room);
    const tried: { n: string; no?: string; args: readonly string[]; r: Ran; room: Room; plain: readonly string[]; answers: readonly string[] }[] = [];
    for (const n of o.names) {
      let last: (typeof tried)[number] | undefined;
      for (const u of where) {
        // Before what was asked and after it: programs differ in where they
        // look, and either place is good enough.
        for (const put of [(x: string[]) => [...u.args, ...x], (x: string[]) => [...x, ...u.args]]) {
          const room = await ready(); const args = put(given(n, value(room)));
          const r = await use(s, args, { room, answers: u.answers }); const no = rejectsOption(r.all, n);
          const it = { n, ...(no ? { no } : {}), args, r, room, plain: u.args, answers: u.answers };
          if (!last || last.no && !no || !no && last.r.code !== 0 && r.code === 0) last = it;
          if (!no && r.code === 0) break;
          if (u.args.length === 0) break;
        }
        if (last && !last.no && last.r.code === 0) break;
      }
      if (last) tried.push(last);
    }
    for (const t of tried) {
      if (t.no) out.push(saw('option_does_not_work', s, t.args, `The help names ${t.n}, and the program does not know it: "${t.no}".`, 'Make the option work, or take it out of the help.', { control: t.n, measured: { said: t.no } }));
      else out.push(...judge(t.args, t.r, `it was given ${t.n}`, { control: t.n }, [SECRET]).filter((x) => x.kind !== 'wrong_plural' && x.kind !== 'hangs'));
    }
    const good = tried.filter((t) => !t.no && t.r.code === 0);
    const t = good.find((x) => x.n === name) ?? good[0];
    if (!t) return out;
    const what = o.names.join(' ');
    if (SECRETIVE.test(`${what} ${o.value ?? ''}`) && o.value !== undefined && t.r.all.includes(SECRET)) out.push(saw('secret_shown', s, t.args, `The program prints the value given to ${t.n} back in full.`, 'Never print a secret, or show only its last few characters.', { control: t.n }));
    // One option under two names has to be one option.
    const [a, b] = good;
    if (a && b && a.plain === b.plain && !/version/i.test(what)) {
      const again = await use(s, a.args, { room: await ready(), answers: a.answers });
      const clean = (r: Ran) => r.all.replaceAll(a.room.home, '~').replaceAll(b.room.home, '~').replace(/\/af-terminal-\w+-\w+/g, '');
      if (same(clean(a.r), clean(again).replace(/af-terminal-home-\w+/g, '')) && !same(clean(a.r), clean(b.r))) out.push(saw('alias_differs', s, b.args, `${a.n} and ${b.n} are the same option in the help and do different things.`, 'Give both names to one option.', { control: `${a.n}, ${b.n}`, reproduction: [`Run ${invocation(s, a.args)}`, `Run ${invocation(s, b.args)}`, 'Compare what they print'] }));
    }
    const plain = await use(s, t.plain, { room: await ready(), answers: t.answers });
    const rows = (r: Ran) => strip(r.stdout).split('\n').filter((l) => l.trim());
    // A command that only writes something down may take no notice of how
    // things should be shown.
    const shown = commands.length === 0 || (lister ? t.plain[0] === lister.name : READS.has(t.plain[0] ?? ''));
    const promises = (kind: 'option_ignored' | 'output_not_as_promised' | 'wrong_order', args: readonly string[], detail: string, fix: string, control = t.n) => { if (shown) out.push(saw(kind, s, args, detail, fix, { control })); };
    const jsonOf = (args: readonly string[], r: Ran, control: string) => {
      if (r.code === 0 && r.stdout.trim() && parseJSON(r.stdout) === undefined) promises('output_not_as_promised', args, `${control} should print JSON, and what it prints cannot be read as JSON. It begins "${rows(r)[0]?.trim().slice(0, 80) ?? ''}".`, 'Print only JSON on the standard output, and everything else on standard error.', control);
    };
    if (/--json\b/.test(what) && o.value === undefined) jsonOf(t.args, t.r, t.n);
    if (/--version\b/.test(what) && !/\d/.test(t.r.all)) promises('output_not_as_promised', t.args, `${t.n} prints no version. It says "${questionOf(t.r.all)}".`, 'Print the version.');
    if (/--version\b/.test(what)) { const own = /^\W*[\w-]+:?\s+v?(\d+\.\d+(?:\.\d+)?)\b/.exec(k.helpText.trimStart())?.[1]; const got = /\d+\.\d+(?:\.\d+)?/.exec(strip(t.r.all))?.[0]; if (own && got && own !== got) out.push(saw('output_not_as_promised', s, t.args, `${t.n} says ${got} and the help says ${own}.`, 'Read the version from one place.', { control: t.n })); }
    if (o.choices.length > 1) for (const c of o.choices.slice(0, 8)) {
      const args = t.args.map((x) => (x === value(t.room) ? c : x === `${t.n}=${value(t.room)}` ? `${t.n}=${c}` : x));
      const r = await use(s, args, { room: await ready(), answers: t.answers });
      const control = `${t.n} ${c}`;
      const no = strip(r.all).split('\n').find((l) => l.includes(c) && /\b(?:unknown|unsupported|invalid|unrecogni[sz]ed|not supported|not implemented)\b/i.test(l));
      if (r.code !== 0 && no) { out.push(saw('option_does_not_work', s, args, `The help offers ${c} for ${t.n}, and the program refuses it: "${no.trim().slice(0, 160)}".`, 'Accept every value the help names.', { control, measured: { said: no.trim().slice(0, 160) } })); continue; }
      out.push(...judge(args, r, `it was given ${control}`, { control }).filter((x) => x.kind === 'crashed' || x.kind === 'raw_value_shown' || x.kind === 'raw_error'));
      if (c === 'json') jsonOf(args, r, control);
      if (/--(?:sort|sort-by|order|order-by)\b/.test(what) && r.code === 0) { const column = sortedAsText(r.stdout); if (column) promises('wrong_order', args, `${control} sorts numbers as if they were words: ${column.slice(0, 6).join(', ')}.`, 'Sort numbers by their value.', control); }
    }
    if (o.value !== undefined && /--(?:limit|max|top|count|head|last|max-count)\b|^-n\b/.test(what) && value(t.room) === '1' && plain.code === 0 && rows(plain).length >= 3 && rows(t.r).length >= rows(plain).length && same(t.r.stdout, plain.stdout)) promises('option_ignored', t.args, `${t.n} 1 changes nothing: the program prints the same ${rows(plain).length} lines with it and without it.`, 'Apply the limit.');
    if (/--(?:reverse|desc|descending)\b/.test(what) && plain.code === 0 && new Set(rows(plain)).size >= 3 && same(t.r.stdout, plain.stdout)) promises('option_ignored', t.args, `${t.n} changes nothing: the lines come in the same order with it and without it.`, 'Apply the order.');
    if (/--(?:output|out|outfile|output-file)\b/.test(what) && o.value !== undefined && o.choices.length === 0) { const f = value(t.room); if (f.startsWith(t.room.home) && !existsSync(f)) promises('option_ignored', t.args, `${t.n} names a file to write to, and the program ended with status 0 without writing it.`, 'Write the file, or say why it could not be written.'); }
    if (o.value !== undefined && name.startsWith('--') && t.n === name && t.args.includes(name) && plain.code === 0 && !same(t.r.stdout, plain.stdout)) {
      const at = t.args.indexOf(name); const args = [...t.args.slice(0, at), `${name}=${t.args[at + 1]}`, ...t.args.slice(at + 2)]; const r = await use(s, args, { room: await ready(), answers: t.answers });
      if (r.code === 0 && same(r.all, plain.all)) promises('option_ignored', args, `${name} works with a space before its value, and is ignored without a word with an equals sign.`, 'Accept both, or refuse the one that is not known.', `${name}=`);
    }
    // A number is asked for and a word is given.
    if (o.value !== undefined && value(t.room) === '1') {
      const args = t.args.map((x) => (x === '1' ? 'abc' : x === `${t.n}=1` ? `${t.n}=abc` : x)); const r = await use(s, args, { room: await ready(), answers: t.answers });
      const seen = judge(args, r, `${t.n} was given a word where it needs a number`, { control: t.n }, ['abc']);
      out.push(...seen);
      if (seen.length === 0 && r.code === 0 && !admits(r.all, plain.all)) out.push(saw('bad_value_accepted', s, args, `${t.n} needs a number. Given the word abc, the program ended with status 0 and said nothing about it.`, 'Refuse a value that is not a number, and name the option.', { control: t.n }));
    }
    if (t.r.stdout.length > 4_000 && usualText.length <= 4_000) {
      const r = await use(s, t.args, { room: await ready(), answers: t.answers, stopReading: true });
      out.push(...look(s, t.args, r, { did: 'the program reading its output stopped early', usual: t.r.all, cut: true, more: { reproduction: [`Run ${invocation(s, t.args)} | head -1`] } }).filter((x) => x.kind === 'crashed' || x.kind === 'raw_error'));
    }
    if (/--no-colou?r\b/.test(what)) {
      const room = await ready(); const p = await openScreen(s, t.args, WIDE, { room });
      try { await playThrough(p, t.answers); if (colours(p.raw())) promises('option_ignored', t.args, `${t.n} is given and the output still has colours in it.`, 'Leave the colours out when they are not wanted.'); } finally { await p.close(); }
    }
    return out;
  }

  /** Types the answers one by one, each after its question. */
  async function playThrough(p: Pty, list: readonly string[], until = list.length, wait = true): Promise<void> {
    await p.settle(5_000); let read = 0;
    for (const [n, a] of list.slice(0, until).entries()) {
      if (p.exited()) return;
      const all = p.everything(); const since = all.slice(read);
      if (refusesAnswer(since, a) !== undefined || !sameQuestion(k.asked[n]?.question, since)) return;
      read = all.length; await p.type(`${a}\r`);
    }
    if (wait && until >= list.length) await p.waitExit(15_000);
  }

  function valueChecks(): void {
    const words = declared || (commands.length > 0 && s.rest[0] && !s.rest[0].startsWith('-')) ? 1 : 0;
    D.forEach((value, i) => {
      if (i < words || value.startsWith('-')) return;
      const isFile = /[./\\]/.test(value) || existsAt(value);
      const placeholder = required(declared?.args ?? '')[i - words] ?? '';
      const numeric = /^-?\d+(?:\.\d+)?$/.test(value) && (NUMBER.test(placeholder) || D[i - 1]?.startsWith('-') === true && NUMBER.test(D[i - 1]!.replace(/-/g, ' ')));
      const swap = (v: string) => D.map((x, j) => (j === i ? v : x));
      const odd = (what: string, v: string, then?: (r: Ran, args: readonly string[]) => TerminalObservation[]) => check(`${what} for ${value.slice(0, 30)}`, async () => {
        const args = swap(v); const r = await use(s, args, { answers });
        const seen = judge(args, r, `it was given ${what}`, { control: value.slice(0, 40) }, [v]);
        return seen.length > 0 ? seen : then?.(r, args) ?? [];
      });
      if (isFile && existsAt(value)) {
        odd('a file that does not exist', 'af-no-such-file.txt', (r, args) => (r.code === 0 && !admits(r.all, usualText) ? [saw('missing_ignored', s, args, `The file does not exist, and the program ended with status 0 and ${r.all.trim() ? `said "${questionOf(r.all)}"` : 'said nothing'}.`, 'Say that the file could not be read, and end with a status other than 0.')] : onStdout(r, args)));
        lastLine(value, swap);
        odd('a directory in place of a file', '.');
        check(`an empty file for ${value}`, async () => { const room = await s.place.room(); await writeFile(join(room.cwd, 'af-empty.txt'), ''); const args = swap('af-empty.txt'); return judge(args, await use(s, args, { room, answers }), 'it was given an empty file'); });
        return;
      }
      if (isFile) return;
      odd('letters from other languages', numeric ? '٣' : FOREIGN, (r, args) => {
        const bad = strip(usualText).includes(value) && !numeric ? mangled(FOREIGN, r.all) : undefined;
        return bad ? [saw('text_mangled', s, args, `Text in another language came back damaged: "${bad}".`, 'Read and write text as UTF-8, and measure it in characters.', { measured: { said: bad } })] : [];
      });
      if (/^\d{4}-\d\d-\d\d$/.test(value)) odd('a day that does not exist', '2026-13-45', (r, args) => (r.code === 0 && !admits(r.all, usualText) ? [saw('bad_value_accepted', s, args, 'The program took 2026-13-45, a day that does not exist, and said nothing about it.', 'Refuse a day that does not exist.')] : []));
      odd('a very long value', numeric ? '9'.repeat(400) : LONG);
      odd('an empty value', '');
      if (numeric) odd('a word where a number belongs', 'abc', (r, args) => (r.code === 0 && !admits(r.all, usualText) ? [saw('bad_value_accepted', s, args, 'A number belongs here. Given the word abc, the program ended with status 0 and said nothing about it.', 'Refuse what is not a number.')] : []));
    });
    k.asked.forEach((q, i) => {
      const told = q.question.slice(0, 80); const more = { control: told };
      const swap = (v: string) => answers.map((x, j) => (j === i ? v : x));
      const how = (v: string) => ({ ...more, reproduction: [`Run ${invocation(s, D)}`, `Answer "${told}" with ${v === '' ? 'Enter alone' : `"${v.length > 40 ? `${v.slice(0, 30)}...` : v}"`}`] });
      const ask = (v: string) => use(s, D, { answers: swap(v), asked: k.asked });
      if (dangerous(q.question)) { refused.push(`other answers to "${told}"`); return; }
      const odd = (what: string, v: string, then?: (r: Ran) => TerminalObservation[]) => check(`${what} as the answer to "${told}"`, async () => {
        const r = await ask(v); if (r.stopped) return [];
        const seen = judge(D, r, `"${told}" was answered with ${what}`, how(v), [v]);
        return seen.length > 0 ? seen : then?.(r) ?? [];
      });
      if (!YESNO.test(q.question)) check(`how a wrong answer to "${told}" is refused`, async () => {
        const r = await ask('??'); const after = strip(r.all).split(q.question.trim().slice(0, 30))[1] ?? '';
        const no = after.split('\n').map((l) => l.trim()).find((l) => /^\W*(?:invalid|bad|wrong|incorrect)(?: (?:input|value|entry|answer|data|format))?\W*$/i.test(l));
        return no ? [saw('refusal_says_nothing', s, D, `"${told}" turns down an answer with only "${no}", and nothing says what it wants.`, 'Say what a right answer looks like, with an example.', how('??'))] : [];
      });
      // The end of the input, which is Ctrl-D, or a script with too few lines.
      check(`the input ending at "${told}"`, async () => look(s, D, await use(s, D, { answers: answers.slice(0, i) }), { did: `its input ended at "${told}"`, usual: usualText, more: { ...more, reproduction: [`Run ${invocation(s, D)}`, `Press Ctrl-D at "${told}"`] } }));
      const yes = YESNO.exec(q.question);
      if (yes) {
        check(`what counts as yes to "${told}"`, async () => {
          const [y, n, other, whole, upper, enter] = await Promise.all(['y', 'n', 'maybe', 'yes', 'Y', ''].map(ask));
          if ([y, n, other, whole, upper, enter].some((r) => !r || r.stopped || r.timedOut) || same(y!.all, n!.all)) return [];
          const out: TerminalObservation[] = [];
          if (same(other!.all, y!.all, k.moving)) out.push(saw('unclear_answer_accepted', s, D, `"${told}" was answered with maybe, and the program took it for yes.`, 'Take only y and yes for yes, and ask again otherwise.', how('maybe')));
          for (const [v, r] of [['yes', whole!], ['Y', upper!]] as const) if (same(r.all, n!.all, k.moving)) out.push(saw('answer_misread', s, D, `"${told}" was answered with ${v}, and the program took it for no.`, 'Accept y and yes in small and capital letters.', how(v)));
          const capital = /^Y/.test(yes[1]!) && !/^N/.test(yes[2]!) ? y! : /^N/.test(yes[2]!) && !/^Y/.test(yes[1]!) ? n! : undefined;
          if (capital && !same(enter!.all, capital.all, k.moving) && same(enter!.all, (capital === y ? n! : y!).all, k.moving)) out.push(saw('default_answer_wrong', s, D, `"${told}" shows ${capital === y ? 'yes' : 'no'} as what Enter means, and Enter does the opposite.`, 'Make Enter do what the capital letter says.', how('')));
          return out;
        });
        return;
      }
      if (SECRETIVE.test(q.question)) {
        check(`whether "${told}" is shown`, async () => {
          const room = await s.place.room(); const p = await openScreen(s, D, WIDE, { room }); const out: TerminalObservation[] = [];
          try {
            await playThrough(p, answers, i);
            if (p.exited() || !SECRETIVE.test(questionOf(p.everything()))) return [];
            await p.type(SECRET);
            const shown = p.everything().includes(SECRET);
            if (shown) out.push(saw('secret_shown', s, D, `What is typed at "${told}" stands on the screen for anybody to read.`, 'Turn off echo while a secret is typed.', how('a password')));
            await p.type('\r');
            for (const [n, a] of answers.slice(i + 1).entries()) { const now = p.everything(); if (p.exited() || refusesAnswer(now, a) !== undefined || !sameQuestion(k.asked[i + 1 + n]?.question, now)) break; await p.type(`${SECRETIVE.test(questionOf(now)) ? SECRET : a}\r`); }
            await p.waitExit(2_000);
            if (!shown && p.everything().includes(SECRET)) out.push(saw('secret_shown', s, D, `The program prints back the secret that was given at "${told}".`, 'Never print a secret.', how('a password')));
          } finally { await p.close(); }
          return out;
        });
        check(`whether the answer to "${told}" is printed`, async () => { const r = await ask(SECRET); return r.stdout.includes(SECRET) || r.stderr.includes(SECRET) ? [saw('secret_shown', s, D, `The program prints back the secret that was given at "${told}".`, 'Never print a secret.', how('a password'))] : []; });
        return;
      }
      const fallback = DEFAULT.exec(q.question)?.[1]?.trim();
      if (fallback && !/[/|,]|\be\.?g|\bfor example|yyyy|optional|required|\d+\s*(?:-|to)\s*\d+/i.test(fallback)) check(`Enter alone at "${told}"`, async () => {
        const [enter, typed] = [await ask(''), await ask(fallback)];
        if (typed.code !== 0 || saysError(typed.all, usualText) || same(enter.all, typed.all, k.moving)) return judge(D, enter, `"${told}" was answered with Enter alone`, how(''));
        return [saw('default_answer_wrong', s, D, `"${told}" shows ${fallback} as what Enter means, and Enter does not do what typing ${fallback} does.`, 'Use the value that is shown.', how(''))];
      });
      else odd('Enter alone', '');
      const number = /^-?\d+(?:\.\d+)?$/.test(q.answer) && NUMBER.test(q.question.replace(/[[(][^\])]*[\])]/g, '')) || /^\d+$/.test(q.answer) && /\b(?:choose|choice|pick|select|option)\b/i.test(q.question);
      if (number || /^-?\d+(?:\.\d+)?$/.test(q.answer)) {
        odd('a word', 'abc', (r) => (number && r.code === 0 && !admits(r.all, usualText) && !asksAgain(r, q.question) ? [saw('bad_value_accepted', s, D, `"${told}" was answered with the word abc, and the program carried on without a word about it.`, 'Ask again when the answer is not a number.', how('abc'))] : []));
        if (/\b(?:amount|price|cost|total)\b/i.test(q.question) && strip(usualText).includes(q.answer)) odd('an amount with a comma', '1,200', (r) => (r.code === 0 && !asksAgain(r, q.question) && !admits(r.all, usualText) && !/1[,.\s'\u00a0]?200/.test(r.all) ? [saw('typed_is_changed', s, D, `"${told}" was answered with 1,200, and the program carried on with another amount.`, 'Read the comma, or say how an amount is written.', how('1,200'))] : []));
        const range = /(?<![\d-])(\d{1,6})\s*(?:-|to|\u2013|\.\.)\s*(\d{1,6})(?![\d-])/.exec(q.question); const counts = /\bhow many|\bage\b|\bquantity\b|\bqty\b/i.test(q.question);
        const taken = (v: string, because: string) => (r: Ran) => (r.code === 0 && !admits(r.all, usualText) && !asksAgain(r, q.question) ? [saw('bad_value_accepted', s, D, `"${told}" was answered with ${v}, ${because}, and the program carried on without a word about it.`, 'Ask again when the number cannot be right.', how(v))] : []);
        odd('a number below zero', '-99999', range || counts ? taken('-99999', 'which cannot be right') : undefined);
        if (range) odd('a number past the end of its range', String(Number(range[2]) + 1), taken(String(Number(range[2]) + 1), `though it says ${range[0]}`)); else odd('zero', '0');
      } else {
        odd('letters from other languages', FOREIGN, (r) => { const bad = strip(usualText).includes(q.answer) ? mangled(FOREIGN, r.all) : undefined; return bad ? [saw('text_mangled', s, D, `Text in another language came back damaged: "${bad}".`, 'Read and write text as UTF-8, and measure it in characters.', { ...how(FOREIGN), measured: { said: bad } })] : []; });
        odd('a very long line', LONG);
        if (/^\d{4}-\d\d-\d\d$/.test(q.answer)) odd('a day that does not exist', '2026-13-45', (r) => (r.code === 0 && !admits(r.all, usualText) && !asksAgain(r, q.question) ? [saw('bad_value_accepted', s, D, `"${told}" was answered with 2026-13-45, a day that does not exist, and the program carried on.`, 'Ask again when the day does not exist.', how('2026-13-45'))] : []));
      }
    });
  }
  function onStdout(r: Ran, args: readonly string[]): TerminalObservation[] {
    return r.code !== 0 && !r.stderr.trim() && saysError(r.stdout, usualText) ? [saw('error_on_stdout', s, args, 'The error is printed on the standard output, so it ends up in the file or program the output is sent to.', 'Print errors on standard error.')] : [];
  }
  /** Many editors and most programs write no line break after the last line. */
  function lastLine(value: string, swap: (v: string) => string[]): void {
    check(`the last line of ${value}`, async () => {
      const room = await s.place.room(); const text = await readFile(resolve(s.cwd, value)); const whole = text.toString('utf8');
      if (!whole.endsWith('\n') || whole.includes('\u0000') || whole.trimEnd().split('\n').length < 2 || text.length > 5_000_000) return [];
      const few = whole.split('\n').slice(0, 3).join('\n'); const args = swap('af-lines.txt'); const told = async (t: string) => { await writeFile(join(room.cwd, 'af-lines.txt'), t); return use(s, args, { room, answers }); };
      const [ended, open] = [await told(`${few}\n`), await told(few)];
      return ended.code === 0 && open.code === 0 && !same(ended.all, open.all) && same(ended.all, (await told(`${few}\n`)).all) ? [saw('last_line_lost', s, args, 'The same file gives another result when its last line has no line break at the end, so that line is not read like the others.', 'Read the last line whether or not a line break follows it.', { reproduction: [`Take the line break off the end of ${value}`, `Run ${invocation(s, D)}`] })] : [];
    });
  }
  function asksAgain(r: Ran, question: string): boolean { return strip(r.all).split(question.slice(0, 20)).length > 2; }
  function existsAt(value: string): boolean { try { return statSync(resolve(s.cwd, value)).isFile(); } catch { return false; } }

  /** The same command on a screen, in a pipe and in a small window. What only
   *  shows things is looked at as well, with something in it to show. */
  function terminalChecks(): void {
    const scenes: { args: readonly string[]; answers: readonly string[]; seeded: boolean }[] = [...(usual ? [{ args: D, answers, seeded: false }] : []),
      ...safe.filter((c) => c !== declared && READS.has(c.name) && required(c.args).length === 0).slice(0, 12).map((c) => ({ args: [c.name], answers: [], seeded: true })), ...(help ? [{ args: ['--help'], answers: [], seeded: false }] : [])];
    for (const c of scenes) {
      const line = invocation(s, c.args); const as = c.args === D ? '' : ` of ${line}`;
      const room = async () => { const r = await s.place.room(); if (c.seeded) await seed(r, ['alpha one', 'bravo two', LONG_TITLE]); return r; };
      const onScreen = async <T>(size: Size, env: Record<string, string>, act: (p: Pty) => Promise<T>): Promise<T> => {
        const p = await openScreen(s, c.args, size, { room: await room(), env });
        try { return await act(p); } finally { await p.close(); }
      };
      check(`the output${as} given to another program`, async () => {
        const r = await use(s, c.args, { answers: c.answers, room: await room() }); const esc = escapes(r.all);
        return esc ? [saw('escapes_when_piped', s, c.args, `The output has codes meant for a screen in it (${esc}) when it goes to a file or another program.`, 'Leave out colours and cursor moves when the output is not a terminal.', { reproduction: [`Run ${line} | cat -v`], measured: { code: esc } })] : [];
      });
      // A few lines are read before anybody can stop reading them.
      check(`a reader${as} that stops early`, async () => {
        const at = await room(); const whole = await use(s, c.args, { answers: c.answers, room: at }); if (whole.stdout.length < 4_000) return [];
        const r = await use(s, c.args, { answers: c.answers, stopReading: true, room: await room() });
        return look(s, c.args, r, { did: 'the program reading its output stopped early', usual: whole.all, cut: true, more: { reproduction: [`Run ${line} | head -1`] } }).filter((o) => o.kind === 'crashed' || o.kind === 'raw_error');
      });
      check(`NO_COLOR${as}`, async () => {
        const drawn = (env: Record<string, string>) => onScreen(WIDE, env, async (p) => { await playThrough(p, c.answers); return colours(p.raw()); });
        const [with_, without] = [await drawn({}), await drawn({ NO_COLOR: '1' })];
        return with_ && without ? [saw('no_color_ignored', s, c.args, `NO_COLOR is set and the program still prints colours (${without}).`, 'Print no colours when NO_COLOR is set.', { reproduction: [`Run NO_COLOR=1 ${line}`] })] : [];
      });
      check(`a narrow window${as}`, async () => {
        const read = async (p: Pty) => { await playThrough(p, c.answers); return p.everything(); };
        const wide = await onScreen(WIDE, {}, read); const narrow = await onScreen(NARROW, {}, read);
        const squash = (t: string) => t.replace(/\s+/g, ''); const has = squash(narrow);
        // Moving words are left out: a clock is not text that was cut.
        const again = squash(await onScreen(WIDE, {}, read));
        const gone = [...new Set(wide.split(/\s+/).filter((w) => /^[\p{L}\p{N}][\p{L}\p{N}.,:'-]{2,}$/u.test(w)))].filter((w) => !has.includes(w) && again.includes(w));
        if (gone.length < 2 || /\u2026|\.\.\./.test(narrow)) return [];
        return [saw('text_cut', s, c.args, `In a window ${NARROW.cols} columns wide, ${gone.length} words that are there in a wide one are missing, and nothing shows that text was cut: ${gone.slice(0, 5).join(', ')}.`, 'Let long lines wrap, or show that they were cut.', { terminal: sizeName(NARROW), measured: { missing: gone.length } })];
      });
      check(`how it leaves the terminal${as}`, async () => onScreen(WIDE, {}, async (p) => {
        await playThrough(p, c.answers);
        const left = p.leftover();
        return p.exited() && left.length > 0 ? [saw('terminal_left_broken', s, c.args, `After the program ended the terminal was left with ${left.join(' and ')}.`, 'Put the terminal back the way it was on every way out.', { measured: { left: left.join(', ') } })] : [];
      }));
    }
    k.asked.slice(0, 8).forEach((q, i) => check(`Ctrl-C at "${q.question.slice(0, 60)}"`, async () => {
      const p = await openScreen(s, D, WIDE);
      try { await playThrough(p, answers, i); return p.exited() ? [] : await interrupt(p, D, `it was waiting at "${q.question.slice(0, 60)}"`, q.question.slice(0, 80)); } finally { await p.close(); }
    }));
  }

  function interrupt(p: Pty, args: readonly string[], did: string, control?: string, env: Partial<TerminalObservation> = {}): Promise<TerminalObservation[]> {
    return pressInterrupt(s, p, args, did, usualText, { ...(control ? { control } : {}), ...env });
  }

  function backendChecks(): void {
    const uses: { args: readonly string[]; answers: readonly string[] }[] = [{ args: D, answers }, ...safe.filter((c) => c !== declared && required(c.args).length === 0 && READS.has(c.name)).map((c) => ({ args: [c.name], answers: [] as string[] }))];
    const said: Record<Exclude<Mode, 'pass'>, string> = { error: 'its server answered with an error (500)', html: 'its server answered with a web page', refused: 'its server could not be reached', empty: 'its server answered with nothing', hang: 'its server never answered' };
    for (const c of safe) if (READS.has(c.name) && required(c.args).length === 1 && !ID.test(required(c.args)[0]!)) check(`${c.name} for words with an ampersand`, async () => {
      const b = await between(s.baseURL, 'pass'); const args = [c.name, 'af&be'];
      try {
        await use(s, args, { env: { AF_BASE_URL: b.url } }); const asked = b.seen.map((x) => x.path).find((x) => /[=/]af(?:&be|$)/.test(x));
        return asked && !b.seen.some((x) => /af(?:%26|%2526)be/i.test(x.path)) ? [saw('typed_is_changed', s, args, `The words af&be were asked for, and the server was asked for only the part before the &: ${asked}.`, 'Encode what a person typed before it goes into an address.', { control: c.name, measured: { asked } })] : [];
      } finally { await b.close(); }
    });
    check('no address for its server', async () => judge(D, await use(s, D, { answers, env: { AF_BASE_URL: '' } }), 'AF_BASE_URL was empty', { reproduction: [`Run AF_BASE_URL= ${invocation(s, D)}`] }));
    for (const u of uses) for (const mode of ['error', 'refused', 'html', 'empty', 'hang'] as const) check(`${invocation(s, u.args)} when ${said[mode]}`, async () => {
      const b = await between(s.baseURL, mode); const did = said[mode]; const more = { condition: mode === 'error' ? 'api_error' : mode === 'hang' ? 'api_hang' : mode === 'refused' ? 'offline' : 'bad_answer', reproduction: [`Make the server at AF_BASE_URL ${({ error: 'answer 500', html: 'answer with an HTML page', refused: 'refuse connections', empty: 'answer 200 with an empty body', hang: 'accept and never answer' })[mode]}`, `Run ${invocation(s, u.args)}`] };
      try {
        const env = { AF_BASE_URL: b.url };
        if (mode === 'hang') {
          const p = await openScreen(s, u.args, WIDE, { env });
          try {
            await playThrough(p, u.answers, u.answers.length, false);
            await p.until(() => b.seen.length > 0, 15_000);
            if (p.exited() || b.seen.length === 0) return [];
            const out = await interrupt(p, u.args, 'it was waiting for its server', undefined, { condition: 'api_hang' });
            const slow = await use(s, u.args, { answers: u.answers, env, maxMs: 32_000 });
            if (slow.timedOut) out.push(saw('no_timeout', s, u.args, 'The server never answered, and the program was still waiting after 32 seconds.', 'Give up after a while and say so.', { ...more, measured: { waitedMs: 32_000 } }));
            else out.push(...failed(u.args, slow, did, more));
            return out;
          } finally { await p.close(); }
        }
        const r = await use(s, u.args, { answers: u.answers, env });
        if (mode !== 'refused' && b.seen.length === 0) return [];
        if (b.seen.length > 20) return [saw('request_storm', s, u.args, `The program asked its server ${b.seen.length} times in ${Math.round(r.ms / 1_000)} seconds when ${did}.`, 'Wait longer after each failure, and give up after a few.', { ...more, measured: { requests: b.seen.length } })];
        // Without the server it may not have needed it at all.
        if (mode === 'refused') { const pass = await between(s.baseURL, 'pass'); try { await use(s, u.args, { answers: u.answers, env: { AF_BASE_URL: pass.url } }); if (pass.seen.length === 0) return []; } finally { await pass.close(); } }
        return failed(u.args, r, did, more);
      } finally { await b.close(); }
    });
  }
  function failed(args: readonly string[], r: Ran, did: string, more: Partial<TerminalObservation>): TerminalObservation[] {
    const seen = look(s, args, r, { did, usual: usualText, more });
    if (seen.some((o) => o.kind !== 'wrong_plural')) return seen;
    if (r.code !== 0 && !r.all.trim()) return [saw('silent_failure', s, args, `The program ended with status ${r.code ?? r.signal} and said nothing when ${did}.`, 'Say what went wrong.', more)];
    if (!admits(r.all, usualText)) {
      const last = questionOf(r.all);
      if (r.code === 0) return [saw('failure_hidden', s, args, `The program ended with status 0 and ${last ? `said "${last.slice(0, 120)}"` : 'said nothing'} when ${did}. A person is told ${saysSuccess(r.all) ? 'that it worked' : saysEmpty(r.all) ? 'that there is nothing there' : 'nothing about the failure'}.`, 'Say that it failed, and end with a status other than 0.', { ...more, measured: { status: 0 } })];
    }
    if (r.code !== 0 && !r.stderr.trim() && saysError(r.stdout, usualText)) return [saw('error_on_stdout', s, args, `The error is printed on the standard output when ${did}, so it ends up in the file or program the output is sent to.`, 'Print errors on standard error.', more)];
    return seen;
  }

  function keepingChecks(): void {
    const add = adder!; const one = required(add.args)[0]!; if (NUMBER.test(one)) return;
    if (lister) for (const [what, text] of [['plain words', 'pick green apples'], ['letters from other languages', FOREIGN], ['commas and quotes', 'milk, "whole" | 2; it\'s'], ['a line break', 'first line\nsecond line'], ['a word that looks like an option', 'extra --y=z']] as const) check(`keeping ${what}`, async () => {
      const room = await s.place.room(); const made = [add.name, text]; const a = await use(s, made, { room });
      const seen = judge(made, a, `it was given ${what}`, { control: add.name }, [text]);
      if (seen.length > 0 || a.code !== 0 || saysError(a.all)) return seen;
      const r = await use(s, [lister.name], { room });
      const later = judge([lister.name], r, `${what} had been added`, { control: lister.name }, [text]);
      if (later.length > 0) return later;
      const more = { control: lister.name, reproduction: [`Run ${invocation(s, made)}`, `Run ${invocation(s, [lister.name])}`] };
      const squash = (t: string) => t.replace(/\s+/g, ' '); const shown = squash(strip(r.all));
      if (shown.includes(squash(text)) || r.code !== 0 || /\\n/.test(r.all) && text.includes('\n')) return [];
      const bad = mangled(text, r.all);
      if (bad) return [saw('text_mangled', s, made, `Text in another language came back damaged: "${bad}".`, 'Read and write text as UTF-8, and measure it in characters.', more)];
      // Shown shorter on purpose is not lost.
      if (/\u2026|\.\.\./.test(shown)) return [];
      if (text.includes('\n')) return [];
      const start = /[\p{L}\p{N}]+/u.exec(text)![0];
      return new RegExp(`(?<![\\p{L}\\p{N}])${start}(?![\\p{L}\\p{N}])`, 'u').test(shown)
        ? [saw('typed_is_changed', s, made, `"${text}" was added, and ${lister.name} shows something else: "${strip(r.all).split('\n').find((l) => l.includes(start))?.trim().slice(0, 120) ?? ''}".`, 'Keep what was typed exactly as it was.', more)]
        : [saw('not_kept', s, made, `"${text}" was added with status 0, and ${lister.name} does not show it.`, 'Keep it, or say that it was not kept.', more)];
    });
    if (lister) check(`what ${lister.name} counts`, async () => {
      const room = await s.place.room(); if (!await seed(room)) return [];
      const r = await use(s, [lister.name], { room }); const all = strip(r.stdout).split('\n');
      const rows = ['alpha one', 'bravo two', 'charlie three'].map((t) => all.filter((l) => l.includes(t)).length); if (rows.some((n) => n !== 1)) return [];
      const line = all.find((l) => !/alpha|bravo|charlie/.test(l) && /^\W*(?:total:?\s+|showing\s+)?\d+ [a-z]+(?: in total| total| saved)?\W*$/i.test(l)); const n = line && /\d+/.exec(line)![0];
      return n && n !== '3' ? [saw('count_wrong', s, [lister.name], `Three things were added and all three are listed, and the program says "${line.trim()}".`, 'Count what is shown.', { control: lister.name, reproduction: ['alpha one', 'bravo two', 'charlie three'].map((t) => `Run ${invocation(s, [add.name, t])}`).concat(`Run ${invocation(s, [lister.name])}`) })] : [];
    });
    if (lister) check(`the order of ${lister.name}`, async () => {
      const room = await s.place.room(); if (!await seed(room, Array.from({ length: 11 }, (_, i) => `entry ${'abcdefghijk'[i]}`))) return [];
      const r = await use(s, [lister.name], { room });
      const ids = strip(r.stdout).split('\n').filter((l) => /entry [a-k]/.test(l)).map((l) => /\d+/.exec(l)?.[0] ?? ''); if (ids.length !== 11 || new Set(ids).size !== 11 || !ids.every((x) => /^\d{1,2}$/.test(x))) return [];
      const asText = [...ids].sort(); return ids.join() === asText.join() && ids.join() !== [...ids].sort((x, y) => Number(x) - Number(y)).join() ? [saw('wrong_order', s, [lister.name], `Numbers are sorted as if they were words: ${ids.slice(0, 5).join(', ')}.`, 'Sort numbers by their value.', { control: lister.name, reproduction: ['Add eleven things', `Run ${invocation(s, [lister.name])}`] })] : [];
    });
    check('saving where nothing can be written', async () => {
      if (process.getuid?.() === 0 || process.platform === 'win32') return [];
      const room = await s.place.room(); const files = await stored(room, () => use(s, [add.name, 'first'], { room }));
      if (files.length === 0) return [];
      for (const f of files) await chmod(f, 0o444);
      const dirs = [...new Set(files.map((f) => join(f, '..')))]; for (const d of dirs) await chmod(d, 0o555);
      try {
        const args = [add.name, 'second']; const r = await use(s, args, { room });
        const more = { reproduction: [`Run ${invocation(s, [add.name, 'first'])}`, 'Make its file and directory read only', `Run ${invocation(s, args)}`] };
        const seen = judge(args, r, 'its file could not be written', more); if (seen.length > 0) return seen;
        return r.code === 0 && !admits(r.all) ? [saw('failure_hidden', s, args, `The file could not be written, and the program said "${questionOf(r.all) || 'nothing'}" and ended with status 0.`, 'Say that it was not saved, and end with a status other than 0.', more)] : [];
      } finally { for (const d of dirs) await chmod(d, 0o755).catch(() => undefined); }
    });
    if (lister) check('a file it saved that was damaged', async () => {
      const room = await s.place.room(); const files = await stored(room, async () => { await seed(room); });
      const out: TerminalObservation[] = [];
      for (const f of files.slice(0, 2)) {
        const whole = await readFile(f); if (whole.length < 8 || !/^\s*[[{]/.test(whole.toString('utf8'))) continue;
        await writeFile(f, whole.subarray(0, Math.floor(whole.length / 2)));
        const r = await use(s, [lister.name], { room });
        const more = { control: lister.name, reproduction: [`Run ${invocation(s, [add.name, 'alpha one'])}`, 'Cut its file in half, as a full disk does', `Run ${invocation(s, [lister.name])}`] };
        const seen = judge([lister.name], r, 'its own file was damaged', more);
        out.push(...seen);
        if (seen.length === 0 && r.code === 0 && !admits(r.all)) out.push(saw('failure_hidden', s, [lister.name], `Its file is damaged, and the program said "${questionOf(r.all) || 'nothing'}" as if nothing had ever been saved.`, 'Say that the file could not be read, and leave it as it is.', more));
        await writeFile(f, whole);
      }
      return out;
    });
  }
}

/** stored is which files a run made or changed. */
async function stored(room: Room, act: () => Promise<unknown>): Promise<string[]> {
  const list = async () => { const out = new Map<string, number>(); const walk = async (d: string, deep: number): Promise<void> => { for (const e of await readdir(d, { withFileTypes: true }).catch(() => [])) { const f = join(d, e.name); if (e.isDirectory()) { if (deep < 6 && e.name !== 'node_modules') await walk(f, deep + 1); } else if (e.isFile()) out.set(f, (await stat(f)).mtimeMs); } }; await walk(room.home, 0); if (room.cwd !== room.home) await walk(room.cwd, 0); return out; };
  const before = await list(); await act(); const after = await list();
  return [...after].filter(([f, t]) => before.get(f) !== t && !/__pycache__|\.pyc$/.test(f)).map(([f]) => f);
}

/** pressInterrupt presses Ctrl-C the way a person does, twice if it has to. */
export async function pressInterrupt(s: Subject, p: Pty, args: readonly string[], did: string, usual: string, env: Partial<TerminalObservation> = {}): Promise<TerminalObservation[]> {
  const more = { ...env, reproduction: [`Run ${invocation(s, args)}`, `Press Ctrl-C when ${did.replace(/^it was/, 'it is')}`] };
  const had = p.everything();
  await p.send('<ctrl-c>');
  if (!await p.waitExit(3_000)) {
    await p.send('<ctrl-c>');
    if (!await p.waitExit(3_000)) return [saw('interrupt_ignored', s, args, `Ctrl-C was pressed twice when ${did}, and the program was still running three seconds later.`, 'End when Ctrl-C is pressed.', more)];
  }
  const said = p.everything().slice(had.length > p.everything().length ? 0 : had.length);
  const e = p.exited()!; const out = look(s, args, { all: said, code: e.code, signal: null, timedOut: false, flooded: false }, { did: 'Ctrl-C was pressed', more, usual, cut: true });
  const left = p.leftover();
  if (left.length > 0) out.push(saw('terminal_left_broken', s, args, `After Ctrl-C the terminal was left with ${left.join(' and ')}.`, 'Put the terminal back the way it was on every way out.', { ...more, measured: { left: left.join(', ') } }));
  if (e.code === 0 && !e.signal) out.push(saw('interrupted_as_success', s, args, 'The program was stopped with Ctrl-C and ended with status 0, so a script goes on as if it had finished.', 'End with status 130 when Ctrl-C stops the work.', { ...more, measured: { status: 0 } }));
  return out;
}

/** sortedAsText finds a column of whole numbers whose order is that of words
 *  and not that of numbers. */
export function sortedAsText(text: string): string[] | undefined {
  const rows = strip(text).split('\n').filter((l) => l.trim()).map((l) => [...l.matchAll(/(?<![\w.:/-])\d+(?![\w.:/-])/g)].map((m) => m[0]));
  for (let i = 0; i < 4; i++) {
    const column = rows.filter((r) => r.length > i).map((r) => r[i]!); if (new Set(column).size < 5 || column.length < rows.length - 3) continue;
    const words = [...column].sort(); const numbers = [...column].sort((a, b) => Number(a) - Number(b));
    for (const way of [words, [...words].reverse()]) if (way.join() === column.join() && numbers.join() !== column.join() && [...numbers].reverse().join() !== column.join()) return column;
  }
  return undefined;
}
