import { existsSync, lstatSync } from 'node:fs';
import { runTerminal } from './terminal.ts';
import { discoverMenu, replayMenu, type TestMenu } from './terminal-menu.ts';

function label(value: unknown): value is string {
  return typeof value === 'string' && /^[ -~]{1,72}$/.test(value) &&
    value.trim() === value && !value.includes('"') && !value.includes('\\');
}

/** A separate entry point so a job document cannot opt into starting a local app. */
export async function runTestMenu(raw: string) {
  const doc = JSON.parse(raw);
  if (!doc || typeof doc !== 'object' ||
      Object.keys(doc).some(key => !['heading', 'checks', 'cols', 'replay'].includes(key)) ||
      !label(doc.heading) || !doc.checks || typeof doc.checks !== 'object' || Array.isArray(doc.checks) ||
      ![undefined, 80, 160].includes(doc.cols)) {
    throw new Error('Supply a heading, approved checks and optionally cols (80 or 160) and replay.');
  }
  const checks = new Map<string, string>();
  for (const [action, expected] of Object.entries(doc.checks)) {
    if (!label(action) || !label(expected)) throw new Error('Use short, plain menu labels and results.');
    checks.set(action, expected);
  }
  if (!checks.size || checks.size > 9) throw new Error('Approve one to nine menu choices.');

  if (process.platform !== 'linux' || !existsSync('/usr/bin/bwrap')) {
    throw new Error('Menu discovery needs Linux with Bubblewrap installed at /usr/bin/bwrap.');
  }
  if (!lstatSync('terminal-test-app', { throwIfNoEntry: false })?.isFile()) {
    throw new Error('Run from the folder containing the static executable terminal-test-app.');
  }
  const screen = { rows: 24, cols: doc.cols ?? 80 };
  const app: TestMenu = {
    heading: doc.heading, checks, screen,
    run: ({ workflows, ...options }) => runTerminal({
      ...options,
      workflows: workflows.map(workflow => ({
        ...workflow, screen, maxMs: 10_000,
        command: '/usr/bin/bwrap',
        args: [
          '--unshare-all', '--new-session', '--die-with-parent', '--clearenv',
          '--ro-bind', './terminal-test-app', '/app', '--remount-ro', '/', '/app',
        ],
      })),
    }),
  };
  const replay = 'replay' in doc ? doc.replay : await discoverMenu(app);
  const runs = await replayMenu(app, replay);
  return { replay, results: runs.map(run => run.result) };
}
