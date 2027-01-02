// The ways people work that whoever built the page does not.
//
// They have the system set to less motion or to high contrast, print the page,
// hold a button down a moment too long, open three links in tabs, write in
// Japanese, let the laptop sleep, come back tomorrow to see whether it saved.
// Each check does one of those things and holds the page to what it did before,
// or to what it said. None runs where there is nothing on the page to do it to.

import { destructive } from '../explore.ts';
import { fillForm, settle, turnedDown } from './conditions.ts';
import { controls, find, judged, pressJudged, saveFor } from './control.ts';
import { goTo, look } from './map.ts';
import { others, partsOfAll, type Spot } from './spots.ts';
import type { Watched } from './sweep.ts';
import type { OpenOptions, Reading, UIKind, UIObservation } from './types.ts';
import { UI_KINDS } from './types.ts';
import type { UseRun } from './use.ts';
import { newLines, saysEmpty, saysSuccess } from './words.ts';
import type { Page as PWPage } from 'playwright';

const text = (pw: PWPage) => pw.evaluate(() => document.body.innerText);
const FIELD = 'textarea, input:not([type]), input[type=text], input[type=email], input[type=tel], input[type=search], input[type=password], [contenteditable=""], [contenteditable=true], [contenteditable=plaintext-only]';
const nameOf = (e: Element) => ((e as HTMLInputElement).labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? (e as HTMLInputElement).placeholder ?? e.getAttribute('name') ?? 'a field').replace(/\s+/g, ' ').trim().slice(0, 60);

export async function habits(o: UseRun & { readonly phone?: OpenOptions['viewport'] }): Promise<Reading> {
  const observations: UIObservation[] = []; const missing: string[] = [];
  const url = o.state.url;
  const add = (kind: UIKind, control: string, detail: string, fix: string, measured: UIObservation['measured'] = {}, severity: UIObservation['severity'] = UI_KINDS[kind]) =>
    observations.push({ kind, severity, url, control: control || 'the page', confidence: 'high', detail, fix, measured });
  const at = async <T>(act: (p: Watched) => Promise<T>, open: Parameters<UseRun['open']>[0] = {}, first?: (p: Watched) => Promise<unknown>): Promise<T | undefined> => {
    const p = await o.open(open);
    try { await first?.(p); if (!await goTo(p.pw, o.state, o.seed)) return undefined; return await act(p); } finally { await p.close(); }
  };
  const jobs: Promise<void>[] = [];
  const attempt = (what: string, act: () => Promise<unknown>) => { jobs.push((async () => { try { await act(); } catch (e) { missing.push(`Could not check ${what} on ${o.state.place}: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`); } })()); };

  const about = await at(async ({ pw }) => ({ ...(await pw.evaluate((FIELD) => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true });
    const deep = (r: Document | ShadowRoot, s: string): Element[] => [...r.querySelectorAll('*')].flatMap((e) => [...(e.matches(s) ? [e] : []), ...(e.shadowRoot ? deep(e.shadowRoot, s) : [])]);
    const has = (s: string) => deep(document, s).some(vis);
    const forms = [...document.forms].map((f, i) => ({ f, i })).filter(({ f }) => vis(f)).map(({ f, i }) => ({
      i, keeps: [...f.elements].some((e) => /^(?:checkbox|radio|select-one)$/.test((e as HTMLInputElement).type) || ((e as HTMLInputElement).defaultValue ?? '') !== '' && /^(?:text|email|tel|url|number|textarea)$/.test((e as HTMLInputElement).type)),
      box: !!f.querySelector('input[type=checkbox]'), radios: f.querySelectorAll('input[type=radio]').length,
      secret: !!f.querySelector('input[type=password]') || [...f.elements].some((e) => e.matches('input[type=password]')),
    }));
    return {
      forms, fields: [...document.querySelectorAll(FIELD)].filter((e) => vis(e) && !(e as HTMLInputElement).disabled && !(e as HTMLInputElement).readOnly).length,
      combo: has('[role=combobox], input[list], [aria-autocomplete]'), files: !!document.querySelector('input[type=file]'), slider: has('[role=slider]'), drag: [...document.querySelectorAll('[draggable=true]')].filter(vis).length,
      counted: has('textarea'), chosen: has('[aria-pressed], [aria-checked], [aria-selected]'),
      // Only a page that answers the setting, or moves at all, can answer it badly.
      moves: document.getAnimations().length > 0 || [...document.styleSheets].some((s) => { try { return [...s.cssRules].some((r) => /prefers-reduced-motion|@keyframes/.test(r.cssText)); } catch { return true; } }),
      every: [...document.querySelectorAll<HTMLInputElement>('input[type=checkbox]')].some((e) => vis(e) && /\ball\b/i.test(e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? '')),
      clock: /\b\d{1,2}:[0-5]\d\b/.test(document.body.innerText), claims: /\b\d{2,5} (?:\w+ )?[a-z]+s\b/i.test(document.body.innerText),
    };
  }, FIELD)), controls: await controls(pw) }));
  if (!about) return { observations, missing: [`${o.state.place} could not be reached again, so the ways people use it were not tried.`] };
  const list = about.controls.filter((c) => !c.away && !destructive(c.name));

  // The same words, for somebody whose system asks for less motion.
  if (about.moves) attempt('less motion', async () => {
    const gone = await at(async ({ pw }) => {
      const seen = () => pw.evaluate(() => {
        // Everything has had the chance to come into view.
        const out: string[] = []; const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
        for (let n = w.nextNode(); n; n = w.nextNode()) { const e = n.parentElement!; const t = n.nodeValue!.trim(); if (t.length > 2 && !e.closest('script, style, noscript, [aria-hidden=true]') && e.checkVisibility({ visibilityProperty: true })) { let a = 1; for (let c: Element | null = e; c; c = c.parentElement) a *= Number(getComputedStyle(c).opacity); if (a > 0.1) out.push(t); } }
        return out;
      });
      const tour = async () => { for (let step = 0; step < 400 && await pw.evaluate((n) => { const y = n * innerHeight * 0.8; scrollTo(0, y); return y <= document.documentElement.scrollHeight; }, step); step++) await pw.waitForTimeout(120); await pw.evaluate(() => scrollTo(0, 0)); await pw.waitForTimeout(1_200); };
      const visit = async (reducedMotion: 'reduce' | 'no-preference') => {
        await pw.emulateMedia({ reducedMotion });
        if (!await goTo(pw, o.state, o.seed)) throw new Error('the way to the page did not lead there again');
        await tour(); return new Set(await seen());
      };
      await tour(); const usual = await seen(); const less = await visit('reduce');
      const gone = usual.filter((t) => !less.has(t));
      if (gone.length === 0) return gone;
      // A page also changes on its own between two visits, and a slow one is late. The
      // setting is the reason when the words come back without it and go again with it.
      const back = await visit('no-preference'); const again = await visit('reduce');
      return [...new Set(gone)].filter((t) => back.has(t) && !again.has(t));
    });
    if (gone && gone.length > 0) add('lost_under_setting', gone[0]!.slice(0, 60), `With the system set to reduce motion, ${gone.length} ${gone.length === 1 ? 'piece' : 'pieces'} of the page never ${gone.length === 1 ? 'appears' : 'appear'}, starting with "${gone[0]!.slice(0, 60)}". What waits for an animation to be shown has to be shown without it.`, 'Start from the finished state when motion is reduced.', { missing: gone.length, setting: 'reduced motion' });
  });

  // On paper, for a page that offers it.
  if (list.some((c) => /\bprint\b/i.test(c.name))) attempt('printing', async () => {
    const lost = await at(async ({ pw }) => {
      const read = () => pw.evaluate(() => document.body.innerText.split('\n').map((l) => l.trim()).filter((l) => l.length > 2));
      const names = new Set((await controls(pw)).map((c) => c.name)); const main = await pw.evaluate(() => (document.querySelector('main, [role=main]') as HTMLElement | null)?.innerText ?? document.body.innerText);
      const before = (await read()).filter((l) => !names.has(l) && main.includes(l)); await pw.emulateMedia({ media: 'print' }); const after = (await read()).join('\n');
      const gone = before.filter((l) => !after.includes(l)); return { gone, of: before.length };
    });
    if (lost && lost.gone.length > lost.of / 2) add('lost_under_setting', lost.gone[0]!.slice(0, 60), `The page offers to print, and on paper ${lost.gone.length} of its ${lost.of} lines are missing, starting with "${lost.gone[0]!.slice(0, 60)}".`, 'Look at the print stylesheet: it hides more than the navigation.', { missing: lost.gone.length, setting: 'print' });
  });

  // Chosen and not chosen, when the system replaces every colour.
  if (about.chosen) attempt('high contrast', async () => {
    const same = await at(async ({ pw }) => {
      const look = () => pw.evaluate(() => {
        const props = ['borderTopWidth', 'borderTopStyle', 'borderTopColor', 'outlineStyle', 'outlineWidth', 'textDecorationLine', 'fontWeight', 'backgroundColor', 'color', 'boxShadow', 'backgroundImage', 'transform', 'translate', 'left', 'right', 'justifyContent', 'opacity', 'width', 'display'] as const;
        const of = (e: Element) => [e, ...e.querySelectorAll('*')].slice(0, 12).flatMap((x) => [null, '::before', '::after'].map((p) => { const s = getComputedStyle(x, p); return (p && s.content === 'none') ? '' : `${p ? s.content : ''}${props.map((k) => s[k]).join()}`; })).join('|') + (e as HTMLElement).innerText.replace(/[\p{L}\p{N}\s:.,()]/gu, '');
        for (const a of ['aria-pressed', 'aria-checked', 'aria-selected']) {
          const all = [...document.querySelectorAll<HTMLElement>(`[${a}]`)].filter((e) => e.checkVisibility() && !e.matches(':disabled, [aria-disabled=true], input'));
          const on = all.find((e) => e.getAttribute(a) === 'true'); const off = all.find((e) => e.getAttribute(a) === 'false' && e.tagName === on?.tagName && (e.parentElement === on.parentElement || e.parentElement?.parentElement === on.parentElement?.parentElement));
          if (on && off) return { name: (window as unknown as { __af: { name(e: Element): string } }).__af.name(on), same: of(on) === of(off) };
        }
        return undefined;
      });
      if (!await look()) { const c = pw.locator('[aria-pressed=false], [aria-checked=false], [aria-selected=false]').filter({ visible: true }).first(); await c.click({ timeout: 2_500 }); await settle(pw, 3_000, 250); }
      await pw.mouse.move(2, 2); await pw.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      const plain = await look(); if (!plain || plain.same) return undefined;
      await pw.emulateMedia({ forcedColors: 'active' }); await pw.waitForTimeout(150);
      const forced = await look(); return forced?.same ? forced.name : undefined;
    });
    if (same !== undefined) add('lost_under_setting', same, `With a high contrast theme, "${same}" looks the same chosen as not, because only a background colour tells them apart and the theme replaces it.`, 'Show the choice with a border, a mark or a word as well.', { setting: 'forced colours' }, 'advice');
  });

  if (about.fields > 0) {
    // What is typed is what is there, in every field, whatever the letters.
    attempt('typing', async () => {
      for (let i = 0; i < Math.min(about.fields, 4); i++) {
        const r = await at(async ({ pw }) => {
          const f = pw.locator(FIELD).filter({ visible: true }).nth(i); const secret = await f.getAttribute('type') === 'password';
          const name = await f.evaluate(nameOf); const phrase = secret ? 'correct horse battery staple jk' : 'Jack just asked, can we give six boxes / more? J K n'; const was = pw.url();
          const read = () => f.evaluate((e) => (e as HTMLInputElement).value ?? (e as HTMLElement).innerText, undefined, { timeout: 1_000 }).catch(() => undefined);
          if ((await read()) !== '' || await f.evaluate((e) => (e as HTMLInputElement).inputMode === 'numeric' || (e as HTMLInputElement).type === 'tel' || (e as HTMLInputElement).autocomplete === 'one-time-code')) return undefined;
          const said = await text(pw); const place = (await look(pw)).title;
          await f.click({ timeout: 2_000 }); await pw.keyboard.type(phrase, { delay: 12 }); await settle(pw, 2_500, 250);
          const got = (await read())?.replace(/\u00a0/g, ' ').trim(); const limit = await f.evaluate((e) => (e as HTMLInputElement).maxLength ?? -1, undefined, { timeout: 1_000 }).catch(() => -1);
          const told = `${await text(pw)} ${await f.evaluate((e) => `${e.getAttribute('title') ?? ''} ${(e as HTMLInputElement).placeholder ?? ''}`, undefined, { timeout: 1_000 }).catch(() => '')}`;
          return { name, secret, got, phrase, limit, told: new RegExp(`\\b${limit}\\b`).test(told), moved: (await look(pw)).title !== place || (new URL(pw.url()).pathname !== new URL(was).pathname), said };
        });
        if (!r) continue;
        if (r.secret && r.got !== undefined && r.got.length < r.phrase.length && r.limit > 0 && !r.told) { add('typed_is_changed', r.name, `A password longer than ${r.limit} characters is cut short in "${r.name}" with nothing said. The person believes in a password that was never set.`, 'Take the length limit off, or say it and refuse a longer one.', { limit: r.limit }); return; }
        if (r.secret || r.limit > 0 && r.got === r.phrase.slice(0, r.limit).trim()) continue;
        const letters = (t: string) => t.toLowerCase().replace(/[^a-z]/g, '');
        // A field for a code writes what is typed in its own way and keeps the beginning. A
        // shortcut that takes the focus leaves the beginning as it was typed.
        if (!r.moved && r.got !== undefined && letters(r.phrase).startsWith(letters(r.got)) && !r.phrase.startsWith(r.got)) continue;
        if (r.moved || (r.got !== undefined && letters(r.got) !== letters(r.phrase) && letters(r.got).length > 2)) { add('typing_swallowed', r.name, `"${r.phrase}" typed in "${r.name}" ${r.moved ? 'took the person to another place in the middle of it' : `came out as "${(r.got ?? '').slice(0, 60)}"`}. A shortcut is listening while somebody writes.`, 'Leave single letter shortcuts alone whenever a field or an editable box has the focus.'); return; }
      }
    });

    // Enter that belongs to the keyboard and not to the page.
    attempt('writing with an input method', async () => {
      for (let i = 0; i < Math.min(about.fields, 3); i++) {
        const acted = await at(async ({ pw }) => {
          const f = pw.locator(FIELD).filter({ visible: true }).nth(i); if (await f.getAttribute('type') === 'password') return undefined;
          await f.click({ timeout: 2_000 }); await settle(pw, 2_000, 200); let sent = 0; pw.on('request', () => { sent++; });
          const before = await text(pw); const was = pw.url();
          await f.evaluate((e) => {
            const field = e as HTMLInputElement; if ('value' in field) field.value = '\u306b\u307b'; else (e as HTMLElement).innerText = '\u306b\u307b';
            e.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true, data: '' })); e.dispatchEvent(new CompositionEvent('compositionupdate', { bubbles: true, data: '\u306b\u307b' }));
            e.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true, data: '\u306b\u307b', inputType: 'insertCompositionText' }));
          });
          const empty = () => f.evaluate((e) => ((e as HTMLInputElement).value ?? (e as HTMLElement).innerText) === '', undefined, { timeout: 1_000 }).catch(() => true);
          // A field that takes no such letters is empty before the Enter.
          await pw.waitForTimeout(250); const mid = await text(pw); const asked = sent; const by = pw.url(); const refused = await empty();
          await f.evaluate((e) => { e.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, isComposing: true, bubbles: true, cancelable: true })); });
          await pw.waitForTimeout(400); const after = await text(pw);
          const emptied = !refused && await empty();
          return before !== '' && by === was && (pw.url() !== by || emptied || (after !== mid && sent > asked)) ? await f.evaluate(nameOf, undefined, { timeout: 1_000 }).catch(() => 'a field') : undefined;
        });
        if (acted) { add('enter_while_composing', acted, `In "${acted}", the Enter that accepts a word in Japanese, Chinese or Korean is taken as the end of the entry, so half written text is sent.`, 'Do nothing on Enter while event.isComposing is true.'); return; }
      }
    });

    // Numbers are not always numbers.
    attempt('a leading nought', async () => {
      const cut = await at(async ({ pw }) => {
        // A seed, a number of days or an amount is the same without its nought.
        // What is one is said by the field: its kind, or its name.
        const all = pw.locator('input[inputmode=numeric], input[autocomplete=one-time-code], input[type=tel], input[autocomplete=postal-code]');
        const nth = await all.evaluateAll((es) => es.findIndex((e) => {
          const i = e as HTMLInputElement; const name = i.labels?.[0]?.textContent ?? i.getAttribute('aria-label') ?? i.placeholder;
          return i.checkVisibility({ visibilityProperty: true }) && (i.type === 'tel' || /one-time-code|postal-code/.test(i.autocomplete) || /code|card|post|zip|phone|mobile|account|passport|\bpin\b|\bid\b|\w number\b/i.test(`${i.name} ${name}`));
        }));
        if (nth < 0) return undefined; const f = all.nth(nth);
        const bodies: string[] = []; pw.on('request', (r) => { bodies.push(`${r.url()} ${r.postData() ?? ''}`); });
        await fillForm(pw, o.seed); const said = await text(pw); await f.fill('042917', { timeout: 2_000 }); if (await f.inputValue() !== '042917') return undefined;
        await f.press('Enter'); await settle(pw, 4_000, 300);
        const got = newLines(said, await text(pw)); const sent = bodies.join('\n');
        const lost = /(?<!0)42917/.test(sent) && !/042917/.test(sent) || (!/042917/.test(sent) && /\b(?:five|5|short|six|6) ?(?:digits?|numbers?)?\b/i.test(got) && /\b(?:five|5|too short)\b/i.test(got));
        return lost ? await f.evaluate(nameOf, undefined, { timeout: 1_000 }).catch(() => 'a field') : undefined;
      });
      if (cut) add('typed_is_changed', cut, `"042917" typed in "${cut}" is sent without its first digit, so everybody whose number begins with a nought is refused.`, 'Keep it as text. It is made of digits and it is not an amount.');
    });
  }

  // A press that lasts as long as some people's do.
  if (about.combo) attempt('a slow press on a suggestion', async () => {
    const lost = await at(async ({ pw }) => {
      const box = pw.locator('input[role=combobox], [role=combobox] input, input[aria-autocomplete]').filter({ visible: true }).first();
      const pick = async (ms: number) => {
        await box.fill(''); await box.click({ timeout: 2_000 }); await box.press('ArrowDown'); await settle(pw, 2_500, 250);
        const options = pw.locator('[role=option]').filter({ visible: true });
        if (await options.count() === 0) for (const c of ['a', 'e', 's', 'an', 'er', 'le', 'st', 'ro', 'ma']) { await box.fill(''); await box.pressSequentially(c, { delay: 20 }); await settle(pw, 2_500, 300); if (await options.count() > 0) break; }
        if (await options.count() === 0) return undefined;
        const it = options.nth(Math.min(1, await options.count() - 1)); await it.scrollIntoViewIfNeeded({ timeout: 1_500 }); const name = (await it.innerText()).split('\n')[0]!.trim(); const typed = await box.inputValue(); const b = await it.boundingBox(); if (!b) return undefined;
        await pw.mouse.move(b.x + b.width / 2, b.y + b.height / 2); await pw.mouse.down(); await pw.waitForTimeout(ms); await pw.mouse.up(); await settle(pw, 2_500, 250);
        return { name, took: await box.inputValue({ timeout: 1_000 }).catch(() => name) !== typed || !(await box.isVisible()) };
      };
      const quick = await pick(20); if (!quick?.took) return undefined;
      await goTo(pw, o.state, o.seed); const slow = await pick(450); return slow && !slow.took ? slow.name : undefined;
    });
    if (lost) add('slow_press_ignored', lost, `A quick click on the suggestion "${lost}" chooses it, and holding the button for half a second chooses nothing: the list closes under the finger.`, 'Do not close the list while the pointer is down on it, or choose on pointerdown.', { heldMs: 450 });
  });

  // "All" that reaches further than the eye.
  if (about.every) attempt('choosing all of a filtered list', async () => {
    const hidden = await at(async ({ pw }) => {
      const count = () => pw.evaluate(() => { const all = [...document.querySelectorAll<HTMLInputElement>('input[type=checkbox]')]; return { shown: all.filter((e) => e.checkVisibility()).length, ticked: all.filter((e) => e.checked && !e.checkVisibility()).length }; });
      const start = await count(); let less = false;
      for (const s of await pw.locator('select').filter({ visible: true }).all()) for (let i = 1, n = await s.locator('option').count(); i < n && !less; i++) { await s.selectOption({ index: i }).catch(() => undefined); await settle(pw, 2_500, 250); const c = await count(); less = c.shown < start.shown && c.shown > 1; }
      if (!less) for (const c of list.filter((c) => c.role !== 'link' && !c.form).slice(0, 6)) { await (await find(pw, c)).click({ timeout: 2_000 }).catch(() => undefined); await settle(pw, 2_500, 250); const n = await count(); if (n.shown < start.shown && n.shown > 1) { less = true; break; } }
      if (!less) return undefined;
      const mark = await pw.evaluate(() => { const e = [...document.querySelectorAll<HTMLInputElement>('input[type=checkbox]')].find((e) => e.checkVisibility() && /\ball\b/i.test(e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? '')); e?.setAttribute('data-af-at', 'every'); return (e?.labels?.[0]?.textContent ?? e?.getAttribute('aria-label') ?? '').trim(); });
      await pw.locator('[data-af-at=every]').check({ timeout: 2_500 }); await settle(pw, 2_500, 250); const now = await count(); let further = now.ticked;
      if (further === 0) {
        // Rows that are taken out of the page while filtered show it when they come back.
        const chose = now.shown - 1; for (const s of await pw.locator('select').filter({ visible: true }).all()) await s.selectOption({ index: 0 }).catch(() => undefined); await settle(pw, 2_500, 250);
        further = Math.max(0, await pw.evaluate(() => [...document.querySelectorAll<HTMLInputElement>('input[type=checkbox]:not([data-af-at=every])')].filter((e) => e.checked).length) - chose);
      }
      return further > 0 ? { mark, further } : undefined;
    });
    if (hidden) add('selects_hidden', hidden.mark, `With the list filtered, "${hidden.mark}" also ticks ${hidden.further} rows that are not on the screen. Whatever is done next is done to them too.`, 'Choose only what is shown, or say how many that are not shown are included.', { hidden: hidden.further });
  });

  // How many the page says there are, against how many there turn out to be.
  if (about.claims) attempt('how many there are', async () => {
    const short = await at(async ({ pw }) => {
      const size = () => pw.evaluate(() => { let best = 0; for (const p of document.querySelectorAll('ul, ol, tbody, [role=list], [role=grid], [role=feed], main div, main section')) { const kids = [...p.children].filter((c) => c.checkVisibility() && (c as HTMLElement).innerText.trim() !== ''); const tag = kids[0]?.tagName; if (kids.length > best && kids.filter((k) => k.tagName === tag).length >= kids.length - 1) best = kids.filter((k) => k.tagName === tag).length; } return best; });
      const first = await size(); let last = first; let grew = false;
      for (let i = 0, idle = 0; i < 25 && idle < 3; i++) {
        await pw.evaluate(() => { scrollTo(0, document.documentElement.scrollHeight); for (const e of document.querySelectorAll('main *')) if (e.scrollHeight > e.clientHeight + 40 && /auto|scroll/.test(getComputedStyle(e).overflowY)) e.scrollTop = e.scrollHeight; });
        const more = (await controls(pw)).find((c) => /^(?:load|show|see|view) (?:more|next)|^more\b/i.test(c.name) && c.role === 'button'); if (more) await (await find(pw, more)).click({ timeout: 2_000 }).catch(() => undefined);
        await pw.waitForTimeout(200); await settle(pw, 3_000, 250); const now = await size(); if (now > last) { last = now; idle = 0; grew = true; } else idle++;
      }
      if (!grew) return undefined;
      const said = [...(await text(pw)).matchAll(/\b(\d{2,5}) ((?:\w+ )?[a-z]+s)\b/gi)].map((m) => ({ n: Number(m[1]), what: m[2]! }));
      // Only a number the list nearly reaches is a count of that list.
      return said.some((s) => s.n === last) ? undefined : said.filter((s) => s.n > last && last >= s.n * 0.8).map((s) => ({ ...s, last }))[0];
    });
    if (short) add('count_mismatch', short.what, `The page says there are ${short.n} ${short.what}, and scrolling to the very end shows ${short.last}. The rest cannot be reached.`, 'Ask for the next page by a position that is unique, and not by a value two rows can share.', { said: short.n, shown: short.last });
  });

  // The limit the page counts to is the one the server keeps.
  if (about.counted) attempt('writing up to the limit', async () => {
    const off = await at(async ({ pw }) => {
      const f = pw.locator('textarea').filter({ visible: true }).first(); const max = await f.evaluate((e: HTMLTextAreaElement) => e.maxLength);
      const said = /\b(\d{2,4})\b(?= ?(?:characters|left|remaining|letters))/i.exec(await text(pw))?.[1]; const limit = max > 0 ? max : Number(said ?? 0); if (limit < 20 || limit > 2_000) return undefined;
      await fillForm(pw, o.seed); const lines = Math.min(12, Math.floor(limit / 8)); const body = Array.from({ length: lines }, () => 'line').join('\n'); const full = body + 'a'.repeat(limit - body.length);
      const sent = async (value: string) => { await f.fill(value, { timeout: 2_000 }); if ((await f.inputValue()).length !== value.length) return undefined; const before = await text(pw); const c = (await controls(pw)).find((x) => x.form && !destructive(x.name)); if (!c) return undefined; await (await find(pw, c)).click({ timeout: 2_500 }); await settle(pw, 5_000, 300); const got = newLines(before, await text(pw)); return { refused: await turnedDown(pw, got) || /\btoo (?:long|many)\b/i.test(got), got }; };
      const with_ = await sent(full); if (!with_?.refused) return undefined;
      await goTo(pw, o.state, o.seed); await fillForm(pw, o.seed); const plain = await sent('a'.repeat(limit)); return plain && !plain.refused ? { got: with_.got.split('\n')[0]!, limit } : undefined;
    });
    if (off) add('limit_disagrees', 'the message', `A message with line breaks that uses all ${off.limit} characters the page allows is refused: "${off.got.slice(0, 90)}". The same length without line breaks is accepted.`, 'Count the same way in both places. A line break is one character here and two when a form is sent.', { limit: off.limit });
  });

  if (about.files) attempt('choosing a file, removing it and choosing it again', async () => {
    const kept = await at(async ({ pw }) => {
      const f = pw.locator('input[type=file]').first(); const before = await text(pw);
      await f.setInputFiles({ name: 'photo.png', mimeType: 'image/png', buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64') }); await settle(pw, 4_000, 300);
      const c = (await controls(pw)).find((x) => /^(?:remove|clear|delete|discard|\u00d7|x)\b/i.test(x.name) && !before.includes(x.name)); if (!c) return undefined;
      await (await find(pw, c)).click({ timeout: 2_500 }); await settle(pw, 4_000, 300);
      return !(await text(pw)).includes('photo.png') && await f.evaluate((e: HTMLInputElement) => e.files?.length ?? 0, undefined, { timeout: 1_000 }).catch(() => 0) > 0 ? c.name : undefined;
    });
    if (kept) add('file_kept', kept, `"${kept}" takes the file off the page and leaves it in the field. It would still be sent, and choosing the same file again does nothing, because the field has not changed.`, 'Empty the field as well: input.value = "".');
  });

  // A countdown, after the lid was closed.
  if (about.clock) attempt('a countdown after the machine slept', async () => {
    const drift = await at(async ({ pw }) => {
      const read = () => pw.evaluate(() => [...document.body.innerText.matchAll(/(?<![\d:])(\d{1,2}):([0-5]\d)(?![\d:])/g)].map((m) => Number(m[1]) * 60 + Number(m[2])));
      const a = await read(); await pw.clock.runFor(3_000); await pw.waitForTimeout(100); const b = await read();
      const i = a.findIndex((v, i) => a.length === b.length && v - b[i]! >= 2 && v - b[i]! <= 4); if (i < 0 || b[i]! < 90) return undefined;
      const jump = Math.min(300, Math.floor(b[i]! / 2)); await pw.clock.fastForward(jump * 1000); await pw.clock.runFor(1_500); await pw.waitForTimeout(150);
      const c = await read(); return c.length === b.length && b[i]! - c[i]! < jump / 2 ? { jump, moved: b[i]! - c[i]! } : undefined;
    }, {}, (p) => p.pw.clock.install());
    if (drift) add('clock_drifts', 'the countdown', `After ${Math.round(drift.jump / 60)} minutes with the lid closed the countdown has moved ${drift.moved} seconds. It counts its own ticks and never looks at the time, so it promises time that has gone.`, 'Work out what is left from the moment it ends, each time it is drawn.', { sleptSeconds: drift.jump, movedSeconds: drift.moved });
  });

  for (const f of about.forms.slice(0, 3)) {
    // Saved means it is there tomorrow.
    if (f.keeps && !f.secret) attempt('that what was saved stays saved', async () => {
      const once = () => at(async ({ pw }) => {
        const form = pw.locator('form').nth(f.i); const boxes = form.locator('input[type=checkbox], select, input[type=text], input[type=tel], input[type=email], input[type=url], input[type=number], input:not([type]), textarea, input[type=radio]').filter({ visible: true });
        const read = () => boxes.evaluateAll((all) => all.map((e) => { const x = e as HTMLInputElement; return { name: (x.labels?.[0]?.textContent ?? x.name).replace(/\s+/g, ' ').trim().slice(0, 60), v: /^(?:checkbox|radio)$/.test(x.type) ? String(x.checked) : x.value, type: x.type }; }));
        // An edit can remove a preceding form. Its old index must not select a different Save.
        const owner = await form.elementHandle();
        const owned = () => boxes.evaluateAll((all, owner) => all.every((e) => (e as HTMLInputElement).form === owner), owner);
        if (!await owned()) return undefined;
        const was = await read(); if (was.length === 0 || was.length > 30) return undefined;
        for (let i = 0; i < was.length; i++) { const w = was[i]!; const b = boxes.nth(i); if (w.type === 'checkbox') await b.setChecked(w.v !== 'true', { timeout: 1_500, force: true }).catch(() => undefined); else if (w.type === 'select-one') await b.evaluate((e) => (e as HTMLSelectElement).options.length).then((n) => b.selectOption({ index: n - 1 })).catch(() => undefined); else if (/^(?:tel|number)$/.test(w.type) && /\d$/.test(w.v)) await b.fill(w.v.replace(/\d$/, (d) => String((Number(d) + 1) % 10)), { timeout: 1_500 }).catch(() => undefined); else if (w.type === 'email' && w.v.includes('@')) await b.fill(`new.${w.v}`, { timeout: 1_500 }).catch(() => undefined); else if (/^(?:text|textarea)$/.test(w.type) && w.v !== '') await b.fill(`${w.v.slice(0, 20)} too`, { timeout: 1_500 }).catch(() => undefined); }
        const sent = await read(); if (sent.length !== was.length || !await owned()) return undefined;
        const before = await text(pw);
        const save = await saveFor(pw, owner); if (!save || !await pressJudged(pw, save, 2_500)) return undefined;
        await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300);
        const said = newLines(before, await text(pw)); if (!saysSuccess(said)) return undefined;
        await pw.goto(url, { waitUntil: 'load' }); await settle(pw); const now = await read(); if (now.length !== sent.length) return undefined;
        const back = now.filter((n, i) => n.v !== sent[i]!.v && n.v === was[i]!.v && sent[i]!.v !== was[i]!.v); return back.length > 0 ? { names: back.map((b) => b.name), said: said.split('\n').find(saysSuccess) ?? said } : undefined;
      });
      // Another check with the same account may save the old values in between. That does
      // not happen every time, and a form that loses what it was given does.
      let lost = await once(); for (let more = 2; lost && more > 0; more--) lost = await once();
      if (lost) add('not_kept', lost.names[0]!, `The page says "${lost.said.slice(0, 60)}", and when it is opened again ${lost.names.slice(0, 3).map((n) => `"${n}"`).join(', ')} ${lost.names.length === 1 ? 'is' : 'are'} back as before.`, 'Save what was sent. A box that is not ticked is left out of a form, and missing has to mean no.', { fields: lost.names.length });
    });

    // A box ticked and unticked again leaves the form as it was.
    if (f.box) attempt('a box ticked and unticked', async () => {
      const stuck = await at(async ({ pw }) => {
        const form = pw.locator('form').nth(f.i); await fillForm(pw, o.seed);
        const unseen = () => form.evaluate((e) => [...(e as HTMLFormElement).elements].filter((x) => !(x as HTMLInputElement).validity?.valid && !x.checkVisibility()).map((x) => ((x as HTMLInputElement).labels?.[0]?.textContent ?? x.getAttribute('name') ?? 'a field').replace(/\s+/g, ' ').trim()));
        const novalidate = await form.evaluate((e) => (e as HTMLFormElement).noValidate); if (novalidate || (await unseen()).length > 0) return undefined;
        for (const b of await form.locator('input[type=checkbox]').filter({ visible: true }).all()) { if (await b.isChecked()) continue; const label = await b.evaluate(nameOf); await b.check({ timeout: 1_500, force: true }).catch(() => undefined); await pw.waitForTimeout(120); await b.uncheck({ timeout: 1_500, force: true }).catch(() => undefined); await pw.waitForTimeout(120); const u = await unseen(); if (u.length > 0) return { label, field: u[0]! }; }
        return undefined;
      });
      if (stuck) add('silent_failure', stuck.label, `Ticking "${stuck.label}" and unticking it again leaves "${stuck.field}" required and out of sight. The form can no longer be sent, and nothing says why.`, 'Take required off a field when it is hidden, or disable it.', { hiddenField: stuck.field });
    });

    // Back, by the page's own button, to a step that was answered.
    if (!f.secret) attempt('going back a step', async () => {
      const gone = await at(async ({ pw }) => {
        const read = () => pw.evaluate(() => Object.fromEntries([...document.querySelectorAll<HTMLInputElement>('form input, form textarea, form select')].filter((e) => e.checkVisibility() && !/^(?:hidden|submit|button|file|password|checkbox|radio)$/.test(e.type)).map((e) => [(e.labels?.[0]?.textContent ?? e.name).replace(/\s+/g, ' ').trim(), e.value])));
        const start = await look(pw); await fillForm(pw, o.seed); const had = await read(); if (Object.values(had).filter(Boolean).length === 0) return undefined;
        const c = (await controls(pw)).find((x) => x.form && !destructive(x.name) && !/^(?:back|previous)\b/i.test(x.name)); if (!c) return undefined;
        await (await find(pw, c)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300);
        const next = await look(pw); if (next.title === start.title) return undefined;
        const back = (await controls(pw)).find((x) => /^(?:\S{1,2} ?)?(?:back|previous|go back)\b/i.test(x.name)); if (!back) return undefined;
        await (await find(pw, back)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300);
        if ((await look(pw)).title !== start.title) return undefined;
        const now = await read(); const lost = Object.keys(had).filter((k) => had[k] && k in now && now[k] === ''); return lost.length > 0 ? { lost, back: back.name } : undefined;
      });
      if (gone) add('lost_input', gone.back, `"${gone.back}" leads to the step before with ${gone.lost.slice(0, 3).map((l) => `"${l}"`).join(', ')} empty, although it had been answered.`, 'Fill the step in from what was kept.', { fields: gone.lost.length });
    });

    // Coming back to a choice that was made.
    if (f.radios > 1) attempt('coming back to a choice', async () => {
      const off = await at(async ({ pw }) => {
        const form = pw.locator('form').nth(f.i); const r = form.locator('input[type=radio]').last(); await r.check({ timeout: 2_000, force: true }); await settle(pw, 4_000, 300);
        const money = async () => (await text(pw)).match(/[$\u20ac\u00a3]\s?\d[\d,.]*\d|\b\d+\.\d{2}\b/g)?.join(' ') ?? ''; const had = await money(); if (!had) return undefined;
        const c = (await controls(pw)).find((x) => x.form && !destructive(x.name)); if (!c) return undefined; const was = await look(pw);
        await (await find(pw, c)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300); if ((await look(pw)).title === was.title && pw.url() === was.url) return undefined;
        const change = (await controls(pw)).find((x) => /^(?:change|edit|back)\b/i.test(x.name)); if (change) await (await find(pw, change)).click({ timeout: 2_500 }); else await pw.goBack({ timeout: 5_000 }).catch(() => undefined);
        await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300);
        const again = pw.locator('form').nth(f.i).locator('input[type=radio]').last(); if (await again.count() === 0 || !await again.isChecked().catch(() => false)) return undefined;
        const now = await money(); return now !== had && now.split(' ').length === had.split(' ').length ? { name: await again.evaluate(nameOf), had, now } : undefined;
      });
      if (off) { const [a, b] = [off.had.split(' '), off.now.split(' ')]; const i = a.findIndex((x, i) => x !== b[i]); add('choice_ignored', off.name, `Coming back, "${off.name}" is still chosen and the page shows ${b[i]} where it showed ${a[i]} for the same choice.`, 'Work the amounts out from the choice whenever the page is drawn, and not only when it changes.'); }
    });
  }

  // What a press changed, against what the page says once it is opened again.
  const kin = (x: string) => x.replace(/[:"\u201c].*$/, '').replace(/\d+/g, '#').trim();
  for (const c of [...new Map(list.filter((c) => c.role !== 'link' && !c.form).map((c) => [kin(c.name), c])).values()].slice(0, 5)) attempt(`what "${c.name}" leaves unsaid`, async () => {
    const stale = await at(async ({ pw }) => {
      const read = async () => (await text(pw)).split('\n').map((l) => l.trim()).filter(Boolean);
      const again = async () => { await pw.goto(url, { waitUntil: 'load' }); await settle(pw); return read(); };
      if (o.state.path.some((a) => a.kind !== 'follow')) return undefined;
      const start = await read(); if ((await again()).join('\n') !== start.join('\n')) return undefined;
      let wrote = false; pw.on('response', (r) => { if (/^(?:POST|PUT|PATCH|DELETE)$/.test(r.request().method()) && r.ok()) wrote = true; });
      await (await find(pw, c)).click({ timeout: 2_500 }); await settle(pw, 5_000, 400); if (!wrote || pw.url() !== url) return undefined;
      const after = await read(); const fresh = await again();
      // Only on a page the press did change, and only a line it left as it was.
      if (after.join('\n') === start.join('\n')) return undefined;
      return after.find((l) => start.includes(l) && !fresh.includes(l) && !(l === c.name));
    });
    if (stale) add('stale_until_reload', c.name, `After "${c.name}" the page still says "${stale.slice(0, 60)}", and says something else once it is opened again. One part of the page has not heard about the change.`, 'Work out every place that shows it from the same data.');
  });

  // Filtering from further down a list.
  const last = list.filter((c) => c.role === 'link' && /^(?:page )?\d{1,3}$/i.test(c.name)).at(-1) ?? list.find((c) => /^next\b/i.test(c.name));
  if (last) attempt('filtering from a later page', async () => {
    const none = await at(async ({ pw }) => {
      const filter = async (n: number) => {
        const s = pw.locator('select').filter({ visible: true }).first(); if (await s.count() === 0 || await s.locator('option').count() <= n) return undefined;
        const before = await text(pw); const [option] = await s.locator('option').nth(n).allInnerTexts(); await s.selectOption({ index: n }, { timeout: 2_000 }); await settle(pw, 3_000, 300);
        if (await text(pw) === before) { const c = (await controls(pw)).find((x) => x.form && !destructive(x.name)); if (c) { await (await find(pw, c)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 4_000, 300); } }
        return { option: option ?? '', empty: saysEmpty(await text(pw)) };
      };
      for (const n of [1, 2]) {
        await goTo(pw, o.state, o.seed); const first = await filter(n); if (!first) return undefined; if (first.empty) continue;
        await goTo(pw, o.state, o.seed); await (await find(pw, last)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 4_000, 300);
        const later = await filter(n); if (later?.empty) return first.option;
      }
      return undefined;
    });
    if (none) add('filter_keeps_page', none, `Filtered by "${none}" from the first page there are results, and from "${last.name}" the page says there are none. It has kept the page number and looks past the end.`, 'Go back to the first page whenever a filter changes.');
  });

  // Something to press that only a mouse can.
  attempt('what only a mouse can press', async () => {
    const hits: Spot[] = [];
    try {
      await at(async ({ pw }) => {
        const mark = () => pw.evaluate(() => {
          const CAN = 'a[href], button, input, select, textarea, summary, label, option, [tabindex]:not([tabindex^="-"]), [contenteditable], [role=option], [role=menuitem], [role=tab], [role=gridcell], th, canvas, video';
          const all = [...document.querySelectorAll<HTMLElement>('body *')].filter((e) => { const s = getComputedStyle(e); return s.cursor === 'pointer' && getComputedStyle(e.parentElement!).cursor !== 'pointer' && e.checkVisibility({ visibilityProperty: true, opacityProperty: true }) && !e.hasAttribute('tabindex') && !e.closest(CAN) && !e.querySelector(CAN) && !e.closest('[aria-hidden=true], [aria-disabled=true]') && (e.innerText.trim() || e.getAttribute('aria-label')); });
          const where = (e: Element) => { const steps: string[] = []; for (let c: Element | null = e; c && c !== document.documentElement && steps.length < 8; c = c.parentElement) { if (c.id) { steps.unshift(`#${c.id}`); break; } const like = [...c.parentElement!.children].filter((x) => x.tagName === c!.tagName); steps.unshift(c.tagName.toLowerCase() + (like.length > 1 ? `:nth-of-type(${like.indexOf(c) + 1})` : '')); } return steps.join(' > '); };
          document.querySelectorAll('[data-af-mouse]').forEach((e) => e.removeAttribute('data-af-mouse'));
          return all.map((e, i) => { e.setAttribute('data-af-mouse', String(i)); return { name: (e.getAttribute('aria-label') ?? e.innerText).replace(/\s+/g, ' ').trim().slice(0, 60), where: where(e) }; });
        });
        let now = await mark(); const first = now.slice(0, 4); let pressed = false;
        if (now.length > first.length) missing.push(`Only the first ${first.length} of ${now.length} things on ${o.state.place} that look as if a mouse can press them were pressed.`);
        for (const x of first) {
          // What a press changed is no page to try the next one on.
          if (pressed) { if (!await goTo(pw, o.state, o.seed)) throw new Error('the way to the page did not lead there again'); now = await mark(); pressed = false; }
          const i = now.findIndex((y) => y.name === x.name && y.where === x.where); if (i < 0) continue;
          const j = await judged(pw, pw.locator(`[data-af-mouse="${i}"]`)); if (j.harms || destructive(x.name)) continue;
          await pw.evaluate(() => { const w = window as unknown as { __afMoved: boolean }; w.__afMoved = false; new MutationObserver(() => { w.__afMoved = true; }).observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true }); });
          const was = pw.url(); if (!await pressJudged(pw, j, 2_000).catch(() => false)) continue; await pw.waitForTimeout(400);
          if (pw.url() !== was || await pw.evaluate(() => (window as unknown as { __afMoved?: boolean }).__afMoved !== false)) { hits.push(x); pressed = true; }
        }
      });
    } finally {
      const name = hits[0]?.name;
      if (name) observations.push({ kind: 'mouse_only', severity: UI_KINDS.mouse_only, url, control: name, confidence: 'high', detail: `"${name}" answers a click and cannot be reached with the keyboard, so nobody without a mouse can use it.${others(hits)}`, fix: 'Make it a button, or give it a role, tabindex="0" and the keys that go with it.', measured: {}, parts: partsOfAll(hits) });
    }
  });

  // A slider under a finger.
  if (about.slider) for (const viewport of [undefined, o.phone]) attempt('the slider', async () => {
    const off = await at(async ({ pw }) => {
      const s = pw.locator('[role=slider]').filter({ visible: true }).first(); await s.scrollIntoViewIfNeeded({ timeout: 2_000 });
      // The track is whatever wide thing the handle runs along.
      const b = await s.evaluate((e) => { let t: Element | null = e; const host = () => (t?.getRootNode() instanceof ShadowRoot ? (t.getRootNode() as ShadowRoot).host : null); for (let i = 0; t && t.getBoundingClientRect().width < 120 && i < 5; i++) t = t.parentElement ?? host(); const r = t!.getBoundingClientRect(); return { x: r.left, y: r.top + r.height / 2, w: r.width }; });
      const [min, max] = await s.evaluate((e) => [Number(e.getAttribute('aria-valuemin') ?? 0), Number(e.getAttribute('aria-valuemax') ?? 100)]); const read = () => s.evaluate((e) => Number(e.getAttribute('aria-valuenow')));
      const tap = async (part: number) => { const x = b.x + b.w * part; await (viewport ? pw.touchscreen.tap(x, b.y) : pw.mouse.click(x, b.y)); await pw.waitForTimeout(250); return (await read() - min!) / (max! - min!); };
      const was = (await read() - min!) / (max! - min!); const [low, high] = [await tap(0.25), await tap(0.9)]; if (low === was && high === was) return undefined;
      return Math.abs(high - 0.9) > 0.2 || Math.abs(low - 0.25) > 0.2 ? { name: await s.evaluate(nameOf), low, high } : undefined;
    }, viewport ? { viewport } : {});
    if (off) add('slider_off', off.name, `${viewport ? 'On a phone, touching' : 'Pressing'} "${off.name}" near its right hand end sets it to ${Math.round(off.high * 100)} percent and not to about 90. The handle does not go where the finger is.`, 'Measure the track as it is on the screen, with getBoundingClientRect, and not as it was drawn.', { reached: Math.round(off.high * 100) });
  });

  // To the very end of a list that can be put in order.
  if (about.drag > 2) attempt('dragging to the last place', async () => {
    const short = await at(async ({ pw }) => {
      const items = pw.locator('[draggable=true]').filter({ visible: true }); const names = () => items.evaluateAll((all) => all.map((e) => (e as HTMLElement).innerText.split('\n')[0]!.trim()));
      const was = await names(); const n = was.length; const box = await items.nth(n - 1).boundingBox(); if (!box) return undefined;
      await items.first().dragTo(items.nth(n - 1), { targetPosition: { x: box.width / 2, y: box.height * 0.85 }, timeout: 5_000 }); await settle(pw, 3_000, 300);
      const now = await names(); return now.length === n && now.join() !== was.join() && now[n - 1] === was[n - 1] && now[n - 2] === was[0] ? was[0]! : undefined;
    });
    if (short) add('cannot_drop_last', short, `"${short}", dragged onto the lower half of the last place, ends up one before it. Nothing can be dragged to the end.`, 'Decide between before and after by which half of the row the pointer is on.');
  });

  // Text chosen by dragging, let go outside.
  for (const c of list.filter((c) => c.role === 'button' && !c.form).slice(0, 5)) attempt(`the dialog "${c.name}" opens`, async () => {
    const lost = await at(async ({ pw }) => {
      const was = (await look(pw)).open; await (await find(pw, c)).click({ timeout: 2_500 }); await settle(pw, 2_500, 250); const opened = (await look(pw)).open; if (opened === was) return undefined;
      const f = pw.locator('dialog[open], [role=dialog], [role=alertdialog]').filter({ visible: true }).last().locator('input[type=text], input:not([type]), textarea').filter({ visible: true }).first(); if (await f.count() === 0) return undefined;
      await f.fill('Half a sentence', { timeout: 2_000 }); const b = await f.boundingBox(); if (!b) return undefined;
      await pw.mouse.move(b.x + Math.min(80, b.width / 2), b.y + b.height / 2); await pw.mouse.down(); await pw.mouse.move(b.x + 10, b.y + b.height / 2, { steps: 4 }); await pw.mouse.move(6, b.y + b.height / 2, { steps: 4 }); await pw.mouse.up(); await settle(pw, 2_500, 250);
      return (await look(pw)).open !== opened;
    });
    if (lost) add('lost_input', c.name, `In the dialog "${c.name}" opens, choosing text by dragging and letting go outside it closes the dialog, and what was typed is gone.`, 'Close only when the press began on the backdrop as well as ended there.');
  });

  // Three links in three tabs.
  const links = list.filter((c) => c.role === 'link' && !c.state && c.href.split('#')[0] !== url.split('#')[0]);
  if (links.length > 0) attempt('opening a link in a new tab', async () => {
    for (const c of [links[0]!, links.at(-1)!].filter((c, i, all) => all.indexOf(c) === i)) {
      const same = await at(async ({ pw }) => {
        const was = { url: pw.url(), text: await text(pw) }; const l = await find(pw, c); if (await l.evaluate((e) => (e as HTMLAnchorElement).target === '_blank')) return undefined;
        const tab = pw.context().waitForEvent('page', { timeout: 1_500 }).then((p) => p.close().then(() => true), () => false);
        await l.click({ modifiers: ['ControlOrMeta'], timeout: 2_500 }); const opened = await tab; await settle(pw, 2_500, 250);
        return !opened && (pw.url() !== was.url || await text(pw) !== was.text);
      });
      if (same) { add('new_tab_ignored', c.name, `Holding Ctrl or Command and pressing "${c.name}" replaces the page and opens no tab, so nobody can compare two of them side by side.`, 'Leave a click alone when it has a modifier key or is not the main button.'); return; }
    }
  });

  await Promise.all(jobs);
  return { observations, missing };
}
