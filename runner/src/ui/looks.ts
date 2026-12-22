// Small things a careful designer would send back.
//
// Almost none of these stops anybody, so they are advice and cannot fail a
// check. The one exception is a word broken in the middle. They are here because each can be measured: a button whose two words
// are on two lines, a row that is three pixels out of line with the five around
// it, a colour that is almost one of the project's own. What is a matter of
// taste and cannot be measured is left to people.

import type { Page as PWPage } from 'playwright';
import { UI_KINDS, type Reading, type UIKind } from './types.ts';

interface Seen { readonly kind: UIKind; readonly name: string; readonly n: Record<string, string | number> }

function inPage(o: { readonly touch: boolean }): Seen[] {
  const out: Seen[] = []; const once = new Set<string>();
  const push = (kind: UIKind, name: string, n: Seen['n']) => { if (!once.has(kind)) { once.add(kind); out.push({ kind, name: name.replace(/\s+/g, ' ').trim().slice(0, 80), n }); } };
  const css = (e: Element) => getComputedStyle(e);
  const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true }) && !e.closest('[aria-hidden=true]');
  const says = (e: Element) => (e as HTMLElement).innerText ?? '';

  // A short label broken over two lines.
  for (const b of document.querySelectorAll<HTMLElement>('button, a[role=button], [role=button]')) {
    const words = says(b).trim();
    if (!vis(b) || b.children.length > 0 || words === '' || words.length > 24 || words.includes('\n')) continue;
    const r = document.createRange(); r.selectNodeContents(b);
    const lines = new Set([...r.getClientRects()].filter((q) => q.width > 1).map((q) => Math.round(q.top)));
    if (lines.size > 1) push('button_wraps', words, { lines: lines.size, ...(/\s/.test(words) ? {} : { split: 'one word' }) });
  }

  // Letters that are small and thin at once.
  const text = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n = text.nextNode(), i = 0; n && i < 3000; n = text.nextNode(), i++) {
    const e = n.parentElement;
    if (!e || !/\p{L}{3}/u.test(n.nodeValue ?? '') || e.closest('script, style, noscript') || !vis(e)) continue;
    const s = css(e); const size = parseFloat(s.fontSize); const weight = Number(s.fontWeight);
    if (size < 14 && weight < 400) push('thin_small_text', n.nodeValue!, { sizePx: Math.round(size * 10) / 10, weight });
  }

  // One of a run of like things that is a few pixels out of line with the rest.
  for (const parent of document.querySelectorAll('main, section, form, ul, ol, div, nav, dl')) {
    if (parent.children.length < 4 || parent.children.length > 60 || !vis(parent)) continue;
    const same = new Map<string, Element[]>();
    for (const c of parent.children) if (vis(c) && css(c).position === 'static' && css(c).transform === 'none' && css(c).display !== 'inline' && css(c).textAlign !== 'center') same.set(c.tagName, [...(same.get(c.tagName) ?? []), c]);
    for (const all of same.values()) {
      if (all.length < 4) continue;
      const box = all.map((e) => e.getBoundingClientRect());
      if (!box.every((b, i) => i === 0 || b.top >= box[i - 1]!.bottom - 1)) continue;
      const lefts = box.map((b) => Math.round(b.left * 2) / 2); const usual = lefts.toSorted((a, b) => lefts.filter((x) => x === b).length - lefts.filter((x) => x === a).length)[0]!;
      const off = lefts.map((x, i) => ({ i, by: Math.abs(x - usual) })).filter((x) => x.by > 0);
      if (off.length === 1 && off[0]!.by >= 1.5 && off[0]!.by <= 6) push('out_of_line', says(all[off[0]!.i]!) || all[0]!.tagName.toLowerCase(), { offPx: off[0]!.by, besides: all.length - 1 });
    }
  }

  // An animation that makes the browser lay the page out again on every frame.
  const LAYOUT = ['width', 'height', 'top', 'left', 'right', 'bottom', 'margin', 'marginTop', 'marginLeft', 'marginRight', 'marginBottom', 'padding', 'paddingTop', 'paddingLeft', 'fontSize', 'inset'];
  for (const a of document.getAnimations()) {
    if (!(a.effect instanceof KeyframeEffect) || !a.effect.target || !vis(a.effect.target)) continue;
    const moves = [...new Set(a.effect.getKeyframes().flatMap((k) => Object.keys(k)).filter((k) => LAYOUT.includes(k)))];
    if (moves.length > 0) push('animates_layout', says(a.effect.target) || a.effect.target.tagName.toLowerCase(), { property: moves.join(', ') });
  }

  // A colour a hair away from one the project named.
  const canvas = document.createElement('canvas'); canvas.width = canvas.height = 1; const ctx = canvas.getContext('2d', { willReadFrequently: true })!;
  const rgb = (c: string): number[] | undefined => { ctx.clearRect(0, 0, 1, 1); ctx.fillStyle = '#010203'; ctx.fillStyle = c; if (ctx.fillStyle === '#010203') return undefined; ctx.fillRect(0, 0, 1, 1); const d = ctx.getImageData(0, 0, 1, 1).data; return d[3] === 255 ? [d[0]!, d[1]!, d[2]!] : undefined; };
  const root = css(document.documentElement); const tokens = new Map<string, number[]>();
  for (const name of [...root].filter((n) => n.startsWith('--')).slice(0, 400)) { const v = root.getPropertyValue(name).trim(); if (/^(?:#|rgb|hsl|oklch|oklab|lab|lch|color\()/i.test(v)) { const c = rgb(v); if (c) tokens.set(name, c); } }
  if (tokens.size >= 5) for (const e of document.querySelectorAll('button, a[href], input, h1, h2, h3')) {
    if (!vis(e)) continue;
    const c = rgb(css(e).color); const b = rgb(css(e).backgroundColor);
    for (const [what, v] of [['text', c], ['background', b]] as const) {
      if (!v) continue;
      const near = [...tokens].map(([name, t]) => ({ name, d: Math.hypot(t[0]! - v[0]!, t[1]! - v[1]!, t[2]! - v[2]!) })).sort((x, y) => x.d - y.d)[0]!;
      if (near.d > 0 && near.d <= 10) push('almost_a_token', says(e) || e.tagName.toLowerCase(), { part: what, colour: `rgb(${v.join(' ')})`, token: near.name });
    }
  }

  // A full screen measured with the browser's bars out of the way, with
  // something to press at the bottom of it, which is under them.
  if (o.touch) for (const sheet of document.styleSheets) {
    let rules: CSSRuleList; try { rules = sheet.cssRules; } catch { continue; }
    const each = (list: CSSRuleList) => { for (const r of list) {
      if (r instanceof CSSMediaRule) { if (matchMedia(r.conditionText).matches) each(r.cssRules); continue; }
      if (!(r instanceof CSSStyleRule)) continue;
      const h = r.style.height || r.style.minHeight;
      if (!/^100vh$/.test(h) || !r.selectorText) continue;
      for (const e of document.querySelectorAll(r.selectorText)) {
        if (!vis(e) || /[sd]vh/.test(r.cssText)) continue;
        const box = e.getBoundingClientRect(); if (Math.abs(box.height - innerHeight) > 2) continue;
        const low = [...e.querySelectorAll('button, a[href], input')].find((c) => vis(c) && box.bottom - c.getBoundingClientRect().bottom < 60 && box.bottom - c.getBoundingClientRect().bottom >= 0);
        if (low) push('under_browser_bar', says(low) || 'a control', { rule: r.selectorText.slice(0, 80) });
      }
    } };
    each(rules);
  }
  return out;
}

const SAY: Partial<Record<UIKind, (s: Seen) => [string, string]>> = {
  button_wraps: (s) => [s.n['split'] ? `The one word on the button "${s.name}" is broken in the middle, over ${s.n['lines']} lines.` : `The button "${s.name}" breaks over ${s.n['lines']} lines.`, 'Give it room, or white-space: nowrap.'],
  thin_small_text: (s) => [`"${s.name}" is ${s.n['sizePx']}px at weight ${s.n['weight']}, which is small and thin at once.`, 'Use at least the regular weight below 14px.'],
  out_of_line: (s) => [`"${s.name}" starts ${s.n['offPx']}px out of line with the ${s.n['besides']} things like it above and below.`, 'Start it where the others start.'],
  animates_layout: (s) => [`"${s.name}" animates ${s.n['property']}, which lays the page out again on every frame and stutters on slower devices.`, 'Animate transform or opacity.'],
  almost_a_token: (s) => [`The ${s.n['part']} of "${s.name}" is ${s.n['colour']}, a hair away from the project's own ${s.n['token']}.`, `Use var(${s.n['token']}).`],
  under_browser_bar: (s) => [`"${s.name}" is at the bottom of a box that is 100vh tall, so on a phone it opens underneath the browser's own bar.`, 'Use 100svh or 100dvh.'],
};

export async function looks(pw: PWPage, o: { readonly touch: boolean }): Promise<Reading> {
  const url = pw.url();
  return { missing: [], observations: (await pw.evaluate(inPage, o)).map((s) => { const [detail, fix] = SAY[s.kind]!(s); return { kind: s.kind, severity: s.n['split'] ? 'defect' as const : UI_KINDS[s.kind], url, control: s.name, confidence: 'high' as const, detail, fix, measured: s.n }; }) };
}

/** preview is what a shared link looks like, for a page that has said it is
 *  meant to be shared. One that never mentions it is left alone, because most
 *  screens of an application are seen by nobody who is not signed in. */
export async function preview(pw: PWPage): Promise<Reading> {
  const url = pw.url();
  const said = await pw.evaluate(() => { const of = (n: string) => document.querySelector<HTMLMetaElement>(`meta[property="${n}"], meta[name="${n}"]`)?.content.trim() ?? ''; return { shared: !!document.querySelector('meta[property^="og:"], meta[name^="twitter:"]'), title: of('og:title') || of('twitter:title') || document.title.trim(), about: of('og:description') || of('twitter:description') || of('description'), image: of('og:image') || of('twitter:image') }; });
  if (!said.shared) return { observations: [], missing: [] };
  const gone: string[] = [];
  if (!said.title) gone.push('no title');
  if (!said.about) gone.push('no description');
  if (!said.image) gone.push('no image');
  else if (!/^https?:\/\//.test(said.image)) gone.push('an image whose address is not a whole one, which most places will not load');
  // Only our own is asked for. Another host is not this run's to call.
  else if (new URL(said.image).pathname && new URL(said.image).origin === new URL(url).origin) { const r = await pw.evaluate((u) => fetch(u, { signal: AbortSignal.timeout(8_000) }).then((r) => ({ ok: r.ok && /^image\//.test(r.headers.get('content-type') ?? ''), status: r.status }), () => undefined), said.image); if (!r?.ok) gone.push(`an image that answers ${r ? r.status : 'nothing'}`); }
  return { missing: [], observations: gone.length === 0 ? [] : [{ kind: 'poor_preview', severity: UI_KINDS.poor_preview, url, control: 'link preview', confidence: 'high', detail: `A link to this page, shared somewhere, shows ${gone.join(', ')}.`, fix: 'Set og:title, og:description and og:image, with the whole address of the image.', measured: { missing: gone.length } }] };
}
