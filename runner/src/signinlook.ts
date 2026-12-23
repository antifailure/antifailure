// Finding the form to sign in with, the way a person does. This file only looks: it
// types nothing and presses nothing. signinform.ts fills in what is found here.
//
// A person does not look for a field named exactly "Email". They look for the
// password, and the box before it is who they are. This reads every field a
// person could see, groups the ones that belong together, and says of each
// group whether it signs somebody in, and why not when it does not.
//
// The rule that outranks all the others: a password is typed only into a field
// the browser itself hides the text of, in a form that signs in. When that is
// not certain, nothing is typed and the fields that were seen are named.

import type { Frame, JSHandle, Page as PWPage } from 'playwright';
import { refusesTyping } from './typing.ts';
import {
  plain, isAside, EMAIL, USERNAME, PHONE, NOT_WHO, PERSON_NAME, OTHER_PASSWORD,
  SIGN_IN, SIGN_UP, OTHER_FORM, NEXT, SEND_LINK,
} from './signinwords.ts';

/** What the form is wanted for: a password, or an address or a number that a link
 *  or a code is sent to. */
export type Wanted = 'password' | 'email' | 'phone';

/** Who a form is filled in for. */
export interface Who {
  readonly email: string;
  readonly username?: string;
  readonly phone?: string;
}

/** One field a person could see and type into. */
export interface SeenField {
  readonly at: number;
  readonly type: string;
  readonly autocomplete: string;
  readonly name: string;
  readonly id: string;
  readonly label: string;
  readonly placeholder: string;
  readonly filled: boolean;
  /** It takes one character, as each box of a code does. */
  readonly single: boolean;
}

export interface SeenControl {
  readonly at: number;
  readonly text: string;
  readonly submits: boolean;
  /** Where the button itself says the form goes, which outranks the form. */
  readonly to: string;
}

/** Fields that belong together, with everything that says what they are for. */
export interface SeenGroup {
  readonly fields: readonly SeenField[];
  readonly controls: readonly SeenControl[];
  /** The address the form is sent to, whole, or the page's own when it names none. */
  readonly to: string;
  /** The form's action, id, name, class and label. */
  readonly meta: string;
  /** The heading or legend a person reads above the fields. */
  readonly heading: string;
  /** A message box or a list, which no sign in has. */
  readonly prose: boolean;
  /** It is in an open dialog, or in the page's header, footer or side. */
  readonly dialog: boolean;
  readonly margin: boolean;
}

export interface SeenPage {
  readonly groups: readonly SeenGroup[];
  readonly path: string;
  readonly title: string;
}

/** The form that was chosen, by the positions of its parts. */
export interface Choice {
  readonly who: SeenField | undefined;
  readonly value: 'email' | 'username' | 'phone';
  readonly password: SeenField | undefined;
  readonly submit: SeenControl | undefined;
  /** Said when more than one form fits. */
  readonly note: string;
  /** Where it goes when it is sent. */
  readonly to: string;
}

export interface NoChoice {
  readonly choice: undefined;
  /** Each group of fields and why it is not a sign in, in words. */
  readonly seen: readonly string[];
}

const TYPED = new Set(['text', 'email', 'tel', 'number', 'url', '']);
export const nameOf = (f: SeenField) => (f.label || f.placeholder || f.name || f.id || 'a field with no name').replace(/\s+/g, ' ').trim();
export const asksFor = (f: SeenField) => `${f.label} ${f.placeholder}`;
export const calledIn = (f: SeenField) => `${f.name} ${f.id}`;

/** How far a field can be trusted to be the one that says who is signing in, or 0.
 *  Autocomplete first, because it exists to say exactly this, then what the browser
 *  checks, then what the author called it, then what a person reads. */
function trust(f: SeenField, wanted: Wanted): number {
  const auto = f.autocomplete.split(/\s+/);
  const phone = wanted === 'phone';
  if (phone ? auto.includes('tel') : auto.includes('username') || auto.includes('email')) return 6;
  if (auto.some((a) => /^(?:one-time-code|organization|given-name|family-name|name|url|postal-code|new-password)$/.test(a))) return 0;
  const words = phone ? [PHONE] : [EMAIL, USERNAME];
  const is = (text: string) => words.some((w) => w.test(plain(text)));
  // "Email or phone" and "Company email" name who, whatever else they mention.
  const read = plain(asksFor(f));
  if (NOT_WHO.test(read) && !is(read)) return 0;
  if (f.type === (phone ? 'tel' : 'email')) return 5;
  if (NOT_WHO.test(plain(calledIn(f))) && !is(read)) return 0;
  if (PERSON_NAME.test(read)) return 0;
  if (is(calledIn(f))) return 4;
  if (is(f.label)) return 3;
  if (is(f.placeholder)) return 2;
  return 0;
}

/** Whether the field wants the address or the username. What a person reads decides,
 *  because applications give both the same name and the same autocomplete. */
function valueFor(f: SeenField, wanted: Wanted, who: Who): Choice['value'] {
  if (wanted === 'phone') return 'phone';
  if (f.type === 'email') return 'email';
  for (const text of [asksFor(f), calledIn(f)]) {
    const t = plain(text);
    if (EMAIL.test(t)) return 'email';
    if (USERNAME.test(t)) return who.username ? 'username' : 'email';
  }
  return f.autocomplete.split(/\s+/).includes('email') || !who.username ? 'email' : 'username';
}

/** What a group says it does. The first of its signs that speaks clearly decides. */
type Says = 'in' | 'up' | 'other' | 'unsaid';

function says(text: string): Says {
  const t = plain(text);
  // "Newsletter anmelden" and "Create an account to log in" are not sign ins.
  if (OTHER_FORM.test(t)) return SIGN_IN.test(t) && !SIGN_UP.test(t) && !/newsletter|subscri|reset|password/.test(t) ? 'in' : 'other';
  if (SIGN_UP.test(t)) return SIGN_IN.test(t) ? 'unsaid' : 'up';
  return SIGN_IN.test(t) ? 'in' : 'unsaid';
}

/** The control a person presses when the fields are filled in. */
export function submitOf(g: SeenGroup, last: SeenField, wanted: Wanted): SeenControl | undefined {
  const usable = g.controls.filter((c) => !isAside(c.text));
  const sending = g.controls.filter((c) => c.submits && !isAside(c.text));
  const pool = sending.length > 0 ? sending : usable;
  if (wanted !== 'password') {
    const link = usable.find((c) => SEND_LINK.test(plain(c.text)));
    if (link) return link;
  }
  return pool.find((c) => says(c.text) === 'in' && c.at > last.at)
    ?? pool.find((c) => says(c.text) === 'in')
    ?? pool.find((c) => c.at > last.at)
    ?? pool[0];
}

/** Refuses says why nothing may be typed for an address. See typing.ts. */
export type Refuses = (address: string) => string | undefined;
const nowhereElse: Refuses = () => undefined;

interface Judged {
  readonly fits: boolean;
  readonly why: string;
  readonly score: number;
  readonly who: SeenField | undefined;
  readonly password: SeenField | undefined;
  readonly submit: SeenControl | undefined;
}

/** judge says whether one group signs somebody in. `second` is the step after a name
 *  was given, where a password with no name beside it is what is expected. */
function judge(g: SeenGroup, page: SeenPage, wanted: Wanted, second: boolean, refuses: Refuses): Judged {
  const no = (why: string): Judged => ({ fits: false, why, score: 0, who: undefined, password: undefined, submit: undefined });
  const passwords = g.fields.filter((f) => f.type === 'password');
  const password = passwords[0];
  const typed = g.fields.filter((f) => TYPED.has(f.type));
  if (g.prose) return no('it asks for a message');
  if (passwords.length > 1) return no('it asks for a password twice, so it sets one');
  if (!password && typed.length === 0) return no('it has no field for a name');

  // Who: the most trusted field before the password, and of two as good, the nearer.
  let who: SeenField | undefined;
  let best = 0;
  for (const f of typed) {
    if (password && f.at > password.at) continue;
    const t = trust(f, wanted);
    if (t > 0 && t >= best) { who = f; best = t; }
  }
  // A field that says nothing about itself, alone before a password, is who.
  if (!who && password && wanted !== 'phone') {
    const before = typed.filter((f) => f.at < password.at);
    const only = before.length === 1 ? before[0]! : undefined;
    if (only && !NOT_WHO.test(plain(`${asksFor(only)} ${calledIn(only)}`)) && !PERSON_NAME.test(plain(asksFor(only))) && !/one-time-code/.test(only.autocomplete)) {
      who = only;
    }
  }

  const last = password ?? who;
  if (!last) return no('none of its fields asks who is signing in');
  const submit = submitOf(g, last, wanted);
  const button = plain(submit?.text ?? '');
  if (typed.some((f) => PERSON_NAME.test(plain(asksFor(f)))) && says(button) !== 'in') return no('it asks for a person\'s name, so it creates an account');
  if (password && OTHER_PASSWORD.test(plain(asksFor(password)))) return no('its password opens something else');

  // What the button says, then the form's own names, then the heading over it.
  const asksForLink = wanted !== 'password' && SEND_LINK.test(button);
  let verdict: Says = asksForLink ? 'unsaid' : says(button);
  if (verdict === 'unsaid') verdict = says(g.heading);
  if (verdict === 'unsaid') verdict = says(g.meta);
  const own = verdict;
  if (verdict === 'unsaid' && password?.autocomplete.includes('new-password')) verdict = 'up';
  if (verdict === 'unsaid' && password?.autocomplete.includes('current-password') && who) verdict = 'in';
  if (verdict === 'unsaid' && !g.margin) verdict = says(page.path.replace(/[/_-]/g, ' '));
  if (verdict === 'unsaid' && !g.margin) verdict = says(page.title);
  if (verdict === 'up') return no('it creates an account');
  if (verdict === 'other') return no('it is for something else');
  // An unknown word on the button is not a sign in unless something else says so.
  const quiet = button === '' || NEXT.test(button) || asksForLink;
  if (verdict === 'unsaid' && !quiet) return no(`its button says "${submit!.text}"`);

  if (password) {
    if (wanted === 'password' && !who && !second) {
      // An application with a password and no name, or a page that is locked with one.
      if (own !== 'in' || typed.length > 0) return no('it asks for a password and not for who is signing in');
    }
    if (wanted !== 'password' && !who) return no('it asks for a password and nothing a code could be sent to');
    if (verdict === 'unsaid' && !second && typed.some((f) => f !== who)) return no('it asks for more than a name and a password, and nothing says it signs in');
  } else {
    if (second) return no('it has no password field');
    // With no password beside it, an address could be for anything. It has to say.
    if (verdict !== 'in') return no('nothing says it signs in');
    if (typed.length > 1) return no('it asks for more than who is signing in');
  }
  // The last question, so that a form is refused for this only when it would have been
  // used, and the message is then about the one thing in the way.
  const refused = refuses(submit?.to || g.to);
  if (refused) return no(`it is sent somewhere else. ${refused}`);
  const elsewhere = /(?<!\p{L})(?:ldap|staff|employee|partner|admin|administrator|agent|vendor|reseller|kerberos)(?!\p{L})/u;
  const score = (password ? 100 : 0) + (who ? 40 : 0) + (own === 'in' ? 20 : 0) + (g.dialog ? 10 : 0) - (g.margin ? 5 : 0)
    - (elsewhere.test(plain(`${g.heading} ${g.meta}`)) ? 8 : 0) + best / 10;
  return { fits: true, why: '', score, who, password, submit };
}

export function describe(g: SeenGroup): string {
  return g.fields.map((f) => `"${nameOf(f)}"${f.type === 'password' ? ' (password)' : ''}`).join(', ');
}

/** choose picks the form that signs in, or says what was there instead. */
export function choose(page: SeenPage, wanted: Wanted, who: Who, second = false, refuses: Refuses = nowhereElse): Choice | NoChoice {
  const judged = page.groups.map((g) => ({ g, j: judge(g, page, wanted, second, refuses) }));
  const fits = judged.filter(({ j }) => j.fits).sort((a, b) => b.j.score - a.j.score);
  const top = fits[0];
  if (!top) {
    return {
      choice: undefined,
      seen: judged.filter(({ g }) => g.fields.length > 0).map(({ g, j }) => `${describe(g)}: ${j.why}`),
    };
  }
  const { j, g } = top;
  const called = g.heading.trim() || j.submit?.text.trim() || describe(g);
  return {
    who: j.who,
    value: j.who ? valueFor(j.who, wanted, who) : 'email',
    password: j.password,
    submit: j.submit,
    note: fits.length > 1 ? `${fits.length} forms on the page sign in; the one used is "${called.replace(/\s+/g, ' ')}".` : '',
    to: j.submit?.to || g.to,
  };
}

export const isChoice = (c: Choice | NoChoice): c is Choice => !('choice' in c);

/** The page's own part: what is there that a person could see. Runs in the page, so
 *  it can use nothing from this file. */
export function look(): { els: Element[]; page: SeenPage; loose: { at: number; text: string; href: string }[] } {
  const els: Element[] = [];
  const up = (n: Node): Element | null => {
    const p = n.parentNode;
    return p instanceof ShadowRoot ? p.host : p instanceof Element ? p : null;
  };
  const all: Element[] = [];
  const walk = (root: Document | ShadowRoot | Element) => {
    for (const child of root.children) {
      all.push(child);
      if (child.shadowRoot) walk(child.shadowRoot);
      walk(child);
    }
  };
  walk(document);
  const order = new Map(all.map((e, i) => [e, i]));
  const seen = (e: Element): boolean => {
    if (!e.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return false;
    const r = e.getBoundingClientRect();
    if (r.width <= 2 || r.height <= 2 || r.right <= 0 || r.bottom + scrollY <= 0) return false;
    for (let a: Element | null = e; a; a = up(a)) {
      if (a.getAttribute('aria-hidden') === 'true' || a.hasAttribute('inert')) return false;
    }
    return true;
  };
  const within = (e: Element, of: Element): boolean => {
    for (let a: Element | null = e; a; a = up(a)) if (a === of) return true;
    return false;
  };
  const near = (e: Element, sel: string): Element | null => {
    for (let a: Element | null = e; a; a = up(a)) if (a.matches(sel)) return a;
    return null;
  };
  const words = (e: Element | null | undefined): string => ((e as HTMLElement | null)?.innerText ?? e?.textContent ?? '').replace(/\s+/g, ' ').trim();
  const byIds = (e: Element, ids: string): string => {
    const root = e.getRootNode() as Document | ShadowRoot;
    return ids.split(/\s+/).map((id) => words(root.getElementById(id))).join(' ').trim();
  };
  const labelOf = (e: HTMLInputElement): string => {
    const by = e.getAttribute('aria-labelledby');
    const named = by ? byIds(e, by) : '';
    if (named) return named;
    if (e.getAttribute('aria-label')) return e.getAttribute('aria-label')!;
    const own = [...(e.labels ?? [])].map(words).join(' ').trim();
    if (own) return own;
    // A component hands its label to the element around its own input.
    const host = e.getRootNode() instanceof ShadowRoot ? (e.getRootNode() as ShadowRoot).host : null;
    if (host) {
      const given = host.getAttribute('label') ?? host.getAttribute('aria-label');
      if (given) return given;
    }
    if (e.title) return e.title;
    // Text that only looks like a label: beside the field, in the cell before it, or
    // in the row around it when the row holds nothing else to type into.
    let a: Element | null = e;
    for (let i = 0; i < 3 && a; i++, a = up(a)) {
      const before = a.previousElementSibling;
      if (before && !before.querySelector('input,select,textarea,button') && !before.matches('input,select,textarea,button')) {
        const t = words(before);
        if (t && t.length <= 60) return t;
      }
      const text = [...a.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join(' ').replace(/\s+/g, ' ').trim();
      if (text && text.length <= 60) return text;
      const p = up(a);
      if (!p || p.querySelectorAll('input:not([type=hidden]),select,textarea').length > 1) {
        if (!p || !p.matches('tr,td,div,p,li')) break;
        if (before === null) break;
      }
    }
    return '';
  };
  const put = (e: Element): number => { if (!els.includes(e)) els.push(e); return order.get(e) ?? 0; };

  const FIELD = 'input,textarea,select';
  const NO_TYPE = /^(?:hidden|submit|button|image|reset|checkbox|radio|file|range|color)$/;
  const fields = all.filter((e): e is HTMLInputElement => e.matches(FIELD) && !NO_TYPE.test((e as HTMLInputElement).type)
    && !(e as HTMLInputElement).disabled && seen(e));
  const pressable = all.filter((e) => (e.matches('button,input[type=submit],input[type=image],input[type=button],[role=button],a,[role=tab],[role=link],summary')) && seen(e));
  const textOf = (e: Element): string => {
    const by = e.getAttribute('aria-labelledby');
    return (words(e) || (e.matches('input') ? (e as HTMLInputElement).value || (e as HTMLInputElement).alt : '')
      || e.getAttribute('aria-label') || (by ? byIds(e, by) : '') || e.getAttribute('title') || e.querySelector('img')?.alt || '').trim();
  };
  const formOf = (e: Element): Element | null => (e as HTMLInputElement).form ?? near(e, 'form');
  // A link that goes nowhere is a button somebody wrote as a link.
  const isButton = (e: Element) => !e.matches('[role=tab],[role=link],summary')
    && (!e.matches('a[href]') || /^(?:#|javascript:)/i.test(e.getAttribute('href') ?? ''));

  // A group is the smallest part of the page around a password that also holds a
  // field before it and a button, and never more than its form. One form around a
  // whole page, which some frameworks write, is then not one group.
  const groupOf = (start: HTMLInputElement): Element => {
    const form = formOf(start);
    let box: Element = start;
    for (let a: Element | null = start; a; a = up(a)) {
      box = a;
      if (a === form) break;
      const mine = fields.filter((f) => within(f, a!) && f !== start);
      const hasButton = pressable.some((b) => isButton(b) && within(b, a!) && (order.get(b) ?? 0) > (order.get(start) ?? 0));
      const enough = start.type === 'password' ? mine.some((f) => f.type !== 'password' && (order.get(f) ?? 0) < (order.get(start) ?? 0)) : true;
      if (hasButton && enough) break;
    }
    return box;
  };
  const taken = new Set<Element>();
  const groups: SeenGroup[] = [];
  // Read from the attribute: a field that is itself called action hides the property.
  // An address that is only script, or a page with no address, goes where the page is.
  const whole = (to: string): string => { try { const u = new URL(to, document.baseURI).href; return /^(?:about|blob|javascript):/i.test(u) ? self.origin : u; } catch { return to; } };
  const add = (start: HTMLInputElement) => {
    const box = groupOf(start);
    const form = formOf(start);
    const inside = fields.filter((f) => !taken.has(f) && (within(f, box) || (box === form && formOf(f) === form)));
    for (const f of inside) taken.add(f);
    const ids = new Set(inside);
    const controls = pressable.filter((b) => isButton(b) && (within(b, box) || (form !== null && (b as HTMLButtonElement).form === form && box === form)));
    // The heading a person reads: in the group, or the nearest one before it, up to
    // the first part of the page that holds another group's fields.
    let heading = '';
    const HEAD = 'h1,h2,h3,h4,h5,legend,[role=heading]';
    for (let a: Element | null = box; a && !heading; a = up(a)) {
      if (a !== box && fields.some((f) => !ids.has(f) && within(f, a!) && f.type === 'password')) {
        const before = a.children;
        const mine = [...before].findIndex((c) => within(box, c));
        for (let i = mine - 1; i >= 0; i--) {
          const c = before[i]!;
          if (fields.some((f) => within(f, c))) break;
          const h = c.matches(HEAD) ? c : c.querySelector(HEAD);
          if (h && seen(h)) { heading = words(h); break; }
        }
        break;
      }
      const at = order.get(start) ?? 0;
      const over = all.filter((h) => h.matches(HEAD) && within(h, a!) && seen(h) && words(h) && (order.get(h) ?? 0) < at);
      if (over.length > 0) heading = words(over[over.length - 1]);
      if (a.matches('dialog,[role=dialog],body')) {
        if (!heading) heading = a.getAttribute('aria-label') ?? (a.getAttribute('aria-labelledby') ? byIds(a, a.getAttribute('aria-labelledby')!) : '');
        break;
      }
    }
    const owner = form ?? box;
    let action = '';
    try { action = form?.getAttribute('action') ? new URL(form.getAttribute('action')!, document.baseURI).pathname : ''; } catch { /* Not an address. */ }
    groups.push({
      fields: inside.map((f) => ({
        at: put(f), type: f.matches('textarea,select') ? f.localName : f.type, autocomplete: (f.getAttribute('autocomplete') ?? '').toLowerCase(),
        name: f.getAttribute('name') ?? '', id: f.id, label: labelOf(f), placeholder: f.placeholder ?? '', filled: !!f.value, single: f.maxLength === 1,
      })),
      controls: controls.map((b) => ({
        at: put(b), text: textOf(b), to: b.getAttribute('formaction') ? whole(b.getAttribute('formaction')!) : '',
        submits: b.matches('input[type=submit],input[type=image]') || (b.matches('button') && (b as HTMLButtonElement).type === 'submit'),
      })),
      meta: [action.replace(/[/_-]/g, ' '), owner.id, owner.getAttribute('name'), owner.getAttribute('aria-label'), String(owner.getAttribute('class') ?? '')].filter(Boolean).join(' '),
      to: whole(form?.getAttribute('action') || location.href),
      heading,
      prose: inside.some((f) => f.matches('textarea')),
      dialog: near(box, 'dialog,[role=dialog],[aria-modal=true]') !== null,
      margin: near(box, 'header,footer,aside,nav,[role=banner],[role=contentinfo],[role=complementary]') !== null,
    });
  };
  for (const f of fields) if (f.type === 'password' && !taken.has(f)) add(f);
  for (const f of fields) if (!taken.has(f)) add(f);

  // What could open the form when no form is there yet. A button that would send a
  // form somebody can see is left alone.
  const loose = pressable.filter((b) => {
    const form = formOf(b);
    const sends = b.matches('input[type=submit],input[type=image]') || (b.matches('button') && (b as HTMLButtonElement).type === 'submit');
    return !(form && sends && fields.some((f) => formOf(f) === form));
  }).map((b) => ({ at: put(b), text: textOf(b), href: b.matches('a[href]') ? (b as HTMLAnchorElement).href : '' }));
  return {
    els: [...els].sort((a, b) => (order.get(a) ?? 0) - (order.get(b) ?? 0)),
    page: { groups, path: location.pathname, title: document.title },
    loose,
  };
}

export type Looked = ReturnType<typeof look>;

/** One reading of one frame, holding on to the elements it read. */
export interface Reading {
  readonly frame: Frame;
  readonly handle: JSHandle<Looked>;
  readonly page: SeenPage;
  readonly loose: Looked['loose'];
  readonly positions: readonly number[];
}

/** readFrames reads what the page shows, in each frame where something may be typed.
 *  A frame of somebody else is not looked into. */
export async function readFrames(pw: PWPage, baseURL: string): Promise<Reading[]> {
  const out: Reading[] = [];
  for (const frame of pw.frames()) {
    const main = frame === pw.mainFrame();
    try {
      if (!main && (refusesTyping(await frame.evaluate(() => self.origin), baseURL) || !(await (await frame.frameElement()).isVisible()))) continue;
      const handle = await frame.evaluateHandle(look);
      const { page, loose, positions } = await handle.evaluate((l) => {
        const at = [...l.page.groups.flatMap((g) => [...g.fields, ...g.controls]), ...l.loose].map((x) => x.at);
        return { page: l.page, loose: l.loose, positions: [...new Set(at)].sort((a, b) => a - b) };
      });
      out.push({ frame, handle, page, loose, positions });
    } catch {
      // The document went away while it was read. The next look reads the new one.
    }
  }
  return out;
}

/** seesSignIn says whether the page shows a form to sign in with, and by what. It
 *  types nothing and presses nothing, and does not mind where the form is sent. The
 *  proof is the page's own words, so scrub it like any other text of a page. */
export async function seesSignIn(pw: PWPage, baseURL: string): Promise<{ readonly proof: string } | undefined> {
  for (const r of await readFrames(pw, baseURL)) {
    const found = choose(r.page, 'password', { email: '' });
    if (!isChoice(found)) continue;
    const fields = [found.who, found.password].filter((f): f is SeenField => f !== undefined).map((f) => `"${nameOf(f)}"`).join(' and ');
    return { proof: `a form with ${fields}${found.submit?.text ? ` and the button "${found.submit.text.replace(/\s+/g, ' ')}"` : ''}` };
  }
  return undefined;
}
