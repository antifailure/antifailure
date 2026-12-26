// Measurement only. Never merged.
import { AsyncLocalStorage } from 'node:async_hooks';
import type { BrowserContext } from 'playwright';
interface Check { calls: Map<string, { n: number; ms: number }> }
const running = new AsyncLocalStorage<{ check: Check; inside: boolean }>();
const kinds = new Map<string, { n: number; ms: number; calls: Map<string, { n: number; ms: number }> }>();
const answers = new Map<string, number[]>();
const add = (to: Map<string, { n: number; ms: number }>, k: string, ms: number, n = 1) => { const x = to.get(k) ?? { n: 0, ms: 0 }; x.n += n; x.ms += ms; to.set(k, x); };
export function timed<T>(name: string, run: () => T): T {
  const now = running.getStore();
  if (!now || now.inside) return run();
  const at = performance.now();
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
export function told(): string[] {
  const s = (ms: number) => `${(ms / 1000).toFixed(1)}s`;
  const out = [...kinds].sort((a, b) => b[1].ms - a[1].ms).map(([k, x]) => {
    const seen = [...x.calls.values()].reduce((a, c) => a + c.ms, 0);
    return `MEASURE ${k}: ${x.n} checks, ${s(x.ms / x.n)} each. Per check: ${[...x.calls].sort((a, b) => b[1].ms - a[1].ms).slice(0, 9).map(([c, y]) => `${c} ${s(y.ms / x.n)} in ${(y.n / x.n).toFixed(1)} calls`).join(', ')}, the rest ${s((x.ms - seen) / x.n)}`;
  });
  for (const [k, l] of answers) { l.sort((a, b) => a - b); out.push(`MEASURE answers ${k}: ${l.length}, median ${s(l[l.length >> 1]!)}, nine of ten under ${s(l[Math.floor(l.length * 0.9)]!)}, longest ${s(l.at(-1)!)}`); }
  return out;
}
