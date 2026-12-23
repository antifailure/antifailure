// Every flow through a changed feature, and out of it, without end.
//
// The map takes each transition once, which shows that each works by itself.
// What breaks when software changes is usually something else: the invite works,
// the orders page works, and the orders page does not work after an invite. That
// only shows on a walk that does both, in that order.
//
// The walks have no end, so nothing here pretends to finish them. endlessWalks
// never runs out, and it is ordered so that any walk somebody could name comes
// up after finitely many others. It interleaves two orders. One counts through
// every walk from the change, shortest first, and is what makes the promise
// true. The other goes looking: to steps not yet tried after each other, and to
// places that read what the change writes. The run stops at its budget and says
// how likely the next walk was to show something new.

import { Seeded } from '../random.ts';
import { controls } from './control.ts';
import { saysFailure } from './words.ts';
import { goTo, look, PATIENT, place, routeLike, take, template, type Action, type FlowMap, type FlowState, type Transition } from './map.ts';
import { inBatches, type Watched } from './sweep.ts';
import type { Reading, UIObservation } from './types.ts';

export interface Walk { readonly from: FlowState; readonly steps: readonly Transition[] }

const BACK: Action = { kind: 'back', name: 'Back', nth: 0 };
export const walkName = (w: Walk) => [w.from.place, ...w.steps.map((t) => (t.action.kind === 'submit_empty' ? `${t.action.name} (left empty)` : t.action.name))].join(' > ');
const keyOf = (w: Walk) => JSON.stringify([w.from.id, ...w.steps.map((t) => [t.from, t.action.kind, t.action.name, t.action.nth])]);

/** changedStates are where the walks begin: every state on a route the change
 *  touches, or the start when nothing says what changed. */
export function changedStates(map: FlowMap, changed: readonly string[]): FlowState[] {
  const like = changed.map(routeLike);
  const hit = map.states.filter((s) => like.some((l) => l(template(s.url))));
  return hit.length > 0 ? hit : map.states.slice(0, 1);
}

function nextOf(map: FlowMap): (w: Walk) => Transition[] {
  const by = new Map(map.states.map((s) => [s.id, s]));
  const out = new Map<string, Transition[]>();
  for (const t of map.transitions) if (t.to && t.result !== 'failed') out.set(t.from, [...(out.get(t.from) ?? []), t]);
  return (w) => {
    const last = w.steps.at(-1);
    const at = last ? last.to! : w.from.id;
    const ways = [...(out.get(at) ?? [])];
    // Back is offered where the address changed, because that is where a person
    // has it. It is also why the walks never end in a corner.
    if (last && last.action.kind !== 'back' && template(by.get(last.from)!.url) !== template(by.get(at)!.url)) ways.push({ from: at, action: BACK, to: last.from, result: 'moved' });
    return ways;
  };
}

/** everyWalk counts through all walks from the change, shortest first. It keeps
 *  only the walk in hand, so it can go on for as long as somebody lets it. */
export function* everyWalk(map: FlowMap, changed: readonly string[]): Generator<Walk> {
  const next = nextOf(map); const starts = changedStates(map, changed);
  function* ofLength(w: Walk, left: number): Generator<Walk> {
    if (left === 0) { yield w; return; }
    for (const t of next(w)) yield* ofLength({ from: w.from, steps: [...w.steps, t] }, left - 1);
  }
  for (let n = 1; ; n++) {
    let any = false;
    for (const from of starts) for (const w of ofLength({ from, steps: [] }, n)) { any = true; yield w; }
    if (!any) return;
  }
}

/** given is every walk already handed out, for one that goes on over a map that
 *  has grown since. */
export function* endlessWalks(map: FlowMap, changed: readonly string[], seed: string, given = new Set<string>()): Generator<Walk> {
  const rng = new Seeded(`${seed}|walks`);
  const next = nextOf(map); const starts = changedStates(map, changed);
  const written = new Set(starts.flatMap((s) => map.transitions.filter((t) => t.from === s.id)).flatMap((t) => t.writes ?? []));
  const pairs = new Map<string, number>();
  const step = (t: Transition) => `${t.from}|${t.action.kind}|${t.action.name}|${t.action.nth}`;
  const seek = (): Walk | undefined => {
    let w: Walk = { from: rng.pick(starts)!, steps: [] };
    for (const length = 2 + rng.int(5); w.steps.length < length;) {
      const ways = next(w);
      if (ways.length === 0) break;
      const last = w.steps.at(-1);
      const weigh = ways.map((t) => {
        const met = last ? pairs.get(`${step(last)}>${step(t)}`) ?? 0 : 0;
        // A step that writes, then a place that reads it, is where one part of
        // an application reaches into another.
        const joined = (t.reads ?? []).some((r) => written.has(r)) ? 4 : 1;
        const writes = (t.writes ?? []).length > 0 ? 3 : 1;
        return (joined * writes) / (1 + met) ** 2;
      });
      let roll = rng.next() * weigh.reduce((a, b) => a + b, 0);
      let i = 0; while (i < ways.length - 1 && (roll -= weigh[i]!) > 0) i++;
      const t = ways[i]!;
      if (last) { const k = `${step(last)}>${step(t)}`; pairs.set(k, (pairs.get(k) ?? 0) + 1); }
      w = { from: w.from, steps: [...w.steps, t] };
    }
    return w.steps.length > 0 ? w : undefined;
  };
  const all = everyWalk(map, changed);
  for (;;) {
    let ended = true;
    for (let r = all.next(); !r.done; r = all.next()) {
      const k = keyOf(r.value);
      if (given.has(k)) continue;
      given.add(k); ended = false; yield r.value; break;
    }
    if (ended) return;
    const w = seek();
    // Checked against both orders: a walk the count already reached is an
    // answer already paid for.
    if (w && !given.has(keyOf(w))) { given.add(keyOf(w)); yield w; }
  }
}

export interface WalkRun {
  readonly open: () => Promise<Watched>;
  readonly map: FlowMap;
  readonly changed: readonly string[];
  readonly seed: string;
  /** known is every kind and place already found with no history, so that what
   *  is reported here is what the history caused. */
  readonly known: ReadonlySet<string>;
  readonly inspect?: (pw: Watched['pw']) => Promise<Reading>;
  readonly maxMs: number;
  readonly maxWalks?: number;
  /** atOnce is how many walks are taken at the same time. */
  readonly atOnce?: number;
}
export interface WalkReport extends Reading {
  readonly walks: number;
  readonly longest: number;
  /** unseen estimates the chance that one more walk shows two steps following
   *  each other, or a result, that no walk has shown yet (Good and Turing). */
  readonly unseen: number;
  readonly ended: 'budget' | 'every walk taken';
}

export const knownKey = (o: Pick<UIObservation, 'kind' | 'url'>) => `${o.kind}|${template(o.url)}`;

export async function takeWalks(o: WalkRun): Promise<WalkReport> {
  const w = walker(o);
  await w.take({ maxMs: o.maxMs, ...(o.maxWalks === undefined ? {} : { maxWalks: o.maxWalks }) });
  return w.report();
}

/** Walker takes walks a part at a time, and never one of them twice. */
export interface Walker {
  /** take goes on for a number of walks or a length of time, whichever ends it,
   *  and answers what this part found. short is how many of the number are left. */
  readonly take: (part: { readonly maxMs: number; readonly maxWalks?: number; readonly map?: FlowMap; readonly known?: ReadonlySet<string> }) => Promise<{ readonly observations: readonly UIObservation[]; readonly short: number }>;
  readonly report: () => WalkReport;
}

export function walker(o: Omit<WalkRun, 'maxMs' | 'maxWalks'>): Walker {
  let known = o.known; let places = new Map<string, string>(); let source: Generator<Walk>;
  const given = new Set<string>();
  const onto = (map: FlowMap) => { places = new Map(map.states.map((s) => [s.id, s.place])); source = endlessWalks(map, o.changed, o.seed, given); };
  onto(o.map);
  const observations: UIObservation[] = [];
  const met = new Map<string, number>(); const said = new Set<string>();
  const atOnce = o.atOnce ?? 4; const steadied = new Set<string>();
  let walks = 0; let longest = 0; let ended: WalkReport['ended'] = 'budget'; let lost = 0;
  return { take: go, report };

  async function go(part: Parameters<Walker['take']>[0]) {
    if (part.map) onto(part.map);
    known = part.known ?? known; ended = 'budget';
    const end = Date.now() + part.maxMs; const upTo = walks + (part.maxWalks ?? Infinity); const before = observations.length;
    while (Date.now() < end && walks < upTo) {
      const batch: Walk[] = [];
      while (batch.length < Math.min(atOnce, upTo - walks)) { const n = source.next(); if (n.done) { ended = 'every walk taken'; break; } batch.push(n.value); }
      if (batch.length === 0) break;
      const results = await inBatches(batch, atOnce, (w) => one(w));
      // Whatever broke, or did not get to its last step, is tried again alone and with more time,
      // because on a busy machine the first answer is about the machine.
      for (const [i, r] of results.entries()) {
        const broke = r.found.find((f) => f.kind === 'breaks_after');
        if (broke ? said.has(`${knownKey(broke)}|${broke.control ?? ''}`) : !r.lost || part.maxWalks === undefined) continue;
        const again = await one(batch[i]!, PATIENT);
        if (broke && !again.found.some((f) => f.kind === 'breaks_after')) steadied.add(walkName(batch[i]!));
        results[i] = again;
      }
      batch.forEach((w, i) => {
        const r = results[i]!;
        if (r.lost) lost++;
        walks++; longest = Math.max(longest, w.steps.length);
        const [a, b] = [w.steps.at(-2), w.steps.at(-1)!];
        const species = `${a ? `${a.from}|${a.action.name}` : ''}>${b.from}|${b.action.name}|${r.outcome}`;
        met.set(species, (met.get(species) ?? 0) + 1);
        for (const f of r.found) {
          const k = `${knownKey(f)}|${f.control ?? ''}`;
          if (known.has(knownKey(f)) || said.has(k)) continue;
          said.add(k);
          observations.push({ ...f, detail: `${f.detail} It happens after: ${walkName(w)}.`, measured: { ...f.measured, walk: walkName(w), steps: w.steps.length } });
        }
      });
      if (ended === 'every walk taken') break;
    }
    return { observations: observations.slice(before), short: ended === 'every walk taken' || part.maxWalks === undefined ? 0 : upTo - walks };
  }

  function report(): WalkReport {
    const missing: string[] = [];
    if (steadied.size > 0) missing.push(`${steadied.size} walks could not be finished the first time and could the second, so nothing is reported for them: ${[...steadied][0]}.`);
    if (lost > 0) missing.push(`${lost} walks could not be followed to their last step, because an earlier step led somewhere else that time.`);
    const once = [...met.values()].filter((n) => n === 1).length;
    return { observations, missing, walks, longest, unseen: walks === 0 ? 1 : ended === 'budget' ? once / walks : 0, ended };
  }

  async function one(w: Walk, patience?: number): Promise<{ found: UIObservation[]; outcome: string; lost?: boolean }> {
    const p = await o.open();
    try {
      if (!await goTo(p.pw, w.from, o.seed, patience)) return { found: [], outcome: 'lost', lost: true };
      for (const t of w.steps.slice(0, -1)) {
        await take(p.pw, t.action, o.seed, patience);
        if (place(await look(p.pw)) !== places.get(t.to!)) return { found: [], outcome: 'lost', lost: true };
      }
      // Only the last step is judged. Every shorter walk had its own turn, so
      // judging the steps before it again would pay for an answer twice.
      const earlier = (await p.watch.take()).observations.filter((f) => /^(?:uncaught_error|server_error)$/.test(f.kind) && !known.has(knownKey(f)));
      const last = w.steps.at(-1)!;
      p.watch.did(`taking "${last.action.name}" at the end of a walk`);
      const before = p.pw.url();
      let failed: string | undefined;
      // A link after which nothing began says nothing about where it leads: the old
      // page is still there, and would be read as the one it led to.
      try { if (!await take(p.pw, last.action, o.seed, patience) && last.to !== last.from) failed = 'nothing came of it'; } catch (e) { failed = (e instanceof Error ? e.message : String(e)).split('\n')[0]!; }
      const got = await look(p.pw); const now = place(got);
      const text = await p.pw.evaluate(() => document.body.innerText).catch(() => '');
      const found = [...(await p.watch.take()).observations, ...(await o.inspect?.(p.pw).catch(() => undefined))?.observations ?? []];
      const want = places.get(last.to!);
      // A page that has already crashed on the way here has nothing left to press.
      // The crash is the finding, and the shorter walk that ended on it made it.
      // A control that is gone, or that the page has switched off, is the page
      // answering what was done before. Only one that is there and cannot be used
      // is broken.
      const answered = failed !== undefined && !(await controls(p.pw).catch(() => [])).some((c) => c.name === last.action.name) && !saysFailure(text) && text.trim() !== '';
      if (earlier.length === 0 && !answered && (failed || (now !== want && last.action.kind !== 'back' && (saysFailure(text) || text.trim() === '')))) {
        found.push({
          kind: 'breaks_after', severity: 'defect', url: before, control: last.action.name, confidence: failed ? 'medium' : 'high',
          detail: failed ? `"${last.action.name}" works on its own and could not be used here.` : `"${last.action.name}" leads to ${want} on its own, and here it led to ${now} with a failure on it.`,
          fix: 'Look for what the earlier steps leave behind: stored state, a cache, a record this screen does not expect.', measured: { expected: want ?? '', got: now },
        });
      }
      return { found, outcome: `${now}${found.length > 0 ? `!${found.map((f) => f.kind).join()}` : ''}` };
    } catch (e) {
      return { found: [], outcome: `lost ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`, lost: true };
    } finally { await p.close(); }
  }
}
