// A reporter for `node --test` that writes which files ran and how long each took.
//
// scripts/part.mjs deals the files out by these seconds, and scripts/partscheck.mjs adds
// up which files ran. Both have to come from a run: a list of what was meant to run says
// nothing about a file that never started.
import { relative } from 'node:path';
// Node loads what `--import` names into the test files and not into the run that collects
// their results. A reporter is loaded there.
import './whole.mjs';

/** @param {AsyncIterable<{type: string, data: any}>} source */
export default async function* times(source) {
  /** @type {Map<string, {first: number, last: number, own?: number}>} */
  const seen = new Map();
  for await (const { type, data } of source) {
    if (!data?.file) continue;
    const file = relative(process.cwd(), data.file).replaceAll('\\', '/');
    const now = Date.now();
    const f = seen.get(file) ?? { first: now, last: now };
    f.last = now;
    // Each file is a process of its own and says at its end how long it took. A Node
    // that does not say it leaves the time between its first word and its last.
    if (type === 'test:summary') f.own = data.duration_ms;
    seen.set(file, f);
  }
  const seconds = [...seen].sort(([a], [b]) => (a < b ? -1 : 1))
    .map(([file, f]) => [file, Math.round((f.own ?? f.last - f.first) / 100) / 10]);
  yield `${JSON.stringify(Object.fromEntries(seconds), null, 2)}\n`;
}
