// Only for trusted, disposable test apps. No manifest or saved replay can
// supply a binary, server, or permission to press a button.
import { createHash } from 'node:crypto';
import { isDeepStrictEqual } from 'node:util';
import { anchor } from '../explore.ts';
import { quotedParts, type Snapshot } from '../workflow.ts';
import { runDesktop, type DesktopJob } from './desktop.ts';
import { fingerprint } from './settle.ts';
import { ElectronError, openElectron } from './electron.ts';

export interface ElectronFixture {
  readonly executablePath: string;
  readonly entry: string;
  readonly baseURL: string;
  readonly checks: ReadonlyMap<string, string>;
  readonly settle?: DesktopJob['settle'];
}

interface Menu {
  readonly buttons: readonly string[];
  readonly screen: string;
}

function fixtureJob(fixture: ElectronFixture) {
  const { executablePath, entry, baseURL, settle } = fixture;
  const url = new URL(baseURL);
  if (url.protocol !== 'http:' || url.hostname !== '127.0.0.1' || url.username || url.password) {
    throw new Error('Electron discovery needs a local test server on 127.0.0.1.');
  }
  return {
    app: { kind: 'electron' as const, executablePath, args: [entry] },
    baseURL,
    ...(settle ? { settle } : {}),
    open: async (app) => {
      if (app.kind !== 'electron') throw new ElectronError('Expected an Electron fixture.');
      return openElectron(app, new Set(fixture.checks.keys()));
    },
  } satisfies Pick<DesktopJob, 'app' | 'baseURL' | 'settle' | 'open'>;
}

function menuOf(snapshot: Snapshot, checks: ElectronFixture['checks']): Menu {
  const buttons = snapshot.controls;
  if (snapshot.busy || snapshot.fields.length || snapshot.unnamed || !buttons.length ||
      buttons.length !== checks.size || new Set(buttons).size !== buttons.length ||
      buttons.some(name => !checks.get(name)?.trim())) {
    throw new ElectronError('The window must offer exactly the approved test buttons.');
  }
  const screen = createHash('sha256').update(fingerprint(snapshot)).digest('hex');
  return { buttons, screen };
}

export async function discoverElectron(fixture: ElectronFixture) {
  let menu: Menu | undefined;
  const [result] = await runDesktop({
    ...fixtureJob(fixture),
    workflows: [{ name: 'Read Electron buttons', description: 'Read the test menu.', expect: [] }],
    planner: {
      async next(_, snapshot) {
        menu = menuOf(snapshot, fixture.checks);
        return { kind: 'done', why: 'Read the test buttons without pressing any.' };
      },
    },
  });
  return { result: result!, menu };
}

export function receiptExpectation(text: string): string {
  // The workflow reader treats inner quotes as separate expectations.
  for (const candidate of [`"${text}"`, `“${text}”`]) {
    if (isDeepStrictEqual(quotedParts(candidate), [text])) return candidate;
  }
  throw new Error('The test receipt cannot be expressed as one literal expectation.');
}

export async function replayElectron(fixture: ElectronFixture, saved: unknown, button: string) {
  const expected = fixture.checks.get(button);
  if (!expected?.trim()) throw new Error('This button has no approved check.');
  const [result] = await runDesktop({
    ...fixtureJob(fixture),
    workflows: [{ name: button, description: button, expect: [receiptExpectation(expected)] }],
    planner: {
      async next(_, snapshot, history) {
        if (history.length) return { kind: 'stuck', why: 'Check the result of the press.' };
        const current = menuOf(snapshot, fixture.checks);
        if (!isDeepStrictEqual(saved, current) || !current.buttons.includes(button)) {
          throw new ElectronError('The Electron menu changed. Discover it again before replaying.');
        }
        return { kind: 'click', control: new RegExp(anchor(button).source), why: button };
      },
    },
  });
  return result!;
}
