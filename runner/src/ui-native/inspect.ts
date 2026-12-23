// One inspection of an application that has no browser under it: a phone app or
// a desktop one, over the accessibility tree they all have.
//
// It is a fixed list of work. Which screens there are and what is on them follows
// from the application, and from that follows every question asked of it, so a
// slow machine asks the same ones as a fast one. Nothing is left to whatever time
// remains. A run stopped before its end has not judged the application, and says
// so instead of passing.
//
// Every question starts the application anew. Whatever is found by using it is
// done a second time from the start, and what does not happen again is named and
// not reported.

import { scrubReported } from '../observe.ts';
import { hideCut } from '../ui/inspect.ts';
import { newLines, saysFailure, saysSuccess } from '../ui/words.ts';
import type { Condition } from '../ui/types.ts';
import type { Backend, Call } from './backend.ts';
import { Away, Bench, Fallen, Lost, OutOfTime, Refused, said, Silent, type Clock, type Limits, type Settled, type Step } from './bench.ts';
import { isBad, isWrite, leaks, legible, loadedBadly, lost, MAY_DO_NOTHING, quote, samePlace, seen, sender, sentBadly, SENDS, SIGNS_IN, trouble, unnamed, unreachable, whileWaiting, type Seen } from './judge.ts';
import { changed, contrast } from './pixels.ts';
import { again, all, content, controls, fields, inside, key, kin, placeName, roleOf, words, type Control } from './tree.ts';
import type { Look, NativeApp, NativeFinding, NativeReport, Screen, Watched } from './types.ts';

/** How much is looked at. Counts and never minutes, so that it is the same work
 *  on every machine. */
export const MOST = { states: 14, alike: 2, controls: 14, presses: 90 } as const;

export interface NativeJob {
  readonly app: NativeApp;
  /** backend is the stand in the application was given as its address. */
  readonly backend?: Backend;
  /** noBackend says why there is none, when there is none. */
  readonly noBackend?: string;
  readonly seed: string;
  readonly credentials?: { readonly email?: string; readonly password?: string };
  readonly secrets?: readonly string[];
  /** maxMs is the hard stop. Meeting it is never a pass. */
  readonly maxMs: number;
  readonly clock?: Clock;
  /** said is told each question once it was answered, and how long it took. */
  readonly said?: (question: string, ms: number) => void;
  readonly limits?: Partial<Limits>;
}

interface State { readonly key: string; readonly path: readonly Step[]; readonly name: string; readonly screen: Screen; readonly loads: boolean; readonly controls: readonly Control[]; whole: boolean; readonly goes: Set<string>; left: number }
interface Found { readonly s: Seen; readonly at: string; readonly path: readonly string[]; readonly condition?: Condition }
interface Pressed { readonly found: Seen[]; readonly to?: Settled; readonly away?: boolean; readonly note?: string; readonly loads?: boolean }

const LOOKS: readonly { readonly look: Exclude<Look, 'normal'>; readonly because: string; readonly how: string }[] = [
  { look: 'large_text', because: 'the text was made larger', how: 'Make the text larger in the settings of the device' },
  { look: 'dark', because: 'dark mode was turned on', how: 'Turn on dark mode' },
  { look: 'turned', because: 'the screen was turned or made smaller', how: 'Turn the device, or make the window small' },
];

export async function inspectNative(job: NativeJob): Promise<NativeReport> {
  // Only for looking. Everything that acts goes through the bench and its gate.
  const app: Watched = job.app; const { backend } = job;
  const secrets = [...(job.secrets ?? []), ...(job.credentials ? [job.credentials.email, job.credentials.password].filter((x): x is string => !!x) : [])];
  // Letters nobody can see go first, because one in the middle of a password
  // hides it from a search for the password.
  const say = (t: string) => hideCut(scrubReported(t.replace(/[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u00ad\u200b\u2060\ufeff]/g, ''), secrets), secrets);
  const clockNow = () => (job.clock ? job.clock.now() : Date.now()); const began = clockNow();
  const bench = new Bench({ app: job.app, say, seed: job.seed, until: began + job.maxMs, ...(backend ? { backend } : {}), ...(job.clock ? { clock: job.clock } : {}), ...(job.limits ? { limits: job.limits } : {}), ...(job.credentials ? { credentials: job.credentials } : {}) });
  const found: Found[] = []; const missing = new Set<string>(); const unfinished: string[] = [];
  const states: State[] = []; const conditions = new Set<Condition>(); const flows: string[] = []; const went = new Set<string>(); const leftOut: string[] = [];
  let presses = 0; let blocked: string | undefined; let late = false;
  const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;
  const steps = (path: readonly Step[], ...more: string[]) => ['Open the application', ...path.map(said), ...more];

  /** fell turns the application being gone into what is reported of it. */
  const fell = (e: unknown): Seen[] | undefined => {
    if (e instanceof Silent) return [seen('stops_answering', `${why(e)[0]!.toUpperCase()}${why(e).slice(1)}.`, 'Move the work off the thread that draws the screen, and look for a loop that does not end.')];
    if (!(e instanceof Fallen)) return undefined;
    // A window with a close button of its own closes when it is pressed.
    if (e.life === 'home' && /"(?:close|quit|exit|hide|minimi[sz]e|\u00d7|x)\b[^"]*"/i.test(e.after)) return [];
    return e.life === 'gone'
      ? [seen('crashed', `The application closed by itself after: ${e.after}.`, 'Read the crash report for this moment.', { control: e.after })]
      : [seen('left_the_screen', `The application left the screen by itself after: ${e.after}.`, 'An application stays in front until the person leaves it.', { control: e.after })];
  };

  const ask: typeof asking = async (name, ...rest) => { const t = clockNow(); await asking(name, ...rest); job.said?.(name, clockNow() - t); };
  /** asking does one piece of work, and again when it found something wrong. */
  const asking = async (name: string, at: string, path: readonly string[], run: (fresh: boolean) => Promise<Seen[]>, condition?: Condition): Promise<void> => {
    if (late) { unfinished.push(name); return; }
    // The first look may go on from where the last one ended. A press
    // forgets that place, so what it finds is looked at again from the start.
    const once = async (): Promise<Seen[] | undefined> => {
      for (let go = 0; ; go++) {
        try { return await run(go > 0); } catch (e) {
          if (e instanceof Refused) return [];
          if (e instanceof OutOfTime) { late = true; unfinished.push(name); return undefined; }
          const f = fell(e);
          if (f) return f;
          if (go === 0) continue;
          // A place that cannot be found again was not looked at, whatever the
          // reason, and that is not a pass.
          unfinished.push(`${name} (${why(e)})`);
          return undefined;
        } finally { backend?.mode('pass'); }
      }
    };
    const first = await once();
    if (!first || first.length === 0) return;
    const second = first.some((s) => s.severity === 'defect') ? await once() : first;
    // A second try that could not be made has shown nothing either way, and the
    // reason is already among what is missing or unfinished.
    const same = (a: Seen, b: Seen) => a.kind === b.kind && a.control === b.control;
    for (const s of first) {
      if (s.severity === 'defect' && second && !second.some((o) => same(o, s))) { missing.add(`${s.kind.replaceAll('_', ' ')} was seen once on ${at} and not when it was tried again, so it is not reported.`); continue; }
      found.push({ s, at, path: s.how ? [...path, s.how] : path, ...(s.condition ?? condition ? { condition: s.condition ?? condition! } : {}) });
    }
  };

  // What one press does.
  const pressed = async (path: readonly Step[], want: string, step: Step, anew = true): Promise<Pressed> => { let acted = false; try { return await pressing(path, want, step, anew, () => { acted = true; }); } catch (e) { if (e instanceof Away && acted) return { found: [], away: true }; throw e; } };
  const pressing = async (path: readonly Step[], want: string, step: Step, anew: boolean, acts: () => void): Promise<Pressed> => {
    const stands = bench.standing;
    const here = !anew && step.kind === 'press' && stands && key(stands.screen) === want ? stands : await bench.go(path, want);
    const before0 = here.screen; const typed = step.kind === 'send';
    const ready = typed ? await bench.fill(before0) : before0;
    const target = bench.at(ready, step);
    if (target.node.enabled === false) throw new Lost(`${quote(step.name)} cannot be pressed even with the form filled in`);
    // Something that moves by itself cannot show whether a press moved it.
    await app.point?.(target.node); const pic = await app.picture(); await bench.clock.sleep(bench.limits.quietMs);
    const before = await bench.look('Open the application'); const pic2 = await app.picture();
    const top = app.surface === 'desktop' ? 0 : 60;
    const restless = all(before).join() !== all(ready).join() || (!!pic && !!pic2 && changed(pic, pic2, before.window, top) > 0.0005);
    await app.heard(); const calls = bench.since();
    const after = said(step); acts(); await bench.press(bench.at(before, step), before, after);
    let moved = false; const lines = new Set<string>(); const until = bench.clock.now() + bench.limits.watchMs;
    while (bench.clock.now() < until && !moved) {
      const now = await bench.look(after); moved = all(now).join() !== all(before).join();
      for (const l of words(now).split('\n')) lines.add(l);
      await bench.clock.sleep(150);
    }
    const to = await bench.settle(after);
    // Another application can take its time to come to the front, and its screens
    // are not this one's.
    if (await bench.where(after, to.screen) === 'away') return { found: [], away: true };
    const heard = to.heard; const asked = calls();
    const out: Seen[] = [];
    const fresh = newLines(words(before), [...new Set([...lines, ...to.seen])].join('\n'));
    const threw = heard.find((h) => h.what === 'uncaught');
    if (threw) out.push(seen('uncaught_error', `Pressing ${quote(step.name)} caused an error that nothing caught: ${quote(threw.detail)}.`, 'Handle the error where it happens.', { control: step.name }));
    if (to.loading) out.push(seen('stuck_loading', `After pressing ${quote(step.name)} the screen goes on loading, with every request it made answered.`, 'Find what the screen still waits for.', { control: step.name }));
    const bad = trouble({ name: step.name, lines: fresh, calls: asked, form: fields(before).length > 0, secretForm: typed && fields(before).some((f) => f.node.secret) });
    if (bad && !threw) out.push(bad);
    out.push(...leaks(to.screen).filter((l) => !leaks(before).some((b) => b.control === l.control)));
    if (out.length === 0 && !moved && all(to.screen).join() === all(before).join() && asked.length === 0 && heard.length === 0) {
      const pic3 = await app.picture();
      // Rows are pressed because many lead somewhere. One that does not is a line
      // of text in a list, and nothing said otherwise.
      if (step.role === 'cell' || step.role === 'row') return { found: out, to };
      if (restless || !pic2 || !pic3) return { found: out, to, note: `Whether ${quote(step.name)} does anything was not judged, because the screen changes by itself or could not be photographed.` };
      if (changed(pic2, pic3, before.window, top) <= 0.0005) {
        if (MAY_DO_NOTHING.test(step.name)) return { found: out, to, note: `${quote(step.name)} changed nothing that can be seen, which can be right.` };
        out.push(seen('dead_control', `Pressing ${quote(step.name || 'a control with no name')} does nothing: no change on the screen, no request, nothing opened.`, 'Connect it to what it says, or take it away.', { control: step.name || `${step.role} ${step.nth + 1} with no name` }));
      }
    }
    if (out.length === 0 && !to.loading && step.kind === 'press') { if (key(to.screen) === want) bench.standing = to; else await bench.backTo(to.screen, want); }
    return { found: out, to, loads: asked.some((c) => !isWrite(c)) };
  };

  const addState = (to: Settled, path: readonly Step[], loads: boolean): void => {
    const k = key(to.screen);
    if (states.some((s) => s.key === k)) return;
    // Two of a kind stand for the others: a room, a parcel, the same list filtered.
    if (states.length >= MOST.states || states.filter((s) => s.name === placeName(to.screen)).length >= MOST.alike) { leftOut.push(quote(placeName(to.screen))); return; }
    states.push({ key: k, path, name: placeName(to.screen), screen: to.screen, loads, controls: controls(to.screen), whole: true, goes: new Set(), left: 0 });
    for (const s of [...leaks(to.screen), ...unnamed(to.screen)]) found.push({ s, at: placeName(to.screen), path: steps(path) });
  };

  try {
    // Opening it is the first question. An application that closes at once is
    // broken, and one that this machine cannot open is not judged.
    const asked = bench.since(); let first: Settled | undefined;
    await ask('opening the application', 'the first screen', steps([]), async () => {
      const s = await bench.start(); first = s;
      if (await bench.where('Open the application', s.screen) === 'away') throw new Error('the application shows a page of the web, and nothing says whose it is');
      const threw = s.heard.find((h) => h.what === 'uncaught');
      if (threw) return [seen('uncaught_error', `Opening the application caused an error that nothing caught: ${quote(threw.detail)}.`, 'Handle the error where it happens.')];
      return s.loading ? [seen('stuck_loading', 'The first screen goes on loading, with every request it made answered.', 'Find what the screen still waits for.')] : [];
    });
    if (first) addState(first, [], asked().length > 0);

    const chrome = new Set<string>();
    for (const state of states) {
      const kinds = new Set<string>(); const form = sender(state.screen); let n = 0;
      for (const c of state.controls) {
        const k = kin(c); const bar = inside(c, new Set(['tabbar', 'tablist'])) ? `${c.role}|${c.name}` : undefined;
        if (kinds.has(k)) continue;
        kinds.add(k);
        if (!bench.may(c, state.screen)) { state.left++; continue; }
        if (c.node.selected || (bar && chrome.has(bar))) continue;
        if (n >= MOST.controls || presses >= MOST.presses) { leftOut.push(`${quote(c.name)} on ${state.name}`); state.whole = false; continue; }
        n++; presses++; if (bar) chrome.add(bar);
        const step: Step = { kind: 'press', role: c.role, name: c.name, nth: c.nth };
        const isForm = form !== undefined && again(state.screen, form)?.node === c.node;
        const go = async (kind: Step['kind']): Promise<{ readonly dead: boolean }> => {
          const s: Step = { ...step, kind }; let last: Pressed | undefined; let dead = false;
          await ask(`${said(s).toLowerCase()} on ${state.name}`, state.name, steps([...state.path, s]), async (fresh) => {
            last = undefined; const r = await pressed(state.path, state.key, s, fresh); last = r;
            // A form may refuse to be sent empty without a word, and is asked
            // again with answers in it before anything is said.
            dead = r.found.some((f) => f.kind === 'dead_control');
            return isForm && kind === 'press' ? r.found.filter((f) => f.kind !== 'dead_control') : r.found;
          });
          if (last?.note) missing.add(last.note);
          if (last?.away) { missing.add(`${quote(c.name)} on ${state.name} opens another application, which was not looked at.`); state.goes.add('away'); }
          if (last?.to) { const to = key(last.to.screen); if (to !== state.key) { state.goes.add(to); went.add(c.name); flows.push(`${state.name}, ${quote(c.name)}, ${placeName(last.to.screen)}`); addState(last.to, [...state.path, s], last.loads === true && kind === 'press'); } }
          // What a form just made is opened too. It is the one thing here that
          // came into being by being used, with nothing filled in by hand.
          if (kind === 'send' && last?.to) {
            const at = last.to; const made = controls(at.screen).find((x) => bench.typed.some((t) => x.name.includes(t)) && !again(state.screen, x));
            if (made && bench.may(made, at.screen)) {
              const open: Step = { kind: 'press', role: made.role, name: made.name, nth: made.nth }; const way = [...state.path, s]; let next: Pressed | undefined;
              await ask(`opening what was just made on ${state.name}`, placeName(at.screen), steps([...way, open]), async () => { next = undefined; next = await pressed(way, key(at.screen), open); return next.found.filter((f) => f.kind !== 'dead_control'); });
              if (next?.to && key(next.to.screen) !== key(at.screen)) addState(next.to, [...way, open], next.loads === true);
            }
          }
          return { dead };
        };
        const empty = await go('press');
        if (isForm) {
          const full = await go('send');
          if (empty.dead && !full.dead) found.push({ s: seen('no_feedback', `Pressing ${quote(c.name)} with the form empty says nothing about what is missing.`, 'Say what has to be filled in, or show that it cannot be pressed yet.', { control: c.name }), at: state.name, path: steps([...state.path, step]) });
        }
      }
    }

    // The way to a place does nothing once somebody is there. A menu often keeps
    // that button without saying that it is the chosen one, so one that leads
    // somewhere from another screen is named and not called broken.
    for (let i = found.length - 1; i >= 0; i--) { const f = found[i]!; if (f.s.kind === 'dead_control' && went.has(f.s.control ?? '')) { found.splice(i, 1); missing.add(`${quote(f.s.control!)} did nothing on ${f.at} and leads somewhere from another screen, so it was taken for the way to where one already is.`); } }
    for (const state of states) await questions(state);
    if (backend && backend.calls().length === 0) missing.add('The application never asked the environment for anything, so what it does when the backend fails or is slow was not checked.');
    if (!backend) missing.add(job.noBackend ?? 'The application was given no address, so what it does when the backend fails or is slow was not checked.');
  } catch (e) { blocked = why(e); } finally { backend?.mode('pass'); await app.look('normal').catch(() => false); await app.close().catch(() => undefined); }

  /** questions are what is asked of a screen once it is known how to get there. */
  async function questions(state: State): Promise<void> {
    const { path, name } = state; const list = fields(state.screen); const form = sender(state.screen);
    const send: Step | undefined = form && bench.may(form, state.screen) ? { kind: 'send', role: form.role, name: form.name, nth: form.nth } : undefined;

    // How people set their device up, on one walk, one setting after another. An
    // application that closes under one of them is opened again for the next.
    await ask(`${name} as people set their device up`, name, steps(path), async () => {
      const out: Seen[] = []; let before: Screen | undefined;
      const open = async () => { before = (await bench.go(path, state.key)).screen; return before; };
      const s = await open(); const cut = await app.cut(s); const own = new Set(controls(s).map((c) => c.name));
      if (!cut) missing.add('Whether text is cut short was not checked, because this machine cannot tell.');
      out.push(...(cut ?? []).filter((c) => own.has(c.name)).map((c) => seen('text_truncated', `${quote(c.name)} is cut short on its own button: it shows ${quote(c.shows)}.`, 'Give the name room, or use a shorter one.', { control: c.name })), ...await faint(s, ''));
      for (const l of LOOKS) {
        const more = { how: l.how, ...(l.look === 'large_text' ? { condition: 'text_large' as const } : {}) }; const add = (all: readonly Seen[]) => out.push(...all.map((x) => ({ ...x, ...more })));
        try {
          const was = before ?? await open();
          if (!await app.look(l.look)) { missing.add(`This application has no ${l.look.replaceAll('_', ' ')} setting that can be changed from here.`); continue; }
          const to = await bench.settle(l.how); await bench.alive(l.how);
          const off = unreachable(was, to.screen, `When ${l.because}`); add(off);
          const named = controls(was).filter((c) => c.name && c.node.visible !== false);
          if (off.length === 0 && named.length > 0 && controls(to.screen).length === 0 && fields(to.screen).length === 0 && words(to.screen) !== '') add([seen('control_unreachable', `When ${l.because}, every control is gone, ${quote(named[0]!.name)} among them. Nothing on the screen can be pressed.`, 'Keep the controls in every shape of the screen.')]);
          // Only this one changes colours. A picture taken while the screen
          // turns shows it halfway.
          if (l.look === 'dark') add(await faint(to.screen, `When ${l.because}, `));
          if (l.look === 'large_text' && cut) add(((await app.cut(to.screen)) ?? []).filter((c) => !cut.some((x) => x.name === c.name)).map((c) => seen('text_breaks_when_larger', `With larger text ${quote(c.name)} is cut short: it shows ${quote(c.shows)}.`, 'Let the text wrap and its container grow.', { control: c.name })));
          if (path.length > 0 && !samePlace(was, to.screen) && key(to.screen) === states[0]!.key) { add([seen('lost_under_setting', `When ${l.because}, the application goes back to its first screen.`, 'Keep where the person was.')]); before = undefined; }
        } catch (e) { const f = fell(e); if (!f) throw e; add(f); before = undefined; } finally { await app.look('normal'); }
        if (before) { const back = await bench.settle(l.how); if (samePlace(back.screen, before)) before = back.screen; else before = undefined; }
      }
      return out;
    });

    // What somebody typed, on one walk as well.
    if (list.some((f) => !f.node.secret)) {
      await ask(`what was typed on ${name}`, name, steps(path, 'Fill in the form'), async () => {
        const out: Seen[] = []; let typed: Screen | undefined;
        for (const l of [...LOOKS, { look: 'left' as const, because: 'leaving the application and coming back', how: 'Go to another application and come back' }]) {
          try {
            typed ??= await bench.fill((await bench.go(path, state.key)).screen);
            if (!(l.look === 'left' ? await app.leaveAndReturn() : await app.look(l.look))) continue;
            const to = await bench.settle(l.how); await bench.alive(l.how);
            const gone = lost(typed, to.screen, l.because); out.push(...gone.map((x) => ({ ...x, how: l.how })));
            if (gone.length > 0 || !samePlace(typed, to.screen)) typed = undefined;
          } catch (e) { const f = fell(e); if (!f) throw e; out.push(...f.map((x) => ({ ...x, how: l.how }))); typed = undefined; } finally { if (l.look !== 'left') await app.look('normal'); }
        }
        return out;
      });
      if (send && list.length > 1) await ask(`what was typed on ${name} after one mistake`, name, steps(path, `Fill in everything but "${list.at(-1)!.name}"`, `Press "${send.name}"`), async () => {
        const typed = await bench.fill((await bench.go(path, state.key)).screen, list.length - 1); const calls = bench.since();
        await bench.press(bench.at(typed, send), typed, said(send)); await bench.alive(said(send)); const to = await bench.settle(said(send));
        // Sent all the same, it is a form that did not need that answer.
        if (!samePlace(typed, to.screen) || calls().some((c) => isWrite(c) && (c.status ?? 0) < 400) || saysSuccess(newLines(words(typed), words(to.screen)))) return [];
        if (!saysFailureOrAsks(newLines(words(typed), words(to.screen)))) return [];
        return lost(typed, to.screen, 'one field was left empty');
      });
    }

    // Looking at another part of the same form, and coming back.
    const parts = state.controls.filter((c) => c.node.visible !== false && c.parents.some((p) => ['segmentedcontrol', 'tablist'].includes(roleOf(p)))); const chosen = parts.find((c) => c.node.selected); const other = parts.find((c) => !c.node.selected);
    if (chosen && other && list.some((f) => !f.node.secret)) await ask(`what was typed on ${name} after looking at another part`, name, steps(path, 'Fill in the form', `Press "${other.name}"`, `Press "${chosen.name}"`), async () => {
      const typed = await bench.fill((await bench.go(path, state.key)).screen); let now = typed;
      for (const c of [other, chosen]) { await bench.press(bench.at(now, c), now, `Press "${c.name}"`); now = (await bench.settle(`Press "${c.name}"`)).screen; }
      return lost(typed, now, 'looking at another part of the form');
    });

    // An amount written the way half of the world writes it.
    if (send && list.some((f) => /amount|quantity|price|cost|total/i.test(f.name))) await ask(`an amount with a comma on ${name}`, name, steps(path, 'Fill in the form with 12,50 as the amount', `Press "${send.name}"`), async () => {
      const typed = await bench.fill((await bench.go(path, state.key)).screen, undefined, true);
      await bench.press(bench.at(typed, send), typed, said(send)); const to = await bench.settle(said(send)); await bench.alive(said(send));
      return leaks(to.screen).filter((l) => !leaks(typed).some((b) => b.control === l.control));
    });

    // A second press before the first is answered.
    const twice = send && !SIGNS_IN.test(send.name) ? send : undefined;
    const others = state.controls.filter((c) => SENDS.test(c.name) && bench.may(c, state.screen) && c.name !== send?.name).slice(0, 3).map((c): Step => ({ kind: 'press', role: c.role, name: c.name, nth: c.nth }));
    for (const s of [...(twice ? [twice] : []), ...others]) {
      let waited: Seen[] = [];
      await ask(`${quote(s.name)} pressed twice on ${name}`, name, steps(path, `${said(s)}, twice quickly`), async () => {
        const ready = async () => { const here = (await bench.go(path, state.key)).screen; return s.kind === 'send' ? bench.fill(here) : here; };
        const sent = (all: readonly Call[]) => { const by = new Map<string, number>(); for (const c of all.filter((c) => isWrite(c) && !c.once)) { const k = `${c.method} ${c.path} ${c.body}`; by.set(k, (by.get(k) ?? 0) + 1); } return by; };
        const added = (before: Screen, after: Screen) => { const typed = fields(before).filter((f) => !f.node.secret && (f.node.value ?? '').length > 3).map((f) => f.node.value!); return newLines(words(before), words(after)).split('\n').filter((l) => typed.some((t) => l.includes(t))).length; };
        waited = [];
        const first = await ready(); const calls = bench.since(); backend?.mode('held');
        await bench.press(bench.at(first, s), first, said(s)); await bench.alive(said(s));
        for (let n = 0; n < 10 && !calls().some(isWrite); n++) await bench.clock.sleep(200);
        if (calls().some(isWrite)) {
          // It is out and nobody has answered. What the screen makes of that is
          // looked at, and then it is pressed again if it still can be. Where the
          // same key goes with both, the second is known for what it is.
          await bench.clock.sleep(1_000); const now = await bench.look(said(s)); const one = sent(calls());
          if (all(now).join() === all(first).join() && calls().every((c) => c.status === undefined)) waited = [seen('no_feedback', `After pressing ${quote(s.name)} nothing shows that it is being sent until the answer comes.`, 'Show that it is working, and do not let it be pressed again.', { control: s.name })];
          const there = again(now, s);
          if (!there || !samePlace(now, first)) return [];
          await bench.press(there, now, said(s)); await bench.alive(said(s)); await bench.clock.sleep(1_500);
          const hit = [...sent(calls())].find(([k, n]) => n > (one.get(k) ?? n)); backend?.mode('pass');
          return hit ? [seen('double_submit', `Pressing ${quote(s.name)} again before the answer comes sends ${hit[0].split(' ').slice(0, 2).join(' ').split('?')[0]} ${hit[1]} times.`, 'Turn the control off while the request is out, or give both the same key.', { control: s.name, measured: { times: hit[1] } })] : [];
        }
        backend?.mode('pass'); const one = added(first, (await bench.settle(said(s))).screen);
        if (one === 0) return [];
        const second = await ready(); await bench.press(bench.at(second, s), second, said(s), 'pressTwice'); await bench.alive(said(s));
        if (added(second, (await bench.settle(said(s))).screen) >= 2 * one) return [seen('double_submit', `Pressing ${quote(s.name)} twice quickly adds the same thing twice.`, 'Do nothing on the second press until the first is done.', { control: s.name })];
        return [];
      });
      for (const w of waited) found.push({ s: w, at: name, path: steps(path, said(s)) });
    }

    // The backend taking its time.
    if (backend && state.loads) await ask(`${name} while the backend takes its time`, name, steps(path, 'with this last step taken while the backend is slow'), async () => {
      const last = path.at(-1); const how = last ? said(last) : 'Open the application'; const calls = bench.since();
      if (last) { const before = await bench.go(path.slice(0, -1)); const n = calls().length; backend.mode('held'); await bench.take(before.screen, last); await bench.alive(how); if (calls().length === n) await bench.clock.sleep(1_000); }
      else { backend.mode('held'); await app.start(); await bench.alive(how); }
      for (let n = 0; n < 25 && backend.waiting() === 0; n++) await bench.clock.sleep(200);
      if (backend.waiting() === 0) return [];
      await bench.clock.sleep(1_500); const now = await bench.look(how);
      // Judged only if nobody had answered when it was looked at.
      return backend.waiting() === 0 ? [] : whileWaiting(state.screen, now);
    }, 'api_hang');

    // The backend not being well.
    for (const mode of backend ? (['error', 'cut'] as const) : []) {
      const how = mode === 'error' ? 'the backend answers with an error' : 'the connection is lost'; const condition: Condition = mode === 'error' ? 'api_error' : 'offline';
      if (state.loads) {
        conditions.add(condition);
        await ask(`${name} when ${how}`, name, steps(path, `with this last step taken while ${how}`), async () => {
          const last = path.at(-1); let s: Settled;
          if (last) { const before = await bench.go(path.slice(0, -1)); backend!.mode(mode); await bench.take(before.screen, last); await bench.alive(said(last)); s = await bench.settle(said(last)); if (samePlace(before.screen, s.screen) && !samePlace(s.screen, state.screen)) return []; }
          else { backend!.mode(mode); await app.start(); await bench.alive('Open the application'); s = await bench.settle('Open the application'); }
          const worse = leaks(s.screen).filter((x) => !leaks(state.screen).some((y) => y.control === x.control));
          if (worse.length > 0) return worse;
          const bad = loadedBadly(state.screen, s.screen, [...s.seen, ...words(s.screen).split('\n')], s.loading, how);
          if (bad) return [bad];
          // Each is asked about, so that one that may not be pressed is in the report.
          const retry = controls(s.screen).filter((c) => /\b(?:retry|try again|reload)\b/i.test(c.name) && bench.may(c, s.screen))[0];
          if (!retry || !saysFailure(words(s.screen))) return [];
          backend!.mode('pass'); await bench.press(retry, s.screen, `Press ${quote(retry.name)}`); await bench.alive(`Press ${quote(retry.name)}`); const then = await bench.settle(`Press ${quote(retry.name)}`);
          return content(state.screen).filter((l) => content(then.screen).includes(l)).length === 0 || saysFailure(newLines(words(state.screen), words(then.screen)))
            ? [seen('no_recovery', `After ${how} and it is well again, ${quote(retry.name)} does not bring the screen back.`, 'Ask again when it is pressed, and take the error away when the answer comes.', { control: retry.name })] : [];
        }, condition);
      }
      if (send) await ask(`sending the form on ${name} when ${how}`, name, steps(path, `${said(send)} while ${how}`), async () => {
        const typed = await bench.fill((await bench.go(path, state.key)).screen); const calls = bench.since();
        backend!.mode(mode); await bench.press(bench.at(typed, send), typed, said(send)); await bench.alive(said(send)); const to = await bench.settle(said(send));
        if (!calls().some((c) => isBad(c) && (isWrite(c) || SIGNS_IN.test(send.name)))) return [];
        conditions.add(condition);
        const worse = leaks(to.screen).filter((x) => !leaks(typed).some((y) => y.control === x.control));
        const bad = worse.length > 0 ? undefined : sentBadly({ name: send.name, lines: newLines(words(typed), [...new Set([...to.seen, ...words(to.screen).split('\n')])].join('\n')), loading: to.loading, after: to.screen, how });
        return [...worse, ...(bad ? [bad] : []), ...lost(typed, to.screen, `it could not be sent because ${how}`)];
      }, condition);
    }

    // Whether anything leads out of here again.
    const entered = path.at(-1);
    if (entered && [...state.goes].every((g) => g === state.key)) {
      const oneWay = entered.kind === 'send' || SIGNS_IN.test(entered.name); const empty = !SIGNS_IN.test(entered.name) && state.controls.length === 0 && list.length === 0;
      if (oneWay ? empty : state.whole && state.left === 0) await ask(`the way back from ${name}`, name, steps(path), async () => {
        await bench.go(path, state.key); await app.back(); const life = await app.life();
        if (life !== 'front') return [];
        const to = await bench.settle('Go back');
        return samePlace(to.screen, state.screen) ? [seen('no_way_back', `Nothing on ${quote(name)} leads anywhere else, and neither does going back. The only way out is to close the application.`, 'Give the screen a way back.')] : [];
      }); else if (!oneWay) missing.add(`Whether ${name} has a way back was not judged, because not all of its controls were pressed.`);
    }
  }

  async function faint(s: Screen, when: string): Promise<Seen[]> {
    const pic = await app.picture();
    if (!pic) { missing.add('Contrast was not checked, because the screen could not be photographed.'); return []; }
    return legible(s).flatMap((n) => {
      const r = contrast(pic, n.bounds!, s.window);
      if (r === undefined || r >= 3) return [];
      const detail = r < 1.5 ? `${quote(n.name)} cannot be seen against what is behind it.` : `${quote(n.name)} is hard to read against what is behind it.`;
      return [seen('low_contrast', `${when ? `${when}${detail}` : detail}`, 'Use a colour that changes with the background.', { control: n.name, severity: r < 1.5 ? 'defect' : 'advice', measured: { contrast: Math.round(r * 100) / 100, needs: 4.5 } })];
    });
  }

  const findings = merge(found, app.place, say).map((f): NativeFinding => ({ ...f, url: say(f.url), detail: say(f.detail), fix: say(f.fix), ...(f.control !== undefined ? { control: say(f.control) } : {}), reproduction: f.reproduction.map(say),
    measured: Object.fromEntries(Object.entries(f.measured).map(([k, v]) => [k, typeof v === 'string' ? say(v) : v])) }));
  const defects = findings.filter((f) => f.severity === 'defect').length;
  const never = states.length === 0 && defects === 0;
  if (never && !blocked) blocked = 'no screen could be read.';
  return {
    surface: app.surface, seed: job.seed, persona: '', findings,
    verdict: blocked || unfinished.length > 0 ? 'blocked' : defects > 0 ? 'fail' : 'pass',
    detail: say(`${blocked ? `The inspection stopped: ${blocked} ` : ''}${late ? `The inspection was stopped after ${Math.round(job.maxMs / 60_000)} minutes with ${unfinished.length} checks not done, so the application was not judged. ` : ''}${defects} ${defects === 1 ? 'defect' : 'defects'} and ${findings.length - defects} smaller things on ${states.length} screens, after ${presses} controls were pressed.`),
    pages: states.map((s) => say(s.name)), conditions: [...conditions], users: 0,
    map: { states: states.length, transitions: flows.length, flows: flows.map(say), unreached: [], refused: [...bench.refused].map(say) },
    walks: { taken: 0, longest: 0, unseen: 1, ended: 'not part of this inspection' },
    unfinished: unfinished.map(say),
    leftOut: leftOut.length > 0 ? say(`Not looked at, because one inspection goes to ${MOST.states} screens, ${MOST.controls} controls on each and ${MOST.presses} in all: ${[...new Set(leftOut)].slice(0, 12).join(', ')}${leftOut.length > 12 ? ` and ${leftOut.length - 12} more` : ''}.`) : '',
    missing: [...missing].map(say), durationMs: clockNow() - began,
  };
}

const saysFailureOrAsks = (t: string): boolean => saysFailure(t) || /\b(?:required|missing|must|please|enter|fill|choose|select|empty|need)\b/i.test(t);

/** merge says one thing once, however many screens or ways it was met in. */
function merge(all: readonly Found[], place: string, say: (t: string) => string): NativeFinding[] {
  const by = new Map<string, Found[]>();
  for (const f of all) { const k = [f.s.kind, f.s.control ?? f.at, f.s.kind === 'crashed' ? '' : f.condition ?? ''].join('|'); by.set(k, [...(by.get(k) ?? []), f]); }
  return [...by.values()].map((same): NativeFinding => {
    const f = same.find((x) => x.s.severity === 'defect') ?? same[0]!; const places = new Set(same.map((x) => x.at));
    return { kind: f.s.kind, severity: f.s.severity, url: `${place}/${encodeURIComponent(say(f.at)).replaceAll('%20', '-')}`, ...(f.s.control !== undefined ? { control: f.s.control } : {}), confidence: 'high', detail: places.size > 1 ? `${f.s.detail} ${places.size} screens have it.` : f.s.detail, fix: f.s.fix, measured: f.s.measured ?? {}, viewports: [], reproduction: f.path, ...(f.condition ? { condition: f.condition } : {}) };
  }).sort((a, b) => (a.severity === b.severity ? 0 : a.severity === 'defect' ? -1 : 1));
}
