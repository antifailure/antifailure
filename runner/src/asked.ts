// What a task written as a sentence asks for.
//
// A workflow is prose, and half of driving a page is reading that prose: which
// option it wants chosen, which box it wants ticked, which key it wants
// pressed, and whether the dialog it will meet should be accepted. These are
// the decisions, taken from the words alone, so nothing here touches a page.

import { identityValueFor } from './workflow.ts';
import type { Identity } from './workflow.ts';
import { NOTHING, consequences } from './harm.ts';

/** A dialog the page opens. */
export interface Question {
  readonly type: 'alert' | 'confirm' | 'prompt' | 'beforeunload';
  readonly message: string;
  readonly defaultValue: string;
  /** pressed is the control whose press brought the dialog, or empty. */
  readonly pressed?: string;
}

/** What to do with it. */
export interface Reply {
  readonly accept: boolean;
  readonly text?: string;
  /** unexpected says that the task has nothing about this dialog, so the no is the
   *  runner's own and the result has to name it. */
  readonly unexpected?: boolean;
}

const REFUSAL =
  /\b(?:cancel|dismiss|decline|refuse|reject)\b|\b(?:say|answer)\s+no\b|\bdo\s+not\s+confirm\b|\bdo\s+not\s+agree\b|\bdon['\u2019]t\s+agree\b/i;

const DIALOG_WORD =
  /\b(?:dialog|dialogue|question|prompt|warning|confirmation)\b|\bwhen\s+asked\b|\bare\s+you\s+sure\b/i;

const REFUSED_ALONE: readonly RegExp[] = [
  /^answer\s+no$/i,
  /^say\s+no$/i,
  /^do\s+not\s+confirm$/i,
];

/** refuses reports whether the task says no to a dialog.
 *
 *  The refusal word has to share a sentence with a word naming a dialog.
 *  Otherwise "Cancel the subscription and confirm" would read as a refusal
 *  when cancelling is what the task itself does. */
function refuses(task: string): boolean {
  for (const raw of task.split(/[.!?\n]+/)) {
    const sentence = raw.trim();
    if (sentence === '') continue;
    if (REFUSED_ALONE.some((r) => r.test(sentence))) return true;
    if (REFUSAL.test(sentence) && DIALOG_WORD.test(sentence)) return true;
  }
  return false;
}

const AGREES = /\b(?:agree|confirm|accept)\b|\b(?:say|answer|press|click|choose)\s+["']?(?:yes|ok)\b/i;

/** Words that every question has and that say nothing about what it asks. */
const EVERY_QUESTION = /^(?:are|you|sure|do|does|really|want|would|like|to|the|this|that|it|is|be|will|can|cannot|undone|undo|please|continue|proceed|confirm|yes|no|ok|go|on|a|an|your|of|for|and|or|action|now|i|if|press|click)$/i;

/** mayAccept says whether a yes would do nothing the task does not say. Whatever the
 *  dialog says will happen has to be in the task too. */
export function mayAccept(task: string, message: string): boolean {
  const said = task.toLowerCase();
  return consequences(message).every((does) => said.includes(does));
}

/** asksFor says whether the task's own words answer this dialog with yes: it says to
 *  agree, or the dialog is about something the task names. A bare "Are you sure?" is
 *  about the control that was pressed, so that is what the task has to name. */
function asksFor(task: string, q: Question, answers?: Readonly<Record<string, string>>): boolean {
  if (!mayAccept(task, q.message)) return false;
  if (AGREES.test(task)) return true;
  if (q.type === 'prompt' && (answerIn(q, answers) !== undefined || quotedIn(task) !== undefined)) return true;
  const about = (q.message.toLowerCase().match(/[\p{L}\p{N}]+/gu) ?? []).filter((w) => !EVERY_QUESTION.test(w));
  if (about.length === 0) return occurrences(task, (q.pressed ?? '').trim()).length > 0;
  return about.some((w) => w.length > 2 && occurrences(task, w).length > 0);
}

/** answerDialog decides one dialog from the task, its answers and the
 *  identity. */
export function answerDialog(
  task: string,
  q: Question,
  answers: Readonly<Record<string, string>> | undefined,
  identity: Identity,
): Reply {
  // Leaving a page accepts the prompt that asks whether to stay, and an alert
  // only ever has one button.
  if (q.type === 'alert' || q.type === 'beforeunload') return { accept: true };
  if (refuses(task)) return { accept: false };
  if (!asksFor(task, q, answers)) return { accept: false, unexpected: true };
  if (q.type === 'confirm') return { accept: true };
  return { accept: true, text: promptText(task, q, answers, identity) };
}

/** answerIn is the workflow's own answer for a prompt, by the longest name in its text. */
function answerIn(q: Question, answers: Readonly<Record<string, string>> | undefined): string | undefined {
  const message = q.message.toLowerCase();
  return Object.entries(answers ?? {}).filter(([key]) => key && message.includes(key.toLowerCase()))
    .sort(([a], [b]) => b.length - a.length)[0]?.[1];
}

/** quotedIn is the value a task puts in quotes, and only when there is one: two quoted
 *  strings are a sentence about two things. */
function quotedIn(task: string): string | undefined {
  const quoted = [...task.matchAll(/"([^"]*)"/g)].map((m) => m[1] ?? '');
  return quoted.length === 1 && quoted[0]!.trim() !== '' ? quoted[0] : undefined;
}

/** mayPressIn says whether a button in a window over the page may be pressed. "Continue"
 *  moves most pages forward, and in a window that says "Pay 40 dollars now?" it pays. So
 *  what the window says has to be in the task, unless the button decides nothing. */
export function mayPressIn(task: string, window: { readonly says: string; readonly form: boolean }, name: string, pressed: string): boolean {
  if (NOTHING.some((n) => n.test(name.trim()))) return true;
  if (!mayAccept(task, `${window.says} ${name}`)) return false;
  return window.form || occurrences(task, name.trim()).length > 0 || asksFor(task, { type: 'confirm', message: window.says, defaultValue: '', pressed });
}

/** promptText is what to type into a prompt, best answer first. */
function promptText(
  task: string,
  q: Question,
  answers: Readonly<Record<string, string>> | undefined,
  identity: Identity,
): string {
  const given = answerIn(q, answers) ?? quotedIn(task);
  if (given !== undefined) return given;
  const known = identityValueFor(q.message, identity);
  if (known !== undefined) return known;
  if (q.defaultValue.trim() !== '') return q.defaultValue;
  return identity.name;
}

/** occurrences finds every whole word position of a label in a text. */
function occurrences(haystack: string, label: string): number[] {
  if (!label) return [];
  const pattern = new RegExp(`(?<![a-z0-9])${escape(label)}(?![a-z0-9])`, 'gi');
  return [...haystack.matchAll(pattern)].map((m) => m.index ?? 0);
}

function escape(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

// The negation sits right before the label, or one choosing verb away from
// it. "from Small to Large" says Small is the starting point and Large is the
// answer, so from never reaches past one word.
const NEGATION_BEFORE =
  /(?:^|[^a-z0-9])(?:not|never|instead\s+of|rather\s+than|from)\s+(?:the\s+)?$|(?:^|[^a-z0-9])not\s+(?:choose|select|pick|tick|check)\s+(?:the\s+)?$/i;
const SHORT_LEAD = /(?:^|[^a-z0-9])(?:size|option|choose|select|pick)\s+$/i;

/** namedOption returns the option the task names, longest label first.
 *
 *  A label that is only mentioned to be ruled out does not count, and a label
 *  shorter than two characters is a letter a sentence happens to contain
 *  unless a quote or the word size marks it. */
export function namedOption(task: string, options: readonly string[]): string | undefined {
  let best: string | undefined;
  let bestLength = -1;
  for (const option of options) {
    const label = option.trim();
    if (!label) continue;
    const allowed = occurrences(task, label).some((at) => {
      // IN is a state and OR is another, and both are words of the sentence.
      if (label.length < 4 && task.slice(at, at + label.length) !== label) return false;
      if (NEGATION_BEFORE.test(task.slice(0, at))) return false;
      return label.length >= 2 || shortMarked(task, at, label);
    });
    if (allowed && label.length > bestLength) {
      bestLength = label.length;
      best = option;
    }
  }
  return best;
}

/** asksToChoose reports whether the task says to choose this and does not only happen to
 *  hold the word: "Open the orders" does not ask for the filter "Open". */
export function asksToChoose(task: string, label: string): boolean {
  return occurrences(task, label.trim()).some((at) => /\b(?:choose|select|pick|set|change|switch|filter|sort|use|tick|check|enable|turn\s+on|agree|accept|with)\b[^.!?\n]*$/i
    .test(task.slice(0, at)));
}

/** shortMarked reports whether a one character label is quoted or introduced
 *  by a word that makes it an option. */
function shortMarked(task: string, at: number, label: string): boolean {
  const before = task.slice(Math.max(0, at - 1), at);
  const after = task.slice(at + label.length, at + label.length + 1);
  if (/["']/.test(before) && /["']/.test(after)) return true;
  return SHORT_LEAD.test(task.slice(0, at));
}

const BEFORE_NEGATION =
  /(?:^|[^a-z0-9])(?:not|never|no|without|avoid)\s+(?:\w+\s+){0,2}$|(?:^|[^a-z0-9])(?:untick|uncheck|deselect|clear)\w*\s+(?:\w+\s+){0,2}$|\bturn(?:ed|s|ing)?\s+off\s+(?:\w+\s+){0,2}$/i;

const AFTER_NEGATION = /^\s+(?:unticked|unchecked|deselected|cleared|off)\b/i;

/** asksToUntick reports whether the task says to take a tick off. */
export function asksToUntick(task: string, name: string): boolean {
  const label = name.trim();
  if (!label) return false;
  const word = `(?<![a-z0-9])${escape(label)}(?![a-z0-9])`;
  const patterns: readonly RegExp[] = [
    new RegExp(`\\b(?:untick|uncheck|deselect|clear)\\s+(?:\\w+\\s+){0,2}?${word}`, 'i'),
    new RegExp(`\\bturn(?:ed|s|ing)?\\s+off\\s+(?:\\w+\\s+){0,2}?${word}`, 'i'),
    new RegExp(`\\bleave\\s+${word}\\s+(?:unticked|unchecked|off)\\b`, 'i'),
  ];
  return patterns.some((p) => p.test(task));
}

/** asksToTick reports whether the task names this box and wants it on. */
export function asksToTick(task: string, name: string): boolean {
  const label = name.trim();
  if (!label) return false;
  if (asksToUntick(task, label)) return false;
  return occurrences(task, label).some((at) => {
    if (BEFORE_NEGATION.test(task.slice(0, at))) return false;
    return !AFTER_NEGATION.test(task.slice(at + label.length));
  });
}

/** columnsNamed is the columns a task gives for a file it wants uploaded, as in "with the
 *  columns email and name", or none. */
export function columnsNamed(task: string): string[] {
  const said = /\bcolumns?:?\s+([^.;\n]+)/i.exec(task)?.[1];
  if (said === undefined) return [];
  const list = said.replace(/,?\s+(?:and\s+)?(?:then|press|click|to|in|for)\b.*$/i, '');
  return list.split(/,\s*(?:and\s+)?|\s+and\s+/).map((c) => c.replace(/^["'\s]+|["'\s]+$/g, '')).filter((c) => c !== '' && c.length <= 40);
}

/** Words that may follow a key name and still leave it a key. */
const AFTER_KEY = new Set([
  'to', 'and', 'in', 'on', 'then', 'key', 'at', 'inside', 'when', 'once', 'after',
]);

interface KeyMatch {
  readonly key: string;
  readonly length: number;
  /** A short name that doubles as a word is a key only when the task says
   *  "key" after it. */
  readonly needsKeyWord: boolean;
}

const SIMPLE_KEYS: readonly { readonly pattern: RegExp; readonly key: string; readonly needsKeyWord?: boolean }[] = [
  { pattern: /^page\s?up\b/i, key: 'PageUp' },
  { pattern: /^page\s?down\b/i, key: 'PageDown' },
  { pattern: /^arrow\s?up\b/i, key: 'ArrowUp' },
  { pattern: /^up\s?arrow\b/i, key: 'ArrowUp' },
  { pattern: /^arrow\s?down\b/i, key: 'ArrowDown' },
  { pattern: /^down\s?arrow\b/i, key: 'ArrowDown' },
  { pattern: /^arrow\s?left\b/i, key: 'ArrowLeft' },
  { pattern: /^left\s?arrow\b/i, key: 'ArrowLeft' },
  { pattern: /^arrow\s?right\b/i, key: 'ArrowRight' },
  { pattern: /^right\s?arrow\b/i, key: 'ArrowRight' },
  { pattern: /^(?:escape|esc)\b/i, key: 'Escape' },
  { pattern: /^(?:enter|return)\b/i, key: 'Enter' },
  { pattern: /^backspace\b/i, key: 'Backspace' },
  { pattern: /^delete\b/i, key: 'Delete', needsKeyWord: true },
  { pattern: /^home\b/i, key: 'Home', needsKeyWord: true },
  { pattern: /^end\b/i, key: 'End', needsKeyWord: true },
  { pattern: /^tab\b/i, key: 'Tab', needsKeyWord: true },
  { pattern: /^(?:space\s?bar|space)\b/i, key: 'Space', needsKeyWord: true },
];

/** namedKey returns the key a task says to press, in the browser's spelling.
 *
 *  It counts only right after press, hit or use, and only when the sentence
 *  treats it as a key: "Press Escape" counts, "Press Enter details" does not,
 *  because the word after a key name decides whether the sentence is about a
 *  key at all. */
export function namedKey(task: string): string | undefined {
  for (const verb of task.matchAll(/\b(?:press|hit|use)\b/gi)) {
    const found = readKey(task.slice((verb.index ?? 0) + verb[0].length));
    if (found !== undefined) return found;
  }
  return undefined;
}

function readKey(after: string): string | undefined {
  let rest = after.replace(/^\s+/, '');
  if (/^the\s+/i.test(rest)) rest = rest.replace(/^the\s+/i, '');
  const match = matchKey(rest);
  if (!match) return undefined;
  const next = /^\s*([a-z']+)/i.exec(rest.slice(match.length));
  const word = next?.[1]?.toLowerCase();
  if (match.needsKeyWord && word !== 'key') return undefined;
  if (word !== undefined && !AFTER_KEY.has(word)) return undefined;
  return match.key;
}

function matchKey(rest: string): KeyMatch | undefined {
  const chord = /^(ctrl|control|cmd|command|meta|alt|option|shift)\s*\+\s*([a-z0-9]+)/i.exec(rest);
  if (chord) {
    const modifier = modifierName((chord[1] ?? '').toLowerCase());
    const second = chord[2] ?? '';
    const secondName = second.length === 1 ? second.toLowerCase() : second;
    return { key: `${modifier}+${secondName}`, length: chord[0].length, needsKeyWord: false };
  }
  for (const simple of SIMPLE_KEYS) {
    const found = simple.pattern.exec(rest);
    if (found) {
      return { key: simple.key, length: found[0].length, needsKeyWord: simple.needsKeyWord === true };
    }
  }
  return undefined;
}

function modifierName(token: string): string {
  if (token === 'ctrl' || token === 'control') return 'Control';
  if (token === 'cmd' || token === 'command' || token === 'meta') return 'Meta';
  if (token === 'alt' || token === 'option') return 'Alt';
  return 'Shift';
}
