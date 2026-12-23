// The same page with the words real people bring to it.
//
// A layout is drawn around the text that was in the design. German is longer,
// surnames are longer, and one reader in many has the text size turned up. Only
// what breaks because of that is reported: a problem the page already had is
// reported as itself.

import type { Page as PWPage } from 'playwright';
import { geometry } from './probe.ts';
import type { Reading } from './types.ts';

/** stress changes the page it is given. Larger text is put back as it was, and
 *  longer words stay, so the caller asks for those last and is then finished
 *  with the page. */
export async function stress(pw: PWPage, condition: 'text_long' | 'text_large'): Promise<Reading> {
  const url = pw.url();
  const before = new Set((await geometry(pw)).map((p) => `${p.kind}|${p.where}`));
  await pw.evaluate((mode) => {
    if (mode === 'text_large') { (window as unknown as { __afSize: string }).__afSize = document.documentElement.style.cssText; document.documentElement.style.setProperty('font-size', '200%', 'important'); return; }
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    const nodes: Text[] = [];
    for (let n = walker.nextNode(); n; n = walker.nextNode()) nodes.push(n as Text);
    for (const n of nodes) {
      const el = n.parentElement;
      const text = n.nodeValue?.trim() ?? '';
      if (!el || !/\p{L}{2}/u.test(text) || el.closest('script, style, code, pre, kbd, samp, textarea, select, svg, [contenteditable]')) continue;
      const cell = el.closest('td, dd, li');
      if (cell && !el.closest('a, button, label, summary, nav') && !/\s/.test(text) && cell.textContent?.trim() === text) { n.nodeValue = (text + 'Wolfeschlegelsteinhausenbergerdorffvoralt').slice(0, 40); continue; }
      const words = text.split(/\s+/);
      let extra = '';
      for (let i = 0; extra.length < text.length * 0.4; i++) extra += ` ${words[i % words.length]}`;
      n.nodeValue = `${text}${extra} `;
    }
  }, condition);
  await pw.waitForTimeout(150);
  const long = condition === 'text_long';
  const after = await geometry(pw);
  if (!long) { await pw.evaluate(() => { document.documentElement.style.cssText = (window as unknown as { __afSize: string }).__afSize; }); await pw.waitForTimeout(150); }
  return {
    observations: after.filter((p) => !before.has(`${p.kind}|${p.where}`) && !p.n['font']).map((p) => ({
      kind: long ? 'text_breaks_when_longer' as const : 'text_breaks_when_larger' as const,
      severity: 'advice' as const, url, control: p.name, confidence: 'medium' as const,
      detail: `${long ? 'With text 40 percent longer' : 'With text at 200 percent'}, "${p.name}" has a problem it does not have now: ${p.kind.replaceAll('_', ' ')}.`,
      fix: long ? 'Let the box grow or the text wrap, so a longer name or language fits.' : 'Size the box in rem or let it grow, so larger text fits.',
      measured: { problem: p.kind, element: p.where, ...p.n },
    })),
    missing: [],
  };
}
