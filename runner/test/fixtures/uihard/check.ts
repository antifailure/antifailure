// The one rule the hard defects are held to, shared by the files that run them.
// The tests of one file run one after another and files run side by side, so the
// pages are dealt out to four files with the defects and four without. In two
// files they took nearly five minutes, however many processors there were.

import assert from 'node:assert/strict';
import { inspectUI } from '../../../src/ui/inspect.ts';
import type { UIReport } from '../../../src/ui/types.ts';
import { ALSO, CAUSE, SEALED, SEEN, startHardApp, type Hard } from './server.ts';

export const ALL: readonly Hard[] = [...SEEN, ...SEALED];
export const PARTS = 4;

/** part is every fourth page, so that the parts together are ALL and no page is
 *  in two of them. ui_hard_parts.test.ts holds that, and that each has a file. */
export const part = (n: number): readonly Hard[] => ALL.filter((_, i) => i % PARTS === n - 1);

/** inspectHard inspects every page of `dir` and refuses an answer that ran out of time,
 *  because a page nobody got to has not been passed. */
export async function inspectHard(planted: readonly Hard[], dir: readonly Hard[]): Promise<UIReport> {
  const app = await startHardApp(planted, dir);
  try {
    const r = await inspectUI({ baseURL: app.url, artifacts: '/tmp', personas: [], doc: { seed: 'hard', users: 4, stepsPerUser: 3, maxPages: 80, maxWalks: 12, maxMs: 900_000 } });
    assert.deepEqual(r.missing.filter((m) => /time ran out|map stopped|not inspected|Did not finish/.test(m)), []);
    for (const d of dir) assert.ok(r.pages.includes(`/${d}`), `/${d} was never looked at`);
    return r;
  } finally { await app.close(); }
}

/** wrong is every way the report differs from exactly what was planted: a
 *  defect not found for its own cause, and anything found that is not one. */
export function wrong(r: UIReport, planted: readonly Hard[]): string[] {
  const out: string[] = [];
  for (const d of planted) if (!r.findings.some((f) => f.url === `/${d}` && f.kind === CAUSE[d])) out.push(`missed ${d}, which is ${CAUSE[d]}`);
  for (const f of r.findings) {
    const d = planted.find((x) => f.url === `/${x}`);
    if (!d || (f.kind !== CAUSE[d] && !(ALSO[d] ?? []).includes(f.kind))) out.push(`invented ${f.kind} on ${f.url}: ${f.detail}`);
  }
  return out;
}
