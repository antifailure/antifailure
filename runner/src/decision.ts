import { isDeepStrictEqual } from 'node:util';
import { Seeded } from './random.ts';

export interface Choice {
  action: string;
  reply?: string;
}

export interface Result {
  screen: string;
  quantity: number;
  orders: number[];
  attempts: number;
}

export interface Branch {
  choice: Choice;
  expected: Result;
}

export type Decisions = (last: Result) => Branch[];

export interface Path {
  id: number;
  steps: Branch[];
}

// Count leaves before sampling. A rank selects one leaf without saving the
// other paths. Stop even if a model accidentally offers retries forever.
export function generate(start: Result, decide: Decisions, seed: string, limit: number) {
  if (!Number.isInteger(limit) || limit < 1 || limit > 1000) throw Error('Choose 1 to 1000 paths');
  const sizes = new Map<string, number>();
  function count(last: Result, depth: number): number {
    if (depth > 32) throw Error('Decision tree exceeds 32 steps');
    const key = JSON.stringify(last);
    if (sizes.has(key)) return sizes.get(key)!;
    const branches = decide(last);
    const size = branches.length
      ? branches.reduce((sum, branch) => sum + count(branch.expected, depth + 1), 0)
      : 1;
    if (!Number.isSafeInteger(size)) throw Error('Too many paths to count');
    sizes.set(key, size);
    return size;
  }

  const possible = count(start, 0);
  const random = new Seeded(seed);
  const paths: Path[] = [];
  const swaps = new Map<number, number>();
  for (let left = possible; left > 0 && paths.length < limit; left--) {
    const index = random.int(left);
    const id = swaps.get(index) ?? index;
    swaps.set(index, swaps.get(left - 1) ?? left - 1);
    let rank = id;
    const steps: Branch[] = [];
    let last = start;
    for (;;) {
      const branches = decide(last);
      if (!branches.length) break;
      const next = branches.find(({ expected }) => {
        const size = count(expected, steps.length + 1);
        if (rank < size) return true;
        rank -= size;
        return false;
      });
      if (!next) throw Error('Choices changed while generating paths');
      steps.push(next);
      last = next.expected;
    }
    paths.push({ id, steps });
  }
  return { possible, paths };
}

export interface Observation {
  action: string;
  result: Result;
}

export async function executePath(path: Path, start: Result, decide: Decisions,
  act: (choice: Choice) => Promise<Observation>) {
  let last = start;
  const steps = [];
  for (const branch of path.steps) {
    if (!decide(last).some(option => isDeepStrictEqual(option, branch))) {
      throw Error('Choice does not follow the last result');
    }
    const { action, result } = await act(branch.choice);
    const checks = {
      action: action === branch.choice.action,
      screen: result.screen === branch.expected.screen,
      database: result.quantity === branch.expected.quantity
        && isDeepStrictEqual(result.orders, branch.expected.orders)
        && result.attempts === branch.expected.attempts,
    };
    steps.push({ ...branch, action, result, checks });
    if (Object.values(checks).includes(false)) return { steps, outcome: 'failed' };
    last = result;
  }
  if (decide(last).length) throw Error('Path stopped before the final result');
  return { steps, outcome: last.screen };
}

type Trace = Awaited<ReturnType<typeof executePath>>;

export function compare(saved: Trace, replay: Trace) {
  const actions = (trace: Trace) => trace.steps.map(step => [step.choice, step.action]);
  const states = (trace: Trace) => trace.steps.map(step => step.result);
  return {
    actions: isDeepStrictEqual(actions(saved), actions(replay)),
    states: isDeepStrictEqual(states(saved), states(replay)),
    outcome: saved.outcome === replay.outcome,
  };
}

export class Coverage {
  #clicks = new Set<string>();
  #paths = new Set<string>();

  record(trace: Trace) {
    if (trace.outcome === 'failed') return;
    this.#clicks.add(JSON.stringify(trace.steps.map(step => step.action)));
    this.#paths.add(JSON.stringify(trace.steps.map(step => [step.action, step.choice.reply])));
  }

  counts() {
    return {
      distinctClickSequences: this.#clicks.size,
      distinctPathsWithReplies: this.#paths.size,
    };
  }
}
