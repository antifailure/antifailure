// An app on the iOS Simulator, as the inspection drives one: through the same
// Appium session a workflow uses, with the simulator's own switches for text
// size and dark mode.

import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import type { IOSTarget } from '../drivers/ios.ts';
import { iosPlatform } from '../drivers/ios.ts';
import { WebDriverSession } from '../drivers/webdriver.ts';
import { decodePng } from './pixels.ts';
import { fromIOS, placed, roleOf } from './tree.ts';
import type { Life, NativeApp, Node, Screen } from './types.ts';

const run = promisify(execFile);

/** LARGE is the third of the five sizes offered to people who need larger text
 *  than the ordinary settings go to. */
const LARGE = 'accessibility-extra-large';

export async function openIOS(target: IOSTarget, serverURL: string, sessionTimeoutMs = 600_000): Promise<NativeApp> {
  const simctl = (...args: string[]) => run('xcrun', ['simctl', ...args], { timeout: 60_000, maxBuffer: 1 << 24 });
  const id = target.udid; const bundle = target.bundleId;
  const was = { size: (await simctl('ui', id, 'content_size')).stdout.trim(), look: (await simctl('ui', id, 'appearance')).stdout.trim() };
  // A question from the system would stand in front of the application and hide
  // everything behind it.
  await simctl('privacy', id, 'grant', 'all', bundle).catch(() => undefined);
  let session!: WebDriverSession;
  /** connect opens a session, and is called again when the driver's agent on the
   *  device has died. Apple's framework ends it, some of the time, when it is
   *  told that an application crashed, which is what this is here to find. */
  const connect = async () => {
    session = await WebDriverSession.create({ serverURL, timeoutMs: 60_000 }, { ...iosPlatform(target).capabilities(), 'appium:autoLaunch': false }, sessionTimeoutMs);
    // The driver waits for an application to be idle before it answers, which one
    // with a spinner never is. Waiting is the inspection's own business.
    await ask('/appium/settings', { settings: { waitForIdleTimeout: 0, animationCoolOffTimeout: 0 } });
  };
  const ask = async (path: string, body: unknown) => {
    const r = await fetch(`${serverURL.replace(/\/+$/, '')}/session/${session.id}${path}`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body), signal: AbortSignal.timeout(30_000) });
    if (!r.ok) throw new Error(`${path} answered ${r.status}: ${(await r.text()).slice(0, 200)}`);
  };
  await connect();
  let window = { x: 0, y: 0, width: 0, height: 0 }; let pasted = ''; let look: 'normal' | 'large_text' | 'dark' | 'turned' = 'normal';
  const clipboard = async () => (await simctl('pbpaste', id).catch(() => ({ stdout: '' }))).stdout;

  const app: NativeApp = {
    surface: 'ios', place: `ios://${bundle}`,
    async start() {
      const there = await session.execute('mobile: terminateApp', [{ bundleId: bundle }]).then(() => true, () => session.source().then(() => true, () => false));
      if (!there) { await session.quit(); await connect(); await session.execute('mobile: terminateApp', [{ bundleId: bundle }]).catch(() => undefined); }
      // Installed anew, because what the last question left in it would answer
      // the next one.
      if (target.app) { await simctl('uninstall', id, bundle); await simctl('install', id, target.app); await simctl('privacy', id, 'grant', 'all', bundle).catch(() => undefined); }
      await session.execute('mobile: launchApp', [{ bundleId: bundle, environment: { ...target.environment } }]);
      pasted = await clipboard();
    },
    async life(): Promise<Life> {
      // The agent can die of the same crash it is asked about, so the simulator
      // itself is asked when it does not answer.
      const state = await session.execute('mobile: queryAppState', [{ bundleId: bundle }]).then(Number, async (e: unknown) => {
        if (!(await simctl('spawn', id, 'launchctl', 'list')).stdout.includes(`UIKitApplication:${bundle}[`)) return 1;
        throw e;
      });
      if (state === 4) return 'front';
      if (state <= 1) return 'gone';
      const info = await session.execute('mobile: activeAppInfo') as { bundleId?: string };
      return info.bundleId === bundle ? 'front' : info.bundleId === 'com.apple.springboard' ? 'home' : 'away';
    },
    async screen(): Promise<Screen> { const s = fromIOS(await session.source()); window = s.window; return s; },
    async press(at) {
      const b = at.bounds; const w = window;
      const [x, y] = b ? [b.x + b.width / 2, b.y + b.height / 2] : [0, 0];
      // A tap goes to a place and meets whatever is there, as a finger does.
      if (b && at.visible !== false && x > 0 && y > 0 && x < w.width && y < w.height) { await session.execute('mobile: tap', [{ x, y }]); return; }
      const el = await element(at);
      await session.click(el);
    },
    async pressTwice(at) {
      const b = at.bounds;
      if (!b) throw new Error('there is no place to press twice');
      await session.execute('mobile: doubleTap', [{ x: b.x + b.width / 2, y: b.y + b.height / 2 }]);
    },
    async type(into, text) {
      const el = await element(into);
      await session.click(el); await session.clear(el); await session.sendKeys(el, text);
    },
    // The keys cover the lower half of the screen, and a person puts them away.
    async typed() { await session.execute('mobile: hideKeyboard', [{ keys: ['Done', 'done'] }]).catch(() => undefined); },
    async back() {
      const before = await app.screen(); const w = before.window;
      await session.execute('mobile: dragFromToForDuration', [{ duration: 0.1, fromX: 1, fromY: w.height / 2, toX: w.width * 0.9, toY: w.height / 2 }]);
      await new Promise((r) => setTimeout(r, 1_000));
      const now = await app.screen();
      if ([...placed(now.root)].map((p) => p.node.name).join() !== [...placed(before.root)].map((p) => p.node.name).join()) return;
      await session.execute('mobile: dragFromToForDuration', [{ duration: 0.1, fromX: w.width / 2, fromY: w.height * 0.15, toX: w.width / 2, toY: w.height * 0.95 }]);
      await new Promise((r) => setTimeout(r, 1_000));
    },
    async look(as) {
      if (as === look) return true;
      if (look === 'large_text') await simctl('ui', id, 'content_size', was.size || 'large');
      if (look === 'dark') await simctl('ui', id, 'appearance', 'light');
      if (look === 'turned') await ask('/orientation', { orientation: 'PORTRAIT' });
      look = 'normal';
      if (as === 'large_text') await simctl('ui', id, 'content_size', LARGE);
      if (as === 'dark') await simctl('ui', id, 'appearance', 'dark');
      // An application that stays upright refuses the turn, which is its right.
      if (as === 'turned') await ask('/orientation', { orientation: 'LANDSCAPE' }).catch(() => undefined);
      look = as;
      await new Promise((r) => setTimeout(r, 1_000));
      return true;
    },
    async leaveAndReturn() { await session.execute('mobile: backgroundApp', [{ seconds: 2 }]); return true; },
    async picture() { const p = await session.screenshot().catch(() => ''); return p ? decodePng(Buffer.from(p, 'base64')) : undefined; },
    async cut(screen) {
      const found = await session.execute('mobile: performAccessibilityAudit', [{ auditTypes: ['XCUIAccessibilityAuditTypeTextClipped'] }]).catch(() => undefined) as { element?: string; elementDescription?: string; elementAttributes?: { label?: string; name?: string }; compactDescription?: string }[] | undefined;
      if (process.env['AF_UI_NATIVE_DEBUG']) console.error('audit', JSON.stringify(found));
      if (!Array.isArray(found)) return undefined;
      const names = new Set([...placed(screen.root)].map((p) => p.node.name).filter(Boolean));
      return found.flatMap((f) => { const name = [f.elementAttributes?.label, ...[...(f.elementDescription ?? '').matchAll(/label: '([^']*)'|"([^"]+)"/g)].map((m) => m[1] ?? m[2])].find((n): n is string => !!n && names.has(n)); return name ? [{ name, shows: 'only a part of it' }] : []; });
    },
    async heard() {
      const now = await clipboard(); const copied = now !== pasted; pasted = now;
      return copied ? [{ what: 'copied' as const, detail: 'the clipboard' }] : [];
    },
    async close() {
      await session.execute('mobile: terminateApp', [{ bundleId: bundle }]).catch(() => undefined);
      await session.quit();
      if (was.size) await simctl('ui', id, 'content_size', was.size).catch(() => undefined);
      if (/^(?:light|dark)$/.test(was.look)) await simctl('ui', id, 'appearance', was.look).catch(() => undefined);
    },
  };
  return app;

  async function element(at: Node): Promise<string> {
    // By its kind and its place among its kind, which is how it was read.
    const s = await app.screen(); const same = [...placed(s.root)].map((p) => p.node).filter((n) => roleOf(n) === roleOf(at) && n.name === at.name);
    const nearest = same.sort((a, b) => far(a, at) - far(b, at))[0] ?? at; const b = nearest.bounds;
    const literal = at.name.includes("'") ? `"${at.name.replaceAll('"', '')}"` : `'${at.name}'`;
    const by = b ? `[@x='${b.x}' and @y='${b.y}' and @width='${b.width}']` : '';
    const el = await session.findElement({ using: 'xpath', value: `//*[@label=${literal} or @name=${literal} or @placeholderValue=${literal}]${by}` });
    if (!el) throw new Error(`"${at.name}" is no longer on the screen`);
    return el;
  }
}
const far = (a: Node, b: Node) => (a.bounds && b.bounds ? Math.abs(a.bounds.x - b.bounds.x) + Math.abs(a.bounds.y - b.bounds.y) : 0);
