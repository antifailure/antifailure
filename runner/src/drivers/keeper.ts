// What a run owes a device, and the process that pays it.
//
// A run installs an application, forwards a port, starts a recording, and may
// start an emulator. Each of those outlives the runner, and the engine stops a
// runner it has given up on with a kill that no handler sees. So none of it is
// undone by the runner. A second process holds the list, in a session of its own,
// and acts when its input closes, which the operating system does for a runner
// that finished, crashed or was killed alike. There is one way to clean up, and
// every run takes it.
//
// Something is owed BEFORE it is done, so there is no moment in which it is done
// and nobody knows.

import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { fileURLToPath } from 'node:url';

/** One thing to undo: a command to run, or a process and its children to end. */
export type Owed =
  | { readonly run: readonly [string, ...string[]] }
  | { readonly end: number };

/** How long the runner waits for the list to be paid. Whatever is left is still
 *  paid after that, by a process that does not need the runner. */
const SETTLE_MS = 90_000;

export class Keeper {
  readonly #child: ChildProcess;
  #settled: Promise<void> | undefined;

  private constructor(child: ChildProcess) {
    this.#child = child;
  }

  /** start begins the second process. A device is not touched without one. */
  static async start(): Promise<Keeper> {
    const child = spawn(
      process.execPath,
      ['--experimental-strip-types', '--no-warnings', fileURLToPath(new URL('./keeperprocess.ts', import.meta.url))],
      { stdio: ['pipe', 'ignore', 'ignore'], detached: true, windowsHide: true },
    );
    // A write to a process that is gone is an event as well as a callback.
    child.stdin!.on('error', () => undefined);
    await once(child, 'spawn');
    // Neither may hold the runner open once everything else is finished.
    child.unref();
    (child.stdin as unknown as { unref?: () => void }).unref?.();
    return new Keeper(child);
  }

  /** owe adds to the list, and returns once the list has it even if this process
   *  ends on the next line. */
  async owe(owed: Owed): Promise<void> {
    await new Promise<void>((resolve, reject) => {
      this.#child.stdin!.write(`${JSON.stringify(owed)}\n`, (err) => (err ? reject(err) : resolve()));
    });
  }

  /** settle pays everything, newest first. Never throws: the run has its verdict. */
  settle(): Promise<void> {
    this.#settled ??= (async () => {
      const gone = this.#child.exitCode !== null ? Promise.resolve() : once(this.#child, 'exit');
      this.#child.stdin!.end();
      let timer: ReturnType<typeof setTimeout> | undefined;
      const late = new Promise<void>((resolve) => { timer = setTimeout(resolve, SETTLE_MS); });
      await Promise.race([gone, late]).catch(() => undefined);
      clearTimeout(timer);
    })();
    return this.#settled;
  }
}
