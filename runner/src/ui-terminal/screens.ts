// Using a program that takes over the screen: every key it tells a person
// about, in every place that key leads to, in windows of other sizes, with a
// text typed the way people type, and when its server is not there.

import { between } from './backend.ts';
import { admits, colours, internals, mangled, plural, rawValue, rejectsOption } from './judge.ts';
import { keyHints, type Hint } from './map.ts';
import { dangerous, refusesKey, refusesOption } from './guard.ts';
import { sizeName, type Pty, type Size } from './session.ts';
import { saysEmpty, saysLoading } from '../ui/words.ts';
import { pressInterrupt, type Found } from './lines.ts';
import type { TerminalObservation } from './types.ts';
import { FOREIGN, invocation, look, onScreen, Refused, saw, use, type Check, type Known, type Subject } from './use.ts';
import { describeEntry } from '../drivers/keys.ts';

const NARROW: Size = { rows: 14, cols: 40 };
const TINY: Size = { rows: 5, cols: 18 };
const DEPTH = 3;
const MOST = 14;
const TOO_SMALL = /too (?:small|narrow|short)|at least \d+|enlarge|bigger|resize|minimum/i;
/** Keys that may rightly change nothing that can be seen. */
const QUIET = /^(?:refresh|reload|save|cop(?:y|ies)|back|cancel|close|undo|redo|top|bottom|page|pg|prev|next|confirm|submit|clear|left|right|up|down|all|sort|jump|go|continue|leave|focus|play|resume|pause|start|stop|log)/;
const FIELD = /^(?:new|add|create|search|find|filter|rename|edit)/;

export interface Place { readonly keys: readonly string[]; readonly screen: string; readonly look: string; readonly hints: readonly Hint[]; readonly marked?: string; readonly by?: Hint }
export interface Screens extends Found { readonly states: number; readonly transitions: number; readonly pages: readonly string[] }

const POINTER = /^[\s\u2502|]*([>\u276f\u25b8\u25b6\u279c\u2192*\u25cf])\s*\S/;
/** where is the row the person is on, by its colour or by a pointer. */
function where(p: Pick<Pty, 'marked' | 'screen'>): string | undefined {
  const drawn = p.marked(); if (drawn) return drawn;
  const rows = p.screen().split('\n').filter((l) => POINTER.test(l));
  return rows.length === 1 ? rows[0]!.trim() : undefined;
}
const masked = (t: string) => t.replace(/\d/g, '0');

/** Keys that move about, stop, or go back in every program that has them. Any
 *  other one is pressed only where the screen says what it is for. */
const PLAIN: ReadonlySet<string> = new Set(['<up>', '<down>', '<left>', '<right>', '<home>', '<end>', '<pageup>', '<pagedown>', '<enter>', '<esc>', '<ctrl-c>', '<backspace>']);
/** isField is a screen on which letters are text. Where the screen still gives a
 *  letter as a key, nobody can tell, and nothing is typed. */
const isField = (screen: string) => keyHints(screen).every((h) => h.keys.every((x) => x.startsWith('<')));

/** guarded is a terminal whose every key is judged by the screen it is pressed
 *  on, at the moment it is pressed. Nothing here has another way to press one. */
export function guarded(p: Pty): Pty {
  const judge = (key: string) => {
    const screen = p.screen(); const hint = keyHints(screen).find((h) => h.keys.includes(key));
    if (key === '<ctrl-c>') return;
    if (!hint && !PLAIN.has(key)) throw new Refused(`the key ${key}, because the screen does not say what it is for`);
    const no = refusesKey(hint?.label ?? '', screen, key === '<enter>' || !key.startsWith('<') || key === '<space>' ? where(p) : undefined);
    if (no) throw new Refused(`the key ${key}${hint ? ` (${hint.label})` : ''}, because ${no}`);
  };
  const typing = () => { const screen = p.screen(); if (!isField(screen)) throw new Refused('typing where the screen has letters as keys, because a letter could be one of them'); const no = refusesKey('', screen); if (no) throw new Refused(`typing, because ${no}`); };
  return {
    ...p,
    send: async (key) => { if (!p.exited()) judge(key); await p.send(key); },
    many: async (key, n) => { if (!p.exited()) judge(key); await p.many(key, n); },
    type: async (t) => { if (!p.exited()) typing(); await p.type(t); },
    slowly: async (t) => { if (!p.exited()) typing(); await p.slowly(t); },
  };
}

export async function screenChecks(s: Subject, k: Known, size: Size): Promise<Screens> {
  const checks: Check[] = []; const refused: string[] = []; const missing: string[] = []; let transitions = 0;
  const open = async (keys: readonly string[] = [], at = size, env: Readonly<Record<string, string>> = {}, failing = false): Promise<Pty> => {
    const p = guarded(await onScreen(s, s.rest, at, { env }));
    const want = failing ? undefined : await first(at, env);
    // Ready is the screen it is known to arrive at. How long that takes says
    // something about the machine.
    if (want === undefined) await p.settle(5_000); else await p.until(() => masked(p.screen()) === want, 20_000);
    for (const key of keys) await press(p, key);
    return p;
  };
  /** press waits for the answer, and past a word that says to wait. */
  const press = async (p: Pty, key: string) => { await p.send(key); if (saysLoading(p.screen())) await p.until(() => !saysLoading(p.screen()), 10_000); };
  /** first is the screen a program comes to rest on in a window of some size,
   *  watched once for long enough that nothing more is on its way. */
  const rests = new Map<string, Promise<string>>();
  const first = (at: Size, env: Readonly<Record<string, string>>): Promise<string> => {
    const key = `${sizeName(at)} ${JSON.stringify(env)}`; const had = rests.get(key); if (had) return had;
    const watch = (async () => {
      const p = await onScreen(s, s.rest, at, { env });
      try {
        await p.until(() => p.raw() !== '', 20_000);
        let was = ''; let since = Date.now(); const end = Date.now() + 25_000;
        await p.until(() => { const now = masked(p.screen()); if (now !== was) { was = now; since = Date.now(); } return now.trim() !== '' && !saysLoading(p.screen()) && Date.now() - since >= 3_000 || Date.now() > end; }, 26_000);
        return masked(p.screen());
      } finally { await p.close(); }
    })();
    rests.set(key, watch); return watch;
  };
  const using = async <T>(keys: readonly string[], act: (p: Pty) => Promise<T>, at = size, env: Readonly<Record<string, string>> = {}, failing = false): Promise<T> => { const p = await open(keys, at, env, failing); try { return await act(p); } finally { await p.close(); } };
  const steps = (keys: readonly string[], ...then: string[]) => [`Run ${invocation(s, s.rest)} on a terminal of ${sizeName(size)}`, ...keys.map(describeEntry), ...then];
  const seen = (p: Pty, did: string, more: Partial<TerminalObservation>, typed: readonly string[] = []) => look(s, s.rest, { all: p.exited() ? `${p.screen()}\n${p.raw()}` : p.screen(), code: p.exited()?.code ?? null, signal: null, timedOut: false, flooded: false }, { did, more, typed, cut: true });
  const obs = (kind: Parameters<typeof saw>[0], detail: string, fix: string, more: Partial<TerminalObservation> = {}) => saw(kind, s, s.rest, detail, fix, { terminal: sizeName(size), ...more });
  const check = (name: string, run: Check['run']) => { checks.push({ name, run }); };

  // The map. It is the same walk every time: hinted keys, nearest first.
  const shot = (p: Pty, keys: readonly string[], by?: Hint): Place => ({ keys, screen: p.screen(), look: p.look(), hints: keyHints(p.screen()), ...(where(p) ? { marked: where(p)! } : {}), ...(by ? { by } : {}) });
  const start = await using([], async (p) => (p.exited() ? undefined : shot(p, [])));
  if (!start || start.screen.trim() === '') return { checks, refused, missing: ['It drew nothing on a screen when it was started again, so its screens were not looked at.'], flows: [], states: 0, transitions, pages: [] };
  const again = await using([], async (p) => shot(p, []));
  /** moves is true for a screen that changes by itself, as one with a clock. */
  const moves = again.look !== start.look;
  const states: Place[] = [start]; const known = new Set([masked(start.screen)]);
  const skip = (said: string) => { if (!refused.includes(said)) refused.push(said); };
  const dead: { at: Place; h: Hint; key: string }[] = [];
  for (let i = 0; i < states.length && states.length < MOST; i++) {
    const at = states[i]!; if (at.keys.length >= DEPTH) continue;
    const tries = at.hints.filter((h) => !h.quits);
    if (!at.hints.some((h) => h.keys.includes('<enter>')) && at.marked && !(at.by && FIELD.test(at.by.label))) tries.push({ keys: ['<enter>'], label: '', moves: false, quits: false });
    const got = await Promise.all(tries.slice(0, 12).map((h) => using(at.keys, async (p) => {
      const before = p.look(); if (p.exited()) return undefined;
      let changed = false; for (const key of h.keys) { await press(p, key); changed ||= p.look() !== before; if (changed || p.exited()) break; }
      return { h, changed, gone: p.exited(), place: shot(p, [...at.keys, h.keys[0]!], h), found: seen(p, `${h.keys[0]} was pressed`, { control: h.keys.join(' '), reproduction: steps([...at.keys, h.keys[0]!]) }) };
    }).catch((e: unknown) => { if (!(e instanceof Refused)) throw e; skip(e.message); return undefined; })));
    for (const g of got) {
      if (!g) continue;
      transitions++;
      if (g.found.length > 0) { const f = g.found; const { h } = g; check(`${h.keys[0]} at step ${at.keys.length + 1} of ${at.keys.join(' ')}`, async () => using([...at.keys, h.keys[0]!], async (p) => seen(p, `${h.keys[0]} was pressed`, { control: h.keys.join(' '), reproduction: steps([...at.keys, h.keys[0]!]) }))); if (f.some((x) => x.kind === 'crashed')) continue; }
      if (!g.changed && !g.gone && g.h.label && !(QUIET.test(g.h.label) && !(at.keys.length > 0 && /^(?:back|cancel|close)/.test(g.h.label))) && !moves && !saysEmpty(at.screen)) dead.push({ at, h: g.h, key: g.h.keys[0]! });
      if (g.gone || !g.changed || g.h.moves) continue;
      const id = masked(g.place.screen);
      if (!known.has(id) && states.length < MOST) { known.add(id); states.push(g.place); }
    }
  }
  const flows = states.slice(1).map((x) => `${x.keys.map((e) => describeEntry(e).toLowerCase()).join(', ')}${x.by?.label ? ` (${x.by.label})` : ''}`);

  for (const at of states) {
    const at_ = at.keys.length > 0 ? ` after ${at.keys.join(' ')}` : '';
    check(`what the screen says${at_}`, async () => using(at.keys, async (p) => {
      const t = p.screen(); const out: TerminalObservation[] = []; const more = { reproduction: steps(at.keys) };
      const inside = internals(t); const raw = rawValue(t); const one = plural(t);
      if (inside) out.push(obs('raw_error', `The screen shows a message meant for its programmer: "${inside}".`, 'Say it in the words of the person using it.', { ...more, measured: { said: inside } }));
      else if (raw) out.push(obs('raw_value_shown', `The screen shows a value that was never filled in: "${raw}".`, 'Check the value before it is drawn.', { ...more, measured: { said: raw } }));
      if (one) out.push(obs('wrong_plural', `The screen says "${one}".`, 'Use the singular for one.', { ...more, measured: { said: one } }));
      return out;
    }));
    for (const h of at.hints.filter((x) => x.quits)) for (const key of h.keys) if (at === start || !start.hints.some((x) => x.quits && x.keys.includes(key))) check(`quitting with ${key}${at_}`, async () => using(at.keys, async (p) => {
      const more = { control: key, reproduction: steps([...at.keys, key]) };
      await p.send(key);
      if (!await p.waitExit(6_000)) {
        if (/\b(?:sure|really|y\/n|yes|unsaved|confirm|again)\b/i.test(p.screen()) && !/\b(?:sure|really|y\/n|unsaved)\b/i.test(at.screen)) return [];
        return [obs('quit_does_not_work', `The screen says that ${key} is for "${h.label}", and the program is still running after it.`, 'Make the key do what the screen says.', more)];
      }
      const e = p.exited()!; const out = seen(p, `${key} was pressed to leave`, more).filter((x) => x.kind === 'crashed'); const left = p.leftover();
      if (left.length > 0) out.push(obs('terminal_left_broken', `After leaving with ${key} the terminal was left with ${left.join(' and ')}.`, 'Put the terminal back the way it was on every way out.', { ...more, measured: { left: left.join(', ') } }));
      if (out.length === 0 && e.code !== 0 && e.code !== 130) out.push(obs('wrong_exit_status', `Leaving with ${key} ended with status ${e.code}, which tells a script that the program failed.`, 'End with status 0 when a person leaves.', { ...more, measured: { status: e.code } }));
      return out;
    }));
    if (at.keys.length <= 1 && !at.hints.some((h) => h.keys.includes('<ctrl-c>') && !h.quits)) check(`Ctrl-C${at_}`, async () => using(at.keys, async (p) => {
      if (p.exited()) return [];
      const got = await pressInterrupt(s, p, s.rest, at.keys.length > 0 ? `${at.keys.join(' ')} had been pressed` : 'its first screen was shown', '', { terminal: sizeName(size) });
      // Another way out that the screen names makes this a cost and not a trap.
      let way = start.hints.some((h) => h.quits);
            return got.filter((o) => o.kind !== 'interrupted_as_success').map((o): TerminalObservation => (o.kind === 'interrupt_ignored' && way ? { ...o, severity: 'advice' } : o));
    }));
    if (at.by && FIELD.test(at.by.label)) fieldChecks(at);
  }

  for (const d of dead) check(`the key ${d.key} for ${d.h.label}`, async () => {
    const works = async (keys: readonly string[], first: readonly string[]) => using(keys, async (p) => { for (const f of first) await p.send(f); const b = p.look(); for (const key of d.h.keys) { await p.send(key); if (p.exited() || p.look() !== b) return true; } return false; });
    // On the first row "up" does nothing, and a list of keys may be about the
    // screen behind it.
    if (await works(d.at.keys, []) || await works(d.at.keys, ['<down>']) || d.at.keys.length > 0 && await works(d.at.keys.slice(0, -1), [])) return [];
    if (d.h.moves && !/\n.*\n/.test(d.at.screen)) return [];
    return [obs('dead_key', `The screen says that ${d.h.keys.join(' and ')} ${d.h.keys.length > 1 ? 'are' : 'is'} for "${d.h.label}", and pressing ${d.h.keys.length > 1 ? 'them' : 'it'} changes nothing.`, 'Make the key work, or take it off the screen.', { control: d.key, reproduction: steps([...d.at.keys, d.key]) })];
  });

  sizeChecks(); listChecks(); strayKeys(); surroundings();
  return { checks, refused, missing, flows, states: states.length, transitions, pages: states.map((x) => `${s.name}${x.keys.length > 0 ? `: ${x.keys.join(' ')}` : ''}`) };

  function fieldChecks(at: Place): void {
    const label = at.by!.label; const field = async <T>(act: (p: Pty) => Promise<T>) => using(at.keys, act);
    const more = (...typed: string[]) => ({ control: label, reproduction: steps(at.keys, ...typed) });
    /** takes is whether typing here is shown at all, or it is no field. */
    const takes = () => field(async (p) => { await p.slowly('abc'); return p.until(() => p.screen().includes('abc')); });
    check(`typing in ${label}`, async () => {
      // Every letter that is also a command somewhere in the program.
      const letters = [...new Set(states.flatMap((x) => x.hints.flatMap((h) => h.keys)).filter((x) => /^[a-z]$/.test(x)))].join('') || 'q'; const word = `we${letters}st`;
      if (!await field(async (p) => { await p.slowly('w'); await p.slowly('e'); return p.until(() => p.screen().includes('we')); })) return [];
      return field(async (p) => {
        await p.slowly(word); await p.until(() => p.screen().includes(word));
        if (p.exited()) return [obs('key_misread', `While "${label}" was being filled in, typing "${word}" ended the program: a letter was taken for a command.`, 'Take letters as text while a person is typing.', more(`Type ${word}`))];
        return p.screen().includes(word) ? [] : [obs('key_misread', `While "${label}" was being filled in, "${word}" was typed and does not stand there: some letters were taken for commands.`, 'Take letters as text while a person is typing.', more(`Type ${word}`))];
      });
    });
    check(`other languages in ${label}`, async () => {
      if (!await takes()) return [];
      return field(async (p) => { await p.slowly(FOREIGN); await p.until(() => p.screen().includes(FOREIGN)); if (p.exited()) return seen(p, 'letters from other languages were typed', more(`Type ${FOREIGN}`), [FOREIGN]); const bad = mangled(FOREIGN, p.screen()); return bad ? [obs('text_mangled', `Text in another language comes out damaged as it is typed: "${bad}".`, 'Read what is typed as UTF-8.', { ...more(`Type ${FOREIGN}`), measured: { said: bad } })] : seen(p, 'letters from other languages were typed', more(`Type ${FOREIGN}`), [FOREIGN]); });
    });
    check(`backspace in ${label}`, async () => {
      if (!await takes()) return [];
      const want = await field(async (p) => { await p.slowly('ab'); await p.until(() => p.screen().includes('ab')); return p.screen(); });
      for (const [text, times] of [['cd', 2], ['\u00e9\u5c71', 2]] as const) {
        const got = await field(async (p) => { await p.slowly('ab'); await p.slowly(text); if (!await p.until(() => p.screen().includes(`ab${text}`))) return undefined; await p.many('<backspace>', times); await p.until(() => p.screen() === want); return p.exited() ? '' : p.screen(); });
        if (got !== undefined && got !== want && !moves) return [obs('backspace_broken', `"${text}" was typed and then taken back with Backspace twice, and the field does not look the way it did before.`, 'Take back one whole character at a time.', more(`Type ab${text}`, 'Press Backspace twice'))];
      }
      return [];
    });
    check(`the arrow keys in ${label}`, async () => {
      if (!await takes()) return [];
      return field(async (p) => {
        await p.slowly('abc'); await p.until(() => p.screen().includes('abc')); await p.send('<left>');
        const did = { ...more('Type abc', 'Press the left arrow'), control: `<left> in ${label}` };
        if (p.exited()) return [obs('key_misread', `The left arrow ended the program while "${label}" was being filled in.`, 'Read an arrow as one key and not as Escape and two letters.', did)];
        const t = p.screen();
        if (/abc\^?\[?\[D|abcD\b|ab\[Dc/.test(t)) return [obs('key_misread', `The left arrow put its own code into "${label}" as text.`, 'Read an arrow as one key.', did)];
        return t.includes('abc') ? [] : [obs('key_misread', `The left arrow closed "${label}" and what had been typed was lost.`, 'Read an arrow as one key and not as Escape and two letters.', did)];
      });
    });
    check(`pasting into ${label}`, async () => {
      if (!await takes()) return [];
      return field(async (p) => { await p.type('green apples'); await p.until(() => p.screen().includes('green apples')); return p.exited() || p.screen().includes('green apples') ? [] : [obs('paste_lost', `Text that is pasted into "${label}" does not arrive, though typing it letter by letter works.`, 'Read everything that arrives at once, and not only its first letter.', more('Paste "green apples"'))]; });
    });
    if (/^(?:new|add|create)/.test(label)) check(`what is entered in ${label}`, async () => {
      if (!await takes()) return [];
      return field(async (p) => {
        await p.slowly('green apples'); await p.until(() => p.screen().includes('green apples')); const typing = p.screen(); await p.send('<enter>');
        const did = more('Type green apples', 'Press Enter'); const f = seen(p, `"${label}" was filled in`, did); if (f.length > 0 || p.exited()) return f;
        if (p.screen() === typing) return [];
        const back = at.keys.length === 1 && masked(p.screen()) === masked(start!.screen);
        return back && p.screen() === start!.screen ? [obs('not_kept', `"green apples" was entered in "${label}", and the screen afterwards is the one from before, without it.`, 'Keep it, or say why it was not kept.', did)] : [];
      });
    });
    if (/^(?:search|find|filter)/.test(label)) check(`${label} for something that is not there`, async () => field(async (p) => {
      await p.slowly('zzqqxx'); await p.send('<enter>'); await p.send('<down>'); await p.send('<enter>');
      return seen(p, `"${label}" was given words that match nothing`, more('Type zzqqxx', 'Press Enter', 'Press the down arrow', 'Press Enter'), ['zzqqxx']);
    }));
    check(`nothing entered in ${label}`, async () => field(async (p) => { await p.send('<enter>'); return seen(p, `"${label}" was left empty and Enter was pressed`, more('Press Enter')); }));
    check(`a long text in ${label}`, async () => field(async (p) => { await p.type('abcdefghij'.repeat(30)); return seen(p, `three hundred letters were entered in "${label}"`, more('Paste 300 letters')); }));
  }

  function sizeChecks(): void {
    check('a narrow window', async () => using([], async (p) => {
      const more = { terminal: sizeName(NARROW), reproduction: [`Run ${invocation(s, s.rest)} on a terminal of ${sizeName(NARROW)}`] };
      const t = p.screen(); const bad = seen(p, `the window was ${sizeName(NARROW)}`, more); if (bad.length > 0) return bad;
      if (TOO_SMALL.test(t) || p.exited()) return [];
      if (t.trim() === '') return [obs('blank_screen', `Nothing is shown in a window of ${sizeName(NARROW)}.`, 'Draw what fits, or say that the window is too small.', more)];
      const over = overlaps(start!.screen, t);
      if (over) return [obs('text_overlap', `In a window of ${sizeName(NARROW)} one text is drawn over another: "${over}".`, 'Cut each row to the width of the window before it is drawn.', { ...more, measured: { row: over } })];
      const pushed = pushedUp(start!.screen, t, NARROW.cols);
      if (pushed && p.alternate()) return [obs('text_overlap', `In a window of ${sizeName(NARROW)} a row that is too long runs on to the next one and pushes the top of the screen, "${pushed}", out of sight.`, 'Cut each row to the width of the window before it is drawn.', { ...more, measured: { row: pushed } })];
      const cut = cutOff(start!.screen, t, NARROW.cols);
      return cut.length >= 2 ? [obs('text_cut', `In a window of ${sizeName(NARROW)} text ends at the edge with nothing to show that there is more: "${cut[0]}".`, 'Let it wrap, or end it with three dots.', { ...more, measured: { rows: cut.length } })] : [];
    }, NARROW));
    check('a tiny window', async () => using([], async (p) => seen(p, `the window was ${sizeName(TINY)}`, { terminal: sizeName(TINY), reproduction: [`Run ${invocation(s, s.rest)} on a terminal of ${sizeName(TINY)}`] }), TINY));
    for (const [from, to, way] of [[size, NARROW, 'smaller'], [NARROW, size, 'larger']] as const) check(`making the window ${way}`, async () => {
      if (moves) return [];
      const fresh = await using([], async (p) => p.screen(), to); if (fresh.trim() === '') return [];
      return using([], async (p) => {
        if (p.exited()) return [];
        await p.resize(to);
        const rows = (x: string) => x.split('\n').map((l) => l.trim()).filter((l) => l.length >= 3);
        await p.until(() => rows(p.screen()).join('\n') === rows(fresh).join('\n')); const t = p.screen();
        const more = { terminal: `${sizeName(from)} made ${sizeName(to)}`, reproduction: [`Run ${invocation(s, s.rest)} on a terminal of ${sizeName(from)}`, `Make the window ${sizeName(to)}`] };
        const bad = seen(p, `the window was made ${way}`, more); if (bad.length > 0) return bad;
        if (p.exited()) return [obs('crashed', `The program ended when the window was made ${way}.`, 'Handle a change of size.', more)];
        const [now, want] = [rows(t), rows(fresh)]; const lost = want.filter((l) => !now.includes(l)); const stale = now.filter((l) => !want.includes(l));
        if (lost.length < 2 && stale.length < 2) return [];
        await p.send('<down>'); await p.send('<up>'); const after = rows(p.screen()); const mends = want.every((l) => after.includes(l));
        return [obs('resize_ignored', `When the window is made ${way} the screen is not drawn again for the new size. ${lost.length} of ${want.length} rows are not as they are in a new window of that size${mends ? ', until a key is pressed' : ''}.`, 'Draw again when the size of the window changes.', { ...more, measured: { rows: lost.length, stale: stale.length } })];
      }, from);
    });
  }

  function listChecks(): void {
    const mover = start!.hints.find((h) => h.moves); const [down, up] = mover && mover.keys.length > 1 ? (/<up>|k/.test(mover.keys[0]!) ? [mover.keys[1]!, mover.keys[0]!] : [mover.keys[0]!, mover.keys[1]!]) : ['<down>', '<up>'];
    if (!start!.marked) return;
    for (const at of [size, { rows: 10, cols: size.cols }]) for (const [key, way] of [[down, 'down'], [up, 'up']] as const) check(`holding ${way} on ${sizeName(at)}`, async () => using([], async (p) => {
      if (!where(p) || TOO_SMALL.test(p.screen())) return [];
      await p.many(key, 45);
      const more = { control: key, terminal: sizeName(at), reproduction: [`Run ${invocation(s, s.rest)} on a terminal of ${sizeName(at)}`, `Press ${key} 45 times`] };
      const bad = seen(p, `${key} was held down`, more); if (bad.length > 0 || p.exited()) return bad;
      const marks = p.screen().split('\n').filter((l) => POINTER.test(l)).length;
      if (!where(p) && marks < 1 && p.marked() === undefined) return [obs('selection_lost', `After ${key} is pressed 45 times no row is marked any more, so a person cannot see where they are.`, 'Stop at the last row, and scroll so that the marked row is always in view.', more)];
      await p.send('<enter>');
      return seen(p, `${key} was held down and Enter was pressed`, { ...more, reproduction: [...more.reproduction, 'Press Enter'] });
    }, at));
  }

  function strayKeys(): void {
    for (const key of ['<left>', '<right>', '<pageup>', '<home>']) if (!start!.hints.some((h) => h.keys.includes(key))) check(`the key ${key}`, async () => using([], async (p) => {
      await p.send(key); await p.waitExit(300);
      const more = { control: key, reproduction: steps([key]) }; const bad = seen(p, `${key} was pressed`, more); if (bad.length > 0) return bad;
      if (p.exited()) return [obs('key_misread', `${key} ended the program, and nothing on the screen says that it would.`, 'Read a key that sends several bytes as one key, and not as Escape.', more)];
      return /\^?\[(?:\[)?(?:[A-D]|1?5~|3~|H)(?=\s|$)/m.test(p.screen()) && !/\[(?:[A-D]|15~|3~|H)/.test(start!.screen) ? [obs('key_misread', `${key} left its own code on the screen.`, 'Read a key that sends several bytes as one key.', more)] : [];
    }));
  }

  function surroundings(): void {
    check('NO_COLOR', async () => {
      const [a, b] = [await using([], async (p) => colours(p.raw())), await using([], async (p) => colours(p.raw()), size, { NO_COLOR: '1' })];
      return a && b ? [obs('no_color_ignored', `NO_COLOR is set and the program still draws in colours (${b}).`, 'Draw without colours when NO_COLOR is set.', { reproduction: [`Run NO_COLOR=1 ${invocation(s, s.rest)}`] })] : [];
    });
    check('no terminal at all', async () => look(s, s.rest, await use(s, s.rest, { maxMs: 6_000 }), { did: 'it was started without a terminal', cut: true, more: { reproduction: [`Run ${invocation(s, s.rest)} < /dev/null | cat`] } }).filter((o) => o.kind === 'crashed' || o.kind === 'raw_error'));
    for (const o of k.help?.options ?? []) {
      if (o.names.some((n) => /^(?:--help|-h)$/.test(n))) continue;
      const no = o.names.map((n) => refusesOption(n)).find(Boolean) ?? dangerous(o.description) ?? o.choices.map((x) => dangerous(x)).find(Boolean); if (no) { skip(`${o.names[0]}, because ${no.includes(' ') ? no : `it says ${no}`}`); continue; }
      for (const n of o.names) check(`the option ${n}`, async () => {
        const args = [...s.rest, n, ...(o.value === undefined ? [] : [o.choices[0] ?? '1'])]; const p = await onScreen(s, args, size);
        try { await p.settle(5_000); const no = rejectsOption(p.everything(), n); return no && p.exited() ? [saw('option_does_not_work', s, args, `The help names ${n}, and the program does not know it: "${no}".`, 'Make the option work, or take it out of the help.', { control: n, measured: { said: no } })] : []; } finally { await p.close(); }
      });
    }
    if (k.calls) for (const mode of ['error', 'refused', 'html', 'hang'] as const) check(`its server under ${mode}`, async () => {
      const b = await between(s.baseURL, mode); const did = { error: 'its server answered with an error (500)', refused: 'its server could not be reached', html: 'its server answered with a web page', hang: 'its server never answered' }[mode];
      const more = { condition: { error: 'api_error', refused: 'offline', html: 'bad_answer', hang: 'api_hang' }[mode], reproduction: [`Make the server at AF_BASE_URL ${{ error: 'answer 500', refused: 'refuse connections', html: 'answer with an HTML page', hang: 'accept and never answer' }[mode]}`, `Run ${invocation(s, s.rest)}`] };
      try {
        return await using([], async (p) => {
          await p.until(() => b.seen.length > 0, mode === 'refused' ? 4_000 : 20_000); await p.settle(); if (mode !== 'refused' && b.seen.length === 0) return [];
          if (b.seen.length > 20) return [obs('request_storm', `The program asked its server ${b.seen.length} times in a few seconds when ${did}.`, 'Wait longer after each failure.', { ...more, measured: { requests: b.seen.length } })];
          const bad = seen(p, did, more); if (bad.length > 0) return bad;
          if (mode === 'hang') { const quit = start!.hints.find((h) => h.quits)?.keys[0]; if (p.exited()) return []; if (quit) { await p.send(quit); if (await p.waitExit(2_500)) return []; } return (await pressInterrupt(s, p, s.rest, 'it was waiting for its server', '', more)).filter((x) => x.kind === 'interrupt_ignored' || x.kind === 'crashed'); }
          for (let i = 0; i < 6 && saysLoading(p.screen()) && !p.exited(); i++) await new Promise((r) => { setTimeout(r, 1_000); });
          let was = ''; let since = Date.now();
          await p.until(() => { const now = masked(p.screen()); if (now !== was) { was = now; since = Date.now(); } return Date.now() - since >= 3_000; }, 15_000);
          const t = p.exited() ? p.everything() : p.screen();
          if (t.trim() === '') return [obs(p.exited() ? 'silent_failure' : 'blank_screen', `The screen is empty when ${did}.`, 'Say what went wrong.', more)];
          if (!p.exited() && saysLoading(t)) return [obs('stuck_loading', `The screen still says that it is loading eight seconds after ${did}.`, 'Say that it failed, and offer to try again.', more)];
          return admits(t, start!.screen) || p.exited() && p.exited()!.code !== 0 ? [] : [obs('failure_hidden', `When ${did} the screen says nothing about it${saysEmpty(t) ? ', and tells the person that there is nothing there' : ''}.`, 'Say that it failed.', more)];
        }, size, { AF_BASE_URL: b.url }, true);
      } finally { await b.close(); }
    });
  }
}

const parts = (row: string) => row.split(/\s{2,}|[\u2500-\u257f|]+/).map((x) => x.trim()).filter((x) => x.length >= 5);
/** overlaps finds a row in a small window where one text runs into another that
 *  is somewhere else in a large one: what is left of a row that was too long. */
export function overlaps(wide: string, narrow: string): string | undefined {
  const rows = wide.split('\n').map((l) => l.trimEnd()); const texts = rows.flatMap(parts);
  for (const row of narrow.split('\n')) for (const b of texts) {
    const i = row.indexOf(b); if (i < 0) continue;
    const tail = row.slice(i + b.length).trimEnd(); const rest = tail.trim();
    if (rest.length < 3 || rows.some((r) => r.includes(b + tail))) continue;
    // Beside it in the wide window too, only nearer now, is a layout that fits.
    if (rows.some((r) => r.includes(b) && r.slice(r.indexOf(b) + b.length).includes(rest))) continue;
    const from = rows.find((r) => r.endsWith(rest) && !r.trim().startsWith(rest) && !r.includes(b)); if (from) return row.trim();
  }
  return undefined;
}
/** pushedUp is the first row of the screen when it is gone from a small window
 *  because a longer row wrapped on the last line and everything moved up. */
export function pushedUp(wide: string, narrow: string, cols: number): string | undefined {
  const rows = wide.split('\n').map((l) => l.trim()).filter(Boolean); const top = rows[0];
  if (!top || top.length > cols || top.length < 3 || narrow.includes(top)) return undefined;
  const last = rows.at(-1)!; const flat = narrow.replace(/\s+/g, '');
  return last.length > cols && !narrow.split('\n').some((l) => l.includes(last)) && flat.endsWith(last.replace(/\s+/g, '')) ? top : undefined;
}
export function cutOff(wide: string, narrow: string, cols: number): string[] {
  const all = narrow.replace(/\s+/g, '');
  return wide.split('\n').map((l) => l.trimEnd()).filter((l) => l.length > cols && !all.includes(l.replace(/\s+/g, ''))).flatMap((l) => { const hit = narrow.split('\n').find((n) => n.length >= cols - 1 && l.startsWith(n.trimEnd().slice(0, cols - 1)) && /[\p{L}\p{N}]$/u.test(n)); return hit ? [hit.trim()] : []; });
}
