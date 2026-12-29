// What a page looks like, measured rather than read.
//
// A check that asks whether words are present passes a page whose words are cut
// in half, printed over each other, the colour of the background, or under
// something that swallows every click. Everything here asks the browser where
// things actually are.

import type { Page as PWPage } from 'playwright';
import { UI_KINDS, type Reading, type Severity, type UIKind, type UIObservation } from './types.ts';
import { alikeOnPage, same } from './asked.ts';
import { placeholderIn, rawErrorIn } from './leak.ts';
import { howMany, others, partsOfAll, type Spot } from './spots.ts';

/** One problem as the page reported it. where is a CSS path, so the same
 *  element can be recognised after its text has changed. */
export interface RawProblem {
  readonly kind: UIKind;
  readonly name: string;
  readonly where: string;
  readonly other?: string;
  readonly severity?: Severity;
  /** parts are what else the problem stands for. See UIObservation. */
  readonly parts?: readonly string[];
  /** all are the things a problem stands for when it names only the first. */
  readonly all?: readonly Spot[];
  readonly n: Readonly<Record<string, number | string>>;
}
interface RawPage {
  readonly problems: readonly RawProblem[];
  /** el is the same number for two texts of one element. */
  readonly texts: readonly { readonly text: string; readonly where: string; readonly el: number }[];
  /** controls are there when one of them has a problem that is counted. */
  readonly controls: readonly Spot[];
  readonly unmeasuredContrast: number;
  readonly skippedMoving: number;
  readonly truncatedLists: readonly string[];
}

/** inPage runs in the browser and must stay self contained. */
function inPage(o: { readonly touch: boolean; readonly geometryOnly: boolean }): RawPage {
  const problems: RawProblem[] = [];
  const lists: string[] = [];
  let unmeasuredContrast = 0;
  let skippedMoving = 0;
  const home = { x: scrollX, y: scrollY };
  const css = (e: Element) => getComputedStyle(e);
  const short = (s: string) => s.replace(/\s+/g, ' ').trim().slice(0, 80);
  const where = (e: Element): string => {
    const parts: string[] = [];
    for (let c: Element | null = e; c && c !== document.documentElement && parts.length < 8; c = c.parentElement) {
      if (c.id) { parts.unshift(`#${c.id}`); break; }
      const same = c.parentElement ? [...c.parentElement.children].filter((s) => s.tagName === c!.tagName) : [c];
      parts.unshift(c.tagName.toLowerCase() + (same.length > 1 ? `:nth-of-type(${same.indexOf(c) + 1})` : ''));
    }
    return parts.join(' > ');
  };
  const nameOf = (e: Element): string => {
    const by = e.getAttribute('aria-labelledby')?.split(/\s+/)
      .map((id) => document.getElementById(id)?.textContent ?? '').join(' ');
    const labels = (e as HTMLInputElement).labels;
    return short(by || e.getAttribute('aria-label') || (labels?.length ? labels[0]!.textContent ?? '' : '')
      || (e as HTMLElement).innerText || e.textContent || e.getAttribute('title')
      || e.querySelector('img[alt]')?.getAttribute('alt') || e.querySelector('svg title')?.textContent
      || e.getAttribute('alt') || e.getAttribute('placeholder')
      || (e instanceof HTMLInputElement && /^(submit|button|reset)$/.test(e.type) ? e.value || e.type : '') || '');
  };
  const shown = (e: Element): boolean => {
    if (!e.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) return false;
    if (e.closest('[aria-hidden="true"], [inert]')) return false;
    // The usual ways of hiding text from the eye and not from a screen reader.
    for (let c: Element | null = e; c; c = c.parentElement) {
      const s = css(c);
      if (s.clip !== 'auto' && s.position === 'absolute') return false;
      if (/inset\((?:50|100)%/.test(s.clipPath)) return false;
      const r = c.getBoundingClientRect();
      if (s.overflow !== 'visible' && r.width <= 1 && r.height <= 1) return false;
    }
    return true;
  };
  // A box that hides what does not fit can still be scrolled by a script, and
  // scrollIntoView does. Nobody using the page can, so those are put back and
  // only what a wheel or a finger moves is used to bring something into view.
  const locked = (s: string) => /hidden|clip/.test(s);
  const still = locked(css(document.documentElement).overflowY) || (css(document.documentElement).overflowY === 'visible' && locked(css(document.body).overflowY));
  const bring = (e: Element) => {
    const held: { c: Element; x: number; y: number; sx: boolean; sy: boolean }[] = [];
    for (let c = e.parentElement; c && c !== document.body && c !== document.documentElement; c = c.parentElement) {
      const s = css(c); const [sx, sy] = [locked(s.overflowX), locked(s.overflowY)];
      if (sx || sy) held.push({ c, x: c.scrollLeft, y: c.scrollTop, sx, sy });
    }
    const y = scrollY;
    e.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' });
    let moved = false;
    for (const h of held) {
      if (h.sx && h.c.scrollLeft !== h.x) { h.c.scrollLeft = h.x; moved = true; }
      if (h.sy && h.c.scrollTop !== h.y) { h.c.scrollTop = h.y; moved = true; }
    }
    if (still) scrollTo({ left: scrollX, top: y, behavior: 'instant' });
    else if (moved) { const r = e.getBoundingClientRect(); if (r.top < 0 || r.bottom > innerHeight) scrollBy({ top: r.top + r.height / 2 - innerHeight / 2, behavior: 'instant' }); }
  };
  /** open is the part of the window an element can show in, now. */
  const open = (el: Element) => {
    const w = { l: 0, t: 0, r: innerWidth, b: innerHeight }; let holder: Element | undefined;
    let position = css(el).position;
    for (let c = position === 'fixed' ? null : el.parentElement; c && c !== document.body && c !== document.documentElement; c = c.parentElement) {
      const s = css(c); const b = c.getBoundingClientRect();
      if (!(position === 'absolute' && s.position === 'static' && s.transform === 'none') && s.display !== 'inline') {
        if (s.overflowX !== 'visible') { w.l = Math.max(w.l, b.left); w.r = Math.min(w.r, b.right); }
        if (s.overflowY !== 'visible') { w.t = Math.max(w.t, b.top); w.b = Math.min(w.b, b.bottom); }
        if (locked(s.overflowX) || locked(s.overflowY)) holder ??= c;
        if (s.position !== 'static') position = s.position;
      }
      if (s.position === 'fixed') { holder ??= c; break; }
    }
    return { ...w, holder };
  };
  // The page as a whole is not called by its text. One changed sentence would make the
  // same problem of the target branch another one, and this one new.
  const push = (kind: UIKind, e: Element, n: RawProblem['n'], more: Partial<RawProblem> = {}) =>
    problems.push({ kind, name: (e === document.body ? '' : nameOf(e)) || e.tagName.toLowerCase(), where: where(e), n, ...more });

  // Every visible run of text, with the boxes its lines really occupy.
  const runs: { node: Text; el: Element; rects: DOMRect[] }[] = [];
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!node.nodeValue?.trim()) continue;
    const el = node.parentElement;
    if (!el || el.closest('script, style, noscript, template, option') || !shown(el)) continue;
    if (runs.length >= 3000) { lists.push('text past the first 3000 runs'); break; }
    const range = document.createRange();
    range.selectNodeContents(node);
    const rects = [...range.getClientRects()].filter((r) => r.width > 1 && r.height > 1);
    if (rects.length) runs.push({ node: node as Text, el, rects });
  }

  // Sideways scrolling, and the element responsible for it.
  const root = document.documentElement;
  if (root.scrollWidth > root.clientWidth + 1) {
    let worst: Element | undefined;
    let edge = root.clientWidth + 1;
    for (const e of document.body.querySelectorAll('*')) {
      const right = e.getBoundingClientRect().right + scrollX;
      if (right <= edge || !e.checkVisibility()) continue;
      let held = false;
      for (let c = e.parentElement; c && c !== document.body; c = c.parentElement) {
        if (css(c).overflowX !== 'visible') { held = true; break; }
      }
      if (!held) { worst = e; edge = right; }
    }
    const wide = root.scrollWidth;
    // The machine this runs on rarely has the reader's fonts, and the one it uses
    // instead is wider. A page that fits once its letters are a little narrower
    // may fit where it is read, so that is said and not held against it.
    const narrow = document.createElement('style'); narrow.textContent = '*{letter-spacing:-0.045em!important}'; document.head.append(narrow);
    const fits = root.scrollWidth <= root.clientWidth + 1; narrow.remove();
    const loaded = [...document.fonts].some((f) => f.status === 'loaded');
    push('page_overflow', worst ?? document.body, { pageWidth: wide, windowWidth: root.clientWidth, ...(fits && !loaded ? { font: 'stand-in' } : {}) }, fits && !loaded ? { severity: 'advice' } : {});
  }

  // Text cut by the box it is in.
  const cutSeen = new Set<Element>();
  for (const { el, rects } of runs) {
    if (cutSeen.has(el)) continue;
    let position = css(el).position;
    let moving = css(el).transform !== 'none';
    const scrolls = { x: false, y: false };
    for (let c: Element | null = el; c && c !== document.body && c !== root; c = c.parentElement) {
      const s = css(c);
      // An absolutely placed box is not cut by an ancestor it is not placed in.
      const applies = c === el || !(position === 'absolute' && s.position === 'static' && s.transform === 'none');
      if (applies && s.overflow !== 'visible') {
        const b = c.getBoundingClientRect();
        const box = { l: b.left + c.clientLeft, t: b.top + c.clientTop, r: b.left + c.clientLeft + c.clientWidth, b: b.top + c.clientTop + c.clientHeight };
        if (/auto|scroll/.test(s.overflowX)) scrolls.x = true;
        if (/auto|scroll/.test(s.overflowY)) scrolls.y = true;
        const inline = css(c).display === 'inline';
        let cut = 0; let axis = '';
        for (const r of rects) {
          const w = Math.min(r.right, box.r) - Math.max(r.left, box.l);
          const h = Math.min(r.bottom, box.b) - Math.max(r.top, box.t);
          // Wholly outside is a closed panel or the next slide. Half outside is a cut.
          if (inline || w <= 0 || h <= 0) continue;
          if (!scrolls.x && /hidden|clip/.test(s.overflowX) && r.width - w > 2) { cut = Math.max(cut, r.width - w); axis = 'width'; }
          // The box around a glyph is taller than its line, so a little is normal.
          if (!scrolls.y && /hidden|clip/.test(s.overflowY) && r.height - h > r.height * 0.35) { cut = Math.max(cut, r.height - h); axis = axis || 'height'; }
        }
        if (cut > 0) {
          cutSeen.add(el);
          if (moving) { skippedMoving++; break; }
          const clamp = s.getPropertyValue('-webkit-line-clamp');
          const shortened = s.textOverflow === 'ellipsis' || (clamp !== '' && clamp !== 'none');
          if (shortened) {
            const full = short(el.textContent ?? '');
            let told = false;
            for (let k: Element | null = el; k; k = k.parentElement) {
              if (short(`${k.getAttribute('title') ?? ''} ${k.getAttribute('aria-label') ?? ''}`).includes(full)) { told = true; break; }
              if (k === c) break;
            }
            if (!told) push('text_truncated', el, { hiddenPx: Math.round(cut) });
          } else push('text_clipped', el, { hiddenPx: Math.round(cut), axis });
          break;
        }
      }
      if (s.position !== 'static' && (c === el || applies)) position = s.position;
      if (s.position === 'fixed') break;
      if (s.transform !== 'none') moving = true;
    }
  }
  // A shortened last line has its text laid out in full, so line-clamp text can
  // be wholly outside. The loop above sees the line that is half outside.

  // Text printed over other text. Only the part of a line that shows counts: a
  // line scrolled out of its box still has a place on paper, often on top of
  // the next section, and nobody sees it there.
  const windows = new Map<Element, { l: number; t: number; r: number; b: number }>();
  const windowOf = (el: Element) => {
    const had = windows.get(el);
    if (had) return had;
    const w = { l: -Infinity, t: -Infinity, r: Infinity, b: Infinity };
    let position = 'static';
    for (let c: Element | null = el; c && c !== document.body && c !== root; c = c.parentElement) {
      const s = css(c);
      if (c === el || !(position === 'absolute' && s.position === 'static' && s.transform === 'none')) {
        const b = c.getBoundingClientRect();
        if (s.overflowX !== 'visible' && s.display !== 'inline') { w.l = Math.max(w.l, b.left); w.r = Math.min(w.r, b.right); }
        if (s.overflowY !== 'visible' && s.display !== 'inline') { w.t = Math.max(w.t, b.top); w.b = Math.min(w.b, b.bottom); }
        if (s.position !== 'static') position = s.position;
      }
      if (s.position === 'fixed') break;
    }
    windows.set(el, w);
    return w;
  };
  const lines = runs.flatMap((r) => { const w = windowOf(r.el); return r.rects.map((q) => ({
    el: r.el, l: Math.max(q.left, w.l), r: Math.min(q.right, w.r), t: Math.max(q.top + q.height * 0.15, w.t), b: Math.min(q.bottom - q.height * 0.15, w.b),
  })); }).filter((q) => q.r - q.l > 1 && q.b - q.t > 1).sort((a, b) => a.t - b.t);
  const pinned = (e: Element) => { for (let c: Element | null = e; c; c = c.parentElement) if (/fixed|sticky/.test(css(c).position)) return true; return false; };
  const overlapSeen = new Set<string>();
  for (let i = 0; i < lines.length && overlapSeen.size < 20; i++) {
    const a = lines[i]!;
    for (let j = i + 1; j < lines.length && lines[j]!.t < a.b; j++) {
      const b = lines[j]!;
      if (a.el === b.el || a.el.contains(b.el) || b.el.contains(a.el)) continue;
      const w = Math.min(a.r, b.r) - Math.max(a.l, b.l);
      const h = Math.min(a.b, b.b) - Math.max(a.t, b.t);
      const small = Math.min((a.r - a.l) * (a.b - a.t), (b.r - b.l) * (b.b - b.t));
      if (w <= 4 || h <= 4 || w * h < small * 0.2) continue;
      const key = `${where(a.el)}|${where(b.el)}`;
      if (overlapSeen.has(key) || pinned(a.el) || pinned(b.el)) continue;
      // Asked of the browser at the place they cross, because two boxes that
      // cross on paper may be hidden, or one may be painted over the other.
      a.el.scrollIntoView({ block: 'center', behavior: 'instant' });
      const range = document.createRange(); range.selectNodeContents(a.el);
      const now = range.getBoundingClientRect();
      const dy = now.top - (Math.min(...runs.find((r) => r.el === a.el)!.rects.map((r) => r.top)));
      const dx = now.left - (Math.min(...runs.find((r) => r.el === a.el)!.rects.map((r) => r.left)));
      const top = document.elementFromPoint(Math.max(a.l, b.l) + w / 2 + dx, Math.max(a.t, b.t) + h / 2 + dy);
      scrollTo({ left: home.x, top: home.y, behavior: 'instant' });
      const upper = top && (a.el.contains(top) || top === a.el) ? a.el : top && (b.el.contains(top) || top === b.el) ? b.el : undefined;
      if (!upper) continue;
      const lower = upper === a.el ? b.el : a.el;
      let painted = false;
      for (let c: Element | null = upper; c && !c.contains(lower); c = c.parentElement) {
        const s = css(c);
        const alpha = /rgba?\([^)]*[,/]\s*([\d.]+)\)$/.exec(s.backgroundColor);
        const clear = s.backgroundColor === 'transparent' || (s.backgroundColor.startsWith('rgba') && Number(alpha?.[1] ?? 1) < 0.9);
        if (!clear || s.backgroundImage !== 'none') { painted = true; break; }
      }
      if (painted) continue;
      overlapSeen.add(key);
      push('text_overlap', upper, { widthPx: Math.round(w), heightPx: Math.round(h) }, { other: nameOf(lower) });
    }
  }

  // Controls something else is sitting on.
  const CONTROLS = 'button, a[href], input:not([type=hidden]), select, textarea, summary, [role=button], [role=link], [role=tab], [role=menuitem], [role=checkbox], [role=switch], [tabindex]:not([tabindex^="-"])';
  const all = [...document.querySelectorAll<HTMLElement>(CONTROLS)].filter(shown);
  if (all.length > 200) lists.push(`${all.length - 200} controls past the first 200`);
  const controls = all.slice(0, 200);
  const modal = [...document.querySelectorAll('dialog[open], [aria-modal="true"]')].find((d) => d.checkVisibility());
  const off = (e: HTMLElement) => e.matches(':disabled, [aria-disabled="true"]');
  // A menu that was opened lies over what is under it until it is closed.
  const opened = [...document.querySelectorAll('[aria-expanded=true]')].flatMap((e) => [...(e.getAttribute('aria-controls') ?? '').split(/\s+/).map((id) => id && document.getElementById(id)), e.nextElementSibling]);
  const popup = (e: Element) => { for (let c: Element | null = e; c && c !== document.body; c = c.parentElement) if (opened.includes(c) || c.matches('[role=menu], [role=listbox], [role=tooltip], [popover], dialog[open]')) return true; return false; };
  // Something still fading in is on its way, and one that never ends is not.
  const arriving = document.getAnimations().filter((a) => a.playState === 'running' && Number.isFinite(Number(a.effect?.getComputedTiming().endTime ?? Infinity))).map((a) => (a.effect as KeyframeEffect).target);
  // A dialog that does not say it is one: a layer over the whole window, with a
  // control of its own that can be pressed. What it lies on waits until it is closed.
  // A menu that slides in is there a moment before its controls can be pressed.
  // A layer with nothing on it is one that was left behind, and is a finding. The entries
  // of an open picker can be pressed as well, and only the keyboard's own one says so.
  const PRESSED = `${CONTROLS}, [role=option], [role=menuitemradio], [role=menuitemcheckbox], [role=treeitem]`;
  const layers = new Map<Element, boolean>();
  const isDialog = (cover: Element, e: Element): boolean => {
    for (let c: Element | null = cover; c && c !== document.body && !c.contains(e); c = c.parentElement) {
      if (!layers.has(c)) {
        const whole = [c, ...c.children].some((x) => { const b = x.getBoundingClientRect(); return css(x).position === 'fixed' && b.left <= 0 && b.top <= 0 && b.right >= innerWidth && b.bottom >= innerHeight; });
        const layer = c;
        layers.set(c, whole && [...c.querySelectorAll<HTMLElement>(PRESSED)].some((x) => {
          if (x.checkVisibility() && !off(x) && arriving.some((t) => t && layer.contains(t) && t.contains(x))) return true;
          const b = x.getBoundingClientRect(); const hit = shown(x) && !off(x) ? document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2) : null;
          return !!hit && x.contains(hit);
        }));
      }
      if (layers.get(c)) return true;
    }
    return false;
  };
  for (const e of controls) {
    if (off(e) || (modal && !modal.contains(e)) || css(e).pointerEvents === 'none') continue;
    bring(e);
    const r = e.getClientRects()[0];
    if (!r || r.width < 2 || r.height < 2) continue;
    const ix = Math.min(6, r.width / 4); const iy = Math.min(6, r.height / 4);
    const points: [number, number][] = [[r.left + r.width / 2, r.top + r.height / 2], [r.left + ix, r.top + iy], [r.right - ix, r.top + iy], [r.left + ix, r.bottom - iy], [r.right - ix, r.bottom - iy]];
    let asked = 0; let cover: Element | undefined; let reached = false;
    // Where its box cuts it off it is out of sight, which is not being covered.
    const w = open(e);
    for (const [x, y] of points) {
      if (x < w.l || y < w.t || x >= w.r || y >= w.b) continue;
      const hit = document.elementFromPoint(x, y);
      if (!hit) continue;
      asked++;
      const labels = [...((e as HTMLInputElement).labels ?? [])];
      if (hit === e || e.contains(hit) || hit.contains(e) || labels.some((l) => l.contains(hit))) { reached = true; break; }
      cover = hit;
    }
    if (asked > 0 && !reached && cover && !(popup(cover) && !popup(e)) && !isDialog(cover, e)) push('control_covered', e, { coveredBy: where(cover) }, { other: nameOf(cover) || cover.tagName.toLowerCase() });
  }

  // A control past the edge of the box it is in, with nothing a person can
  // scroll to bring it back. Something has to have been opened: a carousel's
  // next slide and a closed panel are out of sight on purpose.
  const nowhere = new Set<Element>();
  for (const e of [...document.querySelectorAll<HTMLElement>(CONTROLS)].slice(0, 300)) {
    if (!e.checkVisibility({ visibilityProperty: true }) || e.closest('[aria-hidden=true], [inert]') || off(e) || (modal && !modal.contains(e))) continue;
    bring(e);
    const r = e.getBoundingClientRect(); const w = open(e);
    if (r.width < 4 || r.height < 4 || !w.holder || nowhere.has(w.holder)) continue;
    const [wide, high] = [Math.min(r.right, w.r) - Math.max(r.left, w.l), Math.min(r.bottom, w.b) - Math.max(r.top, w.t)];
    // A sliver is not something anybody can press. 24px is the least a target is
    // allowed to be, and half of one that is smaller than that already.
    if (wide >= Math.min(24, r.width / 2) && high >= Math.min(24, r.height / 2)) continue;
    const h = w.holder.getBoundingClientRect();
    const showing = h.right > 4 && h.bottom > 4 && h.left < innerWidth - 4 && h.top < innerHeight - 4 && h.height > 8 && h.width > 8;
    const opened = !!w.holder.closest('dialog[open], [aria-modal=true], [role=dialog]') || !!w.holder.querySelector('[aria-expanded=true], details[open]') || !!w.holder.closest('[role=menu], [role=listbox]') || !!e.closest('[role=menu], [role=listbox]');
    if (showing && opened) { nowhere.add(w.holder); push('control_unreachable', e, { holder: where(w.holder) }); }
  }
  scrollTo({ left: home.x, top: home.y, behavior: 'instant' });
  // The words on those controls are cut by the same edge, which is one problem.
  if (nowhere.size > 0) {
    const inside = (p: RawProblem) => { const at = document.querySelector(p.where); return !!at?.closest('button, a[href], [role=button], [role=menuitem], [role=option]') && [...nowhere].some((n) => n.contains(at)); };
    for (let i = problems.length - 1; i >= 0; i--) if (/^text_(?:clipped|truncated)$/.test(problems[i]!.kind) && inside(problems[i]!)) problems.splice(i, 1);
  }

  if (!o.geometryOnly) {
    // Contrast. Colours go through a canvas because a computed colour may be in
    // any notation the page used, and the canvas answers in one.
    const canvas = document.createElement('canvas'); canvas.width = canvas.height = 1;
    const ctx = canvas.getContext('2d', { willReadFrequently: true })!;
    const cache = new Map<string, number[]>();
    const rgba = (c: string): number[] => {
      let v = cache.get(c);
      if (!v) { ctx.clearRect(0, 0, 1, 1); ctx.fillStyle = c; ctx.fillRect(0, 0, 1, 1); const d = ctx.getImageData(0, 0, 1, 1).data; v = [d[0]!, d[1]!, d[2]!, d[3]! / 255]; cache.set(c, v); }
      return v;
    };
    const over = (f: number[], b: number[], alpha = f[3]!) => [0, 1, 2].map((i) => f[i]! * alpha + b[i]! * (1 - alpha));
    const light = (c: number[]) => { const [r, g, b] = c.map((v) => { const s = v / 255; return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!; };
    const words = (e: Element) => /\p{L}{3}/u.test(e.textContent ?? '') || e.matches('input, textarea, select');
    const pairs = new Map<string, { el: Element; ratio: number; need: number; count: number; barely: Element[] }>();
    // Text on its way in is faint for a moment on purpose.
    const fading = document.getAnimations().filter((a) => a.playState === 'running').flatMap((a) => (a.effect instanceof KeyframeEffect && a.effect.target ? [a.effect.target] : []));
    // What is typed in a field is text as well, and no part of the page's own.
    const typed = [...document.querySelectorAll<HTMLElement>('input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([type=range]):not([type=color]):not([type=file]):not([type=submit]):not([type=button]), textarea, select')].filter(shown).slice(0, 60).map((el) => ({ el }));
    for (const { el } of [...runs, ...typed]) {
      if (el.closest(':disabled, [aria-disabled="true"]')) continue;
      if (fading.some((f) => f.contains(el))) { unmeasuredContrast++; continue; }
      const s = css(el);
      const layers: number[][] = []; let opacity = 1; let image = false;
      for (let c: Element | null = el; c; c = c.parentElement) {
        const k = css(c); opacity *= Number(k.opacity);
        const solid = layers.some((l) => l[3]! >= 0.999);
        if (!solid) { if (k.backgroundImage !== 'none') { image = true; break; } const b = rgba(k.backgroundColor); if (b[3]! > 0) layers.push(b); }
      }
      if (image || s.backgroundClip === 'text' || s.mixBlendMode !== 'normal') { unmeasuredContrast++; continue; }
      let bg = rgba(css(root).colorScheme.includes('dark') && matchMedia('(prefers-color-scheme: dark)').matches ? '#121212' : '#fff');
      for (const l of layers.reverse()) bg = over(l, bg);
      const f = rgba(s.color);
      const fg = over(f, bg, f[3]! * opacity);
      const [x, y] = [light(fg), light(bg)];
      const ratio = (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
      const size = parseFloat(s.fontSize);
      const need = size >= 24 || (size >= 18.66 && Number(s.fontWeight) >= 700) ? 3 : 4.5;
      if (ratio >= need - 0.005) continue;
      const key = `${fg.map(Math.round)}|${bg.map(Math.round)}|${need}`;
      const seen = pairs.get(key) ?? { el, ratio, need, count: 0, barely: [] };
      seen.count++; pairs.set(key, seen);
      if (ratio < 2 && seen.barely.length < 200 && words(el)) seen.barely.push(el);
    }
    let faint: { el: Element; ratio: number; need: number; count: number } | undefined; let places = 0; let shades = 0; const barely: Element[] = [];
    for (const p of pairs.values()) {
      // A picture placed behind the text by position rather than by nesting is
      // a background this arithmetic never saw.
      p.el.scrollIntoView({ block: 'center', behavior: 'instant' });
      const r = p.el.getBoundingClientRect();
      const behind = document.elementsFromPoint(r.left + Math.min(r.width / 2, 20), r.top + r.height / 2)
        .some((b) => !b.contains(p.el) && !p.el.contains(b) && (/^(IMG|VIDEO|CANVAS|PICTURE|svg)$/.test(b.tagName) || css(b).backgroundImage !== 'none' || rgba(css(b).backgroundColor)[3]! > 0));
      if (behind) { unmeasuredContrast += p.count; continue; }
      places += p.count; shades++; barely.push(...p.barely);
      // The one named is the hardest to read among the words. A faint mark is
      // decoration more often than it is something to read.
      if (!faint || (words(p.el) && !words(faint.el)) || (words(p.el) === words(faint.el) && p.ratio < faint.ratio)) faint = p;
    }
    // The name comes first, on a line of its own, for whoever has to say which one it is.
    // Rows of one list are one place, whichever rows a person has today. A few texts
    // are each a place of their own.
    const spots = barely.map((el) => ({ el, at: where(el).replace(/:nth-of-type\(\d+\)/g, '') }));
    const parts = [...new Set(spots.map((s) => (spots.filter((x) => x.at === s.at).length > 3 ? `rows ${s.at}` : `${nameOf(s.el)}\n${s.at}`)))];
    if (faint) push('low_contrast', faint.el, { ratio: Math.round(faint.ratio * 100) / 100, needed: faint.need, places, shades }, { severity: faint.ratio < 2 && words(faint.el) ? 'defect' : 'advice', ...(parts.length > 0 ? { parts } : {}) });
    scrollTo({ left: home.x, top: home.y, behavior: 'instant' });

    for (const img of document.images) {
      if (img.complete && img.naturalWidth === 0 && (img.currentSrc || img.src) && img.getAttribute('src') !== '' && img.checkVisibility()) {
        push('broken_image', img, { source: (img.currentSrc || img.src).slice(0, 200) });
      }
    }

    // A label that belongs to one field and sits against another. Pressing it, or
    // hearing it read out, leads to the wrong one.
    const inputs = [...document.querySelectorAll<HTMLInputElement>('input:not([type=hidden]):not([type=submit]):not([type=button]), select, textarea')].filter((e) => e.checkVisibility());
    // Something on the same line reads as belonging together, however tight the
    // lines are, so being on another one counts for more than its few pixels.
    const gap = (a: DOMRect, b: DOMRect) => Math.hypot(Math.max(0, b.left - a.right, a.left - b.right), Math.max(0, b.top - a.bottom, a.top - b.bottom))
      + (Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > Math.min(a.height, b.height) / 2 ? 0 : 12);
    for (const l of document.querySelectorAll<HTMLLabelElement>('label[for]')) {
      const of = l.control as HTMLInputElement | null;
      if (!l.checkVisibility() || !of || !inputs.includes(of) || l.contains(of) || !l.innerText.trim()) continue;
      const at = l.getBoundingClientRect(); const mine = gap(at, of.getBoundingClientRect());
      const peers = inputs.filter((i) => i !== of && !l.contains(i));
      const near = peers.filter((i) => gap(at, i.getBoundingClientRect()) + 8 < mine).sort((a, b) => gap(at, a.getBoundingClientRect()) - gap(at, b.getBoundingClientRect()))[0];
      if (!near) continue;
      // A field above is often nearer than the one a label introduces, and has a
      // label of its own beside it. Only a label whose neighbour has none, or
      // whose neighbour's label sits by this one's field, has been crossed.
      const theirs = [...(near.labels ?? [])];
      const crossed = theirs.length > 0 && theirs.every((o) => gap(o.getBoundingClientRect(), of.getBoundingClientRect()) + 8 < gap(o.getBoundingClientRect(), near.getBoundingClientRect()));
      if (theirs.length === 0 || crossed) push('wrong_label', l, { belongsTo: where(of), sitsBy: where(near) });
    }

    // Two labels for one field while another field has none: one of them was
    // meant for the other.
    for (const e of inputs) {
      const two = [...(e.labels ?? [])].filter((l) => l.checkVisibility() && l.innerText.trim());
      if (two.length < 2 || problems.some((p) => p.kind === 'wrong_label')) continue;
      const bare = inputs.find((i) => i !== e && !(i.labels?.length) && !i.getAttribute('aria-label') && !i.getAttribute('aria-labelledby') && i.form === e.form);
      if (!bare) continue;
      const meant = two.sort((a, b) => gap(a.getBoundingClientRect(), bare.getBoundingClientRect()) - gap(b.getBoundingClientRect(), bare.getBoundingClientRect()))[0]!;
      push('wrong_label', meant, { belongsTo: where(e), sitsBy: where(bare) });
    }

    for (const e of inputs) {
      const says = `${e.name} ${e.id} ${e.autocomplete} ${nameOf(e)}`;
      if (/passw(?:or)?d|passcode|passphrase/i.test(says) && e.type === 'text' && !/hint|reminder|username|manager/i.test(says)
        && !e.closest('form, div')?.querySelector('[aria-label*="hide" i], [aria-pressed=true]')) push('password_visible', e, {});
    }

    if (o.touch) {
      const meta = document.querySelector<HTMLMetaElement>('meta[name=viewport]')?.content ?? '';
      // A page that asks for the phone's width and is stretched past it by its own
      // contents has that problem reported already, by what sticks out.
      if (innerWidth > screen.width * 1.5 && !/width\s*=\s*device-width|initial-scale/i.test(meta)) push('not_sized_for_phones', document.body, { pageWidth: innerWidth, phoneWidth: screen.width });
      else if (/user-scalable\s*=\s*(?:no|0)|maximum-scale\s*=\s*1(?:\.0*)?(?![\d.])/i.test(meta)) push('zoom_locked', document.body, { viewport: meta.slice(0, 120) });
      const unseen: HTMLElement[] = [];
      for (const e of document.querySelectorAll<HTMLElement>('button, a[href], [role=button]')) {
        if (!e.checkVisibility() || e.checkVisibility({ opacityProperty: true }) || e.closest('[aria-hidden=true], [inert]')) continue;
        if (arriving.some((t) => t?.contains(e))) continue;
        const r = e.getBoundingClientRect(); const name = nameOf(e);
        // Skip links wait for the keyboard, off the page.
        if (r.width >= 16 && r.height >= 16 && r.right > 0 && r.bottom > 0 && name && !/^skip/i.test(name)) unseen.push(e);
      }
      if (unseen.length > 0) push('hidden_until_hover', unseen[0]!, {}, { all: unseen.map((e) => ({ name: nameOf(e), where: where(e) })) });
    }

    for (const e of controls) if (!nameOf(e) && !off(e) && e.matches('button, a[href], input, select, textarea, [role]')) push('unnamed_control', e, {});

    if (o.touch) {
      const boxes = controls.filter((e) => !off(e) && (!modal || modal.contains(e))).map((e) => ({ e, r: e.getBoundingClientRect() })).filter((b) => b.r.width > 0);
      for (const { e, r } of boxes) {
        if (r.width >= 24 && r.height >= 24) continue;
        const text = e.parentElement?.textContent?.trim() ?? '';
        if (css(e).display.startsWith('inline') && text.length > (e.textContent?.trim().length ?? 0) + 10) continue;
        if ((e as HTMLInputElement).labels?.length) continue;
        // Small with room around it is allowed: a thumb has nothing else to hit.
        const x = r.left + r.width / 2; const y = r.top + r.height / 2;
        const crowded = boxes.some((b) => b.e !== e && !b.e.contains(e) && !e.contains(b.e) && b.r.left < x + 12 && b.r.right > x - 12 && b.r.top < y + 12 && b.r.bottom > y - 12);
        if (crowded) push('small_target', e, { width: Math.round(r.width), height: Math.round(r.height) });
      }
    }
  }

  const els = new Map<Element, number>(); for (const { el } of runs) if (!els.has(el)) els.set(el, els.size);
  return {
    controls: problems.some((p) => /^control_/.test(p.kind)) ? all.slice(0, 300).map((e) => ({ name: nameOf(e) || e.tagName.toLowerCase(), where: where(e) })) : [],
    problems, unmeasuredContrast, skippedMoving, truncatedLists: lists,
    texts: o.geometryOnly ? [] : runs.filter((r) => !r.el.closest('code, pre, kbd, samp, textarea, [contenteditable]'))
      .map((r) => ({ text: r.node.nodeValue!.trim().slice(0, 2000), where: where(r.el), el: els.get(r.el)! })),
  };
}

const q = (s: string) => `"${s}"`;
const SAY: Partial<Record<UIKind, (p: RawProblem) => { detail: string; fix: string }>> = {
  page_overflow: (p) => ({ detail: `The page is ${p.n['pageWidth']}px wide in a ${p.n['windowWidth']}px window, so it scrolls sideways. ${p.name === 'body' ? '' : `${q(p.name)} sticks out furthest.`}${p.n['font'] ? ' It has so little room that this depends on the font: it was measured with the one this machine has in place of yours.' : ''}`, fix: 'Let that element shrink or wrap, or give it a scrolling box of its own.' }),
  text_clipped: (p) => ({ detail: `${q(p.name)} is cut off: ${p.n['hiddenPx']}px of its ${p.n['axis']} is hidden, with nothing showing that there is more.`, fix: 'Let the text wrap or the box grow, or shorten it with an ellipsis and a way to read the rest.' }),
  text_truncated: (p) => ({ detail: `${q(p.name)} is shortened with an ellipsis and the full text is not available anywhere on the element.`, fix: 'Put the full text in a title or a tooltip, or give it room.' }),
  text_overlap: (p) => ({ detail: `${q(p.name)} is printed on top of ${q(p.other ?? '')}, across ${p.n['widthPx']} by ${p.n['heightPx']}px.`, fix: 'Give both of them space in the layout instead of a fixed position.' }),
  control_covered: (p) => ({ detail: `${q(p.name)} cannot be pressed: ${p.other ?? 'another element'} (${p.n['coveredBy']}) is on top of all of it.`, fix: 'Remove the covering element, move it, or give it pointer-events: none.' }),
  low_contrast: (p) => ({ detail: `${q(p.name)} has a contrast of ${p.n['ratio']} to 1 and needs ${p.n['needed']}. It is the hardest to read of ${p.n['places']} faint pieces of text on this page.`, fix: 'Darken the text or lighten what is behind it.' }),
  broken_image: (p) => ({ detail: `The image ${q(p.name)} did not load, so people see a broken picture.`, fix: 'Check that its address answers with an image.' }),
  unnamed_control: (p) => ({ detail: `A control at ${p.where} has no name, so a screen reader cannot say what it does.`, fix: 'Give it visible text, a label or an aria-label.' }),
  wrong_label: (p) => ({ detail: `The label ${q(p.name)} sits beside one field and belongs to another, so pressing it, or hearing it read out, leads to the wrong one.`, fix: 'Point its for attribute at the field it describes.' }),
  password_visible: (p) => ({ detail: `The password field ${q(p.name)} shows what is typed in it.`, fix: 'Give it type="password", with a button to show it if people need one.' }),
  control_unreachable: (p) => ({ detail: `${q(p.name)} is past the edge of the box it is in and nothing scrolls to it, so it cannot be used on this screen.`, fix: 'Let the box scroll or grow, or place it where it is not cut.' }),
  not_sized_for_phones: (p) => ({ detail: `On a phone this page is laid out ${p.n['pageWidth']}px wide and shrunk to ${p.n['phoneWidth']}px, so everything is tiny.`, fix: 'Add a viewport meta tag with width=device-width.' }),
  zoom_locked: () => ({ detail: 'The page stops people from zooming in on a phone, which some need to read it.', fix: 'Remove user-scalable=no and maximum-scale from the viewport tag.' }),
  hidden_until_hover: (p) => ({ detail: `${q(p.name)} is invisible until a mouse is over it, and a phone has no mouse, so nobody there knows it exists.${others(p.all ?? [])}`, fix: 'Show it on touch screens.' }),
  small_target: (p) => ({ detail: `${q(p.name)} is ${p.n['width']} by ${p.n['height']}px on a touch screen, with another control next to it.`, fix: 'Make it at least 24 by 24px, or move its neighbours away.' }),
};

function observation(p: RawProblem, url: string): UIObservation {
  const said = SAY[p.kind]!(p);
  return {
    kind: p.kind, severity: p.severity ?? UI_KINDS[p.kind], url, control: p.name,
    confidence: 'high', ...said, measured: { ...p.n, element: p.where }, ...(p.parts ? { parts: p.parts } : p.all ? { parts: partsOfAll(p.all) } : {}),
  };
}

/** COUNTED are the kinds that one page can have many times under one name. */
const COUNTED: ReadonlySet<UIKind> = new Set<UIKind>(['raw_error', 'placeholder_text', 'control_covered', 'control_unreachable', 'text_clipped']);
/** counted says of each finding how often this page shows it. */
function counted(found: readonly UIObservation[], raw: RawPage, elOf: ReadonlyMap<UIObservation, number>): UIObservation[] {
  const groups = new Map<string, UIObservation[]>();
  for (const o of found) if (COUNTED.has(o.kind)) { const k = alikeOnPage(o); groups.set(k, [...(groups.get(k) ?? []), o]); }
  const many = new Map<UIObservation, ReturnType<typeof howMany>>();
  for (const all of groups.values()) {
    const first = all[0]!; const where = (o: UIObservation) => String(o.measured['element']); const at = same(where(first)); const named = first.kind === 'text_clipped';
    // Two texts of one element are one row.
    const mine = [...new Map(all.map((o) => [elOf.get(o) ?? o, where(o)])).values()];
    const like = first.kind.startsWith('control_') ? raw.controls.filter((c) => c.name === first.control)
      : [...new Map(raw.texts.filter((t) => !named || t.text.replace(/\s+/g, ' ').slice(0, 80) === first.control).map((t) => [t.el, t])).values()];
    const n = howMany(all.length, mine, like.map((x) => x.where).filter((x) => same(x) === at));
    for (const o of all) many.set(o, n);
  }
  return found.map((o) => { const n = many.get(o); return n ? { ...o, many: n } : o; });
}

async function read(pw: PWPage, touch: boolean, geometryOnly: boolean): Promise<RawPage> {
  // Fonts change every width on the page, so a reading before them is of a
  // page nobody sees.
  for (const until = Date.now() + 3_000; Date.now() < until && await pw.evaluate(() => document.fonts.status === 'loading').catch(() => false);) await pw.waitForTimeout(40);
  return pw.evaluate(inPage, { touch, geometryOnly });
}

/** geometry is the raw layout problems, for a caller comparing two states. */
export async function geometry(pw: PWPage): Promise<readonly RawProblem[]> {
  return (await read(pw, false, true)).problems;
}

export async function probeGeometry(pw: PWPage): Promise<Reading> {
  const url = pw.url();
  return { observations: (await geometry(pw)).map((p) => observation(p, url)), missing: [] };
}

/** probe is one full reading of the page as it stands. */
export async function probe(pw: PWPage, o: { readonly touch: boolean }): Promise<Reading> {
  const url = pw.url();
  const raw = await read(pw, o.touch, false);
  const observations = raw.problems.map((p) => observation(p, url)); const elOf = new Map<UIObservation, number>();
  for (const t of raw.texts) {
    const leaked = rawErrorIn(t.text);
    const value = leaked ? undefined : placeholderIn(t.text);
    if (leaked) {
      observations.push({
        kind: 'raw_error', severity: 'defect', url, control: t.text.slice(0, 80), confidence: 'high',
        detail: `The page shows an internal error to the person reading it: ${q(leaked)}.`,
        fix: 'Log the error and tell the person what happened and what to do, in their words.', measured: { element: t.where },
      });
      elOf.set(observations.at(-1)!, t.el);
    } else if (value) {
      observations.push({
        kind: 'placeholder_text', severity: 'defect', url, control: t.text.slice(0, 80), confidence: 'high',
        detail: `The page shows ${q(value)} where a value should be, in ${q(t.text.slice(0, 80))}.`,
        fix: 'Handle the missing value before it is printed.', measured: { element: t.where },
      });
      elOf.set(observations.at(-1)!, t.el);
    }
  }
  const missing = raw.truncatedLists.map((l) => `Did not check ${l} on ${url}.`);
  if (raw.unmeasuredContrast > 0) missing.push(`Contrast was not measured for ${raw.unmeasuredContrast} pieces of text on ${url}: a picture, a gradient or a blend is behind them.`);
  if (raw.skippedMoving > 0) missing.push(`${raw.skippedMoving} pieces of text on ${url} sit in a moved or animated box and were not checked for being cut.`);
  return { observations: counted(observations, raw, elOf), missing };
}

/** focusWalk presses Tab through the page the way a keyboard user does. */
export async function focusWalk(pw: PWPage, stops = 30): Promise<Reading> {
  const url = pw.url();
  const observations: UIObservation[] = [];
  // A ring that fades in reads as no ring at all in the first few milliseconds.
  const still = await pw.addStyleTag({ content: '*,*::before,*::after{transition:none!important;animation:none!important}' }).catch(() => undefined);
  if (!still) return { observations, missing: [`Keyboard focus was not checked on ${url}: the page refused a style.`] };
  await pw.evaluate(() => {
    (document.activeElement as HTMLElement | null)?.blur();
    const w = window as unknown as { __afStops: Element[]; __afLook: (e: Element) => string };
    w.__afStops = [];
    const PROPS = ['outlineStyle', 'outlineWidth', 'outlineColor', 'boxShadow', 'borderColor', 'borderWidth', 'backgroundColor', 'textDecorationLine', 'color', 'opacity', 'transform'] as const;
    w.__afLook = (e) => [e, e.parentElement, e.parentElement?.parentElement, e.nextElementSibling].filter((x): x is Element => !!x)
      .flatMap((x) => [null, '::before', '::after'].map((pseudo) => { const s = getComputedStyle(x, pseudo); return PROPS.map((k) => (k === 'outlineColor' || k === 'outlineWidth') && s.outlineStyle === 'none' ? '' : s[k]).join(','); })).join('|');
  });
  interface Stop { index: number; look: string; name: string }
  const focused: (Stop | null)[] = [];
  const order: number[] = [];
  let trapped = false; let parts = 0;
  for (let i = 0; i < stops; i++) {
    await pw.keyboard.press('Tab');
    const stop = await pw.evaluate(() => {
      const w = window as unknown as { __afStops: Element[]; __afLook: (e: Element) => string };
      let e = document.activeElement;
      while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement;
      if (!e || e === document.body || e === document.documentElement || e.tagName === 'IFRAME') return null;
      let index = w.__afStops.indexOf(e);
      if (index < 0) index = w.__afStops.push(e) - 1;
      return { index, look: w.__afLook(e), name: (e.getAttribute('aria-label') ?? (e as HTMLElement).innerText ?? '').trim().slice(0, 80) || e.getAttribute('name') || e.tagName.toLowerCase() };
    });
    if (!stop) break;
    // A date is three stops in one field, and a video is several. Staying in
    // the element is not coming back to it.
    if (order.at(-1) === stop.index) { if (++parts > 12) break; continue; }
    parts = 0;
    order.push(stop.index);
    if (focused[stop.index]) {
      // Back at a stop without leaving the page. On a page with more to reach,
      // that is a loop.
      const loop = new Set(order.slice(order.indexOf(stop.index)));
      const reach = async () => pw.evaluate((seen) => {
        const w = window as unknown as { __afStops: Element[] };
        if ([...document.querySelectorAll('dialog[open], [aria-modal="true"]')].some((d) => d.checkVisibility())) return 0;
        const can = [...document.querySelectorAll<HTMLElement>('button, a[href], input:not([type=hidden]):not([type=radio]), select, textarea, [tabindex]')].filter((e) => e.tabIndex >= 0 && !e.matches(':disabled') && e.checkVisibility({ visibilityProperty: true }) && !e.closest('[inert]'));
        return can.filter((e) => !seen.some((s) => w.__afStops[s] === e)).length;
      }, [...loop]);
      const left = await reach();
      if (left > 0) {
        await pw.keyboard.press('Escape');
        await pw.keyboard.press('Tab');
        const freed = await pw.evaluate((seen) => { const w = window as unknown as { __afStops: Element[] }; const e = document.activeElement; return !e || e === document.body || !seen.some((s) => w.__afStops[s] === e); }, [...loop]);
        if (!freed) {
          trapped = true;
          observations.push({
            kind: 'focus_trapped', severity: 'defect', url, control: stop.name, confidence: 'high',
            detail: `Tab goes round ${loop.size} controls and never leaves them, with ${left} others on the page and no dialog open. Escape does not help.`,
            fix: 'Let Tab move on, or close the trap when it is not a dialog.', measured: { loop: loop.size, unreachable: left },
          });
        }
      }
      break;
    }
    focused[stop.index] = stop;
  }
  const plain = await pw.evaluate(() => {
    const w = window as unknown as { __afStops: Element[]; __afLook: (e: Element) => string };
    (document.activeElement as HTMLElement | null)?.blur();
    return w.__afStops.map((e) => w.__afLook(e));
  });
  const blind = focused.filter((f): f is Stop => !!f && plain[f.index] === f.look);
  if (blind.length > 0) {
    observations.push({
      kind: 'focus_invisible', severity: 'advice', url, control: blind[0]!.name, confidence: 'high',
      detail: `${blind.length} of ${focused.length} keyboard stops look the same focused as not, starting with ${q(blind[0]!.name)}, so a keyboard user cannot see where they are.`,
      fix: 'Give :focus-visible an outline that shows.', measured: { stops: focused.length, invisible: blind.length },
    });
  }
  await still.evaluate((n) => (n as Element).remove()).catch(() => undefined);
  const missing = order.length >= stops && !trapped ? [`Only the first ${stops} keyboard stops were checked on ${url}.`] : [];
  return { observations, missing };
}
