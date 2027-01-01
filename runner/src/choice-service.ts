import { AsyncLocalStorage } from 'node:async_hooks';
import { randomUUID } from 'node:crypto';
import { request } from 'node:http';
import type { ApprovedChoice, DecisionPath } from './decisions.ts';
import type { JobDocument } from './jobdoc.ts';

type Selection = Pick<JobDocument, 'base_url' | 'choiceService'>;
const job = new AsyncLocalStorage<Selection & { verified: number }>();

export function withChoiceService<T>(selection: Selection, run: () => T): T {
  return job.run({ ...selection, verified: 0 }, run);
}

export function verifiedCopies(): number {
  return job.getStore()?.verified ?? 0;
}

// The opted-in service owns an exclusive copy at its usual address. Never
// accept a new address, follow a redirect, send labels or read response bodies.
function receipt(base: string, stage: 'open' | 'seal', id: string, deadline: number): Promise<string | undefined> {
  return new Promise(resolve => {
    const req = request(base + '/.well-known/af/choices/' + stage, {
      method: 'POST', agent: false, signal: AbortSignal.timeout(Math.max(1, Math.min(2000, deadline - Date.now()))),
      headers: { 'AF-Choice-Copy': id },
    }, res => {
      const digest = res.headers['af-choice-digest'];
      const valid = res.statusCode === 204 && res.headers['af-choice-copy'] === id &&
        typeof digest === 'string' && /^[0-9a-f]{64}$/.test(digest);
      res.destroy();
      resolve(valid ? digest : undefined);
    });
    req.on('error', () => resolve(undefined));
    req.end();
  });
}

export function serviceForChoices(surface: string, deadline: number, path?: DecisionPath) {
  const selection = job.getStore();
  let baseline: string | undefined;
  return async <T>(choice: ApprovedChoice, drive: (choice: ApprovedChoice, remaining: number) => Promise<T>) => {
    if (!selection) return;
    if (selection.choiceService === 'none') return drive(choice, deadline - Date.now());
    const base = selection.base_url;
    if (selection.choiceService !== 'local-v1' || !/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/.test(base) ||
        Number(base.split(':')[2]) > 65535) return;
    const id = randomUUID();
    const before = await receipt(base, 'open', id, deadline);
    if (!before) return;
    baseline ??= before;
    const key = ['service', choice.ordinal, choice.count, choice.label];
    let after: string | undefined;
    let result: T;
    try {
      if (before !== baseline || path?.platform(surface, 'setup', ...key, before) === false) return;
      const remaining = deadline - Date.now();
      if (remaining <= 0) return;
      result = await drive(choice, remaining);
    } finally {
      after = await receipt(base, 'seal', id, deadline);
    }
    if (!after || path?.platform(surface, 'result', ...key, before, after) === false || Date.now() > deadline) return;
    selection.verified++;
    return result;
  };
}
