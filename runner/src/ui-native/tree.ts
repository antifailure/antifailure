// The screen as an inspection reads it: the platform's own accessibility tree
// with where everything is, and the questions asked of it.

import { normalizeRole } from '../drivers/ax.ts';
import { parseXml, type XmlElement } from '../drivers/axsource.ts';
import type { Node, Rect, Screen } from './types.ts';

const PRESSED: ReadonlySet<string> = new Set(['button', 'link', 'menuitem', 'tab', 'popupbutton', 'switch', 'checkbox', 'radio', 'cell', 'row', 'disclosuretriangle']);
const TYPED: ReadonlySet<string> = new Set(['textbox', 'combobox', 'textview', 'searchbox', 'spinbutton']);
const SAID: ReadonlySet<string> = new Set(['text', 'heading', 'button', 'link', 'cell', 'row', 'tab', 'listitem', 'paragraph', 'menuitem', 'image', 'switch', 'checkbox', 'radio', 'alert', 'status', 'popupbutton', 'labeltext', 'note']);
/** What sits over the content and may show it through. */
export const BARS: ReadonlySet<string> = new Set(['navigationbar', 'tabbar', 'toolbar', 'tablist']);
const OVER: ReadonlySet<string> = new Set(['alert', 'sheet', 'dialog', 'alertdialog', 'popover', 'menu']);
const SPINS: ReadonlySet<string> = new Set(['activityindicator', 'busyindicator', 'progressbar', 'progressindicator']);

export const roleOf = (n: Node): string => normalizeRole(n.role);

export interface Placed { readonly node: Node; readonly parents: readonly Node[] }
export function* placed(root: Node, parents: readonly Node[] = []): Generator<Placed> {
  yield { node: root, parents };
  for (const c of root.children ?? []) yield* placed(c, [...parents, root]);
}

/** Control is one thing to press, and how it is found again on another look. */
export interface Control { readonly role: string; readonly name: string; readonly nth: number; readonly node: Node; readonly parents: readonly Node[] }
export const inside = (c: Placed, roles: ReadonlySet<string>): Node | undefined => c.parents.find((p) => roles.has(roleOf(p)));

/** front is the part of the screen somebody can use: an open alert or dialog,
 *  or all of it. */
export function front(s: Screen): Node {
  const open = [...placed(s.root)].filter((p) => OVER.has(roleOf(p.node)) && p.node.visible !== false).at(-1);
  return open?.node ?? s.root;
}

function number<T extends Omit<Control, 'nth'>>(all: readonly T[]): (T & { nth: number })[] {
  const seen = new Map<string, number>();
  return all.map((c) => { const k = `${c.role}|${c.name}`; const nth = seen.get(k) ?? 0; seen.set(k, nth + 1); return { ...c, nth }; });
}

/** every is each control on the screen, used or not, so that nth means the same
 *  thing whatever is disabled at the moment. */
export function every(s: Screen): Control[] {
  const out: Omit<Control, 'nth'>[] = [];
  for (const { node, parents } of placed(front(s))) {
    const role = roleOf(node);
    if (!PRESSED.has(role) || node.foreign) continue;
    // A row that holds a button is reached by its button, and the knob inside a
    // switch is the switch.
    if ((role === 'cell' || role === 'row') && [...placed(node)].some((p) => p.node !== node && (PRESSED.has(roleOf(p.node)) || TYPED.has(roleOf(p.node))))) continue;
    if (parents.some((p) => roleOf(p) === role && role !== 'cell' && role !== 'row' && p.name === node.name)) continue;
    out.push({ role, name: node.name.trim() || ((role === 'cell' || role === 'row') ? spoken(node)[0] ?? '' : ''), node, parents });
  }
  return number(out);
}
export const usable = (n: Node): boolean => n.enabled !== false && n.visible !== false;
export const controls = (s: Screen): Control[] => every(s).filter((c) => c.node.enabled !== false && !c.node.covered && (c.node.visible !== false || c.node.scrolls === true || c.parents.some((p) => p.scrolls)));

export function fields(s: Screen): Control[] {
  const out: Omit<Control, 'nth'>[] = [];
  for (const { node, parents } of placed(front(s))) if (TYPED.has(roleOf(node)) && !node.foreign && !node.covered) out.push({ role: 'field', name: node.name.trim(), node, parents });
  return number(out).filter((f) => f.node.enabled !== false);
}

/** reach is the part of the screen a control scrolls in. */
export function reach(c: Placed, s: Screen): Rect { return c.parents.findLast((p) => p.scrolls && p.bounds)?.bounds ?? s.window; }
export function again(s: Screen, want: { readonly role: string; readonly name: string; readonly nth: number }): Control | undefined {
  const all = want.role === 'field' ? fields(s) : every(s);
  return all.find((c) => c.role === want.role && c.name === want.name && c.nth === want.nth);
}

/** spoken is every text in a part of the screen, one a line, without what the
 *  person typed and without saying a label twice. */
export function spoken(root: Node): string[] {
  const out: string[] = [];
  for (const { node, parents } of placed(root)) {
    const role = roleOf(node);
    if (!SAID.has(role) || node.visible === false || node.secret) continue;
    const t = (node.onlyIdentifier ? '' : node.name.trim()) || (role === 'text' ? (node.value ?? '').trim() : '');
    if (!t || parents.some((p) => PRESSED.has(roleOf(p)) && p.name.trim() === t) || (parents.at(-1)?.name.trim() === t && SAID.has(roleOf(parents.at(-1)!)))) continue;
    out.push(t);
  }
  return out;
}
/** elsewhere is a page of the web taking up the application's window. */
export function elsewhere(s: Screen): boolean {
  return [...placed(s.root)].some(({ node: n }) => n.foreign === true && n.visible !== false && n.bounds !== undefined && n.bounds.width * n.bounds.height > 0.5 * s.window.width * s.window.height);
}
export const words = (s: Screen): string => spoken(s.root).join('\n');
/** content is what the screen is for: its words without the bars around them. */
export function content(s: Screen): string[] {
  const bars = new Set([...placed(s.root)].filter((p) => BARS.has(roleOf(p.node))).flatMap((p) => spoken(p.node)));
  return spoken(s.root).filter((t) => !bars.has(t));
}

/** spinning is the platform's own sign that something is being waited for. A bar
 *  that says how far it has come is not one. */
export function spinning(s: Screen): boolean {
  return [...placed(s.root)].some(({ node }) => node.visible !== false && (node.busy === true
    || (SPINS.has(roleOf(node)) && !/\d/.test(node.value ?? ''))));
}

const plain = (t: string) => t.replace(/\d+/g, '#').replace(/\s+/g, ' ').trim();
const LISTS: ReadonlySet<string> = new Set(['table', 'collectionview', 'list', 'grid', 'outline', 'listbox']);

/** kin is what makes two controls the same kind of thing: rows of one list, or
 *  names that differ in a number only. One of each kind is pressed. */
export function kin(c: Control): string {
  const row = c.parents.findLast((p) => ['cell', 'row', 'listitem'].includes(roleOf(p)));
  const list = c.parents.findLast((p) => LISTS.has(roleOf(p)));
  if (list && (row || c.role === 'cell' || c.role === 'row')) {
    // One row of plain text stands for the others, and so does one of many that
    // are made of the same control.
    const many = [...placed(list)].filter((p) => roleOf(p.node) === c.role).length > 12;
    if (c.role === 'cell' || c.role === 'row' || many) return `${c.role}|in a row|${row ? every({ root: row, title: '', window: ZERO }).findIndex((x) => x.node === c.node) : 0}`;
  }
  return `${c.role}|${plain(c.name)}|${c.name ? '' : c.nth}`;
}
const ZERO: Rect = { x: 0, y: 0, width: 0, height: 0 };

/** key is where somebody is, whatever the numbers on it say today. */
export function key(s: Screen): string {
  const open = front(s);
  const what = [...new Set(every(s).filter((c) => c.node.visible !== false && c.role !== 'cell' && c.role !== 'row' && !c.node.covered).map((c) => (c.parents.some((p) => LISTS.has(roleOf(p))) && c.parents.some((p) => ['cell', 'row', 'listitem'].includes(roleOf(p))) ? `${c.role}|in a row` : kin(c))))].sort();
  return JSON.stringify([plain(s.title), open === s.root ? '' : `${roleOf(open)} ${plain(open.name)}`, what, fields(s).map((f) => plain(f.name)),
    // With nothing to press or type, only the words say which place this is.
    what.length + fields(s).length === 0 ? content(s).slice(0, 3).map(plain) : [...placed(open)].filter((p) => roleOf(p.node) === 'heading' && p.node.visible !== false).map((p) => plain(p.node.name))]);
}

/** all is everything a press could have changed, one entry a node. That a button
 *  was the last thing touched is not something it did. */
export function all(s: Screen): string[] {
  return [...placed(s.root)].map(({ node: n }) => JSON.stringify([n.role, n.name, n.secret ? (n.value ?? '').length : n.value ?? '', n.enabled !== false, n.visible !== false, !!n.selected, !!n.checked, !!n.focused && TYPED.has(roleOf(n)), !!n.busy,
    ...(n.bounds ? [n.bounds.x, n.bounds.y, n.bounds.width, n.bounds.height].map(Math.round) : [])]));
}

/** placeName is what a report calls the screen. */
export function placeName(s: Screen): string {
  const open = front(s);
  const said = open !== s.root ? open.name.trim() || spoken(open)[0] : s.title.trim() || [...placed(s.root)].find((p) => roleOf(p.node) === 'heading' && p.node.name)?.node.name || content(s)[0];
  return (said ?? 'a screen with no words').split('\n')[0]!.slice(0, 60);
}

// How XCUITest writes a screen.

const yes = (v: string | undefined) => v === 'true';
const holdsKeys = (e: XmlElement): boolean => e.tag === 'XCUIElementTypeKeyboard' || e.children.some(holdsKeys);

export function fromIOS(source: string): Screen {
  const top = parseXml(source);
  const app = find(top, (e) => e.tag === 'XCUIElementTypeApplication') ?? top;
  const window = rect(app) ?? ZERO;
  const root = ios(app, { inSwitch: false, inWeb: false, within: window });
  const bar = [...placed(root)].filter((p) => roleOf(p.node) === 'navigationbar' && p.node.visible !== false).at(-1)?.node;
  // The bar carries its title as its name, unless the developer named the bar.
  const title = bar ? [...placed(bar)].find((p) => roleOf(p.node) === 'text' && p.node.name)?.node.name || bar.name : '';
  return { root, title, window };
}
function find(e: XmlElement, is: (e: XmlElement) => boolean): XmlElement | undefined {
  if (is(e)) return e;
  for (const c of e.children) { const hit = find(c, is); if (hit) return hit; }
  return undefined;
}
function rect(e: XmlElement): Rect | undefined {
  const n = ['x', 'y', 'width', 'height'].map((k) => Number(e.attrs[k] ?? 'none'));
  return n.every(Number.isFinite) ? { x: n[0]!, y: n[1]!, width: n[2]!, height: n[3]! } : undefined;
}

const SCROLLS = /ScrollView$|Table$|CollectionView$|WebView$|Picker$/;
/** In is what an element has around it. within is the part of the window it can be
 *  seen in, which a list makes smaller. */
interface In { readonly inSwitch: boolean; readonly inWeb: boolean; readonly within: Rect }
const middle = (r: Rect, of: Rect): boolean => { const [x, y] = [r.x + r.width / 2, r.y + r.height / 2]; return x >= of.x && y >= of.y && x <= of.x + of.width && y <= of.y + of.height; };
const overlap = (a: Rect, b: Rect): Rect => { const [x, y] = [Math.max(a.x, b.x), Math.max(a.y, b.y)]; return { x, y, width: Math.max(0, Math.min(a.x + a.width, b.x + b.width) - x), height: Math.max(0, Math.min(a.y + a.height, b.y + b.height) - y) }; };
function ios(e: XmlElement, up: In): Node {
  const { inSwitch } = up; const web = up.inWeb || e.tag === 'XCUIElementTypeWebView';
  const a = e.attrs; const kind = e.tag.replace(/^XCUIElementType/, '');
  const traits = a['traits'] ?? ''; const typed = /^(?:TextField|SecureTextField|TextView|SearchField)$/.test(kind);
  const label = (a['label'] ?? '').trim(); const hint = (a['placeholderValue'] ?? '').trim(); const id = (a['name'] ?? '').trim();
  const raw = a['value']; const chosen = /^(?:Switch|Toggle|CheckBox|RadioButton)$/.test(kind);
  // SwiftUI draws a tappable picture or text and says so in its traits only.
  const role = /^(?:Other|StaticText|Image)$/.test(kind) && /\bButton\b/.test(traits) ? 'XCUIElementTypeButton' : /^(?:Other|StaticText)$/.test(kind) && /\bLink\b/.test(traits) ? 'XCUIElementTypeLink' : kind === 'TextView' ? 'XCUIElementTypeTextField' : /^(?:StaticText|Other)$/.test(kind) && /\bHeader\b/.test(traits) && label ? 'heading' : e.tag;
  const name = label || (typed ? hint : '') || id;
  // A switch in a row is as wide as the row and answers only on its knob, which
  // is a second switch inside it.
  const knob = kind === 'Switch' ? find({ ...e, tag: 'row' }, (x) => x.tag === e.tag && x !== e) : undefined;
  const at = rect(knob ?? e);
  const children = e.children.filter((c) => c.tag !== 'XCUIElementTypeKeyboard' && !(c.tag === 'XCUIElementTypeWindow' && holdsKeys(c)) && c.tag !== 'XCUIElementTypeStatusBar' && !(inSwitch || kind === 'Switch' ? c.tag === e.tag : false));
  return {
    role, name, enabled: yes(a['enabled']), visible: yes(a['visible']),
    ...(at ? { bounds: at } : {}),
    ...(raw !== undefined && !chosen ? { value: typed && raw === hint ? '' : raw } : {}),
    ...(chosen ? { checked: raw === '1' || raw === 'true' } : {}),
    ...(yes(a['selected']) || /\bSelected\b/.test(traits) ? { selected: true } : {}),
    ...(yes(a['focused']) ? { focused: true } : {}),
    ...(kind === 'SecureTextField' ? { secret: true } : {}),
    ...(id && !label && !(typed && hint) ? { onlyIdentifier: true } : {}),
    ...(SCROLLS.test(kind) ? { scrolls: true } : {}),
    ...(id && label && id !== label ? { identifier: id } : {}), ...(web ? { foreign: true } : {}),
    // Not on the screen, and yet where the screen is: something lies over it. What
    // is past the edge of a list is reached by scrolling, and this is not.
    ...(a['visible'] === 'false' && at && middle(at, up.within) && at.width > 0 && at.height > 0 ? { covered: true } : {}),
    children: children.map((c) => ios(c, { inSwitch: kind === 'Switch', inWeb: web, within: SCROLLS.test(kind) && at ? overlap(at, up.within) : up.within })),
  };
}
