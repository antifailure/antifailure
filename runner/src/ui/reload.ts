// Whether a page lost something when its address was opened again.
//
// A title is a poor witness. The same page is called "Environments" after a step
// inside the application and "Environments · Antifailure" after a reload, and some
// applications write it late. What a step did can be read off the page: lines came
// and lines went. When that is undone after a reload, it was lost, whatever the
// title says. When it is not, the page is the same, whatever the title says.

const linesOf = (t: string) => new Set(t.split('\n').map((l) => l.replace(/\d+/g, '#').replace(/\s+/g, ' ').trim()).filter(Boolean));

/** undone is what a reload took back of what a step had done: what is gone again,
 *  and what is back again. It is nothing when most of it is still so, since a page
 *  may say another line each time it is opened. sure is true when the page before
 *  the step is back. Without that only the words are new, as on a page of news, and
 *  it takes another name as well to call it another page. */
export function undone(from: string, before: string, after: string): { readonly gone?: string; readonly back?: string; readonly sure: boolean } | undefined {
  const [was, then, now] = [linesOf(from), linesOf(before), linesOf(after)];
  const came = [...then].filter((l) => !was.has(l)); const went = [...was].filter((l) => !then.has(l));
  const gone = came.filter((l) => !now.has(l)); const back = went.filter((l) => now.has(l));
  const most = (gone.length + back.length) * 2 > came.length + went.length;
  if (!most && gone.length * 2 <= came.length) return undefined;
  const said = (l: string | undefined, text: string) => (l === undefined ? undefined : text.split('\n').map((x) => x.trim()).find((x) => linesOf(x).has(l)));
  const [g, b] = [said(gone[0], before), said(back[0], after)];
  return { ...(g ? { gone: g } : {}), ...(b ? { back: b } : {}), sure: most && back.length > 0 };
}

/** alike is whether two titles are one page's: the same, or one with the name of the
 *  site in front of it or behind it. */
export function alike(a: string, b: string): boolean {
  const parts = (t: string) => t.toLowerCase().split(/\s+[|\u00b7\u2022\u2013\u2014\u00bb\u203a/:-]\s+|:\s+/).map((x) => x.replace(/\s+/g, ' ').trim()).filter(Boolean);
  const [x, y] = [parts(a), parts(b)];
  return a.trim() === b.trim() || (x.length > 0 && y.length > 0 && (x.every((p) => y.includes(p)) || y.every((p) => x.includes(p))));
}
