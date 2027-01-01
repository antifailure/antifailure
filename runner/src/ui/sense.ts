// Whether a page keeps its word.
//
// A total says it is the sum of the lines above it, an arrow on a heading says
// the column is in order, "Copied" says what is on the clipboard, and "You are
// signed out" says the account is closed. None of these needs anybody to know
// what the application is for, because the page makes the claim and the page can
// be held to it. Each check here is run only where the claim is made.

import type { Page as PWPage } from 'playwright';
import { destructive } from '../explore.ts';
import { fillForm, settle } from './conditions.ts';
import { controls, find, mayEnd, type Control } from './control.ts';
import { goTo, look, place, take, type Action, type FlowState } from './map.ts';
import { probe } from './probe.ts';
import type { Watched } from './sweep.ts';
import type { OpenOptions, Reading, UIKind, UIObservation } from './types.ts';
import { UI_KINDS } from './types.ts';
import type { UseRun } from './use.ts';
import { newLines, saysRefused, saysSuccess } from './words.ts';

const LOCKED = /\b(?:too many|locked|paused|temporarily (?:blocked|disabled)|(?:wait|again in|again after) (?:\w+ ){0,3}(?:seconds?|minutes?|hours?))\b/i;
const text = (pw: PWPage) => pw.evaluate(() => document.body.innerText);

export async function sense(o: UseRun & { readonly phone?: OpenOptions['viewport'] }): Promise<Reading> {
  const observations: UIObservation[] = []; const missing: string[] = [];
  const url = o.state.url;
  const add = (kind: UIKind, control: string, detail: string, fix: string, measured: UIObservation['measured'] = {}, confidence: 'high' | 'medium' = 'high') =>
    observations.push({ kind, severity: UI_KINDS[kind], url, control, confidence, detail, fix, measured });
  const at = async <T>(act: (p: Watched) => Promise<T>, open: Parameters<UseRun['open']>[0] = {}, first?: (p: Watched) => Promise<unknown>): Promise<T | undefined> => {
    const p = await o.open(open);
    try { await first?.(p); if (!await goTo(p.pw, o.state, o.seed)) return undefined; return await act(p); } finally { await p.close(); }
  };
  const jobs: Promise<void>[] = [];
  const attempt = (what: string, act: () => Promise<unknown>) => { jobs.push((async () => { try { await act(); } catch (e) { missing.push(`Could not check ${what} on ${o.state.place}: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`); } })()); };
  const press = async (pw: PWPage, c: Pick<Control, 'name' | 'role' | 'nth'>) => { await (await find(pw, c)).click({ timeout: 3_000 }); await settle(pw, 5_000, 300); };

  const about = await at(async ({ pw }) => ({ all: (await controls(pw)).filter((c) => !c.away), ...(await claims(pw)) }));
  if (!about) return { observations, missing: [`${o.state.place} could not be reached again, so what it says was not checked.`] };
  const safe = about.all.filter((c) => !destructive(c.name));

  // A column with a heading that sorts it.
  for (const h of about.sorts.slice(0, 4)) attempt(`the order of "${h}"`, async () => {
    const bad = await at(async ({ pw }) => {
      for (let i = 0; i < 2; i++) {
        await (await headingOf(pw, h))?.click({ timeout: 3_000 }); await settle(pw, 4_000, 300);
        const cells = await columnOf(pw, h);
        const wrong = outOfOrder(cells);
        if (wrong) return wrong;
      }
      return undefined;
    });
    if (bad) add('wrong_order', h, `Sorting by "${h}" puts ${bad[0]} before ${bad[1]} before ${bad[2]}. They are being compared as words and not as amounts.`, 'Compare the numbers and not the text they are printed as.');
  });

  // What the page shows for every other choice, and not only the first.
  for (const g of about.choices.slice(0, 4)) attempt(`the other choices of "${g.label}"`, async () => {
    const seen = await at(async ({ pw, watch }) => {
      const known = new Set((await probe(pw, { touch: false })).observations.map((x) => `${x.kind}|${x.control ?? ''}`)); await watch.take(); const out: { o: UIObservation; choice: string }[] = [];
      const agree = () => pw.evaluate(() => { const m = /[$\u20ac\u00a3]\s?\d[\d,]*(?:\.\d{2})?/; const t = document.body.innerText.split('\n').findIndex((l) => /^\s*(?:order |grand )?total\b/i.test(l)); const lines = document.body.innerText.split('\n').filter(Boolean); const at = lines.findIndex((l) => /^\s*(?:order |grand )?total\b/i.test(l)); const total = t < 0 ? undefined : (m.exec(lines[at] ?? '') ?? m.exec(lines[at + 1] ?? ''))?.[0]; const b = [...document.querySelectorAll<HTMLElement>('button, input[type=submit], a')].filter((e) => e.checkVisibility()).map((e) => e.innerText || (e as HTMLInputElement).value || '').find((n) => /\b(?:pay|buy|order|checkout|subscribe|charge)\b/i.test(n) && m.test(n)); return total && b ? { total, button: b.trim(), same: m.exec(b)![0].replace(/\s/g, '') === total.replace(/\s/g, '') } : undefined; });
      const first = await agree(); let split: { total: string; button: string; choice: string } | undefined;
      for (let n = 0; n < Math.min(g.count, 6); n++) {
        if (n === g.on) continue;
        const it = pw.locator(g.select).nth(g.kind === 'list' ? 0 : n); if (await it.count() === 0) break;
        if (g.kind === 'list') await it.selectOption({ index: n }, { timeout: 2_000 }); else await it.check({ timeout: 2_000, force: true }).catch(() => undefined);
        await settle(pw, 3_000, 300); if (pw.url() !== url) break;
        const choice = await it.evaluate((e) => (e instanceof HTMLSelectElement ? e.selectedOptions[0]?.text : (e as HTMLInputElement).labels?.[0]?.innerText) ?? '');
        for (const x of [...(await probe(pw, { touch: false })).observations, ...(await watch.take()).observations]) { const k = `${x.kind}|${x.control ?? ''}`; if (known.has(k) || x.kind === 'layout_shift') continue; known.add(k); out.push({ o: x, choice: choice.trim() }); }
        const now = await agree(); if (first?.same && now && !now.same) split ??= { ...now, choice: choice.trim() };
      }
      return { out, split };
    });
    for (const x of seen?.out ?? []) observations.push({ ...x.o, url, detail: `${x.o.detail} It shows once "${x.choice.slice(0, 40)}" is chosen in "${g.label}".` });
    if (seen?.split) add('does_not_add_up', seen.split.button, `With "${seen.split.choice.slice(0, 50)}" chosen, the total says ${seen.split.total} and the button says "${seen.split.button}". They agreed before.`, 'Draw both from the same amount.');
  });

  // A list that is typed into and chosen from with the keyboard.
  if (about.combos > 0) for (let i = 0; i < Math.min(about.combos, 2); i++) attempt('choosing with the keyboard', async () => {
    const picked = await at(async ({ pw }) => {
      const box = pw.locator('input[role=combobox], [role=combobox] input').filter({ visible: true }).nth(i);
      await box.click({ timeout: 3_000 }); await box.press('ArrowDown'); await settle(pw, 3_000, 250);
      const options = await pw.locator('[role=option]').filter({ visible: true }).allInnerTexts();
      if (options.length < 3) return undefined;
      // Words from further down, so that the list is shorter than it was and
      // begins somewhere else.
      const words = options.slice(1).flatMap((x) => x.trim().split(/\s+/)).filter((w) => w.length >= 4 && !options[0]!.toLowerCase().includes(w.toLowerCase().slice(0, 4)));
      for (const w of [...new Set(words)].slice(0, 3)) {
        await box.fill(''); await box.pressSequentially(w.slice(0, 4), { delay: 20 }); await settle(pw, 3_000, 250);
        await box.press('ArrowDown'); await pw.waitForTimeout(120);
        const on = await pw.evaluate(() => { const id = document.activeElement?.getAttribute('aria-activedescendant'); const e = (id && document.getElementById(id)) || document.querySelector('[role=option][aria-selected=true]'); return (e as HTMLElement | null)?.innerText.trim() ?? ''; });
        if (!on) return undefined;
        const typed = await box.inputValue(); await box.press('Enter'); await settle(pw, 3_000, 250);
        const now = (await box.inputValue()).trim(); const said = await text(pw);
        if (now && now !== typed && !now.includes(on) && !on.includes(now) && !said.includes(on)) return { on, now, w: w.slice(0, 4) };
      }
      return undefined;
    });
    if (picked) add('picks_another', picked.on, `With "${picked.w}" typed and "${picked.on}" highlighted, Enter chooses "${picked.now}".`, 'Choose from the list as it is shown and not from the whole one.');
  });

  // What a copy button really copies.
  for (const c of safe.filter((c) => c.role === 'button' && /\bcopy\b/i.test(c.name)).slice(0, 3)) attempt(`"${c.name}"`, async () => {
    const got = await at(async ({ pw }) => {
      await pw.evaluate(() => {
        const w = window as unknown as { __afCopied: string[] }; w.__afCopied = [];
        const clip = { writeText: async (t: string) => { w.__afCopied.push(String(t)); }, write: async (items: ClipboardItem[]) => { for (const i of items) if (i.types.includes('text/plain')) w.__afCopied.push(await (await i.getType('text/plain')).text()); }, readText: async () => w.__afCopied.at(-1) ?? '' };
        Object.defineProperty(navigator, 'clipboard', { configurable: true, value: clip });
        document.addEventListener('copy', (e) => { const f = document.activeElement as HTMLInputElement; w.__afCopied.push(e.clipboardData?.getData('text/plain') || getSelection()?.toString() || f?.value?.slice(f.selectionStart ?? 0, f.selectionEnd ?? undefined) || ''); });
      });
      const before = await text(pw); await press(pw, c);
      return { copied: await pw.evaluate(() => (window as unknown as { __afCopied: string[] }).__afCopied), said: newLines(before, await text(pw)) };
    });
    if (!got) return;
    const last = got.copied.at(-1);
    if (last === undefined) { if (/\bcopied\b/i.test(got.said) && !/not copied|could not/i.test(got.said)) add('copies_wrong', c.name, `"${c.name}" says "${got.said.split('\n')[0]!.slice(0, 60)}" and puts nothing on the clipboard.`, 'Say it was copied after the copy has succeeded.'); return; }
    const why = last.trim() === '' ? 'nothing at all' : /\u2026|\.{3}$/.test(last) && !/\s/.test(last.trim()) ? 'the shortened form, with its dots' : /^(?:undefined|null|\[object \w+\])$/.test(last.trim()) ? `the word "${last.trim()}"` : undefined;
    if (why) add('copies_wrong', c.name, `"${c.name}" copies ${why}. The page says it worked, and what is pasted does not.`, 'Copy the whole value and not the text that is on the screen.');
  });

  // Links to a part of the page, with something that stays at the top of it.
  if (about.jumps.length > 0) for (const viewport of [undefined, o.phone]) attempt('the links to parts of the page', async () => {
    const under = await at(async ({ pw }) => {
      for (const hash of about.jumps.slice(0, 6)) {
        const link = pw.locator(`a[href$="${hash}"]`).filter({ visible: true }).first();
        if (await link.count() === 0) continue;
        await link.click({ timeout: 2_500 }).catch(() => undefined);
        for (let i = 0, y = -1; i < 20; i++) { const now = await pw.evaluate(() => scrollY); if (now === y) break; y = now; await pw.waitForTimeout(100); }
        const hidden = await pw.evaluate((id) => {
          const target = document.getElementById(id); if (!target) return undefined;
          const heading = /^H[1-6]$/.test(target.tagName) ? target : target.querySelector('h1, h2, h3, h4, h5, h6');
          if (!heading?.checkVisibility()) return undefined;
          const range = document.createRange(); range.selectNodeContents(heading); const r = range.getBoundingClientRect();
          const top = document.elementFromPoint(r.left + Math.min(20, r.width / 2), r.top + r.height / 2);
          let by: Element | null = top;
          while (by && !/fixed|sticky/.test(getComputedStyle(by).position)) by = by.parentElement;
          if (!by || by.contains(heading) || heading.contains(top)) return undefined;
          return { heading: (heading as HTMLElement).innerText.trim(), px: Math.round(by.getBoundingClientRect().bottom - r.top) };
        }, decodeURIComponent(hash.slice(1)));
        if (hidden) return hidden;
      }
      return undefined;
    }, viewport ? { viewport } : {});
    if (under) add('hidden_under_header', under.heading, `Following the link to "${under.heading}"${viewport ? ' on a phone' : ''} leaves its heading behind the bar that stays at the top, ${under.px}px of it.`, 'Set scroll-padding-top, or scroll-margin-top on the sections, to the height the bar has at this width.', { coveredPx: under.px });
  });

  // A total beside the lines it is the total of.
  if (about.totals) attempt('that the total adds up', async () => {
    const steps = safe.filter((c) => c.role === 'button').slice(0, 7); const first = steps.filter((c) => c.form); const rest = steps.filter((c) => !c.form);
    const orders = [...first.flatMap((a) => rest.map((b) => [a, b])), ...rest.flatMap((a) => rest.map((b) => [a, b]))].slice(0, 12) as [Control, Control][];
    for (const [a, b] of orders) {
      const broke = await at(async ({ pw }) => {
        let last = await adds(pw);
        for (const c of [a, b]) {
          const before = last;
          if (c.form) await fillForm(pw, o.seed);
          const it = await find(pw, c).catch(() => undefined); if (!it) return undefined;
          await it.click({ timeout: 2_500 }); await settle(pw, 5_000, 300);
          if (pw.url() !== url) return undefined;
          last = await adds(pw);
          // Only a sum the page has shown to be one is asked to stay one.
          if (before?.holds && last && !last.holds && last.lines === before.lines) return { by: c.name, ...last };
        }
        return undefined;
      }).catch(() => undefined);
      if (broke) { add('does_not_add_up', broke.by, `After "${a.name}" and then "${b.name}", the lines come to ${broke.sum} and the total says ${broke.total}. They agreed before.`, 'Work the total out in one place, from everything that is on the page.', { sum: broke.sum, total: broke.total }); return; }
    }
  });

  // Enter in a field presses the first button of the form that sends it.
  for (const d of about.defaults) add('enter_does_another', d.first, `Pressing Enter in this form presses "${d.first}" and not "${d.main}", because it is the first button in the form and nothing says it is not the one that sends it.`, `Give "${d.first}" type="button", or put "${d.main}" first.`);

  // Back, from a place the page drew by itself. Whether it did is only known by
  // going there, so each way has a visit of its own.
  for (const c of safe.filter((c) => c.role === 'link' && !c.state && new URL(c.href).pathname !== new URL(url).pathname).slice(0, 12).filter((_, i, all) => i === 0 || i === all.length - 1 || i === 1)) attempt(`going back from "${c.name}"`, async () => {
    const stuck = await at(async ({ pw }) => {
      await pw.evaluate(() => { (window as unknown as { __afSame: boolean }).__afSame = true; }); const was = { url: pw.url(), text: await text(pw) };
      await (await find(pw, c)).click({ timeout: 2_500 }); await pw.waitForLoadState('load').catch(() => undefined); await settle(pw, 5_000, 300);
      if (pw.url() === was.url || !await pw.evaluate(() => (window as unknown as { __afSame?: boolean }).__afSame === true)) return false;
      const there = await text(pw); await pw.goBack({ timeout: 5_000 }).catch(() => undefined); await settle(pw, 5_000, 400);
      return pw.url() === was.url && there !== was.text && await text(pw) === there;
    });
    if (stuck && !observations.some((x) => x.kind === 'back_ignored')) add('back_ignored', c.name, `After "${c.name}", the browser's Back button puts the earlier address back and leaves the page as it was, so the two no longer match.`, 'Listen for popstate and draw what the address says.');
  });

  // Back, on a page that changes its own address.
  attempt('going back', async () => {
    const r = await at(async ({ pw }) => {
      await pw.evaluate(() => { (window as unknown as { __afSame: boolean }).__afSame = true; });
      const here = new URL(pw.url()); const trail = [{ url: pw.url(), text: await text(pw), name: '' }];
      const local = safe.filter((c) => !c.form && (c.role !== 'link' || (new URL(c.href).pathname === here.pathname && new URL(c.href).search !== here.search)));
      for (const c of local.slice(0, 8)) {
        const it = await find(pw, c).catch(() => undefined); if (!it) continue;
        await it.click({ timeout: 2_500 }); await settle(pw, 5_000, 300);
        if (!await pw.evaluate(() => (window as unknown as { __afSame?: boolean }).__afSame === true)) return undefined;
        if (pw.url() !== trail.at(-1)!.url) trail.push({ url: pw.url(), text: await text(pw), name: c.name });
        if (trail.length === 3) break;
      }
      if (trail.length < 2) return undefined;
      await pw.goBack({ timeout: 5_000 }).catch(() => undefined); await settle(pw, 5_000, 400);
      const [was, last] = [trail.at(-2)!, trail.at(-1)!]; const now = await text(pw);
      return pw.url() === was.url && was.text !== last.text && now === last.text ? { was, last } : undefined;
    });
    if (r) add('back_ignored', r.last.name, `After "${r.last.name}", the browser's Back button puts the earlier address back and leaves the page as it was, so the two no longer match.`, 'Listen for popstate and draw what the address says.');
  });

  // An answer that is changed.
  for (const g of about.choices.slice(0, 3)) attempt(`changing "${g.label}"`, async () => {
    const pick = async (pw: PWPage, n: number) => { const c = pw.locator(g.select).nth(g.kind === 'list' ? 0 : n); if (g.kind === 'list') await c.selectOption({ index: n }, { timeout: 2_500 }); else await c.check({ timeout: 2_500, force: true }).catch(() => c.click({ timeout: 2_500, force: true })); await settle(pw, 4_000, 300); };
    // Words on a control that follow the choice, with an address that does not.
    const led = await at(async ({ pw }) => {
      const links = () => pw.evaluate(() => [...document.querySelectorAll<HTMLAnchorElement>('main a[href], body a[href]')].filter((a) => a.checkVisibility()).map((a) => ({ name: a.innerText.trim(), href: a.href })));
      const was = await links(); const n = g.on === g.count - 1 ? 0 : g.count - 1; await pick(pw, n); const now = await links();
      const i = now.findIndex((l, i) => was.length === now.length && was[i]!.name !== l.name && was[i]!.href === l.href && MONEY.test(l.name));
      if (i < 0) return undefined;
      const said = now[i]!; const amounts = said.name.match(new RegExp(MONEY, 'g')) ?? [];
      const old = was[i]!.name.match(new RegExp(MONEY, 'g')) ?? [];
      await pw.goto(said.href, { waitUntil: 'load' }); await settle(pw, 5_000);
      const there = await text(pw);
      return amounts.length > 0 && amounts.every((a) => !there.includes(a)) && old.some((a) => there.includes(a)) ? { name: said.name, amount: amounts[0]!, old: old.find((a) => there.includes(a))! } : undefined;
    });
    if (led) { add('choice_ignored', led.name, `The control says "${led.name}" after the choice is made, and leads to a page that says ${led.old} and never ${led.amount}.`, 'Send the choice along with the words that describe it.'); return; }
    if (!g.submit) return;
    // Sent, gone back, changed and sent again, against sent that way at once.
    const send = async (pw: PWPage, n: number) => { await pick(pw, n); const from = place(await look(pw)); await fillForm(pw, o.seed); await pick(pw, n); await press(pw, { name: g.submit!, role: 'button', nth: 0 }); return place(await look(pw)) !== from || pw.url() !== url; };
    const [first, second] = [0, g.count - 1];
    const twice = await at(async ({ pw }) => { if (!await send(pw, first)) return undefined; const a = await text(pw); await pw.goBack({ timeout: 5_000 }).catch(() => undefined); await settle(pw); if (await pw.locator(g.select).count() === 0) return undefined; if (!await send(pw, second)) return undefined; return { a, b: await text(pw) }; });
    if (!twice || twice.a !== twice.b) return;
    const once = await at(async ({ pw }) => (await send(pw, second) ? text(pw) : undefined));
    if (once && once !== twice.b) add('choice_ignored', g.submit, `The answer to "${g.label}" was changed and sent again, and the next page still shows the first one: "${newLines(once, twice.b).split('\n')[0]!.slice(0, 80)}".`, 'Work the page out from the answers as they are now, each time it is shown.');
  });

  // A limit on guessing that lives in the page and not behind it.
  if (about.guess) attempt('the limit on wrong tries', async () => {
    const name = about.guess!;
    const loose = await at(async ({ pw }) => {
      const go = async () => { await fillForm(pw, o.seed); const before = await text(pw); const it = await find(pw, { name, role: 'button' }).catch(() => undefined); if (!it) return { locked: LOCKED.test(before), said: '' }; await it.click({ timeout: 2_500 }); await settle(pw, 5_000, 300); const after = await text(pw); return { locked: LOCKED.test(after) && !LOCKED.test(start), said: newLines(before, after) }; };
      const start = await text(pw); let line = '';
      for (let i = 0; i < 6; i++) { const r = await go(); if (r.locked) { line = (await text(pw)).split('\n').find((l) => LOCKED.test(l)) ?? ''; break; } }
      if (!line) return undefined;
      await pw.goto(o.state.url, { waitUntil: 'load' }); await settle(pw);
      if (LOCKED.test(await text(pw))) return undefined;
      const r = await go();
      return !r.locked && (saysRefused(r.said) || saysSuccess(r.said) || pw.url() !== o.state.url) ? line : undefined;
    });
    if (loose) add('limit_only_on_page', name, `After several wrong tries the page says "${loose.trim().slice(0, 90)}", and opening it again takes the next guess at once. The limit is only on the screen.`, 'Count the tries on the server and refuse there.');
  });

  // The page a minute and a half later, with a sentence half written.
  if (about.fields > 0) attempt('a page left open', async () => {
    const lost = await at(async ({ pw }) => {
      const boxes = pw.locator('textarea, input:not([type]), input[type=text], input[type=email], input[type=tel]').filter({ visible: true });
      const names: string[] = [];
      for (let i = 0, n = Math.min(await boxes.count(), 4); i < n; i++) { const b = boxes.nth(i); if (!await b.isEditable().catch(() => false) || await b.inputValue() !== '') continue; await b.fill('Half a sentence'); names.push(await b.evaluate((e: HTMLInputElement) => (e.labels?.[0]?.textContent ?? e.getAttribute('aria-label') ?? e.placeholder ?? e.name ?? 'a field').trim())); }
      if (names.length === 0) return undefined;
      const held = () => pw.evaluate(() => [...document.querySelectorAll<HTMLInputElement>('textarea, input')].filter((e) => e.value === 'Half a sentence').length);
      const had = await held(); const was = pw.url();
      // Thirty seconds at a time, with real time in between for the answers.
      for (let i = 0; i < 3; i++) { await pw.clock.runFor(31_000); await pw.waitForTimeout(500); }
      return had > 0 && pw.url() === was && await held() < had ? names[0] : undefined;
    }, {}, (p) => p.pw.clock.install());
    if (lost) add('lost_input', lost, `Something half written in "${lost}" is wiped by the page itself within a minute and a half, with nothing pressed.`, 'Draw what is new without drawing the field again.', { waitedMs: 93_000 });
  });

  // A message that goes by itself, and a second one while it is still there.
  const kin = (x: string) => x.replace(/[:"\u201c].*$/, '').replace(/\d+/g, '#').trim();
  for (const c of [...new Map(safe.filter((c) => c.role === 'button' && !c.form).map((c) => [kin(c.name), c])).values()].slice(0, 4)) attempt(`how long "${c.name}" is answered`, async () => {
    const life = await at(async ({ pw }) => {
      await sayings(pw); await (await find(pw, c)).click({ timeout: 3_000 }); await pw.waitForTimeout(700);
      if (pw.url() !== url || await said(pw).then((s) => s.length === 0)) return undefined;
      for (let i = 0; i < 12; i++) await pw.clock.runFor(5_000);
      const gone = (await said(pw)).find((s) => s.gone !== undefined && s.gone - s.at > 3_500);
      return gone ? { text: gone.text, ms: gone.gone! - gone.at } : undefined;
    }, {}, (p) => p.pw.clock.install());
    if (!life) return;
    const cut = await at(async ({ pw }) => {
      await sayings(pw); await (await find(pw, c)).click({ timeout: 3_000 }); await pw.waitForTimeout(700);
      await pw.clock.runFor(Math.round(life.ms * 0.9) - 700);
      const next = (await controls(pw)).find((x) => x.role === c.role && kin(x.name) === kin(c.name)); if (!next) return undefined;
      await (await find(pw, next)).click({ timeout: 3_000 }); await pw.waitForTimeout(700);
      if (!(await text(pw)).includes(life.text)) return undefined;
      const from = await pw.evaluate(() => performance.now());
      for (let i = 0; i < 12; i++) { await pw.clock.runFor(Math.max(200, Math.round(life.ms / 12))); if (!(await text(pw)).includes(life.text)) return Math.round(await pw.evaluate(() => performance.now()) - from); }
      return undefined;
    }, {}, (p) => p.pw.clock.install());
    if (cut !== undefined && cut < life.ms * 0.5) add('message_too_brief', c.name, `"${life.text.slice(0, 80)}" stays for ${Math.round(life.ms / 1000)} seconds, and when "${c.name}" is used again while it is up, the new one goes after ${Math.max(1, Math.round(cut / 1000))}. The first timer takes away the second message.`, 'Stop the earlier timer before starting another.', { shownMs: cut, usualMs: life.ms });
  });

  await Promise.all(jobs);
  return { observations, missing };
}

/** signOutHolds signs out and asks for the same address again. It runs after
 *  everything else, because it ends the session everything else is using. */
export async function signOutHolds(o: { readonly open: () => Promise<Watched>; readonly state: FlowState; readonly name: string; readonly seed: string }): Promise<Reading> {
  let p: Watched | undefined;
  try {
    p = await o.open(); const { pw } = p;
    if (!await goTo(pw, o.state, o.seed)) return { observations: [], missing: [`${o.state.place} could not be reached again, so signing out was not tried.`] };
    const [was, before] = [pw.url(), await text(pw)];
    // A sentence half written, which belongs to whoever is signing out.
    const draft = `draft ${o.seed} 7319`; const box = pw.locator('textarea, input[type=text], input:not([type])').filter({ visible: true }).first();
    if (await box.count() > 0) { await box.fill(draft, { timeout: 2_000 }).catch(() => undefined); await pw.waitForTimeout(1_200); }
    const out: Action = { kind: 'press', name: o.name, nth: 0 };
    const c = (await controls(pw)).find((x) => x.name === o.name); if (!c) return { observations: [], missing: [] };
    await mayEnd(pw); await take(pw, { ...out, role: c.role }, o.seed);
    if (await text(pw) === before) return { observations: [], missing: [`"${o.name}" on ${o.state.place} did not lead anywhere, so what is left open after it was not checked.`] };
    // Under a key with somebody's name or number in it, it is that person's and
    // waits for them. Under one plain word it waits for whoever is next.
    const keys = await pw.evaluate((d) => [localStorage, sessionStorage].flatMap((s) => Object.entries({ ...s }).filter(([, v]) => String(v).includes(d)).map(([k]) => k)), draft).catch(() => [] as string[]);
    const left = keys.some((k) => /^[a-z]+$/i.test(k));
    const behind: UIObservation[] = left ? [{ kind: 'left_behind', severity: UI_KINDS.left_behind, url: was, control: o.name, confidence: 'high', detail: `What was half written is still in the browser after "${o.name}", under a name that is not the person's, so whoever signs in next is shown it.`, fix: 'Clear what the browser keeps when somebody signs out, or keep it under their own account.', measured: {} }] : [];
    await pw.goto(was, { waitUntil: 'load', timeout: 20_000 }); await settle(pw);
    const after = await text(pw);
    if (new URL(pw.url()).pathname !== new URL(was).pathname || newLines(after, before) !== '' || !(await controls(pw)).some((x) => x.name === o.name)) return { observations: behind, missing: [] };
    return { missing: [], observations: [...behind, { kind: 'still_signed_in', severity: UI_KINDS.still_signed_in, url: was, control: o.name, confidence: 'high', detail: `After "${o.name}", opening the same address again shows everything it showed before. The next person at this computer is signed in as the last one.`, fix: 'End the session on the server and clear its cookie, and not only change the page.', measured: {} }] };
  } catch (e) { return { observations: [], missing: [`Signing out could not be tried: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`] }; } finally { await p?.close(); }
}

const MONEY = /[$\u20ac\u00a3]\s?\d[\d,]*(?:\.\d{2})?/;

/** claims reads what a page says about itself that can be checked. */
async function claims(pw: PWPage) {
  return pw.evaluate(() => {
    const w = window as unknown as { __af: { name(e: Element): string } };
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true });
    const sorts = [...document.querySelectorAll('th, [role=columnheader]')].filter((h) => vis(h) && (h.hasAttribute('aria-sort') || h.querySelector('button, a, [role=button]') || getComputedStyle(h).cursor === 'pointer')).map((h) => (h as HTMLElement).innerText.trim()).filter(Boolean);
    const jumps = [...document.querySelectorAll<HTMLAnchorElement>('a[href*="#"]')].filter((a) => vis(a) && a.hash.length > 1 && a.pathname === location.pathname && a.getBoundingClientRect().bottom + scrollY > 1 && document.getElementById(decodeURIComponent(a.hash.slice(1)))).map((a) => a.hash);
    const SEND = 'button:not([type=button]):not([type=reset]), input[type=submit], input[type=image]';
    const defaults = [...document.forms].filter(vis).flatMap((f) => {
      if (!f.querySelector('input:not([type=checkbox]):not([type=radio]):not([type=hidden]):not([type=submit]):not([type=button]):not([type=file])')) return [];
      const send = [...f.querySelectorAll<HTMLButtonElement>(SEND)].filter((b) => !b.disabled);
      const [first, main] = [send[0], send.findLast((b) => b.getAttribute('type') === 'submit')];
      if (!first || !main || first === main || first.getAttribute('type') === 'submit') return [];
      return [{ first: w.__af.name(first) || 'a button with no name', main: w.__af.name(main) }];
    });
    const groups = new Map<string, HTMLInputElement[]>();
    for (const r of document.querySelectorAll<HTMLInputElement>('input[type=radio]')) if (r.name && vis(r.labels?.[0] ?? r)) groups.set(r.name, [...(groups.get(r.name) ?? []), r]);
    const sendOf = (f: HTMLFormElement | null) => { const b = f && [...f.querySelectorAll<HTMLButtonElement>(SEND)].filter(vis).at(-1); return b ? w.__af.name(b) : ''; };
    const choices = [...[...groups].filter(([, all]) => all.length > 1).map(([name, all]) => ({ kind: 'radio' as const, select: `input[type=radio][name="${CSS.escape(name)}"]`, count: all.length, on: all.findIndex((r) => r.checked), label: (all[0]!.closest('fieldset')?.querySelector('legend')?.textContent ?? all.map((r) => r.labels?.[0]?.innerText.trim()).join(' or ')).trim().slice(0, 60), submit: sendOf(all[0]!.form) })),
      ...[...document.querySelectorAll('select')].filter((s) => vis(s) && s.options.length > 1 && (s.name || s.id)).map((s) => ({ kind: 'list' as const, select: s.id ? `#${CSS.escape(s.id)}` : `select[name="${CSS.escape(s.name)}"]`, count: s.options.length, on: s.selectedIndex, label: (s.labels?.[0]?.innerText ?? s.name).trim().slice(0, 60), submit: sendOf(s.form) }))];
    const secret = [...document.querySelectorAll<HTMLInputElement>('input[type=password], input[autocomplete=one-time-code]')].find((e) => vis(e) && e.form && e.form.querySelectorAll('input[type=password]').length < 2 && e.autocomplete !== 'new-password');
    const fields = [...document.querySelectorAll<HTMLInputElement>('textarea, input:not([type]), input[type=text], input[type=email], input[type=tel]')].filter((e) => vis(e) && !e.disabled && !e.readOnly).length;
    return { sorts: [...new Set(sorts)], combos: [...document.querySelectorAll('input[role=combobox], [role=combobox] input')].filter(vis).length, jumps: [...new Set(jumps)], defaults, choices, guess: secret ? sendOf(secret.form) : '', fields, totals: /^\s*(?:(?:order|grand|basket|cart|sub)[ -]?)?total\b/im.test(document.body.innerText) && /[$\u20ac\u00a3]\s?\d/.test(document.body.innerText) };
  });
}

async function headingOf(pw: PWPage, name: string) {
  const mark = `h${Date.now()}${Math.random()}`;
  const ok = await pw.evaluate(({ name, mark }) => { const h = [...document.querySelectorAll('th, [role=columnheader]')].find((h) => (h as HTMLElement).innerText.trim() === name); (h?.querySelector('button, a, [role=button]') ?? h)?.setAttribute('data-af-at', mark); return !!h; }, { name, mark });
  return ok ? pw.locator(`[data-af-at="${mark}"]`) : undefined;
}
async function columnOf(pw: PWPage, name: string): Promise<string[]> {
  return pw.evaluate((name) => {
    const h = [...document.querySelectorAll('th, [role=columnheader]')].find((h) => (h as HTMLElement).innerText.trim() === name);
    const table = h?.closest('table, [role=table], [role=grid]'); if (!h || !table) return [];
    const i = [...h.parentElement!.children].indexOf(h);
    return [...table.querySelectorAll('tbody tr, [role=row]')].filter((r) => !r.contains(h) && r.checkVisibility()).map((r) => (r.children[i] as HTMLElement | undefined)?.innerText.trim() ?? '').filter(Boolean);
  }, name);
}

/** outOfOrder is three neighbours that show a column of amounts is in neither
 *  order, or nothing when it is in one, or is not a column of amounts. */
export function outOfOrder(cells: readonly string[]): [string, string, string] | undefined {
  if (cells.length < 3) return undefined;
  const value = (c: string): number | undefined => {
    const n = /^[^\d-]{0,4}(-?\d[\d,]*(?:\.\d+)?)\s*(?:%|[a-z]{1,6})?$/i.exec(c.trim());
    return n ? Number(n[1]!.replace(/,/g, '')) : undefined;
  };
  const all = cells.map(value);
  if (all.some((v) => v === undefined || Number.isNaN(v))) return undefined;
  const v = all as number[];
  const [up, down] = [v.every((x, i) => i === 0 || v[i - 1]! <= x), v.every((x, i) => i === 0 || v[i - 1]! >= x)];
  if (up || down) return undefined;
  // Only when it is in the order of its words has it been sorted, and wrongly.
  const words = [...cells].sort((a, b) => a.localeCompare(b)); const plain = [...cells].sort();
  const same = (o: readonly string[]) => o.every((c, i) => c === cells[i]) || [...o].reverse().every((c, i) => c === cells[i]);
  if (!same(words) && !same(plain)) return undefined;
  for (let i = 2; i < v.length; i++) if ((v[i - 1]! - v[i - 2]!) * (v[i]! - v[i - 1]!) < 0) return [cells[i - 2]!, cells[i - 1]!, cells[i]!];
  return undefined;
}

/** adds is whether the lines beside a total come to it. */
async function adds(pw: PWPage): Promise<{ holds: boolean; sum: string; total: string; lines: string } | undefined> {
  return pw.evaluate(() => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true });
    const amount = (t: string) => { const m = /^\s*([-\u2212\u2013]?)\s*(?:[$\u20ac\u00a3]|[A-Z]{3})?\s*([-\u2212\u2013]?)\s*(\d[\d,]*(?:\.\d+)?)\s*$/.exec(t); return m ? Number(m[3]!.replace(/,/g, '')) * (m[1] || m[2] ? -1 : 1) : undefined; };
    for (const box of document.querySelectorAll('dl, table, ul, [class*=summary i], [class*=total i]')) {
      if (!vis(box)) continue;
      const rows: { label: string; value: number; shown: string }[] = [];
      const put = (label: Element | null | undefined, value: Element | null | undefined) => { if (!label || !value || !vis(label) || !vis(value)) return; const shown = (value as HTMLElement).innerText.trim(); const n = amount(shown); if (n !== undefined) rows.push({ label: (label as HTMLElement).innerText.trim(), value: n, shown }); };
      if (box.tagName === 'DL') for (const dt of box.querySelectorAll('dt')) put(dt, dt.nextElementSibling);
      else if (box.tagName === 'TABLE') for (const tr of box.querySelectorAll('tr')) put(tr.children[0], tr.children[tr.children.length - 1]);
      else for (const r of box.children) put(r.children[0], r.children[r.children.length - 1]);
      const t = rows.findIndex((r) => /^(?:(?:order|grand|basket|cart)[ -]?)?total\b/i.test(r.label));
      if (t < 1) continue;
      const above = rows.slice(0, t); const sub = above.findLastIndex((r) => /^sub-?total\b/i.test(r.label));
      const sum = above.slice(Math.max(0, sub)).reduce((a, r) => a + r.value, 0); const total = rows[t]!;
      return { holds: Math.abs(sum - total.value) < 0.006, sum: sum.toFixed(2), total: total.shown, lines: above.map((r) => r.label).join('|') };
    }
    return undefined;
  });
}

interface Said { text: string; at: number; gone?: number }
/** sayings notes each line that appears and when it goes, by the page's clock. */
async function sayings(pw: PWPage): Promise<void> {
  await pw.evaluate(() => {
    const w = window as unknown as { __afLines: Said[] }; w.__afLines = [];
    const had = new Set(document.body.innerText.split('\n').map((l) => l.trim()));
    new MutationObserver(() => {
      const lines = document.body.innerText.split('\n').map((l) => l.trim()).filter((l) => l && !had.has(l));
      for (const l of lines) if (!w.__afLines.some((s) => s.text === l && s.gone === undefined)) w.__afLines.push({ text: l, at: performance.now() });
      for (const s of w.__afLines) if (s.gone === undefined && !lines.includes(s.text)) s.gone = performance.now();
    }).observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true });
  });
}
const said = (pw: PWPage) => pw.evaluate(() => (window as unknown as { __afLines?: Said[] }).__afLines ?? []);
