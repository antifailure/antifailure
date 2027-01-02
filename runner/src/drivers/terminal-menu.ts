import { nullSink } from '../live.ts';
import { judge } from '../workflow.ts';
import type { WorkflowResult } from '../execute.ts';
import type { TerminalJob, TerminalScreen, TerminalWorkflow } from './terminal.ts';

/** Supplied by test code only, never by the saved menu or a job document. */
export interface TestMenu {
  readonly run: (job: Pick<TerminalJob, 'requiredOpening' | 'live'> & {
    workflows: Pick<TerminalWorkflow, 'name' | 'input' | 'expect'>[];
  }) => Promise<WorkflowResult[]>;
  readonly screen: TerminalScreen;
  readonly heading: string;
  readonly checks: ReadonlyMap<string, string>;
}

export function menuChoices(app: TestMenu, opening: string) {
  const [heading, ...lines] = opening.split('\n');
  if (heading !== app.heading || !lines.length || lines.length !== app.checks.size || lines.length > 9) {
    throw new Error('Expected the complete test menu. No key was sent.');
  }
  const keys = new Set<string>();
  const actions = new Set<string>();
  return lines.map(line => {
    const match = /^([1-9])\. (.+)$/.exec(line);
    const key = match?.[1];
    const action = match?.[2];
    if (!key || !action || !app.checks.has(action) || keys.has(key) || actions.has(action)) {
      throw new Error('Unknown or duplicate menu choice. No key was sent.');
    }
    keys.add(key);
    actions.add(action);
    return { key, action };
  });
}

export async function discoverMenu(app: TestMenu) {
  let opening = '';
  const [probe] = await app.run({
    live: {
      ...nullSink(),
      step(_, event) {
        if (event.action === 'screen') opening = event.text;
      },
    },
    workflows: [{ name: 'Read menu', expect: [JSON.stringify(app.heading)] }],
  });
  if (!probe || probe.outcome.verdict !== 'pass') {
    throw new Error('Could not read the test menu. Check the app, heading and terminal setup.');
  }
  menuChoices(app, opening);
  return { rows: app.screen.rows, cols: app.screen.cols, opening };
}

export async function replayMenu(app: TestMenu, saved: unknown) {
  if (!saved || typeof saved !== 'object' || Object.keys(saved).length !== 3 ||
      !('rows' in saved) || saved.rows !== app.screen.rows ||
      !('cols' in saved) || saved.cols !== app.screen.cols ||
      !('opening' in saved) || typeof saved.opening !== 'string' ||
      saved.opening.length > app.screen.rows * (app.screen.cols + 1)) {
    throw new Error('Invalid menu or terminal size. No key was sent.');
  }
  const choices = menuChoices(app, saved.opening);
  for (const expected of app.checks.values()) {
    if (judge(JSON.stringify(expected), saved.opening) === 'met') {
      throw new Error('An expected result is already on the menu. No key was sent.');
    }
  }
  const results = await app.run({
    requiredOpening: saved.opening,
    workflows: choices.map(({ key, action }) => ({
      name: action, input: [key], expect: [JSON.stringify(app.checks.get(action)!)],
    })),
  });
  return choices.map((choice, i) => ({ ...choice, result: results[i]! }));
}
