// One inspection of the command line programs a manifest names.
//
// What is checked follows from the program: its help, its questions and its
// screens. It never follows from the time there is, so a slow machine asks the
// same questions as a fast one. A run that is stopped before the end says what
// it had not done, and that is not a pass.
//
// No model is asked anything.

import { resolve } from 'node:path';
import { meetsAll } from '../workflow.ts';
import type { TerminalWorkflow } from '../drivers/terminal.ts';
import { scrubReported } from '../observe.ts';
import { between, type Between } from './backend.ts';
import { dangerous, refusesLine, refusesProgram } from './guard.ts';
import { steady } from './judge.ts';
import { lineChecks } from './lines.ts';
import { looksLikeHelp, parseHelp, split, type Help } from './map.ts';
import { preparePlace, sweep, type Place } from './place.ts';
import { keepBack, redact, strip } from './quote.ts';
import { screenChecks } from './screens.ts';
import { stopAll, type Ran } from './session.ts';
import { TERMINAL_KINDS, type TerminalFinding, type TerminalObservation, type TerminalReport } from './types.ts';
import { invocation, look, onScreen, OutOfTime, questionOf, Refused, SECRET, use, type Asked, type Check, type Known, type Subject } from './use.ts';

export interface TerminalInspection {
  readonly baseURL: string;
  readonly workDir: string;
  readonly workflows: readonly TerminalWorkflow[];
  readonly doc: { readonly seed: string; readonly maxMs?: number };
  /** af is the engine's own binary, which keeps a program in. */
  readonly af?: string;
  /** secrets are the values that are never repeated. */
  readonly secrets?: readonly string[];
  readonly say?: (text: string) => void;
}
const AT_ONCE = 4;
const HARD = 3;

export async function inspectTerminal(job: TerminalInspection): Promise<TerminalReport> {
  const began = Date.now(); const stop = began + (job.doc.maxMs ?? 180_000) * HARD;
  const found: TerminalObservation[] = []; const missing: string[] = []; const refused: string[] = []; const unfinished: string[] = [];
  const pages: string[] = []; const flows: string[] = []; const conditions = new Set<string>(); let states = 0; let transitions = 0; let read = 0; let tried = 0;
  const why = (e: unknown) => redact(e instanceof Error ? e.message : String(e)).split('\n')[0]!;
  /** cut names what the time ran out before, in the words the engine reads. */
  const cut = (what: string) => { unfinished.push(what); missing.push(`The time ran out before ${what}.`); };
  const once = new Set<string>(); let shut: string | undefined;
  keepBack(job.secrets ?? []);
  // Whoever ends this run ends every program in it, and takes the copies away.
  const ended = (signal: NodeJS.Signals) => { process.exit(signal === 'SIGINT' ? 130 : 143); };
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const; for (const x of signals) process.on(x, ended);
  // Leaving, for whatever reason, is when it is done.
  const last = () => { stopAll(); sweep(); }; process.on('exit', last);
  try {
    for (const w of job.workflows) {
      const { base, rest } = split(w.command, w.args ?? []); const cwd = w.cwd ?? job.workDir;
      const key = JSON.stringify([w.command, base, rest, w.input, cwd]); if (once.has(key)) continue;
      once.add(key);
      if (Date.now() > stop) { cut(w.name); continue; }
      const line = redact([w.command.split(/[\\/]/).at(-1)!, ...base, ...rest].join(' '));
      // Asked before anything is started. A program that is refused is not
      // started for its help either.
      const no = refusesProgram({ command: w.command, base }) ?? refusesLine({ command: w.command, base, args: rest });
      if (no) { refused.push(`${line}, because ${no}`); continue; }
      let place: Place | undefined; let gate: Between | undefined;
      try {
        // No answer about the machine is worth more than one try at it.
        const got: Place | string = shut ?? await preparePlace(job.workDir, cwd, job.af, [{ command: w.command }]);
        if (typeof got === 'string') { if (!/^(?:it runs outside|the project has)/.test(got)) shut = got; missing.push(`${w.name} was not tried in other ways, because ${got}.`); continue; }
        place = got; gate = await between(job.baseURL, 'pass'); tried++;
        if (place.left.length > 0) missing.push(`${w.name} ran without ${place.left.length} ${place.left.length === 1 ? 'file' : 'files'} that may hold secrets or that lead out of the project: ${place.left.slice(0, 5).join(', ')}${place.left.length > 5 ? ' and more' : ''}.`);
        let help: Help | undefined; let helpText = ''; const commandHelp = new Map<string, Help>();
        /** says is what the help tells about a line: what the program is, its
         *  command, and each option on the line. */
        const says = (args: readonly string[]): string => {
          if (!help) return '';
          const top = helpText.split(/^\s*(?:usage|commands?|options?|flags|arguments|examples?)\b/im)[0]!;
          const about = [top]; const c = help.commands.find((x) => args.includes(x.name)); if (c) about.push(`${c.args} ${c.description}`);
          const all = [...help.options, ...(c ? commandHelp.get(c.name)?.options ?? [] : [])];
          for (const a of args) if (a.startsWith('-')) { const o = all.find((x) => x.names.includes(a.split('=')[0]!)); if (o) about.push(o.description); }
          return about.join('\n');
        };
        const s: Subject = { name: w.name, command: w.command, base, rest, answers: w.screen ? [] : w.input ?? [], expect: w.expect, place, baseURL: job.baseURL, gate: gate.url, says, until: stop, cwd: resolve(cwd), ...(w.screen ? { screen: w.screen } : {}) };
        const checks: Check[] = [];
        await place.during(async () => {
          for (const ask of [['--help'], ['-h']]) {
            const r = await use(s, ask, { maxMs: 8_000 }); const text = strip(r.all); const h = parseHelp(text, [w.command, ...base].at(-1));
            const seen = look(s, ask, r, { did: 'it was asked for help', cut: true }).filter((o) => o.kind === 'crashed'); found.push(...seen);
            if (r.timedOut || !looksLikeHelp(text, h) || seen.length > 0) continue;
            help = h; helpText = text; break;
          }
          // What the program says about itself is judged before it is used.
          const about = dangerous(says(rest)); if (about) throw new Refused(`${line}, because its help says ${about}`);
          let usual: Ran | undefined; let second: Ran | undefined; const asked: Asked[] = []; let calls = false;
          if (!w.screen) {
            const declared = () => use(s, rest, { answers: s.answers, ...(asked.length > 0 ? { asked } : {}) });
            const first = await use(s, rest, { answers: s.answers, before: (shown, answer) => { asked.push({ question: questionOf(shown), answer }); return true; } });
            if (first.stopped) throw new Refused(`${line}, because one of its questions is not answered without a person`);
            found.push(...look(s, rest, first, { did: 'it was used the way the workflow says' }));
            if (!meetsAll(w.expect, first.all) || first.timedOut || first.flooded) { missing.push(`${w.name} did not show what its workflow expects when it ran in a copy of the project, so it was not used in other ways.`); if (found.length === 0) unfinished.push(`using ${w.name}`); return; }
            usual = first; second = await declared(); calls = gate!.seen.length > 0;
          } else {
            const p = await onScreen(s, rest, w.screen); try { await p.settle(5_000); await p.until(() => gate!.seen.length > 0, 3_000); calls = gate!.seen.length > 0; } finally { await p.close(); }
          }
          for (const c of (help as Help | undefined)?.commands.slice(0, 40) ?? []) {
            const ask = [c.name, '--help']; if (refusesLine({ command: w.command, base, args: ask, says: says(ask) })) continue;
            const r = await use(s, ask, { maxMs: 8_000 }); const text = strip(r.all);
            if (!r.timedOut && text !== helpText) { const h = parseHelp(text, c.name); if (looksLikeHelp(text, h) && r.code === 0) commandHelp.set(c.name, { ...h, options: h.options.filter((o) => !help!.options.some((x) => x.names.some((n) => o.names.includes(n)))) }); }
          }
          if (!help && !w.screen) missing.push(`${w.name} has no help that could be read, so its options and commands are not known.`);
          const known: Known = { ...(help ? { help } : {}), helpText, commandHelp, ...(usual ? { usual } : {}), moving: usual && second ? steady(usual.all, second.all) ?? new Set() : new Set(), asked, calls, declared: new Set(job.workflows.filter((x) => x.command === w.command).flatMap((x) => split(x.command, x.args ?? []).rest.slice(0, 1))) };
          if (w.screen) {
            const got = await screenChecks(s, known, { rows: Math.max(w.screen.rows, 16), cols: Math.max(w.screen.cols, 60) });
            checks.push(...got.checks); refused.push(...got.refused); missing.push(...got.missing.map((m) => `${w.name}: ${m}`)); flows.push(...got.flows.map((f) => `${w.name}: ${f}`)); pages.push(...got.pages); states += got.states; transitions += got.transitions;
            if (got.states === 0) unfinished.push(`the screens of ${w.name}`); else read++;
          } else {
            const got = lineChecks(s, known); checks.push(...got.checks); refused.push(...got.refused); missing.push(...got.missing); flows.push(...got.flows);
            pages.push(invocation(s, rest), ...got.flows); states += 1 + got.flows.length + asked.length; transitions += got.checks.length; read++;
          }
        });
        await judge(w.name, checks, place, place.alone ? AT_ONCE : 1);
      } catch (e) {
        if (e instanceof Refused) refused.push(e.message); else if (e instanceof OutOfTime) cut(w.name); else { missing.push(`Did not finish ${w.name}: ${why(e)}`); unfinished.push(w.name); }
      } finally { stopAll(); await gate?.close(); await place?.dispose(); }
    }
  } finally { for (const x of signals) process.off(x, ended); process.off('exit', last); stopAll(); sweep(); }
  return report();

  /** judge asks everything, and asks again whatever found something: a real
   *  fault is there the second time, and a slow moment is not. */
  async function judge(name: string, checks: readonly Check[], place: Place, atOnce: number): Promise<void> {
    const todo = [...checks.keys()]; const got: (readonly TerminalObservation[])[] = [];
    const work = async () => {
      for (let i = todo.shift(); i !== undefined; i = todo.shift()) {
        const c = checks[i]!; if (Date.now() > stop) { cut(`${name}: ${c.name}`); continue; }
        const at = Date.now();
        try {
          const first = await place.during(c.run);
          if (first.length > 0) {
            const again = await place.during(c.run); const id = (o: TerminalObservation) => `${o.kind}|${o.control ?? ''}`; const both = new Set(again.map(id));
            got[i] = first.filter((o) => both.has(id(o)));
            for (const o of first) if (!both.has(id(o))) if (o.kind === 'crashed') found.push({ ...o, severity: 'advice', confidence: 'medium', detail: `${o.detail} It was seen once and not when the same was tried again.` }); else missing.push(`${name}: ${o.kind.replaceAll('_', ' ')} was seen once (${c.name}) and not when it was tried again, so it is not reported.`);
          }
        } catch (e) { if (e instanceof Refused) { refused.push(e.message); continue; } if (e instanceof OutOfTime) { cut(`${name}: ${c.name}`); continue; } missing.push(`Did not finish ${name}: ${c.name}: ${why(e)}`); unfinished.push(`${name}: ${c.name}`); }
        job.say?.(`${Date.now() - at} ms  ${name}: ${c.name}${got[i]?.length ? `  FOUND ${got[i]!.map((o) => o.kind).join(', ')}` : ''}`);
      }
    };
    await Promise.all(Array.from({ length: atOnce }, work));
    // In the order of the checks, whichever ended first.
    for (const g of got) for (const o of g ?? []) { found.push(o); if (o.condition) conditions.add(o.condition); }
  }

  function report(): TerminalReport {
    const findings = merge(found).map(clean); const defects = findings.filter((f) => f.severity === 'defect').length; const count = once.size;
    if (count === 0) return { ...shell('skipped', 'No command line program is named, so there is nothing to inspect.'), findings: [] };
    if (tried === 0 || read === 0 && unfinished.length === 0 && found.length === 0) return { ...shell('skipped', `No program was tried in other ways than its workflow says. ${[...missing, ...refused.map((r) => `Left alone: ${r}.`)].slice(0, 3).join(' ')}`), findings: [] };
    const verdict = defects > 0 ? 'fail' : unfinished.length > 0 || read === 0 && refused.length === 0 ? 'blocked' : 'pass';
    const short = unfinished.length > 0 ? ` Not finished: ${unfinished.slice(0, 5).join(', ')}${unfinished.length > 5 ? ` and ${unfinished.length - 5} more` : ''}.` : '';
    return { ...shell(verdict, `${defects} ${defects === 1 ? 'defect' : 'defects'} and ${findings.length - defects} smaller things in ${count} ${count === 1 ? 'program' : 'programs'}, ${states} screens and commands and ${transitions} ways of using them.${short}`), findings };
  }
  function shell(verdict: TerminalReport['verdict'], detail: string): Omit<TerminalReport, 'findings'> {
    const uniq = (l: readonly string[]) => [...new Set(l)];
    return { surface: 'terminal', seed: job.doc.seed, persona: '', verdict, detail, pages: uniq(pages), conditions: [...conditions], users: 0, map: { states, transitions, flows: uniq(flows), unreached: [], refused: uniq(refused) }, walks: { taken: 0, longest: 0, unseen: 0, ended: unfinished.length > 0 ? 'stopped' : 'finished' }, unfinished: uniq(unfinished), leftOut: '', missing: uniq(missing), durationMs: Date.now() - began };
  }
}

/** clean takes the made up secret and the places this ran in out of a report. */
function clean(f: TerminalFinding): TerminalFinding {
  const say = (t: string) => scrubReported(redact(t).replace(/(?:\/private)?\/[^\s"']*af-terminal-(?:home|copy)-[\w]+/g, '~'), [SECRET]);
  return { ...f, detail: say(f.detail), url: f.url.replaceAll(SECRET, '[a password]'), ...(f.control === undefined ? {} : { control: say(f.control) }), reproduction: f.reproduction.map(say), measured: Object.fromEntries(Object.entries(f.measured).map(([k, v]) => [k, typeof v === 'string' ? say(v) : v])) };
}

/** merge says one problem once, with where else it was met. */
export function merge(all: readonly TerminalObservation[]): TerminalFinding[] {
  const by = new Map<string, TerminalObservation[]>();
  for (const o of all) {
    // The same line of a trace is the same fault however it was reached.
    const trace = o.measured?.['trace'];
    const same = (typeof trace === 'string' ? trace.replace(/(['"`]).*?(?:\1|$)/g, '').replace(/\d+/g, '0') : undefined) ?? (/^(?:raw_error|raw_value_shown|wrong_plural|escapes_when_piped)$/.test(o.kind) ? o.measured?.['said'] ?? o.measured?.['code'] : undefined);
    const program = o.url.split(' ').slice(0, 2).join(' ');
    const wide = /^(?:typo_ignored|asks_forever|text_mangled|no_color_ignored|escapes_when_piped|terminal_left_broken|interrupt_ignored|resize_ignored|interrupted_as_success|error_on_stdout|help_exits_nonzero|request_storm)$/.test(o.kind);
    // One command that hides its failures from scripts is one fault, however
    // many failures were tried on it.
    const status = o.kind === 'wrong_exit_status' ? o.url.slice(program.length).trim().split(' ')[0] : undefined;
    const key = [o.kind, program, same ?? status ?? (wide ? '' : `${o.control ?? ''}|${o.condition ? o.url : ''}`)].join('|');
    by.set(key, [...(by.get(key) ?? []), o]);
  }
  // And when every command does it, it is one fault of the program.
  const statuses = [...by].filter(([k]) => k.startsWith('wrong_exit_status|'));
  for (const program of new Set(statuses.map(([k]) => k.split('|')[1]!))) {
    const mine = statuses.filter(([k]) => k.split('|')[1] === program);
    if (mine.length < 4) continue;
    for (const [k] of mine) by.delete(k);
    by.set(`wrong_exit_status|${program}`, mine.flatMap(([, v]) => v));
  }
  const kinds = Object.keys(TERMINAL_KINDS);
  return [...by.values()].map((g): TerminalFinding => {
    const o = g.find((x) => (x.severity ?? TERMINAL_KINDS[x.kind]) === 'defect') ?? g[0]!; const others = new Set(g.map((x) => x.reproduction.join())).size - 1;
    return { kind: o.kind, severity: o.severity ?? TERMINAL_KINDS[o.kind], url: o.url, ...(o.control ? { control: o.control } : {}), viewports: [...new Set(g.flatMap((x) => (x.terminal ? [x.terminal] : [])))], ...(o.condition ? { condition: o.condition } : {}), confidence: o.confidence ?? 'high', detail: `${o.detail}${others > 0 ? ` ${others} other ${others === 1 ? 'way' : 'ways'} of using it ${others === 1 ? 'does' : 'do'} the same.` : ''}`, fix: o.fix, measured: o.measured ?? {}, reproduction: o.reproduction };
  }).sort((a, b) => (a.severity === b.severity ? kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || (a.url < b.url ? -1 : a.url > b.url ? 1 : 0) : a.severity === 'defect' ? -1 : 1));
}
