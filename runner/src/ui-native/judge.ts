// What was seen, turned into what is wrong. No device is asked anything here, so
// each rule is tested on both sides of its line.

import { placeholderIn, rawErrorIn } from '../ui/leak.ts';
import { saysEmpty, saysFailure, saysLoading, saysRefused, saysSuccess } from '../ui/words.ts';
import type { Condition, Severity } from '../ui/types.ts';
import type { Call } from './backend.ts';
import { UI_KINDS } from '../ui/types.ts';
import { NATIVE_KINDS, type NativeKind, type Node, type Screen } from './types.ts';
import { again, BARS, controls, content, every, fields, front, inside, key, placed, roleOf, spinning, words, type Control } from './tree.ts';

export interface Seen {
  readonly kind: NativeKind; readonly severity: Severity; readonly control?: string; readonly detail: string; readonly fix: string;
  readonly measured?: Readonly<Record<string, number | string>>;
  /** how and condition are what was done last, when one walk asked several things. */
  readonly how?: string; readonly condition?: Condition;
}
export function seen(kind: NativeKind, detail: string, fix: string, more: { readonly control?: string; readonly severity?: Severity; readonly measured?: Readonly<Record<string, number | string>> } = {}): Seen {
  return { kind, severity: more.severity ?? { ...UI_KINDS, ...NATIVE_KINDS }[kind], detail, fix, ...(more.control !== undefined ? { control: more.control } : {}), ...(more.measured ? { measured: more.measured } : {}) };
}
export const quote = (t: string): string => `"${t.replace(/\s+/g, ' ').trim().slice(0, 140)}"`;

/** Text only this kind of application leaks, beside what every page can. */
const SWIFT = /\bOptional\((?:"[^"]*"|[^)\n]*)\)|\bError Domain=[^\n]{0,80}|\bNSURLErrorDomain\b|\bNS\w+Error(?:Domain)?\b|\bjava\.[\w.]+Exception\b[^\n]{0,60}|\b(?:Error invoking remote method)\b[^\n]{0,80}/;
export function leaks(s: Screen): Seen[] {
  const out: Seen[] = [];
  for (const line of new Set(words(s).split('\n'))) {
    const raw = rawErrorIn(line) ?? SWIFT.exec(line)?.[0]; const empty = raw ? undefined : placeholderIn(line) ?? /(?:^|[\s:])(\(null\)|%(?:\d+\$)?[@ds])(?=$|[\s.,!])/.exec(line)?.[1];
    if (raw) out.push(seen('raw_error', `The screen shows an internal error to the person reading it: ${quote(raw)}.`, 'Log the error and tell the person what happened and what to do, in their words.', { control: line.slice(0, 80) }));
    else if (empty) out.push(seen('placeholder_text', `The screen shows ${quote(empty)} where a value should be, in ${quote(line)}.`, 'Handle the missing value before it is shown.', { control: line.slice(0, 80) }));
  }
  return out;
}

const ASSET = /\.(?:png|svg|pdf|jpe?g|webp)$|^(?:ic|icon|btn|img)[_-]\w+|^[a-z0-9]+(?:\.[a-z0-9]+)+$|^[a-z0-9]+(?:_[a-z0-9]+)+$/;
/** unnamed is every control a screen reader has nothing to say about. */
export function unnamed(s: Screen): Seen[] {
  return controls(s).filter((c) => c.role !== 'cell' && c.role !== 'row' && c.node.visible !== false).flatMap((c) => {
    const why = !c.name ? 'has no name' : c.node.onlyIdentifier ? `has only the name developers use for it, ${quote(c.name)}` : ASSET.test(c.name) ? `is read out as the file or symbol it is drawn with, ${quote(c.name)}` : undefined;
    const at = c.node.bounds;
    return why ? [seen('unnamed_control', `A ${c.role} ${why}. Somebody who cannot see it is not told what it does.`, 'Give it an accessibility label that says what it does.', { control: c.name || `${c.role} ${c.nth + 1} with no name`, ...(at ? { measured: { x: Math.round(at.x), y: Math.round(at.y) } } : {}) })] : [];
  });
}

/** MAY_DO_NOTHING are the ones that rightly change nothing when there is
 *  nothing new, nothing to take back or nothing to hear. */
export const MAY_DO_NOTHING = /\b(?:refresh|reload|sync|update now|check (?:for updates|again)|undo|redo|clear|play|pause|mute|unmute|today|previous|next|sort|scroll|top|zoom|minimi[sz]e|haptics?|sound|vibrate|speak|listen|print)\b/i;

/** SENDS are the ones where a second press asks for the same thing again. */
export const SENDS = /^(?:send|submit|save|create|book|register|request|confirm|reserve|invite|add (?:task|item|note|entry|expense|contact|comment)|sign up|join|apply|report|order|schedule)\b/i;
export const SIGNS_IN = /^(?:sign|log) ?in\b|^login$|^(?:continue|next|get started|start|skip|begin|enter|open|play|launch|let's go)\b/i;
export const BACK = /^(?:back|close|cancel|done|dismiss|not now|no thanks|\u00d7|x|\u2039.*|go back|home)$/i;

/** FIELD is what a button can be a part of, as the one that opens a calendar. */
const FIELD: ReadonlySet<string> = new Set(['textbox', 'searchbox', 'spinbutton', 'combobox', 'date', 'datetime', 'inputtime', 'datepicker', 'choice']);
/** sender is the control that sends the form, or none when nothing says so. */
export function sender(s: Screen): Control | undefined {
  const list = fields(s);
  if (list.length === 0) return undefined;
  const all = every(s).filter((c) => ['button', 'link'].includes(c.role) && !BACK.test(c.name) && c.node.visible !== false && !inside(c, new Set(['tabbar', 'tablist'])) && !inside(c, FIELD));
  const order = [...placed(front(s))].map((p) => p.node); const lastField = Math.max(...list.map((f) => order.indexOf(f.node)));
  return all.find((c) => c.node.isDefault) ?? all.find((c) => SENDS.test(c.name) || /^(?:sign|log) ?in\b|^login$|\b(?:save|submit|send)\b/i.test(c.name))
    ?? all.find((c) => order.indexOf(c.node) > lastField && !inside(c, BARS));
}

export const isWrite = (c: Call): boolean => !/^(?:GET|HEAD|OPTIONS)$/.test(c.method);
export const isBad = (c: Call): boolean => c.status === 0 || (c.status ?? 0) >= 500;

/** trouble is what an ordinary press brought with the backend working. */
export function trouble(o: { readonly name: string; readonly lines: string; readonly calls: readonly Call[]; readonly form: boolean; readonly secretForm: boolean }): Seen | undefined {
  const bad = o.calls.find((c) => (c.status ?? 0) >= 500);
  if (bad) return seen('server_error', `Pressing ${quote(o.name)} made the application ask ${bad.method} ${bad.path.split('?')[0]}, which answered ${bad.status}.`, 'Read the server log for this request.', { control: o.name, measured: { status: bad.status! } });
  if (o.secretForm || !saysFailure(o.lines)) return undefined;
  // Being asked to change what was typed is the application working.
  const refused = o.calls.some((c) => (c.status ?? 200) >= 400) || (o.form && saysRefusedOnly(o.lines));
  if (refused) return undefined;
  const line = o.lines.split('\n').find(saysFailure) ?? o.lines;
  return seen('error_screen', `Pressing ${quote(o.name)} answers ${quote(line)}, with every request it made answered.`, 'Find what failed inside the application. The backend was working.', { control: o.name });
}
/** Being told what to fill in differently, as opposed to what broke. */
const saysRefusedOnly = (t: string): boolean => t.split('\n').filter(saysFailure).every((l) => /\b(?:invalid|valid|required|must|enter|check|choose|match|fill|select|complete|accept|missing|empty|incorrect|wrong)\b/i.test(l));

/** underFailure is what a screen makes of a backend that does not answer well. */
export function loadedBadly(healthy: Screen, now: Screen, seenLines: readonly string[], loading: boolean, how: string): Seen | undefined {
  const had = content(healthy); const has = content(now); const always = words(healthy).split('\n');
  const gone = had.filter((l) => !has.includes(l)); const fresh = has.filter((l) => !had.includes(l)).join('\n');
  // A message that has gone again was still read.
  if (seenLines.some((l) => saysFailure(l) && !always.includes(l))) return undefined;
  if (loading) return seen('stuck_loading', `When ${how}, the screen goes on loading and never says that it failed.`, 'End the wait when the request fails, say so, and offer to try again.');
  if (gone.length === 0) return undefined;
  if (saysEmpty(fresh)) return seen('false_empty', `When ${how}, the screen says ${quote(has.find((l) => saysEmpty(l)) ?? fresh)}, as if there were nothing. There is.`, 'Tell a failure apart from an empty answer.');
  if (has.length === 0) return seen('blank_page', `When ${how}, the screen is blank.`, 'Say what happened and offer to try again.');
  if (gone.length >= Math.max(1, had.length / 2)) return seen('silent_failure', `When ${how}, ${gone.length} of ${had.length} texts are missing, ${quote(gone[0]!)} among them, and nothing says why.`, 'Say that it could not be loaded and offer to try again.');
  return undefined;
}

/** whileWaiting is what a screen says before its answer has come. */
export function whileWaiting(healthy: Screen, now: Screen): Seen[] {
  const had = content(healthy); const has = content(now); const fresh = has.filter((l) => !had.includes(l));
  const gone = had.filter((l) => !has.includes(l));
  if (gone.length === 0 || saysLoading(words(now)) || saysFailure(fresh.join('\n')) || spinning(now)
    // Reading the ledger, Looking for rooms: it says what it is doing.
    || fresh.some((l) => /^(?!(?:every|some|any|no)thing\b|morning\b|evening\b)\p{Lu}?\p{Ll}+ing\b/iu.test(l) || /(?:\u2026|\.\.\.)$/.test(l))) return [];
  const empty = fresh.find((l) => saysEmpty(l));
  if (empty) return [seen('false_empty', `While the answer is still on its way, the screen says ${quote(empty)}, as if there were nothing. There is.`, 'Say that it is loading until the answer has come.')];
  return gone.length >= Math.max(1, had.length / 2) ? [seen('no_feedback', `While the answer is still on its way, nothing says that ${quote(gone[0]!)} and the rest are loading.`, 'Say that it is loading.')] : [];
}

export function sentBadly(o: { readonly name: string; readonly lines: string; readonly loading: boolean; readonly after: Screen; readonly how: string }): Seen | undefined {
  const more = { control: o.name };
  if (saysFailure(o.lines)) return undefined;
  if (saysSuccess(o.lines)) return seen('false_success', `When ${o.how}, pressing ${quote(o.name)} says ${quote(o.lines.split('\n').find(saysSuccess)!)}. Nothing was sent.`, 'Say that it worked only after the server said so.', more);
  if (o.loading) return seen('stuck_loading', `When ${o.how}, pressing ${quote(o.name)} goes on loading and never says that it failed.`, 'End the wait when the request fails, and say so.', more);
  if (saysFailure(words(o.after)) || saysRefused(o.lines)) return undefined;
  return seen('silent_failure', `When ${o.how}, pressing ${quote(o.name)} says nothing about it. The person believes it was sent.`, 'Say that it was not sent, and keep what was typed.', more);
}

/** lost is what a person typed that is no longer there. */
export function lost(before: Screen, after: Screen, because: string): Seen[] {
  return fields(before).filter((f) => !f.node.secret && (f.node.value ?? '') !== '').flatMap((f) => {
    const now = again(after, f);
    if (!now || (now.node.value ?? '') === f.node.value) return [];
    return [seen('lost_input', `What was typed in ${quote(f.name)} is ${now.node.value ? 'replaced' : 'gone'} after ${because}.`, 'Keep what the person typed until they send it or throw it away.', { control: f.name })];
  });
}

/** unreachable is a control the new look pushed off a screen that cannot be
 *  moved. One that was outside before is a drawer waiting to be opened. */
export function unreachable(normal: Screen, now: Screen, because: string): Seen[] {
  const within = (s: Screen, n: Node) => { const b = n.bounds; if (!b || b.width <= 0 || b.height <= 0) return undefined; const [x, y] = [b.x + b.width / 2, b.y + b.height / 2]; return x > s.window.x && x < s.window.x + s.window.width && y > s.window.y && y < s.window.y + s.window.height; };
  return controls(normal).filter((c) => c.name && within(normal, c.node) === true).flatMap((c) => {
    const there = again(now, c);
    if (!there || there.node.scrolls || there.parents.some((p) => p.scrolls) || within(now, there.node) !== false) return [];
    return [seen('control_unreachable', `${because}, ${quote(c.name)} is outside the screen, and the screen does not scroll.`, 'Let the content scroll when it does not fit.', { control: c.name, measured: { y: Math.round(there.node.bounds!.y), height: Math.round(now.window.height) } })];
  });
}

/** legible is every text whose place on the picture is fit to be judged. */
export function legible(s: Screen): Node[] {
  if (front(s) !== s.root) return [];
  const bars = [...placed(s.root)].filter((p) => BARS.has(roleOf(p.node)) && p.node.bounds && p.node.visible !== false).map((p) => p.node);
  const w = s.window;
  return [...placed(s.root)].filter(({ node: n, parents }) => {
    const b = n.bounds;
    if (!['text', 'heading', 'button', 'link'].includes(roleOf(n)) || n.name.trim().length < 2 || n.visible === false || n.enabled === false || n.onlyIdentifier || !b || parents.some((p) => p.enabled === false && p !== s.root)) return false;
    if (b.width < 6 || b.height < 6 || b.x < w.x || b.y < w.y || b.x + b.width > w.x + w.width || b.y + b.height > w.y + w.height) return false;
    // What lies under a bar is seen through it.
    return !bars.some((o) => !parents.includes(o) && o !== n && b.x < o.bounds!.x + o.bounds!.width && o.bounds!.x < b.x + b.width && b.y < o.bounds!.y + o.bounds!.height && o.bounds!.y < b.y + b.height);
  }).map((p) => p.node);
}

export const samePlace = (a: Screen, b: Screen): boolean => key(a) === key(b);
