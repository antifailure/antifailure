// Running workflows at the same time, without running two of them at once for
// the same person.
//
// A workflow the manifest marks `independent: true` may share the machine with
// its neighbours: each one opens its own browser, its own cookies and its own
// evidence, so nothing it does is visible to another. Everything else keeps the
// order the manifest declared, because a dependent workflow may rely on what
// the ones before it left behind in the application.
//
// Two things stop an independent pair from overlapping even when both are
// allowed to run. The first is the limit: a browser is heavy, and a machine that
// starts thirty at once is a machine that times out all thirty. The second is a
// persona. Sign-in codes and magic links are routed by the persona's address in
// the inbox, so two workflows signing in as the same person can each consume the
// other's code. A task names the personas it signs in as as its locks, and a
// task waits while another running task holds one of them.

/** One unit of work the scheduler runs. Pure: nothing here knows what a
 *  workflow is, so the scheduler is tested with fake tasks and no browser. */
export interface Task<T> {
  /** True when this task may run alongside its neighbours. A false task runs
   *  alone, in its declared position. */
  readonly independent: boolean;
  /** Keys this task holds while it runs. Two running tasks that share a key
   *  never overlap. A task with no keys never waits on one. */
  readonly locks: readonly string[];
  /** Rank only against the last completed barrier, never whichever task
   * happened to finish first. Lower ranks start first. */
  rank?(previous: T | undefined): number;
  run(): Promise<T>;
}

/** schedule runs every task and resolves to their results in INPUT order, not
 *  in the order they finished.
 *
 *  The list is cut, in order, into segments. A maximal run of consecutive
 *  independent tasks is one parallel segment; every other task is a segment of
 *  its own. Segments run strictly one after another, so a dependent task starts
 *  only once everything declared before it has finished, and nothing declared
 *  after it starts until it has.
 *
 *  Inside a parallel segment at most `limit` tasks are in flight. Each time a
 *  slot opens, the highest priority task not yet started whose locks are all free is
 *  started, so a task waiting on a persona does not hold up a task that is
 *  free to go.
 *
 *  When a task rejects, the tasks already running are left to finish, nothing
 *  new starts, and the first error is rethrown. A failure never leaves a
 *  browser running that nobody is waiting on. */
export async function schedule<T>(tasks: readonly Task<T>[], limit: number): Promise<T[]> {
  const results = new Array<T>(tasks.length);
  const width = Number.isNaN(limit) || limit < 1 ? 1 : Math.floor(limit);
  let next = 0;
  while (next < tasks.length) {
    if (!tasks[next]!.independent) {
      // Alone by construction: nothing else is in flight, so there is no lock
      // to take and no slot to wait for.
      results[next] = await tasks[next]!.run();
      next += 1;
      continue;
    }
    let end = next;
    while (end < tasks.length && tasks[end]!.independent) end += 1;
    await runSegment(tasks, next, end, results, width);
    next = end;
  }
  return results;
}

/** runSegment runs tasks[from..to) with at most `width` in flight, honouring
 *  locks, and resolves once every one has settled. */
function runSegment<T>(
  tasks: readonly Task<T>[], from: number, to: number, results: T[], width: number,
): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    const pending: number[] = [];
    for (let i = from; i < to; i++) pending.push(i);
    // How many running tasks hold each key. A count rather than a flag, so two
    // running tasks that both name a key release it only when both are done.
    const previous = results[from - 1];
    const ranks = new Map(pending.map((i) => [i, tasks[i]!.rank?.(previous) ?? 0]));
    pending.sort((a, b) => ranks.get(a)! - ranks.get(b)!);
    const held = new Map<string, number>();
    let running = 0;
    let failure: { readonly error: unknown } | undefined;

    const release = (keys: readonly string[]) => {
      running -= 1;
      for (const key of keys) {
        const count = (held.get(key) ?? 0) - 1;
        if (count <= 0) held.delete(key);
        else held.set(key, count);
      }
      pump();
    };

    const start = (index: number) => {
      const task = tasks[index]!;
      const keys = [...new Set(task.locks)];
      running += 1;
      for (const key of keys) held.set(key, (held.get(key) ?? 0) + 1);
      // The executor runs now and turns a synchronous throw into a rejection,
      // so a task that fails before its first await is handled like any other.
      new Promise<T>((done) => done(task.run())).then(
        (value) => {
          results[index] = value;
          release(keys);
        },
        (error: unknown) => {
          failure ??= { error };
          release(keys);
        },
      );
    };

    const pump = () => {
      if (failure) {
        if (running === 0) reject(failure.error);
        return;
      }
      for (let p = 0; p < pending.length && running < width; ) {
        const index = pending[p]!;
        const blocked = tasks[index]!.locks.some((key) => (held.get(key) ?? 0) > 0);
        if (blocked) {
          p += 1;
          continue;
        }
        pending.splice(p, 1);
        start(index);
      }
      if (pending.length === 0 && running === 0) resolve();
    };

    pump();
  });
}

/** The most tasks a job may ask to run at once. Above this a browser per task
 *  is the limit, not the scheduler, and the machine is the thing that suffers. */
const MAX_CONCURRENCY = 16;
/** The default ceiling when nothing is asked for: a browser is heavy, so the
 *  default stays small even on a large machine. */
const DEFAULT_CONCURRENCY_CEILING = 4;

/** concurrencyFor says how many independent workflows may run at once.
 *
 *  An explicit value from the job wins, then AF_CONCURRENCY, then the smaller of
 *  four and the CPU count. A value that is not a positive whole number is
 *  refused with its source named. Silently treating a typo as the default would
 *  run a suite serially without a word, and treating it as a large number would
 *  start a browser per workflow. The result is capped at sixteen. */
export function concurrencyFor(
  explicit: number | undefined,
  env: Record<string, string | undefined>,
  cpus: number,
): number {
  if (explicit !== undefined) return capped(checked(explicit, "the job's concurrency"));
  const fromEnv = env.AF_CONCURRENCY;
  if (fromEnv !== undefined && fromEnv !== '') {
    // Quoted as typed, so a value that reads as a number to the eye ("0", " 2")
    // is shown exactly as the environment holds it.
    const parsed = /^\d+$/.test(fromEnv) ? Number(fromEnv) : Number.NaN;
    if (!Number.isInteger(parsed) || parsed < 1) {
      throw new Error(
        `AF_CONCURRENCY is "${fromEnv}", which is not a positive whole number of workflows to ` +
          'run at once. Set it to 1 to run them one after another.',
      );
    }
    return capped(parsed);
  }
  return capped(Math.max(1, Math.min(DEFAULT_CONCURRENCY_CEILING, cpus)));
}

function checked(value: number, source: string): number {
  if (!Number.isInteger(value) || value < 1) {
    throw new Error(
      `${source} is ${String(value)}, which is not a positive whole number of workflows to run at once.`,
    );
  }
  return value;
}

function capped(value: number): number {
  return Math.min(MAX_CONCURRENCY, value);
}
