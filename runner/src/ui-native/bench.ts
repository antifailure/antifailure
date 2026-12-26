// One application on the bench: started anew for every question, moved with the
// controls a person has, and read until it has finished answering.
//
// Nothing here is decided by a stopwatch where the application can be asked
// instead. A screen is ready when two looks agree, no request is unanswered and
// nothing on it says to wait. Time is only the end of patience with one that
// never gets there, and that is itself a finding.

import { freshIdentity } from '../workflow.ts';
import { saysLoading } from '../ui/words.ts';
import type { Backend, Call } from './backend.ts';
import { leaveAlone } from './safe.ts';
import { again, all, controls, elsewhere, every, fields, front, key, placeName, roleOf, spinning, words, type Control } from './tree.ts';
import type { Life, NativeApp, Node, Screen, Watched } from './types.ts';

export interface Clock { now(): number; sleep(ms: number): Promise<void> }
export const REAL: Clock = { now: () => Date.now(), sleep: (ms) => new Promise((r) => setTimeout(r, ms)) };

/** Step is one thing done on the way to a screen. */
export interface Step { readonly kind: 'press' | 'send'; readonly role: string; readonly name: string; readonly nth: number }
export const said = (s: Step): string => `${s.kind === 'send' ? 'Fill in the form and press' : 'Press'} ${s.name ? `"${s.name}"` : 'the control with no name'}`;

/** Fallen is the application no longer being there. It is a finding, and never
 *  a reason to say that the check could not be done. */
export class Fallen extends Error {
  readonly life: Life; readonly after: string;
  constructor(life: Life, after: string) { super(`the application was ${life === 'gone' ? 'no longer running' : 'no longer in front'} after: ${after}`); this.name = 'Fallen'; this.life = life; this.after = after; }
}
/** Silent is an application that is there and does not answer. */
export class Silent extends Error { constructor(after: string) { super(`the application stopped answering after: ${after}`); this.name = 'Silent'; } }
/** Lost is a way that did not lead there again. */
export class Lost extends Error { constructor(what: string) { super(what); this.name = 'Lost'; } }
/** Away is somebody else's window or page in front. It was not read. */
export class Away extends Lost { constructor(after: string) { super(`another application came to the front after: ${after}`); this.name = 'Away'; } }
/** Refused is a press that was not made. What was refused is on the bench. */
export class Refused extends Error { constructor(what: string) { super(what); this.name = 'Refused'; } }
export class OutOfTime extends Error { constructor() { super('the time for the inspection ran out'); this.name = 'OutOfTime'; } }

/** Settled is the screen once it was done. seen is every line it showed on the
 *  way, and heard what no screen showed. A message box is both. */
export interface Settled { readonly screen: Screen; readonly loading: boolean; readonly seen: readonly string[]; readonly heard: Heard }
type Heard = Awaited<ReturnType<NativeApp['heard']>>;

export interface Limits { readonly quietMs: number; readonly watchMs: number; readonly stuckMs: number }
export const LIMITS: Limits = { quietMs: 400, watchMs: 2_500, stuckMs: 15_000 };

export class Bench {
  /** app is for looking. What acts on it goes through press and fill below, where
   *  one gate stands before all of it. */
  readonly app: Watched; readonly #acts: NativeApp; readonly #say: (t: string) => string;
  /** refused is everything that was left alone, and why. */
  readonly refused = new Set<string>();
  /** standing is where the application is, when the last thing done left it
   *  somewhere that is known. The next question may start from there. */
  standing: Settled | undefined;
  /** typed is what the last form was filled with, passwords left out. */
  typed: readonly string[] = [];
  readonly backend: Backend | undefined; readonly clock: Clock; readonly limits: Limits;
  readonly #seed: string; readonly #until: number; readonly #credentials: { readonly email?: string; readonly password?: string } | undefined;
  constructor(o: { readonly app: NativeApp; readonly backend?: Backend; readonly clock?: Clock; readonly limits?: Partial<Limits>; readonly seed: string; readonly until: number; readonly say?: (t: string) => string; readonly credentials?: { readonly email?: string; readonly password?: string } }) {
    this.app = o.app; this.#acts = o.app; this.#say = o.say ?? ((t) => t); this.backend = o.backend; this.clock = o.clock ?? REAL; this.limits = { ...LIMITS, ...o.limits }; this.#seed = o.seed; this.#until = o.until; this.#credentials = o.credentials;
  }

  /** alive is asked after everything done, because a crash is not on a screen. */
  async alive(after: string): Promise<Life> {
    const life = await this.app.life();
    if (life === 'gone' || life === 'home') throw new Fallen(life, after);
    return life;
  }

  /** where is alive, with the screen that was read: a page of somebody else's
   *  inside the application is not the application. */
  async where(after: string, s: Screen): Promise<Life> {
    const life = await this.alive(after);
    return life === 'front' && elsewhere(s) ? 'away' : life;
  }

  /** read takes the secrets out of a screen as it comes in, before anything has
   *  cut a text short. A cut through a password leaves a piece no search finds. */
  async #read(): Promise<Screen> {
    const s = await this.app.screen(); const seen = new Map<string, string>();
    const say = (t: string) => { let c = seen.get(t); if (c === undefined) { c = this.#say(t); seen.set(t, c); } return c; };
    const clean = (n: Node): Node => ({ ...n, name: say(n.name), ...(n.value === undefined ? {} : { value: say(n.value) }), ...(n.identifier === undefined ? {} : { identifier: say(n.identifier) }), ...(n.children ? { children: n.children.map(clean) } : {}) });
    return { ...s, title: say(s.title), root: clean(s.root) };
  }

  async look(after: string): Promise<Screen> {
    if (this.clock.now() > this.#until) throw new OutOfTime();
    try { return await this.#read(); } catch (first) {
      if (await this.alive(after) === 'away') throw new Away(after);
      await this.clock.sleep(2_000);
      try { return await this.#read(); } catch {
        await this.alive(after);
        // The tool that reads the screen can be at fault as well, so a new start
        // has to be readable for this to be about the application.
        await this.app.start();
        await this.app.screen().catch(() => { throw first; });
        throw new Silent(after);
      }
    }
  }

  /** settle waits for the application to finish and answers whether it did. */
  async settle(after: string): Promise<Settled> {
    const s = await this.#quiet(after); const heard = (await this.app.heard()).map((h) => ({ ...h, detail: this.#say(h.detail) }));
    return { ...s, seen: [...s.seen, ...heard.filter((h) => h.what === 'asked').map((h) => h.detail)], heard };
  }

  async #quiet(after: string): Promise<Omit<Settled, 'heard'>> {
    const began = this.clock.now(); const seen = new Set<string>();
    let last = await this.look(after); let was = all(last).join('\n'); let idle = began;
    for (;;) {
      for (const l of words(last).split('\n')) seen.add(l);
      await this.clock.sleep(this.limits.quietMs);
      const next = await this.look(after); const now = all(next).join('\n');
      const waits = (this.backend?.waiting() ?? 0) > 0; const loading = spinning(next) || saysLoading(words(next));
      const same = now === was; last = next; was = now;
      const t = this.clock.now();
      if (waits) idle = t;
      if (same && !waits && !loading) return { screen: last, loading: false, seen: [...seen] };
      // Loading is judged from the moment the last answer came, so that a slow
      // backend is never the application's fault.
      if (loading && t - idle > this.limits.stuckMs) return { screen: last, loading: true, seen: [...seen] };
      if (!loading && !waits && t - idle > 6_000) return { screen: last, loading: false, seen: [...seen] };
      if (t - began > 4 * this.limits.stuckMs) return { screen: last, loading: loading || waits, seen: [...seen] };
    }
  }

  async start(): Promise<Settled> {
    this.backend?.mode('pass'); this.standing = undefined;
    await this.app.start(); await this.alive('Open the application');
    return this.settle('Open the application');
  }

  at(screen: Screen, step: Pick<Step, 'role' | 'name' | 'nth'>): Control {
    const c = again(screen, step);
    if (!c) throw new Lost(`"${step.name}" is not on the screen`);
    return c;
  }

  /** may is the one gate. It answers whether a control may be pressed on this
   *  screen, and writes down the ones that may not. */
  may(at: Control, on: Screen): boolean {
    const why = at.node.foreign ? 'it is on somebody else\'s page' : leaveAlone(at, on);
    if (why) this.refused.add(`"${at.name || `a ${at.role} with no name`}" on ${placeName(on)}, because ${why}`);
    return why === undefined;
  }

  /** press does it and looks whether the application lived through it, because
   *  one that closes under the finger answers the tool with an error. */
  async press(at: Control, on: Screen, after: string, how: 'press' | 'pressTwice' = 'press'): Promise<void> {
    if (!this.may(at, on)) throw new Refused(`"${at.name}" is left alone`);
    this.standing = undefined;
    try { await this.#acts[how](at.node); } catch (e) { await this.clock.sleep(500); await this.alive(after); throw e; }
  }

  /** take does one step and does not wait for what comes of it. */
  async take(screen: Screen, step: Step): Promise<void> {
    const on = step.kind === 'send' ? await this.fill(screen) : screen;
    await this.press(this.at(on, step), on, said(step));
  }

  /** go starts anew and walks to a place. The last step may be left undone. */
  async go(path: readonly Step[], want?: string): Promise<Settled> {
    let s = await this.start();
    for (const step of path) { await this.take(s.screen, step); s = await this.settle(said(step)); if (await this.where(said(step), s.screen) === 'away') throw new Away(said(step)); }
    if (want !== undefined && key(s.screen) !== want) throw new Lost('the way there led somewhere else this time');
    return s;
  }

  /** answer is what is typed in a field, by what the field asks for. */
  answer(name: string, secret: boolean, n: number, odd = false): string {
    const id = freshIdentity(this.#seed);
    if (secret || /pass(?:word|code)/i.test(name)) return this.#credentials?.password ?? id.password;
    if (/e-?mail|user ?name|login/i.test(name)) return this.#credentials?.email ?? id.email;
    if (/phone|mobile|tel\b/i.test(name)) return '5550100';
    if (/amount|quantity|qty|number|age|price|count|how many|size|weight|minutes|hours|days/i.test(name)) return odd ? '12,50' : String(2 + n);
    if (/zip|post ?code/i.test(name)) return '94107';
    if (/date|birthday/i.test(name)) return '2027-03-14';
    if (/url|website|link/i.test(name)) return 'https://example.test';
    if (/card/i.test(name)) return id.card;
    return ['Marlow', 'Pemberton', 'Quillfeather', 'Thackeray', 'Winslow', 'Ellery'][n % 6]!;
  }

  /** fill types an answer in every field, agrees to what has to be agreed to,
   *  and gives back the screen as it then is. */
  async fill(screen: Screen, leave?: number, odd = false): Promise<Screen> {
    const list = fields(screen); let now = screen; const typed: string[] = []; this.standing = undefined;
    for (const [i, f] of list.entries()) {
      if (i === leave) continue;
      const here = again(now, f);
      if (!here) continue;
      const text = this.answer(f.name, f.node.secret === true, i, odd);
      if (here.node.value === text) continue;
      if (await this.where('Fill in the form', now) === 'away') throw new Away('Fill in the form');
      await this.#acts.type(here.node, text); if (!f.node.secret) typed.push(this.#say(text)); else typed.push('');
      await this.alive(`Type in "${f.name}"`);
    }
    this.typed = typed.filter((t) => t.length > 3);
    if (typed.length > 0) { await this.app.typed?.(); now = await this.look('Fill in the form'); }
    for (const c of controls(now).filter((c) => ['switch', 'checkbox'].includes(c.role) && !c.node.checked && /\b(?:accept|agree|terms|consent|confirm)\b/i.test(c.name))) {
      const there = again(now, c); if (!there || !this.may(there, now)) continue;
      await this.press(there, now, `Press "${c.name}"`); now = await this.look(`Press "${c.name}"`);
    }
    for (const c of controls(now).filter((c) => ['button', 'popupbutton', 'choice'].includes(c.role) && /\b(?:choose|select|pick)\b/i.test(c.name)).slice(0, 2)) now = await this.#choose(now, c);
    return now;
  }

  /** choose answers a question that has a list behind it with the first of its
   *  answers. One that opens a place of its own is left as it was found. */
  async #choose(now: Screen, c: Control): Promise<Screen> {
    const there = again(now, c); if (!there || !this.may(there, now)) return now;
    const after = `Press "${c.name}"`; await this.press(there, now, after); const open = (await this.settle(after)).screen; await this.where(after, open);
    const had = new Set(controls(now).map((x) => `${x.role}|${x.name}`));
    const first = controls(open).find((x) => !had.has(`${x.role}|${x.name}`) && x.name && !/^(?:cancel|close|back|done|choose|select|none|search)\b/i.test(x.name) && x.node.selected !== true && (front(open) !== open.root || ['cell', 'row', 'menuitem', 'button', 'option'].includes(roleOf(x.node))) && this.may(x, open));
    if (!first) return open;
    await this.press(first, open, `Press "${first.name}"`); const back = (await this.settle(`Press "${first.name}"`)).screen;
    if (fields(back).length !== fields(now).length) throw new Lost(`choosing in "${c.name}" did not lead back to the form`);
    return back;
  }

  /** backTo presses what leads back, when the screen has it, and answers whether
   *  that is where the application now is. It saves starting anew. */
  async backTo(from: Screen, want: string): Promise<void> {
    this.standing = undefined;
    const way = every(from).find((c) => c.node.enabled !== false && c.node.visible !== false && (/^(?:back|close|cancel|done|dismiss|\u00d7)$/i.test(c.name) || (c.parents.some((p) => roleOf(p) === 'navigationbar') && (c.node.bounds?.x ?? 99) < 40)) && this.may(c, from));
    if (!way) return;
    try { await this.press(way, from, `Press "${way.name}"`); const s = await this.settle(`Press "${way.name}"`); if (!s.loading && key(s.screen) === want && await this.where('Go back', s.screen) === 'front') this.standing = s; } catch (e) { if (e instanceof OutOfTime) throw e; }
  }

  /** since is a way to ask what the backend was asked from here on. */
  since(): () => readonly Call[] { const n = this.backend?.calls().length ?? 0; return () => this.backend?.calls().slice(n) ?? []; }
}
