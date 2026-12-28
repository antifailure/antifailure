// What a page says, as facts that can be compared with the same page of another copy.
//
// A fact has a place, a label and a value. The place is what a person would call it,
// a heading or a column, and never a position, so that markup which moved is
// nothing. Whether a fact stands inside a record is kept with it.
//
// Everything here is the application's data. It goes to the engine and is kept in
// memory. What may be shown to whom is decided there, in samepage and report.

import type { Page as PWPage } from 'playwright';

export interface Fact {
  /** cell and item stand in a record, pair is a value with a label of its own, line
   *  is any other text, with its numbers taken out of its words. */
  readonly kind: 'cell' | 'item' | 'pair' | 'line';
  readonly place: string;
  readonly label: string;
  readonly row?: string;
  readonly value: string;
  /** named is the head of a column. The head of a row, or a term, can be
   *  somebody, and so can this one: the engine shares it only when it stands in the project. */
  readonly named?: boolean;
}

/** The engine does not compare a page with so many: it is MostFacts in samepage.go. */
export const MOST_FACTS = 4_000;

/** factsOf reads a page. commit is the one this copy was made from, as git writes it. */
export async function factsOf(pw: PWPage, commit = ''): Promise<readonly Fact[]> {
  return pw.evaluate(({ most, commit }) => {
    type F = { kind: 'cell' | 'item' | 'pair' | 'line'; place: string; label: string; row?: string; value: string; named?: boolean };
    const out: F[] = []; const done = new Set<Element>();
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true });
    // textContent for what is compared, because a stylesheet can write a label in capitals.
    const flat = (s: string | null | undefined) => still((s ?? '').replace(/\s+/g, ' ').trim().slice(0, 300));
    /** still takes out what no two copies share: the time it is now, how long ago
     *  something was, a key made by chance, and the address of the copy. Each copy has a
     *  network of its own, so an address in a private network says which copy it is, and so
     *  does the commit, whole or shortened, also as git describe writes it. */
    const near = (s: string): boolean => {
      if (/^\d{1,2}:\d\d/.test(s)) {
        const [, h, m, half] = /^(\d{1,2}):(\d\d)(?::\d\d)?\s?([ap]m)?/i.exec(s)!; const now = new Date();
        const at = ((Number(h) % (half ? 12 : 24)) + (/p/i.test(half ?? '') ? 12 : 0)) * 60 + Number(m);
        const past = (now.getUTCHours() * 60 + now.getUTCMinutes() - at + 1440) % 1440; return past <= 30 || past >= 1435;
      }
      const t = Date.parse(s.replace(/ at /, ' ')); return !Number.isNaN(t) && Math.abs(Date.now() - t) < 48 * 3_600_000;
    };
    const MONTH = '(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\\.?'; const CLOCK = '\\d{1,2}:\\d\\d(?::\\d\\d(?:\\.\\d+)?)?(?:\\s?[AaPp][Mm]\\b)?';
    const TIMES = new RegExp(`(?:\\d{4}-\\d\\d-\\d\\d|\\d{1,2}/\\d{1,2}/\\d{4}|${MONTH} \\d{1,2},? \\d{4}|\\d{1,2} ${MONTH} \\d{4})(?:(?:T|,? | at )${CLOCK}(?:Z|\\s?UTC|[+-]\\d\\d:?\\d\\d)?)?|\\b${CLOCK}`, 'g');
    const AGO = /\b(?:(?:about|almost|over|less than) )?(?:\d+|an?|one|a few) ?(?:s|secs?|seconds?|m|mins?|minutes?|h|hrs?|hours?|d|days?|weeks?|months?|years?) (?:ago|from now)\b|\bin (?:(?:about|less than) )?(?:\d+|an?|a few) (?:seconds?|minutes?|hours?|days?|weeks?|months?|years?)\b|\bjust now\b/gi;
    const KEY = /\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b|\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{12,}\b/gi;
    const NEARBY = /(?<![\w.:])(?:::ffff:)?(?:10\.\d{1,3}|127\.\d{1,3}|192\.168|172\.(?:1[6-9]|2\d|3[01]))\.\d{1,3}\.\d{1,3}(?::\d{2,5})?(?![\w.]*\d)/gi;
    const COMMIT = /(?:-\d+-)?(?<![0-9a-z])g?([0-9a-f]{7,40})(?![0-9a-z])/gi;
    function still(s: string): string {
      if (commit) s = s.replace(COMMIT, (t, id: string) => commit.startsWith(id.toLowerCase()) ? '(key)' : t);
      return s.replaceAll(location.origin, '').replaceAll(location.host, '').replace(NEARBY, '(address)').replace(KEY, '(key)').replace(AGO, '(time)').replace(TIMES, (t) => near(t) ? '(time)' : t);
    }
    const text = (e: Element): string => {
      let s = '';
      for (const n of e.childNodes) {
        if (n.nodeType === 3) s += n.nodeValue ?? '';
        else if (n instanceof Element && !/^(?:SCRIPT|STYLE|NOSCRIPT|TEMPLATE|SVG)$/i.test(n.tagName) && vis(n)) s += /^(?:SPAN|A|B|I|EM|STRONG|SMALL|CODE|SUB|SUP|LABEL|TIME|ABBR|MARK|U)$/.test(n.tagName) ? text(n) : ` ${text(n)} `;
      }
      return s;
    };
    const said = (e: Element) => flat(text(e));
    /** A number with its thousands or millions. 999 and 1.2k are the same kind of thing. */
    const NUMBERS = /(?:\d[\d.,:]*\d|\d)(?:[kKmMbB]\b)?/g; const bare = (s: string) => s.replace(NUMBERS, '#');
    const add = (f: F) => { if (out.length < most && f.value !== '') out.push(f); };
    const heads = [...document.querySelectorAll('h1,h2,h3,h4,[role=heading],caption,legend')].filter(vis);
    const under = (e: Element) => { let last = ''; for (const h of heads) { if (h === e || h.compareDocumentPosition(e) & 4) last = said(h); else break; } return last.replace(/\d+/g, '#'); };
    const link = (e: Element) => { const a = e.matches('a[href]') ? e as HTMLAnchorElement : e.querySelector<HTMLAnchorElement>('a[href]'); return a && a.origin === location.origin ? a.pathname + a.search : ''; };
    /** name gives each record a name of its own, and the second of one name another. */
    const name = (had: Map<string, number>, e: Element, first: string) => { const k = link(e) || first; const n = (had.get(k) ?? 0) + 1; had.set(k, n); return n === 1 ? k : `${k}#${n}`; };
    const cover = (e: Element) => { done.add(e); };

    /** kin are the neighbours made like an element. Three alike are a list, whatever
     *  they are written as, and so are two that share a class and lead somewhere. */
    const kin = (e: Element) => [...(e.parentElement?.children ?? [])].filter((x) => x.tagName === e.tagName && x.className === e.className && vis(x));
    const record = (e: Element): boolean => {
      if (e.matches('li,tr,[role=row],[role=listitem],[role=option]')) return true;
      if (!e.matches('div,article,section,a,tbody') || said(e).length < 2) return false;
      const k = kin(e);
      return (k.length >= 3 && k.filter((x) => link(x) || x.children.length > 1).length >= 3) || (k.length === 2 && e.className !== '' && k.every((x) => link(x) !== ''));
    };
    /** titled is the label a record without an address begins with, when no other one beside
     *  it has the same. Such a row stays the same row when its value is another. */
    const titled = (e: Element): string => {
      const of = (x: Element) => /^([^\d:]{2,40}): \S/.exec(said(x))?.[1] ?? ''; const own = of(e);
      return own && kin(e).filter((x) => of(x) === own).length === 1 ? own : '';
    };
    const seen = new Map<Element, Map<string, number>>(); const names = new Map<Element, string>();
    /** nameOf names a record, once. */
    const nameOf = (e: Element): string => {
      const was = names.get(e); if (was !== undefined) return was;
      const had = seen.get(e.parentElement!) ?? new Map<string, number>(); seen.set(e.parentElement!, had);
      const n = name(had, e, titled(e) || bare(said(e)).slice(0, 80)); names.set(e, n); return n;
    };
    /** around is the record an element stands in, the outermost one. */
    const around = (e: Element): string | undefined => {
      let out: Element | undefined;
      for (let x: Element | null = e; x && x !== document.body; x = x.parentElement) if (record(x) && !x.closest('nav')) out = x;
      return out && nameOf(out);
    };
    /** labelled is a value with a label of its own. In a record it is one of its cells. */
    const labelled = (e: Element, place: string, label: string, value: string, row = around(e)) =>
      add({ kind: row === undefined ? 'pair' : 'cell', place, label: label.replace(/:$/, ''), ...(row === undefined ? {} : { row }), value });

    for (const t of document.querySelectorAll('table,[role=table],[role=grid]')) {
      if (!vis(t) || [...done].some((d) => d.contains(t))) continue;
      const rows = [...t.querySelectorAll('tr,[role=row]')].filter((r) => vis(r) && r.closest('table,[role=table],[role=grid]') === t);
      const cells = (r: Element) => [...r.querySelectorAll('th,td,[role=cell],[role=gridcell],[role=columnheader],[role=rowheader]')].filter((c) => c.closest('tr,[role=row]') === r);
      const isHead = (r: Element) => r.closest('thead') !== null || cells(r).every((c) => c.matches('th,[role=columnheader]'));
      const top = rows.find(isHead); const names = top ? cells(top).map(said) : [];
      const body = rows.filter((r) => !isHead(r)); const place = under(t); const had = new Map<string, number>();
      // Two columns, and the first one is a heading of its row: a list of labelled values.
      const pairs = !top && body.length > 0 && body.every((r) => { const c = cells(r); return c.length === 2 && c[0]!.matches('th,[role=rowheader]'); });
      for (const r of body) {
        const c = cells(r); if (c.length === 0) continue;
        if (pairs) { labelled(t, place, said(c[0]!), said(c[1]!)); continue; }
        const row = name(had, r, said(c[0]!));
        c.forEach((x, i) => { add({ kind: 'cell', place, label: names[i] || `#${i + 1}`, row, value: said(x), ...(names[i] ? { named: true } : {}) }); });
      }
      cover(t);
    }

    for (const dl of document.querySelectorAll('dl')) {
      if (!vis(dl) || [...done].some((d) => d.contains(dl))) continue;
      for (const dt of dl.querySelectorAll('dt')) { let dd = dt.nextElementSibling; while (dd && !dd.matches('dd,dt')) dd = dd.nextElementSibling; if (dd?.matches('dd') && vis(dd)) labelled(dl, under(dl), said(dt), said(dd)); }
      cover(dl);
    }

    /** value is a number with its sign and its unit, or two of them, such as 4m 30s. */
    const value = (s: string) => s.length <= 40 && s.split(' ').every((t, i) => /^[^\p{L}\d]{0,3}\d[\d.,:/'%+-]*[\p{L}%€$£¥]{0,3}$/u.test(t) || (i > 0 && /^[\p{L}%€$£¥]{1,4}$/u.test(t)));
    /** pair is a small box with a number and what it counts: a card, a counter. */
    const pair = (e: Element, row?: string): boolean => {
      const c = [...e.children].filter((x) => vis(x) && said(x)); if (c.length !== 2 || c.some((x) => done.has(x)) || said(e).length > 120) return false;
      const [a, b] = c.map(said) as [string, string];
      const [label, v] = value(a) && !/\d/.test(b) ? [b, a] : value(b) && !/\d/.test(a) ? [a, b] : ['', ''];
      if (!label || /[.!?]$/.test(label)) return false;
      labelled(e, under(e), label, v, row); return true;
    };
    /** words is the last short text without a number, waiting for the number it names. */
    let words: { readonly at: Element; readonly label: string } | undefined;
    const line = (s: string, e: Element, row?: string) => {
      const l = flat(s); const place = under(e); if (!l) return;
      const before = words; words = undefined;
      if (!/\d/.test(l)) { if (l.length <= 40 && !/[.!?]$/.test(l) && !e.closest('h1,h2,h3,h4,[role=heading]')) words = { at: e, label: l }; }
      // A card of more than two parts: the number stands beside the words before it.
      else if (before && value(l) && e.parentElement?.parentElement?.contains(before.at)) { labelled(e, place, before.label, l, row); return; }
      const named = /^([^\d:]{2,40}): (.{1,40})$/.exec(l);
      if (named && value(named[2]!)) { add({ kind: row === undefined ? 'pair' : 'cell', place, label: named[1]!, ...(row === undefined ? {} : { row }), value: named[2]! }); return; }
      const numbers = l.match(NUMBERS) ?? [];
      add({ kind: row === undefined ? 'line' : 'item', place, label: bare(l), ...(row === undefined ? {} : { row }), value: numbers.join(' ') || '-' });
    };
    const INLINE = /^(?:SPAN|A|B|I|EM|STRONG|SMALL|CODE|SUB|SUP|LABEL|TIME|ABBR|MARK|U|BR|IMG|SVG|BUTTON)$/i;
    const walk = (e: Element, row?: string): void => {
      if (out.length >= most || done.has(e) || /^(?:SCRIPT|STYLE|NOSCRIPT|TEMPLATE|SVG|SELECT|TEXTAREA)$/i.test(e.tagName) || !vis(e)) return;
      if (row === undefined && record(e) && !e.closest('nav')) {
        row = nameOf(e);
      }
      if (pair(e, row)) return;
      const kids = [...e.children];
      if (kids.every((k) => INLINE.test(k.tagName) && !k.querySelector('div,p,table,ul,ol,section'))) { line(said(e), e, row); return; }
      for (const n of e.childNodes) { if (n.nodeType === 3) line(n.nodeValue ?? '', e, row); else if (n instanceof Element) walk(n, row); }
    };
    if (document.body) walk(document.body);
    // A label that is there twice says that something repeats, whatever it is
    // written as, and then each of them is about one of those things.
    const times = new Map<string, number>(); for (const f of out) if (f.kind === 'pair') times.set(f.label, (times.get(f.label) ?? 0) + 1);
    const nth = new Map<string, number>();
    return out.map((f) => { if (f.kind !== 'pair' || times.get(f.label)! < 2) return f; const n = (nth.get(f.label) ?? 0) + 1; nth.set(f.label, n); return { ...f, kind: 'cell' as const, row: `#${n}` }; });
  }, { most: MOST_FACTS, commit });
}
