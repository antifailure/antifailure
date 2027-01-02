// What a field on a page is called, and finding the field with that name.
//
// One reading, used by both sides. The planner reads the names of a page's
// fields to decide what to type, and typing has to find the field the name came
// from. They were two readings: the planner knew labels, placeholders and the
// name attribute, and typing knew labels, by their raw text. Where the two
// differed, a field was offered, chosen, and then could not be found.
//
//     <input placeholder="Email">
//
// was read as "Email" and failed after thirteen seconds, and a sign-in form
// built that way was reported as no sign-in form at all. A label wrapped around
// its field has text that ends in a space, so it was found only once three
// seconds had gone by on an exact match that could never come.

import type { ElementHandle, Page as PWPage } from 'playwright';

/** Everything a person types into or chooses from.
 *
 * Asked for through Playwright rather than document.querySelectorAll, because
 * its CSS reaches into a web component's open shadow root and the document's
 * does not. */
export const FIELDS = 'input, textarea, select';

/** One field, as the page describes it. */
export interface FieldRead {
  /** labels is every name the page gives the field in so many words: an
   *  aria-label, a label element, whatever aria-labelledby points at. */
  readonly labels: readonly string[];
  /** hints is what a person goes by when there is no label: the placeholder,
   *  then the title. */
  readonly hints: readonly string[];
  /** attribute is the name the form submits the field under. Nobody sees it,
   *  so it is the last thing a field is called and never a partial match. */
  readonly attribute: string;
  readonly type: string;
  readonly filled: boolean;
  readonly required: boolean;
  readonly visible: boolean;
  readonly enabled: boolean;
  /** behind says that the page keeps the field from a screen reader, as it does
   *  with one that stands behind a control it draws itself. */
  readonly behind?: boolean;
  readonly formIndex?: number;
}

/** nameOf is what a field is called when it has to be called one thing. Empty
 *  when the page gives it no name at all. */
export function nameOf(field: FieldRead): string {
  return field.labels[0] ?? field.hints[0] ?? field.attribute;
}

/** canBeSeen is whether somebody sees the element. A dialog that faded away is still
 *  on the page. It runs in the page, so it can use nothing from this file. */
export function canBeSeen(el: Element): boolean {
  return el.isConnected && (typeof el.checkVisibility !== 'function'
    || el.checkVisibility({ visibilityProperty: true, opacityProperty: true }));
}

/** readFields describes the elements it is given. It runs in the page, so it
 *  can use nothing from this file. */
export function readFields(elements: Element[]): FieldRead[] {
  const said = (text: string | null | undefined): string[] => {
    const trimmed = (text ?? '').trim();
    return trimmed ? [trimmed] : [];
  };
  // A checkbox and a radio carry a `value` whether or not anybody chose
  // them: an unticked <input type=checkbox> reads "on" and an unchosen
  // radio reads whatever the markup gave it. So `filled: !!input.value`
  // was TRUE for every one of them, always, and a planner that skips
  // filled fields skipped every acknowledgment and every option group on
  // every page. That is the reason this repository's own careers form
  // could not be completed by its own agent: the required "I understand
  // there is no salary" box and the role radios all reported themselves
  // as already answered.
  //
  // A radio is answered when its GROUP has a chosen member rather than
  // when this particular option is the chosen one. Reported per option it
  // would send a planner to tick the second role after the first, which
  // in a radio group means changing its mind rather than making progress.
  const chosenInGroup = (input: HTMLInputElement): boolean => {
    const scope = input.form ?? document;
    if (!input.name) return input.checked;
    return Array.from(
      scope.querySelectorAll<HTMLInputElement>(
        `input[type="radio"][name="${CSS.escape(input.name)}"]`),
    ).some((option) => option.checked);
  };
  const answered = (input: HTMLInputElement): boolean => {
    if (input.type === 'checkbox') return input.checked;
    if (input.type === 'radio') return chosenInGroup(input);
    return !!input.value;
  };
  return elements.map((el) => {
    const input = el as HTMLInputElement;
    const root = el.getRootNode() as Document | ShadowRoot;
    const pointed = (el.getAttribute('aria-labelledby') ?? '').split(/\s+/)
      .flatMap((id) => (id ? said(root.getElementById(id)?.textContent) : []));
    return {
      labels: [
        ...said(el.getAttribute('aria-label')),
        ...Array.from(input.labels ?? []).flatMap((label) => said(label.textContent)),
        ...said(pointed.join(' ')),
      ],
      hints: [...said(el.getAttribute('placeholder')), ...said(el.getAttribute('title'))],
      attribute: (el.getAttribute('name') ?? '').trim(),
      type: input.type || el.tagName.toLowerCase(),
      filled: answered(input),
      ...(input.form ? { formIndex: Array.from(document.forms).indexOf(input.form) } : {}),
      required: input.required,
      // A field the browser will not let anybody interact with is not a
      // field. The honeypot on this repository's own careers form is the
      // case: it is a labelled text input inside a `hidden` div, so it
      // reported itself as ordinary here, and a planner that filled it
      // would either time out against an invisible element or, worse,
      // succeed and be refused by the server as a bot.
      visible: input.type !== 'hidden'
        && (typeof input.checkVisibility !== 'function' || input.checkVisibility({ visibilityProperty: true })),
      // Asked of the browser, because `disabled` is this element's own
      // attribute: a field in a disabled fieldset has none and is as shut.
      enabled: !el.matches(':disabled'),
      behind: el.getAttribute('aria-hidden') === 'true',
    };
  });
}

/** buttonsBeside names the buttons of the form an element is in. It runs in the
 *  page, so it can use nothing from this file.
 *
 *  Not every form is a <form>. One made of plain elements is taken to be the
 *  nearest thing around the field that holds a button. */
export function buttonsBeside(el: Element): string[] {
  const BUTTONS = 'button, input[type="submit"], input[type="button"], [role="button"]';
  let form: Element | null = (el as HTMLInputElement).form ?? el.closest('[role="form"]');
  for (let at = el.parentElement; form === null && at !== null; at = at.parentElement) {
    if (at.querySelector(BUTTONS) !== null) form = at;
  }
  return Array.from(form?.querySelectorAll<HTMLInputElement>(BUTTONS) ?? [])
    .filter((button) => typeof button.checkVisibility !== 'function' || button.checkVisibility())
    .map((button) => (button.getAttribute('aria-label') || button.textContent || button.value
      || button.title).replace(/\s+/g, ' ').trim());
}

/** The same pattern with its anchors taken off.
 *
 * The patterns in FIELD are anchored on purpose: an unanchored /email/ matches
 * the newsletter box on a marketing page and /email address/ almost never
 * does. What anchoring also excludes, and nobody noticed until this
 * repository's own console was driven, is a field whose label carries its own
 * hint text. A wrapping label computes ONE accessible name out of everything
 * inside it, so
 *
 *     <label>Email address <input> We send a link that signs you in.</label>
 *
 * is named "Email address We send a link that signs you in." and the anchored
 * pattern matches nothing at all.
 */
function body(field: RegExp): string {
  return field.source.replace(/^\^/, '').replace(/\$$/, '');
}

/** What may stand around a name without being part of it: space, the star of a
 *  required field, a colon. */
const EDGE = '[\\s*:]*';

/** formOf describes the form an element is in: what it submits and the names of its
 *  buttons. It runs in the page, so it can use nothing from this file. */
export function formOf(el: Element): string {
  const BUTTONS = 'button, input[type="submit"], input[type="button"], [role="button"]';
  let form: Element | null = (el as HTMLInputElement).form ?? el.closest('[role="form"]');
  for (let at = el.parentElement; form === null && at !== null; at = at.parentElement) {
    if (at.querySelector(BUTTONS) !== null) form = at;
  }
  const seen = (one: Element) => typeof one.checkVisibility !== 'function' || one.checkVisibility();
  const fields = Array.from(form?.querySelectorAll<HTMLInputElement>('input, textarea, select') ?? [])
    .filter((one) => one.type !== 'hidden' && seen(one))
    .map((one) => [one.type, one.name || (one.labels?.[0]?.textContent ?? one.placeholder ?? '').trim()]);
  const buttons = Array.from(form?.querySelectorAll<HTMLInputElement>(BUTTONS) ?? [])
    .filter(seen).map((one) => (one.getAttribute('aria-label') || one.textContent || one.value || '').replace(/\s+/g, ' ').trim());
  return JSON.stringify([fields, buttons]);
}

/** How well a field answers to a name, best first. Undefined when it does not. */
function closeness(field: FieldRead, wanted: RegExp): number | undefined {
  const exact = new RegExp(`^${EDGE}(?:${body(wanted)})${EDGE}$`, wanted.flags);
  const loose = new RegExp(body(wanted), wanted.flags);
  // As written, and with each run of white space as one space, because a label
  // laid out over several lines is one name to whoever reads it, and a model
  // asked to name the field writes it on one line.
  const any = (names: readonly string[], pattern: RegExp) =>
    names.some((name) => pattern.test(name) || pattern.test(name.replace(/\s+/g, ' ')));
  if (any(field.labels, exact)) return EXACT_LABEL;
  if (any(field.labels, loose)) return LOOSE_LABEL;
  if (any([...field.hints, field.attribute], exact)) return EXACT_HINT;
  if (any(field.hints, loose)) return LOOSE_HINT;
  return undefined;
}

const EXACT_LABEL = 0;
/** Before a hint, however exact: a newsletter box submitted as "email" is no
 *  better an answer than a field labelled "Your work email". */
const LOOSE_LABEL = 1;
const EXACT_HINT = 2;
const LOOSE_HINT = 3;

/** What a field is wanted for. A checkbox is chosen and a text box is typed
 *  into, and each of the two throws when it is asked for the other, so a
 *  checkbox called "Email me a copy" is no answer to where an address goes. */
export type Use = 'type' | 'choose';

const CHOSEN = new Set(['checkbox', 'radio', 'select-one', 'select-multiple']);
/** Inputs that are neither. A file is attached and the rest are buttons. */
const NEITHER = new Set(['submit', 'button', 'image', 'reset', 'file', 'hidden']);

function suits(field: FieldRead, use: Use): boolean {
  if (NEITHER.has(field.type)) return false;
  // A dropdown can be asked for either way: by the option it has to show, or by any.
  if (field.type.startsWith('select-')) return true;
  return CHOSEN.has(field.type) === (use === 'choose');
}

/** How long a field whose name is only close waits for one whose name is
 *  exact.
 *
 * A page that renders its form after a fetch has no fields at all for the
 * first few hundred milliseconds, or has only the newsletter box in its
 * footer. Settling at once for a close name would pick the wrong field on
 * exactly the pages where precision matters most. An exact name is taken the
 * moment it is there. */
const CLOSER_MS = 300;

/** How often a page that does not have the field yet is read again. */
const LOOK_MS = 100;

export type Found = ElementHandle<HTMLElement | SVGElement>;

/** findField returns the field that answers best to the name, once there is
 *  one, or a sentence saying what the page had instead.
 *
 * An element rather than a locator, because what was read and what is typed
 * into have to be the same field. A locator is looked up again at each use, and
 * the second look can land on another one. */
export async function findField(
  page: PWPage, wanted: RegExp, use: Use, budgetMs: number,
  needs: { readonly enabled: boolean; readonly labelled?: boolean; readonly formIndex?: number | undefined } = { enabled: true },
): Promise<Found | string> {
  const deadline = Date.now() + budgetMs;
  let closeSince: number | undefined;
  for (;;) {
    // A navigation in progress takes the page out from under either call. That
    // is a page that has not arrived rather than one without the field.
    const handles = await page.$$(FIELDS).catch(() => []);
    const read = handles.length === 0 ? [] : await page.evaluate(readFields, handles).catch(() => []);

    let best: { readonly at: number; readonly how: number } | undefined;
    read.forEach((field, at) => {
      if (needs.formIndex !== undefined && field.formIndex !== needs.formIndex) return;
      if (!field.visible || (needs.enabled && !field.enabled) || !suits(field, use)) return;
      const how = closeness(field, wanted);
      if (how !== undefined && (!needs.labelled || how <= LOOSE_LABEL) && (best === undefined || how < best.how)) best = { at, how };
    });

    const late = Date.now() >= deadline;
    if (best !== undefined && read[best.at]!.behind) {
      const drawn = await findDrawn(page, wanted, use, needs.formIndex);
      if (drawn) {
        void letGo(handles);
        return drawn;
      }
    }
    if (best !== undefined) {
      closeSince ??= Date.now();
      if (best.how === EXACT_LABEL || late || Date.now() - closeSince >= CLOSER_MS) {
        const found = handles[best.at]!;
        void letGo(handles.filter((handle) => handle !== found));
        return found;
      }
    } else {
      closeSince = undefined;
      const drawn = await findDrawn(page, wanted, use, needs.formIndex);
      if (drawn) {
        void letGo(handles);
        return drawn;
      }
    }
    void letGo(handles);
    if (late) return missing(read, wanted, use);
    await page.waitForTimeout(LOOK_MS);
  }
}

/** What an application draws itself where the browser has a field of its own. */
const DRAWN: Record<Use, string> = {
  type: '[contenteditable]:not([contenteditable="false"])',
  choose: '[role="checkbox"], [role="radio"], [role="switch"]',
};

/** findDrawn returns a field that is none of the browser's own, by its label. */
async function findDrawn(page: PWPage, wanted: RegExp, use: Use, formIndex?: number): Promise<Found | undefined> {
  const scope = formIndex === undefined ? page : page.locator('form').nth(formIndex);
  for (const pattern of [new RegExp(`^${EDGE}(?:${body(wanted)})${EDGE}$`, wanted.flags), new RegExp(body(wanted), wanted.flags)]) {
    const found = scope.getByLabel(pattern).and(scope.locator(DRAWN[use])).filter({ visible: true }).first();
    if (await found.count().catch(() => 0) === 0) continue;
    const handle = await found.elementHandle({ timeout: 500 }).catch(() => null);
    if (handle) return handle as Found;
  }
  return undefined;
}

/** letGo releases elements the page would otherwise keep alive for us. */
async function letGo(handles: readonly Found[]): Promise<void> {
  await Promise.all(handles.map((handle) => handle.dispose().catch(() => {})));
}

/** missing says why no field was found. It counts what is there and names nothing: a
 *  label can hold a telephone number or an address. */
function missing(read: readonly FieldRead[], wanted: RegExp, use: Use): string {
  const called = `called ${body(wanted).replace(/\\(.)/g, '$1')}`;
  const shown = read.filter((f) => f.visible && suits(f, use));
  if (shown.some((f) => !f.enabled && closeness(f, wanted) !== undefined)) return `the field ${called} is disabled.`;
  const what = use === 'type' ? 'to type into' : 'to choose from';
  return `no field on the page is ${called}. Fields ${what} that it has: ${shown.length}.`;
}

/** How long a field gets to appear, and then to take what is typed. */
const FIELD_MS = 13_000;

/** onField finds the field and does something with it, and does it again when
 *  the page replaced the field in between.
 *
 * A framework that takes over a served form swaps the element that was there
 * for its own, and one that rerenders on every keystroke elsewhere can do it at
 * any time. The element that was found is then no longer on the page, which is
 * a reason to look again and not a reason to stop. */
export async function onField<T>(
  page: PWPage, wanted: RegExp, use: Use,
  act: (field: Found, timeout: number) => Promise<T>,
  formIndex?: number,
): Promise<T> {
  const deadline = Date.now() + FIELD_MS;
  for (;;) {
    const found = await findField(page, wanted, use, Math.max(0, deadline - Date.now()), { enabled: true, formIndex });
    if (typeof found === 'string') throw new Error(`Timeout ${FIELD_MS}ms exceeded: ${found}`);
    try {
      return await act(found, Math.max(1_000, deadline - Date.now()));
    } catch (err) {
      const gone = await found.evaluate((el) => !el.isConnected).catch(() => true);
      if (!gone || Date.now() >= deadline) throw err;
    } finally {
      void letGo([found]);
    }
  }
}
