// An application held in memory, on a clock that only moves when somebody waits.
// The inspection that ships is what drives it, so what these tests prove is the
// inspection and not a copy of it.

import { inspectNative } from '../src/ui-native/inspect.ts';
import type { Backend, Call, Mode } from '../src/ui-native/backend.ts';
import type { Clock } from '../src/ui-native/bench.ts';
import type { Image, Life, Look, NativeApp, NativeReport, Node, Screen } from '../src/ui-native/types.ts';

export class World implements Clock {
  t = 0; #due: { at: number; run: () => void }[] = [];
  readonly calls: Call[] = []; #mode: Mode = 'pass'; #open = 0; #held: (() => void)[] = [];
  answers: (method: string, path: string, body: string) => { status: number; body?: unknown } = () => ({ status: 200 });
  now(): number { return this.t; }
  after(ms: number, run: () => void): void { this.#due.push({ at: this.t + ms, run }); }
  async sleep(ms: number): Promise<void> {
    const end = this.t + ms;
    for (;;) {
      const next = this.#due.filter((d) => d.at <= end).sort((a, b) => a.at - b.at)[0];
      if (!next) break;
      this.#due.splice(this.#due.indexOf(next), 1); this.t = Math.max(this.t, next.at); next.run();
      for (let i = 0; i < 5; i++) await Promise.resolve();
    }
    this.t = end; for (let i = 0; i < 5; i++) await Promise.resolve();
  }
  /** drop forgets what a closed application was still waiting for. */
  drop(): void { this.#due = []; this.#held = []; this.#open = 0; }
  ask(method: string, path: string, body = '', once = ''): Promise<{ ok: boolean; body: unknown }> {
    const call: Call = { method, path, body, once }; this.calls.push(call); this.#open++; const mode = this.#mode;
    return new Promise((ok, no) => this.after(50, () => { const answer = () => {
      this.#open--;
      if (mode === 'cut') { call.status = 0; no(new Error('cut')); return; }
      const a = mode === 'error' ? { status: 500 } : this.answers(method, path, body); call.status = a.status; ok({ ok: a.status < 400, body: (a as { body?: unknown }).body });
    }; if (mode === 'held' && this.#mode === 'held') this.#held.push(answer); else answer(); }));
  }
  backend(): Backend { return { url: 'http://fake', mode: (m) => { this.#mode = m; if (m !== 'held') for (const go of this.#held.splice(0)) go(); }, calls: () => this.calls, waiting: () => this.#open, close: async () => undefined }; }
}

export interface Part { readonly node: Partial<Node> & { readonly role: string }; readonly on?: () => void; readonly set?: (v: string) => void; readonly faint?: boolean | Look; readonly off?: Look; readonly cut?: Look | true; readonly parts?: readonly Part[] }
export const text = (name: string, more: Partial<Part> = {}): Part => ({ node: { role: 'text', name }, ...more });
export const title = (name: string): Part => ({ node: { role: 'heading', name } });
export const button = (name: string, on?: () => void, node: Partial<Node> = {}, more: Partial<Part> = {}): Part => ({ node: { role: 'button', name, ...node }, ...(on ? { on } : {}), ...more });
export const field = (name: string, value: string, set: (v: string) => void, node: Partial<Node> = {}): Part => ({ node: { role: 'textbox', name, value, ...node }, set });
export const group = (role: string, parts: readonly Part[], node: Partial<Node> = {}): Part => ({ node: { role, ...node }, parts });
export const spinner = (): Part => ({ node: { role: 'activityindicator' } });

/** Hands is what a running application can do to its world. */
export interface Hands { readonly world: World; look: Look; crash(): void; suspend(): void; leave(): void; heard(what: 'opened' | 'asked' | 'copied' | 'uncaught', detail: string): void }
export interface Running { view(): readonly Part[]; back?(): void; looked?(as: Look): void; returned?(): void }
export type Make = (h: Hands) => Running;

const WINDOW = { x: 0, y: 0, width: 400, height: 800 };

/** lag is how long this machine takes to read one screen. */
export function fakeApp(world: World, make: Make, lag = 0): NativeApp {
  let life: Life = 'gone'; let app: Running; let heard: { what: 'opened' | 'asked' | 'copied' | 'uncaught'; detail: string }[] = [];
  const parts = new Map<string, Part>(); let refs = 0; let drawn: { part: Part; node: Node }[] = [];
  const hands: Hands = { world, look: 'normal', crash() { life = 'gone'; }, suspend() { life = 'home'; }, leave() { life = 'away'; }, heard(what, detail) { heard.push({ what, detail }); } };
  const draw = (): Screen => {
    let y = 60; drawn = [];
    const one = (p: Part): Node => {
      const children = p.parts?.map(one); const at = p.off === hands.look ? 900 : y; if (!p.parts) y += 44;
      const node: Node = { name: '', enabled: true, visible: p.off !== hands.look && at < WINDOW.height, bounds: p.parts ? WINDOW : { x: 20, y: at, width: 300, height: 40 }, ...p.node, ref: String(++refs), ...(children ? { children } : {}) };
      parts.set(node.ref!, p); drawn.push({ part: p, node }); return node;
    };
    const root: Node = { role: 'application', name: '', children: app.view().map(one) };
    return { root, title: drawn.find((d) => d.node.role === 'heading')?.node.name ?? '', window: WINDOW };
  };
  // What comes back has been cleaned on the way, so it is known by its ref.
  const part = (n: Node) => parts.get(n.ref ?? '');
  const up = () => { if (life === 'gone') throw new Error('not running'); };
  return {
    surface: 'ios', place: 'ios://fake',
    async start() { world.drop(); heard = []; life = 'front'; app = make(hands); await world.sleep(10); },
    async life() { return life; },
    async screen() { up(); if (life === 'away') throw new Error('the window in front belongs to somebody else'); await world.sleep(lag); return draw(); },
    async press(at) { up(); part(at)?.on?.(); await world.sleep(20); },
    async pressTwice(at) { up(); part(at)?.on?.(); part(at)?.on?.(); await world.sleep(20); },
    async type(into, t) { up(); part(into)?.set?.(t); await world.sleep(20); },
    async back() { up(); app.back?.(); await world.sleep(20); },
    async look(as) { hands.look = as; if (life !== 'gone') app.looked?.(as); return true; },
    async leaveAndReturn() { up(); app.returned?.(); return true; },
    async picture(): Promise<Image> {
      draw(); const [width, height] = [100, 200]; const rgba = new Uint8Array(width * height * 4).fill(255);
      for (const { part, node } of drawn) {
        if (part.parts || part.faint === true || part.faint === hands.look || node.visible === false) continue;
        const b = node.bounds!; for (let y = Math.floor(b.y / 4) + 2; y < (b.y + b.height) / 4 - 2; y++) for (let x = 6; x < 60; x += 3) rgba.set([0, 0, 0, 255], (y * width + x) * 4);
      }
      return { width, height, rgba };
    },
    async cut() { return drawn.filter((d) => d.part.cut === true || d.part.cut === hands.look).map((d) => ({ name: d.node.name, shows: 'half' })); },
    async heard() { const h = heard; heard = []; return h; },
    async close() { life = 'gone'; },
  };
}

export async function inspectFake(make: Make, o: { readonly maxMs?: number; readonly answers?: World['answers']; readonly alone?: boolean; readonly lag?: number; readonly secrets?: readonly string[]; readonly credentials?: { readonly email?: string; readonly password?: string } } = {}): Promise<NativeReport> {
  const world = new World(); if (o.answers) world.answers = o.answers;
  return inspectNative({ app: fakeApp(world, make, o.lag), clock: world, seed: 'fake', maxMs: o.maxMs ?? 100 * 3_600_000, ...(o.alone ? {} : { backend: world.backend() }), ...(o.secrets ? { secrets: o.secrets } : {}), ...(o.credentials ? { credentials: o.credentials } : {}) });
}
