// What a program printed, made fit to be repeated: cleaned, then redacted, and
// only then cut. In any other order a secret that a colour or a cut runs through
// is no longer the secret anybody looks for, and part of it is published.

let pattern: RegExp | undefined;

/** keepBack names the values that are never repeated. */
export function keepBack(secrets: readonly string[]): void {
  const forms = [...new Set(secrets.flatMap((s) => [s, s.trim(), encodeURIComponent(s.replace(/[\uD800-\uDFFF]/gu, '\uFFFD'))]))].filter((s) => s.length >= 4 && !/^(?:true|false|null|undefined)$/i.test(s)).sort((a, b) => b.length - a.length);
  // A long value runs on to the next row of a screen.
  pattern = forms.length === 0 ? undefined : new RegExp(forms.map((f) => [...f].map((c) => c.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('\\n?')).join('|'), 'gi');
}
/** redact replaces them. On a screen each letter keeps its place. */
export const redact = (text: string): string => (pattern ? text.replace(pattern, '[redacted]') : text);
export const redactScreen = (text: string): string => (pattern ? text.replace(pattern, (m) => m.replace(/[^\n]/gu, '*')) : text);

/** The most of an output that is searched, from its beginning and its end. A
 *  program that prints without end is no reason to read all of it. */
const END = 65_536;
export const ends = (t: string): string => (t.length > 2 * END ? `${t.slice(0, END)}\n${t.slice(-END)}` : t);

export function strip(text: string): string {
  return redact(ends(text)
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)?/g, '')
    .replace(/\u001b\[[0-?]*[ -/]*[@-~]/g, '')
    .replace(/\u001b[()*+][ -~]/g, '')
    .replace(/\u001b[\s\S]?/g, '')
    .replace(/\r+\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, ''));
}
