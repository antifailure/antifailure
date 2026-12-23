// The process keeper.ts starts. It reads what is owed, one line each, waits for
// its input to close, and then undoes it all, newest first.

import { execFile } from 'node:child_process';
import { createInterface } from 'node:readline';
import { promisify } from 'node:util';
import type { Owed } from './keeper.ts';

const run = promisify(execFile);

// Closing the terminal is not a reason to leave an application on a phone.
for (const signal of ['SIGHUP', 'SIGINT', 'SIGTERM'] as const) process.on(signal, () => undefined);

const owed: Owed[] = [];
for await (const line of createInterface({ input: process.stdin })) {
  try { owed.push(JSON.parse(line) as Owed); } catch { /* the end of a line that was never finished */ }
}
for (const one of owed.reverse()) {
  if ('run' in one) {
    const [file, ...args] = one.run;
    await run(file, args, { timeout: 30_000 }).catch(() => undefined);
  } else {
    await end(one.end);
  }
}

/** end stops a process and its children: asked first, then not asked. */
async function end(pid: number): Promise<void> {
  const send = (signal: NodeJS.Signals | 0): boolean => {
    try {
      process.kill(process.platform === 'win32' ? pid : -pid, signal);
      return true;
    } catch {
      return false;
    }
  };
  send('SIGTERM');
  for (const until = Date.now() + 15_000; send(0) && Date.now() < until;) {
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  if (send(0)) send('SIGKILL');
}
