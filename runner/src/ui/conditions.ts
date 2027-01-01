// The same page when what it depends on has stopped answering.
//
// Every rule compares the page with itself: it is read healthy, then read again
// while its requests fail, and only the difference is judged. The judging takes
// plain readings and no browser, because a database the engine really stopped is
// judged by the same rules as a request this file refused.

import type { Locator, Page as PWPage, Request } from 'playwright';
import { destructive } from '../explore.ts';
import { freshIdentity, identityValueFor } from '../workflow.ts';
import { awake, click, find, orAsleep, StaysOff, waiting, type Control } from './control.ts';
import { offline } from './kept.ts';
import { PageSilent, unlessSilent } from './limit.ts';
import type { OpenedPage, Reading, UIObservation } from './types.ts';
import { newLines, saysEmpty, saysFailure, saysLoading, saysRefused, saysSuccess } from './words.ts';
import { rawErrorIn } from './leak.ts';
import type { Watch } from './watch.ts';
import { answered, asking } from './control.ts';

export interface PageState {
  readonly url: string;
  readonly text: string;
  /** busy is a spinner, a skeleton or aria-busy, which say loading in no words. */
  readonly busy: boolean;
  /** waits is where on the page something still loads. */
  readonly waits?: readonly string[];
  readonly fields: Readonly<Record<string, string>>;
  /** again is the names of the fields for a password or a code that works once. Typing
   *  them again is what a careful page asks for. */
  readonly again?: readonly string[];
  /** long is the names of the ones people write a text in. */
  readonly long?: readonly string[];
}
export interface ActionState {
  /** name is the control pressed, or undefined for simply opening the page. */
  readonly name?: string;
  readonly before: PageState;
  readonly after: PageState;
  readonly failed: readonly { readonly method: string; readonly path: string }[];
  /** hung is true when the requests never answered rather than failing. */
  readonly hung: boolean;
}

const MUTATING = /^(?:POST|PUT|PATCH|DELETE)$/;

/** almostEmpty is a page with next to nothing on it, beside what it shows when all is well. */
const almostEmpty = (now: PageState, healthy: PageState): boolean => {
  const n = now.text.trim().length;
  return n < 40 && n * 5 < healthy.text.trim().length;
};

/** judgeUnderFailure gives one cause one finding: the most specific that holds. */
export function judgeUnderFailure(healthy: PageState, act: ActionState, what: string): UIObservation[] {
  if (act.failed.length === 0) return [];
  // The browser's own page about having no connection. Any link on any site
  // leads there, and nothing on it was the application's to say.
  if (/^chrome-error:/.test(act.after.url)) return [];
  const { before, after } = act;
  const text = after.text.trim();
  const out: UIObservation[] = [];
  const first = act.failed.find((f) => MUTATING.test(f.method)) ?? act.failed[0]!;
  const request = `${first.method} ${first.path}`;
  const said = act.name ? `Pressing "${act.name}"` : 'Opening the page';
  const add = (kind: UIObservation['kind'], detail: string, fix: string, confidence: 'high' | 'medium' = 'high', parts: readonly string[] = []) => out.push({
    kind, severity: kind === 'no_timeout' ? 'advice' : 'defect', url: healthy.url, ...(act.name ? { control: act.name } : {}),
    confidence, detail, fix, measured: { request, failure: what }, ...(parts.length > 0 ? { parts } : {}),
  });
  const appeared = newLines(act.name ? before.text : healthy.text, text);
  // "Loading invoices" is a state when it is only there while something is wrong,
  // and a title when it is always there.
  const states = act.name ? [] : newLines(healthy.text, text).split('\n').filter((l) => /^(?:loading|fetching|searching)\b/i.test(l));
  const loading = after.busy || saysLoading(text) || states.length > 0
    // A button that now says what it is doing: "Paying", "Placing the order".
    || (!!act.name && !text.split('\n').some((l) => l.trim() === act.name) && /^\p{Lu}\p{Ll}+ing\b[\p{L} ]{0,24}(?:\.{3}|\u2026)?$/mu.test(appeared));
  // A leaked error is the page saying something, badly. It is reported as what
  // it is by the reading that finds it, and not a second time as silence.
  const told = saysFailure(act.name ? appeared : text) || rawErrorIn(text) !== undefined;

  // A form that was not there before, such as the one to sign in, is a page of its
  // own, however few words it has.
  const asks = Object.keys(after.fields).some((name) => !(name in healthy.fields));
  // One word and a mark is a page that is loading, and that is not an empty one.
  // How long it may go on is judged below. "Server Error (500)" is short as well,
  // and it does say what happened.
  if (!told && !asks && almostEmpty(after, healthy) && !loading) {
    add('blank_page', `${said} while ${what} left the page almost empty: ${text.length} characters where there are ${healthy.text.trim().length} when it works.`, 'Catch the failure at the page level and say what happened.');
  } else if (act.name && !told && first && MUTATING.test(first.method) && saysSuccess(appeared)) {
    add('false_success', `${said} said "${line(appeared, saysSuccess)}" when ${request} had failed because ${what}. The person leaves believing it worked.`, 'Check the response before saying it worked.');
  } else if (loading && !told) {
    if (act.hung) add('no_timeout', `${said} was still loading after 12 seconds because ${what}, with nothing said and no way out.`, 'Give the request a time limit and offer to try again.');
    else add('stuck_loading', `${request} failed because ${what}, and 10 seconds later the page still says it is loading. It will say so forever.`, 'Handle the failed request: stop the loading state and say what happened.', 'high', [...new Set([...text.split('\n').map((l) => l.trim()).filter(saysLoading), ...states, ...(after.waits ?? [])])]);
  } else if (!told && !act.hung && saysEmpty(appeared) && !saysEmpty(healthy.text)) {
    add('false_empty', `${request} failed because ${what}, and the page says "${line(appeared, saysEmpty)}". A failure is being shown as having no data.`, 'Tell the two apart: an empty answer is empty, a failed one is an error.', 'high', appeared.split('\n').filter(saysEmpty));
  } else if (act.name && !told && !act.hung && appeared === '' ) {
    add('silent_failure', `${said} failed (${request}, because ${what}) and nothing on the page changed or said so.`, 'Say that it failed and what to do next.');
  } else if (!act.name && !told && !act.hung && newLines(text, healthy.text).length > 0) {
    add('silent_failure', `${request} failed because ${what}. Part of the page is missing and nothing says so: "${newLines(text, healthy.text).split('\n')[0]!.slice(0, 80)}".`, 'Say which part could not be loaded.', 'medium', newLines(text, healthy.text).split('\n').slice(0, 40));
  }

  // Beside whichever of those held, because losing what somebody typed is a
  // second thing done to them and has its own fix.
  if (act.name && !act.hung && !saysSuccess(appeared)) {
    const lost = Object.entries(before.fields).filter(([k, v]) => v !== '' && !before.again?.includes(k) && after.fields[k] === '').map(([k]) => k);
    if (lost.length > 0) add('lost_input', `${said} failed because ${what}, and what was typed in ${lost.map((l) => `"${l}"`).join(', ')} is gone.`, 'Keep the form as it was until the request succeeds.');
  }
  return out;
}

function line(text: string, is: (t: string) => boolean): string {
  return (text.split('\n').find(is) ?? text).trim().slice(0, 80);
}

export async function readState(pw: PWPage): Promise<PageState> {
  const got = await pw.evaluate(() => {
    const fields: Record<string, string> = {}; const again: string[] = []; const long: string[] = [];
    for (const e of document.querySelectorAll<HTMLInputElement>('input, textarea, select')) {
      if (/^(hidden|submit|button|file|image)$/.test(e.type) || !e.checkVisibility()) continue;
      const name = (e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? e.placeholder ?? e.name ?? '').trim();
      // A ticked box is an answer like any other, and so is a choice in a list.
      if (name) fields[name] = /^(?:checkbox|radio)$/.test(e.type) ? (e.checked ? 'chosen' : '') : e.value;
      if (name && (e.type === 'password' || e.autocomplete === 'one-time-code')) again.push(name);
      if (name && e.tagName === 'TEXTAREA') long.push(name);
    }
    // The place in letters, because a number in a place is taken for a count.
    const place = (e: Element): string => { const up: string[] = []; for (let c: Element | null = e; c && c !== document.body && up.length < 8; c = c.parentElement) up.unshift(`${c.tagName.toLowerCase()}-${[...(c.parentElement?.children ?? [])].indexOf(c).toString(2).replace(/0/g, 'o').replace(/1/g, 'l')}`); return `something that loads\n${up.join(' ')}`; };
    const waits = [...document.querySelectorAll('[aria-busy="true"], [role="progressbar"]:not([aria-valuenow]), [class*="spinner" i], [class*="skeleton" i]')]
      .filter((e) => e.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && e.getBoundingClientRect().width > 0).map(place);
    return { text: document.body.innerText, busy: waits.length > 0, waits, fields, again, long };
  }).catch(unlessSilent({ text: '', busy: false, fields: {} }));
  return { url: pw.url(), ...got };
}

/** settle waits until the text has been still for a while and nothing asked for
 *  is still on its way, or the limit. A page that says it is taking a payment is
 *  still, and is not a place anybody stands. */
export async function settle(pw: PWPage, limitMs = 5_000, stillMs = 400): Promise<void> {
  const end = Date.now() + limitMs;
  // Two frames, so that what a press starts has begun before stillness counts.
  // Counted here and not waited for in the page: a page may be one that runs no
  // frame and no timer, and it would never say that they were over. An error
  // page served with a sandbox policy is one.
  await pw.evaluate(() => { const w = window as unknown as { __afDrawn: boolean }; w.__afDrawn = false; requestAnimationFrame(() => requestAnimationFrame(() => { w.__afDrawn = true; })); }).catch(unlessSilent(undefined));
  for (const until = Date.now() + 500; Date.now() < until;) {
    if (await pw.evaluate(() => (window as unknown as { __afDrawn?: boolean }).__afDrawn !== false).catch(unlessSilent(true))) break;
    await pw.waitForTimeout(16);
  }
  let last: string | undefined; let since = Date.now();
  while (Date.now() < end) {
    const now = await pw.evaluate(() => document.body?.innerText ?? '').catch(unlessSilent(''));
    if (now !== last) { last = now; since = Date.now(); } else if (Date.now() - since >= stillMs && !waiting(pw)) return;
    await pw.waitForTimeout(80);
  }
}

/** Patience is what the checks of one inspection learned of loading pages: the questions that
 *  a page works without an answer to, such as a stream, and until when a page that says it
 *  loads is waited for. The time is one for all checks of a page, or a page that never comes
 *  would cost it once for each. */
export interface Patience { readonly endless: Set<string>; readonly until: Map<string, number> }

/** STILL_LOADING opens the sentence that says what was not measured. The engine looks for it. */
export const STILL_LOADING = 'Still loading after 30 seconds, so not measured: ';

/** hasLoaded waits for a page that is to be measured. settle is over after a few seconds, also
 *  when the page still draws grey bars, and what is measured then is the bars. A question
 *  refused for coming too fast is held for up to 25 seconds. It answers false when the page
 *  still says that it loads and is still owed an answer. */
export async function hasLoaded(pw: PWPage, page: string, p: Patience, limitMs = 30_000): Promise<boolean> {
  const loads = async () => { const s = await readState(pw); return s.busy || saysLoading(s.text); };
  const known = new Set(p.endless); const out = new Set(p.endless);
  // A page that does not say that it loads may have a stream open, so it has less time.
  let ms = Math.min(limitMs, 10_000);
  if (await loads()) { const until = p.until.get(page) ?? Date.now() + limitMs; p.until.set(page, until); ms = Math.max(0, until - Date.now()); }
  await answered(pw, ms, out);
  // The answer is there a moment before it is drawn.
  for (const until = Date.now() + 2_000; asking(pw, known).length === 0 && Date.now() < until && await loads();) await pw.waitForTimeout(100);
  await settle(pw, 2_000, 250);
  if (asking(pw, known).length > 0 && await loads()) return false;
  p.until.delete(page); for (const q of out) p.endless.add(q);
  return true;
}

/** turnedDown is a page refusing what was entered, by what it says or by how it
 *  marks the field. The marks are for people who cannot see the words, and they
 *  are the same in every language. */
export async function turnedDown(pw: PWPage, appeared: string): Promise<boolean> {
  if (saysRefused(appeared)) return true;
  return pw.evaluate((appeared) => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true });
    const describes = (e: Element) => (e.getAttribute('aria-describedby') ?? e.getAttribute('aria-errormessage') ?? '').split(/\s+/).map((id) => (id && document.getElementById(id)?.innerText.trim()) || '');
    return [...document.querySelectorAll('[aria-invalid=true]')].some((e) => vis(e) && (appeared === '' || describes(e).some((d) => d !== '' && appeared.includes(d.split('\n')[0]!))));
  }, appeared).catch(() => false);
}

export type NetworkCondition = 'api_error' | 'api_hang' | 'offline';
const WHAT: Record<NetworkCondition, string> = {
  api_error: 'the server answered 500', api_hang: 'the server never answered', offline: 'the network was gone',
};
type Watched = OpenedPage & { readonly watch: Watch };
interface Doable { readonly name: string; readonly form: boolean }

const isCall = (r: Request) => /^(?:fetch|xhr)$/.test(r.resourceType());

/** fail puts the condition on a page and records what it broke. */
export async function fail(page: Watched, condition: NetworkCondition): Promise<{ calls: { method: string; path: string }[]; lift: () => Promise<void> }> {
  const { pw, watch } = page;
  const calls: { method: string; path: string }[] = [];
  const note = (r: Request) => { watch.owns(r); calls.push({ method: r.method(), path: new URL(r.url()).pathname }); };
  watch.injecting = true;
  if (condition === 'offline') {
    const seen = (r: Request) => { if (isCall(r)) note(r); };
    pw.on('requestfailed', seen);
    offline.add(pw.context()); await pw.context().setOffline(true);
    return { calls, lift: async () => { pw.off('requestfailed', seen); await pw.context().setOffline(false); offline.delete(pw.context()); watch.injecting = false; } };
  }
  await pw.route('**/*', async (route) => {
    if (!isCall(route.request())) { await route.fallback(); return; }
    note(route.request());
    if (condition === 'api_error') await route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"Internal Server Error"}' }).catch(() => undefined);
    // A hang is a route nobody answers. Closing the page releases it.
  });
  return { calls, lift: async () => { await pw.unrouteAll({ behavior: 'ignoreErrors' }); watch.injecting = false; } };
}

async function doables(pw: PWPage): Promise<Doable[]> {
  const out: Doable[] = [];
  for (const c of await orAsleep(pw)) if (c.role !== 'link' && c.name.length < 60 && !out.some((o) => o.name === c.name)) out.push({ name: c.name, form: c.form || c.waits === true });
  return out;
}

/** SLOW is how long one field may take. A field that was read as open takes a
 *  value at once, so this is only ever spent on a machine that is very busy,
 *  where giving up sooner sends an empty form and calls it a filled one. */
const SLOW = 5_000;
/** canTake is whether a field that took no value takes any. A machine that was too slow to
 *  fill it in can be too slow for this question as well, and no answer is not a no. Only a
 *  field that is read only, or that is not there any more, has nothing to wait for. */
const canTake = (f: Locator): Promise<boolean> =>
  f.isEditable({ timeout: SLOW }).catch(async () => (await f.count().catch(() => 1)) > 0);

/** dayFor is a day the field takes: the fifteenth of a month, which moves to the
 *  fourteenth or the sixteenth and never to another month when a time zone is
 *  mishandled. A booking is for a day to come, and a birthday is not. */
export function dayFor(f: { readonly name: string; readonly min: string; readonly max: string }, now = new Date()): string {
  if (/birth|born|\bdob\b/i.test(f.name)) return '1990-01-15';
  const day = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 15)); const text = () => day.toISOString().slice(0, 10);
  if (f.max && text() > f.max) { const last = new Date(`${f.max}T00:00:00Z`); day.setTime(Date.UTC(last.getUTCFullYear(), last.getUTCMonth() - (last.getUTCDate() < 15 ? 1 : 0), 15)); }
  if (f.min && text() < f.min) { const first = new Date(`${f.min}T00:00:00Z`); day.setTime(Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + (first.getUTCDate() > 15 ? 1 : 0), 15)); }
  return f.max && text() > f.max ? f.min || f.max : text();
}

/** fillForm types a value into every empty field, so a submit is a real one. */
/** tickOne answers a form that is waiting for a choice: the first box or option
 *  that has not been chosen. It is pressed as itself, since many are drawn by
 *  their label and are a point wide. */
async function tickOne(pw: PWPage): Promise<boolean> {
  return pw.evaluate(() => {
    const free = [...document.querySelectorAll<HTMLInputElement>('input[type="checkbox"], input[type="radio"]')].filter((e) => !e.disabled && !e.checked && e.checkVisibility());
    const first = free.find((e) => e.type === 'checkbox' || !document.querySelector(`input[type="radio"][name="${CSS.escape(e.name)}"]:checked`));
    first?.click();
    return first !== undefined;
  });
}

/** shortName is an example that is small letters joined by hyphens, "checkout-friday",
 *  and not the shape of a date. A field that shows one takes nothing else. */
const shortName = (example: string): boolean => /^(?=.*[a-z])[a-z0-9]+(?:-[a-z0-9]+)+$/.test(example) && !/(?:^|-)([a-z])\1+(?:-|$)/.test(example);

/** fillForm gives every field a value a person might enter. It returns the forms, by the
 *  mark they were given, with a field that can be written in and did not take its value
 *  in time. That is this computer being slow and says nothing of the form. */
export async function fillForm(pw: PWPage, seed: string): Promise<string[]> {
  const identity = freshIdentity(seed); const late: string[] = [];
  const fields = pw.locator('input:visible, textarea:visible, select:visible');
  for (let i = 0, n = Math.min(await fields.count(), 30); i < n; i++) {
    const f = fields.nth(i);
    try {
      const info = await f.evaluate((e: HTMLInputElement) => {
        // Nobody can type into a closed drawer, also when a component stands in it.
        const inert = (x: Element): boolean => { const root = x.getRootNode(); return !!x.closest('[inert]') || (root instanceof ShadowRoot && inert(root.host)); };
        return { type: e.tagName === 'SELECT' ? 'select' : e.type, name: (e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? e.placeholder ?? e.name ?? '').trim(), value: e.value, required: e.required, digits: /^(?:numeric|decimal)$/.test(e.inputMode) && e.autocomplete !== 'one-time-code' && !/code|card|post|zip|phone|account/i.test(`${e.name} ${e.labels?.[0]?.textContent ?? ''}`), off: e.disabled || e.readOnly || inert(e), shows: e.placeholder ?? '', min: e.min ?? '', max: e.max ?? '',
        hint: `${(e.getAttribute('aria-describedby') ?? '').split(/\s+/).map((id) => (id && document.getElementById(id)?.textContent) || '').join(' ')} ${e.placeholder ?? ''}` }; })
        .catch((e: unknown) => { if (e instanceof PageSilent) late.push('unknown'); throw e; });
      if (info.off) continue;
      if (info.type === 'checkbox' || info.type === 'radio') { if (info.required) await f.check({ timeout: SLOW }); continue; }
      if (info.value || /^(?:hidden|submit|button|file|image|reset|range|color)$/.test(info.type)) continue;
      if (info.type === 'select') { await f.selectOption({ index: 1 }, { timeout: SLOW }); continue; }
      const typed: Record<string, string> = { number: '3', date: dayFor(info), time: '10:30', 'datetime-local': `${dayFor({ ...info, min: info.min.slice(0, 10), max: info.max.slice(0, 10) })}T10:30`, month: '2026-01', week: '2026-W03', url: 'https://example.test/' };
      // A page that says which code to use has said what a real one looks like.
      const given = /(?:for example|for instance|e\.g\.|such as|example:)[,:]? +["\u201c]?([^\n,;"\u201d]{2,40}?)["\u201d]?(?:\.?(?: |$)(?=[A-Z]|$)|[,;\n]|$)/i.exec(info.hint)?.[1]?.replace(/\.$/, '')
        ?? (/code|coupon|voucher|promo/i.test(info.name) ? /\b(?=[A-Z0-9]*[A-Z])(?=[A-Z0-9]*\d)[A-Z0-9]{5,14}\b/.exec(info.hint)?.[0] : undefined);
      await f.fill(typed[info.type] ?? given ?? (info.digits ? '3' : undefined) ?? (info.type === 'text' && shortName(info.shows) ? 'antifailure-test' : undefined) ?? identityValueFor(info.name || info.type, identity) ?? 'Antifailure test', { timeout: SLOW }).catch(async (e: unknown) => {
        if (e instanceof PageSilent || (e instanceof Error && e.name === 'TimeoutError' && await canTake(f))) late.push(await f.evaluate((e) => e.closest('[data-af-form]')?.getAttribute('data-af-form') ?? 'none').catch(() => 'unknown'));
        throw e;
      });
    } catch (e) {
      // One field that will not take a value does not stop the rest. A mistake of
      // our own does, or every form is sent empty and nobody is told.
      if (e instanceof TypeError || e instanceof ReferenceError) throw e;
    }
  }
  // Still waiting with every field filled in, so it is waiting for a choice.
  if (await pw.locator('button:disabled:visible, input[type="submit"]:disabled:visible').count() > 0) await tickOne(pw);
  return late;
}

/** WANTED is what a form wants to see typed before it ends something. */
const WANTED = /\b(?:re)?(?:type|enter|write) (?:in )?["\u201c\u2018'`]?(.{1,80}?)["\u201d\u2019'`]? (?:(?:below|here|again|in (?:the|this) (?:box|field)) )?to (?:confirm|delete|close|proceed|continue)\b/i;

/** RIGHTS is what decides who may do what. Saved with another value it can lock the very
 *  person out who is looking at the application, and every page after that refuses them. */
const RIGHTS = /(?<![a-z])(?:roles?|permissions?|access|status|plans?|passwords?|sso|single sign[- ]?on|mfa|2fa|two[- ]?(?:factor|step)|admin(?:istrator)?|owner)(?![a-z])/i;

/** changeable marks what can be made different in the form of a button, the plainest
 *  first: a text, a number, a box, a choice. Not what a page or a person is found by,
 *  nor what would turn the whole application around, take a right from somebody or end
 *  something, and nothing at all in a form that wants something typed before it ends
 *  something. A box is ticked and never cleared, because a tick can be what keeps people safe. */
async function changeable(pw: PWPage, want: Pick<Control, 'name'> & Partial<Pick<Control, 'role' | 'nth'>>): Promise<{ readonly at: string; readonly how: 'text' | 'number' | 'tick' | 'choose'; readonly value: string }[]> {
  const some = await pw.evaluate(({ want, wanted }) => {
    const af = (window as unknown as { __af: { list(): { e: HTMLElement; c: Control }[] } }).__af;
    const same = af.list().filter((x) => x.c.name === want.name && (want.role ? x.c.role === want.role : x.c.role !== 'link'));
    const e = (same.find((x) => x.c.nth === (want.nth ?? 0)) ?? same[0])?.e as HTMLButtonElement | undefined; if (!e) return [];
    // What was marked for another form of this page is not meant any more.
    for (const old of document.querySelectorAll('[data-af-change]')) old.removeAttribute('data-af-change');
    const SOME = 'input, select, textarea'; let around: Element | null = e.type === 'submit' ? e.form : null;
    for (let c = e.parentElement; !around && c && c !== document.body; c = c.parentElement) if (c.querySelector(SOME)) around = c;
    const out: { at: string; how: 'text' | 'number' | 'tick' | 'choose'; value: string; rank: number; says: string }[] = [];
    for (const f of around?.querySelectorAll<HTMLInputElement | HTMLSelectElement>(SOME) ?? []) {
      if (f.matches(':disabled, [readonly]') || !f.checkVisibility({ visibilityProperty: true })) continue;
      const says = [...[...(f.labels ?? [])].map((l) => l.textContent), f.getAttribute('aria-label'), f.getAttribute('placeholder'), f.name, f.id].filter(Boolean).join(' ').replace(/\s+/g, ' ');
      if (new RegExp(wanted, 'i').test(`${says} ${around!.textContent?.replace(/\s+/g, ' ') ?? ''}`)) return [];
      if (/\b(?:slug|sub-?domain|domain|handle|user ?name|login|path|key|token|host|repo\w*|language|lang|locale|region|time ?zone|currency|theme|(?:web|site|page) ?(?:address|url)|url|id)\b/i.test(says)) continue;
      const at = `c${out.length}`; let one: Omit<(typeof out)[number], 'at' | 'says'> | undefined; let chosen = '';
      if (f instanceof HTMLSelectElement) { const other = [...f.options].find((o) => !o.selected && !o.disabled && o.value !== ''); if (other) { one = { how: 'choose', value: other.value, rank: 3 }; chosen = `${other.label} ${other.value}`; } }
      else if (f.type === 'number' || f.type === 'range') { if (f.type === 'number') one = { how: 'number', value: String(Number(f.value || 1) + (f.max !== '' && Number(f.value) >= Number(f.max) ? -1 : 1)), rank: 1 }; }
      else if (f.type === 'checkbox' && !f.checked) one = { how: 'tick', value: '', rank: 2 };
      // The same letter comes and goes, or a name grows by one with every check.
      else if (/^(?:text|search|textarea)$/.test(f.type)) one = { how: 'text', value: /\S2$/.test(f.value) ? f.value.slice(0, -1) : `${f.value}2`, rank: 0 };
      if (!one) continue;
      f.setAttribute('data-af-change', at); out.push({ at, ...one, says: `${says} ${chosen}` });
    }
    return out;
  }, { want: { name: want.name, ...(want.role ? { role: want.role } : {}), ...(want.nth === undefined ? {} : { nth: want.nth }) }, wanted: WANTED.source });
  // "accessLevel" and "user_role" are names in the code of a page, and say it in two words.
  const words = (says: string) => says.replace(/([a-z])(?=[A-Z])/g, '$1 ').replace(/_/g, ' ');
  return some.filter((f) => !destructive(words(f.says)) && !RIGHTS.test(words(f.says))).sort((a, b) => a.rank - b.rank).slice(0, 4).map(({ at, how, value }) => ({ at, how, value }));
}

/** ready fills in the form a button belongs to and waits until the button can be
 *  pressed. Many cannot before everything is typed. "Save" often cannot before
 *  something is different from what was saved, so then one thing is changed. It answers
 *  whether the button is on, and with which forms were late, as fillForm does. */
export async function ready(pw: PWPage, want: Pick<Control, 'name'> & Partial<Pick<Control, 'role' | 'nth'>>, seed: string): Promise<{ readonly on: boolean; readonly late: readonly string[] }> {
  const late = await fillForm(pw, seed);
  // Not there at all is for whoever looks for it next to say.
  const on = async (patience: number): Promise<boolean> => {
    for (const began = Date.now(); ; await pw.waitForTimeout(50)) {
      if (await awake(pw, want) !== false) return true;
      if (Date.now() - began > (waiting(pw) ? 4_000 : patience)) return false;
    }
  };
  if (await on(1_000)) return { on: true, late };
  for (const c of await changeable(pw, want)) {
    const f = pw.locator(`[data-af-change="${c.at}"]`);
    try {
      if (c.how === 'choose') await f.selectOption(c.value, { timeout: 1_500 }); else if (c.how === 'tick') await f.click({ timeout: 1_500 }); else await f.fill(c.value, { timeout: 1_500 });
    } catch (e) { if (e instanceof PageSilent) throw e; continue; }
    if (await on(300)) return { on: true, late };
  }
  return { on: false, late };
}

export interface ConditionRun {
  readonly open: () => Promise<Watched>;
  readonly url: string;
  readonly condition: NetworkCondition;
  readonly seed: string;
  /** enter walks to the state being judged, when an address alone does not. */
  readonly enter?: (pw: PWPage) => Promise<void>;
  /** readText reads the failing page for leaked errors, when given. */
  readonly readText?: (pw: PWPage) => Promise<Reading>;
}

/** loaded looks again at a page that only says it is loading, or that has next to
 *  nothing on it, until it shows something else or its time is over. On a slow
 *  machine the message about a failure comes after the word Loading, and that word
 *  was once taken for all the page had to say. A page on its way to another
 *  address, such as the one to sign in, is empty for a moment in between. */
export async function loaded(pw: PWPage, first: PageState, healthy: PageState, patienceMs = 9_000): Promise<PageState> {
  let state = first;
  for (const until = Date.now() + patienceMs; Date.now() < until && (state.busy || saysLoading(state.text) || /^(?:loading|fetching|searching)\b/im.test(state.text) || almostEmpty(state, healthy));) {
    await pw.waitForTimeout(300); state = await readState(pw);
  }
  // What came may still be coming, one part after the other.
  if (state !== first) { await settle(pw, 1_500); state = await readState(pw); }
  return state;
}

/** runCondition reads one page healthy, then failing, then recovered. */
export async function runCondition(o: ConditionRun): Promise<Reading> {
  const observations: UIObservation[] = [];
  const missing: string[] = [];
  const what = WHAT[o.condition];
  const hung = o.condition === 'api_hang';
  const visit = async <T>(act: (p: Watched) => Promise<T>): Promise<T> => {
    const p = await o.open();
    try { return await act(p); } finally { await p.close(); }
  };
  const go = async (pw: PWPage) => { if (o.enter) { await o.enter(pw); return; } await pw.goto(o.url, { waitUntil: 'load', timeout: 30_000 }); };
  const leaks = async (pw: PWPage) => {
    const r = await o.readText?.(pw).catch(() => undefined);
    for (const f of r?.observations ?? []) if (f.kind === 'raw_error' || f.kind === 'placeholder_text') observations.push({ ...f, detail: `${f.detail} It appears when ${what}.` });
  };

  const healthy = await visit(async ({ pw }) => { await go(pw); await settle(pw); return { state: await readState(pw), can: await doables(pw) }; });

  const load = visit(async (p) => {
    // Offline from the start is a browser error page, which is nobody's
    // interface, so the network goes once the page is there.
    // A state behind a press is opened by its presses, which are judged below.
    if (o.condition === 'offline' || o.enter) return;
    const broke = await fail(p, o.condition);
    await go(p.pw);
    // Asked after a wait, because the page has loaded before the requests its
    // script makes have reached anybody. Asked at once, the answer is always
    // that there were none, and the page is passed without being tested.
    await p.pw.waitForTimeout(1_500);
    if (broke.calls.length === 0) {
      missing.push(`Opening ${o.url} made no request to fail, so it was not judged while ${what}.`);
      await broke.lift();
      return;
    }
    if (hung) await p.pw.waitForTimeout(10_500);
    let after = await readState(p.pw);
    // Only a page that still looks busy earns the longer wait, and ends it itself.
    if (!hung) after = await loaded(p.pw, after, healthy.state);
    observations.push(...judgeUnderFailure(healthy.state, { before: healthy.state, after, failed: broke.calls, hung }, what));
    if (!hung) await leaks(p.pw);
    await broke.lift();
    await go(p.pw); await settle(p.pw);
    const back = await readState(p.pw);
    // Text that differs between two healthy visits proves nothing, so what is
    // asked is whether the failure is still being shown.
    if ((saysFailure(back.text) && !saysFailure(healthy.state.text)) || (back.busy && !healthy.state.busy)) {
      observations.push({ kind: 'no_recovery', severity: 'defect', url: o.url, confidence: 'high', detail: `The page still shows the failure after ${what} has ended and it was opened again.`, fix: 'Do not keep a failed answer. Ask again on the next visit.', measured: { failure: what } });
    }
  });

  const pressable = healthy.can.filter((c) => {
    if (!destructive(c.name)) return true;
    missing.push(`Did not press "${c.name}" on ${o.url} while ${what}: it looks like it destroys state.`);
    return false;
  });
  const chosen = [...pressable.filter((c) => c.form), ...pressable.filter((c) => !c.form)].slice(0, 6);
  for (const c of pressable.filter((c) => !chosen.includes(c))) missing.push(`Did not press "${c.name}" on ${o.url} while ${what}: only 6 controls are tried per page.`);

  const presses = chosen.map((c) => visit(async (p) => {
    try {
      await go(p.pw); await settle(p.pw);
      if (c.form && !(await ready(p.pw, { name: c.name }, o.seed)).on) { missing.push(`The form with "${c.name}" on ${o.url} was never sent, because ${new StaysOff(c.name).message}, so it was not judged while ${what}.`); return; }
      const before = await readState(p.pw);
      const broke = await fail(p, o.condition);
      p.watch.did(`pressing "${c.name}"`);
      await click(await find(p.pw, { name: c.name }), 4_000, { noWaitAfter: true });
      await p.pw.waitForTimeout(700);
      if (broke.calls.length === 0) { missing.push(`Pressing "${c.name}" on ${o.url} made no request to fail, so it was not judged while ${what}.`); return; }
      await p.pw.waitForTimeout(hung ? 11_300 : 800);
      let after = await readState(p.pw);
      if (!hung) after = await loaded(p.pw, after, before);
      observations.push(...judgeUnderFailure(before, { name: c.name, before, after, failed: broke.calls, hung }, what));
      if (!hung) await leaks(p.pw);
    } catch (err) {
      missing.push(`Could not press "${c.name}" on ${o.url} while ${what}: ${(err instanceof Error ? err.message : String(err)).split('\n')[0]}`);
    }
  }));
  const settled = await Promise.allSettled([load, ...presses]);
  if (settled[0]!.status === 'rejected') missing.push(`${o.url} could not be opened while ${what}: ${String(settled[0]!.reason).split('\n')[0]}`);
  return { observations, missing };
}
