// Measurement only. Never merged.
import { AsyncLocalStorage } from 'node:async_hooks';
import type { BrowserContext } from 'playwright';
interface Check { calls: Map<string, { n: number; ms: number }> }
const running = new AsyncLocalStorage<{ check: Check; inside: boolean }>();
const kinds = new Map<string, { n: number; ms: number; calls: Map<string, { n: number; ms: number }> }>();
const answers = new Map<string, number[]>();
const add = (to: Map<string, { n: number; ms: number }>, k: string, ms: number, n = 1) => { const x = to.get(k) ?? { n: 0, ms: 0 }; x.n += n; x.ms += ms; to.set(k, x); };
const waits = new Map<string, { n: number; ms: number }>();
/** asker is the place in our own code that waits, and for the shared settle the place that called it. */
function asker(): string {
  const own = (new Error().stack ?? '').split('\n').map((l) => /at (?:async )?(?:([\w.#<>]+) )?\(?.*\/src\/ui\/([\w]+)\.ts:(\d+)/.exec(l)).filter((m) => m !== null && !/^(?:limit|spent)$/.test(m[2]!)).map((m) => `${m![2]}:${m![3]}`);
  const at = own.findIndex((x) => !/^conditions:1[12]\d$/.test(x));
  return own.length === 0 ? 'unknown' : at > 0 ? `settle from ${own[at]}` : own[0]!;
}
export function timed<T>(name: string, run: () => T): T {
  const now = running.getStore();
  if (!now || now.inside) return run();
  const at = performance.now();
  if (name === 'page.waitForTimeout') { const who = asker(); const got = running.run({ check: now.check, inside: true }, run); if (got instanceof Promise) { const done = () => { add(waits, who, performance.now() - at); add(now.check.calls, name, performance.now() - at); }; got.then(done, done); } return got; }
  const got = running.run({ check: now.check, inside: true }, run);
  if (got instanceof Promise) got.then(() => add(now.check.calls, name, performance.now() - at), () => add(now.check.calls, `${name} failed`, performance.now() - at));
  return got;
}
export function kindOf(name: string): string {
  const c = / under (\w+)$/.exec(name); if (c) return `under ${c[1]}`;
  if (/ on a phone against a laptop$/.test(name)) return 'phone against laptop';
  if (/ in the dark$/.test(name)) return 'in the dark';
  if (/^other ways of using /.test(name)) return 'other ways'; if (/^using /.test(name)) return 'using';
  if (/^what .* says$/.test(name)) return 'what it says'; if (/^every control on /.test(name)) return 'every control';
  const v = / on ([\w ]+)$/.exec(name); return v ? `on ${v[1]}` : name;
}
export async function check<T>(name: string, run: () => Promise<T>): Promise<T> {
  const mine: Check = { calls: new Map() }; const at = performance.now();
  try { return await running.run({ check: mine, inside: false }, run); } finally {
    const k = kinds.get(kindOf(name)) ?? { n: 0, ms: 0, calls: new Map<string, { n: number; ms: number }>() };
    k.n += 1; k.ms += performance.now() - at; for (const [c, x] of mine.calls) add(k.calls, c, x.ms, x.n); kinds.set(kindOf(name), k);
  }
}
export function listen(context: BrowserContext): void {
  context.on('requestfinished', (r) => { const t = r.timing(); if (t.responseStart < 0) return; const k = r.resourceType(); const l = answers.get(k) ?? []; l.push(t.responseStart); answers.set(k, l); });
}
const refusals = new Map<string, { n: number; ms: number }>();
export const refusedOf = { add: (k: string, ms: number) => { add(refusals, k, ms); } };
export function told(): string[] {
  const s = (ms: number) => `${(ms / 1000).toFixed(1)}s`;
  const out = [...kinds].sort((a, b) => b[1].ms - a[1].ms).map(([k, x]) => {
    const seen = [...x.calls.values()].reduce((a, c) => a + c.ms, 0);
    return `MEASURE ${k}: ${x.n} checks, ${s(x.ms / x.n)} each. Per check: ${[...x.calls].sort((a, b) => b[1].ms - a[1].ms).slice(0, 9).map(([c, y]) => `${c} ${s(y.ms / x.n)} in ${(y.n / x.n).toFixed(1)} calls`).join(', ')}, the rest ${s((x.ms - seen) / x.n)}`;
  });
  out.push(...[...waits].sort((a, b) => b[1].ms - a[1].ms).slice(0, 24).map(([k, x]) => `MEASURE wait ${k}: ${s(x.ms)} in ${x.n} waits`));
  out.push(...[...refusals].map(([k, x]) => `MEASURE refused ${k}: ${x.n}, held ${s(x.ms / x.n)} each, ${s(x.ms)} in all`));
  for (const [k, l] of answers) { l.sort((a, b) => a - b); out.push(`MEASURE answers ${k}: ${l.length}, median ${s(l[l.length >> 1]!)}, nine of ten under ${s(l[Math.floor(l.length * 0.9)]!)}, longest ${s(l.at(-1)!)}`); }
  return out;
}
