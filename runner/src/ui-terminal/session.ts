// Running a program the ways a person can: with its output on a screen, with
// its output going to another program, and with somebody changing their mind.
//
// The driver in ../drivers/terminal.ts runs a workflow and judges it. This one
// hands back what happened and judges nothing, because the same run answers a
// different question for each check that asks for it.

import { spawn, execFileSync } from 'node:child_process';
import { ParseQueue, holdTheTail, release } from '../drivers/terminal.ts';
import { openScreen, type Screen } from '../drivers/screen.ts';
import { encodeKeys } from '../drivers/keys.ts';
import { redactScreen } from './quote.ts';

export interface Program {
  readonly command: string;
  readonly args: readonly string[];
  readonly cwd: string;
  readonly env: Readonly<Record<string, string>>;
}
export interface Size { readonly rows: number; readonly cols: number }
export const sizeName = (s: Size) => `${s.cols} by ${s.rows}`;

/** A program quiet for this long has said what it had to say for now. */
const QUIET_MS = 200;
/** How long a program may take to say anything at all to a key. */
const ANSWER_MS = 1_200;
const CEILING_MS = 5_000;
const FLOOD = 2_000_000;
const sleep = (ms: number) => new Promise<void>((r) => { setTimeout(r, ms); });

export interface PipedOptions {
  readonly answers?: readonly string[];
  /** end closes the program's input after the answers, as a script does. */
  readonly end?: boolean;
  readonly maxMs: number;
  /** interrupt sends the program Ctrl-C's signal this long after it began. */
  readonly interruptAfterMs?: number;
  /** stopReading closes the other end after the first output, as head does. */
  readonly stopReading?: boolean;
  /** before is asked with what was shown since the last answer, which is the
   *  question, and how many were answered. False stops the program, and "end"
   *  closes its input there. */
  readonly before?: (question: string, answer: string, n: number) => boolean | 'end';
}
export interface Ran {
  readonly code: number | null;
  readonly signal: string | null;
  readonly stdout: string;
  readonly stderr: string;
  /** all is both, in the order they arrived. */
  readonly all: string;
  readonly timedOut: boolean;
  readonly flooded: boolean;
  /** stopped is true when `before` said no. */
  readonly stopped: boolean;
  /** failed is why the program could not be started at all. */
  readonly failed?: string;
  readonly ms: number;
}

const live = new Set<() => void>();
/** stopAll ends every program still running, for a run that was cut short. */
export function stopAll(): void { for (const stop of [...live]) stop(); }

/** runPiped tries again when the system says that the program's file is busy:
 *  somebody was still closing it, and that says nothing about the program. */
export async function runPiped(p: Program, o: PipedOptions): Promise<Ran> {
  for (let i = 0; ; i++) { const r = await runOnce(p, o); if (i >= 20 || !/ETXTBSY/.test(r.failed ?? '')) return r; await sleep(100); }
}

function runOnce(p: Program, o: PipedOptions): Promise<Ran> {
  return new Promise((resolve) => {
    const began = Date.now(); const out: Buffer[] = []; const err: Buffer[] = []; const both: Buffer[] = [];
    let size = 0; let last = began; let timedOut = false; let flooded = false; let stopped = false; let over = false; let reading = true;
    const child = spawn(p.command, [...p.args], { cwd: p.cwd, env: { ...p.env }, stdio: ['pipe', 'pipe', 'pipe'], detached: process.platform !== 'win32' });
    const stop = (signal: NodeJS.Signals = 'SIGKILL') => {
      try { if (process.platform !== 'win32' && child.pid) process.kill(-child.pid, signal); else child.kill(signal); } catch { /* Already gone. */ }
    };
    const kill = () => stop();
    live.add(kill);
    const text = (b: Buffer[]) => Buffer.concat(b).toString('utf8');
    const finish = (code: number | null, signal: string | null, failed?: string) => {
      if (over) return;
      over = true; clearTimeout(timer); clearTimeout(early); live.delete(kill); kill();
      resolve({ code, signal, stdout: text(out), stderr: text(err), all: text(both), timedOut, flooded, stopped, ms: Date.now() - began, ...(failed ? { failed } : {}) });
    };
    const heard = (to: Buffer[]) => (chunk: Buffer) => {
      if (over) return;
      last = Date.now(); size += chunk.length;
      if (size > FLOOD) { if (!flooded) { flooded = true; kill(); } return; }
      to.push(chunk); both.push(chunk);
      if (o.stopReading && to === out && reading) { reading = false; child.stdout.destroy(); }
    };
    child.stdout.on('data', heard(out)); child.stderr.on('data', heard(err));
    // Closing the end that nobody reads is the program's own business.
    child.stdin.on('error', () => undefined); child.stdout.on('error', () => undefined);
    const timer = setTimeout(() => { timedOut = true; kill(); setTimeout(() => finish(null, null), 1_000); }, o.maxMs);
    const early = o.interruptAfterMs === undefined ? undefined : setTimeout(() => stop('SIGINT'), o.interruptAfterMs);
    child.on('error', (e) => finish(null, null, e.message));
    child.on('exit', (code, signal) => {
      // Whatever it left running in its group is stopped, and output that some
      // other holder keeps open is not waited for.
      kill(); setTimeout(() => finish(code, signal), 1_000).unref();
      child.once('close', () => finish(code, signal));
    });
    void (async () => {
      let answered = 0;
      for (const [n, answer] of (o.answers ?? []).entries()) {
        // Each answer waits for its question, or a program that throws away
        // what was typed early would look like one that ignores people.
        const from = Date.now();
        while (!over && !(last > began && Date.now() - last >= QUIET_MS) && Date.now() - from < 2_000) await sleep(20);
        if (over || child.exitCode !== null) return;
        const shown = text(both); const question = shown.slice(answered); answered = shown.length;
        const go = o.before?.(question, answer, n) ?? true;
        if (go === 'end') break;
        if (!go) { stopped = true; kill(); return; }
        last = Date.now();
        child.stdin.write(`${answer}\n`);
      }
      if (o.end !== false) child.stdin.end();
    })();
  });
}

/** What a program can leave switched on when it goes. */
export type Leftover = 'the alternate screen' | 'a hidden cursor' | 'mouse reporting' | 'bracketed paste' | 'a colour' | 'typing not shown' | 'line editing off' | 'Ctrl-C off';

const SWITCHES: readonly (readonly [Leftover, RegExp, string])[] = [
  ['the alternate screen', /\u001b\[\?(?:1049|1047|47)([hl])/g, 'h'], ['a hidden cursor', /\u001b\[\?25([hl])/g, 'l'],
  ['mouse reporting', /\u001b\[\?(?:1000|1002|1003)([hl])/g, 'h'], ['bracketed paste', /\u001b\[\?2004([hl])/g, 'h'],
];
/** leftOn reads what was switched last, from everything the program wrote. */
export function leftOn(raw: string): Leftover[] {
  // A full reset puts all of it back.
  const from = raw.slice(raw.lastIndexOf('\u001bc') + 1);
  const on = SWITCHES.filter(([, r, bad]) => [...from.matchAll(r)].at(-1)?.[1] === bad).map(([name]) => name);
  const sgr = [...from.matchAll(/\u001b\[([0-9;:]*)m/g)].at(-1);
  if (sgr && /(?:^|;)(?:[1-9]|3[0-8]|4[0-8]|9[0-7]|10[0-7])(?:$|[;:])/.test(sgr[1]!) && !/^0?$/.test(sgr[1]!)) on.push('a colour');
  return on;
}

interface Discipline { readonly echo: boolean; readonly lines: boolean; readonly signals: boolean }
/** discipline asks the system how the terminal treats typing. The program's
 *  own side is asked for by its name, which holdTheTail keeps open. */
function discipline(path: string | undefined): Discipline | undefined {
  if (!path || process.platform === 'win32') return undefined;
  try {
    const said = ` ${execFileSync('stty', [process.platform === 'darwin' ? '-f' : '-F', path, '-a'], { encoding: 'utf8', timeout: 3_000, stdio: ['ignore', 'pipe', 'ignore'] })} `;
    const on = (n: string) => new RegExp(`\\s${n}[\\s;]`).test(said);
    return { echo: on('echo'), lines: on('icanon'), signals: on('isig') };
  } catch { return undefined; }
}

export interface Pty {
  /** send types an entry in the words of ../drivers/keys.ts. */
  send(entry: string): Promise<void>;
  /** type sends text as it is, so a `<` is a `<`. */
  type(text: string): Promise<void>;
  /** slowly types one character after another, as fingers do. */
  slowly(text: string): Promise<void>;
  /** many presses one key over and over, as holding it down does. */
  many(entry: string, times: number): Promise<void>;
  settle(maxMs?: number): Promise<void>;
  /** until waits for something to be so, and answers whether it came to be. A
   *  slow machine is given the time that this program took to start, several
   *  times over, so that slowness is not taken for a fault. */
  until(so: () => boolean, ms?: number): Promise<boolean>;
  /** look is the screen with its colours and cursor, for "did that do
   *  anything": a row may be marked by its colour alone. */
  look(): string;
  screen(): string;
  everything(): string;
  raw(): string;
  alternate(): boolean;
  marked(): string | undefined;
  exited(): { readonly code: number; readonly signal: number | undefined } | undefined;
  waitExit(ms: number): Promise<boolean>;
  resize(size: Size): Promise<void>;
  leftover(): Leftover[];
  close(): Promise<void>;
}

export async function openPty(p: Program, size: Size, stopAt = Infinity): Promise<Pty> {
  const screen: Screen = await openScreen(size.rows, size.cols);
  const pty = await import('@lydell/node-pty');
  const child = pty.spawn(p.command, [...p.args], { name: p.env['TERM'] ?? 'xterm-256color', cols: size.cols, rows: size.rows, cwd: p.cwd, env: { ...p.env } });
  const tail = holdTheTail(child);
  const path = (child as unknown as { _pty?: string })._pty;
  const queue = new ParseQueue((d) => screen.write(d));
  let raw = ''; let last = 0; let exit: { code: number; signal: number | undefined } | undefined; let left: Leftover[] = []; let shut = false;
  child.onData((d: string) => {
    last = Date.now(); first ||= last - began;
    if (raw.length < FLOOD) { raw += d; queue.push(d); }
  });
  child.onExit((e: { exitCode: number; signal?: number }) => { exit = { code: e.exitCode, signal: e.signal }; });
  const kill = () => { try { child.kill('SIGKILL'); } catch { /* Already gone. */ } };
  live.add(kill);
  // However long the caller takes, the program does not outlive the time there is.
  const over = Number.isFinite(stopAt) ? setTimeout(kill, Math.max(0, stopAt - Date.now())) : undefined;
  const parsed = async () => { for (;;) { const c = queue.settled; await c; if (c === queue.settled) return; } };
  const began = Date.now(); let first = 0;
  const patience = () => Math.min(12_000, Math.max(ANSWER_MS, first * 4));
  const settle = async (maxMs = patience(), since = Date.now()) => {
    const until = since + CEILING_MS + maxMs;
    while (!exit && Date.now() < until) {
      const spoke = last >= since;
      if (spoke ? Date.now() - last >= QUIET_MS : Date.now() - since >= maxMs) break;
      await sleep(15);
    }
    await parsed();
  };
  const write = async (bytes: string) => {
    if (exit) return;
    const at = Date.now();
    try { child.write(bytes); } catch { return; }
    await settle(patience(), at);
  };
  const waitExit = async (ms: number) => { const until = Date.now() + ms; while (!exit && Date.now() < until) await sleep(15); await parsed(); return exit !== undefined; };
  const until = async (so: () => boolean, ms = Math.max(4_000, patience())) => { const end = Date.now() + ms; for (;;) { await parsed(); if (so()) return true; if (exit || Date.now() >= end) return false; await sleep(40); } };
  const handle: Pty = {
    send: (entry) => write(encodeKeys(entry, screen.cursorKeys(), screen.keyProtocol())),
    type: write,
    slowly: async (text) => { const at = Date.now(); for (const c of text) { if (exit) return; try { child.write(c); } catch { return; } await sleep(30); } await settle(patience(), at); },
    many: async (entry, times) => { const at = Date.now(); for (let i = 0; i < times; i++) { if (exit) return; try { child.write(encodeKeys(entry, screen.cursorKeys(), screen.keyProtocol())); } catch { return; } await sleep(20); } await settle(patience(), at); },
    settle, until, look: () => screen.look(),
    screen: () => redactScreen(screen.screen()), everything: () => redactScreen(screen.everything()), raw: () => raw, alternate: () => screen.alternate(), marked: () => { const m = screen.marked(); return m === undefined ? undefined : redactScreen(m); },
    exited: () => exit, waitExit,
    resize: async (s) => { if (exit) return; const at = Date.now(); screen.resize(s.rows, s.cols); child.resize(s.cols, s.rows); await settle(patience(), at); },
    leftover: () => left,
    close: async () => {
      if (shut) return;
      shut = true; clearTimeout(over); live.delete(kill); queue.close(); await queue.settled;
      await release(exit ? child : { kill }, exit !== undefined); tail.close(); screen.dispose();
    },
  };
  // Asked before the program can have changed it, and again when it has gone.
  // The tail's hold is let go a few turns after the exit, so it is asked then.
  const before: Discipline = { echo: true, lines: true, signals: true };
  child.onExit(() => {
    left = leftOn(raw);
    const now = discipline(path);
    if (now) {
      if (before.echo && !now.echo) left.push('typing not shown');
      if (before.lines && !now.lines) left.push('line editing off');
      if (before.signals && !now.signals) left.push('Ctrl-C off');
    }
  });
  return handle;
}
