// One way to name a control and one way to find it again.
//
// Each part of the inspection used to read a button's words in its own way and
// then ask the browser for a button with those words. The browser names things
// by rules of its own: an arrow drawn by a stylesheet is part of the name, and a
// switch named by the text beside it has none of its own. Every difference was a
// control nobody pressed, and nothing said so. So the list and the search are
// the same code, and what was listed can be found.

import { AsyncLocalStorage } from 'node:async_hooks';
import type { BrowserContext, Locator, Page as PWPage, Request } from 'playwright';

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
}

interface Helper { name(e: Element): string; list(bare?: string[]): { e: HTMLElement; c: Control }[] }
type WithHelper = typeof globalThis & { __af?: Helper };

/** helper runs in the page and stays self contained. */
function helper(): void {
  const w = window as unknown as WithHelper;
  if (w.__af) return;
  const tidy = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const name = (e: Element): string => {
    const by = tidy((e.getAttribute('aria-labelledby') ?? '').split(/\s+/).map((id) => (id && document.getElementById(id)?.textContent) || '').join(' '));
    const own = e as HTMLInputElement;
    return by || tidy(e.getAttribute('aria-label')) || tidy(own.labels?.[0]?.innerText) || tidy(own.innerText) || (/^(?:submit|button|reset)$/.test(own.type ?? '') ? tidy(own.value) : '')
      || tidy([...e.querySelectorAll('img[alt], svg title')].map((i) => i.getAttribute('alt') ?? i.textContent).join(' ')) || tidy(e.getAttribute('title'));
  };
  const list = (bare?: string[]) => {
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
      if (!says) { if (e instanceof HTMLAnchorElement && e.origin === location.origin && !e.hasAttribute('download')) bare?.push(e.href); continue; }
      const link = e instanceof HTMLAnchorElement; const as = e.getAttribute('role');
      const role: Control['role'] = as === 'tab' ? 'tab' : as === 'switch' ? 'switch' : as?.startsWith('menuitem') ? 'item' : link && as !== 'button' ? 'link' : 'button';
      const key = `${role}|${says}`; const nth = counts.get(key) ?? 0; counts.set(key, nth + 1);
      const same = link && e.href.split('#')[0] === location.href.split('#')[0];
      out.push({ e, c: {
        name: says, role, nth, href: link ? e.href : '',
        form: !link && (e as HTMLButtonElement).type === 'submit' && !!(e as HTMLButtonElement).form,
        state: same || (role !== 'switch' && ['aria-selected', 'aria-pressed', 'aria-current', 'aria-checked'].some((a) => { const v = e.getAttribute(a); return v !== null && v !== 'false'; })),
        away: link && (e.origin !== location.origin || e.hasAttribute('download') || !/^https?:$/.test(e.protocol)),
      } });
    }
    return out;
  };
  Object.defineProperty(w, '__af', { value: { name, list }, enumerable: false });
}

const pending = new WeakMap<PWPage, Map<Request, number>>();

/** equip prepares a context before its first page: the helper above, and a count
 *  of the requests each page is still waiting for. */
export async function equip(context: BrowserContext): Promise<void> {
  await context.addInitScript(helper);
}
export function follow(pw: PWPage): void {
  if (pending.has(pw)) return;
  unhurry(pw);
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

/** controls is everything on the page that can be pressed, as listed once. */
export async function controls(pw: PWPage): Promise<Control[]> {
  await pw.evaluate(helper);
  return pw.evaluate(() => (window as unknown as WithHelper).__af!.list().map((x) => x.c));
}

let marks = 0;
/** find is the control that was listed, on this page as it is now. It is marked
 *  rather than described, so there is no second description to disagree. */
export async function find(pw: PWPage, want: { readonly name: string; readonly role?: Control['role']; readonly nth?: number }): Promise<Locator> {
  await pw.evaluate(helper);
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

/** bareLinks is the address of every link in this site that can be seen and has
 *  no name, which is why it is not among the controls. */
export async function bareLinks(pw: PWPage): Promise<string[]> {
  await pw.evaluate(helper);
  return pw.evaluate(() => { const bare: string[] = []; (window as unknown as WithHelper).__af!.list(bare); return bare; });
}

/** unhurried is how many times longer everything in a check may take. A check
 *  that could not press what it had to is made once more, by itself and with
 *  this, so that a slow machine is told apart from a page that is in the way. */
export const unhurried = new AsyncLocalStorage<number>();

/** WHY is what the browser says was wrong with a control it could not use. */
const WHY = /<[a-z][^\n]*intercepts pointer events|element is (?:not (?:enabled|visible|editable)|outside of the viewport)/g;

/** whyNot is an error in one line. The browser puts the reason further down, and
 *  without it a control with something on top reads like a slow machine. Of what
 *  lies on top only the name of its tag is kept: its words and its attributes are
 *  the application's. */
export function whyNot(e: unknown): string {
  const all = e instanceof Error ? e.message : String(e); const first = all.split('\n')[0]!;
  const last = (all.match(WHY) ?? []).at(-1)?.replace(/^<([a-z][\w-]*).*(intercepts pointer events)$/, '<$1> $2');
  return last && !first.includes(last) ? `${first} ${last}` : first;
}

let given = false;
/** unhurry gives every use of a control the time its check has, in one place and
 *  not at each of the sixty that name a time. Outside such a check nothing is
 *  different. */
function unhurry(pw: PWPage): void {
  if (given) return;
  given = true;
  const all = Object.getPrototypeOf(pw.locator('body')) as Record<string, (...a: unknown[]) => Promise<unknown>>;
  for (const [use, at] of [['click', 0], ['check', 0], ['fill', 1], ['press', 1], ['selectOption', 1], ['setChecked', 1]] as const) {
    const plain = all[use]!;
    all[use] = async function (this: unknown, ...a: unknown[]) {
      const longer = unhurried.getStore(); const o = a[at] as { timeout?: number } | undefined;
      if (!longer || !o?.timeout) return plain.apply(this, a);
      a[at] = { ...o, timeout: o.timeout * longer };
      try { return await plain.apply(this, a); } catch (e) { if (e instanceof Error) e.message = `${whyNot(e)}\n${e.message}`; throw e; }
    };
  }
}
