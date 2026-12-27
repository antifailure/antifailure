// One way to name a control and one way to find it again.
//
// Each part of the inspection used to read a button's words in its own way and
// then ask the browser for a button with those words. The browser names things
// by rules of its own: an arrow drawn by a stylesheet is part of the name, and a
// switch named by the text beside it has none of its own. Every difference was a
// control nobody pressed, and nothing said so. So the list and the search are
// the same code, and what was listed can be found.

import { destructive } from '../explore.ts';
import type { BrowserContext, Locator, Page as PWPage, Request } from 'playwright';
import { DESTRUCTIVE } from '../explore.ts';

export interface Control {
  readonly name: string;
  readonly role: 'link' | 'button' | 'tab' | 'switch' | 'item';
  /** nth tells apart controls of one role that share a name. */
  readonly nth: number;
  readonly form: boolean;
  /** state is true for one that is already chosen, which may do nothing. */
  readonly state: boolean;
  readonly away: boolean;
  readonly href: string;
  /** alone is another name it has, a title or an icon's, that says it destroys
   *  something, so that it is left alone although the first name is harmless. */
  readonly alone?: string;
}

interface Helper {
  name(e: Element): string;
  list(): { e: HTMLElement; c: Control }[];
  /** judge reads every name of a control and marks that very element, in one step.
   *  One that destroys something gets a mark nobody presses by. */
  judge(e: Element, mark: string): Judged;
  /** may lets one press through that is meant to end something. */
  may: boolean;
}
/** Judged is a control as it was when somebody decided whether to press it. */
export interface Judged { readonly mark: string; readonly names: readonly string[]; readonly harms: boolean; /** opens is true when it says that all it does is open something. */ readonly opens: boolean }
type WithHelper = typeof globalThis & { __af?: Helper };

/** HARM is what a name says that is never pressed, in a form the page can be given. */
const HARM = DESTRUCTIVE.map((r) => ({ source: r.source, flags: r.flags }));

/** helper runs in the page and stays self contained. */
function helper(harm: readonly { readonly source: string; readonly flags: string }[]): void {
  const w = window as unknown as WithHelper;
  if (w.__af) return;
  const tidy = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const name = (e: Element): string => {
    const by = tidy((e.getAttribute('aria-labelledby') ?? '').split(/\s+/).map((id) => (id && document.getElementById(id)?.textContent) || '').join(' '));
    const own = e as HTMLInputElement;
    return by || tidy(e.getAttribute('aria-label')) || tidy(own.labels?.[0]?.innerText) || tidy(own.innerText) || (/^(?:submit|button|reset)$/.test(own.type ?? '') ? tidy(own.value) : '')
      || tidy([...e.querySelectorAll('img[alt], svg title')].map((i) => i.getAttribute('alt') ?? i.textContent).join(' ')) || tidy(e.getAttribute('title'));
  };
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
    for (const e of deep(open ?? document, 'a[href], button, input[type=submit], input[type=button], summary, [role=button], [role=tab], [role=switch], [role=menuitem], [role=menuitemradio]')) {
      if (!e.checkVisibility({ visibilityProperty: true }) || e.matches(':disabled, [aria-disabled=true]') || e.closest('[inert], [aria-hidden=true]')) continue;
      const r = e.getBoundingClientRect();
      // A link that waits above the page for the keyboard cannot be scrolled to.
      if (r.width < 2 || r.height < 2 || r.bottom + scrollY <= 1 || r.right + scrollX <= 1) continue;
      const says = name(e);
      if (!says) continue;
      const link = e instanceof HTMLAnchorElement; const as = e.getAttribute('role');
      const role: Control['role'] = as === 'tab' ? 'tab' : as === 'switch' ? 'switch' : as?.startsWith('menuitem') ? 'item' : link && as !== 'button' ? 'link' : 'button';
      const key = `${role}|${says}`; const nth = counts.get(key) ?? 0; counts.set(key, nth + 1);
      const same = link && e.href.split('#')[0] === location.href.split('#')[0];
      const alone = harms(says) ? undefined : names(e).find(harms);
      out.push({ e, c: {
        ...(alone ? { alone } : {}),
        name: says, role, nth, href: link ? e.href : '',
        form: !link && (e as HTMLButtonElement).type === 'submit' && !!(e as HTMLButtonElement).form,
        state: same || (role !== 'switch' && ['aria-selected', 'aria-pressed', 'aria-current', 'aria-checked'].some((a) => { const v = e.getAttribute(a); return v !== null && v !== 'false'; })) || chosen(e),
        away: link && (e.origin !== location.origin || e.hasAttribute('download') || !/^https?:$/.test(e.protocol)),
      } });
    }
    return out;
  };
  const harms = (n: string) => harm.some((h) => new RegExp(h.source, h.flags).test(n));
  const names = (e: Element) => [tidy(e.getAttribute('aria-label')), ...(e.getAttribute('aria-labelledby') ?? '').split(/\s+/).map((id) => tidy(id && document.getElementById(id)?.textContent)), tidy((e as HTMLElement).innerText), tidy(e.getAttribute('title')), ...[...e.querySelectorAll('img[alt], svg title')].map((i) => tidy(i.getAttribute('alt') ?? i.textContent)), name(e)].filter((n, i, all) => n && all.indexOf(n) === i);
  const held = new Map<string, { readonly e: Element; readonly names: string }>();
  const judge = (e: Element, mark: string): Judged => {
    const all = names(e); const bad = all.some(harms); const own = bad ? `never-${mark}` : mark;
    e.setAttribute('data-af-held', own); if (!bad) held.set(own, { e, names: all.join('\n') });
    return { mark: own, names: all, harms: bad, opens: e.matches('summary, [aria-expanded], [aria-haspopup]') };
  };
  const af: Helper = { name, list, judge, may: false };
  // A page draws itself again whenever it likes, also between the moment a control
  // is judged and the moment it is pressed. So the press itself is looked at as it
  // arrives: not on something else than was judged, and never on what destroys.
  const guard = (ev: Event) => {
    const at = ev.composedPath()[0]; if (!ev.isTrusted || !(at instanceof Element)) return;
    if (ev instanceof KeyboardEvent && ev.key !== 'Enter' && ev.key !== ' ') return;
    const c = at.closest('a[href], button, input[type=submit], input[type=button], summary, [role=button], [role=menuitem], [role=tab], [role=switch]');
    const mark = at.closest('[data-af-held]')?.getAttribute('data-af-held') ?? ''; const was = held.get(mark); const now = at.closest('[data-af-held]');
    const other = !!was && (was.e !== now || names(was.e).join('\n') !== was.names);
    const jump = c instanceof HTMLAnchorElement && c.hash !== '' && c.href.split('#')[0] === location.href.split('#')[0];
    if (other || (!af.may && !!c && !jump && names(c).some(harms))) {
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

const pending = new WeakMap<PWPage, Map<Request, number>>();

/** equip prepares a context before its first page: the helper above, and a count
 *  of the requests each page is still waiting for. */
export async function equip(context: BrowserContext): Promise<void> {
  await context.addInitScript(helper, HARM);
}
export function follow(pw: PWPage): void {
  if (pending.has(pw)) return;
  const open = new Map<Request, number>(); pending.set(pw, open);
  pw.on('request', (r) => { if (/^(?:fetch|xhr)$/.test(r.resourceType())) open.set(r, Date.now()); });
  const over = (r: Request) => { open.delete(r); };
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
/** asking is every question a page still has out, however long ago it was asked,
 *  except those known to have no end. */
export function asking(pw: PWPage, endless: ReadonlySet<string>): string[] {
  return [...(pending.get(pw)?.keys() ?? [])].map((r) => `${r.method()} ${r.url().split('?')[0]}`).filter((q) => !endless.has(q));
}
/** answered waits until a page has had its answers, for a moment and not just between
 *  two questions. What is still out at the limit is a stream or a poll, and is added
 *  to endless, so that nobody waits for it again. */
export async function answered(pw: PWPage, limitMs: number, endless: Set<string>): Promise<void> {
  const end = Date.now() + limitMs;
  for (let since = Date.now(); Date.now() < end;) {
    if (asking(pw, endless).length > 0) since = Date.now(); else if (Date.now() - since >= 400) return;
    await pw.waitForTimeout(100);
  }
  for (const q of asking(pw, endless)) endless.add(q);
}

/** help puts the helper above on a page that was opened without it. */
export const help = (pw: PWPage): Promise<void> => pw.evaluate(helper, HARM);

/** controls is everything on the page that can be pressed, as listed once, without
 *  what another of its names says is not to be pressed. */
export async function controls(pw: PWPage): Promise<Control[]> {
  return (await everyControl(pw)).filter((c) => !c.alone);
}
/** everyControl has those as well, for whoever says what was left alone. */
export async function everyControl(pw: PWPage): Promise<Control[]> {
  await help(pw);
  return pw.evaluate(() => (window as unknown as WithHelper).__af!.list().map((x) => x.c));
}

let marks = 0;
/** judged reads one control and marks it, in a single step in the page. No mark is
 *  used twice, on this page or on any other. */
export async function judged(pw: PWPage, one: Locator): Promise<Judged> {
  await help(pw);
  return one.evaluate((e, mark) => (window as unknown as WithHelper).__af!.judge(e, mark), `h${++marks}`, { timeout: 2_000 });
}
/** pressJudged presses the very element that was judged, and answers false when it
 *  was not to be pressed or had become something else by then. */
export async function pressJudged(pw: PWPage, j: Judged, timeout: number, o: { readonly noWaitAfter?: boolean } = {}): Promise<boolean> {
  if (j.harms) return false;
  const it = pw.locator(`[data-af-held="${j.mark}"]`);
  await it.click({ timeout, ...o });
  return !await pw.evaluate((m) => !!document.querySelector(`[data-af-held="${m}"][data-af-refused]`), j.mark).catch(() => false);
}
/** mayEnd lets the next press be one that ends something, for a check that is there
 *  to do just that. It holds until the page is left. */
export async function mayEnd(pw: PWPage): Promise<void> { await help(pw); await pw.evaluate(() => { (window as unknown as WithHelper).__af!.may = true; }); }

/** find is the control that was listed, on this page as it is now. It is marked
 *  rather than described, so there is no second description to disagree. */
export async function find(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<Locator> {
  await pw.evaluate(helper, HARM);
  const mark = String(++marks);
  const ok = await pw.evaluate(({ want, mark }) => {
    const same = (window as unknown as WithHelper).__af!.list().filter((x) => x.c.name === want.name && (want.role ? x.c.role === want.role : x.c.role !== 'link'));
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
 *  reported as one that could not be reached. */
export async function reach(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<Locator> {
  const missing = await find(pw, want).then((found) => ({ found }), (error: unknown) => ({ error }));
  if ('found' in missing) return missing.found;
  for (const menu of await menus(pw)) {
    // Opening one menu can take the button of the next one away.
    const button = await find(pw, menu).catch(() => undefined);
    if (!button) continue;
    await button.click({ timeout: 2_000 }).catch(() => undefined);
    for (let look = 0; look < 6; look++) {
      const found = await find(pw, want).catch(() => undefined);
      if (found) return found;
      await pw.waitForTimeout(150);
    }
    await pw.keyboard.press('Escape');
  }
  throw missing.error;
}

/** What a button that opens a menu is called, and nothing else a menu can have
 *  done to it: "Delete menu" is not one. */
const OPENS = /^((open|show|toggle|expand|main|site|app|the|mobile|navigation|menü|abrir|ouvrir|apri|öffnen) )*(menu|menü|menú|navigation|navigazione|navegación|navegação)( (button|toggle|öffnen))?$/iu;

/** menus are the closed ones a page has its own links in: a button that says so
 *  and no more, or one at the top that says it has something to open. */
async function menus(pw: PWPage): Promise<Control[]> {
  const some = await pw.evaluate(() => (window as unknown as WithHelper).__af!.list().map(({ e, c }) => {
    const opens = document.getElementById(e.getAttribute('aria-controls') ?? '');
    return { c, open: e.getAttribute('aria-expanded') === 'true',
      top: e.getAttribute('aria-expanded') === 'false' && (!!e.closest('header, nav') || !!opens?.matches('nav, :has(nav)')) };
  }));
  return some.filter(({ c, open, top }) => c.role === 'button' && !c.form && !open && !destructive(c.name) && (OPENS.test(c.name) || top))
    .map(({ c }) => c).slice(0, 3);
}
