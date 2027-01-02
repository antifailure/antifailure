// The process keeper.ts starts. It reads what is owed, one line each, waits for
// its input to close, and then undoes it all, newest first.

import { execFile } from 'node:child_process';
import { createInterface } from 'node:readline';
import { promisify } from 'node:util';
import { installApk } from './android.ts';
import type { Owed } from './keeper.ts';

const run = promisify(execFile);

// Closing the terminal is not a reason to leave an application on a phone.
for (const signal of ['SIGHUP', 'SIGINT', 'SIGTERM'] as const) process.on(signal, () => undefined);

const owed: Owed[] = [];
process.stdout.on('error', () => undefined);
for await (const line of createInterface({ input: process.stdin })) {
  let request: Owed | { install: { serial: string; apk: string; keepExisting: boolean } };
  try { request = JSON.parse(line); } catch { continue; }
  if ('install' in request) {
    const { serial, apk, keepExisting } = request.install;
    const installed = await installApk(serial, apk, { keepExisting }).then(() => true, () => false);
    process.stdout.write(installed ? 'ok' : 'failed');
  } else {
    owed.push(request);
  }
}
for (const one of owed.reverse()) {
  if (!await undone(one).catch(() => false)) process.stdout.write(`left ${one.name.replace(/\s+/g, ' ')}\n`);
}
process.stdout.write('done\n');

async function undone(one: Owed): Promise<boolean> {
  if ('end' in one) return end(one.end);
  const [file, ...args] = one.run;
  const ran = await run(file, args, { timeout: 30_000 }).then(() => true, () => false);
  if (!one.still) return ran;
  const [asks, ...what] = one.still.run;
  const { stdout } = await run(asks, what, { timeout: 30_000, maxBuffer: 32 * 1024 * 1024 });
  return !stdout.includes(one.still.says);
}

/** end stops a process and its children: asked first, then not asked. */
async function end(pid: number): Promise<boolean> {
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
  for (const until = Date.now() + 5_000; send(0) && Date.now() < until;) {
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  return !send(0);
}
