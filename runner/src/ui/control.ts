// One way to name a control and one way to find it again.
//
// Each part of the inspection used to read a button's words in its own way and
// then ask the browser for a button with those words. The browser names things
// by rules of its own: an arrow drawn by a stylesheet is part of the name, and a
// switch named by the text beside it has none of its own. Every difference was a
// control nobody pressed, and nothing said so. So the list and the search are
// the same code, and what was listed can be found.

import { destructive } from '../explore.ts';
import type { BrowserContext, ElementHandle, Locator, Page as PWPage, Request } from 'playwright';
import { DESTRUCTIVE } from '../explore.ts';
import { naming, SIGNS_OUT, type Naming } from '../names.ts';
import { answerWithin, PageSilent } from './limit.ts';

export interface Control {
  readonly name: string;
  readonly role: 'link' | 'button' | 'tab' | 'switch' | 'item';
  /** nth tells apart controls of one role that share a name. */
  readonly nth: number;
  readonly form: boolean;
  /** waits is that it cannot be pressed yet: its form has to be filled in first, or
   *  something in it has to be different. */
  readonly waits?: true;
  /** state is true for one that is already chosen, which may do nothing. */
  readonly state: boolean;
  readonly away: boolean;
  readonly href: string;
  /** alone is another name it has, a title or an icon's, that says it destroys
   *  something, or an address it leads to that signs out, so that it is left alone
   *  although the first name is harmless. */
  readonly alone?: string;
}

interface Helper {
  name(e: Element): string;
  list(): { e: HTMLElement; c: Control }[];
  /** judge reads every name of a control and marks that very element, in one step.
   *  One that destroys something gets a mark nobody presses by. */
  judge(e: Element, mark: string): Judged;
  drawn(e: Element): Drawn;
  /** may lets one press through that is meant to end something. */
  may: boolean;
}
/** Drawn is how a button looks: the picture on it, and the kind of button with its classes
 *  and its words. harms is whether anything on it or just around it, also what cannot be
 *  seen, says that it destroys or ends something, or whether it stands in a form. menu is
 *  whether anything written on it for the people who made it says that it opens one. */
export interface Drawn { readonly picture: string; readonly kind: string; readonly harms: boolean; readonly menu: boolean; /** name is the first name it has, or nothing. */ readonly name: string }
/** Judged is a control as it was when somebody decided whether to press it. */
export interface Judged { readonly mark: string; readonly names: readonly string[]; readonly harms: boolean; /** opens is true when it says that all it does is open something. */ readonly opens: boolean; readonly drawn: Drawn }
type WithHelper = typeof globalThis & { __af?: Helper };

/** HARM is what a name says that is never pressed, in a form the page can be given. */
const HARM = DESTRUCTIVE.map((r) => ({ source: r.source, flags: r.flags }));

/** helper runs in the page and stays self contained. */
function helper(harm: readonly { readonly source: string; readonly flags: string }[], out: { readonly source: string; readonly flags: string }, { name, names, leads }: Naming): void {
  const w = window as unknown as WithHelper;
  if (w.__af) return;
  // The tab that is open often says so in its class alone. It counts when one of the
  // same kind stands beside it and does not have the word: a button that is always
  // "active" says nothing about what is chosen.
  const chosen = (e: Element) => {
    const word = (c: Element) => [...c.classList].some((t) => /^(?:.*--|is-)?(?:active|selected|current)$/.test(t));
    const group = [e, e.parentElement?.matches('li:has(> :only-child)') ? e.parentElement : e].find(word);
    return !!group && [...(group.parentElement?.children ?? [])].some((c) => c !== group && c.tagName === group.tagName && !word(c) && [...c.classList].every((t) => group.classList.contains(t)) && (group === e || c.querySelector(e.tagName) !== null));
  };
  const list = () => {
    // Behind an open dialog nothing can be pressed.
    const open = [...document.querySelectorAll('dialog[open], [aria-modal=true], [role=alertdialog]')].filter((d) => d.checkVisibility({ visibilityProperty: true })).at(-1);
    const out: { e: HTMLElement; c: Control }[] = []; const counts = new Map<string, number>();
    // Inside web components too, which an ordinary search does not enter.
    const deep = (r: Element | Document | ShadowRoot, s: string): HTMLElement[] => [...r.querySelectorAll<HTMLElement>('*')].flatMap((e) => [...(e.matches(s) ? [e] : []), ...(e.shadowRoot ? deep(e.shadowRoot, s) : [])]);
    // A field without a form around it is sent by the last button of the nearest thing that
    // has buttons. The one that turns the page of a table below a search box sends nothing.
    const sends = new Map<Element, Element>();
    for (const f of deep(open ?? document, 'input:not([type=hidden], [type=submit], [type=button]), select, textarea')) if (!(f as HTMLInputElement).form && f.checkVisibility({ visibilityProperty: true })) for (let c = f.parentElement; c && c !== document.body; c = c.parentElement) {
      const last = [...c.querySelectorAll<HTMLElement>('button, input[type=submit], input[type=button], [role=button]')].filter((b) => name(b) && b.checkVisibility({ visibilityProperty: true })).at(-1);
      if (!last) continue;
      if (!c.querySelector('table, [role=table], [role=grid]') && !/^(?:next|prev|back|older|newer|first|last|undo|redo|more|load|show|see|view|\W)/i.test(name(last))) sends.set(last, c);
      break;
    }
    // "Send" before anything is typed and "Save" before anything is different are disabled,
    // and what a person does in a field that can be used wakes them up.
    const wakes = (e: HTMLElement): boolean => {
      const b = e as HTMLButtonElement; const around = b.type === 'submit' && b.form ? b.form : sends.get(e); if (!around) return false;
      return [...(around instanceof HTMLFormElement ? around.elements : around.querySelectorAll('input, select, textarea'))].some((f) => f.matches('input:not([type=hidden], [type=submit], [type=button], [type=reset], [type=image]), select, textarea') && !f.matches(':disabled, [readonly]') && f.checkVisibility({ visibilityProperty: true }));
    };
    for (const e of deep(open ?? document, 'a[href], button, input[type=submit], input[type=button], summary, [role=button], [role=tab], [role=switch], [role=menuitem], [role=menuitemradio]')) {
      if (!e.checkVisibility({ visibilityProperty: true }) || e.closest('[inert], [aria-hidden=true]')) continue;
      const off = e.matches(':disabled, [aria-disabled=true]'); if (off && !wakes(e)) continue;
      const r = e.getBoundingClientRect();
      // A link that waits above the page for the keyboard cannot be scrolled to.
      if (r.width < 2 || r.height < 2 || r.bottom + scrollY <= 1 || r.right + scrollX <= 1) continue;
      const says = name(e);
      if (!says) continue;
      const link = e instanceof HTMLAnchorElement; const as = e.getAttribute('role');
      const role: Control['role'] = as === 'tab' ? 'tab' : as === 'switch' ? 'switch' : as?.startsWith('menuitem') ? 'item' : link && as !== 'button' ? 'link' : 'button';
      const key = `${role}|${says}`; const nth = counts.get(key) ?? 0; counts.set(key, nth + 1);
      const same = link && e.href.split('#')[0] === location.href.split('#')[0];
      const alone = harms(says) ? undefined : names(e).find(harms) ?? (signsOut(e) ? leads(e) : undefined);
      out.push({ e, c: {
        ...(alone ? { alone } : {}), ...(off ? { waits: true as const } : {}),
        name: says, role, nth, href: link ? e.href : '',
        form: !link && (e as HTMLButtonElement).type === 'submit' && !!(e as HTMLButtonElement).form,
        state: same || (role !== 'switch' && ['aria-selected', 'aria-pressed', 'aria-current', 'aria-checked'].some((a) => { const v = e.getAttribute(a); return v !== null && v !== 'false'; })) || chosen(e),
        away: link && (e.origin !== location.origin || e.hasAttribute('download') || !/^https?:$/.test(e.protocol)),
      } });
    }
    return out;
  };
  const signsOut = (e: Element) => new RegExp(out.source, out.flags).test(leads(e));
  const harms = (n: string) => harm.some((h) => new RegExp(h.source, h.flags).test(n));
  // What code and icons say, in the words the names are held to and in those of icons.
  // deleteRow, delete-row and DELETE_ROW are the same words.
  const ENDS = /delete|destroy|remove|revoke|trash|\b(?:bin|garbage|disable|power)\b|\b(?:erase|wipe|purge|discard|archive|cancel|deactivate|reset|logout|signout|logoff|signoff)|\b(?:log|sign) (?:out|off)\b/i;
  // A menu is opened by taking a class away, and that removes nothing of anybody's.
  const HOUSEKEEPING = /\bclassList\s*\.\s*remove\b|\.\s*remove(?:Attribute|Property|EventListener|Child|Class)\b|\b(?:local|session)Storage\s*\.\s*removeItem\b|\bcancel(?:AnimationFrame|IdleCallback|Bubble)\b/g;
  const inWords = (s: string) => s.replace(HOUSEKEEPING, ' ').replace(/([a-z])([A-Z])/g, '$1 $2').replace(/[^A-Za-z]+/g, ' ').trim();
  const ends = (s: string) => {
    const words = inWords(s);
    // Some of what a name is held to counts only at its start, and code has more before it.
    return ENDS.test(words) || words.split(' ').some((_, i, all) => harms(all.slice(i).join(' ')));
  };
  const drawn = (e: Element): Drawn => {
    const parts = [e, ...e.querySelectorAll('*')]; const of = (names: readonly string[]) => parts.flatMap((x) => names.map((n) => x.getAttribute(n) ?? '')).filter(Boolean);
    const picture = [...e.querySelectorAll('svg, img')].map((x) => x.getAttribute('src') ?? x.innerHTML.replace(/ (?:id|class|data-[\w-]+)="[^"]*"/g, '')).join('|');
    // Every attribute, because each library has its own for what a press does, and the name
    // of one can say it as well as its value.
    const attributes = (x: Element) => [...x.attributes].filter((a) => !a.name.startsWith('data-af-') && !a.value.startsWith('data:')).map((a) => `${a.name} ${a.value}`);
    const own = parts.flatMap(attributes); const written = [...own, ...parts.map((x) => String((x as HTMLElement).onclick ?? ''))];
    // Its text, also where it is hidden, and the text that describes it.
    written.push(e.textContent ?? '', ...of(['aria-describedby', 'aria-labelledby']).flatMap((ids) => ids.split(/\s+/)).map((id) => document.getElementById(id)?.textContent ?? ''));
    // What a list calls the row or the place the button stands in.
    for (let up = e.parentElement, n = 0; up && n < 3 && !up.matches('body, main, nav, header, footer, aside'); up = up.parentElement, n++) written.push(...attributes(up));
    // A press reaches what the button stands in as well.
    for (let up = e.parentElement; up; up = up.parentElement) written.push(up.getAttribute('onclick') ?? '', up.getAttribute('href') ?? '');
    const inForm = !!(e as HTMLButtonElement).form || !!e.closest('form');
    return { name: names(e)[0] ?? '', picture, kind: [e.tagName, e.getAttribute('class'), picture, e.textContent?.trim(), ...of(['aria-label', 'aria-labelledby', 'title', 'alt'])].join(' '), harms: inForm || written.some(ends),
      menu: e.matches('summary, [aria-expanded], [aria-haspopup], [aria-controls]') || own.some((s) => /\b(?:menu|nav|burger|hamburger|drawer|sidebar)\b/i.test(inWords(s))) };
  };
  const held = new Map<string, { readonly e: Element; readonly names: string; readonly picture: string }>();
  const judge = (e: Element, mark: string): Judged => {
    const all = names(e); const bad = all.some(harms); const own = bad ? `never-${mark}` : mark; const looks = drawn(e);
    e.setAttribute('data-af-held', own); if (!bad) held.set(own, { e, names: all.join('\n'), picture: looks.picture });
    return { mark: own, names: all, harms: bad, opens: e.matches('summary, [aria-expanded], [aria-haspopup]'), drawn: looks };
  };
  const never = (e: Element) => names(e).some(harms) || signsOut(e);
  const af: Helper = { name, list, judge, drawn, may: false };
  // A page draws itself again whenever it likes, also between the moment a control
  // is judged and the moment it is pressed. So the press itself is looked at as it
  // arrives: not on something else than was judged, and never on what destroys.
  const guard = (ev: Event) => {
    const at = ev.composedPath()[0]; if (!ev.isTrusted || !(at instanceof Element)) return;
    if (ev instanceof KeyboardEvent && ev.key !== 'Enter' && ev.key !== ' ') return;
    const c = at.closest('a[href], button, input[type=submit], input[type=button], summary, [role=button], [role=menuitem], [role=tab], [role=switch]');
    const mark = at.closest('[data-af-held]')?.getAttribute('data-af-held') ?? ''; const was = held.get(mark); const now = at.closest('[data-af-held]');
    // One without a name is known by its picture, and by what is written on it.
    const other = !!was && (was.e !== now || names(was.e).join('\n') !== was.names || (was.names === '' && drawn(was.e).picture !== was.picture));
    const bare = !!now && names(now).length === 0 && drawn(now).harms;
    const jump = c instanceof HTMLAnchorElement && c.hash !== '' && c.href.split('#')[0] === location.href.split('#')[0];
    if (other || (!af.may && (bare || (!!c && !jump && never(c))))) {
      ev.preventDefault(); ev.stopImmediatePropagation();
      (w as unknown as { __afEffect?: boolean }).__afEffect = true; now?.setAttribute('data-af-refused', '');
      return;
    }
    // Its name may change with the press, and that is its own doing.
    if (was) held.delete(mark);
  };
  for (const k of ['pointerdown', 'mousedown', 'touchstart', 'pointerup', 'mouseup', 'touchend', 'click', 'keydown']) addEventListener(k, guard, { capture: true, passive: false });
  Object.defineProperty(w, '__af', { value: af, enumerable: false });
}

/** HELPER is the script that puts it on a page. */
const HELPER = `(${helper})(${JSON.stringify(HARM)}, ${JSON.stringify({ source: SIGNS_OUT.source, flags: SIGNS_OUT.flags })}, (${naming})())`;

const pending = new WeakMap<PWPage, Map<Request, number>>();
/** Had is what a page was told: when the last answer came, and which questions it had
 *  answered before it asked them again. */
interface Had { last: number; readonly answered: Set<string>; readonly again: Set<string> }
const had = new WeakMap<PWPage, Had>();
const question = (r: Request) => `${r.method()} ${r.url().split('?')[0]}`;
/** whole is all that is asked. Two different questions may go to one address. A long number
 *  is most often the time, which many pages put into a question they ask again. Every long
 *  number is left out only here. What is sent twice is told by alike in sweep.ts, which
 *  keeps a long number that does not look like a time: two orders may differ in nothing
 *  else. */
const whole = (r: Request) => `${r.method()} ${r.url()} ${r.postData() ?? ''}`.replace(/\d{10,}/g, '');

/** equip prepares a context before its first page: the helper above, and a count
 *  of the requests each page is still waiting for. */
export async function equip(context: BrowserContext): Promise<void> {
  await context.addInitScript({ content: HELPER });
}
export function follow(pw: PWPage): void {
  if (pending.has(pw)) return;
  const open = new Map<Request, number>(); pending.set(pw, open);
  const h: Had = { last: 0, answered: new Set(), again: new Set() }; had.set(pw, h);
  pw.on('request', (r) => { if (!/^(?:fetch|xhr)$/.test(r.resourceType())) return; open.set(r, Date.now()); if (h.answered.has(whole(r))) h.again.add(whole(r)); });
  const over = (r: Request) => { if (!open.delete(r)) return; h.answered.add(whole(r)); if (!repeats(pw, r)) h.last = Date.now(); };
  pw.on('requestfinished', over); pw.on('requestfailed', over);
}
/** waiting is whether a page still has a question out. One that has been out for
 *  long is a stream or a poll that is meant to hang, and nobody waits for it. */
export function waiting(pw: PWPage, patienceMs = 4_000): boolean {
  const open = pending.get(pw);
  if (!open) return false;
  const now = Date.now();
  return [...open.values()].some((t) => now - t < patienceMs);
}
/** repeats is whether the page asks this again and again, as one does that keeps itself
 *  up to date. There is no end to its answers. */
export const repeats = (pw: PWPage, r: Request): boolean => had.get(pw)?.again.has(whole(r)) ?? false;
/** toldWithin is whether a page had an answer within a time that has just gone by. */
export const toldWithin = (pw: PWPage, ms: number): boolean => Date.now() - (had.get(pw)?.last ?? 0) < ms;
/** asking is every question a page still has out, however long ago it was asked,
 *  except those known to have no end. */
export function asking(pw: PWPage, endless: ReadonlySet<string>): string[] {
  return [...(pending.get(pw)?.keys() ?? [])].map(question).filter((q) => !endless.has(q));
}
/** answered waits until a page has had its answers, for a moment and not just between
 *  two questions. The moment begins when the last answer came, not when it was last looked
 *  for: on a machine that stood still in between, that was long before. What is still out at the limit is a stream or a poll, and is added
 *  to endless, so that nobody waits for it again. */
export async function answered(pw: PWPage, limitMs: number, endless: Set<string>): Promise<void> {
  const end = Date.now() + limitMs;
  for (let since = Date.now(); Date.now() < end;) {
    if (asking(pw, endless).length > 0) since = Date.now(); else if (Date.now() - Math.max(since, had.get(pw)?.last ?? 0) >= 400) return;
    await pw.waitForTimeout(100);
  }
  for (const q of asking(pw, endless)) endless.add(q);
}

/** help puts the helper above on a page that was opened without it. */
export const help = (pw: PWPage): Promise<void> => pw.evaluate<undefined>(HELPER);

/** controls is everything on the page that can be pressed, as listed once, without
 *  what another of its names says is not to be pressed. */
export async function controls(pw: PWPage): Promise<Control[]> {
  return (await everyControl(pw)).filter((c) => !c.alone && !c.waits);
}
/** orAsleep is those that can be pressed now or once their form is filled in. One that
 *  waits never stands for another of the same name that does not. */
export async function orAsleep(pw: PWPage): Promise<Control[]> {
  const all = (await everyControl(pw)).filter((c) => !c.alone); const now = new Set(all.filter((c) => !c.waits).map((c) => c.name));
  return all.filter((c) => !c.waits || !now.has(c.name));
}
/** everyControl has those as well, for whoever says what was left alone, and what
 *  waits for its form, for whoever fills that in. */
export async function everyControl(pw: PWPage): Promise<Control[]> {
  await help(pw);
  return pw.evaluate(() => (window as unknown as WithHelper).__af!.list().map((x) => x.c));
}

/** AT_LAST is how long a control that nothing stands in the way of is tried for. */
const AT_LAST = 10_000;

/** late are the errors that say only that the machine was slow. */
const late = new WeakSet<object>();
/** ranOut is whether something was left undone because its time ran out, on a control that
 *  nothing stands in the way of. That says nothing of the application, so whoever hears
 *  of it could not check, and has found nothing. */
export const ranOut = (e: unknown): boolean => e instanceof PageSilent || (typeof e === 'object' && e !== null && late.has(e));

/** lastSaid is the last thing Playwright said of a press before its time ran out. */
const lastSaid = (e: unknown): string => String(e).split('\n').filter((l) => /element is |intercepts pointer events|performing /.test(l)).at(-1) ?? '';
/** mayHaveArrived is whether a press that failed was under way by then, or on a page that
 *  no longer answered. One that was still held back has not arrived. */
export const mayHaveArrived = (e: unknown): boolean => e instanceof PageSilent || /performing /.test(lastSaid(e));

/** held is what kept a press waiting when its time ran out, by the last thing that was
 *  said of it. A control that never stands still, and one with something in front of it,
 *  are the page's own doing. */
function held(e: unknown): 'moving' | 'covered' | undefined {
  const last = lastSaid(e);
  return /element is not stable/.test(last) ? 'moving' : /intercepts pointer events/.test(last) ? 'covered' : undefined;
}
/** moving counts, for each page of a browser, the controls that went on moving through the
 *  long time too. A page on which everything moves would take minutes, so after the second
 *  one the others there get the short time only. */
const moving = new WeakMap<object, Map<string, number>>();
const MANY = 2;

/** patiently does something to a control, and gives it more time when only the machine was
 *  slow. A page that is busy for three seconds misses a short limit, and a person would
 *  have pressed the button all the same. So when the time is up the page itself is asked
 *  whether something stops the control. If so, or if the page does not answer, the first
 *  error stands. act is done a second time, so it has to be harmless twice. When the long
 *  time was not enough either, ranOut knows the error. */
export async function patiently<T>(it: Locator, act: (timeout: number) => Promise<T>, soon: number, o: { readonly until?: number; readonly by?: 'hand' | 'keyboard' } = {}): Promise<T> {
  const left = () => Math.min(AT_LAST, (o.until ?? Infinity) - Date.now());
  const slow = (e: unknown) => { if (e instanceof Error && e.name === 'TimeoutError' && !held(e)) late.add(e); return e; };
  try { return await act(soon); } catch (e) {
    // What Playwright saw in front of it stands, also when that is its own label, which a
    // styled box lies under for good, and when it happens to be gone by now.
    if (e instanceof PageSilent || held(e) === 'covered') throw e;
    if (left() <= 0) throw slow(e);
    const pw = it.page(); const at = pw.url().split(/[?#]/)[0]!; const of = pw.context().browser() ?? pw.context();
    const seen = moving.get(of) ?? new Map<string, number>(); moving.set(of, seen);
    if (held(e) === 'moving' && (seen.get(at) ?? 0) >= MANY) throw e;
    const end = Date.now() + left();
    const stopped = await answerWithin('whether a control is blocked', end - Date.now(), it.evaluateAll(blocked, o.by ?? 'hand')).catch(() => undefined);
    if (stopped) throw e;
    if (stopped === undefined || Date.now() >= end) throw slow(e);
    try { return await act(end - Date.now()); } catch (again) {
      if (held(again) === 'moving') seen.set(at, (seen.get(at) ?? 0) + 1);
      throw slow(again);
    }
  }
}
/** click is a press that counts, with the patience above. One that was already under way
 *  when its time ran out may have arrived, and is never made again. */
export async function click(it: Locator, soon: number, o: { readonly noWaitAfter?: boolean } = {}): Promise<void> {
  let sent: unknown;
  await patiently(it, async (timeout) => {
    if (sent) throw sent;
    try { await it.click({ timeout, ...o }); } catch (e) { if (/performing click action/.test(String(e))) sent = e; throw e; }
  }, soon);
}

/** blocked runs in the page: one that is gone, disabled, or has something else where it
 *  would be pressed. Nothing lies in the way of a keyboard, and what cannot be seen takes
 *  no key either. */
function blocked(all: Element[], by: 'hand' | 'keyboard'): boolean {
  const e = all[0];
  if (!e || e.matches(':disabled') || e.closest('[aria-disabled=true], [inert]')) return true;
  const box = e.getBoundingClientRect();
  if (!e.checkVisibility({ visibilityProperty: true }) || !box.width || !box.height) return true;
  if (by === 'keyboard') return false;
  const middle = () => { const r = [...e.getClientRects()].find((r) => r.width * r.height > 0.99); return r && { x: r.x + r.width / 2, y: r.y + r.height / 2 }; };
  let at = middle();
  if (at && (at.x < 0 || at.y < 0 || at.x >= innerWidth || at.y >= innerHeight)) { e.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' }); at = middle(); }
  if (!at) return true;
  // What is drawn there, down into web components, which answer for all they hold.
  let hit = document.elementFromPoint(at.x, at.y);
  for (let inner = hit; inner; ) { hit = inner; inner = hit.shadowRoot?.elementFromPoint(at.x, at.y) ?? null; if (inner === hit) break; }
  const labels = [...((e as HTMLInputElement).labels ?? [])] as Node[];
  for (let n: Node | null = hit; n; n = (n as Element).assignedSlot ?? n.parentNode ?? (n as ShadowRoot).host ?? null) if (n === e || labels.includes(n)) return false;
  return true;
}

let marks = 0;
/** A submit button can stand outside its form. Check its owner and mark that
 *  exact button together, without falling back to another with the same name. */
export async function saveFor(pw: PWPage, form: ElementHandle): Promise<Judged | undefined> {
  await help(pw);
  return form.evaluate((owner, mark) => {
    const af = (window as unknown as WithHelper).__af!;
    const hit = af.list().find(({ e, c }) => c.form && !c.waits && !c.alone && (e as HTMLButtonElement).form === owner && /\b(?:save|update|apply|keep|done)\b/i.test(c.name));
    return hit && af.judge(hit.e, mark);
  }, `h${++marks}`);
}

/** judged reads one control and marks it, in a single step in the page. No mark is
 *  used twice, on this page or on any other. */
export async function judged(pw: PWPage, one: Locator): Promise<Judged> {
  await help(pw);
  return patiently(one, (timeout) => one.evaluate((e, mark) => (window as unknown as WithHelper).__af!.judge(e, mark), `h${++marks}`, { timeout }), 2_000, { by: 'keyboard' });
}
/** drawn is how each of some controls looks. */
export async function drawn(some: Locator): Promise<Drawn[]> {
  await help(some.page());
  return some.evaluateAll((all) => all.map((e) => (window as unknown as WithHelper).__af!.drawn(e)));
}
/** pressJudged presses the very element that was judged, and answers false when it
 *  was not to be pressed or had become something else by then. */
export async function pressJudged(pw: PWPage, j: Judged, timeout: number, o: { readonly noWaitAfter?: boolean } = {}): Promise<boolean> {
  if (j.harms) return false;
  await click(pw.locator(`[data-af-held="${j.mark}"]`), timeout, o);
  return !await pw.evaluate((m) => !!document.querySelector(`[data-af-held="${m}"][data-af-refused]`), j.mark).catch(() => false);
}
/** mayEnd lets the next press be one that ends something, for a check that is there
 *  to do just that. It holds until the page is left. */
export async function mayEnd(pw: PWPage): Promise<void> { await help(pw); await pw.evaluate(() => { (window as unknown as WithHelper).__af!.may = true; }); }

/** StaysOff is a control that is there and cannot be pressed, whatever was typed. slow is
 *  that a field did not take its value in time, so another try may end differently. */
export class StaysOff extends Error {
  readonly slow: boolean;
  constructor(name: string, slow = false) { super(`"${name}" stays disabled with what the agents type`); this.slow = slow; }
}

/** awake is whether a control that waited for its form can be pressed by now. It is
 *  undefined for one that is not there at all. */
export async function awake(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<boolean | undefined> {
  await help(pw);
  return pw.evaluate((want) => {
    const same = (window as unknown as WithHelper).__af!.list().filter((x) => x.c.name === want.name && (want.role ? x.c.role === want.role : x.c.role !== 'link'));
    // Without a number any of them will do, as it does for find.
    const hit = same.find((x) => (want.nth === undefined ? !x.c.waits : x.c.nth === want.nth)) ?? same[0];
    return hit && !hit.c.waits;
  }, { name: want.name, ...(want.role ? { role: want.role } : {}), ...(want.nth === undefined ? {} : { nth: want.nth }) });
}

/** find is the control that was listed, on this page as it is now. It is marked
 *  rather than described, so there is no second description to disagree. */
export async function find(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<Locator> {
  await help(pw);
  const mark = String(++marks);
  const ok = await pw.evaluate(({ want, mark }) => {
    const same = (window as unknown as WithHelper).__af!.list().filter((x) => !x.c.waits && x.c.name === want.name && (want.role ? x.c.role === want.role : x.c.role !== 'link'));
    const hit = same.find((x) => x.c.nth === (want.nth ?? 0)) ?? same[0];
    hit?.e.setAttribute('data-af-at', mark);
    return !!hit;
  }, { want: { name: want.name, ...(want.role ? { role: want.role } : {}), ...(want.nth === undefined ? {} : { nth: want.nth }) }, mark });
  if (!ok) throw new Error(`"${want.name}" is not on the page`);
  return pw.locator(`[data-af-at="${mark}"]`);
}

/** reach is find, for a control that a small screen keeps in a menu.
 *
 *  The way to a page is learned on a laptop, where the links stand beside the
 *  page. On a phone they are behind a button, and every page after the first was
 *  reported as one that could not be reached. When a page was too slow to open its menu,
 *  nobody knows what is in it, and that is the error, which ranOut knows. */
export async function reach(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<Locator> {
  const missing = await find(pw, want).then((found) => ({ found }), (error: unknown) => ({ error }));
  if ('found' in missing) return missing.found;
  let slow: unknown;
  for (const menu of await menus(pw)) {
    // Opening one menu can take the button of the next one away.
    const button = await find(pw, menu).catch(() => undefined);
    if (!button) continue;
    await click(button, 2_000).catch((e: unknown) => { if (ranOut(e)) slow ??= e; });
    for (let look = 0; look < 6; look++) {
      const found = await find(pw, want).catch(() => undefined);
      if (found) return found;
      await pw.waitForTimeout(150);
    }
    await pw.keyboard.press('Escape');
  }
  throw slow ?? missing.error;
}

/** What a button that opens a menu is called, and nothing else a menu can have
 *  done to it: "Delete menu" is not one. */
export const OPENS = /^((open|show|toggle|expand|main|site|app|the|mobile|navigation|menü|abrir|ouvrir|apri|öffnen) )*(menu|menü|menú|navigation|navigazione|navegación|navegação)( (button|toggle|öffnen))?$/iu;

/** menus are the closed ones a page has its own links in: a button that says so
 *  and no more, or one at the top that says it has something to open. */
async function menus(pw: PWPage): Promise<Control[]> {
  const some = await pw.evaluate(() => (window as unknown as WithHelper).__af!.list().map(({ e, c }) => {
    const opens = document.getElementById(e.getAttribute('aria-controls') ?? '');
    return { c, open: e.getAttribute('aria-expanded') === 'true',
      top: e.getAttribute('aria-expanded') === 'false' && (!!e.closest('header, nav') || !!opens?.matches('nav, :has(nav)')) };
  }));
  return some.filter(({ c, open, top }) => c.role === 'button' && !c.form && !c.waits && !open && !destructive(c.name) && (OPENS.test(c.name) || top))
    .map(({ c }) => c).slice(0, 3);
}
