// An Electron application, as the inspection drives one: Chromium's own
// accessibility tree with the place of everything on it, and the few doors out
// of the application held shut, so that nothing opens on the machine it runs on.

import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { _electron as electron, type CDPSession, type ElectronApplication, type Page } from 'playwright';
import { launchContained, treeFrom, type ElectronTarget } from '../drivers/electron.ts';
import { normalizeRole, type AxNode } from '../drivers/ax.ts';
import { decodePng } from './pixels.ts';
import { placed, roleOf } from './tree.ts';
import { nobodys, ownPlaces } from './whose.ts';
import { within } from './within.ts';
import type { Life, NativeApp, Node, Rect, Screen } from './types.ts';

type Heard = { what: 'opened' | 'asked' | 'copied' | 'uncaught'; detail: string };
interface RawNode { readonly nodeId: string; readonly backendDOMNodeId?: number; readonly properties?: readonly { readonly name: string; readonly value?: { readonly value?: unknown } }[] }
/** Placing is what the document says about one node. */
export interface Placing { readonly bounds?: Rect; readonly secret: boolean; readonly scrolls: boolean; readonly choice: boolean }

/** electronScreen puts the two readings of one window together. Pure, so that it
 *  is tested on what Chromium really sent. */
export function electronScreen(nodes: readonly RawNode[], placing: ReadonlyMap<number, Placing>, window: Rect): Node {
  const raw = new Map(nodes.map((n) => [n.nodeId, n]));
  const turn = (a: AxNode): Node => {
    const r = raw.get(a.ref ?? ''); const p = r?.backendDOMNodeId === undefined ? undefined : placing.get(r.backendDOMNodeId);
    const has = (k: string) => { const v = r?.properties?.find((x) => x.name === k)?.value?.value; return v === undefined ? undefined : String(v); };
    // What opens or is held down shows in no name, and it is what changed.
    const state = ['expanded', 'pressed'].flatMap((k) => { const v = has(k); return v === undefined ? [] : [`${k} ${v}`]; }).join();
    const b = p?.bounds; const role = normalizeRole(a.role);
    return {
      ...a, role: p?.choice ? 'choice' : calm(role, has('modal') === 'true') ?? a.role, ref: String(r?.backendDOMNodeId ?? ''),
      ...(state && role !== 'text' ? { value: `${a.value ?? ''} ${state}`.trim() } : {}),
      ...(b ? { bounds: b, visible: b.width > 0 && b.height > 0 && b.x < window.width && b.y < window.height && b.x + b.width > 0 && b.y + b.height > 0 } : {}),
      ...(has('selected') === 'true' ? { selected: true } : {}), ...(p?.secret ? { secret: true } : {}), ...(p?.scrolls ? { scrolls: true } : {}),
      ...(a.children ? { children: a.children.map(turn) } : {}),
    } as Node;
  };
  return turn(treeFrom(nodes as Parameters<typeof treeFrom>[0], new Set()));
}

/** calm names what stands on a page rather than over it. A live region is called
 *  an alert there, a menu can be a list down
 *  the side, and a table's rows are for reading. */
const calm = (role: string, modal: boolean): string | undefined => (role === 'alert' ? 'status' : role === 'menu' || (role === 'dialog' && !modal) ? 'group' : role === 'row' ? 'listitem' : role === 'cell' || role === 'gridcell' ? 'text' : undefined);

export async function openElectronApp(target: ElectronTarget & { readonly env: Readonly<Record<string, string>> }): Promise<NativeApp> {
  let app: ElectronApplication | undefined; let home = ''; let died = false; let page: Page | undefined; let cdp: CDPSession | undefined; const of = new WeakMap<Page, CDPSession>();
  let mine: Heard[] = []; const timeout = target.timeoutMs ?? 30_000; let size: readonly [number, number] | undefined;

  const stop = async () => {
    const old = app; app = undefined; page = undefined; cdp = undefined;
    if (old) await within(5_000, old.close(), 'closing').catch(() => old.process().kill('SIGKILL'));
    if (home) await rm(home, { recursive: true, force: true, maxRetries: 3 }).catch(() => undefined);
    home = '';
  };
  const watch = (p: Page) => {
    p.on('pageerror', (e) => mine.push({ what: 'uncaught', detail: e.message }));
    p.on('crash', () => { died = true; });
    p.on('dialog', (d) => { mine.push({ what: 'asked', detail: d.message() }); void d.dismiss().catch(() => undefined); });
  };
  // The newest window is what a person looks at. When it is somebody else's,
  // nothing is read, pressed or typed until the application is started again.
  let own: (address: string) => boolean = () => false;
  const newest = () => app?.windows().filter((w) => !w.isClosed() && !nobodys(w.url())).at(-1);
  const current = async (): Promise<{ readonly page: Page; readonly cdp: CDPSession }> => {
    const p = newest();
    if (!p) throw new Error('the application has no window');
    if (!own(p.url())) throw new Error('the window in front belongs to somebody else');
    if (p !== page || !cdp) { page = p; cdp = of.get(p) ?? await p.context().newCDPSession(p); of.set(p, cdp); await cdp.send('Accessibility.enable'); }
    return { page: p, cdp };
  };

  const self: NativeApp = {
    surface: 'desktop', place: 'electron://app',
    async start() {
      await stop(); mine = []; died = false;
      // A home of its own, so that it neither reads nor changes what the person
      // at this machine keeps in the same application.
      home = await mkdtemp(join(tmpdir(), 'af-native-'));
      const now = await launchContained(() => electron.launch({ executablePath: target.executablePath, args: [`--user-data-dir=${home}`, ...(target.args ?? [])], ...(target.cwd ? { cwd: target.cwd } : {}), env: { ...target.env }, timeout }));
      app = now; now.windows().forEach(watch); now.on('window', watch);
      await now.evaluate(({ shell, dialog, clipboard }) => {
        const heard: { what: string; detail: string }[] = []; (globalThis as unknown as { __af: unknown }).__af = heard;
        const say = (what: string, detail: unknown) => { heard.push({ what, detail: String(detail) }); };
        shell.openExternal = async (u: string) => { say('opened', u); }; shell.openPath = async (p: string) => { say('opened', p); return ''; }; shell.showItemInFolder = (p: string) => { say('opened', p); };
        const box = (a: unknown[]) => { const o = a.at(-1) as { message?: string; detail?: string; cancelId?: number }; say('asked', [o.message, o.detail].filter(Boolean).join('\n')); return o.cancelId ?? 0; };
        // Somebody who is asked and says no.
        Object.assign(dialog, {
          showMessageBox: async (...a: unknown[]) => ({ response: box(a), checkboxChecked: false }), showMessageBoxSync: (...a: unknown[]) => box(a),
          showErrorBox: (t: string, c: string) => say(/JavaScript error/i.test(t) ? 'uncaught' : 'asked', `${t}\n${c}`.split('\n    at ')[0]),
          showOpenDialog: async () => { say('asked', 'which file to open'); return { canceled: true, filePaths: [] }; }, showOpenDialogSync: () => { say('asked', 'which file to open'); return undefined; },
          showSaveDialog: async () => { say('asked', 'where to save'); return { canceled: true, filePath: '' }; }, showSaveDialogSync: () => { say('asked', 'where to save'); return ''; },
        });
        clipboard.writeText = () => { say('copied', 'text'); };
        process.on('unhandledRejection', (e) => say('uncaught', e instanceof Error ? e.message : e));
      });
      const w = await now.firstWindow({ timeout });
      await w.waitForLoadState('domcontentloaded', { timeout });
      own = ownPlaces(w.url(), target.env['AF_BASE_URL'] ? [target.env['AF_BASE_URL']] : []);
      const quiet = () => { const c = navigator.clipboard as unknown as { writeText?: unknown } | undefined; if (c) Object.defineProperty(c, 'writeText', { configurable: true, value: async () => { (window as unknown as { __afCopied?: number }).__afCopied = ((window as unknown as { __afCopied?: number }).__afCopied ?? 0) + 1; } }); };
      await w.addInitScript(quiet); await w.evaluate(quiet).catch(() => undefined);
    },
    async life(): Promise<Life> {
      const p = app?.process();
      if (!p || died || (p.exitCode ?? 0) !== 0 || p.signalCode) return 'gone';
      // It ended as one does that was told to, or it shut its last window.
      if (p.exitCode === 0 || app!.windows().every((w: Page) => w.isClosed())) return 'home';
      const top = newest();
      return top && !own(top.url()) ? 'away' : 'front';
    },
    screen: () => within(30_000, read(), 'reading the window'),
    async point(at) { const { page: p } = await current(); const [x, y] = await place(at); await p.mouse.move(x, y); },
    async press(at) { const { page: p } = await current(); const [x, y] = await place(at); await p.mouse.click(x, y); },
    async pressTwice(at) { const { page: p } = await current(); const [x, y] = await place(at); await p.mouse.dblclick(x, y); },
    async type(into, text) {
      const { page: p } = await current(); const [x, y] = await place(into);
      await p.mouse.click(x, y); await p.keyboard.press(process.platform === 'darwin' ? 'Meta+A' : 'Control+A'); await p.keyboard.press('Backspace');
      // Asked again, because the click may have led away.
      if (!own(p.url()) || (await current()).page !== p) throw new Error('the window in front belongs to somebody else'); await p.keyboard.insertText(text);
    },
    async back() { const { page: p } = await current(); await p.keyboard.press('Escape'); await p.keyboard.press('Alt+ArrowLeft'); await new Promise((r) => setTimeout(r, 500)); },
    async look(as) {
      const { page: p } = await current();
      await p.emulateMedia({ colorScheme: as === 'dark' ? 'dark' : 'light' });
      const got = await app!.evaluate(({ BrowserWindow, nativeTheme }, o) => {
        const w = BrowserWindow.getAllWindows().filter((x: { isDestroyed(): boolean }) => !x.isDestroyed()).at(-1);
        if (!w) return undefined;
        nativeTheme.themeSource = o.as === 'dark' ? 'dark' : 'light';
        w.webContents.setZoomFactor(o.as === 'large_text' ? 1.5 : 1);
        const now = w.getContentSize() as [number, number]; const [mw, mh] = w.getMinimumSize() as [number, number];
        if (o.as === 'turned') { if (!w.isResizable()) return { now, ok: false }; w.setContentSize(Math.max(mw, Math.min(now[0], 640)), Math.max(mh, Math.min(now[1], 480))); } else if (o.size) w.setContentSize(o.size[0], o.size[1]);
        return { now, ok: true };
      }, { as, size });
      if (got && as === 'turned' && got.ok) size = got.now; else size = undefined;
      await new Promise((r) => setTimeout(r, 400));
      return got?.ok ?? false;
    },
    async leaveAndReturn() {
      const { page: p } = await current();
      await app!.evaluate(({ BrowserWindow }) => { const w = BrowserWindow.getAllWindows().at(-1); w?.hide(); w?.emit('blur'); });
      await p.evaluate(() => { window.dispatchEvent(new Event('blur')); }).catch(() => undefined); await new Promise((r) => setTimeout(r, 1_000));
      await app!.evaluate(({ BrowserWindow }) => { const w = BrowserWindow.getAllWindows().at(-1); w?.showInactive(); w?.emit('focus'); });
      await p.evaluate(() => { window.dispatchEvent(new Event('focus')); }).catch(() => undefined); await new Promise((r) => setTimeout(r, 500));
      return true;
    },
    async picture() {
      const { page: p } = await current();
      // A zoomed window is photographed by itself. The other way measures in
      // pixels of its own and cuts the picture short.
      const own = await within(10_000, app!.evaluate(async ({ BrowserWindow }) => { const w = BrowserWindow.getAllWindows().at(-1); return w && w.webContents.getZoomFactor() !== 1 ? (await w.webContents.capturePage()).toPNG().toString('base64') : ''; }), 'the picture').catch(() => '');
      if (own) return decodePng(Buffer.from(own, 'base64'));
      return p.screenshot({ type: 'png', timeout: 15_000 }).then(decodePng).catch(() => undefined);
    },
    async cut() {
      const { page: p } = await current();
      return p.evaluate(() => [...document.querySelectorAll<HTMLElement>('body *')].flatMap((e) => {
        const t = [...e.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent ?? '').join(' ').replace(/\s+/g, ' ').trim(); const s = getComputedStyle(e);
        if (!t || !e.checkVisibility({ visibilityProperty: true, opacityProperty: true }) || e.clientWidth < 4 || !/hidden|clip/.test(s.overflowX + s.overflowY)) return [];
        const wide = e.scrollWidth > e.clientWidth + 2 && /hidden|clip/.test(s.overflowX); const tall = e.scrollHeight > e.clientHeight + 4 && /hidden|clip/.test(s.overflowY) && e.scrollHeight > 1.3 * e.clientHeight;
        // The way to hide words from everybody but a screen reader.
        if ((!wide && !tall) || e.clientHeight < 4) return [];
        const share = wide ? e.clientWidth / e.scrollWidth : e.clientHeight / e.scrollHeight;
        return [{ name: (e.closest('button, a, [role=button]') as HTMLElement | null)?.getAttribute('aria-label') ?? t, shows: `about ${Math.round(share * 100)} percent of it` }];
      }));
    },
    async heard() {
      const out = [...mine]; mine = [];
      out.push(...await within(3_000, app?.evaluate(() => (globalThis as unknown as { __af?: Heard[] }).__af?.splice(0) ?? []) ?? Promise.resolve([]), 'asking').catch(() => [] as Heard[]));
      const copied = await within(3_000, page?.evaluate(() => { const w = window as unknown as { __afCopied?: number }; const n = w.__afCopied ?? 0; w.__afCopied = 0; return n; }) ?? Promise.resolve(0), 'asking').catch(() => 0);
      if (copied > 0) out.push({ what: 'copied', detail: 'text' });
      return out;
    },
    close: stop,
  };
  return self;

  async function read(): Promise<Screen> {
    const { page: p, cdp: c } = await current();
    const [tree, snap, metrics, title] = await Promise.all([
      c.send('Accessibility.getFullAXTree') as unknown as Promise<{ nodes: RawNode[] }>,
      c.send('DOMSnapshot.captureSnapshot', { computedStyles: ['overflow-x', 'overflow-y'], includeDOMRects: false }),
      p.evaluate(() => ({ width: innerWidth, height: innerHeight, x: scrollX, y: scrollY, long: document.documentElement.scrollHeight > innerHeight + 2 || document.documentElement.scrollWidth > innerWidth + 2, page: document.documentElement.getBoundingClientRect().width })), p.title(),
    ]);
    const window: Rect = { x: 0, y: 0, width: metrics.width, height: metrics.height };
    const placing = new Map<number, Placing>(); const str = (i: number | undefined) => (i === undefined || i < 0 ? '' : snap.strings[i] ?? '');
    const doc = snap.documents[0]!; const n = doc.nodes; const parent = n.parentIndex ?? []; const at = new Map((doc.layout.nodeIndex).map((node, i) => [node, i]));
    const flows = (i: number): string => { const l = at.get(i); return l === undefined ? '' : (doc.layout.styles[l] ?? []).map(str).join(' '); };
    const top = (n.nodeName ?? []).findIndex((x) => str(x) === 'HTML'); const body = (n.nodeName ?? []).findIndex((x) => str(x) === 'BODY');
    // The snapshot has its own idea of a pixel when the window is zoomed. The
    // page itself was measured both ways, so it says which.
    const wide = doc.layout.bounds[at.get(top) ?? -1]?.[2]; const zoom = wide && metrics.page ? wide / metrics.page : 1;
    // A page no longer than its window has nowhere to go, whatever a part of it cuts.
    const pageScrolls = metrics.long && !/hidden|clip/.test(`${flows(top)} ${flows(body)}`);
    const scrolls: boolean[] = [];
    (n.backendNodeId ?? []).forEach((backend, i) => {
      scrolls[i] = (i !== top && i !== body && /auto|scroll/.test(flows(i))) || (parent[i] !== undefined && parent[i]! >= 0 ? scrolls[parent[i]!]! : pageScrolls);
      const l = at.get(i); const b = l === undefined ? undefined : doc.layout.bounds[l]; const attrs = n.attributes?.[i] ?? []; let type = '';
      for (let k = 0; k + 1 < attrs.length; k += 2) if (str(attrs[k]) === 'type') type = str(attrs[k + 1]);
      placing.set(backend, { secret: str(n.nodeName?.[i]) === 'INPUT' && type === 'password', choice: str(n.nodeName?.[i]) === 'SELECT', scrolls: scrolls[i]!,
        ...(b ? { bounds: { x: b[0]! / zoom - metrics.x, y: b[1]! / zoom - metrics.y, width: b[2]! / zoom, height: b[3]! / zoom } } : {}) });
    });
    const root = electronScreen(tree.nodes, placing, window);
    // Every screen of one window has the window's title, so the heading says more.
    const heading = [...placed(root)].find((x) => roleOf(x.node) === 'heading' && x.node.name.trim() && x.node.visible !== false)?.node.name.trim();
    return { root, title: heading ?? title, window };
  }

  async function place(at: Node): Promise<readonly [number, number]> {
    const { cdp: c } = await current(); const backendNodeId = Number(at.ref);
    await c.send('DOM.scrollIntoViewIfNeeded', { backendNodeId }).catch(() => undefined);
    const { quads } = await c.send('DOM.getContentQuads', { backendNodeId }); const q = quads[0];
    if (!q) throw new Error(`"${at.name}" is not drawn`);
    return [(q[0]! + q[2]! + q[4]! + q[6]!) / 4, (q[1]! + q[3]! + q[5]! + q[7]!) / 4];
  }
}
