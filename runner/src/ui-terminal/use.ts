// What every check is given: the program, how it is normally used, somewhere to
// run it, and one way to look at whatever it answered.

import { FATAL_SIGNALS, follows, internals, plural, rawValue, saysError, stackTrace } from './judge.ts';
import type { Help } from './map.ts';
import type { Place, Room } from './place.ts';
import { refusesAnswer, refusesLine } from './guard.ts';
import { openPty, runPiped, type PipedOptions, type Pty, type Ran, type Size } from './session.ts';
import { redact, strip } from './quote.ts';
import type { TerminalKind, TerminalObservation } from './types.ts';

export interface Asked { readonly question: string; readonly answer: string }
export interface Subject {
  readonly name: string;
  readonly command: string;
  /** base is the part of the arguments that names the program. */
  readonly base: readonly string[];
  readonly rest: readonly string[];
  readonly answers: readonly string[];
  readonly expect: readonly string[];
  readonly screen?: Size;
  readonly place: Place;
  readonly baseURL: string;
  /** cwd is where its files really are, to tell a path from any other word. */
  readonly cwd: string;
  /** gate is the address the program is given for its server. */
  readonly gate: string;
  /** says is what the program's help tells about a command line. */
  readonly says: (args: readonly string[]) => string;
  /** until is when everything has to be over. */
  readonly until: number;
}
/** Refused is a try that was not made, and why. */
export class Refused extends Error {}
/** OutOfTime is a try there was no time for. */
export class OutOfTime extends Error {}
/** What was learned by using it once the way the manifest says. */
export interface Known {
  readonly help?: Help;
  readonly helpText: string;
  /** help of one command, by its name. */
  readonly commandHelp: ReadonlyMap<string, Help>;
  /** usual is what the declared use printed, and absent when it is not repeated. */
  readonly usual?: Ran;
  readonly moving: ReadonlySet<number>;
  readonly asked: readonly Asked[];
  readonly calls: boolean;
  /** declared are the commands that some workflow of this program uses. */
  readonly declared: ReadonlySet<string>;
}
export interface Check {
  readonly name: string;
  readonly run: () => Promise<readonly TerminalObservation[]>;
}

export const MAX_MS = 15_000;
/** A made up secret. It is looked for in what the program shows. */
export const SECRET = 'Corr3ct-Horse-7291';
export const FOREIGN = 'Zoë Ærø 山田 café';
/** What the inspection types and gives by itself. None of it is a program's word. */
export const LONG = `long ${'abcdefghij '.repeat(450)}end`;

const quote = (raw: string) => { const a = redact(raw); return (/^[\w@%+=:,./-]+$/.test(a) ? a : `'${a.length > 60 ? `${a.slice(0, 40)}...` : a}'`); };
/** invocation is what a person would type. */
export function invocation(s: Subject, args: readonly string[]): string {
  return [s.command.split(/[\\/]/).at(-1)!, ...s.base, ...args].map(quote).join(' ');
}

export interface UseOptions extends Partial<PipedOptions> { readonly room?: Room; readonly env?: Readonly<Record<string, string>>; readonly ours?: readonly string[];
  /** asked are the questions of the declared use. An answer is for its own
   *  question: when another one comes, the input ends there. */
  readonly asked?: readonly Asked[] }

export const questionOf = (shown: string) => strip(shown).split('\n').map((l) => l.trim()).filter(Boolean).at(-1) ?? '';
/** sameQuestion compares what is asked, and not the numbers in it. */
export const sameQuestion = (was: string | undefined, shown: string): boolean => was !== undefined && questionOf(shown).replace(/\d+/g, '0').endsWith(was.replace(/\d+/g, '0'));

/** admit is asked before anything is started, by everything that starts it. */
function admit(s: Subject, args: readonly string[], ours: readonly string[] = []): void {
  if (Date.now() > s.until) throw new OutOfTime();
  const no = refusesLine({ command: s.command, base: s.base, args, says: s.says(args), ours });
  if (no) throw new Refused(`${invocation(s, args)}, because ${no}`);
}
const gate = (s: Subject, env: Readonly<Record<string, string>> = {}) => ({ AF_BASE_URL: s.gate, ...env });

/** use runs the program once, in a room of its own unless it is given one. No
 *  question is answered that the judge would not answer. */
export async function use(s: Subject, args: readonly string[], o: UseOptions = {}): Promise<Ran> {
  admit(s, args, o.ours);
  const room = o.room ?? await s.place.room();
  const { room: _, env, ours: __, asked, before, ...rest } = o;
  return runPiped(room.at({ command: s.command, args: [...s.base, ...args] }, gate(s, env)), {
    ...rest, maxMs: Math.max(1, Math.min(o.maxMs ?? MAX_MS, s.until - Date.now())),
    before: (question, answer, n) => {
      const text = strip(question);
      if (refusesAnswer(text, answer) !== undefined) return false;
      return asked && !sameQuestion(asked[n]?.question, text) ? 'end' : before?.(question, answer, n) ?? true;
    },
  });
}
/** onScreen is the same on a terminal. The caller closes it. */
export async function onScreen(s: Subject, args: readonly string[], size: Size, o: Pick<UseOptions, 'room' | 'env' | 'ours'> = {}): Promise<Pty> {
  admit(s, args, o.ours);
  const room = o.room ?? await s.place.room();
  return openPty(room.at({ command: s.command, args: [...s.base, ...args] }, gate(s, o.env)), size, s.until);
}

export function saw(kind: TerminalKind, s: Subject, args: readonly string[], detail: string, fix: string, more: Partial<TerminalObservation> = {}): TerminalObservation {
  return { kind, url: invocation(s, args), detail, fix, reproduction: [`Run ${invocation(s, args)}`], ...more };
}

export interface LookOptions {
  readonly typed?: readonly string[];
  readonly usual?: string;
  readonly more?: Partial<TerminalObservation>;
  /** did is what was special about this run, to finish "when". */
  readonly did?: string;
  /** cut is true for a run that was ended on purpose, which may not finish. */
  readonly cut?: boolean;
}
/** look is asked about every run there is: whatever else a check was after, a
 *  program must not fall over, hang, or show a person its insides. */
export function look(s: Subject, args: readonly string[], r: Pick<Ran, 'all' | 'code' | 'signal' | 'timedOut' | 'flooded'>, o: LookOptions = {}): TerminalObservation[] {
  const when = o.did ? ` when ${o.did}` : ''; const more = o.more ?? {}; const usual = o.usual ?? '';
  // First, because what a program prints without end is not worth reading.
  if (r.flooded) return [saw('asks_forever', s, args, `The program printed without end${when} and was stopped after two million characters.`, 'End when the input ends, and limit how often a question is asked again.', more)];
  if (r.timedOut && !o.cut && !follows(invocation(s, args)) && !follows(s.says(args).split('\n')[0] ?? '')) return [saw('hangs', s, args, `The program was still running after ${MAX_MS / 1_000} seconds${when}, with nothing left to read from its input.`, 'End, or say what the program is waiting for.', { ...more, measured: { waitedMs: MAX_MS } })];
  const trace = stackTrace(r.all);
  if (trace && !stackTrace(usual)) {
    return [saw('crashed', s, args, `The program fell over${when} and printed a ${trace.language} stack trace: "${trace.line}".`, 'Catch this where it happens and tell the person what went wrong in a sentence.', { ...more, measured: { trace: trace.line } })];
  }
  if (r.signal && FATAL_SIGNALS.has(r.signal)) return [saw('crashed', s, args, `The program was ended by the system${when} (${r.signal}).`, 'Find what the program did to be stopped by the system.', { ...more, measured: { signal: r.signal } })];
  const out: TerminalObservation[] = [];
  const inside = internals(r.all);
  if (inside && !internals(usual)) out.push(saw('raw_error', s, args, `The program showed a message meant for its programmer${when}: "${inside}".`, 'Say what went wrong in the words of the person using it.', { ...more, measured: { said: inside } }));
  else {
    const raw = rawValue(r.all, o.typed);
    if (raw && !rawValue(usual)) out.push(saw('raw_value_shown', s, args, `The program printed a value that was never filled in${when}: "${raw}".`, 'Check the value before it is printed.', { ...more, measured: { said: raw } }));
  }
  const said = saysError(r.all, usual);
  if (r.code === 0 && said && !o.cut) out.push(saw('wrong_exit_status', s, args, `The program reported a problem${when}, "${said}", and then ended with status 0, which tells a script that it worked.`, 'End with a status other than 0 when something went wrong.', { ...more, measured: { status: 0, said } }));
  const one = plural(r.all);
  if (one && !plural(usual)) out.push(saw('wrong_plural', s, args, `The program says "${one}".`, 'Use the singular for one.', { ...more, measured: { said: one } }));
  return out;
}
