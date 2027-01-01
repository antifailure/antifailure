import { createHash } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';
import { parseXml, type XmlElement } from './axsource.ts';
import { iosPlatform } from './ios.ts';
import { SETTLE_BUDGET_MS, SETTLE_QUIET_MS } from './settle.ts';
import { WebDriverSession } from './webdriver.ts';

const maxDepth = 5;
const maxPaths = 32;
const button = /^af-test-[a-z0-9-]{1,64}$/;
const digest = (value: unknown) => createHash('sha256').update(JSON.stringify(value)).digest('hex');

interface Path {
  actions: string[];
  screens: string[];
}

interface Baseline {
  version: 1;
  app: string;
  paths: Path[];
  limited: boolean;
}

type Result =
  | { verdict: 'recorded'; baseline: Baseline }
  | { verdict: 'pass'; paths: number }
  | { verdict: 'fail' | 'blocked'; detail: string };

function valid(saved: unknown, app: string): saved is Baseline {
  const data = saved as Partial<Baseline> | null;
  return data?.version === 1 && data.app === app && typeof data.limited === 'boolean'
    && Array.isArray(data.paths) && data.paths.length > 0 && data.paths.length <= maxPaths
    && data.paths.every((path: Path) =>
      Array.isArray(path?.actions) && path.actions.length > 0 && path.actions.length <= maxDepth
      && path.actions.every(id => typeof id === 'string' && button.test(id))
      && Array.isArray(path.screens) && path.screens.length === path.actions.length + 1
      && path.screens.every(hash => typeof hash === 'string' && /^[0-9a-f]{64}$/.test(hash)));
}

function readScreen(source: string) {
  const actions = new Set<string>();
  const content: unknown[] = [];
  let busy = false;
  function visit({ tag, attrs, children }: XmlElement) {
    if (attrs.visible === 'false' || tag === 'XCUIElementTypeKeyboard') return;
    if (tag === 'XCUIElementTypeActivityIndicator') busy = true;
    const { name, label, value, enabled, selected, visible } = attrs;
    if (tag === 'XCUIElementTypeButton' && enabled === 'true' && visible === 'true'
      && name && button.test(name)) {
      if (actions.has(name)) throw new Error('Ambiguous test button');
      actions.add(name);
    }
    if (name || label || value) content.push([tag, name, label, value, enabled, selected]);
    children.forEach(visit);
  }
  const root = parseXml(source);
  const app = root.tag === 'AppiumAUT' ? root.children[0] : root;
  if (app?.tag !== 'XCUIElementTypeApplication') throw new Error('No app tree');
  visit(app);
  if (!content.length) throw new Error('Empty screen');
  const ids = [...actions].sort();
  return { ids, busy, hash: digest([ids, content]) };
}

interface Options {
  udid: string;
  bundleId: string;
  port: number;
  quietMs?: number;
  observeMs?: number;
  replay?: unknown;
}

export async function runIOSPaths(options: Options): Promise<Result> {
  const { udid, bundleId, port, quietMs = SETTLE_QUIET_MS, replay } = options;
  const app = digest(bundleId);
  if ('replay' in options && !valid(replay, app)) {
    return { verdict: 'blocked', detail: 'Invalid paths or wrong test app.' };
  }
  const saved = replay as Baseline | undefined;
  const platform = iosPlatform({ udid, bundleId, environment: { AF_IOS_DISCOVERY: '1' } });
  let session: WebDriverSession | undefined;
  let detail = 'Could not start Appium with XCUITest. Check the simulator and installed app.';
  try {
    if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error('Invalid port');
    session = await WebDriverSession.create(
      { serverURL: 'http://127.0.0.1:' + port, redirect: 'error' },
      { ...platform.capabilities(), 'appium:autoLaunch': false }, 480_000,
    );
    const driver = session;
    async function foreground() {
      const info = await driver.execute('mobile: activeAppInfo') as { bundleId?: string };
      if (info?.bundleId !== bundleId) throw new Error('Outside the test app');
    }
    async function screen(afterTap = false) {
      // Two identical reads can both show the same loading screen.
      const until = Date.now() + (afterTap ? options.observeMs ?? SETTLE_BUDGET_MS : 0);
      const end = until + SETTLE_BUDGET_MS;
      let previous = '';
      do {
        await foreground();
        const current = readScreen(await driver.source());
        if (!current.busy && current.hash === previous && Date.now() >= until) return current;
        previous = current.hash;
        await delay(quietMs);
      } while (Date.now() < end);
      throw new Error('Unstable screen');
    }

    const paths: Path[] = [];
    const pending: Path[] = [];
    const seen = new Set<string>();
    let limited = false;
    function expand(path: Path, current: ReturnType<typeof readScreen>) {
      if (seen.has(current.hash)) return;
      seen.add(current.hash);
      for (const id of current.ids) {
        if (pending.length >= maxPaths || path.actions.length >= maxDepth) {
          limited = true;
          break;
        }
        pending.push({ actions: [...path.actions, id], screens: path.screens });
      }
    }

    detail = 'Could not read a stable screen in the test app. Check Appium and unique test button names.';
    if (saved) {
      pending.push(...saved.paths);
    } else {
      await platform.restart(driver);
      const first = await screen();
      expand({ actions: [], screens: [first.hash] }, first);
      if (!pending.length) return { verdict: 'blocked', detail: 'No visible, enabled af-test- buttons.' };
    }

    // Each queued path starts from launch, so siblings never inherit a previous tap.
    for (const [index, path] of pending.entries()) {
      detail = 'Could not restart or read the test app for path ' + (index + 1) + '.';
      await platform.restart(driver);
      let current = await screen();
      const screens = [current.hash];
      for (const [step, id] of path.actions.entries()) {
        const where = 'Path ' + (index + 1) + ', step ' + (step + 1) + ' (' + id + '): ';
        if (current.hash !== path.screens[step] || !current.ids.includes(id)) {
          return { verdict: saved ? 'fail' : 'blocked', detail: where + 'starting screen changed before tap.' };
        }
        detail = where + 'Appium could not tap or read a stable screen in the test app.';
        const element = await driver.findElement({
          using: 'xpath',
          value: "//XCUIElementTypeButton[@enabled='true' and @visible='true' and @name='" + id + "']",
        });
        if (!element) throw new Error('Button disappeared');
        await foreground();
        try {
          await driver.click(element);
          current = await screen(true);
        } catch {
          if (await platform.ended?.(driver)) {
            return { verdict: 'fail', detail: where + 'the app stopped running after the tap.' };
          }
          return { verdict: 'blocked', detail };
        }
        screens.push(current.hash);
        if (path.screens[step + 1] && current.hash !== path.screens[step + 1]) {
          return { verdict: saved ? 'fail' : 'blocked', detail: where + 'screen after tap differs from the saved result.' };
        }
      }
      const recorded = { actions: path.actions, screens };
      paths.push(recorded);
      if (!saved) expand(recorded, current);
    }
    return saved ? { verdict: 'pass', paths: paths.length }
      : { verdict: 'recorded', baseline: { version: 1, app, paths, limited } };
  } catch {
    // Appium errors can contain the entire screen.
    return { verdict: 'blocked', detail };
  } finally {
    await session?.quit();
  }
}
