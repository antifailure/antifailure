// A crowd of different people, each drawn from the same dice every time.
//
// The sweep and the walks say what can go wrong. This says how often, for a
// stated mix of phones, slow networks and impatient hands. The mix is a table
// below and not a claim about anybody's real visitors: a rate from here means
// "of the people described by that table", and carries its interval.

import { PageSilent, unlessSilent, whileItLasts } from './limit.ts';
import type { Request } from 'playwright';
import type { Viewport } from '../explore.ts';
import { destructive } from '../explore.ts';
import { Seeded, fnv1a } from '../random.ts';
import { reduceURL } from '../observe.ts';
import { ready, settle } from './conditions.ts';
import { find, patiently } from './control.ts';
import { template } from './map.ts';
import { retryNetworkChange } from '../navigate.ts';
import { MACHINE } from './watch.ts';
import { rate } from './stats.ts';
import { doubleSubmit, inBatches, listControls, sentTwice, trackPosts, type Watched } from './sweep.ts';
import type { OpenOptions, Reading, UIObservation, UserRate } from './types.ts';

export const MIX = {
  device: [
    { share: 0.55, viewport: { name: 'phone', width: 390, height: 844, mobile: true } },
    { share: 0.30, viewport: { name: 'laptop', width: 1280, height: 800, mobile: false } },
    { share: 0.10, viewport: { name: 'desktop', width: 1512, height: 982, mobile: false } },
    { share: 0.05, viewport: { name: 'tablet', width: 768, height: 1024, mobile: true } },
  ],
  network: [{ share: 0.6, name: 'fast', delayMs: 0, loses: 0 }, { share: 0.3, name: 'slow', delayMs: 400, loses: 0 }, { share: 0.1, name: 'flaky', delayMs: 100, loses: 0.05 }],
  cpu: [{ share: 0.6, slowdown: 1 }, { share: 0.4, slowdown: 4 }],
  keyboard: 0.1, dark: 0.35, reducedMotion: 0.1,
  patienceMedianMs: 4_000, patienceSpread: 0.6,
} as const;

export interface UserProfile {
  readonly index: number;
  readonly viewport: Viewport;
  readonly network: (typeof MIX.network)[number];
  readonly cpu: number;
  readonly patienceMs: number;
  readonly doublePress: number; readonly goesBack: number; readonly reloads: number;
  readonly input: 'pointer' | 'touch' | 'keyboard';
  readonly dark: boolean; readonly reducedMotion: boolean;
}

function draw<T extends { readonly share: number }>(rng: Seeded, table: readonly T[]): T {
  let roll = rng.next();
  for (const row of table) { roll -= row.share; if (roll < 0) return row; }
  return table.at(-1)!;
}

export function drawUser(seed: string, index: number): UserProfile {
  const rng = new Seeded(`${seed}|user|${index}`);
  const device = draw(rng, MIX.device); const network = draw(rng, MIX.network); const cpu = draw(rng, MIX.cpu);
  // Two uniform draws make one normal one, and its exponent is the long tail
  // of people who will wait and the crowd who will not.
  const normal = Math.sqrt(-2 * Math.log(Math.max(rng.next(), 1e-9))) * Math.cos(2 * Math.PI * rng.next());
  const patience = MIX.patienceMedianMs * Math.exp(MIX.patienceSpread * normal);
  const keyboard = rng.next() < MIX.keyboard;
  return {
    index, viewport: device.viewport, network, cpu: cpu.slowdown,
    patienceMs: Math.round(Math.min(20_000, Math.max(1_000, patience))),
    doublePress: rng.next() * 0.3, goesBack: rng.next() * 0.15, reloads: rng.next() * 0.1,
    input: device.viewport.mobile ? 'touch' : keyboard ? 'keyboard' : 'pointer',
    dark: rng.next() < MIX.dark, reducedMotion: rng.next() < MIX.reducedMotion,
  };
}
export const describeUser = (u: UserProfile) => `${u.viewport.name}, ${u.network.name} network, ${u.input}, waits ${(u.patienceMs / 1000).toFixed(1)}s`;

export interface PopulationRun {
  readonly open: (o: OpenOptions) => Promise<Watched>;
  readonly starts: readonly string[];
  readonly seed: string;
  readonly users: number;
  readonly steps: number;
  readonly inspect?: (pw: Watched['pw'], touch: boolean) => Promise<Reading>;
  readonly until?: number;
}
export interface Crowd extends Reading {
  readonly rates: readonly { readonly observation: UIObservation; readonly users: UserRate; readonly devices: string }[];
  readonly users: number;
  /** who are the people who met each of the rates, the first three of them. */
  readonly who: readonly (readonly UserProfile[])[];
  readonly choices: readonly (readonly string[])[];
}

export async function population(o: PopulationRun): Promise<Crowd> {
  const missing: string[] = [];
  const all = await inBatches(Array.from({ length: o.users }, (_, i) => i), 4, async (i) => {
    if (o.until !== undefined && Date.now() > o.until) return undefined;
    return walkAs(o, drawUser(o.seed, i)).catch((e: unknown) => { missing.push(`User ${i} stopped: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`); return undefined; });
  });
  const went = all.filter((u) => u !== undefined);
  if (went.length < o.users) missing.push(`${o.users - went.length} of ${o.users} simulated users did not finish, and are in no rate.`);
  missing.push(...new Set(went.flatMap((u) => [...u.missing])));
  const groups = new Map<string, { observation: UIObservation; who: Set<number> }>();
  for (const u of went) for (const f of u.found) {
    const k = `${f.kind}|${template(f.url)}|${f.control ?? ''}|${f.place ?? ''}`;
    const g = groups.get(k) ?? { observation: f, who: new Set<number>() };
    // One person can be shown more of them than another. The most is what is asked about.
    if ((f.many?.times ?? 0) > (g.observation.many?.times ?? 0)) g.observation = { ...g.observation, many: f.many! };
    g.who.add(u.user.index); groups.set(k, g);
  }
  const sorted = [...groups.entries()].sort(([a], [b]) => (a < b ? -1 : 1));
  const rates = sorted.map(([, g]) => {
    const at = template(g.observation.url);
    const met = went.filter((u) => u.places.has(at));
    const devices = [...new Set(met.map((u) => u.user.viewport.name))].sort().map((d) => { const of = met.filter((u) => u.user.viewport.name === d); return `${d} ${of.filter((u) => g.who.has(u.user.index)).length} of ${of.length}`; }).join(', ');
    return { observation: g.observation, users: rate([...g.who], Math.max(met.length, g.who.size)), devices };
  });
  return { observations: rates.map((r) => r.observation), rates, who: sorted.map(([, g]) => went.filter((u) => g.who.has(u.user.index)).slice(0, 3).map((u) => u.user)), missing, users: went.length, choices: all.map((u) => u?.choices ?? []) };
}

/** walkAs is the visit of one person, the same one each time for the same seed. */
export async function walkAs(o: Omit<PopulationRun, 'users'>, user: UserProfile) {
  const visited = new Set<string>();
  const rng = new Seeded(`${o.seed}|walk|${user.index}`);
  const found: UIObservation[] = []; const missing = new Set<string>(); const places = new Set<string>(); const choices: string[] = []; const looked = new Set<string>();
  const p = await o.open({ viewport: user.viewport, colorScheme: user.dark ? 'dark' : 'light', reducedMotion: user.reducedMotion ? 'reduce' : 'no-preference' });
  const { pw, watch } = p;
  const ends = o.until === undefined ? {} : { until: o.until };
  const took = (r: Reading) => { found.push(...r.observations); for (const m of r.missing) missing.add(m); };
  try {
    let open = 0; let calls = 0;
    const posts = await trackPosts(pw);
    const cdp = user.cpu > 1 ? await pw.context().newCDPSession(pw).catch(() => undefined) : undefined;
    await cdp?.send('Emulation.setCPUThrottlingRate', { rate: user.cpu }).catch(() => undefined);
    await pw.route('**/*', whileItLasts(async (route) => {
      const r: Request = route.request();
      if (!/^(?:fetch|xhr)$/.test(r.resourceType())) { await route.fallback(); return; }
      open++;
      try {
        if (user.network.delayMs > 0) await new Promise((ok) => setTimeout(ok, user.network.delayMs));
        // Which request is lost follows from the seed and its place in line.
        if (user.network.loses > 0 && fnv1a(`${o.seed}|${user.index}|${calls++}`) % 1000 < user.network.loses * 1000) { watch.owns(r); await route.abort('connectionreset'); return; }
        await route.fallback().catch(() => undefined);
      } finally { open--; }
    }));
    const start = o.starts[user.index % o.starts.length]!;
    const origin = new URL(start).origin;
    // The page this machine lost while it was being opened, when its network changed.
    let lost: string | undefined;
    pw.on('request', (r) => { if (r.isNavigationRequest() && r.frame() === pw.mainFrame()) lost = undefined; });
    pw.on('requestfailed', (r) => { if (r.isNavigationRequest() && r.frame() === pw.mainFrame() && r.method() === 'GET' && MACHINE.test(r.failure()?.errorText ?? '')) lost = r.url(); });
    const go = (url: string) => retryNetworkChange(() => pw.goto(url, { waitUntil: 'load', timeout: 30_000 }));
    /** arrive waits until the page is still. What stands in place of a page this machine
     *  lost is the browser's own error and no other site, so that page is opened again. */
    const arrive = async () => {
      await settle(pw, 5_000, 300);
      for (let i = 0; i < 3 && lost !== undefined && !pw.url().startsWith('http'); i++) { const to = lost; lost = undefined; await go(to).catch(() => undefined); await settle(pw, 5_000, 300); }
    };
    await go(start);
    for (let step = 0; step < o.steps; step++) {
      await arrive();
      // Off to somebody else's site is where this visit ends and another begins.
      if (new URL(pw.url()).origin !== origin) { choices.push('left'); await watch.take(); await go(start); await arrive(); }
      const at = template(pw.url()); places.add(at); visited.add(reduceURL(pw.url(), []));
      took(await watch.take());
      if (o.inspect && !looked.has(at)) { looked.add(at); found.push(...(await o.inspect(pw, user.viewport.mobile)).observations); }
      const roll = rng.next();
      if (step > 0 && roll < user.goesBack) { choices.push('back'); watch.did('going back'); await pw.goBack({ timeout: 8_000 }).catch(() => undefined); if (!pw.url().startsWith(origin)) await go(start); continue; }
      if (roll > 1 - user.reloads) { choices.push('reload'); watch.did('reloading'); await pw.reload({ timeout: 15_000 }).catch(() => undefined); continue; }
      const can = (await listControls(pw, true)).filter((c) => !c.away && !destructive(c.name));
      if (can.length === 0) { choices.push('start again'); await go(start); continue; }
      // People look at the top of a page first and press buttons more than links.
      const weigh = can.map((c, i) => (c.role === 'button' ? 3 : 1) / Math.sqrt(i + 1));
      let w = rng.next() * weigh.reduce((a, b) => a + b, 0); let i = 0;
      while (i < can.length - 1 && (w -= weigh[i]!) > 0) i++;
      const c = can[i]!; const twice = rng.next() < user.doublePress;
      if ((c.form || c.waits) && !(await ready(pw, { name: c.name, role: c.as }, `${o.seed}${user.index}`)).on) { choices.push(`could not press ${c.name}`); continue; }
      choices.push(`${twice ? 'press twice' : 'press'} ${c.name}`); watch.did(`pressing "${c.name}"`);
      const url = pw.url(); const before = await pw.evaluate(() => document.body.innerText).catch(unlessSilent('')); posts.sent = [];
      try {
        const loc = await find(pw, { name: c.name, role: c.as });
        if (user.input === 'keyboard') { await patiently(loc, (timeout) => loc.focus({ timeout }), 2_000, { ...ends, by: 'keyboard' }); await pw.keyboard.press('Enter'); if (twice) await pw.keyboard.press('Enter'); }
        else {
          await patiently(loc, (timeout) => loc.click({ timeout, noWaitAfter: true, trial: true }), 2_500, ends);
          const b = await loc.boundingBox(); if (!b) continue;
          const [x, y] = [b.x + b.width / 2, b.y + b.height / 2];
          const press = () => (user.input === 'touch' ? pw.touchscreen.tap(x, y) : pw.mouse.click(x, y));
          await press(); if (twice) { await pw.waitForTimeout(80); await press(); }
        }
      } catch (e) {
        // What was asked of a page that went silent can still arrive, in the
        // middle of the next step. So this person stops here.
        if (e instanceof PageSilent) throw e;
        choices.push(`could not press ${c.name}`); continue;
      }
      // Waiting ends when something shows, or when this person gives up.
      const began = Date.now();
      await pw.waitForTimeout(100);
      let quiet = pw.url() === url;
      while (quiet && open > 0 && Date.now() - began < user.patienceMs) { await pw.waitForTimeout(100); quiet = pw.url() === url && await pw.evaluate(() => document.body.innerText).catch(unlessSilent('')) === before; }
      if (quiet && open > 0) found.push({ kind: 'no_feedback', severity: 'advice', url, control: c.name, confidence: 'high', detail: `After pressing "${c.name}" nothing on the page changed for ${(user.patienceMs / 1000).toFixed(1)}s while the request was still out, which is as long as this person waits.`, fix: 'Show that it is working the moment it is pressed.', measured: { waitedMs: user.patienceMs } });
      if (twice) { await settle(pw, 3_000, 300); const hit = await sentTwice(posts, c.as); if (hit) found.push(doubleSubmit(url, c.name, hit)); }
    }
    await arrive(); places.add(template(pw.url())); visited.add(reduceURL(pw.url(), []));
    took(await watch.take());
    return { user, found, missing, places, choices, visited };
  } finally { await p.close(); }
}
