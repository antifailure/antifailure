// Using a page, as the people who are not its author.
//
// The other checks look at a page or break what is behind it. These take a
// healthy page and do ordinary things to it that its author did not: enter the
// wrong code, press Enter, paste, have an apostrophe in a name, live west of
// Greenwich, come back by reloading, open it on a phone. Each compares the page
// with itself, so nothing here has to know what the page is for.

import type { Page as PWPage, Request, Response } from 'playwright';
import { destructive } from '../explore.ts';
import { click, drawn, find, help, judged, mayHaveArrived, patiently, pressJudged, ranOut, OPENS as SAYS_MENU, type Drawn } from './control.ts';
import { PageSilent } from './limit.ts';
import { fillForm, readState, ready, settle, turnedDown } from './conditions.ts';
import { goTo, look, place, take, template, wayTo, type FlowState } from './map.ts';
import { listControls, listed, type Watched } from './sweep.ts';
import { alike, undone } from './reload.ts';
import type { OpenOptions, Reading, UIKind, UIObservation } from './types.ts';
import { UI_KINDS } from './types.ts';
import { asksToConfirm, newLines, refusesOne, saysASettingIsMissing, saysItCannot, saysLoading, saysRefused, saysSuccess, saysWhatIsMissing, saysWhatItTakes, soundsRefused } from './words.ts';

export interface UseRun {
  readonly open: (o?: Partial<OpenOptions> & { readonly timezone?: string }) => Promise<Watched>;
  readonly state: FlowState;
  readonly seed: string;
}

interface Shown { readonly url: string; readonly title: string; readonly place: string }
/** AWAY is a page that was not reached again. A check that needed it has not been made. */
const AWAY = 'the way to it did not lead there again';
export const TEXT = 'input:not([type]), input[type=text], input[type=email], input[type=tel], input[type=search], input[type=url], input[type=password], input[type=number], textarea';

export async function use(o: UseRun): Promise<Reading> {
  const observations: UIObservation[] = []; const missing: string[] = [];
  const url = o.state.url;
  const add = (kind: UIKind, control: string | undefined, detail: string, fix: string, measured: UIObservation['measured'] = {}, confidence: 'high' | 'medium' = 'high', on = url) =>
    observations.push({ kind, severity: UI_KINDS[kind], url: on, ...(control ? { control } : {}), confidence, detail, fix, measured });
  const at = async <T>(act: (p: Watched) => Promise<T>, open: Parameters<UseRun['open']>[0] = {}, first?: (p: Watched) => Promise<unknown>): Promise<T | undefined> => {
    const p = await o.open(open); await first?.(p);
    // The forms are marked again on every page, so a check acts on the very form
    // whose button was cleared as safe and never on another one beside it.
    try { if (!await goTo(p.pw, o.state, o.seed)) throw new Error(AWAY); await formsOf(p.pw); return await act(p); } finally { await p.close(); }
  };
  const attempt = async (what: string, act: () => Promise<unknown>) => { try { await act(); } catch (e) { missing.push(`Could not check ${what} on ${o.state.place}: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`); } };
  /** every makes one try after another. One that failed does not end the others, and is said
   *  once when they are over. */
  const every = async (tries: (one: <T>(act: () => Promise<T>) => Promise<T | undefined>) => Promise<void>) => {
    const failed: unknown[] = [];
    await tries(async (act) => { try { return await act(); } catch (e) { failed.push(e); return undefined; } });
    if (failed.length > 0) throw failed[0];
  };

  const about = await at(async ({ pw }) => ({ forms: await formsOf(pw), controls: await listControls(pw), scrolls: await canScroll(pw) })).catch((e: unknown) => { if (e instanceof Error && e.message === AWAY) return undefined; throw e; });
  if (!about) return { observations, missing: [`${o.state.place} could not be reached again, so it was not used.`] };
  const forms = about.forms.filter((f) => !destructive(f.submit));

  const jobs: Promise<void>[] = [];
  for (const form of forms.slice(0, 3)) {
    const submit = async (pw: PWPage) => { await form.press(pw); await settle(pw, 4_000, 350); };
    // "Save" of a form that opens with what was saved wants something in it to be different.
    let changes = false;
    const wake = async (pw: PWPage) => (await ready(pw, { name: form.submit }, o.seed)).on;
    const fill = async (pw: PWPage) => { if (changes) await wake(pw); else await fillForm(pw, o.seed); };

    // What an ordinary, filled in form does. Everything after compares with it.
    // It is looked at a second time when the first look broke off, and never sent twice.
    // A press that did not get through is not called sent, and one that was under way when
    // the time ran out is not called unsent either.
    let sent = false; let pressed = false; let heldBack = false;
    const late = (forms: string[]) => forms.some((f) => f === form.mark || f === 'unknown');
    const once = (last = false) => at(async ({ pw }) => {
      const refused: { method: string; path: string; status: number }[] = [];
      // What the press itself sent, and not a question the page asked while it was filled in.
      const own = new Set<Request>(); let no = false;
      pw.on('request', (r) => { if (sent && r.method() !== 'GET') own.add(r); });
      pw.on('response', (r: Response) => { if (own.has(r.request()) && r.status() >= 400 && r.status() < 500) no = true; });
      pw.on('response', (r: Response) => { if (r.status() >= 400 && r.status() < 500 && /^(?:fetch|xhr)$/.test(r.request().resourceType())) refused.push({ method: r.request().method(), path: new URL(r.url()).pathname, status: r.status() }); });
      // A field may never take a value, so the second time the form is sent as it is.
      if (late(await fillForm(pw, o.seed))) {
        if (!last) throw new Error('a field could not be filled in in time');
        const without = `A field of the form with "${form.submit}" on ${o.state.place} could not be filled in in time, so the form was tried without it.`;
        if (!missing.includes(without)) missing.push(without);
      }
      await pw.keyboard.press('Tab'); await pw.waitForTimeout(150);
      let enabled = await form.enabled(pw);
      // Some forms take a moment to enable it, and a slow computer makes it longer.
      for (let n = 0; n < 8 && enabled === false; n++) { await pw.waitForTimeout(250); enabled = await form.enabled(pw); }
      // One that goes away meanwhile was there and disabled, and is looked at again below.
      if (enabled === false && form.fields > 0 && await wake(pw) && await form.enabled(pw) === true) changes = enabled = true;
      const before = await readState(pw);
      // A button that is not there to be looked at is not a disabled one.
      if (enabled === undefined) return undefined;
      if (!enabled) return { enabled, before, after: before, refused, no, marked: false, moved: false };
      const from = place(await look(pw));
      sent = true; await form.press(pw).catch((e: unknown) => { heldBack = !mayHaveArrived(e); throw e; }); pressed = true; await settle(pw, 4_000, 350);
      const after = await readState(pw);
      // A page already showing what is wrong says it again by leaving it there.
      const marked = await turnedDown(pw, '') || (after.text === before.text && o.state.path.length > 0 && saysRefused(before.text));
      return { enabled, before, after, refused, no, marked, moved: place(await look(pw)) !== from };
    });
    // A page may stand still after what was typed for longer than one look lasts, so there is
    // a third try. Not when it never answered at all, which takes a minute by then. And
    // never once the press has begun, because it may have arrived.
    const ordinary = await once().catch(() => (sent ? undefined : once(true)))
      .catch((e: unknown) => (sent || e instanceof PageSilent ? undefined : once(true))).catch(() => undefined);
    if (!ordinary) {
      const it = `the form with "${form.submit}" on ${o.state.place}`;
      const what = pressed ? `The${it.slice(3)} was sent, and what became of it was not seen`
        : sent && !heldBack ? `It is not known whether ${it} was sent, because the time ran out while its button was being pressed`
          : `The${it.slice(3)} could not be sent`;
      missing.push(`${what}, so it was not tried in other ways.`); continue;
    }
    const said = newLines(ordinary.before.text, ordinary.after.text);

    if (!ordinary.enabled) {
      const neverEnabled = async () => await at(async ({ pw }) => {
        const held = await form.holds(pw); const empty = (await readState(pw)).text;
        const slow = late(await fillForm(pw, o.seed));
        // Some forms ask the server about a name first, and enable it after the answer.
        // Twenty looks and not five seconds: on a busy computer one look can take
        // all of them, and the page had no turn to enable anything.
        for (let n = 0; n < 20; n++) {
          const is = await form.enabled(pw);
          if (is !== false) return is ? 'later' : 'gone';
          await pw.waitForTimeout(250);
        }
        const { text } = await readState(pw);
        const valid = await form.valid(pw);
        if (!valid && slow) throw new Error('a field could not be filled in in time');
        // "That is not the code in the letter", which came with what was typed under a field
        // for a code, says what is wrong with it.
        const { names, says } = await form.hints(pw);
        if (!valid || saysWhatIsMissing(text) || asksToConfirm(says) || refusesOne(newLines(empty, text), names) || saysItCannot(text, form.submit) || saysASettingIsMissing(text)) return 'waits';
        const woken = async () => { for (let n = 0; n < 6; n++) { if (await form.enabled(pw) !== false) return true; await pw.waitForTimeout(250); } return false; };
        // A form that opens with what was saved has nothing to send until some of
        // it is different.
        for (const i of held) if (await form.alter(pw, i).then(() => true, (e: unknown) => { if (ranOut(e)) throw e; return false; })) { await pw.waitForTimeout(300); if (await form.enabled(pw) !== false) return 'waits'; }
        // A rule for what is typed is the reason when something that keeps it wakes the button.
        if (saysWhatItTakes(`${text}\n${says}`) && await form.plain(pw) && await woken()) return 'waits';
        const left = await unanswered(pw, form, woken);
        return left === undefined ? 'never' : { left };
      });
      let found: 'never' | 'waits' | 'later' | 'gone' | { readonly left: string } | undefined;
      if (form.fields > 0) await attempt(`whether "${form.submit}" is ever enabled`, async () => {
        found = await neverEnabled().catch(neverEnabled);
      });
      if (found === 'later') missing.push(`"${form.submit}" on ${o.state.place} was enabled only after a while, so the form was not sent.`);
      if (found === 'gone') missing.push(`"${form.submit}" on ${o.state.place} went away while the form was open, so the form was not sent.`);
      if (typeof found === 'object') missing.push(`"${form.submit}" on ${o.state.place} stayed disabled, and the form asks for something that is not filled in here (${found.left}), so the form was not sent.`);
      if (found === 'never') {
        add('never_enabled', form.submit, `Every field in the form is filled in and valid, and "${form.submit}" is still disabled, with nothing saying what is missing.`, 'Enable it when the form can be sent, and say what is missing until then.', { fields: form.fields }, 'medium');
      }
      continue;
    }
    const turned = ordinary.refused[0];
    if (turned && !ordinary.moved && said === '' && !ordinary.marked) {
      add('silent_failure', form.submit, `The server refused ${turned.method} ${turned.path} with ${turned.status}, and pressing "${form.submit}" showed nothing at all. The person cannot tell that it did not work.`, 'Say that it was refused and what to do about it.', { request: `${turned.method} ${turned.path}`, status: turned.status });
    }
    if (!ordinary.moved && (saysRefused(said) || (ordinary.no && soundsRefused(said)))) {
      const { again = [], long = [] } = ordinary.before;
      const typed = Object.entries(ordinary.before.fields).filter(([k, v]) => v !== '' && !again.includes(k)); const lost = typed.filter(([k]) => ordinary.after.fields[k] === '').map(([k]) => k);
      // The one answer that was wrong may be taken away. The right ones beside it may
      // not, and neither may a text somebody wrote.
      if (lost.length > 1 || (lost.length > 0 && ((form.fields > 1 && lost.length === typed.length) || lost.some((k) => long.includes(k))))) add('lost_input', form.submit, `The page asked for one thing to be corrected and emptied ${lost.map((l) => `"${l}"`).join(', ')}, so everything has to be typed again.`, 'Keep what was entered and mark the field that needs changing.', { fields: lost.length });
    }

    // One answer is made wrong at a time until the page refuses, with every
    // optional box ticked, and then the rest of the form should still be there.
    if (form.fields > 1 && !form.code) jobs.push(attempt('one wrong answer among right ones', () => every(async (one) => {
      const many = Math.min(await at(async ({ pw }) => form.scope(pw).locator(TEXT).filter({ visible: true }).count()) ?? 0, 4);
      for (let i = 0; i < many; i++) for (const wrong of ['!', 'taken@example']) {
        const r = await one(() => at(async ({ pw }) => {
          await fill(pw);
          for (const box of await form.scope(pw).locator('input[type=checkbox]').filter({ visible: true }).all()) await patiently(box, (timeout) => box.check({ timeout }), 1_500).catch((e: unknown) => { if (ranOut(e)) throw e; });
          const field = form.scope(pw).locator(TEXT).filter({ visible: true }).nth(i);
          if (/^(?:number|password)$/.test(await field.getAttribute('type') ?? '')) return undefined;
          await patiently(field, (timeout) => field.fill(wrong, { timeout }), 2_000, { by: 'keyboard' });
          if (!await field.evaluate((e: HTMLInputElement) => e.validity.valid || !!e.form?.noValidate)) return undefined;
          const mine = await field.evaluate((e: HTMLInputElement) => (e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? e.placeholder ?? e.name ?? '').trim());
          const before = await readState(pw); await submit(pw); const after = await readState(pw);
          if (!await turnedDown(pw, newLines(before.text, after.text))) return undefined;
          return { mine, kept: Object.keys(after.fields).length, lost: Object.entries(before.fields).filter(([k, v]) => k !== mine && v !== '' && after.fields[k] === '' && !/password/i.test(k) && !before.again?.includes(k)).map(([k]) => k) };
        }));
        if (!r || r.kept === 0) continue;
        if (r.lost.length > 0) add('lost_input', form.submit, `One wrong answer in "${r.mine.slice(0, 40)}" brings the form back without ${r.lost.map((l) => `"${l.slice(0, 60)}"`).join(', ')}, and nothing points that out. The person corrects one thing and sends the others as they never chose them.`, 'Send the form back exactly as it was, with every box and choice, and mark the field that needs changing.', { fields: r.lost.length });
        return;
      }
    })));

    jobs.push(attempt('pressing Enter', async () => {
      if (form.code || form.fields === 0 || (said === '' && !ordinary.moved)) return;
      const nothing = await at(async ({ pw }) => {
        await fill(pw);
        const box = form.scope(pw).locator(TEXT).filter({ visible: true }).last();
        if (await box.count() === 0 || await box.evaluate((e) => e.tagName === 'TEXTAREA')) return false;
        const before = await pw.evaluate(() => document.body.innerText); const was = pw.url();
        let sent = false; pw.on('request', () => { sent = true; });
        await box.press('Enter'); await settle(pw, 3_000, 400);
        return !sent && pw.url() === was && await pw.evaluate(() => document.body.innerText) === before;
      });
      if (nothing) add('enter_does_nothing', form.submit, `Pressing Enter in the last field does nothing. Only pressing "${form.submit}" sends it.`, 'Use a form element with a submit button, and the browser does this by itself.');
    }));

    jobs.push(attempt('pasting', async () => {
      const blocked = await at(async ({ pw }) => {
        const boxes = form.scope(pw).locator(TEXT).filter({ visible: true });
        for (let i = 0, n = Math.min(await boxes.count(), 6); i < n; i++) {
          const b = boxes.nth(i);
          const stopped = await b.evaluate((e: HTMLInputElement) => {
            if (e.disabled || e.readOnly) return undefined;
            const data = new DataTransfer(); data.setData('text/plain', 'x');
            const ev = new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true });
            const was = e.value; const went = e.dispatchEvent(ev);
            // Cancelling is fine for a field that puts the text in by itself.
            return !went && e.value === was ? (e.labels?.[0]?.textContent ?? e.name).trim() || 'a field' : undefined;
          });
          if (stopped) return stopped;
        }
        return undefined;
      });
      const cut = !blocked && form.length > 0 && form.code ? await at(async ({ pw }) => {
        const box = form.scope(pw).locator(form.code!).first(); await patiently(box, (timeout) => box.focus({ timeout }), 2_000, { by: 'keyboard' });
        // The way messages print them, in two groups.
        const digits = '48291375'.slice(0, form.length); const half = Math.ceil(digits.length / 2);
        await pw.keyboard.insertText(`${digits.slice(0, half)} ${digits.slice(half)}`);
        const held = (await patiently(box, (timeout) => box.inputValue({ timeout }), 2_000, { by: 'keyboard' })).replace(/\D/g, '');
        return held !== '' && held !== digits ? { digits, held } : undefined;
      }) : undefined;
      if (cut) add('paste_blocked', form.submit, `A code pasted the way messages print it, in two groups with a space, loses its end: ${cut.digits.length} digits go in and ${cut.held.length} are kept, so the right code is refused.`, 'Take the spaces out before cutting it to length, or leave room for them.', { kept: cut.held.length });
      if (blocked) add('paste_blocked', blocked, `"${blocked}" refuses to be pasted into, which stops password managers and anyone copying a long value.`, 'Allow pasting.');
    }));

    if (form.code) {
      jobs.push(attempt('the code', async () => {
        // The proof is the page's own: a value is the answer when it is let in
        // and another is not. Nothing is called a code for looking like one.
        // A try that did not come to an end says neither, and is made once more. Taking
        // it for a refusal lets a step that checks nothing pass on a slow machine.
        const tryCode = async (code: string): Promise<boolean> => {
          const said = await oneTry(code).catch(() => undefined) ?? await oneTry(code).catch(() => undefined);
          if (said === undefined) throw new Error('a code was typed in, and what became of it was not seen in time');
          return said;
        };
        const oneTry = async (code: string) => at(async ({ pw }) => {
          const from = place(await look(pw)); const names = (await form.scope(pw).locator(form.code!).evaluateAll(NAMES)).join(' ');
          await form.scope(pw).locator(form.code!).first().fill(code, { timeout: 2_000 });
          const before = await pw.evaluate(() => document.body.innerText);
          const sent = new Set<Request>();
          pw.on('request', (r) => { if (r.method() !== 'GET') sent.add(r); });
          const over = (r: Request) => { sent.delete(r); }; pw.on('requestfinished', over); pw.on('requestfailed', over);
          const answers: number[] = []; pw.on('response', (r) => { if (r.request().method() !== 'GET') answers.push(r.status()); });
          if (await form.enabled(pw)) await submit(pw);
          if (sent.size > 0) {
            for (const until = Date.now() + 15_000; sent.size > 0 && Date.now() < until;) await pw.waitForTimeout(250);
            if (sent.size > 0) return undefined;
            await settle(pw, 4_000, 350);
          }
          const text = newLines(before, await pw.evaluate(() => document.body.innerText));
          const now = await look(pw);
          // Asked of the page as it is now: one that draws its form again after a
          // refusal has not let anybody in.
          const asking = (await formsOf(pw)).some((f) => f.code);
          // A server that took it has let somebody in, whatever the page says of codes.
          const took = answers.some((s) => s < 400);
          if (place(now) === from && !took && (refusesOne(text, `code ${names}`) || (answers.length > 0 && soundsRefused(text)))) return false;
          return !await turnedDown(pw, text) && (place(now) !== from || !asking || saysSuccess(text));
        });
        const wrong = await Promise.all(['000000', '731905'].map((c) => tryCode(c.slice(0, form.length))));
        if (wrong.every(Boolean)) { add('code_not_checked', form.submit, 'Any code is accepted. Two that nobody was sent both let the person through, so this step protects nothing.', 'Check the code on the server, and refuse what does not match.'); return; }
        if (wrong.some(Boolean)) return;
        const offered = await at(async ({ pw }) => {
          const heard: string[] = [];
          pw.on('response', (r) => { if (new URL(r.url()).origin === new URL(url).origin && /json|text\/plain/.test(r.headers()['content-type'] ?? '')) void r.text().then((t) => heard.push(t.slice(0, 20_000)), () => undefined); });
          pw.on('console', (m) => heard.push(m.text()));
          await pw.reload({ waitUntil: 'load' }); await settle(pw); if (o.state.path.length > 0) await goTo(pw, o.state, o.seed);
          const shown = await pw.evaluate(() => [document.body.innerText, ...[...document.querySelectorAll('input')].map((i) => `${i.placeholder} ${i.value} ${i.title}`), ...[...document.querySelectorAll('[data-code], [data-otp], [hidden]')].map((e) => e.outerHTML.slice(0, 500)), location.pathname + location.search].join('\n'));
          const codes = (t: string) => [...t.matchAll(/(?<![\d.])\d(?:[ -]?\d){3,7}(?![\d.])/g)].map((m) => m[0].replace(/\D/g, '')).filter((c) => c.length === form.length || !form.fixed);
          return { shown: codes(shown), heard: codes(heard.join('\n')) };
        });
        for (const [from, list] of [['on the page itself', offered?.shown ?? []], ['in what the server sends the page', offered?.heard ?? []]] as const) {
          for (const code of [...new Set(list)].slice(0, 5)) {
            if (!await tryCode(code)) continue;
            add('code_disclosed', form.submit, `The code this step asks for is ${from}. It was typed in from there and accepted, and a wrong one was refused, so anybody who gets this far gets in.`, 'Send the code somewhere only the right person can read, and never to the page that asks for it.', { found: from });
            return;
          }
        }
      }));
      continue;
    }

    if (!saysRefused(said) && (said !== '' || ordinary.moved) && !turned) {
      jobs.push(attempt('real names and addresses', () => every(async (one) => {
        const PEOPLE: readonly { is: RegExp; not?: RegExp; values: readonly string[] }[] = [
          { is: /e-?mail/i, values: ['first.last+tag@mail.example.test'] },
          { is: /name|city|town|street|company/i, not: /user ?name|workspace|domain|file|nick|handle|slug|e-?mail|@/i, values: ["Anne-Marie O'Neill", 'Jos\u00e9 N\u00fa\u00f1ez', '\u674e\u5c0f\u9f99'] },
        ];
        for (const { is, not, values } of PEOPLE) for (const value of values) {
          const no = await one(() => at(async ({ pw }) => {
            await fill(pw);
            const boxes = form.scope(pw).locator(TEXT).filter({ visible: true });
            for (let i = 0, n = await boxes.count(); i < n; i++) {
              const name = await boxes.nth(i).evaluate((e: HTMLInputElement) => `${e.labels?.[0]?.textContent ?? ''} ${e.name} ${e.type} ${e.inputMode} ${e.placeholder}`);
              if (!is.test(name) || not?.test(name)) continue;
              await patiently(boxes.nth(i), (timeout) => boxes.nth(i).fill(value, { timeout }), 2_000, { by: 'keyboard' }); const before = await pw.evaluate(() => document.body.innerText);
              await submit(pw);
              const got = newLines(before, await pw.evaluate(() => document.body.innerText));
              // A field that is gone was let in. One that did not answer has said nothing.
              const valid = async () => await boxes.nth(i).count() === 0 || boxes.nth(i).evaluate((e: HTMLInputElement) => e.validity.valid, undefined, { timeout: 10_000 });
              return await turnedDown(pw, got) || !await valid().catch(valid) ? got || 'the browser refused it' : undefined;
            }
            return undefined;
          }));
          if (no) { add('rejects_real_people', form.submit, `"${value}" is refused with "${no.split('\n')[0]!.slice(0, 80)}", and a plainer value is accepted. There are people it belongs to.`, 'Accept any letters, marks, spaces, apostrophes and hyphens in a name, and leave an address to be proved by a message.', { value }); return; }
        }
      })));

      jobs.push(attempt('dates in other places', async () => {
        if (!form.date) return;
        const seen = await Promise.all(['America/Los_Angeles', 'Pacific/Auckland'].map(async (timezone) => at(async ({ pw }) => {
          await fill(pw); const day = form.scope(pw).locator('input[type=date]').first(); const entered = await patiently(day, (timeout) => day.inputValue({ timeout }), 2_000, { by: 'keyboard' });
          const before = await pw.evaluate(() => document.body.innerText); await submit(pw);
          return { timezone, entered, text: newLines(before, await pw.evaluate(() => document.body.innerText)) };
        }, { timezone })));
        for (const got of seen) {
          if (!got) continue;
          const [y, m, d] = got.entered.split('-').map(Number) as [number, number, number];
          const months = ['Jan(?:uary)?', 'Feb(?:ruary)?', 'Mar(?:ch)?', 'Apr(?:il)?', 'May', 'June?', 'July?', 'Aug(?:ust)?', 'Sep(?:t(?:ember)?)?', 'Oct(?:ober)?', 'Nov(?:ember)?', 'Dec(?:ember)?'][m - 1]!;
          const yy = `(?:20)?${String(y).slice(2)}`; const mm = `0?${m}`;
          const day = (n: number) => new RegExp(`\\b(?:${months}\\.? 0?${n}\\b|0?${n}(?:th)? ${months}\\b|${mm}/0?${n}/${yy}\\b|0?${n}[/.]${mm}[/.]${yy}\\b|${y}-${String(m).padStart(2, '0')}-${n}\\b)`, 'i');
          if (day(d).test(got.text) || !(day(d - 1).test(got.text) || day(d + 1).test(got.text))) continue;
          add('date_shifts', form.submit, `${got.entered} was entered and the page answers "${got.text.split('\n').find((l) => day(d - 1).test(l) || day(d + 1).test(l))!.slice(0, 80)}" for somebody in ${got.timezone.split('/')[1]!.replace('_', ' ')}.`, 'Keep a day as a day. Turning it into a moment in one time zone and back in another moves it.', { timezone: got.timezone }); return;
        }
      }));
    }

    jobs.push(attempt('a second try', async () => {
      const both = await at(async ({ pw }) => {
        // One that waits for its form cannot be sent before that, so there is no first try.
        if (changes) return undefined;
        const start = await pw.evaluate(() => document.body.innerText);
        await submit(pw); const refused = newLines(start, await pw.evaluate(() => document.body.innerText));
        if (!saysRefused(refused)) return undefined;
        await fill(pw); await submit(pw);
        const now = newLines(start, await pw.evaluate(() => document.body.innerText));
        const [still, done] = [now.split('\n').find((l) => refused.includes(l) && saysRefused(l)), now.split('\n').find((l) => saysSuccess(l))];
        return still && done ? { still, done } : undefined;
      });
      if (both) add('mixed_messages', form.submit, `After a mistake was corrected the page says "${both.done.slice(0, 60)}" and still says "${both.still.slice(0, 60)}".`, 'Clear the old message when the form is sent again.');
    }));
  }

  // Everything that can be pressed, for what it says and how long it says it.
  for (const c of about.controls.filter((c) => c.role === 'button' && !c.form && !destructive(c.name)).slice(0, 8)) {
    jobs.push(attempt(`"${c.name}"`, async () => {
      const press = () => at(async ({ pw }) => {
        const before = await pw.evaluate(() => document.body.innerText); const was = pw.url(); const wasOpen = (await look(pw)).open;
        await pw.evaluate((start) => {
          const w = window as unknown as { __afSaid: { text: string; at: number; gone?: number }[] }; w.__afSaid = [];
          const had = new Set(start.split('\n').map((l) => l.trim()));
          // Text that only a screen reader gets is in the text of the page too, and
          // it was never on the screen. One that is also there to be seen was.
          const hides = (e: Element | null): boolean => {
            for (let n = e; n; n = n.parentElement) {
              const c = getComputedStyle(n); const r = n.getBoundingClientRect();
              if (c.overflow !== 'visible' && r.width <= 1 && r.height <= 1) return true;
              // A cut that leaves a part of the box may leave the text, so only one that leaves nothing counts.
              const rect = c.position === 'absolute' || c.position === 'fixed' ? /^rect\((.*)\)$/.exec(c.clip)?.[1]?.split(/[ ,]+/).map(parseFloat) : undefined;
              if (rect && (rect[1]! - rect[3]! <= 1 || rect[2]! - rect[0]! <= 1)) return true;
              const clip = /^inset\(([^()]*?)(?: round .*)?\)(?: ([a-z]+)-box)?$/.exec(c.clipPath);
              if (!clip) continue;
              // The offsets count from the named box, which is the border box without a name.
              const px = (kind: 'margin' | 'padding' | 'border', side: 'Top' | 'Right' | 'Bottom' | 'Left') => parseFloat(kind === 'border' ? c[`border${side}Width`] : c[`${kind}${side}`]) || 0;
              const grows = (one: 'Top' | 'Left', other: 'Bottom' | 'Right') => {
                const both = (kind: 'margin' | 'padding' | 'border') => px(kind, one) + px(kind, other);
                return clip[2] === 'margin' ? both('margin') : clip[2] === 'padding' ? -both('border') : clip[2] === 'content' || clip[2] === 'fill' ? -both('border') - both('padding') : 0;
              };
              const height = r.height + grows('Top', 'Bottom'); const width = r.width + grows('Left', 'Right');
              const cut = clip[1]!.split(' ');
              const off = (at: string, size: number) => at.endsWith('%') ? parseFloat(at) * size / 100 : parseFloat(at);
              const [top, right = top!, bottom = top!, left = right] = cut as [string, ...string[]];
              if (height - off(top, height) - off(bottom, height) <= 1 || width - off(left, width) - off(right, width) <= 1) return true;
            }
            return false;
          };
          const onlyHeard = (line: string) => {
            // Parts of one line are read together, and two blocks or two lines never are.
            const BORDER = '\u0000'; const range = document.createRange();
            const isBlock = (e: Element) => !/^(?:inline|contents|none|ruby)/.test(getComputedStyle(e).display);
            const blockOf = (e: Element | null) => { let n = e; while (n && !isBlock(n)) n = n.parentElement; return n; };
            const has = (shown: (e: Element | null) => boolean) => {
              let text = ''; let last: Element | null = null; const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT);
              while (walk.nextNode()) {
                const n = walk.currentNode;
                if (n instanceof Element) { if ((n.tagName === 'BR' || isBlock(n)) && shown(n)) text += BORDER; continue; }
                range.selectNodeContents(n); if (range.getClientRects().length === 0 || !shown(n.parentElement)) continue;
                const block = blockOf(n.parentElement); if (block !== last) text += BORDER; last = block;
                const t = n.nodeValue ?? ''; text += n.parentElement && /^(?:pre|break)/.test(getComputedStyle(n.parentElement).whiteSpace) ? t.replaceAll('\n', BORDER) : t;
              }
              return text.replace(/\s+/g, ' ').includes(line);
            };
            return has(() => true) && !has((e) => !hides(e));
          };
          new MutationObserver(() => {
            const lines = document.body.innerText.split('\n').map((l) => l.trim()).filter((l) => l && !had.has(l));
            for (const l of lines) if (!w.__afSaid.some((s) => s.text === l && s.gone === undefined) && !onlyHeard(l)) w.__afSaid.push({ text: l, at: performance.now() });
            for (const s of w.__afSaid) if (s.gone === undefined && !lines.includes(s.text)) s.gone = performance.now();
          }).observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true });
        }, before);
        await click(await find(pw, { name: c.name, role: c.as }), 3_000);
        await pw.waitForTimeout(2_600); await settle(pw, 5_000, 250);
        const brief = pw.url() !== was ? [] : (await pw.evaluate(() => (window as unknown as { __afSaid?: { text: string; at: number; gone?: number }[] }).__afSaid ?? []).catch(() => []))
          // One that is there again at the end can be read, as when a list says it is
          // empty, loads, and says so once more.
          .filter((s, _, all) => s.gone !== undefined && !all.some((o) => o.text === s.text && o.gone === undefined) && s.text.split(/\s+/).length >= 4 && !saysLoading(s.text)).map((s) => ({ text: s.text, ms: Math.round(s.gone! - s.at) }));
        // A page that could be scrolled, a dialog opened and closed, and a page
        // that cannot.
        const opened = await look(pw);
        return { brief, opens: opened.open !== '' && opened.open !== wasOpen, wasOpen };
      });
      const r = await press();
      // Every way out of it, because each is its own piece of code.
      const stuck: string[] = [];
      // One that could not be tried is said, and takes nothing from the others.
      if (about.scrolls && r?.opens) for (const way of ['its own button', 'Escape', 'a press beside it'] as const) await attempt(`whether the page can be scrolled after what "${c.name}" opens is closed with ${way}`, async () => {
        const held = await at(async ({ pw }) => {
          await click(await find(pw, { name: c.name, role: c.as }), 3_000); await settle(pw, 2_000, 250);
          // Turns of the page and not a time, because a busy one opens late.
          const open = async (is: (now: string) => boolean, turns: number) => { for (let n = 0; ; n++) { if (is((await look(pw)).open)) return true; if (n >= turns) return false; await pw.waitForTimeout(250); } };
          if (!await open((now) => now !== '' && now !== r.wasOpen, 20)) throw new Error('it did not open again');
          if (way === 'Escape') await pw.keyboard.press('Escape');
          else if (way === 'a press beside it') await pw.mouse.click(4, 4);
          else { const close = pw.getByRole('button', { name: /^(?:close|cancel|done|dismiss|not now|\u00d7|x)$/i }).filter({ visible: true }).first(); if (await close.count() === 0) return false; await click(close, 2_000); }
          await settle(pw, 2_000, 250);
          return await open((now) => now === r.wasOpen, 6) && pw.url() === url && !await canScroll(pw);
        });
        if (held) stuck.push(way);
      });
      // About a fifth of a second a word, and nobody reads anything in under one.
      // Gone within a few frames is a page drawing itself again, and nobody was
      // being told anything.
      const tooShort = (b: { readonly text: string; readonly ms: number }) => b.ms >= 100 && b.ms < Math.max(1_000, b.text.split(/\s+/).length * 200);
      // A busy computer keeps a few frames on the screen for longer, and nothing for less.
      // So it is pressed again, and for each text the shortest time counts. One that does
      // not come again keeps the time it had, and one that was a few frames is no message.
      let brief = r?.brief.filter(tooShort) ?? [];
      for (let n = 0; brief.length > 0 && n < 2; n++) {
        const again = (await press().catch(() => undefined))?.brief ?? [];
        brief = brief.flatMap((b) => {
          const same = again.filter((a) => a.text === b.text); const read = same.filter((a) => a.ms >= 100);
          return same.length === 0 ? [b] : read.length === 0 ? [] : [{ text: b.text, ms: Math.min(b.ms, ...read.map((a) => a.ms)) }];
        });
      }
      const quick = brief[0];
      if (quick) add('message_too_brief', c.name, `"${quick.text.slice(0, 80)}" was on the screen for ${quick.ms}ms, which is not long enough to read.`, 'Leave it until it is dismissed, or for long enough to read twice.', { shownMs: quick.ms });
      if (stuck.length > 0) add('scroll_stuck', c.name, `After what "${c.name}" opens is closed with ${stuck.join(' or ')}, the page can no longer be scrolled.`, 'Undo the scroll lock when it closes, whichever way it closes.');
    }));
  }

  // An address is a promise: what it shows now is what it shows when it is sent
  // to somebody or opened again.
  if (o.state.path.length > 0 && !o.state.path.some((a) => a.kind.startsWith('submit'))) jobs.push(attempt('reloading', async () => {
    // Walked one step at a time, because the page to report is the one the
    // control is on and not the address it leads to.
    const p = await o.open();
    let r: { from: string; before: Shown; after: Shown; status: number; drawn: boolean; lost: ReturnType<typeof undone> };
    try {
      const read = async (): Promise<Shown> => { const seen = await look(p.pw); return { url: seen.url, title: seen.title, place: place(seen) }; };
      await wayTo(p.pw, o.state, o.seed, 3_000, 1);
      const from = p.pw.url(); const words = () => p.pw.evaluate(() => document.body?.innerText ?? '').catch(() => ''); const first = await words(); const was = (await read()).title; await p.pw.evaluate(() => { (window as unknown as { __afSame: boolean }).__afSame = true; });
      await take(p.pw, o.state.path.at(-1)!, o.seed);
      const drawn = await p.pw.evaluate(() => (window as unknown as { __afSame?: boolean }).__afSame === true);
      let before = await read();
      if (before.place !== o.state.place) return;
      // Some applications write the title a moment after the page.
      for (const until = Date.now() + 1_500; before.title === was && Date.now() < until;) { await p.pw.waitForTimeout(150); before = await read(); }
      const step = await words();
      const status = (await p.pw.reload({ waitUntil: 'load' }))?.status() ?? 0; await settle(p.pw);
      // Given time, because a page may be drawn from an answer that comes late.
      let lost = undone(first, step, await words());
      // One that says it is loading is waited for longer. The page of before being back
      // is an answer, whatever else on it is loading.
      const loading = async () => { const now = await readState(p.pw); return now.busy || saysLoading(now.text); };
      const until = Date.now() + 5_000;
      while (lost && status < 400) {
        const over = Date.now() >= until && (lost.sure || Date.now() >= until + 25_000 || !await loading());
        if (!over) await p.pw.waitForTimeout(250);
        lost = undone(first, step, await words());
        if (over) break;
      }
      r = { from, before, after: await read(), status, drawn, lost };
      if (lost && !lost.sure && status < 400 && !alike(before.title, r.after.title) && await loading()) throw new Error('it was still loading 30 seconds after it was opened again');
    } finally { await p.close(); }
    const [here, from] = [new URL(r.before.url), new URL(r.from)]; const name = o.state.path.at(-1)!.name;
    if (r.status >= 400 && !r.drawn) add('dead_link', name, `"${name}" leads to ${here.pathname}, which answers ${r.status}.`, 'Point it at a page that exists, or take it away.', { status: r.status }, 'high', r.from);
    else if (r.status >= 400) add('lost_on_reload', name, `"${name}" leads to ${here.pathname}, and opening that address again answers ${r.status}. A bookmark, a shared link and a refresh all break.`, 'Serve the application for every address it puts in the bar.', { status: r.status }, 'high', r.from);
    // Only an address the page chose to change can be held to what it shows. A
    // dialog that leaves the address alone may close on a reload.
    else if (here.pathname + here.search !== from.pathname + from.search && r.lost && (r.lost.sure || !alike(r.before.title, r.after.title))) {
      // Either what was there before the step is back, or the page is another one by
      // its name as well. New words alone are what a page of news says each time.
      const [had, has] = !alike(r.before.title, r.after.title) ? [r.before.title, r.after.title] : [r.lost.gone, r.lost.back];
      add('lost_on_reload', name, `"${name}" changes the address to ${here.pathname}${here.search ? ' with a query' : ''}${had ? ` and shows "${had.slice(0, 80)}"` : ''}. Opening that address again ${has ? `shows "${has.slice(0, 80)}"` : 'does not'}.`, 'Read the address when the page starts, and show what it names.', {}, 'high', r.from);
    }
  }));
  await Promise.all(jobs);
  return { observations, missing };
}

/** OPENS is what may open something. A button that sends a form is not one. */
const OPENS = 'summary, [aria-expanded=false], [aria-haspopup], button:not(form button), form button[type=button]';
/** OPENERS is how many of them are pressed on one page. */
const OPENERS = 12;
/** LOOKING is how long the look behind the buttons of one page may take in all, for pressing
 *  and waiting, and OPENS_LATE how long a menu is waited for. A finding is compared a second
 *  time within a minute, and one that is cut off there could not be taken back. */
const LOOKING = 25_000; const OPENS_LATE = 5_000;
let looking = LOOKING; let opensLate = OPENS_LATE;
/** setLooking is for tests, which cannot wait that long. */
export function setLooking(ms?: number, late?: number): void { looking = ms ?? LOOKING; opensLate = late ?? OPENS_LATE; }
/** onPhones compares what can be reached from a page on a laptop with a phone,
 *  where everything that opens has been opened. What seems to be missing is looked for a
 *  second time, on both, and a menu that opens late is waited for then. Only what is
 *  missing both times is reported, and nothing when something was left unopened, because
 *  it may be in there.
 *
 *  A link may be drawn as a button on one of the two. A person knows it by its words, so a
 *  button is found again by any control with its name, and a link by its address or by a
 *  button with its name. Two links with one name are still two.
 *
 *  Nobody knows what a button does before it is pressed, so few are. One without a name is
 *  pressed only when it says that it opens something, when it is the only one of its kind,
 *  and when nothing on it says that it destroys or ends anything. That is read off the very
 *  element that is pressed. One with a name that does not say that it opens is pressed only
 *  when something is missing without it, and once.
 *
 *  When the time for the look is up before everything was found, that is no finding. */
export async function onPhones(o: UseRun & { readonly phone: OpenOptions['viewport'] }): Promise<Reading> {
  interface Reached { /** all is where the links lead, and the names of the rest. */ readonly all: ReadonlySet<string>; /** called is the name of each link, by where it leads. */ readonly called: ReadonlyMap<string, string>; readonly unopened: string; /** left is whether a button without a name was left alone that the laptop has too. */ readonly left: boolean; /** unwaited are the buttons that were pressed and not waited for to the end. */ readonly unwaited: readonly string[]; /** shared are those that another one was pressed after, before they had shown anything. */ readonly shared: readonly string[]; /** cut are the buttons that were not opened, or not waited for to the end, when the time was up. */ readonly cut: readonly string[]; readonly looks: readonly Drawn[] }
  let spent = 0;
  const reach = async (wait: number, last: boolean, laptop?: Reached): Promise<Reached | undefined> => {
    const phone = laptop !== undefined;
    const p = await o.open(phone ? { viewport: o.phone } : {});
    try {
      const { pw } = p; const all = new Set<string>(); const called = new Map<string, string>(); let unopened = ''; let left = false;
      // The buttons that did nothing yet and do not say that they open anything, by when
      // they were pressed. They share one wait at the end. Each its own would take a
      // minute on a page with a dozen, and the second try would be cut off.
      const slow = new Map<string, number>(); const unwaited: string[] = []; const shared = new Set<string>();
      const there = async () => {
        // On a new page nothing comes any more of what was pressed on the old one.
        for (const [name, at] of slow) if (Date.now() - at < wait) unwaited.push(name);
        slow.clear();
        if (!await goTo(pw, o.state, o.seed)) return false; await settle(pw, 5_000, 350); return true;
      };
      const keep = async () => {
        const now: string[] = [];
        for (const a of (await look(pw)).actions) {
          const name = `"${a.name.replace(/\d+/g, '#')}"`;
          if (a.kind === 'follow') { now.push(a.to); called.set(a.to, name); } else if (a.kind !== 'submit_empty') now.push(name);
        }
        for (const x of now) all.add(x);
        return now.join('\n');
      };
      if (!await there()) return undefined;
      let shown = await keep();
      if (!laptop) return { all, called, unopened, left, unwaited, shared: [], cut: [], looks: await drawn(pw.locator(`${OPENS}, button, [role=button], a`).filter({ visible: true })) };
      const openers = pw.locator(OPENS).filter({ visible: true });
      const looks = await drawn(openers); const n = looks.length;
      // The same buttons in the same places, but for numbers, which count by themselves.
      const which = (some: readonly Drawn[]) => some.map((x) => x.kind.replace(/\d+/g, '#')).join('\n');
      const others = async () => which(await drawn(openers)) !== which(looks);
      if (n > OPENERS) unopened = `only ${OPENERS} of the ${n} buttons that may open something on the phone were pressed`;
      // at is the button that is not done with yet, and skipped are those before it that were
      // not opened, where nothing stands for one without a name.
      let at = 0; let over = false; const skipped: string[] = [];
      const behind = async () => {
        for (let i = 0; i < Math.min(n, OPENERS) && !over; i++) {
          at = i;
          // Every way a control can be named is read, and one that has no name, or
          // whose name says it destroys something, is left alone. What is pressed is
          // the element that was judged, and not what stands in its place by then.
          const j = await judged(pw, openers.nth(i)).catch(() => undefined);
          if (j?.harms) continue;
          if (j?.names.length === 0) {
            const it = j.drawn;
            if (it.harms || !it.menu || looks.filter((x) => x.kind === it.kind).length !== 1 || (it.picture !== '' && laptop.looks.some((x) => x.picture === it.picture && x.kind !== it.kind))) {
              // Many pages have such a button at every width, for the colours or the account. If
              // it left the comparison open, no missing menu would be reported on them, so the
              // report names it instead.
              if (laptop.looks.some((x) => x.kind === it.kind)) left = true;
              else unopened ||= 'a button that is only on the phone has no name and was not pressed, because nobody can tell what it does';
              skipped.push('');
              continue;
            }
          } else if (j && !last && (j.drawn.harms || !(j.opens || j.names.some((name) => SAYS_MENU.test(name))))) { skipped.push(j.names[0]!); continue; }
          // The page is about to be closed, and nobody would hear what the press did.
          if (over) return;
          const was = pw.url(); let quiet = false;
          if (!j || !await pressJudged(pw, j, 1_500).catch(() => false)) { unopened ||= `${j?.names[0] ? `"${j.names[0].slice(0, 60)}"` : 'a button without a name'} could not be pressed on the phone`; skipped.push(j?.names[0] ?? looks[i]!.name); /* A menu that came late may lie on it. */ await keep(); }
          else {
            for (const name of slow.keys()) shared.add(name);
            await settle(pw, 5_000, 250);
            let now = await keep();
            // Not once the answer can only be that the comparison is unfinished.
            const says = j.opens || j.drawn.menu || j.names.some((name) => SAYS_MENU.test(name));
            for (const end = Date.now() + (unopened || !says ? 0 : wait); now === shown && pw.url() === was && Date.now() < end; now = await keep()) await pw.waitForTimeout(250);
            quiet = now === shown && !says && pw.url() === was;
            if (quiet) slow.set(j.names[0]!.slice(0, 60), Date.now());
            if (now !== shown && wait > 0) { await settle(pw, 5_000, 400); await keep(); }
          }
          at = i + 1;
          // Back to how the page was, or the next one in the list is another one. A menu that is
          // still to come may be given up on Escape, so there is none after a button that did nothing yet.
          if (pw.url() === was && !quiet) { await pw.keyboard.press('Escape').catch(() => undefined); await settle(pw, 2_000, 150); }
          if (pw.url() !== was || await others()) {
            if (!await there()) { unopened ||= 'the page could not be reached again on the phone'; break; }
            if (await others()) { unopened ||= 'the page has other buttons on the phone each time it is opened'; break; }
          }
          shown = await keep();
        }
        if (!over) at = Math.min(n, OPENERS);
        // What comes late of one was seen while the others were pressed, or it is seen now.
        const lacks = () => [...laptop.all].some((d) => !all.has(d));
        for (const end = Math.max(0, ...slow.values()) + (unopened ? 0 : wait); Date.now() < end && lacks(); await keep()) await pw.waitForTimeout(250);
      };
      const began = Date.now(); let timer: NodeJS.Timeout | undefined; let cut: string[] = [];
      try {
        // What is under way when the time is up is not waited for. The page is closed under it.
        await Promise.race([behind(), new Promise<void>((done) => { timer = setTimeout(() => { over = true; done(); }, Math.max(0, looking - spent)); })]);
        if (over) cut = [...skipped, ...unwaited, ...[...slow].filter(([, when]) => Date.now() - when < wait).map(([name]) => name), ...looks.slice(at).map((x) => x.name).filter((name) => !destructive(name))];
      } finally { over = true; clearTimeout(timer); spent += Date.now() - began; }
      return { all, called, unopened, left, unwaited: [...unwaited], shared: [...shared].filter((name) => !unwaited.includes(name)), cut: [...new Set(cut.map((name) => name.slice(0, 60)))], looks };
    } finally { await p.close(); }
  };
  const compare = async (wait: number, last: boolean) => {
    // The laptop comes first, because it says what the phone has of its own.
    const desk = await reach(wait, last); const hand = desk && await reach(wait, last, desk);
    const here = template(o.state.url);
    if (!desk || !hand) return undefined;
    const links = new Set(hand.called.values());
    const there = (d: string) => hand.all.has(d) || (d.startsWith('"') ? links.has(d) : hand.all.has(desk.called.get(d) ?? ''));
    return { gone: [...desk.all].filter((d) => !there(d) && d !== here), unopened: hand.unopened, left: hand.left, unwaited: hand.unwaited, shared: hand.shared, cut: hand.cut };
  };
  const not = (why: string): Reading => ({ observations: [], missing: [`${o.state.place} could not be compared between a laptop and a phone: ${why}.`] });
  const first = await compare(0, false);
  if (first?.gone.length === 0) return { observations: [], missing: [] };
  const timeUp = (gone: readonly string[], cut: readonly string[]) => {
    const named = cut.filter(Boolean); const buttons = [...(named.length > 0 ? [listed(named)] : []), ...(cut.includes('') ? ['a button without a name'] : [])].join(', and ');
    return not(`the ${looking / 1_000} seconds for looking behind its buttons were up. Not found by then: ${listed(gone.map((d) => d.replaceAll('"', '')))}. Not opened, or not waited for to the end: ${buttons}`);
  };
  // Another look has no time left.
  if (first && first.cut.length > 0) return timeUp(first.gone, first.cut);
  const second = await compare(opensLate, true);
  if (!second) return not('it could not be reached again');
  // The first look may have failed, and then the second is the only one.
  if (!first) return second.gone.length === 0 ? { observations: [], missing: [] } : not('it could be looked at only once');
  const gone = second.gone.filter((d) => first.gone.includes(d));
  if (gone.length === 0) return { observations: [], missing: [] };
  if (second.cut.length > 0) return timeUp(gone, second.cut);
  if (second.unopened) return not(second.unopened);
  const they = gone.length === 1 ? 'it' : 'they'; const n = second.unwaited.length;
  const behind = [
    ...(second.left ? [` A button without a name was not opened there, because nobody can tell what it does, and ${they} may be behind it.`] : []),
    ...(n > 0 ? [` ${listed(second.unwaited)} ${n === 1 ? 'was' : 'were'} pressed there and not waited for to the end, because the page had to be opened again, and ${they} may be behind ${n === 1 ? 'it' : 'one of them'}.`] : []),
    ...(second.shared.length > 0 ? [` ${listed(second.shared)} did nothing at first, and other buttons were pressed after that. What is missing may be behind ${second.shared.length === 1 ? 'it' : 'one of them'}, if it opens slowly and closes when another button is pressed.`] : []),
  ].join('');
  return { missing: [], observations: [{
    kind: 'gone_on_phone', severity: 'defect', url: o.state.url, confidence: 'high', control: gone[0]!.replaceAll('"', ''),
    detail: `${gone.length} ${gone.length === 1 ? 'thing' : 'things'} on this page on a laptop cannot be reached from it on a phone${behind ? '' : ', even with everything opened'}: ${gone.slice(0, 5).join(', ')}.${behind}`,
    fix: 'Give the phone layout another way to them, such as a menu.', measured: { missing: gone.length }, parts: gone,
  }] };
}

async function canScroll(pw: PWPage): Promise<boolean> {
  if (!await pw.evaluate(() => document.documentElement.scrollHeight > innerHeight + 40)) return false;
  await pw.mouse.move(5, 200); await pw.mouse.wheel(0, 160);
  // Turns of the page and not a time, because a busy computer scrolls late.
  let moved = false;
  for (let n = 0; n < 15 && !moved; n++) { await pw.waitForTimeout(200); moved = await pw.evaluate(() => scrollY > 0); }
  await pw.evaluate(() => { scrollTo(0, 0); });
  return moved;
}

export interface Form {
  /** mark tells this form from the others on the page. */
  readonly mark: string;
  readonly submit: string; readonly fields: number; readonly date: boolean;
  /** code is where a one time code goes, and length how many digits it takes. */
  readonly code?: string; readonly length: number; readonly fixed: boolean;
  scope(pw: PWPage): ReturnType<PWPage['locator']>;
  press(pw: PWPage): Promise<void>;
  /** enabled is undefined when the button is gone. A look that failed is an error, and
   *  never an answer. */
  enabled(pw: PWPage): Promise<boolean | undefined>;
  /** valid is every field filled in, with nothing the browser or the page has marked as wrong. */
  valid(pw: PWPage): Promise<boolean>;
  /** holds is which fields already have something in them. */
  holds(pw: PWPage): Promise<number[]>;
  /** hints is what its fields say of themselves: their names, and those with what
   *  describes them. */
  hints(pw: PWPage): Promise<{ readonly names: string; readonly says: string }>;
  /** plain types letters and a digit into its text fields, and answers whether it has any. */
  plain(pw: PWPage): Promise<boolean>;
  /** alter gives one field another value of the same kind. */
  alter(pw: PWPage, i: number): Promise<void>;
}

/** formsOf is every group of fields with the button that sends it, whether or
 *  not anybody used a form element, because the ones who did not are the ones
 *  worth looking at. */
/** NAMES is what fields are called, asked in the browser. */
const NAMES = (all: Element[]): string[] => all.map((e) => { const f = e as HTMLInputElement; return [...[...(f.labels ?? [])].map((l) => l.textContent), f.getAttribute('aria-label'), f.getAttribute('placeholder')].filter(Boolean).join(' ').replace(/\s+/g, ' '); });

type Asked = { readonly at: string; readonly by: 'list' | 'choice' | 'editor' | 'file' | 'none'; readonly kind: string; readonly file: string };
/** unanswered is what a form asks for with something the page draws itself and nobody has
 *  answered: a list, stars, an editor, a file. Each is answered as a person would, because
 *  a button that wakes up then waited for just that. One that already shows an answer is
 *  no reason to wait, nor is one that was answered and woke nothing. What is left is named
 *  by its kind, and never by its text, which can be somebody's own. */
async function unanswered(pw: PWPage, form: Form, woken: () => Promise<boolean>): Promise<string | undefined> {
  const all = await form.scope(pw).evaluate((g): Asked[] => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true }) && e.getBoundingClientRect().width > 8;
    const text = (e: Element) => ((e as HTMLElement).innerText ?? '').trim();
    const open = (e: Element) => text(e) === '' || e.hasAttribute('data-placeholder') || e.querySelector('[data-placeholder]') !== null || /^(?:choose|select|pick|please|none\b|not set|[-\u2013\u2026.]+$)/i.test(text(e));
    const out: Asked[] = [];
    const put = (e: Element, by: Asked['by'], kind: string, file = '') => { if (out.length < 5 && !e.matches('input:not([type=file]), select, textarea')) { const at = String(out.length); e.setAttribute('data-af-drawn', at); out.push({ at, by, kind, file }); } };
    for (const e of g.querySelectorAll('[role=combobox], [aria-haspopup=listbox]')) if (vis(e) && open(e)) put(e, 'list', 'a list the page draws itself');
    for (const e of g.querySelectorAll('[aria-haspopup=dialog], [aria-haspopup=grid], [aria-haspopup=tree]')) if (vis(e) && open(e)) put(e, 'none', 'a choice the page draws itself');
    for (const e of g.querySelectorAll('[role=radiogroup], [role=listbox], [role=checkbox]')) if (vis(e) && !e.matches('[aria-checked=true]') && !e.querySelector('input, [aria-checked=true], [aria-selected=true]')) put(e, 'choice', 'a choice the page draws itself');
    for (const e of g.querySelectorAll('[contenteditable=""], [contenteditable=true]')) if (vis(e) && text(e) === '') put(e, 'editor', 'an editor the page draws itself');
    for (const e of g.querySelectorAll<HTMLInputElement>('input[type=file]')) if (!e.disabled && e.files?.length === 0) put(e, 'file', 'a file', e.accept);
    // A box that asks whether a person is there leaves its answer in a field nobody sees.
    const robot = [...g.querySelectorAll<HTMLInputElement>('input[type=hidden], textarea')].find((e) => /captcha|turnstile/i.test(`${e.name} ${e.id}`) && e.value === '');
    if (robot && [...g.querySelectorAll('iframe')].some(vis)) out.push({ at: '', by: 'none', kind: 'a check that a person is there', file: '' });
    return out;
  });
  let left: string | undefined;
  for (const d of all) {
    if (!await answer(pw, d).catch((e: unknown) => { if (ranOut(e)) throw e; return false; })) { left ??= d.kind; continue; }
    if (await woken()) return d.kind;
  }
  return left;
}

/** answer gives one of them an answer, and says whether it took one. */
async function answer(pw: PWPage, d: Asked): Promise<boolean> {
  const it = pw.locator(`[data-af-drawn="${d.at}"]`);
  if (d.by === 'file') {
    if (d.file !== '' && !/image|png|csv|\*\/\*/i.test(d.file)) return false;
    await it.setInputFiles(/csv/i.test(d.file) ? { name: 'test.csv', mimeType: 'text/csv', buffer: Buffer.from('name\ntest\n') } : { name: 'test.png', mimeType: 'image/png', buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64') }, { timeout: 2_000 });
    return true;
  }
  if (d.by === 'editor') { await click(it, 2_000); await pw.keyboard.type('A short text'); return await it.evaluate((e: HTMLElement) => e.innerText.trim() !== ''); }
  if (d.by === 'none') return false;
  if (d.by === 'list') { await click(it, 2_000); await pw.waitForTimeout(300); }
  const from = d.by === 'list' ? pw.locator('[role=option]') : it.locator('[role=radio], [role=option]').or(it.and(pw.locator('[role=checkbox]')));
  for (const one of (await from.filter({ visible: true }).all()).slice(0, 5)) {
    if (await one.evaluate((e) => e.matches('[aria-disabled=true], [aria-selected=true], [aria-checked=true]')) || destructive((await one.innerText()).trim())) continue;
    await click(one, 2_000); return true;
  }
  if (d.by === 'list') await pw.keyboard.press('Escape');
  return false;
}

const HELD = 'input:not([type=hidden]):not([type=submit]):not([type=button]), select, textarea';

/** formsOf are the forms of a page. named calls each button what the browser does, so that
 *  one with only an icon or a title is found as well. */
export async function formsOf(pw: PWPage, named = false): Promise<Form[]> {
  if (named) await help(pw);
  const found = await pw.evaluate((named) => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true });
    const FIELD = 'input:not([type=hidden]):not([type=submit]):not([type=button]), select, textarea';
    const out: { n: number; submit: string; fields: number; date: boolean; code: string; length: number; fixed: boolean }[] = [];
    const done = new Set<Element>();
    for (const field of document.querySelectorAll<HTMLInputElement>(FIELD)) {
      if (!vis(field)) continue;
      let group: Element | null = field.form;
      for (let c = field.parentElement; !group && c && c !== document.body; c = c.parentElement) if ([...c.querySelectorAll('button')].some(vis)) group = c;
      if (!group || done.has(group)) continue;
      done.add(group);
      const nameOf = (b?: HTMLButtonElement): string => named && b
        ? (window as unknown as { __af: { name(e: Element): string } }).__af.name(b) : (b?.getAttribute('aria-label') ?? (b?.innerText || b?.value || '')).trim();
      const buttons = [...group.querySelectorAll<HTMLButtonElement>('button, input[type=submit]')].filter(vis);
      // "Next page" of a table, below the box that searches it, sends nothing.
      const table = group.querySelector('table, [role=table], [role=grid]') !== null;
      const turns = (b: HTMLButtonElement) => (table ? /^(?:next|prev(?:ious)?|older|newer|first|last)\b/i : /^(?:next|prev(?:ious)?|first|last) page\b/i).test(nameOf(b));
      const send = buttons.find((b) => b.type === 'submit' && b.form) ?? buttons.filter((b) => !turns(b)).at(-1);
      const name = nameOf(send);
      if (!send || !name) continue;
      const fields = [...group.querySelectorAll<HTMLInputElement>(FIELD)].filter(vis);
      const says = (f: HTMLInputElement) => `${f.name} ${f.id} ${f.placeholder} ${f.labels?.[0]?.textContent ?? ''} ${f.getAttribute('aria-label') ?? ''}`;
      const code = fields.length <= 2 ? fields.find((f) => f.autocomplete === 'one-time-code' || (/\b(?:otp|2fa|mfa|totp|pin)\b|(?:one.?time|verification|security|digit|confirm\w*|login|sign.?in|auth\w*) ?(?:code|pin)|code (?:we|from)/i.test(says(f)) && !/promo|coupon|discount|post|zip|country|area/i.test(says(f)))) : undefined;
      group.setAttribute('data-af-form', String(out.length));
      const max = code && code.maxLength > 0 ? code.maxLength : 0;
      // How many digits: what the page says, or what the field holds. Codes come
      // in four, five, six and eight, and one more place than that is for a space.
      const told = /\b(\d|four|five|six|seven|eight)[ -]?(?:digit|figure|character)/i.exec(`${code ? says(code) : ''} ${(group.closest('main') ?? document.body).textContent ?? ''}`)?.[1]?.toLowerCase();
      const digits = told ? (Number(told) || { four: 4, five: 5, six: 6, seven: 7, eight: 8 }[told]) : undefined;
      const room = { 4: 4, 5: 4, 6: 6, 7: 6, 8: 8, 9: 8 }[max] ?? 6;
      out.push({ n: out.length, submit: name, fields: fields.length, date: fields.some((f) => f.type === 'date'), code: code ? (code.id ? `#${CSS.escape(code.id)}` : code.name ? `[name="${CSS.escape(code.name)}"]` : FIELD) : '', length: digits ?? room, fixed: max > 0 || !!digits });
    }
    return out;
  }, named);
  return found.map((f): Form => {
    const inside = (pw: PWPage) => pw.locator(`[data-af-form="${f.n}"]`);
    const button = (pw: PWPage) => inside(pw).getByRole('button', { name: f.submit, exact: true }).filter({ visible: true }).first();
    return {
      mark: String(f.n), submit: f.submit, fields: f.fields, date: f.date, ...(f.code ? { code: f.code } : {}), length: f.length, fixed: f.fixed,
      scope: inside,
      press: async (pw) => { await click(button(pw), 3_000, { noWaitAfter: true }); await pw.waitForLoadState('load', { timeout: 8_000 }).catch(() => undefined); },
      enabled: async (pw) => {
        const slow = (e: unknown) => e instanceof Error && e.name === 'TimeoutError';
        const ask = (timeout: number) => button(pw).isEnabled({ timeout });
        // One question can be lost while the page answers the next. It only looks, so it is
        // asked twice within the ten seconds, and one that is gone has all of them to come back.
        try { return await ask(3_000).catch((e: unknown) => { if (slow(e)) return ask(7_000); throw e; }); }
        catch (e) { if (slow(e) && await button(pw).count() === 0) return undefined; throw e; }
      },
      hints: async (pw) => {
        const all = inside(pw).locator('input:not([type=hidden]), textarea').filter({ visible: true }); const names = (await all.evaluateAll(NAMES)).join('\n');
        return { names, says: `${names}\n${await all.evaluateAll((es) => es.map((e) => (e.getAttribute('aria-describedby') ?? '').split(/\s+/).map((id) => (id && document.getElementById(id)?.textContent) || '').join(' ')).join('\n'))}` };
      },
      plain: async (pw) => {
        const all = inside(pw).locator('input:not([type]), input[type=text], textarea').filter({ visible: true }); const n = Math.min(await all.count(), 4);
        for (let i = 0; i < n; i++) await patiently(all.nth(i), (timeout) => all.nth(i).fill('testname1', { timeout }), 2_000, { by: 'keyboard' }).catch((e: unknown) => { if (ranOut(e)) throw e; });
        return n > 0;
      },
      valid: (pw) => inside(pw).evaluate((g) => [...g.querySelectorAll<HTMLInputElement>('input, select, textarea')].filter((e) => e.checkVisibility() && !/^(?:checkbox|radio)$/.test(e.type)).every((e) => e.validity.valid && e.value !== '' && e.getAttribute('aria-invalid') !== 'true')),
      holds: (pw) => inside(pw).locator(HELD).evaluateAll((all) => all.flatMap((e, i) => { const f = e as HTMLInputElement; return f.checkVisibility() && !f.disabled && !f.readOnly && (/^(?:checkbox|radio)$/.test(f.type) || f.value !== '') ? [i] : []; }).slice(0, 8)),
      alter: async (pw, i) => {
        const f = inside(pw).locator(HELD).nth(i);
        // Typing and choosing are the same done twice, and nothing lies in their way.
        const slowly = <T>(act: (timeout: number) => Promise<T>) => patiently(f, act, 2_000, { by: 'keyboard' });
        const is = await slowly((timeout) => f.evaluate((e: HTMLInputElement) => ({ type: e.type, value: e.value, step: Number(e.step) || 1, max: e.max ?? '', options: e.tagName === 'SELECT' ? [...(e as unknown as HTMLSelectElement).options].filter((x) => !x.disabled).map((x) => x.value) : [] }), undefined, { timeout }));
        const other = is.options.find((x) => x !== is.value);
        if (/^(?:checkbox|radio)$/.test(is.type)) await click(f, 2_000);
        else if (is.type.startsWith('select')) { if (other !== undefined) await slowly((timeout) => f.selectOption(other, { timeout })); }
        else if (is.type === 'number') await slowly((timeout) => f.fill(String(Number(is.value) + (is.max !== '' && Number(is.value) + is.step > Number(is.max) ? -is.step : is.step)), { timeout }));
        else await slowly((timeout) => f.fill(is.type === 'email' ? `a${is.value}` : `${is.value}2`, { timeout }));
      },
    };
  });
}
