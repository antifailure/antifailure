import { AsyncLocalStorage } from 'node:async_hooks';
import { createHash, randomUUID } from 'node:crypto';
import { request } from 'node:http';
import type { ApprovedChoice, DecisionPath, Observation } from './decisions.ts';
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
interface Receipt {
  digest: string;
  effect: string | undefined;
  store: string | undefined;
}

function receipt(selection: Selection, stage: 'open' | 'seal', id: string, deadline: number, label?: string): Promise<Receipt | undefined> {
  // PostgreSQL creates or drops a whole database before acknowledging the request.
  const limit = selection.choiceService === 'postgres-v1' ? 10_000 : 2_000;
  return new Promise(resolve => {
    const req = request(selection.base_url + '/.well-known/af/choices/' + stage, {
      method: 'POST', agent: false, signal: AbortSignal.timeout(Math.max(1, Math.min(limit, deadline - Date.now()))),
      headers: {
        'AF-Choice-Copy': id,
        ...(label === undefined ? {} : { 'AF-Choice-Label': createHash('sha256').update(id + '\0' + label).digest('hex') }),
      },
    }, res => {
      const digest = res.headers['af-choice-digest'];
      const effect = res.headers['af-choice-effect'];
      const store = res.headers['af-choice-store'];
      const valid = res.statusCode === 204 && res.headers['af-choice-copy'] === id &&
        typeof digest === 'string' && /^[0-9a-f]{64}$/.test(digest);
      res.destroy();
      resolve(valid && !Array.isArray(effect) && !Array.isArray(store) ? { digest, effect, store } : undefined);
    });
    req.on('error', () => resolve(undefined));
    req.end();
  });
}

export function serviceForChoices(surface: string, deadline: number, path?: DecisionPath) {
  const selection = job.getStore();
  let baseline: Receipt | undefined;
  return async (choice: ApprovedChoice, drive: (choice: ApprovedChoice, remaining: number) => Promise<Observation>): Promise<Observation | undefined> => {
    if (!selection) return;
    if (selection.choiceService === 'none') return drive(choice, deadline - Date.now());
    const base = selection.base_url;
    const postgres = selection.choiceService === 'postgres-v1';
    if (postgres && (choice.count !== 2 || choice.next)) return;
    if ((!postgres && selection.choiceService !== 'local-v1') || !/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/.test(base) ||
        Number(base.split(':')[2]) > 65535) return;
    const id = randomUUID();
    const before = await receipt(selection, 'open', id, deadline, choice.label);
    if (!before) return;
    baseline ??= before;
    const key = ['service', choice.ordinal, choice.count, choice.label];
    const required = before.effect === 'required';
    let after: Receipt | undefined;
    let result: Observation;
    try {
      if (postgres ? before.store !== 'postgres-v1' || !required : before.store !== undefined) return;
      if (postgres) key.push('postgres-v1');
      if (before.digest !== baseline.digest || before.effect !== baseline.effect || (!required && before.effect !== undefined)) return;
      if (required) key.push('checked');
      if (path?.platform(surface, 'setup', ...key, before.digest) === false) return;
      const remaining = deadline - Date.now();
      if (remaining <= 0) return;
      result = await drive(choice, remaining);
    } finally {
      after = await receipt(selection, 'seal', id, deadline);
    }
    if (!after || after.store !== before.store || Date.now() > deadline) {
      if (result.cause === 'expectation-not-met' || result.cause === 'application-error') {
        return { ...result, stop: true, detail: result.detail + ' The service copy could not be verified.' };
      }
      return;
    }
    if (required ? after.effect !== 'match' && after.effect !== 'mismatch' : after.effect !== undefined) return;
    if (path?.platform(surface, 'result', ...key, before.digest, after.digest, ...(required ? [after.effect] : [])) === false) return;
    selection.verified++;
    if (after.effect === 'mismatch' && result.cause === 'succeeded') {
      return { ...result, cause: 'expectation-not-met', detail: 'The saved result did not match the approved choice.' };
    }
    return result;
  };
}
