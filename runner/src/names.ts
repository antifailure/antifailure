// What a control is called.
//
// A person, a screen reader and the locators that press a control all go by the name the
// browser gives it: what aria-labelledby points at, then aria-label, a label, the content
// with the words of its pictures, and the title last. Read in another order, a button that
// says "Logout" was called by its title, "Logged in as Bob", and was pressed.
//
// A control can say what it does in another place than its name, so all it is called and
// where a press on it leads are read as well, for whoever decides what to leave alone.

/** Naming is what the page is asked with. */
export interface Naming {
  /** name is what the browser calls it, or nothing. */
  name(e: Element): string;
  enabled(e: Element): boolean;
  /** names is everything it is called, that name first. */
  names(e: Element): string[];
  /** leads is the path a link or a button that sends a form goes to, or nothing. */
  leads(e: Element): string;
}

/** PRESSABLE is what a snapshot offers to be pressed. */
export const PRESSABLE = 'button, a[href], [role="button"], [role="link"], input[type="submit"]';

/** naming runs in the page and stays self contained. */
export function naming(): Naming {
  const tidy = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const pointed = (e: Element) => (e.getAttribute('aria-labelledby') ?? '').split(/\s+/).map((id) => id && document.getElementById(id)).filter((x) => x instanceof Element);
  const picture = (e: Element) => (e.matches('img, area, input[type=image]') ? e.getAttribute('alt') : e.localName === 'svg' ? e.querySelector('title')?.textContent : undefined);
  // The text of a part as it is read out: nothing that is hidden, and a space between
  // two parts that do not stand in one line of text.
  const content = (e: Element): string => {
    const style = getComputedStyle(e); if (style.display === 'none' || e.getAttribute('aria-hidden') === 'true') return '';
    const own = tidy(e.getAttribute('aria-label')) || tidy(picture(e)) || (e.matches('img, svg, input, select, textarea') ? tidy(e.getAttribute('title')) : '');
    if (own || e.matches('img, svg, input, select, textarea')) return own;
    const given = e instanceof HTMLSlotElement ? e.assignedNodes() : [];
    const all = [...(given.length > 0 ? given : (e.shadowRoot ?? e).childNodes)].map((n) => (n instanceof Element ? content(n) : n.nodeType === Node.TEXT_NODE && style.visibility === 'visible' ? n.textContent ?? '' : '')).join('');
    return style.display === 'inline' ? all : ` ${all} `;
  };
  const inside = (e: Element) => (e.matches('input') ? '' : tidy([...(e.shadowRoot ?? e).childNodes].map((n) => (n instanceof Element ? content(n) : n.nodeType === Node.TEXT_NODE ? n.textContent ?? '' : '')).join('')));
  const value = (e: Element) => (e.matches('input[type=submit], input[type=button], input[type=reset]') ? tidy((e as HTMLInputElement).value) || (e.matches('[type=submit]') ? 'Submit' : e.matches('[type=reset]') ? 'Reset' : '') : e.matches('input[type=image]') ? tidy(e.getAttribute('alt')) : '');
  // What is pointed at counts also where it is hidden.
  const told = (e: Element) => tidy(e.getAttribute('aria-label')) || tidy(content(e)) || tidy(e.textContent);
  const labels = (e: Element) => [...((e as HTMLInputElement).labels ?? [])].map((l) => tidy(content(l)));
  const name = (e: Element) => tidy(pointed(e).map(told).join(' ')) || tidy(e.getAttribute('aria-label')) || value(e) || tidy(labels(e).join(' ')) || inside(e) || tidy(e.getAttribute('title'));
  // The title of a link that only opens another page also describes that page: "All
  // applications. Review or remove details." Opening it removes nothing, so only how such a
  // title begins counts. Whatever may do more than open a page keeps its whole title.
  const title = (e: Element) => {
    const all = tidy(e.getAttribute('title'));
    if (e.localName !== 'a' || (e.getAttribute('role') ?? 'link') !== 'link' ||
      e.getAttributeNames().some((n) => /^(?:on|data-|hx-|x-|v-|@|:|ng-|wire:|up-|phx-)/.test(n) && !/^data-(?:testid|test|state|active|slot|current|discover|prefetch|sveltekit-\w+|astro-\w+)$/.test(n))) return all;
    try {
      const to = e.getAttribute('href') ?? '';
      const at = new URL(to, document.baseURI);
      const acts = /[/_.?=&-](?:delet|destroy|remov|revok|eras|wip|purg|trash|unsubscr|disconnect|deactivat|disabl|cancel|terminat|clos|end|leav|withdraw|refund|transfer|stop|reset|archiv|log-?_?out|sign-?_?out)/i;
      if (!/^https?:$/.test(at.protocol) || !to.trim() || to.includes('#') || acts.test(at.pathname + at.search)) return all;
    } catch { return all; }
    return tidy(all.split(/[.!?;]\s|\s(?:or|and\/or)\s/i, 1)[0]);
  };
  const names = (e: Element) => [name(e), tidy(e.getAttribute('aria-label')), ...pointed(e).map(told), ...labels(e), inside(e), tidy((e as HTMLElement).innerText), value(e), title(e),
    ...[...e.querySelectorAll('img[alt], svg title')].map((i) => tidy(i.getAttribute('alt') ?? i.textContent))].filter((n, i, all) => n && all.indexOf(n) === i);
  const leads = (e: Element) => {
    const form = /^(?:submit|image)$/.test((e as HTMLButtonElement).type) ? (e as HTMLButtonElement).form : null;
    const to = e.closest('a[href]')?.getAttribute('href') ?? (form ? e.getAttribute('formaction') ?? form.getAttribute('action') : null);
    if (to === null) return '';
    try { const at = new URL(to, document.baseURI); return /^https?:$/.test(at.protocol) ? at.pathname + at.search : ''; } catch { return ''; }
  };
  const enabled = (e: Element) => !e.matches(':disabled') &&
    e.closest('[aria-disabled]')?.getAttribute('aria-disabled')?.toLowerCase() !== 'true';
  return { name, names, leads, enabled };
}

/** withNames is the script that hands the page's names to read, in one step, so that no
 *  other page can come in between. read runs in the page and stays self contained, and
 *  what it is given has to survive JSON. */
export const withNames = <T, A extends readonly unknown[]>(read: (n: Naming, ...given: A) => T, ...given: A): string => `(${read})(${[`(${naming})()`, ...given.map((g) => JSON.stringify(g))].join(', ')})`;

/** submitters is what every control that sends a form is called. It runs in the page. */
export const submitters = ({ name, enabled }: Naming): string[] => [...new Set([...document.querySelectorAll<HTMLButtonElement>('button[type="submit"], input[type="submit"], form button:not([type])')]
  .filter((e) => enabled(e) && (typeof e.checkVisibility !== 'function' || e.checkVisibility())).map(name).filter(Boolean))];

/** SIGN_OUT is the name of a control that ends the session. */
export const SIGN_OUT = /^(?:sign|log)[ -]?(?:out|off)$/i;

/** What deletes something or ends it for good. */
export const ENDS: readonly RegExp[] = [
  /\b(delete|destroy|erase|wipe)\b/i,
  // What is ended may stand a few words further on: "Cancel your current plan". A
  // menu or a panel that is closed ends nothing.
  /\b(?:deactivate|disable|terminate|close|cancel)\s+(?:(?!(?:and|or|to)\b)\S+\s+){0,3}(?:account|subscription|plan|membership|trial|workspace|organi[sz]ation)s?\b(?!\s+(?:menu|switcher|picker|panel|sidebar|drawer|dialog|form|details|settings|preview|comparison|summary|banner|notice|message|changes)\b)/i,
  // "Leave plans" is a page where people work, so these two end fewer things.
  /^(?:end|leave)\s+(?:(?!(?:and|or|to)\b)\S+\s+){0,3}(?:subscription|membership|trial|workspace|organi[sz]ation)s?\b/i,
  /\bremove\b/i,
  /\brevoke\b/i,
];
/** SIGNS_OUT is an address that ends a session by being opened: /logout,
 *  /users/sign_out, /session?action=logout. A page about it, /docs/logout-guide, is not. */
export const SIGNS_OUT = /^[^?#]*\/(?:log|sign)[-_]?(?:out|off)(?=$|[/.?#])|[?&](?:[^=&#]*=)?(?:log|sign)[-_]?(?:out|off)(?=$|[=&#])/i;
/** leadsOut is whether something a control is called is such an address. */
export const leadsOut = (said: string): boolean => said.startsWith('/') && SIGNS_OUT.test(said);
/** saysOf is all a control is called and where it leads, its name first. */
export const saysOf = (page: { readonly also?: Readonly<Record<string, readonly string[]>> }, control: string): readonly string[] =>
  [control, ...(page.also && Object.hasOwn(page.also, control) ? page.also[control]! : [])];
