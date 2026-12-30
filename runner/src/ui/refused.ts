// A wrong answer that the application used to refuse.
//
// A change can drop a check on the server, and nothing on the page shows it: what was
// refused yesterday is taken today. Many forms rightly take anything, so a wrong answer
// that is taken says nothing by itself. It counts only when the version before the change
// refused the same answer, in the same field of the same form.
//
// So there are two looks here. acceptedAnswers types wrong answers into the forms of the
// change and keeps those that were clearly taken. answerRefused types them into the version
// before it. Only a refusal that was seen there is an answer. A page, a form or a field
// that is not there, a press that sent nothing, an error and a limit are none, and neither
// look ever says that it could not do its part.

import type { Page as PWPage, Request } from 'playwright';
import { destructive } from '../explore.ts';
import type { Answer } from './asked.ts';
import { fillForm, readState, settle, turnedDown } from './conditions.ts';
import { patiently, ranOut } from './control.ts';
import { goTo, look, place, template, type FlowState } from './map.ts';
import { inBatches, type Watched } from './sweep.ts';
import type { UIObservation } from './types.ts';
import { formsOf, TEXT, type Form } from './use.ts';
import { newLines, saysInvalid, saysSuccess } from './words.ts';

/** Taken is a wrong answer as a question: which form, which field and what was typed. It
 *  holds raw addresses and goes from the runner to the engine and back. */
export interface Taken {
  /** at is the server where it was seen. */
  readonly at: string;
  readonly state: FlowState; readonly submit: string;
  readonly field: { readonly label: string; readonly name: string };
  readonly value: string;
}
/** Accepted is one that the change took. */
export interface Accepted { readonly observation: UIObservation; readonly ask: Taken; readonly state: FlowState }

/** FIELDS is how many fields of a form are tried, FORMS how many forms of a page, and
 *  QUESTIONS how many answers the version before the change is asked about. */
const FIELDS = 4; const FORMS = 3; const QUESTIONS = 6;

interface Field {
  readonly i: number; readonly label: string; readonly name: string; readonly type: string; readonly tag: string;
  readonly required: boolean; readonly off: boolean; /** out is a password, a code or a payment, which are never tried. */ readonly out: boolean;
}

const boxes = (pw: PWPage, form: Form) => form.scope(pw).locator(TEXT).filter({ visible: true });

async function fieldsOf(pw: PWPage, form: Form): Promise<Field[]> {
  const read = await boxes(pw, form).evaluateAll((all) => all.map((x, i) => {
    const e = x as HTMLInputElement;
    const label = (e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? (e.placeholder || e.name)).replace(/\s+/g, ' ').trim().replace(/\s*\*$/, '');
    return { i, label, name: e.name, type: e.type, tag: e.tagName, required: e.required || e.getAttribute('aria-required') === 'true', off: e.disabled || e.readOnly, complete: e.autocomplete, says: [e.name, e.id, label, e.placeholder].join(' ') };
  }));
  return read.map(({ complete, says, ...f }) => ({ ...f, out: /^(?:password|search)$/.test(f.type) || /^(?:one-time-code|current-password|new-password|cc-.*)$/.test(complete) || SECRET.test(says.replace(/([a-z])([A-Z])/g, '$1 $2').replace(/[_-]+/g, ' ')) }));
}
const SECRET = /\b(?:pass ?(?:word|code|phrase)|otp|2fa|mfa|totp|pin|(?:verification|security|one.?time|login|sign.?in) code|card ?(?:number|no|holder|holder name)|name on (?:the )?card|credit ?card|cc ?(?:number|num|name|exp|csc)|cvc|cvv|csc|iban|bic|swift|sort code|routing|account (?:number|no)|expir(?:y|es|ation))\b/i;

const isEmail = (f: Field): boolean => f.type === 'email' || /e-?mail/i.test(`${f.name} ${f.label}`);
/** wrongFor is what is wrong in a field, by what the field is. A required one that is no
 *  address and no number is left empty. */
const wrongFor = (f: Field): string => (isEmail(f) ? '!' : f.type === 'number' ? '-1' : f.required ? '' : '!');

/** chosen are the fields worth a try, those that most likely have a check first. A long
 *  text that nobody has to write takes anything. */
function chosen(all: readonly Field[]): Field[] {
  const turn = (f: Field) => (isEmail(f) ? 0 : f.type === 'number' ? 1 : f.required ? 2 : 3);
  return all.filter((f) => !f.off && !f.out && (f.label !== '' || f.name !== '') && (f.tag !== 'TEXTAREA' || f.required) && same(all, f) === f).sort((a, b) => turn(a) - turn(b) || a.i - b.i).slice(0, FIELDS);
}

/** same is that field in another build, and nothing when two of them could be it. */
function same(all: readonly Field[], f: Taken['field']): Field | undefined {
  for (const by of ['name', 'label'] as const) {
    if (f[by] === '') continue;
    const like = all.filter((x) => x[by] === f[by]);
    if (like.length === 1) return like[0];
    if (like.length > 1 && by === 'label') return undefined;
  }
  return undefined;
}

interface Look { readonly open: () => Promise<Watched>; readonly seed: string; readonly atOnce: number; /** until is when nothing more is begun. */ readonly until: number }

/** Outcome is what became of a form that was sent. unclear is everything that is neither
 *  clearly taken nor clearly refused. */
interface Outcome { readonly ended: 'taken' | 'refused' | 'unclear'; /** said is the page's own word for it. */ readonly said: string; /** where is the place it ended at, and moved whether that is another one. */ readonly where: string; readonly moved: boolean }
const UNCLEAR: Outcome = { ended: 'unclear', said: '', where: '', moved: false };

/** NO_ANSWER are the statuses that say nothing of what was typed: somebody who may not, a
 *  place that is not there, too many requests. An error of the server is none either. */
const NO_ANSWER: ReadonlySet<number> = new Set([401, 403, 404, 405, 408, 429]);
const saysNothing = (status: number): boolean => status >= 500 || NO_ANSWER.has(status);

/** standsIn is whether a wrong value was really sent, and not taken out or changed by the
 *  page on the way. */
function standsIn(body: string, value: string): boolean {
  return new RegExp(`(?:^|["'=\\s:>[])${value}(?=["'&\\s,}\\]<]|$)`, 'm').test(body);
}
function bodyOf(r: Request): string | undefined {
  const raw = r.postData(); if (raw === null) return undefined;
  try { return `${raw}\n${decodeURIComponent(raw.replace(/\+/g, ' '))}`; } catch { return raw; }
}
/** saysItFailed is an answer of data that calls itself a failure, whatever its status is. */
async function saysItFailed(r: Request): Promise<boolean> {
  const answer = await r.response(); if (!answer || !/json/.test(answer.headers()['content-type'] ?? '')) return false;
  const got: unknown = await answer.json().catch(() => undefined);
  if (!got || typeof got !== 'object') return false;
  const { error, errors, ok, success } = got as Record<string, unknown>;
  const full = (x: unknown) => (x && typeof x === 'object' ? Object.keys(x).length > 0 : Boolean(x));
  return full(error) || full(errors) || ok === false || success === false;
}

/** formIn is the form with that button, and with that field where two have the button. */
async function formIn(pw: PWPage, submit: string, field: Taken['field'] | undefined): Promise<Form | undefined> {
  const like = (await formsOf(pw, true)).filter((f) => f.submit === submit);
  if (like.length > 1 && field) {
    const has = await Promise.all(like.map(async (f) => same(await fieldsOf(pw, f), field) !== undefined));
    const those = like.filter((_, i) => has[i]);
    return those.length === 1 ? those[0] : undefined;
  }
  return like.length === 1 ? like[0] : undefined;
}

/** sendOnce fills in a form as a person would, with one wrong answer where a field is
 *  given, sends it and says what became of it. */
async function sendOnce(o: Look, state: FlowState, submit: string, seed: string, field?: Taken['field'], wrong = '', tries?: boolean): Promise<Outcome> {
  if (Date.now() >= o.until) return UNCLEAR;
  let p: Watched | undefined;
  try {
    p = await o.open(); const { pw } = p;
    if (!await goTo(pw, state, o.seed)) return UNCLEAR;
    const form = await formIn(pw, submit, field);
    if (!form || form.code || destructive(form.submit)) return UNCLEAR;
    if ((await fillForm(pw, seed)).some((f) => f === form.mark || f === 'unknown')) return UNCLEAR;
    for (const box of await form.scope(pw).locator('input[type=checkbox]').filter({ visible: true }).all()) await patiently(box, (timeout) => box.check({ timeout }), 1_500).catch((e: unknown) => { if (ranOut(e)) throw e; });
    let holds = async () => true;
    if (field && tries) {
      const at = same(await fieldsOf(pw, form), field);
      if (!at || at.off || at.out) return UNCLEAR;
      const box = boxes(pw, form).nth(at.i);
      // The check that may be gone is the one on the server, so the browser's own is
      // passed by, on this one page.
      await box.evaluate((e: HTMLInputElement) => { if (e.form) e.form.noValidate = true; });
      await patiently(box, (timeout) => box.fill(wrong, { timeout }), 2_000, { by: 'keyboard' });
      holds = async () => await box.inputValue({ timeout: 2_000 }) === wrong;
      if (!await holds()) return UNCLEAR;
    }
    await pw.keyboard.press('Tab'); await pw.waitForTimeout(150);
    // A page can put a value right when the field is left.
    if (!await holds()) return UNCLEAR;
    let enabled = await form.enabled(pw);
    for (let n = 0; n < 8 && enabled === false; n++) { await pw.waitForTimeout(250); enabled = await form.enabled(pw); }
    if (!enabled) return UNCLEAR;

    const before = await readState(pw); const from = place(await look(pw)); const wasMarked = await turnedDown(pw, '');
    const typed = (await boxes(pw, form).evaluateAll((all) => all.map((e) => (e as HTMLInputElement).value))).filter((v) => v !== wrong && v.length >= 3);
    const sent: Request[] = []; const going = new Set<Request>(); let page = 200;
    pw.on('request', (r) => { if (!/^(?:GET|HEAD|OPTIONS)$/.test(r.method()) && r.resourceType() !== 'ping') { sent.push(r); going.add(r); } });
    const over = (r: Request) => { going.delete(r); }; pw.on('requestfinished', over); pw.on('requestfailed', over);
    pw.on('response', (r) => { try { if (r.request().isNavigationRequest() && r.frame() === pw.mainFrame()) page = r.status(); } catch { /* A window that is not there yet. */ } });
    await form.press(pw); await settle(pw, 4_000, 350);
    if (going.size > 0) {
      for (const until = Date.now() + 10_000; going.size > 0 && Date.now() < until;) await pw.waitForTimeout(250);
      if (going.size > 0) return UNCLEAR;
      await settle(pw, 4_000, 350);
    }
    // Only what carries this form counts. A page can also send where somebody clicked.
    const carries = sent.filter((r) => {
      const body = bodyOf(r); if (body === undefined) return false;
      const ours = typed.length > 0 ? typed.some((v) => body.includes(v)) : r.isNavigationRequest() || (wrong !== '' && standsIn(body, wrong));
      return ours && (wrong === '' || standsIn(body, wrong));
    });
    if (carries.length === 0) return UNCLEAR;
    const statuses: number[] = [];
    for (const r of carries) { const answer = await r.response(); if (!answer) return UNCLEAR; statuses.push(answer.status()); }
    if (statuses.some(saysNothing) || saysNothing(page)) return UNCLEAR;

    const after = await readState(pw); const text = newLines(before.text, after.text); const lines = text.split('\n');
    const where = place(await look(pw)); const moved = where !== from;
    const quote = (is: (line: string) => boolean) => (lines.find(is) ?? '').slice(0, 100);
    if (statuses.some((s) => s === 400 || s === 422) || saysInvalid(text) || (!wasMarked && await turnedDown(pw, ''))) return { ended: 'refused', said: quote(saysInvalid), where, moved };
    if (statuses.some((s) => s >= 400) || page >= 400 || await turnedDown(pw, text)) return UNCLEAR;
    for (const r of carries) if (await saysItFailed(r)) return UNCLEAR;
    return moved || saysSuccess(text) ? { ended: 'taken', said: quote(saysSuccess), where, moved } : UNCLEAR;
  } catch { return UNCLEAR; } finally { await p?.close().catch(() => undefined); }
}
const sendWrong = (o: Look, state: FlowState, submit: string, seed: string, field: Taken['field'], wrong: string) => sendOnce(o, state, submit, seed, field, wrong, true);

/** within is an answer, or nothing when the time is up first. */
async function within<T>(until: number, act: Promise<T>): Promise<T | undefined> {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<undefined>((ok) => { timer = setTimeout(() => ok(undefined), Math.max(0, until - Date.now())); });
  try { return await Promise.race([act.catch(() => undefined), late]); } finally { clearTimeout(timer); }
}

/** acceptedAnswers types one wrong answer at a time into the forms of these pages, and
 *  returns those that were taken twice, in the way the right answers are. It hands over
 *  what it has when the time is up. */
export async function acceptedAnswers(o: Look & { readonly states: readonly FlowState[]; readonly at: string }): Promise<Accepted[]> {
  interface One { readonly state: FlowState; readonly submit: string; readonly fields: readonly Field[]; readonly took: (Accepted | undefined)[] }
  const forms: One[] = []; const known = new Set<string>();
  const list = async (state: FlowState): Promise<One[]> => {
    if (Date.now() >= o.until) return [];
    let p: Watched | undefined;
    try {
      p = await o.open(); const { pw } = p; const out: One[] = [];
      if (!await goTo(pw, state, o.seed)) return [];
      for (const f of (await formsOf(pw, true)).filter((f) => !destructive(f.submit) && !f.code).slice(0, FORMS)) {
        const fields = chosen(await fieldsOf(pw, f)); if (fields.length > 0) out.push({ state, submit: f.submit, fields, took: [] });
      }
      return out;
    } catch { return []; } finally { await p?.close().catch(() => undefined); }
  };
  const tryForm = async ({ state, submit, fields, took }: One, n: number): Promise<void> => {
    const seed = `${o.seed}-${n}`;
    const right = await sendOnce(o, state, submit, `${seed}-right`, fields[0]);
    if (right.ended !== 'taken') return;
    await Promise.all(fields.map(async (f, i) => {
      const value = wrongFor(f); const field = { label: f.label, name: f.name };
      let got = UNCLEAR;
      // Twice, because one lucky look must not start the version before the change.
      for (const turn of ['wrong', 'again']) {
        got = await sendWrong(o, state, submit, `${seed}-${turn}-${i}`, field, value);
        if (got.ended !== 'taken' || got.moved !== right.moved || got.where !== right.where) return;
      }
      const name = (f.label || f.name).slice(0, 60);
      const what = value === '' ? `"${name}" was left empty and the form was sent with "${submit}"` : `"${value}" was typed into "${name}" and sent with "${submit}"`;
      took[i] = { state, ask: { at: o.at, state, submit, field, value }, observation: {
        kind: 'no_longer_refused', severity: 'defect', url: state.url, control: name, confidence: 'high',
        detail: `${what}, and the page ${got.said ? `took it and said "${got.said}"` : `took it and went on to ${got.where}`}.`,
        fix: 'Check it on the server again. If it is meant to be taken now, list this kind under ui.ignore.', measured: {},
      } };
    }));
  };
  await within(o.until, (async () => {
    // A page that was shown because a form was sent empty holds that same form, and the
    // words that refused it.
    const all = await inBatches(o.states.filter((s) => s.path.every((a) => a.kind !== 'submit_empty')), o.atOnce, list);
    for (const f of all.flat()) {
      const key = [template(f.state.url), f.submit, ...f.fields.map((x) => `${x.name} ${x.label}`)].join('|');
      if (!known.has(key)) { known.add(key); forms.push(f); }
    }
    // Each form has several windows open at once.
    await inBatches(forms.map((f, n) => ({ f, n })), Math.max(1, Math.floor(o.atOnce / 3)), ({ f, n }) => tryForm(f, n));
  })());
  // The first of every form before the second of any.
  const out: Accepted[] = []; const lists = forms.map((f) => f.took.flatMap((x) => (x ? [x] : [])));
  for (let i = 0; i < FIELDS; i++) for (const l of lists) { const x = l[i]; if (x) out.push(x); }
  return out.slice(0, QUESTIONS);
}

/** answerRefused asks this build, which is the version before the change, whether it
 *  refused those answers. "not seen" is a refusal that was seen twice, with the right
 *  answer taken in between: a form that refuses everything says nothing of one value. */
export async function answerRefused(asks: readonly { readonly key: string; readonly ask: Taken }[], o: Look): Promise<Answer[]> {
  const one = async (key: string, { state, submit, field, value }: Taken, n: number): Promise<Answer> => {
    const none: Answer = { key, answer: 'no answer', why: 'it was not seen to refuse it or to take it' };
    const seed = `${o.seed}-before-${n}`;
    const first = await sendWrong(o, state, submit, `${seed}-wrong`, field, value);
    if (first.ended === 'taken') return { key, answer: 'seen', why: '' };
    if (first.ended !== 'refused') return none;
    if ((await sendOnce(o, state, submit, `${seed}-right`, field)).ended !== 'taken') return none;
    const again = await sendWrong(o, state, submit, `${seed}-again`, field, value);
    if (again.ended !== 'refused') return none;
    return { key, answer: 'not seen', why: `the version before this change refused it${first.said ? ` and said "${first.said}"` : ''}` };
  };
  return inBatches(asks.map((a, n) => ({ ...a, n })), o.atOnce, async ({ key, ask, n }) =>
    await within(o.until, one(key, ask, n)) ?? { key, answer: 'no answer', why: 'the time for it ran out' });
}
