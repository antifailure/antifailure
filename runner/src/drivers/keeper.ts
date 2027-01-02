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

/** One thing to undo: a command to run, or a process and its children to end. The
 *  name is what a person is told is left when it could not be undone. `still` asks
 *  afterwards, and is the answer where there is one: a command that takes away
 *  something that was never there fails, and nothing is left. */
export type Owed = { readonly name: string } & (
  | {
      readonly run: readonly [string, ...string[]];
      readonly still?: { readonly run: readonly [string, ...string[]]; readonly says: string };
    }
  | { readonly end: number });

/** How long the runner waits for the list to be paid. Whatever is left is still
 *  paid after that, by a process that does not need the runner. */
const SETTLE_MS = 90_000;

export class Keeper {
  readonly #child: ChildProcess;
  #settled: Promise<readonly string[]> | undefined;

  private constructor(child: ChildProcess) {
    this.#child = child;
  }

  /** start begins the second process. A device is not touched without one. */
  static async start(): Promise<Keeper> {
    const child = spawn(
      process.execPath,
      ['--experimental-strip-types', '--no-warnings', fileURLToPath(new URL('./keeperprocess.ts', import.meta.url))],
      { stdio: ['pipe', 'pipe', 'ignore'], detached: true, windowsHide: true },
    );
    // A write to a process that is gone is an event as well as a callback.
    child.stdin!.on('error', () => undefined);
    await once(child, 'spawn');
    // Neither may hold the runner open once everything else is finished.
    child.unref();
    for (const end of [child.stdin, child.stdout]) (end as unknown as { unref?: () => void }).unref?.();
    return new Keeper(child);
  }

  /** owe adds to the list, and returns once the list has it even if this process
   *  ends on the next line. */
  async owe(owed: Owed): Promise<void> {
    await new Promise<void>((resolve, reject) => {
      this.#child.stdin!.write(`${JSON.stringify(owed)}\n`, (err) => (err ? reject(err) : resolve()));
    });
  }

  /** Wait for installation in the cleanup process. If the runner dies while
   *  adb is busy, uninstall must follow the commit, not race it. */
  async install(serial: string, apk: string, keepExisting = false): Promise<void> {
    const output = this.#child.stdout!;
    const answer = new Promise<boolean>(resolve => {
      const closed = () => resolve(false);
      this.#child.once('close', closed);
      output.once('data', (chunk: Buffer) => {
        this.#child.off('close', closed);
        resolve(String(chunk) === 'ok');
      });
    });
    await new Promise<void>((resolve, reject) => {
      this.#child.stdin!.write(JSON.stringify({ install: { serial, apk, keepExisting } }) + '\n',
        err => err ? reject(err) : resolve());
    });
    this.#child.ref();
    try {
      if (!await answer) throw new Error('Android could not install the test APK.');
    } finally {
      this.#child.unref();
    }
  }

  /** settle pays everything, newest first, and answers with the names of what is
   *  left. Never throws: the run has its verdict. */
  settle(): Promise<readonly string[]> {
    this.#settled ??= (async () => {
      let said = '';
      this.#child.stdout!.on('data', (piece: Buffer) => { said += String(piece); });
      const gone = once(this.#child, 'close').then(() => true, () => false);
      this.#child.stdin!.end();
      let timer: ReturnType<typeof setTimeout> | undefined;
      const late = new Promise<false>((resolve) => { timer = setTimeout(() => resolve(false), SETTLE_MS); });
      const finished = await Promise.race([gone, late]);
      clearTimeout(timer);
      // Its last line says it came to the end, so an end it did not come to is not
      // taken for one with nothing left.
      const lines = said.split('\n').filter(Boolean);
      const whole = finished && lines.at(-1) === 'done';
      const left = lines.filter((line) => line.startsWith('left ')).map((line) => line.slice(5));
      return whole ? left : [...left, 'whatever the clean-up had not reached yet'];
    })();
    return this.#settled;
  }
}
